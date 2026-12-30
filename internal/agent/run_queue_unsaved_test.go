package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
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

// A refused message changes nothing: a row the reader's stop holds stays held, a prompt that is owed to a sign-in stays
// owed, and the list the page draws is the same.
func TestSubmit_ARefusedMessageLeavesTheListAsItWas(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
	h.stagePromptTurn(t, "c1")
	lc, _ := h.coord.turns.lookup("c1")
	lc.mu.Lock()
	lc.run.insertPending(&runEntry{
		id: "m-held", kind: marotte.RunKindRow, origin: marotte.RunFromQueue, state: marotte.RunPaused, pausedBy: 7,
		row: &marotte.QueuedPrompt{ID: "m-held", Text: "held by the stop"},
	})
	owed := &owedResend{}
	lc.run.owed = owed
	before := lc.run.project()
	lc.mu.Unlock()
	fault := errors.New("disk full")
	cs.mutateFault.Store(&fault)

	rec := postCmd(t, h, marotte.ClientCommand{
		Type: marotte.CmdPrompt, ChatID: "c1", Payload: json.RawMessage(`{"text":"later","message_id":"m-late","interrupt_mode":"queue"}`),
	})
	cs.mutateFault.Store(nil)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("answer = %d %s, want the message refused", rec.Code, rec.Body)
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if after := lc.run.project(); !reflect.DeepEqual(after, before) {
		t.Errorf("the list after the refusal = %+v, want %+v", after, before)
	}
	if lc.run.owed != owed {
		t.Error("the refused message took the place of a prompt that is still owed")
	}
}

// In a chat that rests, a message is taken at once. One that cannot be saved gives the chat back, so the next one is
// answered, and a rule's prompt leaves no mark on the pace of the turns marotte starts by itself.
func TestSubmit_ARefusedFirstMessageLeavesTheChatFree(t *testing.T) {
	t.Parallel()
	person := func(t *testing.T, h *Runtime, id string) bool {
		return postCmd(t, h, marotte.ClientCommand{
			Type: marotte.CmdPrompt, ChatID: "c1", Payload: json.RawMessage(`{"text":"look","message_id":"` + id + `"}`),
		}).Code == http.StatusOK
	}
	rule := func(t *testing.T, h *Runtime, _ string) bool {
		_, err := h.dispatcher.Notify(t.Context(), "c1", "look", &marotte.Caller{
			Kind: marotte.CallerKindRule, Label: "Tidy", Rule: "r1", Event: "every:t1:1", Depth: 1,
		}, command.NotifyOptions{})
		return err == nil
	}
	for name, send := range map[string]func(*testing.T, *Runtime, string) bool{"a person's": person, "a rule's": rule} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
			fault := errors.New("disk full")
			cs.mutateFault.Store(&fault)
			if send(t, h, "m-lost") {
				t.Error("the message was taken in although it could not be saved")
			}
			cs.mutateFault.Store(nil)
			if ok, at := h.coord.turns.gate.check("another chat's rule"); !ok {
				t.Errorf("another chat's rule waits until %v for a turn that never started", at)
			}

			if !person(t, h, "m-next") {
				t.Error("the next message was refused although it can be saved")
			}
			waitFor(t, func() bool { return slices.Equal(promptIDs(t, cs, "c1"), []string{"m-first", "m-next"}) })
		})
	}
}

// Another program's newer message takes the place of its older one that still waits. While it cannot be saved it is
// refused, and the older one is sent.
func TestSubmit_ANewerWakeThatCannotBeSavedLeavesTheOlderOne(t *testing.T) {
	t.Parallel()
	s, _, _ := steerOpsHub(t)
	id, _ := s.h.stagePromptTurn(t, "c1")
	s.h.translateACPEvent("c1", s.h.originOf("c1"), newPromptTurnStartMsg(id))
	queueTextDuring(t, s.h, "m-user", "then run the tests")
	if err := wakeWith(t, s.h, "c1", "1 new; run grelot inbox"); err != nil {
		t.Fatalf("Setup: first wake = %v, want accepted", err)
	}
	cs := s.h.chatStore.(*testChatStore)
	fault := errors.New("disk full")
	cs.mutateFault.Store(&fault)

	err := wakeWith(t, s.h, "c1", "2 new; run grelot inbox")

	cs.mutateFault.Store(nil)
	if err == nil {
		t.Error("the newer wake was taken in although it could not be saved")
	}
	if _, texts := grelotRows(s.h, "c1"); !slices.Equal(texts, []string{"1 new; run grelot inbox"}) {
		t.Errorf("waiting = %q, want the older wake alone", texts)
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

// Unread messages go out as one prompt. Until its turn is open, the chat's record holds each of them, and afterwards none:
// a crash on either side loses no words and sends none twice.
func TestFlushRun_TheRecordHoldsEveryRowOfAJoinedPromptUntilItsTurnOpens(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
	stored := func() (ids []string) {
		c, _, err := cs.Lookup(t.Context(), "c1")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range c.Run {
			if e.Turn == "" {
				ids = append(ids, e.ID)
			}
		}
		return ids
	}
	launch := h.coord.launchEntry
	taken, goOn := make(chan []string, 1), make(chan struct{})
	h.coord.launchEntry = func(ctx context.Context, chatID marotte.ChatID, l *command.EntryLaunch) (string, error) {
		taken <- stored()
		<-goOn
		return launch(ctx, chatID, l)
	}
	lc, ok := h.coord.turns.lookup("c1")
	if !ok {
		t.Fatal("Setup: the chat has no run list")
	}
	lc.mu.Lock()
	for _, id := range []string{"m-1", "m-2"} {
		lc.run.insertPending(&runEntry{
			id: id, kind: marotte.RunKindRow, origin: marotte.RunFromPrompt, state: marotte.RunPending,
			want: marotte.RunWantPrompt, unread: true, row: &marotte.QueuedPrompt{ID: id, Text: "words of " + id},
		})
	}
	lc.wakeLocked()
	lc.mu.Unlock()

	if got := <-taken; !slices.Equal(got, []string{"m-1", "m-2"}) {
		t.Errorf("before the turn opens the record holds %q, want both messages", got)
	}
	for _, e := range h.coord.RunView(t.Context(), "c1").Entries {
		if e.State != marotte.RunStarting {
			t.Errorf("the page has %s as %s, want it starting with the other", e.ID, e.State)
		}
	}
	// A page whose answer was lost sends the message again in that moment.
	again := marotte.ClientCommand{Type: marotte.CmdQueuePrompt, ChatID: "c1", Payload: json.RawMessage(`{"text":"words of m-2","message_id":"m-2"}`)}
	if rec := postCmd(t, h, again); rec.Code != http.StatusOK {
		t.Errorf("the same message again = %d %s, want it taken as before", rec.Code, rec.Body)
	}
	close(goOn)
	waitFor(t, func() bool { return len(promptIDs(t, cs, "c1")) == 2 })
	waitFor(t, func() bool { return len(stored()) == 0 })
	staysFalse(t, 300*time.Millisecond, func() bool { return len(promptIDs(t, cs, "c1")) != 2 }, "the repeated message went out a second time")
}
