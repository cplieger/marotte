package agent

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// replayFrameOf is one replayed session/update with kiro as its _meta.kiro, replay-tagged.
func replayFrameOf(t *testing.T, kind marotte.ACPUpdateKind, text string, kiro map[string]any) json.RawMessage {
	t.Helper()
	kiro["replay"] = true
	u := map[string]any{"sessionUpdate": string(kind), "_meta": map[string]any{"kiro": kiro}}
	if text != "" {
		u["content"] = map[string]any{"type": "text", "text": text}
	}
	return mustJSON(t, u)
}

// checkInWakeReplay is KAS's replay of a bound prompt turn, then a check-in turn it ran while no marotte was attached.
func checkInWakeReplay(t *testing.T, h *Runtime) *loadProjection {
	t.Helper()
	const notify = "notify-job-7-check-in-1"
	checkIn := "[JOB NOTIFICATION]\n\nA background job you started is still running, and you are not in a turn.\n\n" +
		`<notification id="` + notify + `" jobId="7" tool="execute_bash" kind="shell" status="running" runningFor="6m 0s" ` +
		`silentFor="5m 0s" description="sleep 600">` + "\nThe job has printed nothing for 5m 0s.\n</notification>"
	ts := "2026-08-02T20:01:00.000Z"
	lp := &loadProjection{
		proj:      translate.NewEntryProjection(newMessageID, h.replay.workDir).ForChat(),
		sessionID: "old-acp",
	}
	for _, f := range []struct {
		kind marotte.ACPUpdateKind
		text string
		kiro map[string]any
	}{
		{marotte.ACPUpdateKind("user_message_chunk"), "ONE", map[string]any{"messageId": "id-ONE", "timestamp": ts}},
		{marotte.ACPUpdateSessionInfo, "", map[string]any{"kind": "turn_start", "turnStart": true}},
		{marotte.ACPUpdateAgentChunk, "reply", map[string]any{"messageId": "id-reply", "timestamp": ts}},
		{marotte.ACPUpdateSessionInfo, "", map[string]any{"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "end_turn"}}},
		{marotte.ACPUpdateKind("user_message_chunk"), checkIn, map[string]any{
			"source": "steer", "messageId": notify, "timestamp": ts,
			"notification": map[string]any{"kind": "system-notification", "status": "info", "notifyId": notify},
		}},
		{marotte.ACPUpdateSessionInfo, "", map[string]any{"kind": "turn_start", "turnStart": true}},
		{marotte.ACPUpdateAgentChunk, "still running", map[string]any{
			"messageId": "wake-say", "timestamp": ts, "agentInitiated": true, "agentInitiatedReason": "job-end-wake",
		}},
		{marotte.ACPUpdateSessionInfo, "", map[string]any{"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "end_turn"}}},
	} {
		lp.proj.Ingest(f.kind, replayFrameOf(t, f.kind, f.text, f.kiro))
	}
	return lp
}

// A chat whose own turn closed cleanly on a bound session still lacks the check-in turn KAS ran while no marotte was
// attached; the reload merges it in once, and a second reload of the same replay changes nothing.
func TestSwapProjectedTranscript_ACleanBoundChatGainsTheWakeTurnKASRecorded(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	const chatID marotte.ChatID = "c1"
	loadedChat(t, cs, chatID)
	opened, err := cs.OpenTurn(t.Context(), chatID, &chat.TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "ONE"},
	}, nil)
	if err != nil {
		t.Fatalf("open the bound turn: %v", err)
	}
	for _, e := range []marotte.Entry{
		{ID: opened.Turn + ":bind", Kind: marotte.EntryKindTurnBind, Payload: mustJSON(t, marotte.EntryTurnBind{KASMessageID: "id-ONE", SessionID: "old-acp"})},
		{ID: "id-reply", Kind: marotte.EntryKindText, Payload: mustJSON(t, marotte.EntryText{Text: "reply"})},
		{ID: opened.Turn + ":close", Kind: marotte.EntryKindTurnClose, Payload: mustJSON(t, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"})},
	} {
		e.Turn = opened.Turn
		if err := cs.Append(t.Context(), chatID, &e); err != nil {
			t.Fatalf("append %s: %v", e.Kind, err)
		}
	}

	h.coord.turns.testLifecycle(chatID)
	h.replay.swapProjectedTranscript(chatID, checkInWakeReplay(t, h))

	first := logOf(t, cs, chatID)
	if got := textsOf(t, first); !slices.Contains(got, "still running") {
		t.Fatalf("the log holds texts %q, want the check-in turn's reply; a clean bound chat drops the wake KAS recorded", got)
	}
	var wakes []marotte.EntryTurnWake
	for i := range first {
		if first[i].Kind == marotte.EntryKindTurnWake {
			var w marotte.EntryTurnWake
			decodePayload(t, first[i], &w)
			wakes = append(wakes, w)
		}
	}
	if len(wakes) != 1 || wakes[0].Reason != marotte.WakeReasonJobCheckIn {
		t.Errorf("turn_wake entries = %+v, want one job_check_in", wakes)
	}

	before := bufferedSince(h, 0)
	h.coord.turns.testLifecycle(chatID)
	h.replay.swapProjectedTranscript(chatID, checkInWakeReplay(t, h))
	if got := extractTypes(t, bufferedSince(h, before[len(before)-1].Offset)); slices.Contains(got, string(marotte.EventSubjectChanged)) {
		t.Errorf("a second load of the same replay broadcast %v, want no rewrite", got)
	}
	if again := logOf(t, cs, chatID); len(again) != len(first) {
		t.Errorf("the log holds %d entries after the second load, want %d unchanged", len(again), len(first))
	}
}

// A replay's wake turn is evidence of loss on a clean log only when the record positively lacks it.
func TestSwapMerged_AReplayedWakeTheRecordLacksMakesTheMergeRun(t *testing.T) {
	t.Parallel()
	wake := entryRow{kind: marotte.EntryKindTurnWake, id: "P:wake", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonJobCheckIn}}
	done := closeRow("P:close", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"})
	recorded := projTurn(t, "P0", openRow("P0", 0, nil), textRow("S", "", "half an answer"), done)
	cases := []struct {
		name      string
		projected []translate.ProjectedTurn
		want      bool
	}{
		{"a wake turn none of whose ids the record holds", []translate.ProjectedTurn{
			recorded, projTurn(t, "P1", openRow("P1", 0, nil), wake, textRow("W", "", "still running"), done),
		}, true},
		{"an unpaired wake turn sharing a recorded id", []translate.ProjectedTurn{
			recorded, projTurn(t, "P1", openRow("P1", 0, nil), wake, textRow("W", "", "still running"), textRow("S", "", "x"), done),
		}, false},
		{"a paired turn whose record holds no turn_wake", []translate.ProjectedTurn{
			projTurn(t, "P0", openRow("P0", 0, nil), wake, textRow("S", "", "half an answer"), done),
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newSwapFixture(t)
			f.oneClosedTurn("S")
			if f.log.NeedsReconcile() {
				t.Fatalf("the fixture's log already holds evidence of loss, so the gate under test is bypassed")
			}
			before := f.bytes()
			changed, err := swapMerged(t.Context(), &swapRequest{
				Log: f.log, Header: f.header, Record: f.record(),
				Projected: c.projected, SessionID: "sid-1", Snapshot: f.snapshot(),
			})
			if err != nil {
				t.Fatalf("swapMerged: %v", err)
			}
			if changed != c.want {
				t.Errorf("changed = %v, want %v", changed, c.want)
			}
			if moved := string(f.bytes()) != string(before); moved != c.want {
				t.Errorf("the log moved = %v, want %v", moved, c.want)
			}
		})
	}
}

// survivingTexts is the text rows a reopened log shows, the view a client reads after the rewrite.
func (f *swapFixture) survivingTexts() []string {
	f.t.Helper()
	f.reopen()
	entries, err := f.log.All(f.t.Context())
	if err != nil {
		f.t.Fatalf("All(): %v", err)
	}
	return textsOf(f.t, entries)
}

// A genuinely new wake opens the merge, but only that turn is inserted: a projected turn the record already holds under
// another turn (one of its ids is recorded, or it is a reverted turn's replay) stays out of the surviving view.
func TestSwapMerged_ANewWakeAdmitsOnlyItsOwnTurn(t *testing.T) {
	t.Parallel()
	wake := entryRow{kind: marotte.EntryKindTurnWake, id: "P2:wake", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonJobCheckIn}}
	done := closeRow("P:close", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"})
	newWake := projTurn(t, "P2", openRow("P2", 0, nil), wake, textRow("W2", "", "checked in again"), done)
	t.Run("an unpaired turn sharing a recorded id", func(t *testing.T) {
		t.Parallel()
		f := newSwapFixture(t)
		f.oneClosedTurn("S")
		projected := []translate.ProjectedTurn{
			projTurn(t, "P0", openRow("P0", 0, nil), textRow("S", "", "half an answer"), done),
			projTurn(t, "P1", openRow("P1", 0, nil), textRow("W", "", "a duplicate"), textRow("S", "", "x"), done),
			newWake,
		}
		if _, err := swapMerged(t.Context(), &swapRequest{
			Log: f.log, Header: f.header, Record: f.record(),
			Projected: projected, SessionID: "sid-1", Snapshot: f.snapshot(),
		}); err != nil {
			t.Fatalf("swapMerged: %v", err)
		}
		if got, want := f.survivingTexts(), []string{"half an answer", "checked in again"}; !slices.Equal(got, want) {
			t.Errorf("the reopened log shows texts %q, want %q", got, want)
		}
	})
	t.Run("a reverted turn's replay", func(t *testing.T) {
		t.Parallel()
		f := newSwapFixture(t)
		turn := f.oneClosedTurn("S")
		f.revert(turn)
		projected := []translate.ProjectedTurn{
			projTurn(t, "P0", openRow("P0", 0, &marotte.EntryPrompt{ID: "kas-go", Text: "go"}),
				textRow("S", "", "half an answer"), done),
			newWake,
		}
		if _, err := swapMerged(t.Context(), &swapRequest{
			Log: f.log, Header: f.header, Record: f.record(),
			Projected: projected, SessionID: "sid-1", Snapshot: f.snapshot(),
		}); err != nil {
			t.Fatalf("swapMerged: %v", err)
		}
		if got, want := f.survivingTexts(), []string{"checked in again"}; !slices.Equal(got, want) {
			t.Errorf("the reopened log shows texts %q, want %q", got, want)
		}
	})
}

// wakeEventReplay is a projection of KAS's replay of a wake turn a steer row opened: its tagged text names KAS turn
// turnID (none when empty) and carries no messageId, so each projection mints the say id afresh.
func wakeEventReplay(t *testing.T, turnID string) []translate.ProjectedTurn {
	t.Helper()
	proj := translate.NewEntryProjection(newMessageID, "").ForChat()
	wake := map[string]any{"agentInitiated": true, "agentInitiatedReason": "job-end-wake"}
	if turnID != "" {
		wake["turnId"] = turnID
	}
	for _, f := range []struct {
		kind marotte.ACPUpdateKind
		text string
		kiro map[string]any
	}{
		{marotte.ACPUpdateKind("user_message_chunk"), "hello", map[string]any{"source": "steer", "messageId": "steer-1"}},
		{marotte.ACPUpdateAgentChunk, "woke up", wake},
		{marotte.ACPUpdateSessionInfo, "", map[string]any{"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "end_turn"}}},
	} {
		proj.Ingest(f.kind, replayFrameOf(t, f.kind, f.text, f.kiro))
	}
	return proj.Turns()
}

func (f *swapFixture) swap(projected []translate.ProjectedTurn) bool {
	f.t.Helper()
	changed, err := swapMerged(f.t.Context(), &swapRequest{
		Log: f.log, Header: f.header, Record: f.record(),
		Projected: projected, SessionID: "sid-1", Snapshot: f.snapshot(),
	})
	if err != nil {
		f.t.Fatalf("swapMerged: %v", err)
	}
	return changed
}

// A wake turn whose say ids each load mints is inserted once, by the KAS turn id its content names; with no KAS turn id
// its minted ids prove nothing, so a clean chat is left alone.
func TestSwapMerged_AMintedWakeTurnIsInsertedAtMostOnce(t *testing.T) {
	t.Parallel()
	t.Run("named by its content's KAS turn id", func(t *testing.T) {
		t.Parallel()
		f := newSwapFixture(t)
		f.oneClosedTurn("S")
		if !f.swap(wakeEventReplay(t, "kas-W")) {
			t.Fatalf("the first load changed nothing, want the wake turn inserted")
		}
		before := f.bytes()
		if f.swap(wakeEventReplay(t, "kas-W")) || string(f.bytes()) != string(before) {
			t.Errorf("a second load with freshly minted say ids moved the log; texts now %q", f.survivingTexts())
		}
	})
	t.Run("with no KAS turn id", func(t *testing.T) {
		t.Parallel()
		f := newSwapFixture(t)
		f.oneClosedTurn("S")
		before := f.bytes()
		if f.swap(wakeEventReplay(t, "")) || string(f.bytes()) != string(before) {
			t.Errorf("a turn whose only ids are minted opened the merge; texts now %q", f.survivingTexts())
		}
	})
}

// wakeReasons is every turn_wake reason the reopened log shows.
func (f *swapFixture) wakeReasons() []marotte.WakeReason {
	f.t.Helper()
	f.reopen()
	entries, err := f.log.All(f.t.Context())
	if err != nil {
		f.t.Fatalf("All(): %v", err)
	}
	var reasons []marotte.WakeReason
	for i := range entries {
		if entries[i].Kind == marotte.EntryKindTurnWake {
			var w marotte.EntryTurnWake
			decodePayload(f.t, entries[i], &w)
			reasons = append(reasons, w.Reason)
		}
	}
	return reasons
}

// A clean chat takes what only the replay proves: a new turn whose sole evidence is its KAS turn id (a refusal leaves
// no say), and the check-in reason of a wake the live path recorded as a job end.
func TestSwapMerged_ACleanChatTakesTheWakeFactsOnlyTheReplayProves(t *testing.T) {
	t.Parallel()
	done := closeRow("P:close", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"})
	checkIn := entryRow{kind: marotte.EntryKindTurnWake, id: "P:wake", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonJobCheckIn}}
	t.Run("a refusal-only turn", func(t *testing.T) {
		t.Parallel()
		f := newSwapFixture(t)
		f.oneClosedTurn("S")
		refused := closeRow("R:close", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeRefused, StopReasonRaw: "refusal"})
		open := entryRow{kind: marotte.EntryKindTurnOpen, id: "R", payload: marotte.EntryTurnOpen{
			Source: marotte.TurnOpenNameWireTurnStart, KASTurnID: "kas-R",
		}}
		projected := []translate.ProjectedTurn{
			projTurn(t, "P0", openRow("P0", 0, nil), textRow("S", "", "half an answer"), done),
			projTurn(t, "R", open, checkIn, refused),
		}
		if !f.swap(projected) {
			t.Fatalf("the refusal-only wake turn was dropped, want it inserted")
		}
		if got := f.wakeReasons(); !slices.Equal(got, []marotte.WakeReason{marotte.WakeReasonJobCheckIn}) {
			t.Errorf("the reopened log shows wakes %q, want the refused turn's one check-in", got)
		}
	})
	t.Run("a live job end the replay names a check-in", func(t *testing.T) {
		t.Parallel()
		f := newSwapFixture(t)
		turn := f.promptTurn("go")
		f.append(turn, marotte.EntryKindTurnWake, turn+":wake", marotte.EntryTurnWake{Reason: marotte.WakeReasonJobEnded})
		f.append(turn, marotte.EntryKindText, "S", marotte.EntryText{Text: "half an answer"})
		f.closeTurn(turn, marotte.TurnOutcomeCompleted, "end_turn")
		projected := []translate.ProjectedTurn{
			projTurn(t, "P0", openRow("P0", 0, nil), checkIn, textRow("S", "", "half an answer"), done),
		}
		if !f.swap(projected) {
			t.Fatalf("the check-in correction was discarded, want the merge to run")
		}
		if got := f.wakeReasons(); !slices.Equal(got, []marotte.WakeReason{marotte.WakeReasonJobCheckIn}) {
			t.Errorf("the reopened log shows wakes %q, want the corrected check-in", got)
		}
	})
	t.Run("a corrected turn's lost hook card stays out", func(t *testing.T) {
		t.Parallel()
		f := newSwapFixture(t)
		turn := f.promptTurn("go")
		f.append(turn, marotte.EntryKindTurnWake, turn+":wake", marotte.EntryTurnWake{Reason: marotte.WakeReasonJobEnded})
		f.append(turn, marotte.EntryKindText, "S", marotte.EntryText{Text: "half an answer"})
		f.closeTurn(turn, marotte.TurnOutcomeCompleted, "end_turn")
		replayed := projTurn(t, "P0", hookRow("hook-0", marotte.ToolCompleted), openRow("P0", 0, nil), checkIn,
			textRow("S", "", "half an answer"), done)
		replayed.HooksBefore = []translate.ReplayedHook{{CardID: "hook-0", HookID: "/w/.kiro/hooks/gate.json#hook-0"}}
		if !f.swap([]translate.ProjectedTurn{replayed}) {
			t.Fatalf("the check-in correction was discarded, want the merge to run")
		}
		if got := f.wakeReasons(); !slices.Equal(got, []marotte.WakeReason{marotte.WakeReasonJobCheckIn}) {
			t.Errorf("the reopened log shows wakes %q, want the corrected check-in", got)
		}
		entries, err := f.log.All(f.t.Context())
		if err != nil {
			t.Fatalf("All(): %v", err)
		}
		if slices.ContainsFunc(entries, func(e marotte.Entry) bool { return e.ID == "hook-0" }) {
			t.Errorf("the wake-opened merge wrote the replay's hook card:\n%s", f.bytes())
		}
	})
}

// A clean chat's merge that only a new wake opened takes that wake alone: the replay of a surviving turn copies no
// reverted turn's say into it, and an unpaired turn whose only ids the projection minted stays out.
func TestSwapMerged_AWakeOpenedMergeTakesOnlyTheWake(t *testing.T) {
	t.Parallel()
	f := newSwapFixture(t)
	a := f.oneClosedTurn("S")
	r := f.promptTurn("undo me")
	f.append(r, marotte.EntryKindText, "SR", marotte.EntryText{Text: "rewound words"})
	f.closeTurn(r, marotte.TurnOutcomeCompleted, "end_turn")
	f.revert(r)
	if f.log.NeedsReconcile() {
		t.Fatalf("the fixture's log already holds evidence of loss, so the wake gate is bypassed")
	}

	done := closeRow("P:close", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"})
	replayA := projTurn(t, "P0", openRow("P0", 0, nil),
		textRow("S", "", "half an answer"), textRow("SR", "", "rewound words"), done)
	replayA.Tag = a
	minted := projTurn(t, "P1", openRow("P1", 0, nil), textRow("M", "", "minted prose"), done)
	minted.Minted = map[string]bool{"M": true}
	wake := projTurn(t, "P2", openRow("P2", 0, nil),
		entryRow{kind: marotte.EntryKindTurnWake, id: "P2:wake", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonJobCheckIn}},
		textRow("W2", "", "checked in again"), done)
	projected := []translate.ProjectedTurn{replayA, minted, wake}

	if !f.swap(projected) {
		t.Fatalf("the load changed nothing, want the wake inserted")
	}
	if got, want := f.survivingTexts(), []string{"half an answer", "checked in again"}; !slices.Equal(got, want) {
		t.Fatalf("the reopened log shows texts %q, want %q:\n%s", got, want, f.bytes())
	}
	before := f.bytes()
	if f.swap(projected) || string(f.bytes()) != string(before) {
		t.Errorf("a second load moved the log; texts now %q", f.survivingTexts())
	}
}
