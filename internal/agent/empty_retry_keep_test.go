package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// keptRetryHub opens chat c1 on sess-1 with a prompt in flight, its session/prompt held until the returned gate
// closes, and returns sess-1's fake.
func keptRetryHub(t *testing.T) (h *Runtime, cs *testChatStore, fakes *doorFakes, first *fakeBridge, gate chan struct{}) {
	t.Helper()
	gate = make(chan struct{})
	h, cs, fakes = lostRecordHub(t, func(b *fakeBridge) {
		if b.sessionID == "sess-1" {
			b.blockOn = map[string]chan struct{}{marotte.MethodPrompt: gate}
		}
	})
	seedChat(t, cs, "c1")
	if rec := postCmd(t, h, marotte.ClientCommand{
		Type: marotte.CmdPrompt, ChatID: "c1",
		Payload: json.RawMessage(`{"text":"hi","message_id":"m-1"}`),
	}); rec.Code != http.StatusOK {
		t.Fatalf("prompt ack = %d, body %s", rec.Code, rec.Body.String())
	}
	for deadline := time.Now().Add(awaitPatience); first == nil; time.Sleep(time.Millisecond) {
		if doors, _ := fakes.doors(); len(doors) > 0 {
			first = doors[0]
		} else if time.Now().After(deadline) {
			t.Fatal("the first session never opened")
		}
	}
	waitForCall(t, first, marotte.MethodPrompt)
	return h, cs, fakes, first, gate
}

// endEmpty ends first's turn with no output, which starts the empty-turn retry.
func endEmpty(first *fakeBridge, gate chan struct{}) {
	first.deliver(first.promptTurnStartMsg())
	first.deliver(newSessionInfoMsg(map[string]any{"kind": "user_message_id_assigned", "userMessageId": "kas-1"}))
	first.deliver(newTurnEndMsg("end_turn"))
	close(gate)
}

// promptsOn counts the session/prompt calls every fake that ran session made.
func promptsOn(fakes *doorFakes, session string) int {
	fakes.mu.Lock()
	made := append([]*fakeBridge(nil), fakes.made...)
	fakes.mu.Unlock()
	n := 0
	for _, b := range made {
		b.mu.Lock()
		sid := b.sessionID
		b.mu.Unlock()
		if sid != session {
			continue
		}
		for _, m := range b.callLog() {
			if m == marotte.MethodPrompt {
				n++
			}
		}
	}
	return n
}

// wantRetryKeptOn waits for the empty turn's retry to settle and fails t unless the chat still names session, with no
// session/new door and no context_reset.
func wantRetryKeptOn(t *testing.T, cs *testChatStore, fakes *doorFakes, session string) {
	t.Helper()
	for deadline := time.Now().Add(awaitPatience); ; time.Sleep(time.Millisecond) {
		if chatRecord(t, cs, "c1").ACPSessionID != session || promptsOn(fakes, session) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the empty turn's retry never settled")
		}
	}
	if rec := chatRecord(t, cs, "c1"); rec.ACPSessionID != session {
		t.Errorf("chat runs %q (prior %v), want %q kept: a run launched from it would be cut off", rec.ACPSessionID,
			rec.PriorACPSessionIDs, session)
	}
	if _, loads := fakes.doors(); len(loads) > 1 && !loads[1] {
		t.Errorf("doors (load?) = %v, want no session/new", loads)
	}
	if got := contextResets(t, cs, "c1"); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}
}

// A run_start queued on the session as the refresh releases it is leased only once the forward drains it, after the
// refresh's live-run check, so the check must be made again before the record leaves the session.
func TestPromptTurn_AnEmptyTurnWhoseForwardHeldARunStartKeepsItsSession(t *testing.T) {
	t.Parallel()
	_, cs, fakes, first, gate := keptRetryHub(t)
	first.mu.Lock()
	first.beforeRelease = func() {
		first.deliver(runNotif(methodWFRunStart, map[string]any{
			"workflowId": "wf_1", "workflowName": "r", "parentSessionId": "sess-1",
		}))
	}
	first.mu.Unlock()

	endEmpty(first, gate)

	wantRetryKeptOn(t, cs, fakes, "sess-1")
}

// kiro-cli ends the background jobs of a session it closes, so the retry stays on a session that runs one.
func TestPromptTurn_AnEmptyTurnWithABackgroundJobKeepsItsSession(t *testing.T) {
	t.Parallel()
	_, cs, fakes, first, gate := keptRetryHub(t)
	first.deliver(&marotte.RPCResponse{Method: methodKiroJobUpdate, Params: mustJSON(t, map[string]any{
		"sessionId": "sess-1", "id": "job-1", "kind": "shell", "description": "npm run build", "status": "running",
	})})

	endEmpty(first, gate)

	wantRetryKeptOn(t, cs, fakes, "sess-1")
}

// A launch holding the chat's session to create a run on it has no lease yet, and the refresh must not move the
// chat off the session the launch is creating its run on.
func TestPromptTurn_AnEmptyTurnDuringALaunchOnTheChatKeepsItsSession(t *testing.T) {
	t.Parallel()
	h, cs, fakes, first, gate := keptRetryHub(t)
	seat, err := h.runs.openChatSeat(t.Context(), t.Context(), "c1", h.runs.coord.turns.gates.stamp())
	if err != nil {
		t.Fatalf("Setup: the launch's seat: %v", err)
	}
	t.Cleanup(seat.release)

	endEmpty(first, gate)

	wantRetryKeptOn(t, cs, fakes, "sess-1")
}

// A door opened while the refresh releases the empty turn's session must not load the session the chat is leaving.
func TestPromptTurn_ADoorDuringAnEmptyTurnsRefreshOpensTheNextSession(t *testing.T) {
	t.Parallel()
	h, cs, _, first, gate := keptRetryHub(t)
	opened := make(chan marotte.SessionID, 1)
	first.mu.Lock()
	first.onRelease = func() {
		go func() {
			sb, err := h.coord.openReleased(t.Context(), "c1", "")
			if err != nil {
				opened <- ""
				return
			}
			opened <- sb.SessionID()
		}()
		// The door must wait at the chat's gate until the refresh detaches the record; one that skips it reads sess-1.
		if !reachedIn("TestPromptTurn_ADoorDuringAnEmptyTurnsRefreshOpensTheNextSession", "lifecycleAt") {
			t.Error("the door opened during the refresh never waited at the chat's gate")
		}
	}
	first.mu.Unlock()

	endEmpty(first, gate)

	var got marotte.SessionID
	select {
	case got = <-opened:
	case <-time.After(awaitPatience):
		t.Fatal("the door opened during the refresh never answered")
	}
	if got == "" || got == "sess-1" {
		t.Errorf("the door during the refresh opened %q, want a session after the one the chat left (sess-1)", got)
	}
	if rec := chatRecord(t, cs, "c1"); rec.ACPSessionID == "sess-1" {
		t.Errorf("chat still names %q, the session its empty turn left", rec.ACPSessionID)
	}
}

// The run a launch under way during the refresh creates is driven from the session the chat kept.
func TestPromptTurn_ARunLaunchedDuringAnEmptyTurnsRefreshIsDrivenFromItsSession(t *testing.T) {
	t.Parallel()
	h, cs, fakes, first, gate := keptRetryHub(t)
	seat, err := h.runs.openChatSeat(t.Context(), t.Context(), "c1", h.runs.coord.turns.gates.stamp())
	if err != nil {
		t.Fatalf("Setup: the launch's seat: %v", err)
	}

	endEmpty(first, gate)
	wantRetryKeptOn(t, cs, fakes, "sess-1")
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: "sess-1"})
	seat.release()

	host, release, err := h.runs.ensureResident(t.Context(), "wf_1")
	if release != nil {
		defer release()
	}
	if err != nil || host.sb.SessionID() != "sess-1" {
		t.Errorf("the run's verb = (%v, %v), want it driven from sess-1", host, err)
	}
	if rec := chatRecord(t, cs, "c1"); rec.ACPSessionID != "sess-1" {
		t.Errorf("chat runs %q, want it back on the run's launching session sess-1", rec.ACPSessionID)
	}
}

// The refresh reads the run inventory before it holds the chat's gate: a run list kiro-cli is slow to answer must not
// hold every admission on the chat.
func TestPromptTurn_AnEmptyTurnsRunInventoryReadHoldsNoAdmission(t *testing.T) {
	t.Parallel()
	h, _, _, first, gate := keptRetryHub(t)
	release := holdCall(t, fakeSourceOf(t, h).lane, methodKiroWorkflowList)

	endEmpty(first, gate)
	parkedIn(t, "refreshForRetry", "listRaw")

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if waited, err := h.coord.AwaitNoClose(ctx, "c1"); err != nil {
		t.Errorf("AwaitNoClose during the refresh's run list = (waited %v, %v), want the chat's gate free", waited, err)
	}
	release()
}
