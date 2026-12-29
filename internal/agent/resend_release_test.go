package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/filemode/filemodetest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/translate"
)

// oweOn parks a resend on chatID's life that remedy releases, as a failed close parks one (runList.oweResend).
func oweOn(h *Runtime, chatID marotte.ChatID, remedy resendRemedy) *chatLifecycle {
	lc := h.coord.turns.testLifecycle(chatID)
	lc.mu.Lock()
	defer lc.mu.Unlock()
	lc.run.owed = &owedResend{account: h.coord.signin.account(), at: time.Now(), row: marotte.QueuedPrompt{ID: "m-a", Text: "hello"}, seq: 1, remedy: remedy}
	return lc
}

// launches records each run-list launch's chat, failing it so the entry ends: a release must wake the list to launch.
type launches struct {
	mu    sync.Mutex
	chats []marotte.ChatID
}

func recordLaunches(h *Runtime) *launches {
	l := &launches{}
	// No model gate, so several chats' resends launch at once rather than one per spacing.
	h.coord.turns.gate = nil
	h.coord.launchEntry = func(_ context.Context, chatID marotte.ChatID, _ *command.EntryLaunch) (string, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.chats = append(l.chats, chatID)
		return "", errors.New("not launched in this test")
	}
	return l
}

// of counts chatID's launches.
func (l *launches) of(chatID marotte.ChatID) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, c := range l.chats {
		if c == chatID {
			n++
		}
	}
	return n
}

func owes(lc *chatLifecycle) bool {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return lc.run.owed != nil
}

// resentOn reports whether the logs carry the release of chatID's resend.
func resentOn(logs *logCapture, chatID marotte.ChatID) bool {
	for line := range strings.SplitSeq(logs.String(), "\n") {
		if strings.Contains(line, resendReleasedMsg) && strings.Contains(line, `"chat_id":"`+string(chatID)+`"`) {
			return true
		}
	}
	return false
}

// A stored or removed gateway key releases every chat's resend owed to it, and only those; a refused key releases
// nothing.
func TestReleaseResends_AGatewayKeyChangeReleasesEveryChatOwingIt(t *testing.T) {
	logs := captureLogs(t)
	h, lane := gatewayHub(t)
	launched := recordLaunches(h)
	put := `{"url":"` + testGatewayURL + `","key":"` + testGatewayKey + `"}`
	a, b, other := oweOn(h, "c1", resendGatewayKey), oweOn(h, "c2", resendGatewayKey), oweOn(h, "c3", resendCompact)

	lane.setCallRPCErr(methodKiroGatewaySetKey, &marotte.RPCError{Code: rpcInvalidParams, Message: "Invalid params: bad key"})
	if code := sendGatewayKey(h, http.MethodPut, put).Code; code != http.StatusBadRequest {
		t.Fatalf("Setup: refused PUT = %d, want 400", code)
	}
	if !owes(a) || !owes(b) {
		t.Fatal("a refused key released a resend")
	}

	lane.clearCallRPCErr(methodKiroGatewaySetKey)
	if code := sendGatewayKey(h, http.MethodPut, put).Code; code != http.StatusNoContent {
		t.Fatalf("PUT = %d, want 204", code)
	}
	if owes(a) || owes(b) || !resentOn(logs, "c1") || !resentOn(logs, "c2") {
		t.Errorf("after the stored key: c1 owes %v, c2 owes %v; want both released", owes(a), owes(b))
	}
	waitUntil(t, "both resends launched", func() bool { return launched.of("c1") == 1 && launched.of("c2") == 1 })
	if !owes(other) || resentOn(logs, "c3") || launched.of("c3") != 0 {
		t.Error("the stored key released a resend owed to a compaction")
	}

	removed := oweOn(h, "c4", resendGatewayKey)
	if code := sendGatewayKey(h, http.MethodDelete, `{"url":"`+testGatewayURL+`"}`).Code; code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", code)
	}
	if owes(removed) || !resentOn(logs, "c4") {
		t.Error("the removed key in grace released no resend")
	}
}

// kiro-cli's compaction landing on a chat releases that chat's resend owed to a compaction; a failed one and
// another chat's release nothing.
func TestObserveCompactionCompleted_ReleasesThatChatsResend(t *testing.T) {
	logs := captureLogs(t)
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	compacted, failed, signIn := oweOn(h, "c1", resendCompact), oweOn(h, "c2", resendCompact), oweOn(h, "c3", resendSignIn)

	h.coord.ObserveCompactionEnded(t.Context(), "c2", "cmp-2", translate.CompactionOutcomeFailed, 0)
	h.coord.ObserveCompactionCompleted("c1")
	h.coord.ObserveCompactionCompleted("c3")

	if owes(compacted) || !resentOn(logs, "c1") {
		t.Error("the landed compaction released no resend")
	}
	if !owes(failed) || resentOn(logs, "c2") {
		t.Error("a failed compaction, or another chat's landed one, released a resend")
	}
	if !owes(signIn) || resentOn(logs, "c3") {
		t.Error("a compaction released a resend owed to a sign-in")
	}
}

// The sign-in gate's opening edge releases every chat's resend owed to the sign-in; a closed gate, and a lapse,
// release nothing.
func TestReleaseResends_TheSignInGatesOpeningReleasesEveryChatOwingIt(t *testing.T) {
	logs := captureLogs(t)
	g := newGateRun(t, filemodetest.NewDisk())
	launched := recordLaunches(g.h)
	a, a2, gateway := oweOn(g.h, "c1", resendSignIn), oweOn(g.h, "c5", resendSignIn), oweOn(g.h, "c2", resendGatewayKey)

	if _, err := g.h.runs.admitRunWork(refuseClosed, gateRunID, ""); err == nil {
		t.Fatal("Setup: the gate reads open with no sign-in")
	}
	if !owes(a) {
		t.Fatal("a closed gate released a resend")
	}

	g.signIn(t)
	// The release logs after it unlocks the chat, so the log line is what to wait for.
	waitUntil(t, "the sign-in's release", func() bool { return resentOn(logs, "c1") && resentOn(logs, "c5") })
	if owes(a) || owes(a2) {
		t.Error("the opening edge left a chat's debt owed")
	}
	waitUntil(t, "both resends launched", func() bool { return launched.of("c1") == 1 && launched.of("c5") == 1 })
	if !owes(gateway) || resentOn(logs, "c2") {
		t.Error("the sign-in released a resend owed to the gateway key")
	}

	lapsed := oweOn(g.h, "c3", resendSignIn)
	g.b.set(false, false, func() error { return signin.ErrRejected })
	if rerr := g.askVault(t.Context(), t); rerr == nil {
		t.Fatal("a rejected renewal was answered")
	}
	if _, err := g.h.runs.admitRunWork(refuseClosed, gateRunID, ""); !errors.Is(err, errRunsNeedSignIn) {
		t.Fatalf("admission after the lapse = %v, want the sign-in refusal", err)
	}
	if !owes(lapsed) || resentOn(logs, "c3") {
		t.Error("a lapse released a resend")
	}
}

// A sign-in resend whose words the client handed back to the message box goes only while the chat's saved draft is
// still exactly those words, which it then clears for every device; an edited draft, or one emptied after the words
// came back, means the user took the prompt over, so the resend is dropped and the draft left alone. The saved draft
// judges a chat on no screen too.
func TestReleaseResend_AHandedBackPromptGoesOnlyFromAnUnchangedDraft(t *testing.T) {
	for _, tc := range []struct {
		name, draft, wantDraft, wantSource string
		wantSent                           bool
	}{
		{name: "unchanged", draft: "hello", wantDraft: "", wantSource: "", wantSent: true},
		{name: "edited", draft: "hello, and more", wantDraft: "hello, and more", wantSource: "weather"},
		{name: "emptied", draft: "", wantDraft: "", wantSource: "weather"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			h, cs, _ := newTestHub(t)
			t.Cleanup(func() { shutdownHub(t, h) })
			frames := &frameLog{}
			h.coord.broadcast = frames.Broadcast
			cs.seed(t, "c1", func(c *marotte.Chat) { c.Draft, c.DraftSource = tc.draft, "weather" })
			lc := oweOn(h, "c1", resendSignIn)
			lc.mu.Lock()
			lc.run.owed.handedBack, lc.run.owed.restored = "hello", true
			lc.mu.Unlock()

			h.coord.releaseResend("c1", resendSignIn)

			if owes(lc) || resentOn(logs, "c1") != tc.wantSent {
				t.Errorf("owes %v, sent %v; want nothing owed and sent %v", owes(lc), resentOn(logs, "c1"), tc.wantSent)
			}
			rec, _, err := cs.Lookup(t.Context(), "c1")
			if err != nil || rec.Draft != tc.wantDraft || rec.DraftSource != tc.wantSource {
				t.Errorf("draft = %q from %q (%v), want %q from %q", rec.Draft, rec.DraftSource, err, tc.wantDraft, tc.wantSource)
			}
			var taken []string
			frames.mu.Lock()
			for _, evt := range frames.events {
				if p, ok := evt.Payload.(marotte.DraftChangedPayload); ok && evt.Type == marotte.EventDraftChanged {
					if p.Text != "" || evt.Subject == nil {
						t.Errorf("draft_changed = %+v, subject %v; want an empty, stamped draft", p, evt.Subject)
					}
					taken = append(taken, p.Taken)
				}
			}
			frames.mu.Unlock()
			if want := tc.wantSent; (len(taken) == 1 && taken[0] == "hello") != want || (!want && len(taken) != 0) {
				t.Errorf("draft_changed taken = %q, want one naming hello: %v", taken, want)
			}
		})
	}
}

// A resend nothing was handed back for goes whatever the draft holds.
func TestReleaseResend_APromptNotHandedBackIgnoresTheDraft(t *testing.T) {
	logs := captureLogs(t)
	h, cs, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	cs.seed(t, "c1", func(c *marotte.Chat) { c.Draft = "something else" })
	lc := oweOn(h, "c1", resendGatewayKey)

	h.coord.releaseResend("c1", resendGatewayKey)

	if owes(lc) || !resentOn(logs, "c1") {
		t.Error("a gateway key resend was held on the draft")
	}
	if rec, _, _ := cs.Lookup(t.Context(), "c1"); rec.Draft != "something else" {
		t.Errorf("draft = %q, want it untouched", rec.Draft)
	}
}

// A sign-in that comes back before the client saved the handed-back words keeps the resend until that save: the words
// saved send it and clear the draft, other words drop it and stay.
func TestDraftSaved_TheRestoredWordsReleaseAResendTheSignInMet(t *testing.T) {
	for _, tc := range []struct {
		name, text, wantDraft string
		wantSent              bool
	}{
		{name: "the words", text: "hello", wantDraft: "", wantSent: true},
		{name: "other words", text: "hello, and more", wantDraft: "hello, and more"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			h, cs, _ := newTestHub(t)
			t.Cleanup(func() { shutdownHub(t, h) })
			cs.seed(t, "c1", func(c *marotte.Chat) { c.Draft = "" })
			lc := oweOn(h, "c1", resendSignIn)
			lc.mu.Lock()
			lc.run.owed.handedBack = "hello"
			lc.mu.Unlock()

			h.coord.releaseResend("c1", resendSignIn)
			if !owes(lc) || resentOn(logs, "c1") {
				t.Fatal("an empty draft before the words came back dropped or sent the resend")
			}

			payload, err := json.Marshal(marotte.SetDraftCommand{Text: tc.text})
			if err != nil {
				t.Fatal(err)
			}
			if rec := postCmd(t, h, marotte.ClientCommand{Type: marotte.CmdSetDraft, ChatID: "c1", Payload: payload}); rec.Code != http.StatusOK {
				t.Fatalf("set_draft = %d", rec.Code)
			}
			if owes(lc) || resentOn(logs, "c1") != tc.wantSent {
				t.Errorf("owes %v, sent %v; want nothing owed and sent %v", owes(lc), resentOn(logs, "c1"), tc.wantSent)
			}
			if rec, _, err := cs.Lookup(t.Context(), "c1"); err != nil || rec.Draft != tc.wantDraft {
				t.Errorf("draft = %q (%v), want %q", rec.Draft, err, tc.wantDraft)
			}
		})
	}
}

// A remedy that succeeds while the failed turn is still open finds no debt to release, so the close that parks the
// debt releases it at once; with no success since the turn opened the debt waits.
func TestFinalizeTurn_ARemedyDuringTheFailedTurnReleasesItsResend(t *testing.T) {
	for _, tc := range []struct {
		name     string
		remedied bool
	}{{name: "key saved during the turn", remedied: true}, {name: "no remedy"}} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			h, _, _ := newTestHub(t)
			t.Cleanup(func() { shutdownHub(t, h) })
			id, log := h.stagePromptTurn(t, "c1")
			h.coord.WireTurnStart(t.Context(), "c1", translate.TurnStartFrame{Tag: id})
			log.SetEngineError(marotte.EngineError{Message: "Enter your gateway key to continue.", ErrorType: "GatewayKeyMissingError", RetryErrorType: "CLIENT_ERROR"})
			lc := h.coord.turns.testLifecycle("c1")
			lc.mu.Lock()
			if _, e := lc.run.byTurn(id); e != nil {
				// The staged turn as the user's typed row, which is what a failed close owes a resend.
				e.kind, e.origin, e.row = marotte.RunKindRow, marotte.RunFromPrompt, &marotte.QueuedPrompt{ID: "m-c1", Text: "prompt"}
			} else {
				t.Fatalf("Setup: no list entry for turn %s", id)
			}
			lc.mu.Unlock()
			if tc.remedied {
				h.coord.releaseResends(resendGatewayKey)
			}

			h.coord.WireTurnEnd(t.Context(), "c1", marotte.StopReasonError)

			if tc.remedied {
				waitUntil(t, "the resend's release", func() bool { return resentOn(logs, "c1") })
				if owes(lc) {
					t.Error("the debt stayed owed after a remedy that landed during the turn")
				}
				return
			}
			if !owes(lc) || resentOn(logs, "c1") {
				t.Errorf("owes %v, resent %v; want the debt waiting for its remedy", owes(lc), resentOn(logs, "c1"))
			}
		})
	}
}

// kiro-cli's own push of a key stored for the same gateway releases the gateway key resends, as the key route's
// success does: a write whose reply never came still stored the key. A push that moves nothing releases none.
func TestReleaseResends_KiroCLIsPushOfAStoredKeyReleasesThem(t *testing.T) {
	logs := captureLogs(t)
	h, _ := gatewayHub(t)
	a := oweOn(h, "c1", resendGatewayKey)
	grace := marotte.GovernanceStatePayload{
		Known: true, IsEnterprise: true,
		Gateway: &marotte.GovernanceGateway{State: marotte.GatewayStateGrace, URL: testGatewayURL},
	}

	h.config.SetGovernance(t.Context(), grace)
	joinInflight(h)
	if !owes(a) || resentOn(logs, "c1") {
		t.Fatal("a push that moved nothing released the resend")
	}

	stored := grace
	g := *grace.Gateway
	g.KeyStored, g.KeyUpdatedBy, g.KeyUpdatedAt = true, "user", "2026-12-09T10:00:00.000Z"
	stored.Gateway = &g
	h.config.SetGovernance(t.Context(), stored)
	waitUntil(t, "the push's release", func() bool { return resentOn(logs, "c1") })
	if owes(a) {
		t.Error("kiro-cli's push of a stored key left c1's debt owed")
	}
}
