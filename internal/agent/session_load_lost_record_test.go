package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// Every load is strict, so KAS refuses a session whose record is gone; these pin that marotte retires the refused
// session for a new one, says so in the chat only when the chat shows turns it was sent, and keeps every other load.

const lostSession = "old-acp"

// strictRefusal is the session door's error for KAS's refusal of a strict load of session.
func strictRefusal(session string) error {
	return fmt.Errorf("session/load: %w", &marotte.RPCError{Code: -32000, Message: "Session '" + session + "' not found"})
}

// doorFakes hands every door its own fake, numbered in door order, so a retired session and its replacement are
// told apart by identity.
type doorFakes struct {
	configure func(b *fakeBridge)
	made      []*fakeBridge
	mu        sync.Mutex
}

func (d *doorFakes) next() engineSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	b := newFakeBridge()
	b.sessionID = fmt.Sprintf("sess-%d", len(d.made)+1)
	if d.configure != nil {
		d.configure(b)
	}
	d.made = append(d.made, b)
	return b
}

// doors are the fakes that went through a door, in order, with whether each door was a load.
func (d *doorFakes) doors() (out []*fakeBridge, loads []bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, b := range d.made {
		if opts := b.lastSessionOpts(); opts != nil {
			out = append(out, b)
			loads = append(loads, opts.SessionID != "")
		}
	}
	return out, loads
}

func lostRecordHub(t *testing.T, configure func(b *fakeBridge)) (*Runtime, *testChatStore, *doorFakes) {
	t.Helper()
	cs := newTestChatStore()
	fakes := &doorFakes{configure: configure}
	h := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(fakes.next, nil), cs)
	cs.wire(h)
	awaitBoot(h)
	t.Cleanup(func() { _ = h.Shutdown(context.Background()) })
	return h, cs, fakes
}

// onSession records the chat as running session.
func onSession(t *testing.T, cs *testChatStore, chatID marotte.ChatID, session string) {
	t.Helper()
	if _, err := cs.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.RecordSession(session)
		return true
	}); err != nil {
		t.Fatalf("record session %q: %v", session, err)
	}
}

// boundTurn writes one closed prompt turn whose prompt KAS bound on session, as a sent prompt leaves it, and answers
// its id.
func boundTurn(t *testing.T, cs *testChatStore, chatID marotte.ChatID, session string) string {
	t.Helper()
	ctx := t.Context()
	opened, err := cs.OpenTurn(ctx, chatID, &chat.TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: "m-" + session, Text: "hello"},
	}, nil)
	if err != nil {
		t.Fatalf("open the bound turn: %v", err)
	}
	appendTo := func(id string, kind marotte.EntryKind, payload any) {
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			t.Fatal(mErr)
		}
		if aErr := cs.Append(ctx, chatID, &marotte.Entry{ID: id, Turn: opened.Turn, Kind: kind, Payload: raw}); aErr != nil {
			t.Fatalf("append %s: %v", kind, aErr)
		}
	}
	appendTo(opened.Turn+":bind", marotte.EntryKindTurnBind, marotte.EntryTurnBind{KASMessageID: "kas-" + session, SessionID: session})
	appendTo(opened.Turn+":close", marotte.EntryKindTurnClose, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted})
	return opened.Turn
}

func contextResets(t *testing.T, cs *testChatStore, chatID marotte.ChatID) []marotte.ContextResetCause {
	t.Helper()
	entries, err := cs.All(t.Context(), chatID)
	if err != nil {
		t.Fatalf("All(%q): %v", chatID, err)
	}
	var causes []marotte.ContextResetCause
	for i := range entries {
		if entries[i].Kind != marotte.EntryKindContextReset {
			continue
		}
		var p marotte.EntryContextReset
		if err := json.Unmarshal(entries[i].Payload, &p); err != nil {
			t.Fatalf("decode context_reset: %v", err)
		}
		causes = append(causes, p.Cause)
	}
	return causes
}

func chatRecord(t *testing.T, cs *testChatStore, chatID marotte.ChatID) *marotte.Chat {
	t.Helper()
	c, ok, _ := cs.Lookup(t.Context(), chatID)
	if !ok {
		t.Fatalf("chat %q is gone", chatID)
	}
	return c
}

func TestSessionLoad_AStrictRefusalOfABoundSessionRecordsSessionMissing(t *testing.T) {
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = strictRefusal(lostSession) })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	boundTurn(t, cs, chatID, lostSession)

	sb, err := h.coord.openReleased(t.Context(), chatID, "")
	if err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	doors, loads := fakes.doors()
	if len(doors) != 1 || loads[0] {
		t.Fatalf("completed doors = %d (loads %v), want the one session/new after the refusal", len(doors), loads)
	}
	rec := chatRecord(t, cs, chatID)
	if rec.ACPSessionID != doors[0].sessionID || sb.SessionID() != marotte.SessionID(doors[0].sessionID) {
		t.Errorf("chat runs %q (bridge %q), want the new session %q", rec.ACPSessionID, sb.SessionID(), doors[0].sessionID)
	}
	if !slices.Contains(rec.PriorACPSessionIDs, lostSession) {
		t.Errorf("prior sessions = %v, want %q kept in the chain", rec.PriorACPSessionIDs, lostSession)
	}
	if got := contextResets(t, cs, chatID); !slices.Equal(got, []marotte.ContextResetCause{marotte.ContextResetSessionMissing}) {
		t.Errorf("context resets = %v, want exactly one session_missing", got)
	}
}

func TestSessionLoad_AStrictRefusalOfAnUnboundSessionRecordsNothing(t *testing.T) {
	t.Parallel()
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = strictRefusal("s-b") })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, "s-a")
	boundTurn(t, cs, chatID, "s-a")
	onSession(t, cs, chatID, "s-b")

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	if _, loads := fakes.doors(); !slices.Equal(loads, []bool{false}) {
		t.Errorf("completed doors (load?) = %v, want the one session/new after the refusal", loads)
	}
	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context resets = %v, want none: the chat shows no turn s-b was sent", got)
	}
}

// A load that succeeds is the agent's record whatever it replays: only KAS's refusal says the record is gone.
func TestSessionLoad_AnEmptyReplayOfABoundSessionKeepsIt(t *testing.T) {
	t.Parallel()
	h, cs, fakes := lostRecordHub(t, nil)
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	boundTurn(t, cs, chatID, lostSession)

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	if _, loads := fakes.doors(); !slices.Equal(loads, []bool{true}) {
		t.Errorf("doors (load?) = %v, want the one load kept", loads)
	}
	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != lostSession {
		t.Errorf("chat runs %q, want %q kept", rec.ACPSessionID, lostSession)
	}
	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}
}

func TestSessionLoad_ARefusedLoadOfABoundSessionRecordsAContextReset(t *testing.T) {
	t.Parallel()
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = errors.New("session/load refused") })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	boundTurn(t, cs, chatID, lostSession)

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	if doors, loads := fakes.doors(); !slices.Equal(loads, []bool{false}) || len(doors) != 1 {
		t.Errorf("completed doors (load?) = %v, want the one session/new after the refusal", loads)
	}
	if got := contextResets(t, cs, chatID); !slices.Equal(got, []marotte.ContextResetCause{marotte.ContextResetLoadFailed}) {
		t.Errorf("context resets = %v, want exactly one load_failed", got)
	}
}

func TestSessionLoad_ARefusedLoadOfAnUnboundSessionRecordsNothing(t *testing.T) {
	t.Parallel()
	h, cs, _ := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = errors.New("session/load refused") })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, "s-b")
	boundTurn(t, cs, chatID, "s-a")

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context resets = %v, want none: the chat shows no turn s-b was sent", got)
	}
}

func TestSessionLoad_AStrictRefusalUnderAPromptSendsThePromptToTheNewSession(t *testing.T) {
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = strictRefusal(lostSession) })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	boundTurn(t, cs, chatID, lostSession)
	turnID, err := h.coord.openTurnNow(t.Context(), chatID, command.TurnOpen{
		Source: marotte.TurnSourcePrompt,
		Prompt: &marotte.EntryPrompt{ID: "m-2", Text: "next"},
	})
	if err != nil {
		t.Fatalf("OpenTurn: %v", err)
	}
	t.Cleanup(func() { h.coord.releaseTurn(chatID, turnID) })

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	doors, loads := fakes.doors()
	if len(doors) != 1 || loads[0] {
		t.Fatalf("completed doors = %d (loads %v), want the one session/new after the refusal", len(doors), loads)
	}
	// The refused session's forward has exited; give its tail the time it takes to misread the close.
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		if cur := h.coord.bridgeFor(chatID); cur == nil || cur.SessionID() != marotte.SessionID(doors[0].sessionID) {
			t.Fatalf("the chat's bridge is %v, want the new session %q registered", cur, doors[0].sessionID)
		}
		time.Sleep(10 * time.Millisecond)
	}
	entries, err := cs.All(t.Context(), chatID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range entries {
		if entries[i].Turn == turnID && entries[i].Kind == marotte.EntryKindTurnClose {
			t.Fatalf("the prompt's turn was closed (%s) by the refused session's end, so it never reaches the new session",
				entries[i].Payload)
		}
	}
}

func TestOpenBridge_AStrictRefusalRecordsTheUnservedModelOnce(t *testing.T) {
	t.Parallel()
	h, cs, _ := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = strictRefusal(lostSession) })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	boundTurn(t, cs, chatID, lostSession)
	if _, err := cs.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
		c.Model = "gone-model"
		c.ServedModelIDs = []string{"fake-model"}
		// A raw Append moves no header counter; a started conversation is what lets a switch entry land.
		c.TurnCount = 1
		return true
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	entries, err := cs.All(t.Context(), chatID)
	if err != nil {
		t.Fatal(err)
	}
	unavailable := 0
	for i := range entries {
		var sw marotte.EntryModelSwitched
		if entries[i].Kind == marotte.EntryKindModelSwitched && json.Unmarshal(entries[i].Payload, &sw) == nil &&
			sw.Reason == marotte.ModelSwitchReasonUnavailable {
			unavailable++
		}
	}
	if unavailable != 1 {
		t.Errorf("model_switched{reason: unavailable} entries = %d, want 1: the refused load wrote session facts", unavailable)
	}
}

func TestSessionLoad_ASessionEndingDuringItsReplayFailsTheOpenAndKeepsTheSession(t *testing.T) {
	t.Parallel()
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) {
		b.notifsOnStart = []*marotte.RPCResponse{
			replayNotif(t, "user_message_chunk", "ONE", ""),
			replayNotif(t, marotte.ACPUpdateSessionInfo, "", "turn_start"),
			replayNotif(t, marotte.ACPUpdateAgentChunk, "reply", ""),
			replayNotif(t, marotte.ACPUpdateSessionInfo, "", "turn_end"),
		}
		b.withholdReplay = 1
	})
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)

	opened := make(chan error, 1)
	go func() {
		_, err := h.coord.openReleased(t.Context(), chatID, "")
		opened <- err
	}()
	var loaded *fakeBridge
	for deadline := time.Now().Add(awaitPatience); loaded == nil; {
		if doors, _ := fakes.doors(); len(doors) > 0 && doors[0].SessionLoadSeq() > 0 {
			loaded = doors[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the load never answered")
		}
		time.Sleep(time.Millisecond)
	}
	loaded.end()

	select {
	case err := <-opened:
		if !errors.Is(err, marotte.ErrBridgeExited) {
			t.Errorf("openBridge = %v, want an error wrapping ErrBridgeExited", err)
		}
	case <-time.After(awaitPatience):
		t.Fatal("openBridge never answered after the session ended under its replay")
	}
	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != lostSession {
		t.Errorf("chat runs %q, want %q kept for the next open", rec.ACPSessionID, lostSession)
	}
	if _, loads := fakes.doors(); slices.Contains(loads, false) {
		t.Errorf("doors (load?) = %v, want no session/new", loads)
	}
}

// The context-reset check asks the index whether a surviving turn was sent on the session: every line the log held
// before it is undecodable here, and a session only a rewound turn was sent records no reset.
func TestRecordContextReset_AsksTheIndexWhetherASurvivingTurnWasSentOnTheSession(t *testing.T) {
	t.Parallel()
	h, cs, _ := lostRecordHub(t, nil)
	const chatID marotte.ChatID = "c1"
	seedChat(t, cs, chatID)
	boundTurn(t, cs, chatID, "sess-kept")
	rewound := boundTurn(t, cs, chatID, "sess-rewound")
	if _, _, err := cs.Revert(t.Context(), chatID, rewound, ""); err != nil {
		t.Fatalf("Setup: Revert: %v", err)
	}
	path := filepath.Join(cs.Dir(), string(chatID), chat.EntriesFileName)
	spoilLogLines(t, path, func(*marotte.Entry) bool { return true })

	h.coord.recordContextReset(t.Context(), chatID, "sess-rewound", marotte.ContextResetEmptyRetry, false)
	h.coord.recordContextReset(t.Context(), chatID, "", marotte.ContextResetLoadFailed, false)
	h.coord.recordContextReset(t.Context(), chatID, "sess-kept", marotte.ContextResetLaunchingSession, false)

	if got := readableContextResets(t, path); !slices.Equal(got, []marotte.ContextResetCause{marotte.ContextResetLaunchingSession}) {
		t.Errorf("context resets = %v, want only the kept session's [launching_session]", got)
	}
}

// readableContextResets answers the causes of the context_reset lines of the log at path that still decode.
func readableContextResets(t *testing.T, path string) []marotte.ContextResetCause {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the log: %v", err)
	}
	var causes []marotte.ContextResetCause
	for line := range bytes.Lines(raw) {
		var e marotte.Entry
		if json.Unmarshal(line, &e) != nil || e.Kind != marotte.EntryKindContextReset {
			continue
		}
		var p marotte.EntryContextReset
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatalf("decode context_reset: %v", err)
		}
		causes = append(causes, p.Cause)
	}
	return causes
}

// An empty turn's retry runs on a new session, so a chat that showed turns the old one was sent gets exactly one
// context_reset, between the empty turn and the retry.
func TestPromptTurn_AnEmptyTurnsRetryRecordsOneContextReset(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) {
		if b.sessionID == "sess-1" {
			b.blockOn = map[string]chan struct{}{marotte.MethodPrompt: gate}
		}
	})
	const chatID marotte.ChatID = "c1"
	seedChat(t, cs, chatID)

	if rec := postCmd(t, h, marotte.ClientCommand{
		Type: "prompt", ChatID: chatID,
		Payload: json.RawMessage(`{"text":"hi","message_id":"m-1"}`),
	}); rec.Code != http.StatusOK {
		t.Fatalf("prompt ack = %d, body %s", rec.Code, rec.Body.String())
	}
	doorAt := func(i int) *fakeBridge {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if doors, _ := fakes.doors(); len(doors) > i {
				return doors[i]
			}
			if time.Now().After(deadline) {
				t.Fatalf("session %d never opened", i+1)
			}
			time.Sleep(time.Millisecond)
		}
	}
	first := doorAt(0)
	waitForCall(t, first, marotte.MethodPrompt)
	first.deliver(first.promptTurnStartMsg())
	first.deliver(newSessionInfoMsg(map[string]any{"kind": "user_message_id_assigned", "userMessageId": "kas-1"}))
	first.deliver(newTurnEndMsg("end_turn"))
	close(gate)
	waitForCall(t, doorAt(1), marotte.MethodPrompt)

	if got := contextResets(t, cs, chatID); !slices.Equal(got, []marotte.ContextResetCause{marotte.ContextResetEmptyRetry}) {
		t.Fatalf("context_reset causes = %v, want exactly [%s]", got, marotte.ContextResetEmptyRetry)
	}
	entries := logOf(t, cs, chatID)
	reset := slices.IndexFunc(entries, func(e marotte.Entry) bool { return e.Kind == marotte.EntryKindContextReset })
	retry := slices.IndexFunc(entries, func(e marotte.Entry) bool {
		return e.Kind == marotte.EntryKindTurnOpen && strings.Contains(string(e.Payload), string(marotte.TurnOpenNameEmptyRetry))
	})
	if retry < 0 || reset > retry {
		t.Errorf("context_reset at %d, empty_retry turn_open at %d: want the reset above the retry", reset, retry)
	}
}

// KAS lets only a run's launching session drive it, so an empty turn on that session retries on it instead of leaving
// the run without a parent.
func TestPromptTurn_AnEmptyTurnOnARunsLaunchingSessionRetriesOnIt(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) {
		if b.sessionID == "sess-1" {
			b.blockOn = map[string]chan struct{}{marotte.MethodPrompt: gate}
		}
	})
	const chatID marotte.ChatID = "c1"
	seedChat(t, cs, chatID)

	if rec := postCmd(t, h, marotte.ClientCommand{
		Type: "prompt", ChatID: chatID,
		Payload: json.RawMessage(`{"text":"hi","message_id":"m-1"}`),
	}); rec.Code != http.StatusOK {
		t.Fatalf("prompt ack = %d, body %s", rec.Code, rec.Body.String())
	}
	var first *fakeBridge
	for deadline := time.Now().Add(5 * time.Second); first == nil; time.Sleep(time.Millisecond) {
		if doors, _ := fakes.doors(); len(doors) > 0 {
			first = doors[0]
		} else if time.Now().After(deadline) {
			t.Fatal("the chat's session never opened")
		}
	}
	waitForCall(t, first, marotte.MethodPrompt)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: string(chatID), ParentSessionID: "sess-1"})
	first.deliver(first.promptTurnStartMsg())
	first.deliver(newSessionInfoMsg(map[string]any{"kind": "user_message_id_assigned", "userMessageId": "kas-1"}))
	first.deliver(newTurnEndMsg("end_turn"))
	close(gate)

	prompts := func() int {
		n := 0
		for _, m := range first.callLog() {
			if m == marotte.MethodPrompt {
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(5 * time.Second); prompts() < 2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			doors, loads := fakes.doors()
			t.Fatalf("the retry never reached sess-1: its calls = %v, doors = %d (load? %v)", first.callLog(), len(doors), loads)
		}
	}
	if doors, _ := fakes.doors(); len(doors) != 1 {
		t.Errorf("doors = %d, want the retry on the one session the run was launched from", len(doors))
	}
	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context_reset causes = %v, want none", got)
	}
	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != "sess-1" || len(rec.PriorACPSessionIDs) != 0 {
		t.Errorf("chat runs %q (prior %v), want sess-1 kept", rec.ACPSessionID, rec.PriorACPSessionIDs)
	}
	entries := logOf(t, cs, chatID)
	if !slices.ContainsFunc(entries, func(e marotte.Entry) bool {
		return e.Kind == marotte.EntryKindTurnOpen && strings.Contains(string(e.Payload), string(marotte.TurnOpenNameEmptyRetry))
	}) {
		t.Error("no empty_retry turn_open in the log")
	}
}

// unansweredLoads are the load failures that prove nothing about kiro-cli's record: it may still be replaying, or
// still hold the session a door gave up on.
var unansweredLoads = map[string]error{
	"the replay budget ran out": fmt.Errorf("session resume did not finish within 5m0s. kiro-cli stopped answering: %w",
		context.DeadlineExceeded),
	"kiro-cli still holds the previous load": marotte.ErrSessionClosing,
}

// A live run's steps take its launching session's presets, so a new session would cut the run off for good. A lease
// whose launching session marotte has not recorded yet may be this session's.
func TestSessionLoad_AReplayTimeoutKeepsALiveRunsLaunchingSession(t *testing.T) {
	t.Parallel()
	leases := map[string]string{"a run launched from it": lostSession, "a run whose launching session is unrecorded": ""}
	for leaseName, parent := range leases {
		for name, loadErr := range unansweredLoads {
			t.Run(leaseName+", "+name, func(t *testing.T) {
				h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = loadErr })
				const chatID marotte.ChatID = "c1"
				onSession(t, cs, chatID, lostSession)
				boundTurn(t, cs, chatID, lostSession)
				leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: string(chatID), ParentSessionID: parent})

				_, err := h.coord.openReleased(t.Context(), chatID, "")

				if !errors.Is(err, loadErr) {
					t.Errorf("openBridge = %v, want the load's own error", err)
				}
				if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != lostSession {
					t.Errorf("chat runs %q, want %q kept: the run's steps hold its presets", rec.ACPSessionID, lostSession)
				}
				if _, loads := fakes.doors(); slices.Contains(loads, false) {
					t.Errorf("doors (load?) = %v, want no session/new", loads)
				}
				if got := contextResets(t, cs, chatID); len(got) != 0 {
					t.Errorf("context resets = %v, want none", got)
				}
			})
		}
	}
}

// A run launched from a session the chat already retired cannot be driven from this one, so it keeps nothing.
func TestSessionLoad_AReplayTimeoutWithNoRunOfThatSessionStillOpensANewOne(t *testing.T) {
	t.Parallel()
	leases := map[string][]runlease.Lease{
		"no run":                                nil,
		"a run launched from a retired session": {{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: "sess_retired"}},
	}
	for leaseName, chatLeases := range leases {
		for name, loadErr := range unansweredLoads {
			t.Run(leaseName+", "+name, func(t *testing.T) {
				h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = loadErr })
				const chatID marotte.ChatID = "c1"
				onSession(t, cs, chatID, lostSession)
				boundTurn(t, cs, chatID, lostSession)
				for _, l := range chatLeases {
					leaseRun(t, h, l)
				}

				if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
					t.Fatalf("openBridge: %v", err)
				}

				if doors, loads := fakes.doors(); !slices.Equal(loads, []bool{false}) || len(doors) != 1 {
					t.Errorf("completed doors (load?) = %v, want the one session/new", loads)
				}
				if got := contextResets(t, cs, chatID); !slices.Equal(got, []marotte.ContextResetCause{marotte.ContextResetLoadFailed}) {
					t.Errorf("context resets = %v, want exactly one load_failed", got)
				}
			})
		}
	}
}
