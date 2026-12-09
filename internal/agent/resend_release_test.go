package agent

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/filemode/filemodetest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
)

// oweOn parks a resend on chatID's life that remedy releases, as a failed close parks one (runList.oweResend).
func oweOn(h *Runtime, chatID marotte.ChatID, remedy resendRemedy) *chatLifecycle {
	lc := h.coord.turns.testLifecycle(chatID)
	lc.mu.Lock()
	defer lc.mu.Unlock()
	lc.run.owed = &owedResend{at: time.Now(), row: marotte.QueuedPrompt{ID: "m-a", Text: "hello"}, seq: 1, remedy: remedy}
	return lc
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
	if !owes(other) || resentOn(logs, "c3") {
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
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	compacted, failed, signIn := oweOn(h, "c1", resendCompact), oweOn(h, "c2", resendCompact), oweOn(h, "c3", resendSignIn)

	h.coord.ObserveCompactionFailed("c2")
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
	a, gateway := oweOn(g.h, "c1", resendSignIn), oweOn(g.h, "c2", resendGatewayKey)

	if _, err := g.h.runs.admitRunWork(refuseClosed, gateRunID, ""); err == nil {
		t.Fatal("Setup: the gate reads open with no sign-in")
	}
	if !owes(a) {
		t.Fatal("a closed gate released a resend")
	}

	g.signIn(t)
	waitUntil(t, "the sign-in's release", func() bool { return !owes(a) })
	if !resentOn(logs, "c1") {
		t.Error("the opening edge put no resend on c1's list")
	}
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
