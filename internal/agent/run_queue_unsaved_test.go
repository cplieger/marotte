package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A message is taken in only once the chat's record holds it. While the record cannot be written, a send that would wait
// is refused, so the page keeps the words, and nothing of it is sent later.
func TestSubmit_AMessageThatCannotBeSavedIsRefused(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, kind, payload string }{
		{"a prompt that queues", string(marotte.CmdPrompt), `{"text":"later","message_id":"m-late","interrupt_mode":"queue"}`},
		{"a prompt that steers", string(marotte.CmdPrompt), `{"text":"later","message_id":"m-late","interrupt_mode":"steer"}`},
		{"a follow-up", string(marotte.CmdQueuePrompt), `{"text":"later","message_id":"m-late"}`},
		{"a steer", string(marotte.CmdSteer), `{"text":"later","message_id":"m-late"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
			turnID, _ := h.stagePromptTurn(t, "c1")
			testsupport.ChatSQL(t, cs.Dir(), `create trigger full before update on chats begin select raise(abort, 'disk full'); end`)

			rec := postCmd(t, h, marotte.ClientCommand{Type: marotte.CommandType(tc.kind), ChatID: "c1", Payload: json.RawMessage(tc.payload)})

			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "could not save this message") {
				t.Errorf("answer = %d %s, want a 500 that says the message was not saved", rec.Code, rec.Body.String())
			}
			testsupport.ChatSQL(t, cs.Dir(), `drop trigger full`)
			if view := h.coord.RunView(t.Context(), "c1"); strings.Contains(string(mustJSON(t, view)), "m-late") {
				t.Errorf("the run list still holds the refused message: %s", mustJSON(t, view))
			}
			endTurn(t, h, "c1", turnID)
			staysFalse(t, 300*time.Millisecond, func() bool {
				return slices.Contains(promptIDs(t, cs, "c1"), "m-late") || steerWrites(br) != 0
			}, "the refused message was sent all the same")
		})
	}
}

// The page sends a message again under its id when the answer was lost. One that was taken in before stays, also while the
// list cannot be saved any more.
func TestSubmit_ASavedMessageSentAgainStaysWhileNothingCanBeSaved(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
	turnID, _ := h.stagePromptTurn(t, "c1")
	send := marotte.ClientCommand{Type: marotte.CmdQueuePrompt, ChatID: "c1", Payload: json.RawMessage(`{"text":"later","message_id":"m-late"}`)}
	if rec := postCmd(t, h, send); rec.Code != http.StatusOK {
		t.Fatalf("Setup: the first send = %d %s", rec.Code, rec.Body)
	}
	fault := errors.New("disk full")
	cs.mutateFault.Store(&fault)
	lc, _ := h.coord.turns.lookup("c1")
	lc.mu.Lock()
	lc.run.dirty = true // as after another change of the list that could not be saved
	lc.mu.Unlock()

	if rec := postCmd(t, h, send); rec.Code != http.StatusOK {
		t.Errorf("the same send again = %d %s, want it taken in as before", rec.Code, rec.Body)
	}
	cs.mutateFault.Store(nil)
	h.translateACPEvent("c1", h.originOf("c1"), newChunkMsg("an answer"))
	endTurn(t, h, "c1", turnID)
	waitFor(t, func() bool { return slices.Contains(promptIDs(t, cs, "c1"), "m-late") })
}

// A row taken in long ago is not steered into the turn while the list cannot be saved: a restart would find it waiting and
// send it a second time. It goes back to waiting.
func TestFlushRun_AWaitingRowIsNotSteeredWhileTheListCannotBeSaved(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
	h.stagePromptTurn(t, "c1")
	var offered atomic.Int32
	h.coord.sendEntrySteer = func(context.Context, marotte.ChatID, *command.EntrySteer) (string, bool) {
		offered.Add(1)
		return "", true
	}
	lc, ok := h.coord.turns.lookup("c1")
	if !ok {
		t.Fatal("Setup: the chat has no run list")
	}
	fault := errors.New("disk full")
	cs.mutateFault.Store(&fault)
	defer cs.mutateFault.Store(nil)

	lc.mu.Lock()
	e := &runEntry{
		id: "m-old", kind: marotte.RunKindRow, origin: marotte.RunFromPrompt, state: marotte.RunOffered, offer: 1,
		row: &marotte.QueuedPrompt{ID: "m-old", Text: "look at the tests too"},
	}
	lc.run.insertPending(e)
	lc.run.fx.steer = append(lc.run.fx.steer, e)
	lc.flushRunLocked()
	state := e.state
	lc.mu.Unlock()

	if state != marotte.RunPending {
		t.Errorf("the row is %s, want it waiting again", state)
	}
	staysFalse(t, 100*time.Millisecond, func() bool { return offered.Load() != 0 }, "the row was steered although the list was not saved")
}
