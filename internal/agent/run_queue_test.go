package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

func promptIDs(t *testing.T, cs *testChatStore, chatID marotte.ChatID) []string {
	t.Helper()
	var ids []string
	for _, o := range opensOf(t, logOf(t, cs, chatID)) {
		if o.Prompt != nil {
			ids = append(ids, o.Prompt.ID)
		}
	}
	return ids
}

// queuedRows is the rows waiting on the chat's stored run list, in list order: not taken, not running.
func queuedRows(t *testing.T, cs *testChatStore, chatID marotte.ChatID) []marotte.RunEntry {
	t.Helper()
	c, ok, _ := cs.Lookup(t.Context(), chatID)
	if !ok {
		t.Fatalf("chat %q has no record", chatID)
	}
	var out []marotte.RunEntry
	for _, e := range c.Run {
		if e.Row != nil && !e.State.Live() {
			out = append(out, e)
		}
	}
	return out
}

// queuedIDs is queuedRows' ids.
func queuedIDs(t *testing.T, cs *testChatStore, chatID marotte.ChatID) []string {
	t.Helper()
	var ids []string
	for _, r := range queuedRows(t, cs, chatID) {
		ids = append(ids, r.ID)
	}
	return ids
}

// seedQueue lists rows as waiting for the next clean turn end (paused), as a stopped turn leaves them: on the chat's
// live list when it has one, else on its stored list.
func seedQueue(t *testing.T, cs *testChatStore, chatID marotte.ChatID, rows ...marotte.QueuedPrompt) {
	t.Helper()
	if _, err := cs.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
		c.Run = nil
		for i := range rows {
			c.Run = append(c.Run, marotte.RunEntry{
				Row: &rows[i], ID: rows[i].ID, Kind: marotte.RunKindRow, State: marotte.RunPaused,
				Origin: marotte.RunFromQueue,
			})
		}
		c.RunVersion++
		return true
	}); err != nil {
		t.Fatalf("seed queue: %v", err)
	}
	h := cs.runtime.Load()
	lc, ok := h.coord.turns.lookup(chatID)
	if !ok {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	// The live entries and the steers kiro-cli holds stay: a seed on a running chat queues behind what runs, as a
	// queued send would.
	lc.run.entries = slices.DeleteFunc(lc.run.entries, func(e *runEntry) bool { return !e.live() && !e.inFlight() })
	for i := range rows {
		lc.run.entries = append(lc.run.entries, &runEntry{
			id: rows[i].ID, kind: marotte.RunKindRow, state: marotte.RunPaused, origin: marotte.RunFromQueue, row: &rows[i],
		})
	}
	lc.run.touch()
	lc.wakeLocked()
}

// runPrompt sends messageID as a prompt and waits until its turn closed and the list is idle again.
func runPrompt(t *testing.T, h *Runtime, cs *testChatStore, chatID marotte.ChatID, messageID string) {
	t.Helper()
	before := len(closesOf(t, logOf(t, cs, chatID)))
	rec := postCmd(t, h, marotte.ClientCommand{
		Type: marotte.CmdPrompt, ChatID: chatID,
		Payload: json.RawMessage(`{"text":"hello","message_id":"` + messageID + `"}`),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("prompt %s = %d %s", messageID, rec.Code, rec.Body.String())
	}
	waitFor(t, func() bool { return len(closesOf(t, logOf(t, cs, chatID))) > before && !h.coord.turns.live(chatID) })
	// The closed turn's entry leaves the list only once its tail ended, so what is sent next starts on an idle list.
	waitFor(t, func() bool { return !listLive(h, chatID) })
}

// listLive reports whether chatID's run list has a live entry.
func listLive(h *Runtime, chatID marotte.ChatID) bool {
	lc, ok := h.coord.turns.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return len(marotte.LivePrefix(lc.run.project())) > 0
}

// idleAfterFirstTurn is chat c1 with a live session, idle once its first turn m-first and that close's tail ended;
// tails counts the close tails that ended. Every compaction call answers accepted.
func idleAfterFirstTurn(t *testing.T, workDir string, opts ...Option) (h *Runtime, cs *testChatStore, br *fakeBridge, tails *atomic.Int32) {
	t.Helper()
	h, cs, br = newTestHubIn(workDir, opts...)
	// A hub left running carries its prompt goroutines into the next test, which races its package-var seams.
	t.Cleanup(func() { shutdownHub(t, h) })
	br.chunksOnCall = map[string][]string{marotte.MethodPrompt: {"done"}}
	tails = &atomic.Int32{}
	tailHooks(h, func(_ marotte.ChatID, ended bool) {
		if ended {
			tails.Add(1)
		}
	})
	seedQueue(t, cs, "c1")
	runPrompt(t, h, cs, "c1", "m-first")
	waitFor(t, func() bool { return tails.Load() == 1 })
	br.setCallResult(marotte.MethodSessionCompact, json.RawMessage(`{"success":true}`))
	return h, cs, br, tails
}

// tailHooks adds fn to the hub's close tail hooks, which run before each tail's end and once it ended.
func tailHooks(h *Runtime, fn func(chatID marotte.ChatID, ended bool)) {
	prev := h.coord.turns.tailHook
	h.coord.turns.tailHook = func(chatID marotte.ChatID, ended bool) {
		if prev != nil {
			prev(chatID, ended)
		}
		fn(chatID, ended)
	}
}

// busyHub is a chat whose kiro-cli runs with no turn here (a run entry heads its list) until release reports it idle,
// so every send waits on the list behind it.
func busyHub(t *testing.T) (h *Runtime, cs *testChatStore, release func()) {
	t.Helper()
	h, cs, _, release = busyHubIn(t, "/tmp/work")
	return h, cs, release
}

func busyHubIn(t *testing.T, workDir string) (h *Runtime, cs *testChatStore, br *fakeBridge, release func()) {
	t.Helper()
	h, cs, br, _ = idleAfterFirstTurn(t, workDir)
	h.coord.WireTurnActivity("c1", true)
	waitFor(t, func() bool { return slices.Equal(runStates(t, cs, "c1"), []string{"run running"}) })
	return h, cs, br, func() { h.coord.WireTurnActivity("c1", false) }
}

func queueDuring(t *testing.T, h *Runtime, ids ...string) {
	t.Helper()
	for _, id := range ids {
		queueTextDuring(t, h, id, "queued behind the turn")
	}
}

func queueTextDuring(t *testing.T, h *Runtime, id, text string) {
	t.Helper()
	payload, err := json.Marshal(marotte.QueuePromptCommand{Text: text, MessageID: id})
	if err != nil {
		t.Fatal(err)
	}
	rec := postCmd(t, h, marotte.ClientCommand{Type: marotte.CmdQueuePrompt, ChatID: "c1", Payload: payload})
	if rec.Code != http.StatusOK {
		t.Fatalf("queue_prompt %s = %d %s, want 200", id, rec.Code, rec.Body.String())
	}
}

func TestRun_AQueuedRowOpensItsTurnAfterACleanClose(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	br.chunksOnCall = map[string][]string{marotte.MethodPrompt: {"done"}}
	unblock := make(chan struct{})
	br.blockOn = map[string]chan struct{}{marotte.MethodPrompt: unblock}

	postCmd(t, h, marotte.ClientCommand{
		Type: marotte.CmdPrompt, ChatID: "c1", Payload: json.RawMessage(`{"text":"start","message_id":"m-1"}`),
	})
	waitForCall(t, br, marotte.MethodPrompt)
	queueTextDuring(t, h, "m-q1", "then run the tests")
	queueTextDuring(t, h, "m-q2", "then commit")
	close(unblock)

	waitFor(t, func() bool {
		return slices.Equal(promptIDs(t, cs, "c1"), []string{"m-1", "m-q1", "m-q2"}) && len(queuedRows(t, cs, "c1")) == 0
	})
}

// Rows a broken close left wait for the next clean turn end; none is sent by the close itself.
func TestRun_RowsWaitAfterABrokenClose(t *testing.T) {
	t.Parallel()
	h, cs, _, tails := idleAfterFirstTurn(t, "/tmp/work")
	id, _ := h.stagePromptTurn(t, "c1")
	queueTextDuring(t, h, "m-q1", "after this turn")
	h.AbandonInFlightTurn(t.Context(), "c1", id, marotte.StopReasonInterrupted, "the pipe died", "", 0)
	waitFor(t, func() bool { return tails.Load() == 2 })

	if ids := promptIDs(t, cs, "c1"); slices.Contains(ids, "m-q1") {
		t.Errorf("turns opened = %v, want the row still waiting after a broken close", ids)
	}
	if rows := queuedRows(t, cs, "c1"); len(rows) != 1 || rows[0].State != marotte.RunPaused {
		t.Errorf("queue = %+v, want m-q1 paused", rows)
	}
}

// Send now on a row a broken close left waiting sends it at once, ahead of the other waiting rows.
func TestRun_SendNowOnAnIdleChatSendsTheRowAtOnce(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
	seedQueue(t, cs, "c1",
		marotte.QueuedPrompt{ID: "m-q1", Text: "first"},
		marotte.QueuedPrompt{ID: "m-q2", Text: "second"},
	)

	rec := postCmd(t, h, marotte.ClientCommand{
		Type: marotte.CmdSendQueuedNow, ChatID: "c1", Payload: json.RawMessage(`{"message_id":"m-q2"}`),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("send_queued_now = %d %s", rec.Code, rec.Body.String())
	}

	waitFor(t, func() bool { return slices.Contains(promptIDs(t, cs, "c1"), "m-q2") && !h.coord.turns.live("c1") })
	if ids := promptIDs(t, cs, "c1"); ids[1] != "m-q2" {
		t.Errorf("turns opened = %v, want m-q2 sent at once", ids)
	}
}

// Messages queued while kiro-cli runs with no turn here open no turn under it, then go after it, one per turn in the
// order they were queued.
func TestRun_RowsQueuedDuringKiroCLIsRunGoAfterItOneATurn(t *testing.T) {
	t.Parallel()
	h, cs, release := busyHub(t)
	queueDuring(t, h, "m-q1", "m-q2")
	if ids := promptIDs(t, cs, "c1"); !slices.Equal(ids, []string{"m-first"}) {
		t.Fatalf("turns opened while kiro-cli ran = %v, want none", ids)
	}

	release()

	waitFor(t, func() bool {
		return slices.Equal(promptIDs(t, cs, "c1"), []string{"m-first", "m-q1", "m-q2"}) &&
			len(queuedRows(t, cs, "c1")) == 0 && !h.coord.turns.live("c1")
	})
}

// A prompt that reaches the server while kiro-cli runs with no turn here joins the list behind it and answers queued.
func TestRun_APromptDuringKiroCLIsRunIsQueuedBehindIt(t *testing.T) {
	t.Parallel()
	h, cs, release := busyHub(t)

	rec := postCmd(t, h, promptCmd("m-p1", "what changed?"))
	if got := ackAs(t, rec); got != "queued" {
		t.Errorf("prompt during kiro-cli's run answered %s, want queued", got)
	}
	if rows := queuedRows(t, cs, "c1"); len(rows) != 1 || rows[0].ID != "m-p1" || rows[0].Row.Text != "what changed?" {
		t.Errorf("queue = %+v, want the prompt as its one row", rows)
	}

	release()

	waitFor(t, func() bool {
		return slices.Equal(promptIDs(t, cs, "c1"), []string{"m-first", "m-p1"}) && len(queuedRows(t, cs, "c1")) == 0
	})
}

// Send now on a row waiting behind kiro-cli's run opens no turn under it, and the row goes first once the run ends.
func TestRun_SendNowDuringKiroCLIsRunSendsTheRowFirstAfterIt(t *testing.T) {
	t.Parallel()
	h, cs, release := busyHub(t)
	queueDuring(t, h, "m-q1", "m-q2")

	rec := postCmd(t, h, marotte.ClientCommand{
		Type: marotte.CmdSendQueuedNow, ChatID: "c1", Payload: json.RawMessage(`{"message_id":"m-q2"}`),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("send_queued_now during kiro-cli's run = %d %s", rec.Code, rec.Body.String())
	}
	if ids := promptIDs(t, cs, "c1"); !slices.Equal(ids, []string{"m-first"}) {
		t.Errorf("turns opened while kiro-cli ran = %v, want none", ids)
	}

	release()

	waitFor(t, func() bool {
		return slices.Equal(promptIDs(t, cs, "c1"), []string{"m-first", "m-q2", "m-q1"}) && len(queuedRows(t, cs, "c1")) == 0
	})
}

// A message past the draft cap sent during kiro-cli's run is queued behind it and goes when the run ends.
func TestRun_ARowPastTheDraftCapQueuesBehindKiroCLIsRun(t *testing.T) {
	t.Parallel()
	h, cs, release := busyHub(t)
	long := strings.Repeat("x", marotte.MaxDraftBytes+1)

	queueTextDuring(t, h, "m-long", long)
	if rows := queuedRows(t, cs, "c1"); len(rows) != 1 || rows[0].Row.Text != long {
		t.Fatalf("queue holds %d rows, want the long message as its one row", len(rows))
	}
	release()

	waitFor(t, func() bool {
		return slices.Equal(promptIDs(t, cs, "c1"), []string{"m-first", "m-long"}) && len(queuedRows(t, cs, "c1")) == 0
	})
}

// A context reference in a row queued behind kiro-cli's run is resolved when its turn opens, as a prompt's is.
func TestRun_ARowBehindKiroCLIsRunResolvesAContextReference(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("remember the milk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, cs, br, release := busyHubIn(t, dir)
	const token = "#[[file:notes.txt]]"

	queueTextDuring(t, h, "m-ref", "read "+token)
	release()

	waitFor(t, func() bool { return slices.Contains(promptIDs(t, cs, "c1"), "m-ref") && !h.coord.turns.live("c1") })
	blocks, _ := br.paramsFor(marotte.MethodPrompt)[marotte.KeyPrompt].([]map[string]any)
	resolved := slices.ContainsFunc(blocks, func(b map[string]any) bool {
		res, ok := b["resource"].(map[string]any)
		text, _ := res["text"].(string)
		return ok && res["uri"] == token && strings.Contains(text, "remember the milk")
	})
	if !resolved {
		t.Errorf("prompt blocks = %v, want a resource block for %s with the file's text", blocks, token)
	}
}

// A steer-facts read the list has already passed (an older sequence, read before lc.mu) changes nothing: its count
// of no end owed would let a held close's take go while an end is still owed. Sequence 0 is the process's first facts
// state, so it is older than 1.
func TestRunFactsChanged_AnOlderReadKeepsTheEndOwed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		newer, older uint64
	}{
		{name: "two then one", newer: 2, older: 1},
		{name: "one then zero", newer: 1, older: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, cs, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			seedChat(t, cs, "c1")
			h.insertBridgeNow("c1", testBridge(br, bridgeReady))
			lc, ok := h.coord.turns.lookup("c1")
			if !ok {
				t.Fatal("setup: the chat has no lifecycle")
			}
			var (
				mu    sync.Mutex
				ends  int
				facts uint64
			)
			h.coord.steerFacts = func(marotte.ChatID) (int, uint64) {
				mu.Lock()
				defer mu.Unlock()
				return ends, facts
			}
			read := func(n int, seq uint64) {
				mu.Lock()
				ends, facts = n, seq
				mu.Unlock()
				h.coord.runFactsChanged("c1")
			}

			read(1, tc.newer)
			read(0, tc.older)

			lc.mu.Lock()
			owed := lc.run.endsOwed
			lc.mu.Unlock()
			if !owed {
				t.Error("no end owed after an older read: the newer read's end is still owed")
			}
		})
	}
}

// steerFixture is c1 holding sess in a person's running turn, with kiro-cli queuing every steer; steered reports each
// chat steer's acceptance once its send returned, and superseded each supersede call once it returned.
func steerFixture(t *testing.T) (h *Runtime, sess *orderedSession, steered chan bool, superseded chan []askRef) {
	t.Helper()
	h, sess = cancelFixture(t)
	sess.setCallResult(marotte.MethodSessionSteer, json.RawMessage(`{"queued":true}`))
	id, _ := h.stagePromptTurn(t, "c1")
	h.translateACPEvent("c1", h.originOf("c1"), newPromptTurnStartMsg(id))
	steered, superseded = make(chan bool, 4), make(chan []askRef, 4)
	send, supersede := h.coord.sendEntrySteer, h.coord.supersedeAsks
	h.coord.sendEntrySteer = func(ctx context.Context, chatID marotte.ChatID, s *command.EntrySteer) (string, bool) {
		refuse, accepted := send(ctx, chatID, s)
		steered <- accepted
		return refuse, accepted
	}
	h.coord.supersedeAsks = func(ctx context.Context, chatID marotte.ChatID, refs []askRef) {
		supersede(ctx, chatID, refs)
		superseded <- refs
	}
	return h, sess, steered, superseded
}

// steerAndSettle posts a person's steer and waits for its supersede to return.
func steerAndSettle(t *testing.T, h *Runtime, superseded chan []askRef) {
	t.Helper()
	if code := postSteer(t, h, "m-steer", "use the other fixture"); code != http.StatusOK {
		t.Fatalf("Setup: steer = %d, want 200", code)
	}
	select {
	case <-superseded:
	case <-time.After(2 * time.Second):
		t.Fatal("the accepted steer superseded nothing")
	}
}

// addPermissionAsk files payload as KAS's permission request acpID on c1.
func addPermissionAsk(t *testing.T, h *Runtime, origin acpResponder, acpID int64, payload marotte.PermissionNeededPayload) int64 {
	t.Helper()
	evt := marotte.NewEvent(marotte.EventPermissionNeeded, "c1", payload)
	return requestIDOf(t, h.bus.pendingPerms.add(acpID, fmt.Sprintf("pr-%d", acpID), evt, origin))
}

var steerToolAsk = marotte.PermissionNeededPayload{
	Options: []marotte.PermissionOption{
		{OptionID: "once", Kind: "allow_once"}, {OptionID: "reject", Kind: "reject_once"},
	},
	RejectionNote: marotte.RejectionNoteReason,
}

func TestSteerEntry_APersonsAcceptedSteerDeclinesTheOpenPermissionWithTheSteerNote(t *testing.T) {
	t.Parallel()
	h, sess, _, superseded := steerFixture(t)
	askID := addPermissionAsk(t, h, sess, 7, steerToolAsk)
	head := h.bus.fanout.Position().Head

	steerAndSettle(t, h, superseded)

	got, ok := sess.responseTo(7)
	want := marotte.PermissionOutcomeWithRejectionReason("reject", steerRejectionReason)
	if !ok || !reflect.DeepEqual(got.result, want) {
		t.Errorf("answer to request 7 = %+v (sent %v), want the one-shot reject carrying the steer's note", got, ok)
	}
	if !strings.Contains(steerRejectionReason, "sent a message") {
		t.Errorf("steer note = %q, want it to tell the agent a message follows", steerRejectionReason)
	}
	if ids := pendingAskIDs(t, h); len(ids) != 0 {
		t.Errorf("asks pending = %v, want none", ids)
	}
	wantSettled := marotte.DecisionSettledPayload{RequestID: wirenum.Int64(askID), Kind: marotte.DecisionKindPermission, SettledBy: marotte.SettledBySteer}
	if got := settledEvents(t, bufferedSince(h, head)); len(got) != 1 || got[0] != wantSettled {
		t.Errorf("decision_settled = %+v, want exactly [%+v]", got, wantSettled)
	}
}

func TestSteerEntry_SupersedeAnswersEachKind(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		file func(t *testing.T, h *Runtime, sess *orderedSession) int64
		kind marotte.DecisionKind
		want any
	}{
		"permission with a reason note": {
			file: func(t *testing.T, h *Runtime, sess *orderedSession) int64 {
				return addPermissionAsk(t, h, sess, 7, steerToolAsk)
			},
			kind: marotte.DecisionKindPermission,
			want: marotte.PermissionOutcomeWithRejectionReason("reject", steerRejectionReason),
		},
		"plan approval": {
			file: func(t *testing.T, h *Runtime, sess *orderedSession) int64 {
				p := steerToolAsk
				p.RejectionNote = marotte.RejectionNotePlanEdits
				return addPermissionAsk(t, h, sess, 7, p)
			},
			kind: marotte.DecisionKindPermission,
			want: marotte.PermissionOutcomeSelected("reject"),
		},
		"permission with no reject_once": {
			file: func(t *testing.T, h *Runtime, sess *orderedSession) int64 {
				return addPermissionAsk(t, h, sess, 7, marotte.PermissionNeededPayload{
					Options: []marotte.PermissionOption{{OptionID: "once", Kind: "allow_once"}},
				})
			},
			kind: marotte.DecisionKindPermission,
			want: marotte.PermissionOutcomeCancelled(),
		},
		"elicitation": {
			file: func(t *testing.T, h *Runtime, sess *orderedSession) int64 {
				return addAsk(t, h, sess, marotte.EventElicitationNeeded, 7, "")
			},
			kind: marotte.DecisionKindElicitation,
			want: marotte.ElicitationResult{Action: marotte.ElicitationActionCancel},
		},
		"user_input": {
			file: func(t *testing.T, h *Runtime, sess *orderedSession) int64 {
				return addAsk(t, h, sess, marotte.EventUserInputNeeded, 7, "")
			},
			kind: marotte.DecisionKindUserInput,
			want: marotte.UserInputSkipped(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, sess, _, superseded := steerFixture(t)
			askID := tc.file(t, h, sess)
			head := h.bus.fanout.Position().Head

			steerAndSettle(t, h, superseded)

			if got, ok := sess.responseTo(7); !ok || !reflect.DeepEqual(got.result, tc.want) {
				t.Errorf("answer to request 7 = %+v (sent %v), want %+v", got, ok, tc.want)
			}
			want := marotte.DecisionSettledPayload{RequestID: wirenum.Int64(askID), Kind: tc.kind, SettledBy: marotte.SettledBySteer}
			if got := settledEvents(t, bufferedSince(h, head)); len(got) != 1 || got[0] != want {
				t.Errorf("decision_settled = %+v, want exactly [%+v]", got, want)
			}
		})
	}
}

// A turn approval's reject restores every staged write, so a steer never answers one.
func TestSteerEntry_ATurnApprovalStaysOpen(t *testing.T) {
	t.Parallel()
	for name, files := range map[string][]marotte.ApprovalFile{
		"with files": {{Path: "main.go", ActionID: "a1"}},
		"empty list": {},
		"no list":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, sess, _, superseded := steerFixture(t)
			review := steerToolAsk
			review.RejectionNote = ""
			review.TurnApproval = true
			review.Files = files
			askID := addPermissionAsk(t, h, sess, 7, review)

			steerAndSettle(t, h, superseded)

			if got := sess.written(); slices.Contains(got, "respond:7") {
				t.Errorf("frames written = %v, want no answer to the turn approval", got)
			}
			if ids := pendingAskIDs(t, h); !slices.Equal(ids, []int64{askID}) {
				t.Errorf("asks pending = %v, want the turn approval [%d]", ids, askID)
			}
		})
	}
}

// An ask the agent opens while the steer is in flight may be its answer to the steer: it waits for the person.
func TestSteerEntry_AnAskOpenedAfterTheSendStaysOpen(t *testing.T) {
	t.Parallel()
	h, sess, _, superseded := steerFixture(t)
	addPermissionAsk(t, h, sess, 7, steerToolAsk)
	var later int64
	sess.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method == marotte.MethodSessionSteer {
			later = addPermissionAsk(t, h, sess, 8, steerToolAsk)
		}
		return nil, nil, false
	})

	steerAndSettle(t, h, superseded)

	got := sess.written()
	if !slices.Contains(got, "respond:7") || slices.Contains(got, "respond:8") {
		t.Errorf("frames written = %v, want the ask open at the send answered and the later one not", got)
	}
	if ids := pendingAskIDs(t, h); !slices.Equal(ids, []int64{later}) {
		t.Errorf("asks pending = %v, want the later ask [%d]", ids, later)
	}
}

// Only a person's words that reached the turn decline a card: not a program's, nor a steer kiro-cli refused,
// dropped or never got.
func TestSteerEntry_ADoorOrRefusedOrDroppedSteerLeavesTheCard(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		arm          func(h *Runtime, sess *orderedSession, steered chan bool)
		send         func(t *testing.T, h *Runtime)
		wantAccepted bool
	}{
		"door": {
			send: func(t *testing.T, h *Runtime) {
				if _, err := h.dispatcher.Notify(t.Context(), "c1", "1 new; run grelot inbox",
					&marotte.Caller{Label: "grelot"}, command.NotifyOptions{}); err != nil {
					t.Fatalf("Setup: notify: %v", err)
				}
			},
			wantAccepted: true,
		},
		"refused": {
			arm: func(h *Runtime, _ *orderedSession, steered chan bool) {
				h.coord.sendEntrySteer = func(context.Context, marotte.ChatID, *command.EntrySteer) (string, bool) {
					steered <- false
					return command.SteerRefuseFull, false
				}
			},
		},
		"dropped": {
			arm: func(_ *Runtime, sess *orderedSession, _ chan bool) {
				sess.setCallResult(marotte.MethodSessionSteer, json.RawMessage(`{"queued":false,"dropped":"epoch_changed"}`))
			},
		},
		"failed call": {
			arm: func(_ *Runtime, sess *orderedSession, _ chan bool) {
				sess.setCallErr(marotte.MethodSessionSteer, errors.New("kas gone"))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, sess, steered, superseded := steerFixture(t)
			if tc.arm != nil {
				tc.arm(h, sess, steered)
			}
			askID := addPermissionAsk(t, h, sess, 7, steerToolAsk)
			if tc.send != nil {
				tc.send(t, h)
			} else if code := postSteer(t, h, "m-steer", "use the other fixture"); code != http.StatusOK {
				t.Fatalf("Setup: steer = %d, want 200", code)
			}
			select {
			case accepted := <-steered:
				if accepted != tc.wantAccepted {
					t.Fatalf("Setup: kiro-cli's reply read as accepted = %v, want %v", accepted, tc.wantAccepted)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Setup: the steer was never sent")
			}
			select {
			case refs := <-superseded:
				t.Errorf("supersede ran over %v, want none", refs)
			case <-time.After(100 * time.Millisecond):
			}
			if ids := pendingAskIDs(t, h); !slices.Equal(ids, []int64{askID}) {
				t.Errorf("asks pending = %v, want the card still open [%d]", ids, askID)
			}
		})
	}
}

// The person answered the card before the supersede claimed it: that answer stands, once.
func TestSteerEntry_ACardAnswerClaimedFirstWins(t *testing.T) {
	t.Parallel()
	h, sess, _, superseded := steerFixture(t)
	askID := addPermissionAsk(t, h, sess, 7, steerToolAsk)
	head := h.bus.fanout.Position().Head
	sess.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != marotte.MethodSessionSteer {
			return nil, nil, false
		}
		reply, ok := h.bus.TakePendingPerm("c1", askID, marotte.DecisionKindPermission, marotte.SettledByUser)
		if !ok {
			t.Error("Setup: the card was not pending for the person to claim")
			return nil, nil, false
		}
		if _, err := reply.Respond(t.Context(), marotte.PermissionOutcomeSelected("once")); err != nil {
			t.Errorf("Setup: the person's answer: %v", err)
		}
		return nil, nil, false
	})

	steerAndSettle(t, h, superseded)

	var answers int
	for _, f := range sess.written() {
		if f == "respond:7" {
			answers++
		}
	}
	if answers != 1 {
		t.Errorf("answers to request 7 = %d, want the person's one", answers)
	}
	if got, _ := sess.responseTo(7); !reflect.DeepEqual(got.result, marotte.PermissionOutcomeSelected("once")) {
		t.Errorf("answer to request 7 = %+v, want the person's allow", got.result)
	}
	want := marotte.DecisionSettledPayload{RequestID: wirenum.Int64(askID), Kind: marotte.DecisionKindPermission, SettledBy: marotte.SettledByUser}
	if got := settledEvents(t, bufferedSince(h, head)); len(got) != 1 || got[0] != want {
		t.Errorf("decision_settled = %+v, want exactly [%+v]", got, want)
	}
}

// A chat steer answers the asks a Stop answers: a launched run's step asks are not the chat's.
func TestSteerEntry_StepAsksStayOpenOnAChatSteer(t *testing.T) {
	t.Parallel()
	h, sess, _, superseded := steerFixture(t)
	addPermissionAsk(t, h, sess, 7, steerToolAsk)
	stepAsk := steerToolAsk
	stepAsk.RunID, stepAsk.NodeID = "wf_1", "review"
	step := addPermissionAsk(t, h, sess, 8, stepAsk)

	steerAndSettle(t, h, superseded)

	if got := sess.written(); !slices.Equal(got, []string{"respond:7"}) {
		t.Errorf("frames written = %v, want only the chat's own ask answered", got)
	}
	if ids := pendingAskIDs(t, h); !slices.Equal(ids, []int64{step}) {
		t.Errorf("asks pending = %v, want the step's [%d]", ids, step)
	}
}
