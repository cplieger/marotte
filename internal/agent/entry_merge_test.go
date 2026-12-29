package agent

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// mergeEntries is mergeScoped over every projected turn, the merge a chat with evidence of loss runs.
func mergeEntries(record []recordTurn, projected []translate.ProjectedTurn, sid string) (merged []mergedTurn, changed bool) {
	return mergeScoped(record, projected, sid, nil)
}

// A projected entry passes seq 0.
func entryOf(t *testing.T, turn string, seq uint64, kind marotte.EntryKind, id, lane string, payload any) marotte.Entry {
	t.Helper()
	return marotte.Entry{
		ID: id, Turn: turn, Lane: lane, Kind: kind, Seq: seq, Payload: mustJSON(t, payload),
	}
}

func recTurn(t *testing.T, turn string, rows ...entryRow) recordTurn {
	t.Helper()
	entries := make([]marotte.Entry, 0, len(rows))
	for i, r := range rows {
		entries = append(entries, entryOf(t, turn, uint64(i), r.kind, r.id, r.lane, r.payload))
	}
	return recordTurn{Entries: entries}
}

// projTurn builds one projected turn: KAS order, seq unassigned.
func projTurn(t *testing.T, turn string, rows ...entryRow) translate.ProjectedTurn {
	t.Helper()
	entries := make([]marotte.Entry, 0, len(rows))
	for _, r := range rows {
		entries = append(entries, entryOf(t, turn, 0, r.kind, r.id, r.lane, r.payload))
	}
	return translate.ProjectedTurn{Entries: entries}
}

// entryRow is one row of a built turn, named so a lane and an id cannot be transposed.
type entryRow struct {
	kind    marotte.EntryKind
	id      string
	lane    string
	payload any
}

func openRow(id string, n uint64, prompt *marotte.EntryPrompt) entryRow {
	source := marotte.TurnOpenNameWireTurnStart
	if prompt != nil {
		source = marotte.TurnOpenNamePrompt
	}
	return entryRow{
		kind:    marotte.EntryKindTurnOpen,
		id:      id,
		payload: marotte.EntryTurnOpen{Prompt: prompt, Source: source, N: n},
	}
}

func bindRow(id, kasID, sid string) entryRow {
	return entryRow{
		kind:    marotte.EntryKindTurnBind,
		id:      id,
		payload: marotte.EntryTurnBind{KASMessageID: kasID, SessionID: sid},
	}
}

func textRow(id, lane, text string) entryRow {
	return entryRow{kind: marotte.EntryKindText, id: id, lane: lane, payload: marotte.EntryText{Text: text}}
}

func callRow(id, lane, delegate string) entryRow {
	return entryRow{
		kind:    marotte.EntryKindToolCall,
		id:      id,
		lane:    lane,
		payload: marotte.EntryToolCall{ID: id, AgentSubtaskID: delegate},
	}
}

func resultRow(callID, lane string, status marotte.ToolStatus) entryRow {
	return entryRow{
		kind:    marotte.EntryKindToolResult,
		id:      marotte.ToolResultID(callID),
		lane:    lane,
		payload: marotte.EntryToolResult{Status: status},
	}
}

func steerRow(id string, steer marotte.EntrySteer) entryRow {
	return entryRow{kind: marotte.EntryKindSteer, id: id, payload: steer}
}

func closeRow(id string, conclusion marotte.EntryTurnClose) entryRow {
	return entryRow{kind: marotte.EntryKindTurnClose, id: id, payload: conclusion}
}

// liveClose is a process-written closer, which the union must leave alone.
func liveClose(id string, outcome marotte.TurnOutcome, raw marotte.StopReason) entryRow {
	return closeRow(id, marotte.EntryTurnClose{Outcome: outcome, StopReasonRaw: string(raw), Model: "model-a"})
}

// placeholderClose is the store's synthesized closer, which KAS's account may replace.
func placeholderClose(id string) entryRow {
	return closeRow(id, marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeInterrupted,
		StopReasonRaw: string(marotte.StopReasonUnterminated),
		Model:         "model-a",
	})
}

func dumpMerged(turns []mergedTurn) string {
	var b strings.Builder
	for i := range turns {
		fmt.Fprintf(&b, "turn %d:\n", i)
		for _, e := range turns[i].Entries {
			fmt.Fprintf(&b, "  seq=%d %s[%s] %s %s\n", e.Seq, e.Kind, e.Lane, e.ID, e.Payload)
		}
	}
	return b.String()
}

func entryIn(t *testing.T, turn mergedTurn, kind marotte.EntryKind) marotte.Entry {
	t.Helper()
	for _, e := range turn.Entries {
		if e.Kind == kind {
			return e
		}
	}
	t.Fatalf("merged turn holds no %s:\n%s", kind, dumpMerged([]mergedTurn{turn}))
	return marotte.Entry{}
}

func decodePayload(t *testing.T, e marotte.Entry, v any) {
	t.Helper()
	if err := json.Unmarshal(e.Payload, v); err != nil {
		t.Fatalf("parse %s payload %s: %v", e.Kind, e.Payload, err)
	}
}

func countKind(turn mergedTurn, kind marotte.EntryKind) int {
	n := 0
	for _, e := range turn.Entries {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func idsOf(turn mergedTurn) []string {
	ids := make([]string, 0, len(turn.Entries))
	for _, e := range turn.Entries {
		ids = append(ids, e.ID)
	}
	return ids
}

// TestMergeEntries_TwoClosersYieldOneAndItIsTheRecords pins one turn_close, the record's: closers pair by kind.
func TestMergeEntries_TwoClosersYieldOneAndItIsTheRecords(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "hello"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "hello"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1:\n%s", len(merged), dumpMerged(merged))
	}
	if got := countKind(merged[0], marotte.EntryKindTurnClose); got != 1 {
		t.Fatalf("merged turn holds %d turn_close entries, want 1:\n%s", got, dumpMerged(merged))
	}
	closer := entryIn(t, merged[0], marotte.EntryKindTurnClose)
	if closer.ID != "T1:e1" {
		t.Errorf("closer id = %q, want the record's", closer.ID)
	}
	var payload marotte.EntryTurnClose
	decodePayload(t, closer, &payload)
	if payload.Outcome != marotte.TurnOutcomeCompleted {
		t.Errorf("outcome = %q, want the record's %q — a live close is the live observation",
			payload.Outcome, marotte.TurnOutcomeCompleted)
	}
	if changed {
		t.Errorf("changed = true, want false — nothing moved:\n%s", dumpMerged(merged))
	}
}

// TestMergeEntries_AnInsertedTurnWithNoCloseGetsTheSynthesizedOne pins rule 4's placeholder closer.
func TestMergeEntries_AnInsertedTurnWithNoCloseGetsTheSynthesizedOne(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("S1", "", "on it"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{
		projTurn(t, "P0", openRow("P0", 0, nil), textRow("S0", "", "older history")),
		projTurn(t, "P1",
			openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
			textRow("S1", "", "on it"),
			closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
		),
	}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if !changed {
		t.Fatalf("changed = false, want true — a turn was inserted:\n%s", dumpMerged(merged))
	}
	if len(merged) != 2 {
		t.Fatalf("merged %d turns, want 2:\n%s", len(merged), dumpMerged(merged))
	}
	closer := entryIn(t, merged[0], marotte.EntryKindTurnClose)
	if closer.ID != "P0"+":close" {
		t.Errorf("synthesized closer id = %q, want a derived one so the merge is idempotent", closer.ID)
	}
	var payload marotte.EntryTurnClose
	decodePayload(t, closer, &payload)
	if payload.Outcome != marotte.TurnOutcomeInterrupted || payload.StopReasonRaw != string(marotte.StopReasonUnterminated) {
		t.Errorf("synthesized closer = %+v, want the interrupted/unterminated placeholder", payload)
	}
	if got := merged[0].Entries[len(merged[0].Entries)-1].Kind; got != marotte.EntryKindTurnClose {
		t.Errorf("last entry of the inserted turn is %s, want the closer appended last", got)
	}
}

// TestMergeEntries_TheEmptyTurnRetryPairsOnlyTheRetry is why rule one is session-scoped: both
// turns carry one prompt id in two sessions.
func TestMergeEntries_TheEmptyTurnRetryPairsOnlyTheRetry(t *testing.T) {
	t.Parallel()
	record := []recordTurn{
		recTurn(t, "T1",
			openRow("T1", 1, &marotte.EntryPrompt{ID: "P", Text: "go"}),
			bindRow("T1:e1", "kas-P", "sid-0"),
			liveClose("T1:e2", marotte.TurnOutcomeEmpty, "end_turn"),
		),
		recTurn(t, "T2",
			openRow("T2", 2, &marotte.EntryPrompt{ID: "P", Text: "go"}),
			bindRow("T2:e1", "kas-retry", "sid-1"),
			textRow("S", "", "second time"),
			liveClose("T2:e2", marotte.TurnOutcomeCompleted, "end_turn"),
		),
	}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-retry", Text: "go"}),
		textRow("S", "", "second time"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 2 {
		t.Fatalf("merged %d turns, want 2 — nothing may be inserted:\n%s", len(merged), dumpMerged(merged))
	}
	// The empty turn is untouched; the retry is paired.
	if got := merged[0].Entries[0].Turn; got != "T1" {
		t.Errorf("first merged turn is %q, want the empty turn T1", got)
	}
	if got := merged[1].Entries[0].Turn; got != "T2" {
		t.Errorf("second merged turn is %q, want the retry T2", got)
	}
	if got := countKind(merged[0], marotte.EntryKindText); got != 0 {
		t.Errorf("the empty turn gained %d text entries, want 0 — it must not pair", got)
	}
}

// TestMergeEntries_AnOutOfScopeBindStaysUnpaired pins that an out-of-scope bind offers nothing.
func TestMergeEntries_AnOutOfScopeBindStaysUnpaired(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "P", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-other"),
		liveClose("T1:e2", marotte.TurnOutcomeEmpty, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if !changed {
		t.Fatalf("changed = false, want true — the unpaired projected turn is inserted")
	}
	if len(merged) != 2 {
		t.Fatalf("merged %d turns, want 2 (the insertion plus the record's):\n%s", len(merged), dumpMerged(merged))
	}
}

// TestMergeEntries_AWithheldBindPairsByTheFirstContentID pins rule two for a turn whose bind never arrived.
func TestMergeEntries_AWithheldBindPairsByTheFirstContentID(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "P", Text: "go"}),
		textRow("S", "", "answer"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 || changed {
		t.Fatalf("merged %d turns, changed=%v; want 1 turn and no change:\n%s",
			len(merged), changed, dumpMerged(merged))
	}
}

// TestMergeEntries_ARecordLaneOutranksADisagreeingProjectedOne pins the record's live lane and the logged disagreement.
func TestMergeEntries_ARecordLaneOutranksADisagreeingProjectedOne(t *testing.T) {
	logs := captureLogs(t)
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		callRow("call-1", "d-9", ""),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		callRow("call-1", "d-other", ""),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	call := entryIn(t, merged[0], marotte.EntryKindToolCall)
	if call.Lane != "d-9" {
		t.Errorf("lane = %q, want the record's %q", call.Lane, "d-9")
	}
	if got := logs.String(); !strings.Contains(got, "another lane than the record") {
		t.Errorf("logged %q, want a lane-disagreement warning", got)
	}
}

// TestMergeEntries_AnEmptyRecordLaneTakesTheProjectedOne is the other half of the lane rule.
func TestMergeEntries_AnEmptyRecordLaneTakesTheProjectedOne(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		callRow("call-1", "", ""),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		callRow("call-1", "d-9", ""),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if call := entryIn(t, merged[0], marotte.EntryKindToolCall); call.Lane != "d-9" {
		t.Errorf("lane = %q, want the projected %q", call.Lane, "d-9")
	}
	if !changed {
		t.Errorf("changed = false, want true — the lane moved")
	}
}

// TestMergeEntries_AReplayedInvocationPairsWithItsLiveCard pins that KAS's replayed invocation,
// recorded under the live id plus a suffix, merges into the live card and its result.
func TestMergeEntries_AReplayedInvocationPairsWithItsLiveCard(t *testing.T) {
	t.Parallel()
	c := loadKASCorpusFile(t, "delegate")
	d := newKASDrive(t, c.Live)
	d.run()
	projected := d.projectReplay(c.Replay)
	log := logOf(t, d.cs, kasChat)
	var actionID, delegateID string
	for _, e := range entriesOfKind(t, log, marotte.EntryKindToolCall) {
		var p marotte.EntryToolCall
		decodePayload(t, e, &p)
		if e.Lane == "" && p.AgentSubtaskID != "" {
			actionID, delegateID = e.ID, p.AgentSubtaskID
		}
	}
	if actionID == "" {
		t.Fatalf("the live record holds no invocation card:\n%s", dumpEntries(log))
	}

	merged, _ := mergeEntries(recordTurnsOf(log, nil), projected, d.sid)
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1:\n%s", len(merged), dumpMerged(merged))
	}
	var cards, results []string
	for _, e := range merged[0].Entries {
		switch e.Kind {
		case marotte.EntryKindToolCall:
			var p marotte.EntryToolCall
			decodePayload(t, e, &p)
			if e.Lane == "" && p.AgentSubtaskID == delegateID {
				cards = append(cards, e.ID)
			}
		case marotte.EntryKindToolResult:
			if e.Lane == "" && strings.HasPrefix(e.ID, actionID) {
				results = append(results, e.ID)
			}
		default:
		}
	}
	if !slices.Equal(cards, []string{actionID}) {
		t.Errorf("invocation cards = %v, want the record's one %q:\n%s", cards, actionID, dumpMerged(merged))
	}
	if !slices.Equal(results, []string{marotte.ToolResultID(actionID)}) {
		t.Errorf("invocation results = %v, want the record's one %q:\n%s", results, marotte.ToolResultID(actionID), dumpMerged(merged))
	}
}

// TestMergeEntries_ASynthesizedCloserYieldsToKASsOwnAccount pins the placeholder yielding.
func TestMergeEntries_ASynthesizedCloserYieldsToKASsOwnAccount(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		callRow("call-1", "", ""),
		resultRow("call-1", "", marotte.ToolAborted),
		placeholderClose("T1:e1"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		callRow("call-1", "", ""),
		resultRow("call-1", "", marotte.ToolFailed),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if !changed {
		t.Fatalf("changed = false, want true:\n%s", dumpMerged(merged))
	}
	var closer marotte.EntryTurnClose
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindTurnClose), &closer)
	if closer.Outcome != marotte.TurnOutcomeCancelled || closer.StopReasonRaw != "cancelled" {
		t.Errorf("closer = %+v, want KAS's own cancelled account", closer)
	}
	if closer.Model != "model-a" {
		t.Errorf("model = %q, want the record's — the replay carries none", closer.Model)
	}
	var res marotte.EntryToolResult
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindToolResult), &res)
	if res.Status != marotte.ToolFailed {
		t.Errorf("result status = %q, want %q — `aborted` is a close-time inference",
			res.Status, marotte.ToolFailed)
	}
}

// TestMergeEntries_AWatchedAbortKeepsAgainstKASsFailed pins the reload half of the stop grade:
// under the live process's own closer, a stopped call stays `aborted` against KAS's `failed`
// (its Canceled mapping), and still yields to a `completed` the process never saw.
func TestMergeEntries_AWatchedAbortKeepsAgainstKASsFailed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		replayed marotte.ToolStatus
		want     marotte.ToolStatus
	}{
		{name: "KAS says failed", replayed: marotte.ToolFailed, want: marotte.ToolAborted},
		{name: "KAS says completed", replayed: marotte.ToolCompleted, want: marotte.ToolCompleted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			record := []recordTurn{recTurn(t, "T1",
				openRow("T1", 1, nil),
				callRow("call-1", "", ""),
				resultRow("call-1", "", marotte.ToolAborted),
				liveClose("T1:e1", marotte.TurnOutcomeCancelled, "cancelled"),
			)}
			projected := []translate.ProjectedTurn{projTurn(t, "P1",
				openRow("P1", 0, nil),
				callRow("call-1", "", ""),
				resultRow("call-1", "", c.replayed),
				closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled"}),
			)}

			merged, _ := mergeEntries(record, projected, "sid-1")
			var res marotte.EntryToolResult
			decodePayload(t, entryIn(t, merged[0], marotte.EntryKindToolResult), &res)
			if res.Status != c.want {
				t.Errorf("merged status over a replayed %q = %q, want %q", c.replayed, res.Status, c.want)
			}
		})
	}
}

// TestMergeEntries_ALiveCloserIsNotReplaced pins that only the placeholder yields.
func TestMergeEntries_ALiveCloserIsNotReplaced(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "done"),
		liveClose("T1:e1", marotte.TurnOutcomeInterrupted, "interrupted"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "done"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	var closer marotte.EntryTurnClose
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindTurnClose), &closer)
	if closer.Outcome != marotte.TurnOutcomeInterrupted {
		t.Errorf("outcome = %q, want the record's %q", closer.Outcome, marotte.TurnOutcomeInterrupted)
	}
	if changed {
		t.Errorf("changed = true, want false:\n%s", dumpMerged(merged))
	}
}

// TestMergeEntries_ATextlessSteerLearnsItsTextAndSeverity pins the fill of KAS-persisted fields,
// keeping the record's state and position.
func TestMergeEntries_ATextlessSteerLearnsItsTextAndSeverity(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "working"),
		steerRow("notify-1", marotte.EntrySteer{
			State:  marotte.SteerStateDropped,
			Origin: marotte.SteerOriginAgent,
		}),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		steerRow("notify-1", marotte.EntrySteer{
			Text:     "the step needs a decision",
			Origin:   marotte.SteerOriginAgent,
			Severity: "warning",
		}),
		textRow("S", "", "working"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if !changed {
		t.Fatalf("changed = false, want true:\n%s", dumpMerged(merged))
	}
	var steer marotte.EntrySteer
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindSteer), &steer)
	if steer.Text != "the step needs a decision" {
		t.Errorf("text = %q, want the replayed bare text", steer.Text)
	}
	if steer.Severity != "warning" {
		t.Errorf("severity = %q, want the replayed notification status", steer.Severity)
	}
	if steer.State != marotte.SteerStateDropped {
		t.Errorf("state = %q, want the record's %q — KAS's log cannot say whether the model read it",
			steer.State, marotte.SteerStateDropped)
	}
	if steer.Reason != "" {
		t.Errorf("reason = %q, want empty — reason has one writer, the insertion rule", steer.Reason)
	}
	// The record's position is the injection point, so the steer stays after the text it interrupted.
	want := []string{"T1", "S", "notify-1", "T1:e1"}
	if got := idsOf(merged[0]); !equalStrings(got, want) {
		t.Errorf("entry ids = %v, want %v:\n%s", got, want, dumpMerged(merged))
	}
}

// TestMergeEntries_RecordlessSteersBecomeDroppedRestarts is rule 3's stamp.
func TestMergeEntries_RecordlessSteersBecomeDroppedRestarts(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "working"),
		steerRow("steer-paired", marotte.EntrySteer{
			Text:   "read this one",
			State:  marotte.SteerStateRead,
			Origin: marotte.SteerOriginUser,
		}),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "working"),
		steerRow("steer-paired", marotte.EntrySteer{Text: "read this one", Origin: marotte.SteerOriginUser}),
		steerRow("steer-lost-1", marotte.EntrySteer{Text: "and this", Origin: marotte.SteerOriginUser}),
		steerRow("steer-lost-2", marotte.EntrySteer{Text: "and that", Origin: marotte.SteerOriginUser}),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if !changed {
		t.Fatalf("changed = false, want true:\n%s", dumpMerged(merged))
	}
	dropped, read := 0, 0
	for _, e := range merged[0].Entries {
		if e.Kind != marotte.EntryKindSteer {
			continue
		}
		var steer marotte.EntrySteer
		decodePayload(t, e, &steer)
		switch steer.State {
		case marotte.SteerStateDropped:
			dropped++
			if steer.Reason != marotte.SteerReasonRestart {
				t.Errorf("steer %s reason = %q, want %q", e.ID, steer.Reason, marotte.SteerReasonRestart)
			}
		case marotte.SteerStateRead:
			read++
			if steer.Reason != "" {
				t.Errorf("paired steer %s carries reason %q, want none", e.ID, steer.Reason)
			}
		default:
			t.Errorf("steer %s state = %q, want read or dropped — never not-known", e.ID, steer.State)
		}
	}
	if dropped != 2 || read != 1 {
		t.Errorf("merged %d dropped and %d read steers, want 2 and 1:\n%s", dropped, read, dumpMerged(merged))
	}
}

// KAS replays every steer it was sent, a carried one too. A row the record carried as a prompt
// (turn_open.prompt.resends) or re-sent under a fresh id (steer.resends) has no entry under its
// own key, and must not come back as a `dropped, restart` note in the turn it was sent in.
func TestMergeEntries_ASteerTheRecordCarriedIsNotReinserted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		carrier []entryRow
	}{
		{
			name: "carried_as_the_next_prompt",
			carrier: []entryRow{openRow("T2", 2, &marotte.EntryPrompt{
				ID: "m-2", Text: "second\n\nfirst", Resends: []string{"steer-b", "steer-a"},
			})},
		},
		{
			name: "resent_as_one_steer",
			carrier: []entryRow{
				openRow("T2", 2, nil),
				steerRow("steer-fresh", marotte.EntrySteer{
					Text: "second\n\nfirst", Origin: marotte.SteerOriginUser, State: marotte.SteerStateRead,
					Resends: []string{"steer-b", "steer-a"},
				}),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := []recordTurn{
				recTurn(t, "T1",
					openRow("T1", 1, nil),
					textRow("S1", "", "working"),
					liveClose("T1:e1", marotte.TurnOutcomeCancelled, "cancelled"),
				),
				recTurn(t, "T2", append(tc.carrier,
					textRow("S2", "", "reading it"),
					liveClose("T2:e1", marotte.TurnOutcomeCompleted, "end_turn"),
				)...),
			}
			projected := []translate.ProjectedTurn{
				projTurn(t, "P1",
					openRow("P1", 0, nil),
					textRow("S1", "", "working"),
					steerRow("steer-a", marotte.EntrySteer{Text: "first", Origin: marotte.SteerOriginUser}),
					steerRow("steer-b", marotte.EntrySteer{Text: "second", Origin: marotte.SteerOriginUser}),
					closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled"}),
				),
				projTurn(t, "P2",
					openRow("P2", 0, nil),
					textRow("S2", "", "reading it"),
					closeRow("P2:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
				),
			}

			merged, changed := mergeEntries(record, projected, "sid-1")

			if changed {
				t.Errorf("mergeEntries changed = true, want false: the record carried both steers:\n%s", dumpMerged(merged))
			}
			for _, turn := range merged {
				for _, e := range turn.Entries {
					if e.ID == "steer-a" || e.ID == "steer-b" {
						t.Errorf("merged turn %s holds steer %s %s, want none: the record carried it", e.Turn, e.ID, e.Payload)
					}
				}
			}
		})
	}
}

// An unpaired projected turn whose only content is a carried steer is not inserted: it would
// render as a blank turn. One that keeps its prompt is inserted, less the carried steer.
func TestMergeEntries_AnInsertedTurnLosesItsCarriedSteers(t *testing.T) {
	t.Parallel()
	carrier := recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "first", Resends: []string{"steer-a"}}),
		textRow("S", "", "working"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)
	answered := projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "working"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)
	carried := steerRow("steer-a", marotte.EntrySteer{Text: "first", Origin: marotte.SteerOriginUser})
	sentIn := marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled"}

	t.Run("steer_only", func(t *testing.T) {
		projected := []translate.ProjectedTurn{
			projTurn(t, "P0", openRow("P0", 0, nil), carried, closeRow("P0:e1", sentIn)),
			answered,
		}

		merged, changed := mergeEntries([]recordTurn{carrier}, projected, "sid-1")

		if changed || len(merged) != 1 {
			t.Errorf("mergeEntries = %d turns, changed %v; want the record's one turn, unchanged:\n%s", len(merged), changed, dumpMerged(merged))
		}
	})
	t.Run("with_a_prompt", func(t *testing.T) {
		prompt := &marotte.EntryPrompt{ID: "m-lost", Text: "the prompt the record lacks"}
		projected := []translate.ProjectedTurn{
			projTurn(t, "P0", openRow("P0", 0, prompt), carried, closeRow("P0:e1", sentIn)),
			answered,
		}

		merged, changed := mergeEntries([]recordTurn{carrier}, projected, "sid-1")

		if !changed || len(merged) != 2 {
			t.Fatalf("mergeEntries = %d turns, changed %v; want the recovered prompt turn inserted before T1:\n%s", len(merged), changed, dumpMerged(merged))
		}
		open, ok := turnOpenOf(merged[0].Entries)
		if !ok || open.Prompt == nil || open.Prompt.ID != prompt.ID {
			t.Errorf("merged[0] turn_open = %+v (ok %v), want the prompt %q", open, ok, prompt.ID)
		}
		if n := countKind(merged[0], marotte.EntryKindSteer); n != 0 {
			t.Errorf("merged[0] holds %d steers, want 0: T1's prompt carries steer-a:\n%s", n, dumpMerged(merged))
		}
	})
}

// TestMergeEntries_AResumedSessionsHistoryLandsAheadOfThePrompt pins the head rule: the open
// prompt turn is unpaired, so it cannot anchor.
func TestMergeEntries_AResumedSessionsHistoryLandsAheadOfThePrompt(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1", openRow("T1", 1, &marotte.EntryPrompt{ID: "m-new", Text: "carry on"}))}
	var projected []translate.ProjectedTurn
	const k = 3
	for i := range k {
		id := fmt.Sprintf("P%d", i)
		projected = append(projected, projTurn(t, id,
			openRow(id, 0, nil),
			textRow(fmt.Sprintf("S%d", i), "", "history"),
			closeRow(id+":e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
		))
	}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if !changed {
		t.Fatalf("changed = false, want true")
	}
	if len(merged) != k+1 {
		t.Fatalf("merged %d turns, want %d:\n%s", len(merged), k+1, dumpMerged(merged))
	}
	for i := range k {
		want := fmt.Sprintf("P%d", i)
		if got := merged[i].Entries[0].Turn; got != want {
			t.Errorf("merged turn %d is %q, want the inserted %q in KAS order", i, got, want)
		}
	}
	last := merged[k]
	if got := last.Entries[0].Turn; got != "T1" {
		t.Errorf("last merged turn is %q, want the record's own prompt turn", got)
	}
	var open marotte.EntryTurnOpen
	decodePayload(t, entryIn(t, last, marotte.EntryKindTurnOpen), &open)
	if open.N != k+1 {
		t.Errorf("the prompt turn's n = %d, want %d — an inserted turn shifts the turns after it", open.N, k+1)
	}
	// The record's turn keeps its id.
	if got := entryIn(t, last, marotte.EntryKindTurnOpen).ID; got != "T1" {
		t.Errorf("the prompt turn's turn_open id = %q, want the record's", got)
	}
	// Still the live prompt turn: no synthesized closer.
	if len(last.Entries) != 1 {
		t.Errorf("the kept prompt turn holds %d entries, want its turn_open alone:\n%s",
			len(last.Entries), dumpMerged(merged))
	}
}

// TestMergeEntries_ARecordSaySplitAtAnAckKeepsEverySegment pins that segments are never merged
// and the excess lands on the last one.
func TestMergeEntries_ARecordSaySplitAtAnAckKeepsEverySegment(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "first half "),
		entryRow{
			kind: marotte.EntryKindSteerAck, id: marotte.SteerAckID("steer-1"),
			payload: marotte.EntrySteerAck{SteerID: "steer-1", Text: "used tabs"},
		},
		textRow(marotte.SaySegmentID("S", 2), "", "second half"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "first half second half and a lost tail"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if !changed {
		t.Fatalf("changed = false, want true — the tail was appended:\n%s", dumpMerged(merged))
	}
	want := []string{"T1", "S", marotte.SteerAckID("steer-1"), marotte.SaySegmentID("S", 2), "T1:e1"}
	if got := idsOf(merged[0]); !equalStrings(got, want) {
		t.Fatalf("entry ids = %v, want %v — every segment and the ack between them:\n%s",
			got, want, dumpMerged(merged))
	}
	var first, second marotte.EntryText
	decodePayload(t, merged[0].Entries[1], &first)
	decodePayload(t, merged[0].Entries[3], &second)
	if first.Text != "first half " {
		t.Errorf("first segment = %q, want it untouched", first.Text)
	}
	if second.Text != "second half and a lost tail" {
		t.Errorf("last segment = %q, want the excess appended to it", second.Text)
	}
}

// TestMergeEntries_AMessageAheadOfAWholeSayPairsBoth pins the record a mid-stream workflow
// message leaves: its row ahead of the whole say, which KAS's replay holds as one message with
// the row after it. Both pair, nothing is inserted and the say is one entry.
func TestMergeEntries_AMessageAheadOfAWholeSayPairsBoth(t *testing.T) {
	t.Parallel()
	const words = "Task 12 round 3, seat A: APPROVE."
	thinking := func(text string) entryRow {
		return entryRow{kind: marotte.EntryKindThinking, id: "S", payload: marotte.EntryThinking{Text: text}}
	}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		steerRow(marotte.WorkflowMessageIDPrefix+"1", marotte.EntrySteer{
			Text: words, Origin: marotte.SteerOriginStep, Step: "review-a", ProducedTs: 5,
		}),
		entryRow{
			kind: marotte.EntryKindSteerDelivered, id: marotte.SteerDeliveredID(marotte.WorkflowMessageIDPrefix + "1"),
			payload: marotte.EntrySteerDelivered{SteerID: marotte.WorkflowMessageIDPrefix + "1", KASID: "notify-1", ReadTs: 9},
		},
		thinking("I need to locate the arrapi agent on Agent Mail, register"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		thinking("I need to locate the arrapi agent on Agent Mail, register"),
		steerRow("notify-1", marotte.EntrySteer{Text: words, Origin: marotte.SteerOriginStep}),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	want := []string{
		"T1", marotte.WorkflowMessageIDPrefix + "1",
		marotte.SteerDeliveredID(marotte.WorkflowMessageIDPrefix + "1"), "S", "T1:e1",
	}
	if got := idsOf(merged[0]); !equalStrings(got, want) {
		t.Fatalf("entry ids = %v, want %v:\n%s", got, want, dumpMerged(merged))
	}
	if changed {
		t.Errorf("changed = true, want the record standing as it is:\n%s", dumpMerged(merged))
	}
	if n := countKind(merged[0], marotte.EntryKindThinking); n != 1 {
		t.Errorf("the merged turn holds %d thinking entries, want one", n)
	}
}

// TestMergeEntries_ADivergingSayKeepsTheRecordsText pins the no-prefix case.
func TestMergeEntries_ADivergingSayKeepsTheRecordsText(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "the record's own words"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "something else entirely, and longer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	var say marotte.EntryText
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindText), &say)
	if say.Text != "the record's own words" {
		t.Errorf("text = %q, want the record's kept", say.Text)
	}
	if changed {
		t.Errorf("changed = true, want false:\n%s", dumpMerged(merged))
	}
}

// A compaction that committed after a new prompt advanced the session is filed after the turn newest at its start,
// where a reload replays its separator, so the live entry and the replayed one pair into one.
func TestMergeEntries_ALateCommittedCompactionIsOneEntry(t *testing.T) {
	t.Parallel()
	summary := "we agreed to keep the index in memory"
	id := marotte.CompactionEntryID([]byte(summary), 1)
	compaction := entryRow{
		kind: marotte.EntryKindCompaction, id: id,
		payload: marotte.EntryCompaction{Summary: summary},
	}
	record := []recordTurn{
		recTurn(t, "T1",
			openRow("T1", 1, nil),
			textRow("S1", "", "the first answer"),
			liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
			compaction,
		),
		recTurn(t, "T2",
			openRow("T2", 2, nil),
			textRow("S2", "", "the second answer"),
			liveClose("T2:e1", marotte.TurnOutcomeCompleted, "end_turn"),
		),
	}
	projected := []translate.ProjectedTurn{
		projTurn(t, "P1",
			openRow("P1", 0, nil),
			textRow("S1", "", "the first answer"),
			closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
			compaction,
		),
		projTurn(t, "P2",
			openRow("P2", 0, nil),
			textRow("S2", "", "the second answer"),
			closeRow("P2:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
		),
	}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 2 {
		t.Fatalf("merged %d turns, want 2:\n%s", len(merged), dumpMerged(merged))
	}
	if got := countKind(merged[0], marotte.EntryKindCompaction); got != 1 {
		t.Errorf("the first turn holds %d compaction entries, want 1:\n%s", got, dumpMerged(merged))
	}
	if got := countKind(merged[1], marotte.EntryKindCompaction); got != 0 {
		t.Errorf("the advancing turn holds %d compaction entries, want 0:\n%s", got, dumpMerged(merged))
	}
}

// TestMergeEntries_AMidTurnCompactionIsOneTurnOnBothSides pins that a compaction pairs in place.
func TestMergeEntries_AMidTurnCompactionIsOneTurnOnBothSides(t *testing.T) {
	t.Parallel()
	summary := "we agreed to keep the index in memory"
	id := marotte.CompactionEntryID([]byte(summary), 1)
	compaction := entryRow{
		kind: marotte.EntryKindCompaction, id: id,
		payload: marotte.EntryCompaction{Summary: summary},
	}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "before"),
		compaction,
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "before"),
		compaction,
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, changed := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 || changed {
		t.Fatalf("merged %d turns, changed=%v; want 1 turn and no change:\n%s",
			len(merged), changed, dumpMerged(merged))
	}
	if got := countKind(merged[0], marotte.EntryKindCompaction); got != 1 {
		t.Errorf("merged turn holds %d compaction entries, want 1:\n%s", got, dumpMerged(merged))
	}
}

// TestMergeEntries_TwoUnpairedCompactionsAreReported pins two rows, not a silent drop.
func TestMergeEntries_TwoUnpairedCompactionsAreReported(t *testing.T) {
	logs := captureLogs(t)
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "before"),
		entryRow{
			kind: marotte.EntryKindCompaction, id: "compaction-aaaa",
			payload: marotte.EntryCompaction{Summary: "the record's summary"},
		},
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "before"),
		entryRow{
			kind: marotte.EntryKindCompaction, id: "compaction-bbbb",
			payload: marotte.EntryCompaction{Summary: "the replay's summary"},
		},
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if got := countKind(merged[0], marotte.EntryKindCompaction); got != 2 {
		t.Errorf("merged turn holds %d compaction entries, want both:\n%s", got, dumpMerged(merged))
	}
	got := logs.String()
	if !strings.Contains(got, "different summary bytes") ||
		!strings.Contains(got, "compaction-aaaa") || !strings.Contains(got, "compaction-bbbb") {
		t.Errorf("logged %q, want a warning naming both compaction ids", got)
	}
}

// TestMergeEntries_ASecondMergeChangesNothing pins one turn_open and one turn_close per paired
// turn, after one merge and after two.
func TestMergeEntries_ASecondMergeChangesNothing(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("S", "", "answer"),
		placeholderClose("T1:e2"),
	)}
	projected := []translate.ProjectedTurn{
		projTurn(t, "P0", openRow("P0", 0, nil), textRow("S0", "", "older")),
		projTurn(t, "P1",
			openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
			textRow("S", "", "answer and its lost tail"),
			steerRow("steer-lost", marotte.EntrySteer{Text: "unread", Origin: marotte.SteerOriginUser}),
			closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled"}),
		),
	}

	first, changed := mergeEntries(record, projected, "sid-1")
	if !changed {
		t.Fatalf("first merge reported no change:\n%s", dumpMerged(first))
	}
	for i := range first {
		if got := countKind(first[i], marotte.EntryKindTurnOpen); got != 1 {
			t.Errorf("turn %d holds %d turn_open entries, want 1:\n%s", i, got, dumpMerged(first))
		}
		if got := countKind(first[i], marotte.EntryKindTurnClose); got != 1 {
			t.Errorf("turn %d holds %d turn_close entries, want 1:\n%s", i, got, dumpMerged(first))
		}
	}
	second, changedAgain := mergeEntries(mergedAsRecord(first), projected, "sid-1")
	if changedAgain {
		t.Errorf("second merge reported a change:\nfirst:\n%s\nsecond:\n%s",
			dumpMerged(first), dumpMerged(second))
	}
	if dumpMerged(first) != dumpMerged(second) {
		t.Errorf("second merge differs:\nfirst:\n%s\nsecond:\n%s", dumpMerged(first), dumpMerged(second))
	}
}

func mergedAsRecord(turns []mergedTurn) []recordTurn {
	out := make([]recordTurn, 0, len(turns))
	for i := range turns {
		out = append(out, recordTurn{Entries: turns[i].Entries})
	}
	return out
}

// TestRecordTurnsOf_OrdersByFileOrderAndSeq pins file order, not stored n (a revert reuses
// ordinals), entries seq-sorted with the turn_open leading.
func TestRecordTurnsOf_OrdersByFileOrderAndSeq(t *testing.T) {
	t.Parallel()
	// T2's line is first and its n higher, so file order and n order disagree.
	entries := []marotte.Entry{
		entryOf(t, "T2", 0, marotte.EntryKindTurnOpen, "T2", "", marotte.EntryTurnOpen{N: 2}),
		entryOf(t, "T1", 1, marotte.EntryKindText, "S1", "", marotte.EntryText{Text: "b"}),
		entryOf(t, "T1", 0, marotte.EntryKindTurnOpen, "T1", "", marotte.EntryTurnOpen{N: 1}),
		entryOf(t, "T2", 1, marotte.EntryKindText, "S2", "", marotte.EntryText{Text: "c"}),
	}
	turns := recordTurnsOf(entries, nil)
	if len(turns) != 2 {
		t.Fatalf("grouped %d turns, want 2", len(turns))
	}
	if turns[0].Entries[0].Turn != "T2" || turns[1].Entries[0].Turn != "T1" {
		t.Errorf("turn order = %q, %q; want T2 then T1, the order the read held them in",
			turns[0].Entries[0].Turn, turns[1].Entries[0].Turn)
	}
	if turns[0].Entries[0].Kind != marotte.EntryKindTurnOpen {
		t.Errorf("T2 leads with %s, want its turn_open first", turns[0].Entries[0].Kind)
	}
	if got := turns[1].Entries[0].Seq; got != 0 {
		t.Errorf("T1 leads with seq %d, want its seq-0 turn_open: the within-turn sort is gone", got)
	}
}

// TestRecordTurnsOf_StampsTheRevertedSet pins the flag from the log's own scan.
func TestRecordTurnsOf_StampsTheRevertedSet(t *testing.T) {
	t.Parallel()
	entries := []marotte.Entry{
		entryOf(t, "T1", 0, marotte.EntryKindTurnOpen, "T1", "", marotte.EntryTurnOpen{N: 1}),
		entryOf(t, "T2", 0, marotte.EntryKindTurnOpen, "T2", "", marotte.EntryTurnOpen{N: 2}),
	}
	turns := recordTurnsOf(entries, map[string]struct{}{"T2": {}})
	if len(turns) != 2 {
		t.Fatalf("grouped %d turns, want 2", len(turns))
	}
	if turns[0].Reverted {
		t.Errorf("T1 is marked reverted, and the set does not name it")
	}
	if !turns[1].Reverted {
		t.Errorf("T2 is not marked reverted, so a projected turn can pair with a turn the " +
			"rewind hid and resurrect it")
	}
}

// TestRecordTurnsOf_ATurnWithNoOpenIsSkippedAndSaidOutLoud pins the skip and its log.
func TestRecordTurnsOf_ATurnWithNoOpenIsSkippedAndSaidOutLoud(t *testing.T) {
	logs := captureLogs(t)
	entries := []marotte.Entry{
		entryOf(t, "T1", 0, marotte.EntryKindTurnOpen, "T1", "", marotte.EntryTurnOpen{N: 1}),
		entryOf(t, "orphan", 3, marotte.EntryKindText, "S", "", marotte.EntryText{Text: "x"}),
	}
	turns := recordTurnsOf(entries, nil)
	if len(turns) != 1 {
		t.Fatalf("grouped %d turns, want 1", len(turns))
	}
	if got := logs.String(); !strings.Contains(got, "no turn_open") {
		t.Errorf("logged %q, want a warning naming the skipped turn", got)
	}
}

func turnCloseEntry(c marotte.EntryTurnClose) *marotte.Entry {
	e := &marotte.Entry{Kind: marotte.EntryKindTurnClose}
	setPayload(e, c)
	return e
}

func toolResultEntry(r marotte.EntryToolResult) *marotte.Entry {
	e := &marotte.Entry{Kind: marotte.EntryKindToolResult}
	setPayload(e, r)
	return e
}

// TestUnionTurnClose_PlaceholderTakesProjectedRefusal pins that a recovered `refused` keeps its callout.
func TestUnionTurnClose_PlaceholderTakesProjectedRefusal(t *testing.T) {
	t.Parallel()
	out := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeInterrupted,
		StopReasonRaw: string(marotte.StopReasonUnterminated),
	})
	proj := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeRefused,
		StopReasonRaw: string(marotte.StopReasonRefusal),
		Refusal:       &marotte.RefusalInfo{Category: "c"},
	})

	unionTurnClose(out, proj)

	var got marotte.EntryTurnClose
	decodePayload(t, *out, &got)
	if got.Outcome != marotte.TurnOutcomeRefused || got.Refusal == nil || got.Refusal.Category != "c" {
		t.Errorf("unioned closer = outcome %q refusal %+v, want refused with category c", got.Outcome, got.Refusal)
	}
}

// TestUnionTurnClose_RealCloserKeepsItsRefusal: a closer a process wrote is the
// record's, refusal included.
func TestUnionTurnClose_RealCloserKeepsItsRefusal(t *testing.T) {
	t.Parallel()
	out := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeRefused,
		StopReasonRaw: string(marotte.StopReasonRefusal),
		Refusal:       &marotte.RefusalInfo{Category: "a"},
	})
	proj := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeRefused,
		StopReasonRaw: string(marotte.StopReasonRefusal),
		Refusal:       &marotte.RefusalInfo{Category: "b"},
	})

	unionTurnClose(out, proj)

	var got marotte.EntryTurnClose
	decodePayload(t, *out, &got)
	if got.Refusal == nil || got.Refusal.Category != "a" {
		t.Errorf("unioned closer refusal = %+v, want the record's category a", got.Refusal)
	}
}

// TestUnionTurnClose_FailureKindMovesWithTheConclusion pins the kind travelling with the conclusion.
func TestUnionTurnClose_FailureKindMovesWithTheConclusion(t *testing.T) {
	t.Parallel()
	placeholder := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeInterrupted,
		StopReasonRaw: string(marotte.StopReasonUnterminated),
		FailureKind:   marotte.FailureKindContextLimit,
	})
	proj := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeCompleted,
		StopReasonRaw: string(marotte.StopReasonEndTurn),
	})
	unionTurnClose(placeholder, proj)
	var got marotte.EntryTurnClose
	decodePayload(t, *placeholder, &got)
	if got.FailureKind != "" {
		t.Errorf("placeholder took a completed conclusion but kept failure_kind %q", got.FailureKind)
	}

	real := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeInterrupted,
		StopReasonRaw: string(marotte.StopReasonInterrupted),
		FailureKind:   marotte.FailureKindContextLimit,
	})
	unionTurnClose(real, proj)
	decodePayload(t, *real, &got)
	if got.FailureKind != marotte.FailureKindContextLimit {
		t.Errorf("a real closer's failure_kind = %q, want it kept", got.FailureKind)
	}
}

func TestUnionToolResult_FillsAnOffloadOnlyTheReplayHolds(t *testing.T) {
	t.Parallel()
	off := &marotte.ToolOffload{Path: "/k/sessions/b/sess_1/tool-outputs/execute_bash-0a1b2c3d.txt", TotalChars: 40000}
	mk := func(r marotte.EntryToolResult) *marotte.Entry {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return &marotte.Entry{Kind: marotte.EntryKindToolResult, Payload: raw}
	}
	read := func(e *marotte.Entry) *marotte.ToolOffload {
		var r marotte.EntryToolResult
		if err := json.Unmarshal(e.Payload, &r); err != nil {
			t.Fatal(err)
		}
		return r.Offload
	}

	rec := mk(marotte.EntryToolResult{Status: marotte.ToolCompleted})
	unionToolResult(rec, mk(marotte.EntryToolResult{Status: marotte.ToolCompleted, Offload: off}), true, false)
	if got := read(rec); got == nil || *got != *off {
		t.Errorf("record offload after union = %+v, want the replay's %+v", got, off)
	}

	held := &marotte.ToolOffload{Path: "/k/held.txt", TotalChars: 1}
	rec = mk(marotte.EntryToolResult{Status: marotte.ToolCompleted, Offload: held})
	unionToolResult(rec, mk(marotte.EntryToolResult{Status: marotte.ToolCompleted, Offload: off}), true, false)
	if got := read(rec); got == nil || *got != *held {
		t.Errorf("record offload after union = %+v, want the record's own %+v kept", got, held)
	}
}

func TestUnionToolResult_FillsAnMcpAppOnlyTheReplayHolds(t *testing.T) {
	t.Parallel()
	app := &marotte.ToolMcpApp{ServerName: "weather", ToolName: "forecast", ResourceURI: "ui://weather/v"}
	mk := func(r marotte.EntryToolResult) *marotte.Entry {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return &marotte.Entry{Kind: marotte.EntryKindToolResult, Payload: raw}
	}
	read := func(e *marotte.Entry) *marotte.ToolMcpApp {
		var r marotte.EntryToolResult
		if err := json.Unmarshal(e.Payload, &r); err != nil {
			t.Fatal(err)
		}
		return r.McpApp
	}

	rec := mk(marotte.EntryToolResult{Status: marotte.ToolCompleted})
	unionToolResult(rec, mk(marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: app}), true, false)
	if got := read(rec); got == nil || got.ResourceURI != app.ResourceURI {
		t.Errorf("record mcp_app after union = %+v, want the replay's %+v", got, app)
	}

	held := &marotte.ToolMcpApp{ServerName: "held", ResourceURI: "ui://held/v", ResultCut: true}
	rec = mk(marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: held})
	unionToolResult(rec, mk(marotte.EntryToolResult{Status: marotte.ToolCompleted}), true, false)
	if got := read(rec); got == nil || got.ResourceURI != held.ResourceURI || !got.ResultCut {
		t.Errorf("record mcp_app after union = %+v, want the record's own %+v kept", got, held)
	}
}

// A crash's aborted result for a call a hook refused takes the replay's refusal and its text; a call the record saw
// reach a terminal ran, so it keeps no refusal.
func TestUnionToolResult_TakesTheReplayedHookRefusal(t *testing.T) {
	t.Parallel()
	refused := marotte.EntryToolResult{
		Status: marotte.ToolFailed, Output: "Tool \"execute_bash\" was intercepted", HookRefusal: &marotte.HookRefusal{Hook: "guard"},
	}
	for _, tt := range []struct {
		name   string
		record marotte.EntryToolResult
		ran    bool
		want   *marotte.HookRefusal
	}{
		{name: "an unwatched abort", record: marotte.ClosedResult(&marotte.ToolCall{}), want: refused.HookRefusal},
		{name: "a call that ran", record: marotte.EntryToolResult{Status: marotte.ToolAborted, TerminalID: "T"}},
		{name: "an abort beside the call's tool_ran", record: marotte.ClosedResult(&marotte.ToolCall{}), ran: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := toolResultEntry(tt.record)
			unionToolResult(rec, toolResultEntry(refused), false, tt.ran)
			var got marotte.EntryToolResult
			decodePayload(t, *rec, &got)
			if got.Status != marotte.ToolFailed || got.Provisional {
				t.Errorf("status = %q provisional = %v, want failed and final", got.Status, got.Provisional)
			}
			if (got.HookRefusal == nil) != (tt.want == nil) || (tt.want != nil && *got.HookRefusal != *tt.want) {
				t.Errorf("hook_refusal = %+v, want %+v", got.HookRefusal, tt.want)
			}
			if tt.want != nil && got.Output != refused.Output {
				t.Errorf("output = %q, want the refusal text", got.Output)
			}
		})
	}
}

// A replayed answer fills a crash-lost one; a recorded one stays.
func TestUnionToolResult_FillsAnInteractionOnlyTheReplayHolds(t *testing.T) {
	t.Parallel()
	proj := marotte.ToolInteraction{Type: "tool_approval", Outcome: "selected", Choice: "allow_always"}
	own := marotte.ToolInteraction{Type: "tool_approval", Outcome: "selected", Choice: "reject_once"}
	for _, tt := range []struct {
		record *marotte.ToolInteraction
		want   marotte.ToolInteraction
		name   string
	}{
		{name: "the record has none", want: proj},
		{name: "the record has its own", record: &own, want: own},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := toolResultEntry(marotte.EntryToolResult{Status: marotte.ToolCompleted, Interaction: tt.record})
			unionToolResult(rec, toolResultEntry(marotte.EntryToolResult{Status: marotte.ToolCompleted, Interaction: &proj}), true, false)
			var got marotte.EntryToolResult
			decodePayload(t, *rec, &got)
			if got.Interaction == nil || *got.Interaction != tt.want {
				t.Errorf("interaction after union = %+v, want %+v", got.Interaction, tt.want)
			}
		})
	}
}

// The placeholder takes KAS's completion facts; a process-written closer keeps its own.
func TestUnionTurnClose_PlaceholderTakesTheCompletionFacts(t *testing.T) {
	t.Parallel()
	proj := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:           marotte.TurnOutcomeFailed,
		StopReasonRaw:     "error",
		RequestIDs:        []string{"req-1"},
		RequestIDsLeftOut: 8,
		Recoveries:        []string{"empty"},
		Steering:          []string{"file:///w/a.md"},
		EngineErrorClass:  "ModelThrottleError",
		EngineErrorSource: marotte.EngineSourceGateway,
		ContextBreakdown:  &marotte.ContextBreakdown{TotalChars: 77},
		FirstOutput:       &marotte.TurnFirstOutput{TotalMs: 4200, SetupMs: 900},
	})
	placeholder := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeInterrupted,
		StopReasonRaw: string(marotte.StopReasonUnterminated),
	})
	unionTurnClose(placeholder, proj)
	var got marotte.EntryTurnClose
	decodePayload(t, *placeholder, &got)
	if !slices.Equal(got.RequestIDs, []string{"req-1"}) || got.RequestIDsLeftOut != 8 ||
		!slices.Equal(got.Recoveries, []string{"empty"}) || !slices.Equal(got.Steering, []string{"file:///w/a.md"}) ||
		got.EngineErrorClass != "ModelThrottleError" || got.EngineErrorSource != marotte.EngineSourceGateway || got.ContextBreakdown == nil || got.ContextBreakdown.TotalChars != 77 ||
		got.FirstOutput == nil || got.FirstOutput.TotalMs != 4200 {
		t.Errorf("placeholder after union = %+v, want the replay's completion facts", got)
	}

	real := turnCloseEntry(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeCompleted,
		StopReasonRaw: string(marotte.StopReasonEndTurn),
		RequestIDs:    []string{"req-own"},
	})
	unionTurnClose(real, proj)
	var kept marotte.EntryTurnClose
	decodePayload(t, *real, &kept)
	if !slices.Equal(kept.RequestIDs, []string{"req-own"}) || kept.ContextBreakdown != nil || kept.FirstOutput != nil {
		t.Errorf("a real closer after union = %+v, want its own facts kept", kept)
	}
}

// KAS's replay gives a labelled prompt's label as its text (acp-server.js: displayText ?? content).
func TestMergeEntries_ALabelledPromptPairsAndKeepsTheRecordsText(t *testing.T) {
	t.Parallel()
	prompt := &marotte.EntryPrompt{ID: "m-1", Text: "the whole instruction", Label: "Run task 2"}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, prompt),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("S1", "", "done"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "Run task 2"}),
		textRow("S1", "", "done"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1 (the labelled turn paired):\n%s", len(merged), dumpMerged(merged))
	}
	var open marotte.EntryTurnOpen
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindTurnOpen), &open)
	if open.Prompt == nil || open.Prompt.Text != prompt.Text || open.Prompt.Label != prompt.Label {
		t.Errorf("merged prompt = %+v, want the record's %+v", open.Prompt, prompt)
	}
}

func TestMergeEntries_AWorkflowMessagePairsByItsWords(t *testing.T) {
	t.Parallel()
	row := marotte.EntrySteer{Text: "part 1 done", Origin: marotte.SteerOriginStep, Step: "review", ProducedTs: 5}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "working"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
		steerRow(marotte.WorkflowMessageIDPrefix+"a", row),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "working"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
		steerRow("notify-kas-1", marotte.EntrySteer{Text: "part 1 done", Origin: marotte.SteerOriginStep, ProducedTs: 4}),
		steerRow("notify-kas-2", marotte.EntrySteer{Text: "part 2 done", Origin: marotte.SteerOriginStep, ProducedTs: 6}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	want := []string{"T1", "S", "T1:e1", marotte.WorkflowMessageIDPrefix + "a", "notify-kas-2"}
	if got := idsOf(merged[0]); !equalStrings(got, want) {
		t.Fatalf("entry ids = %v, want %v:\n%s", got, want, dumpMerged(merged))
	}
	var lost marotte.EntrySteer
	decodePayload(t, merged[0].Entries[4], &lost)
	if lost.State != "" || lost.Reason != "" {
		t.Errorf("a replay-only workflow message = %+v, want no read state and no drop reason", lost)
	}
}

func TestMergeEntries_AWorkflowMessageNeverPairsWithTheOppositeDirection(t *testing.T) {
	t.Parallel()
	out, in := marotte.WorkflowMessageIDPrefix+"out", marotte.WorkflowMessageIDPrefix+"in"
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "working"),
		steerRow(out, marotte.EntrySteer{Text: "ok", Origin: marotte.SteerOriginParent, Step: "review", ProducedTs: 3}),
		steerRow(in, marotte.EntrySteer{Text: "ok", Origin: marotte.SteerOriginStep, Step: "review", ProducedTs: 5}),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "working"),
		steerRow("notify-kas-1", marotte.EntrySteer{Text: "ok", Origin: marotte.SteerOriginStep, ProducedTs: 4}),
		steerRow("notify-kas-2", marotte.EntrySteer{Text: "ok", Origin: marotte.SteerOriginStep, ProducedTs: 6}),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	want := []string{"T1", "S", out, in, "notify-kas-2", "T1:e1"}
	if got := idsOf(merged[0]); !equalStrings(got, want) {
		t.Fatalf("entry ids = %v, want %v:\n%s", got, want, dumpMerged(merged))
	}
}

func deliveredRow(steerID, kasID string) entryRow {
	return entryRow{
		kind: marotte.EntryKindSteerDelivered, id: marotte.SteerDeliveredID(steerID),
		payload: marotte.EntrySteerDelivered{SteerID: steerID, KASID: kasID, ReadTs: 9},
	}
}

func TestMergeEntries_AWorkflowMessagePairsOnTheIDItsTakeUpNamed(t *testing.T) {
	t.Parallel()
	a, b := marotte.WorkflowMessageIDPrefix+"a", marotte.WorkflowMessageIDPrefix+"b"
	row := marotte.EntrySteer{Text: "done", Origin: marotte.SteerOriginStep, ProducedTs: 5}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		textRow("S", "", "working"),
		steerRow(a, row), deliveredRow(a, "notify-1"),
		steerRow(b, row), deliveredRow(b, "notify-2"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "working"),
		steerRow("notify-2", marotte.EntrySteer{Text: "done", Origin: marotte.SteerOriginStep, ProducedTs: 6}),
		steerRow("notify-x", marotte.EntrySteer{Text: "other", Origin: marotte.SteerOriginAgent}),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	want := []string{"T1", "S", a, marotte.SteerDeliveredID(a), b, "notify-x", marotte.SteerDeliveredID(b), "T1:e1"}
	if got := idsOf(merged[0]); !equalStrings(got, want) {
		t.Fatalf("entry ids = %v, want %v:\n%s", got, want, dumpMerged(merged))
	}
}

// The recorded shape of a restart that interrupted a prompt turn while KAS still queued it: the next load's replay
// carried a bracket pair with no timestamp and no content, inserted after that turn. No merged
// entry may keep ts 0: the inserted turn takes the time of the entry before it.
func TestMergeEntries_AnInsertedTurnWithNoTimestampTakesItsPredecessors(t *testing.T) {
	t.Parallel()
	const sid = "sess-blocked"
	rec := recTurn(t, "t-stopped",
		openRow("t-stopped", 5, &marotte.EntryPrompt{ID: "m-asked", Text: "check the build lanes"}),
		bindRow("t-stopped:e1", "kas-msg-1", sid),
		liveClose("t-stopped:e2", marotte.TurnOutcomeInterrupted, marotte.StopReasonInterrupted),
		steerRow("steer-late", marotte.EntrySteer{
			Text: "?", Origin: marotte.SteerOriginUser, State: marotte.SteerStateDropped, Reason: marotte.SteerReasonRestart,
		}),
	)
	for i, ts := range []int64{1000, 1100, 5000, 5100} {
		rec.Entries[i].Ts = ts
	}
	projected := []translate.ProjectedTurn{
		projTurn(t, "P-stopped", openRow("P-stopped", 0, &marotte.EntryPrompt{
			ID: "kas-msg-1", Text: "check the build lanes",
		})),
		projTurn(t, "proj-inserted",
			openRow("proj-inserted", 0, nil),
			closeRow("proj-inserted-close", marotte.EntryTurnClose{
				Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled",
			}),
		),
	}
	projected[0].Entries[0].Ts = 1090

	merged, changed := mergeEntries([]recordTurn{rec}, projected, sid)
	if !changed || len(merged) != 2 {
		t.Fatalf("merged %d turns (changed %v), want the stopped turn and the inserted one:\n%s", len(merged), changed, dumpMerged(merged))
	}
	for _, e := range merged[1].Entries {
		if e.Ts != 5100 {
			t.Errorf("inserted %s ts = %d, want 5100, the entry before it", e.Kind, e.Ts)
		}
	}
	for i := range merged {
		for _, e := range merged[i].Entries {
			if e.Ts == 0 {
				t.Errorf("merged %s %s has ts 0", e.Kind, e.ID)
			}
		}
	}
}

func wireOpenRow(id, kasTurn string) entryRow {
	return entryRow{
		kind:    marotte.EntryKindTurnOpen,
		id:      id,
		payload: marotte.EntryTurnOpen{Source: marotte.TurnOpenNameWireTurnStart, KASTurnID: kasTurn},
	}
}

// A turn with no prompt id and no content has neither rule-one nor rule-two key: without KAS's turn id each resume
// inserted its replayed twin again.
func TestMergeEntries_AContentlessWireTurnPairsOnItsKASTurnID(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		wireOpenRow("T1", "kas-turn-1"),
		liveClose("T1:e1", marotte.TurnOutcomeCancelled, "cancelled"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		wireOpenRow("P1", "kas-turn-1"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCancelled, StopReasonRaw: "cancelled"}),
	)}

	first, _ := mergeEntries(record, projected, "sid-1")
	second, _ := mergeEntries(mergedAsRecord(first), projected, "sid-1")

	if len(first) != 1 || len(second) != 1 {
		t.Errorf("merged %d turns, then %d on a second merge, want 1 both times:\n%s", len(first), len(second), dumpMerged(second))
	}
}

// A prompt turn KAS never bound by message id (no turn_bind) and that emitted nothing pairs on the tag its replayed
// turn_start echoes, the record turn's own id.
func TestMergeEntries_APromptTurnPairsOnTheEchoedTag(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "t-0123456789abcdef",
		openRow("t-0123456789abcdef", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		placeholderClose("t-0123456789abcdef:e1"),
	)}
	proj := projTurn(t, "P1", openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}))
	proj.Tag = "t-0123456789abcdef"

	merged, _ := mergeEntries(record, []translate.ProjectedTurn{proj}, "sid-1")

	if len(merged) != 1 {
		t.Errorf("merged %d turns, want the record turn and its twin as one:\n%s", len(merged), dumpMerged(merged))
	}
}

// KAS answers a turn its record never saw end with a synthesized cancelled turn_end marked recovered. That is not
// the reader's stop, so after resume the turn keeps the store's own placeholder, never a cancelled closer.
func TestMergeEntries_ARecoveredEndLeavesThePlaceholder(t *testing.T) {
	t.Parallel()
	const turn = "t-0123456789abcdef"
	record := []recordTurn{recTurn(t, turn,
		openRow(turn, 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		placeholderClose(turn+":e1"),
	)}
	p := translate.NewEntryProjection(func() string { return "p-id" }, "")
	for _, kiro := range []map[string]any{
		{"kind": "turn_start", "turnStart": true, "executionId": "exec-1", "userMessageTag": turn, "boundarySource": "observed"},
		{
			"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "cancelled"}, "stopReason": "cancelled",
			"executionId": "exec-1", "boundarySource": "recovered",
		},
	} {
		kiro["replay"] = true
		p.Ingest(marotte.ACPUpdateSessionInfo, mustJSON(t, map[string]any{
			"sessionUpdate": string(marotte.ACPUpdateSessionInfo), "_meta": map[string]any{"kiro": kiro},
		}))
	}

	merged, _ := mergeEntries(record, p.Turns(), "sid-1")

	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1:\n%s", len(merged), dumpMerged(merged))
	}
	var closer marotte.EntryTurnClose
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindTurnClose), &closer)
	if closer.Outcome != marotte.TurnOutcomeInterrupted || closer.StopReasonRaw != string(marotte.StopReasonUnterminated) {
		t.Errorf("closer = %+v, want the interrupted/unterminated placeholder", closer)
	}
}

// The live end is filed where it arrived, often a later turn than the one KAS's notice replays into: a recorded
// job_ended keeps the merge from adding the replay's copy, while an end the record lacks is added.
func TestMergeEntries_AJobEndIsAddedOnlyWhenTheRecordLacksIt(t *testing.T) {
	end := marotte.EntryJobEnded{JobID: "7", End: marotte.BackgroundJobEnd{Status: marotte.BackgroundJobCompleted}}
	endRow := entryRow{kind: marotte.EntryKindJobEnded, id: marotte.JobEndedID("7"), payload: end}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S1", "", "started it"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
		endRow,
	)}
	first := []entryRow{
		openRow("T1", 1, nil),
		textRow("S1", "", "started it"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	}
	count := func(merged []mergedTurn) int {
		n := 0
		for _, turn := range merged {
			for _, e := range turn.Entries {
				if e.Kind == marotte.EntryKindJobEnded {
					n++
				}
			}
		}
		return n
	}

	t.Run("recorded in a later turn", func(t *testing.T) {
		record := []recordTurn{
			recTurn(t, "T1", first...),
			recTurn(t, "T2", openRow("T2", 2, nil), endRow, liveClose("T2:e1", marotte.TurnOutcomeCompleted, "end_turn")),
		}

		merged, _ := mergeEntries(record, projected, "sid-1")

		if n := count(merged); n != 1 {
			t.Errorf("job_ended entries = %d, want the record's one:\n%s", n, dumpMerged(merged))
		}
	})
	t.Run("absent from the record", func(t *testing.T) {
		merged, changed := mergeEntries([]recordTurn{recTurn(t, "T1", first...)}, projected, "sid-1")

		if n := count(merged); n != 1 || !changed {
			t.Errorf("job_ended entries = %d, changed %v; want the replay's one added:\n%s", n, changed, dumpMerged(merged))
		}
	})
}

// The record saw a call reach a terminal through a tool_ran or a create carrying the terminal id, so a crash's abort
// takes no replayed refusal for it.
func TestIndexRecordEntries_ACallRanByItsToolRanOrItsCreate(t *testing.T) {
	t.Parallel()
	abort := func(id string) marotte.Entry {
		e := toolResultEntry(marotte.ClosedResult(&marotte.ToolCall{}))
		e.ID = marotte.ToolResultID(id)
		return *e
	}
	create := func(id, terminal string) marotte.Entry {
		e := marotte.Entry{Kind: marotte.EntryKindToolCall, ID: id}
		setPayload(&e, marotte.EntryToolCall{ID: id, Status: marotte.ToolInProgress, TerminalID: terminal})
		return e
	}
	ran := marotte.Entry{Kind: marotte.EntryKindToolRan, ID: marotte.ToolRanID("b"), Payload: json.RawMessage(`{"terminal_id":"T"}`)}
	entries := []marotte.Entry{create("a", "T"), abort("a"), create("b", ""), ran, abort("b"), create("c", ""), abort("c")}
	idx := indexRecordEntries(entries)
	for i, want := range map[int]bool{1: true, 4: true, 6: false} {
		if got := idx.callRan(&entries[i]); got != want {
			t.Errorf("callRan(%s) = %v, want %v", entries[i].ID, got, want)
		}
	}
}

// A replay that ended before the call's engine result supplies its own close's abort: the record's provisional abort
// stays provisional, so the call's genuine late result still replaces it after the rewrite.
func TestUnionToolResult_AReplayedAbortLeavesTheRecordsAbortProvisional(t *testing.T) {
	t.Parallel()
	rec := toolResultEntry(marotte.ClosedResult(&marotte.ToolCall{}))
	unionToolResult(rec, toolResultEntry(marotte.ClosedResult(&marotte.ToolCall{})), false, false)
	var got marotte.EntryToolResult
	decodePayload(t, *rec, &got)
	if got.Status != marotte.ToolAborted || !got.Provisional {
		t.Errorf("status = %q provisional = %v, want a provisional abort", got.Status, got.Provisional)
	}
}

// A recorded job_ended the live path filed from the notice alone lacks the result's output and card: the replay's row
// for the same job fills them in place, in the same turn or the later one the live end was filed in, and adds no row.
func TestMergeEntries_AReplayedJobEndFillsTheRecordedPartialRow(t *testing.T) {
	partial := entryRow{kind: marotte.EntryKindJobEnded, id: marotte.JobEndedID("7"), payload: marotte.EntryJobEnded{
		JobID: "7", Description: "sleep 1", End: marotte.BackgroundJobEnd{Status: marotte.BackgroundJobCompleted},
	}}
	full := entryRow{kind: marotte.EntryKindJobEnded, id: marotte.JobEndedID("7"), payload: marotte.EntryJobEnded{
		JobID: "7", ToolCallID: "c1", Output: "slept",
		End: marotte.BackgroundJobEnd{Status: marotte.BackgroundJobCompleted, EndedAt: "2026-09-15T12:00:05.000Z", DurationMs: 3000},
	}}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S1", "", "started it"),
		full,
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}
	first := func(rows ...entryRow) recordTurn {
		return recTurn(t, "T1", append(append([]entryRow{openRow("T1", 1, nil), textRow("S1", "", "started it")}, rows...),
			liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"))...)
	}
	for name, record := range map[string][]recordTurn{
		"same turn": {first(partial)},
		"a later turn": {first(), recTurn(t, "T2", openRow("T2", 2, nil), partial,
			liveClose("T2:e1", marotte.TurnOutcomeCompleted, "end_turn"))},
	} {
		t.Run(name, func(t *testing.T) {
			merged, changed := mergeEntries(record, projected, "sid-1")

			var ends []marotte.Entry
			for _, turn := range merged {
				for _, e := range turn.Entries {
					if e.Kind == marotte.EntryKindJobEnded {
						ends = append(ends, e)
					}
				}
			}
			if len(ends) != 1 || !changed {
				t.Fatalf("job_ended entries = %d, changed %v; want the record's one, filled:\n%s", len(ends), changed, dumpMerged(merged))
			}
			var end marotte.EntryJobEnded
			decodePayload(t, ends[0], &end)
			if ends[0].Turn != record[len(record)-1].Entries[0].Turn || end.Output != "slept" || end.ToolCallID != "c1" ||
				end.Description != "sleep 1" || end.End.EndedAt != "2026-09-15T12:00:05.000Z" || end.End.DurationMs != 3000 {
				t.Errorf("job_ended %s = %+v, want the recorded row in its turn with the replay's output, card and end", ends[0].Turn, end)
			}
		})
	}
}

func TestUnionToolResult_FillsACodeIndexOnlyTheReplayHolds(t *testing.T) {
	t.Parallel()
	mk := func(r marotte.EntryToolResult) *marotte.Entry {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return &marotte.Entry{Kind: marotte.EntryKindToolResult, Payload: raw}
	}
	replayed := &marotte.ToolCodeIndex{Outcome: "answered", Folders: []marotte.ToolCodeIndexFolder{{WorkspaceRoot: "/w", Outcome: "answered"}}}
	rec := mk(marotte.EntryToolResult{Status: marotte.ToolCompleted})
	unionToolResult(rec, mk(marotte.EntryToolResult{Status: marotte.ToolCompleted, CodeIndex: replayed}), true, false)
	var r marotte.EntryToolResult
	if err := json.Unmarshal(rec.Payload, &r); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.CodeIndex, replayed) {
		t.Errorf("record code_index after union = %+v, want the replay's %+v", r.CodeIndex, replayed)
	}
}

// endedResultRow is a result filed by its job's end, which came before the turn's close.
func endedResultRow(callID string) entryRow {
	end := &marotte.BackgroundJobEnd{Status: marotte.BackgroundJobCompleted, EndedAt: "2026-09-15T12:00:02.000Z"}
	return entryRow{
		kind:    marotte.EntryKindToolResult,
		id:      marotte.ToolResultID(callID),
		payload: marotte.EntryToolResult{Status: marotte.ToolCompleted, Job: &marotte.BackgroundJob{ID: "job-" + callID, End: end}},
	}
}

// movedResultRow is a result that sealed its call while the call's job ran on.
func movedResultRow(callID string) entryRow {
	return entryRow{
		kind:    marotte.EntryKindToolResult,
		id:      marotte.ToolResultID(callID),
		payload: marotte.EntryToolResult{Status: marotte.ToolCompleted, Job: &marotte.BackgroundJob{ID: "job-" + callID}},
	}
}

// Calls moved to jobs one after the other: the record files each call before the turn's text and seals each result
// after it, while KAS replays call, result, call, result, text. A lost call returns ahead of the text, and a lost
// result where the live path sealed it, after the text. A job that ended mid-turn filed its result where the end
// arrived, so that result keeps its replay slot.
func TestMergeEntries_ALostMovedJobsEntryReturnsWhereTheLivePathFiledIt(t *testing.T) {
	t.Parallel()
	open := openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "start"})
	bind := bindRow("T1:e1", "kas-1", "sid-1")
	popen := openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "start"})
	pclose := closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"})
	lclose := liveClose("T1:e2", marotte.TurnOutcomeCompleted, marotte.StopReasonEndTurn)
	a, b, s := callRow("A", "", ""), callRow("B", "", ""), textRow("S", "", "started")
	ar, br, er := marotte.ToolResultID("A"), marotte.ToolResultID("B"), endedResultRow("A")
	two := struct{ live, replay []entryRow }{
		live:   []entryRow{open, bind, a, b, s, movedResultRow("A"), movedResultRow("B"), lclose},
		replay: []entryRow{popen, a, movedResultRow("A"), b, movedResultRow("B"), s, pclose},
	}
	one := struct{ live, replay []entryRow }{
		live:   []entryRow{open, bind, a, s, movedResultRow("A"), lclose},
		replay: []entryRow{popen, a, movedResultRow("A"), s, pclose},
	}
	ended := struct{ live, replay []entryRow }{
		live:   []entryRow{open, bind, a, er, s, lclose},
		replay: []entryRow{popen, a, er, s, pclose},
	}
	for _, tc := range []struct {
		name         string
		live, replay []entryRow
		lost         []string
		want         []string
	}{
		{"A", two.live, two.replay, []string{"A"}, []string{"T1", "T1:e1", "A", "B", "S", ar, br, "T1:e2"}},
		{"A result", two.live, two.replay, []string{ar}, []string{"T1", "T1:e1", "A", "B", "S", ar, br, "T1:e2"}},
		{"B", two.live, two.replay, []string{"B"}, []string{"T1", "T1:e1", "A", "B", "S", ar, br, "T1:e2"}},
		{"B result", two.live, two.replay, []string{br}, []string{"T1", "T1:e1", "A", "B", "S", ar, br, "T1:e2"}},
		{"both results", two.live, two.replay, []string{ar, br}, []string{"T1", "T1:e1", "A", "B", "S", ar, br, "T1:e2"}},
		{"one job's result", one.live, one.replay, []string{ar}, []string{"T1", "T1:e1", "A", "S", ar, "T1:e2"}},
		{"ended job's result", ended.live, ended.replay, []string{ar}, []string{"T1", "T1:e1", "A", ar, "S", "T1:e2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := slices.DeleteFunc(slices.Clone(tc.live), func(r entryRow) bool { return slices.Contains(tc.lost, r.id) })
			merged, _ := mergeEntries([]recordTurn{recTurn(t, "T1", rows...)}, []translate.ProjectedTurn{projTurn(t, "P1", tc.replay...)}, "sid-1")
			if len(merged) != 1 || !slices.Equal(idsOf(merged[0]), tc.want) {
				t.Errorf("merged %s, want one turn ordered %q", dumpMerged(merged), tc.want)
			}
		})
	}
}
