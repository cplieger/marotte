package translate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func entryProject(frames [][2]any) []ProjectedTurn {
	return projectWith(NewEntryProjection(seqIDs(), ""), frames)
}

// chatProject projects frames as a chat's session reads them, job ends and wakes filed (ForChat).
func chatProject(frames [][2]any) []ProjectedTurn {
	return projectWith(NewEntryProjection(seqIDs(), "").ForChat(), frames)
}

func projectWith(p *EntryProjection, frames [][2]any) []ProjectedTurn {
	for _, f := range frames {
		p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
	}
	return p.Turns()
}

// dumpTurns renders projected turns as `kind[lane] id` lines, so a failure names the
// shape rather than a byte count.
func dumpTurns(turns []ProjectedTurn) string {
	var b strings.Builder
	for i := range turns {
		fmt.Fprintf(&b, "turn %d:\n", i)
		for _, e := range turns[i].Entries {
			fmt.Fprintf(&b, "  %s[%s] %s %s\n", e.Kind, e.Lane, e.ID, e.Payload)
		}
	}
	return b.String()
}

func kindsOf(turn ProjectedTurn) []marotte.EntryKind {
	kinds := make([]marotte.EntryKind, 0, len(turn.Entries))
	for _, e := range turn.Entries {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

func saysOf(t *testing.T, turn ProjectedTurn) []string {
	t.Helper()
	texts := make([]string, 0, len(turn.Entries))
	for _, e := range turn.Entries {
		if e.Kind != marotte.EntryKindText {
			continue
		}
		var payload marotte.EntryText
		payloadOf(t, e, &payload)
		texts = append(texts, payload.Text)
	}
	return texts
}

func entryOfKind(t *testing.T, turn ProjectedTurn, kind marotte.EntryKind) marotte.Entry {
	t.Helper()
	for _, e := range turn.Entries {
		if e.Kind == kind {
			return e
		}
	}
	t.Fatalf("turn holds no %s entry:\n%s", kind, dumpTurns([]ProjectedTurn{turn}))
	return marotte.Entry{}
}

func payloadOf(t *testing.T, e marotte.Entry, v any) {
	t.Helper()
	if err := json.Unmarshal(e.Payload, v); err != nil {
		t.Fatalf("parse %s payload %s: %v", e.Kind, e.Payload, err)
	}
}

// capturedSummary is the compact capture's replayed separator and summary_message, and the summary text.
func capturedSummary(t *testing.T, replay []kasUpdate) (sep, msg int, summary string) {
	t.Helper()
	sep = findUpdate(t, replay, 0, "summarization_separator", infoUpdateOf("summarization_separator"))
	msg = findUpdate(t, replay, sep, "summary_message after the separator", infoUpdateOf("summary_message"))
	sm, _ := kasMeta(t, replay[msg])["summaryMessage"].(map[string]any)
	summary, _ = sm["content"].(string)
	if summary == "" {
		t.Fatal("the captured summary_message carries no summaryMessage.content")
	}
	return sep, msg, summary
}

func isAgentChunk(u kasUpdate, _ map[string]any) bool { return u.Kind == marotte.ACPUpdateAgentChunk }

// TestEntryProjection_ACompactionMidBracketKeepsOneTurnAndPairsByItsSummary pins the projected
// compaction id equal to marotte.CompactionEntryID over the same summary (one entry to the
// merge), and that the separator closes NO turn. The manual verb cannot compact mid-turn, so the
// captured separator and summary are moved inside the captured first turn's bracket.
func TestEntryProjection_ACompactionMidBracketKeepsOneTurnAndPairsByItsSummary(t *testing.T) {
	r := loadKASCapture(t, "compact").Replay
	sep, msg, summary := capturedSummary(t, r)
	start := findUpdate(t, r, 0, "turn_start", infoUpdateOf("turn_start"))
	before := findUpdate(t, r, start, "a say in the first turn", isAgentChunk)
	end := findUpdate(t, r, start, "turn_end", infoUpdateOf("turn_end"))
	after := findUpdate(t, r, msg, "a say after the summary", isAgentChunk)
	turns := projectUpdates([]kasUpdate{r[start], r[before], r[sep], r[msg], r[after], r[end]})

	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1 — the separator must not close the bracket:\n%s",
			len(turns), dumpTurns(turns))
	}
	want := []marotte.EntryKind{
		marotte.EntryKindTurnOpen,
		marotte.EntryKindText,
		marotte.EntryKindCompaction,
		marotte.EntryKindText,
		marotte.EntryKindTurnClose,
	}
	if got := kindsOf(turns[0]); !slices.Equal(got, want) {
		t.Fatalf("entry kinds = %v, want %v:\n%s", got, want, dumpTurns(turns))
	}
	compaction := entryOfKind(t, turns[0], marotte.EntryKindCompaction)
	if wantID := marotte.CompactionEntryID([]byte(summary), 1); compaction.ID != wantID {
		t.Errorf("compaction id = %q, want CompactionEntryID over the same summary bytes (%q)",
			compaction.ID, wantID)
	}
	var payload marotte.EntryCompaction
	payloadOf(t, compaction, &payload)
	if payload.Summary != summary {
		t.Errorf("compaction summary = %q, want the captured summary verbatim", payload.Summary)
	}
	var texts []string
	for _, e := range turns[0].Entries {
		if e.Kind == marotte.EntryKindText {
			var say marotte.EntryText
			payloadOf(t, e, &say)
			texts = append(texts, say.Text)
		}
	}
	if wantTexts := []string{chunkText(t, r[before]), chunkText(t, r[after])}; !slices.Equal(texts, wantTexts) {
		t.Errorf("texts = %q, want the say before and the say after the summary, in that order %q", texts, wantTexts)
	}
}

// TestEntryProjection_ACompactionBetweenTurnsClosesNoTurn projects the captured restart replay
// whole: every bracket KAS replayed stays one turn, and the one compaction pairs by its summary.
func TestEntryProjection_ACompactionBetweenTurnsClosesNoTurn(t *testing.T) {
	r := loadKASCapture(t, "compact").Replay
	_, _, summary := capturedSummary(t, r)
	brackets := 0
	for _, u := range r {
		if infoUpdateOf("turn_start")(u, kasMeta(t, u)) {
			brackets++
		}
	}
	turns := projectUpdates(r)
	if len(turns) != brackets {
		t.Fatalf("projected %d turns, want one per replayed turn_start (%d):\n%s", len(turns), brackets, dumpTurns(turns))
	}
	var ids []string
	for _, turn := range turns {
		for _, e := range turn.Entries {
			if e.Kind == marotte.EntryKindCompaction {
				ids = append(ids, e.ID)
			}
		}
	}
	if want := []string{marotte.CompactionEntryID([]byte(summary), 1)}; !slices.Equal(ids, want) {
		t.Errorf("compaction ids = %v, want %v:\n%s", ids, want, dumpTurns(turns))
	}
}

// TestEntryProjection_AnEmptySummaryTakesTheOrdinalID: an empty summary has no bytes to
// hash, so the id counts this projection's empty compactions from 1.
func TestEntryProjection_AnEmptySummaryTakesTheOrdinalID(t *testing.T) {
	frames := [][2]any{turnStartFrame(t), agentChunkFrame(t, "one")}
	for range 2 {
		frames = append(frames,
			pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "summarization_separator", nil)),
			pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "summary_message", map[string]any{
				"summaryMessage": map[string]any{"content": ""},
			})))
	}
	frames = append(frames, turnEndFrame(t, "end_turn"))

	turns := entryProject(frames)
	var got []string
	for _, e := range turns[0].Entries {
		if e.Kind == marotte.EntryKindCompaction {
			got = append(got, e.ID)
		}
	}
	want := []string{
		marotte.CompactionEntryID(nil, 1),
		marotte.CompactionEntryID(nil, 2),
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("compaction ids = %v, want %v:\n%s", got, want, dumpTurns(turns))
	}
}

// TestEntryProjection_AReplayedSayHoldsNoSteeringMarker pins that the captured replayed ack leaves
// no marker in the projected text wherever a chunk boundary cuts it.
func TestEntryProjection_AReplayedSayHoldsNoSteeringMarker(t *testing.T) {
	c := loadKASCapture(t, "steer")
	queued := findUpdate(t, c.Live, 0, "steering_queued", infoUpdateOf(kindSteeringQueued))
	steerID, _ := kasMeta(t, c.Live[queued])["messageId"].(string)
	r := c.Replay
	at := findUpdate(t, r, 0, "a replayed say holding the marker", func(u kasUpdate, _ map[string]any) bool {
		return u.Kind == marotte.ACPUpdateAgentChunk && strings.Contains(chunkText(t, u), "[STEERING "+steerID)
	})
	sayID, _ := kasMeta(t, r[at])["messageId"].(string)
	text := chunkText(t, r[at])
	open := strings.Index(text, "[STEERING ")
	end := strings.Index(text[open:], "]")
	if end < 0 {
		t.Fatalf("the captured marker never closes: %q", text)
	}
	end += open + 1
	want := text[:open] + text[end:]

	for cut := open; cut <= end; cut++ {
		frames := slices.Concat(r[:at], []kasUpdate{withChunkText(t, r[at], text[:cut]), withChunkText(t, r[at], text[cut:])}, r[at+1:])
		turns := projectUpdates(frames)
		say, ok := entryWithID(turns, sayID)
		if !ok {
			t.Fatalf("cut %d: no text entry %q:\n%s", cut, sayID, dumpTurns(turns))
		}
		var payload marotte.EntryText
		payloadOf(t, say, &payload)
		if payload.Text != want {
			t.Errorf("cut %d: text = %q, want the prose either side of the marker and nothing else %q", cut, payload.Text, want)
		}
	}

	turns := projectUpdates(r)
	steer, ok := entryWithID(turns, steerID)
	if !ok || steer.Kind != marotte.EntryKindSteer {
		t.Fatalf("no steer entry %q:\n%s", steerID, dumpTurns(turns))
	}
	var payload marotte.EntrySteer
	payloadOf(t, steer, &payload)
	if payload.State != "" {
		t.Errorf("steer state = %q, want empty — the replay cannot say whether the model read it", payload.State)
	}
	if payload.Origin != marotte.SteerOriginUser {
		t.Errorf("steer origin = %q, want %q for a `steer-` id", payload.Origin, marotte.SteerOriginUser)
	}
	// No steer_ack entry: the record has them.
	for _, turn := range turns {
		for _, e := range turn.Entries {
			if e.Kind == marotte.EntryKindSteerAck {
				t.Errorf("projected a steer_ack entry, want none:\n%s", dumpTurns(turns))
			}
		}
	}
}

func entryWithID(turns []ProjectedTurn, id string) (marotte.Entry, bool) {
	for _, turn := range turns {
		for _, e := range turn.Entries {
			if e.ID == id {
				return e, true
			}
		}
	}
	return marotte.Entry{}, false
}

// TestEntryProjection_AnUnclosedMarkerIsDroppedAtTheClose pins that a never-closed marker
// carry is dropped.
func TestEntryProjection_AnUnclosedMarkerIsDroppedAtTheClose(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "done. [STEERING steer-x: what I did"),
		turnEndFrame(t, "end_turn"),
	})
	var say marotte.EntryText
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindText), &say)
	if say.Text != "done. " {
		t.Errorf("text = %q, want the prose with the unclosed marker dropped", say.Text)
	}
}

// TestEntryProjection_AHeldBracketThatIsNotAMarkerGoesBackIntoTheSay pins the other arm.
func TestEntryProjection_AHeldBracketThatIsNotAMarkerGoesBackIntoTheSay(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "see the note ["),
		turnEndFrame(t, "end_turn"),
	})
	var say marotte.EntryText
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindText), &say)
	if say.Text != "see the note [" {
		t.Errorf("text = %q, want the trailing bracket back in the say", say.Text)
	}
}

// capturedInvocation is the delegate capture's replayed sub-agent invocation id and its delegate uuid.
func capturedInvocation(t *testing.T, replay []kasUpdate) (callID, delegateID string) {
	t.Helper()
	at := findUpdate(t, replay, 0, "replayed agent-subtask tool_call", func(u kasUpdate, k map[string]any) bool {
		return u.Kind == marotte.ACPUpdateToolCall && k["kind"] == "agent-subtask"
	})
	var call struct {
		ToolCallID string `json:"toolCallId"`
	}
	if err := json.Unmarshal(replay[at].Update, &call); err != nil {
		t.Fatal(err)
	}
	delegateID, _ = kasMeta(t, replay[at])["agentSubtaskId"].(string)
	if call.ToolCallID == "" || delegateID == "" {
		t.Fatalf("the replayed invocation carries no id or agentSubtaskId: %s", replay[at].Update)
	}
	return call.ToolCallID, delegateID
}

// TestEntryProjection_AnInvocationIsFiledInTheIssuersLane pins the invocation's lane, its live
// id, and the delegate uuid in its payload (the pairing is asserted in internal/agent).
func TestEntryProjection_AnInvocationIsFiledInTheIssuersLane(t *testing.T) {
	c := loadKASCapture(t, "delegate")
	r := c.Replay
	replayedID, delegateID := capturedInvocation(t, r)
	callID, _ := capturedInvocation(t, c.Live)
	if replayedID == callID {
		t.Errorf("replayed invocation id = %q, want KAS's sub_agent_start record id, not the live one", replayedID)
	}
	turns := projectUpdates(r)

	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	call, ok := entryWithID(turns, callID)
	if !ok || call.Kind != marotte.EntryKindToolCall {
		t.Fatalf("no tool_call entry %q:\n%s", callID, dumpTurns(turns))
	}
	if call.Lane != "" {
		t.Errorf("invocation lane = %q, want the ISSUER's lane (empty here)", call.Lane)
	}
	var payload marotte.EntryToolCall
	payloadOf(t, call, &payload)
	if payload.AgentSubtaskID != delegateID {
		t.Errorf("invocation agent_subtask_id = %q, want the delegate uuid %q", payload.AgentSubtaskID, delegateID)
	}
	result, ok := entryWithID(turns, marotte.ToolResultID(callID))
	if !ok {
		t.Fatalf("no result %q:\n%s", marotte.ToolResultID(callID), dumpTurns(turns))
	}
	if result.Lane != "" {
		t.Errorf("result lane = %q, want the CALL's lane whatever the update carried", result.Lane)
	}
	// The delegate's own work is in its lane, so the card sits between the issuer's two runs.
	laneText := false
	for _, e := range turns[0].Entries {
		if e.Lane != "" && e.Lane != delegateID {
			t.Errorf("entry %s %q is in lane %q, want the delegate's %q or the issuer's", e.Kind, e.ID, e.Lane, delegateID)
		}
		laneText = laneText || (e.Lane == delegateID && e.Kind == marotte.EntryKindText)
	}
	if !laneText {
		t.Errorf("no text entry in the delegate's lane:\n%s", dumpTurns(turns))
	}
}

// TestEntryProjection_ADelegatesResultTakesItsBareRawOutput: KAS replays a sub-agent's result
// as a bare rawOutput string with no content block, so the restored card shows the delegate's
// answer only when the projection reads it as the live fold does.
func TestEntryProjection_ADelegatesResultTakesItsBareRawOutput(t *testing.T) {
	c := loadKASCapture(t, "delegate")
	r := c.Replay
	callID, _ := capturedInvocation(t, r)
	liveID, _ := capturedInvocation(t, c.Live)
	var want string
	findUpdate(t, r, 0, "the invocation's replayed result", func(u kasUpdate, _ map[string]any) bool {
		var tu struct {
			ToolCallID string          `json:"toolCallId"`
			RawOutput  json.RawMessage `json:"rawOutput"`
			Content    json.RawMessage `json:"content"`
		}
		_ = json.Unmarshal(u.Update, &tu)
		if u.Kind != marotte.ACPUpdateToolUpdate || tu.ToolCallID != callID {
			return false
		}
		if len(tu.Content) > 0 && string(tu.Content) != "null" && string(tu.Content) != "[]" {
			t.Errorf("the replayed result carries content %s; this test pins the rawOutput-only shape", tu.Content)
		}
		return json.Unmarshal(tu.RawOutput, &want) == nil
	})
	turns := projectUpdates(r)
	result, ok := entryWithID(turns, marotte.ToolResultID(liveID))
	if !ok {
		t.Fatalf("no result %q:\n%s", marotte.ToolResultID(liveID), dumpTurns(turns))
	}
	var res marotte.EntryToolResult
	payloadOf(t, result, &res)
	if want == "" || res.Output != want {
		t.Errorf("result output = %q, want the replayed rawOutput %q", res.Output, want)
	}
}

// TestEntryProjection_AnOrdinaryCallTakesTheFramesOwnLane: only an invocation is filed
// in the issuer's lane; a call the delegate itself makes belongs in the delegate's.
func TestEntryProjection_AnOrdinaryCallTakesTheFramesOwnLane(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "delegating"),
		toolCallFrame(t, "call-1", map[string]any{"agentSubtaskId": "d-9"}),
		turnEndFrame(t, "end_turn"),
	})
	call := entryOfKind(t, turns[0], marotte.EntryKindToolCall)
	if call.Lane != "d-9" {
		t.Errorf("lane = %q, want the frame's own agent_subtask_id", call.Lane)
	}
	var payload marotte.EntryToolCall
	payloadOf(t, call, &payload)
	if payload.AgentSubtaskID != "" {
		t.Errorf("payload agent_subtask_id = %q, want empty — the lane carries it for an ordinary call",
			payload.AgentSubtaskID)
	}
}

// TestEntryProjection_AReplayedBatchedSiblingsLane: KAS replays each delegate's whole sub-execution after its
// invocation, so the batch's second invocation follows the first delegate's own frames.
func TestEntryProjection_AReplayedBatchedSiblingsLane(t *testing.T) {
	delegateChunk := pair(replayFrame(t, marotte.ACPUpdateAgentChunk, "starting", "", map[string]any{"agentSubtaskId": "d-1"}))
	for _, tc := range []struct {
		name   string
		worked [][2]any
		want   string
	}{
		{name: "a delegate that called no tool", want: ""},
		{
			name:   "a delegate whose lane holds only a hook card",
			worked: [][2]any{hookReplayFrame(t, "op-1", "completed", map[string]any{"agentSubtaskId": "d-1"})},
			want:   "",
		},
		// The replayed frames match a nested invocation's, so this sibling nests until KAS stamps the issuer.
		{name: "a delegate that called a tool", worked: [][2]any{toolCallFrame(t, "read-1", map[string]any{"agentSubtaskId": "d-1"})}, want: "d-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames := [][2]any{
				turnStartFrame(t),
				agentChunkFrame(t, "two delegates"),
				toolCallFrame(t, "call-1", map[string]any{"kind": subagentInvocationKind, "agentSubtaskId": "d-1"}),
			}
			frames = append(frames, tc.worked...)
			frames = append(frames,
				delegateChunk,
				toolCallFrame(t, "call-2", map[string]any{"kind": subagentInvocationKind, "agentSubtaskId": "d-2"}),
				turnEndFrame(t, "end_turn"),
			)
			turns := entryProject(frames)
			for id, want := range map[string]string{"call-1": "", "call-2": tc.want} {
				call, ok := entryWithID(turns, id)
				if !ok {
					t.Fatalf("no tool_call entry %q:\n%s", id, dumpTurns(turns))
				}
				if call.Lane != want {
					t.Errorf("invocation %s lane = %q, want %q", id, call.Lane, want)
				}
			}
		})
	}
}

// TestEntryProjection_ADelegateThatWorkedIssuesItsOwnInvocation: a delegate that has filed a call of its own issues
// the invocation that follows its chunk, so nested delegation keeps its lane.
func TestEntryProjection_ADelegateThatWorkedIssuesItsOwnInvocation(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", map[string]any{"kind": subagentInvocationKind, "agentSubtaskId": "d-1"}),
		toolCallFrame(t, "read-1", map[string]any{"agentSubtaskId": "d-1"}),
		pair(replayFrame(t, marotte.ACPUpdateAgentChunk, "delegating", "", map[string]any{"agentSubtaskId": "d-1"})),
		toolCallFrame(t, "call-2", map[string]any{"kind": subagentInvocationKind, "agentSubtaskId": "d-2"}),
		turnEndFrame(t, "end_turn"),
	})
	call, ok := entryWithID(turns, "call-2")
	if !ok {
		t.Fatalf("no tool_call entry call-2:\n%s", dumpTurns(turns))
	}
	if call.Lane != "d-1" {
		t.Errorf("nested invocation lane = %q, want the issuing delegate's d-1", call.Lane)
	}
}

// TestEntryProjection_AnUnsettledCallIsAbortedAtTheClose pins the abort in the call's own lane.
func TestEntryProjection_AnUnsettledCallIsAbortedAtTheClose(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", map[string]any{"agentSubtaskId": "d-9"}),
		turnEndFrame(t, "cancelled"),
	})
	result := entryOfKind(t, turns[0], marotte.EntryKindToolResult)
	if result.ID != marotte.ToolResultID("call-1") {
		t.Errorf("result id = %q, want %q", result.ID, marotte.ToolResultID("call-1"))
	}
	if result.Lane != "d-9" {
		t.Errorf("result lane = %q, want the call's own lane", result.Lane)
	}
	var payload marotte.EntryToolResult
	payloadOf(t, result, &payload)
	if payload.Status != marotte.ToolAborted {
		t.Errorf("status = %q, want %q", payload.Status, marotte.ToolAborted)
	}
	// The abort precedes the one turn_close.
	kinds := kindsOf(turns[0])
	if kinds[len(kinds)-1] != marotte.EntryKindTurnClose {
		t.Errorf("entry kinds = %v, want turn_close last", kinds)
	}
}

// TestEntryProjection_ASettledCallIsNotAborted: KAS's own synthetic result settles the
// call, so the close adds nothing.
func TestEntryProjection_ASettledCallIsNotAborted(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", nil),
		toolUpdateFrame(t, "call-1", "failed", nil),
		turnEndFrame(t, "cancelled"),
	})
	results := 0
	for _, e := range turns[0].Entries {
		if e.Kind == marotte.EntryKindToolResult {
			results++
		}
	}
	if results != 1 {
		t.Errorf("projected %d tool_result entries, want 1:\n%s", results, dumpTurns(turns))
	}
}

// TestEntryProjection_AReplayedUnparseableRefusalIsADenial: the replayed result carries KAS's
// refusal only as its text, so the restored card reads as refused only when the projection
// recognises it as the live fold does.
func TestEntryProjection_AReplayedUnparseableRefusalIsADenial(t *testing.T) {
	reason := runCommandOutput(unparseableRefusal)
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", nil),
		pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
			"sessionUpdate": string(marotte.ACPUpdateToolUpdate),
			"toolCallId":    "call-1",
			"status":        "failed",
			"content": []map[string]any{
				{"type": "content", "content": map[string]any{"type": "text", "text": reason}},
			},
			"_meta": map[string]any{"kiro": map[string]any{"replay": true}},
		})),
		turnEndFrame(t, "end_turn"),
	})
	var res marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &res)
	if res.Denial == nil || res.Denial.Basis != marotte.DenialUnparseable || res.Denial.Capability != "shell" {
		t.Errorf("replayed result denial = %+v, want basis %q capability %q", res.Denial, marotte.DenialUnparseable, "shell")
	}
}

// TestEntryProjection_AnInternalToolIsDropped pins the live path's suppression on replay.
func TestEntryProjection_AnInternalToolIsDropped(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "hello"),
		toolCallFrame(t, "call-1", map[string]any{"toolId": "fetch_cloud_config"}),
		turnEndFrame(t, "end_turn"),
	})
	for _, e := range turns[0].Entries {
		if e.Kind == marotte.EntryKindToolCall {
			t.Errorf("projected an internal tool's card, want none:\n%s", dumpTurns(turns))
		}
	}
}

// TestEntryProjection_APromptOpensItsOwnTurnCarryingTheMergesRuleOneKey pins the user row as
// the next turn's prompt, with KAS's record id.
func TestEntryProjection_APromptOpensItsOwnTurnCarryingTheMergesRuleOneKey(t *testing.T) {
	turns := entryProject([][2]any{
		replayUserRow{id: "kas-rec-1", ts: "2026-09-15T09:00:00.000Z", text: "add a test"}.frame(t),
		turnStartFrame(t),
		agentChunkFrame(t, "added"),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	open := entryOfKind(t, turns[0], marotte.EntryKindTurnOpen)
	var payload marotte.EntryTurnOpen
	payloadOf(t, open, &payload)
	if payload.Source != marotte.TurnOpenNamePrompt {
		t.Errorf("source = %q, want %q", payload.Source, marotte.TurnOpenNamePrompt)
	}
	if payload.Prompt == nil {
		t.Fatalf("turn_open carries no prompt:\n%s", dumpTurns(turns))
	}
	if payload.Prompt.ID != "kas-rec-1" {
		t.Errorf("prompt id = %q, want KAS's own record id", payload.Prompt.ID)
	}
	if payload.Prompt.Text != "add a test" {
		t.Errorf("prompt text = %q, want the row verbatim", payload.Prompt.Text)
	}
	if payload.N != 0 {
		t.Errorf("n = %d, want 0 — the transcript ordinal belongs to the merged log", payload.N)
	}
}

// TestEntryProjection_NoUserRowMeansAHeaderlessTurn: content with no bracket and no user
// row before it, and no turn to continue, opens a turn with no prompt.
func TestEntryProjection_NoUserRowMeansAHeaderlessTurn(t *testing.T) {
	turns := entryProject([][2]any{agentChunkFrame(t, "waking up on my own")})
	open := entryOfKind(t, turns[0], marotte.EntryKindTurnOpen)
	var payload marotte.EntryTurnOpen
	payloadOf(t, open, &payload)
	if payload.Source != marotte.TurnOpenNameWireTurnStart {
		t.Errorf("source = %q, want %q", payload.Source, marotte.TurnOpenNameWireTurnStart)
	}
	if payload.Prompt != nil {
		t.Errorf("turn_open carries a prompt, want none")
	}
}

// TestEntryProjection_ContentAfterATurnEndContinuesThatTurn pins the continuation rule: no
// second turn and no second turn_close.
func TestEntryProjection_ContentAfterATurnEndContinuesThatTurn(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "first"),
		turnEndFrame(t, "end_turn"),
		agentChunkFrame(t, "an agent-initiated afterthought"),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	opens, closes := 0, 0
	for _, e := range turns[0].Entries {
		switch e.Kind {
		case marotte.EntryKindTurnOpen:
			opens++
		case marotte.EntryKindTurnClose:
			closes++
		default:
		}
	}
	if opens != 1 || closes != 1 {
		t.Errorf("turn holds %d turn_open and %d turn_close, want one of each:\n%s",
			opens, closes, dumpTurns(turns))
	}
	// The counts cannot see a second turn discarding the first's entries; both says must be here.
	wantSays := []string{"first", "an agent-initiated afterthought"}
	if got := saysOf(t, turns[0]); !slices.Equal(got, wantSays) {
		t.Errorf("turn holds says %q, want %q:\n%s", got, wantSays, dumpTurns(turns))
	}
}

// TestEntryProjection_ASteerLandsAtItsArrivalPosition pins a mid-turn steer between the prose
// either side of it.
func TestEntryProjection_ASteerLandsAtItsArrivalPosition(t *testing.T) {
	// Prose on BOTH sides, so only the agent text handler's flush can place the steer here.
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "starting"),
		pair(replaySteerFrame(t, "steer-m-1", "use tabs")),
		agentChunkFrame(t, "resuming"),
		turnEndFrame(t, "end_turn"),
	})
	want := []marotte.EntryKind{
		marotte.EntryKindTurnOpen,
		marotte.EntryKindText,
		marotte.EntryKindSteer,
		marotte.EntryKindText,
		marotte.EntryKindTurnClose,
	}
	if got := kindsOf(turns[0]); !slices.Equal(got, want) {
		t.Errorf("entry kinds = %v, want %v:\n%s", got, want, dumpTurns(turns))
	}
}

// TestEntryProjection_ANotifyRowIsAnAgentSteerCarryingItsSeverity pins a step's send_message
// note as an agent steer with its severity (from _meta.kiro.notification.status).
func TestEntryProjection_ANotifyRowIsAnAgentSteerCarryingItsSeverity(t *testing.T) {
	k, raw := replayFrame(t, UserChunkKind, "the step needs a decision", "", map[string]any{
		"messageId":    "notify-1",
		"timestamp":    "2026-09-15T13:00:00.000Z",
		"source":       "steer",
		"notification": map[string]any{"kind": "system-notification", "status": "warning"},
	})
	turns := entryProject([][2]any{turnStartFrame(t), pair(k, raw), turnEndFrame(t, "end_turn")})

	steer := entryOfKind(t, turns[0], marotte.EntryKindSteer)
	var payload marotte.EntrySteer
	payloadOf(t, steer, &payload)
	if payload.Origin != marotte.SteerOriginAgent {
		t.Errorf("origin = %q, want %q for a `notify-` id", payload.Origin, marotte.SteerOriginAgent)
	}
	if payload.Severity != "warning" {
		t.Errorf("severity = %q, want the notification status", payload.Severity)
	}
	if payload.Text != "the step needs a decision" {
		t.Errorf("text = %q, want the bare text as replayed", payload.Text)
	}
}

// A replayed workflow message takes its origin from KAS's sender: as an agent row, the main
// agent's words to a step would read "Workflow result".
func TestEntryProjection_AWorkflowMessageRowCarriesItsSenderAndSendTime(t *testing.T) {
	for _, c := range []struct {
		sender string
		want   marotte.SteerOrigin
	}{{"step", marotte.SteerOriginStep}, {"parent", marotte.SteerOriginParent}, {"peer", marotte.SteerOriginPeer}} {
		t.Run(c.sender, func(t *testing.T) {
			k, raw := replayFrame(t, UserChunkKind, "part 1 done", "", map[string]any{
				"messageId": "notify-1",
				"timestamp": "2026-09-15T13:00:00.000Z",
				"source":    "steer",
				"notification": map[string]any{
					"kind": "system-notification", "status": "success", "sender": c.sender,
				},
			})
			turns := entryProject([][2]any{turnStartFrame(t), pair(k, raw), turnEndFrame(t, "end_turn")})
			var payload marotte.EntrySteer
			payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindSteer), &payload)
			if payload.Origin != c.want {
				t.Errorf("origin = %q, want %q", payload.Origin, c.want)
			}
			if want := int64(1789477200000); payload.ProducedTs != want {
				t.Errorf("produced_ts = %d, want the row's own time %d", payload.ProducedTs, want)
			}
			if payload.Severity != "success" {
				t.Errorf("severity = %q, want the notification status", payload.Severity)
			}
		})
	}
}

// TestEntryProjection_AWorkflowProgressRowIsDropped pins the drop of the run card's JSON row.
func TestEntryProjection_AWorkflowProgressRowIsDropped(t *testing.T) {
	k, raw := replayFrame(t, UserChunkKind, `{"kind":"node_start"}`, "", map[string]any{
		"messageId": "wf-progress-1",
		"timestamp": "2026-09-15T13:00:00.000Z",
		"source":    "steer",
	})
	turns := entryProject([][2]any{turnStartFrame(t), pair(k, raw), turnEndFrame(t, "end_turn")})
	for _, e := range turns[0].Entries {
		if e.Kind == marotte.EntryKindSteer {
			t.Errorf("projected a workflow-progress row as a steer:\n%s", dumpTurns(turns))
		}
	}
}

// TestEntryProjection_AJobCheckInRowIsDropped pins that KAS's check-in about a running job is no steer: the wake it
// started names it.
func TestEntryProjection_AJobCheckInRowIsDropped(t *testing.T) {
	turns := entryProject([][2]any{turnStartFrame(t), turnEndFrame(t, "end_turn"), pair(UserChunkKind, jobCheckIn(t))})
	for i := range turns {
		for _, e := range turns[i].Entries {
			if e.Kind == marotte.EntryKindSteer || e.Kind == marotte.EntryKindJobEnded {
				t.Errorf("projected the check-in row as %s:\n%s", e.Kind, dumpTurns(turns))
			}
		}
	}
}

// sayIDOf is a wake say's KAS message id by its kind: KAS gives a thought and an answer their own ids.
func sayIDOf(kind marotte.ACPUpdateKind) string {
	if kind == marotte.ACPUpdateThoughtChunk {
		return "wake-think"
	}
	return "wake-say"
}

// wakeChunkFrame is a replayed say of a turn KAS started itself: its records keep the prompt's agentInitiated meta.
func wakeChunkFrame(t *testing.T, reason, text string) [2]any {
	t.Helper()
	return pair(replayFrame(t, marotte.ACPUpdateAgentChunk, text, "", map[string]any{
		"agentInitiated": true, "agentInitiatedReason": reason, "messageId": "wake-say",
	}))
}

func wakesOf(turn ProjectedTurn) []marotte.EntryTurnWake {
	var out []marotte.EntryTurnWake
	for _, e := range turn.Entries {
		if e.Kind == marotte.EntryKindTurnWake {
			var w marotte.EntryTurnWake
			if json.Unmarshal(e.Payload, &w) == nil {
				out = append(out, w)
			}
		}
	}
	return out
}

// A chat's replay files the turn_wake the live path files at an agent-initiated turn's first frame, before its
// content; a job-end-wake whose turn opened over KAS's check-in row is the check-in's.
func TestEntryProjection_AnAgentInitiatedTurnIsWoken(t *testing.T) {
	cases := []struct {
		name   string
		before [][2]any
		want   marotte.WakeReason
	}{
		{"a check-in", [][2]any{pair(UserChunkKind, jobCheckIn(t))}, marotte.WakeReasonJobCheckIn},
		{"a job end", nil, marotte.WakeReasonJobEnded},
		{"a check-in then a job end", [][2]any{pair(UserChunkKind, jobCheckIn(t)), pair(UserChunkKind, jobNotice(t, "completed"))}, marotte.WakeReasonJobEnded},
		{"a check-in then a buffered job end", [][2]any{pair(UserChunkKind, jobCheckIn(t)), pair(UserChunkKind, bufferedJobNotice(t, "completed"))}, marotte.WakeReasonJobCheckIn},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			frames := [][2]any{turnStartFrame(t), agentChunkFrame(t, "started"), turnEndFrame(t, "end_turn")}
			frames = append(frames, c.before...)
			frames = append(frames, turnStartFrame(t), wakeChunkFrame(t, "job-end-wake", "still running"), turnEndFrame(t, "end_turn"))
			p := NewEntryProjection(seqIDs(), "").ForChat()
			for _, f := range frames {
				p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
			}
			turns := p.Turns()
			if len(turns) != 2 || len(wakesOf(turns[0])) != 0 {
				t.Fatalf("want two turns, the first unwoken:\n%s", dumpTurns(turns))
			}
			w := wakesOf(turns[1])
			if len(w) != 1 || w[0].Reason != c.want {
				t.Fatalf("turn_wake entries = %+v, want one %s:\n%s", w, c.want, dumpTurns(turns))
			}
			if e := turns[1].Entries[1]; e.Kind != marotte.EntryKindTurnWake {
				t.Errorf("entry 1 is %s, want the turn_wake ahead of the content:\n%s", e.Kind, dumpTurns(turns))
			}
		})
	}
}

// KAS wakes once for each distinct check-in row, so two rows replayed ahead of two wakes make both wakes check-ins,
// and one row replayed twice names only the first, as live, whether the copy comes before or after that wake opened.
func TestEntryProjection_EachCheckInRowNamesOneWake(t *testing.T) {
	cases := []struct {
		name      string
		second    int
		afterOpen bool
		want      marotte.WakeReason
	}{
		{"two rows", 2, false, marotte.WakeReasonJobCheckIn},
		{"one row twice", 1, false, marotte.WakeReasonJobEnded},
		{"one row again after its wake opened", 1, true, marotte.WakeReasonJobEnded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before, inside := []([2]any){pair(UserChunkKind, jobCheckInNth(t, c.second))}, []([2]any)(nil)
			if c.afterOpen {
				before, inside = nil, before
			}
			frames := [][2]any{
				turnStartFrame(t), agentChunkFrame(t, "started"), turnEndFrame(t, "end_turn"),
				pair(UserChunkKind, jobCheckInNth(t, 1)),
			}
			frames = append(frames, before...)
			frames = append(frames, turnStartFrame(t))
			frames = append(frames, inside...)
			frames = append(frames,
				wakeChunkFrame(t, "job-end-wake", "still running"), turnEndFrame(t, "end_turn"),
				turnStartFrame(t), wakeChunkFrame(t, "job-end-wake", "still running"), turnEndFrame(t, "end_turn"),
			)
			p := NewEntryProjection(seqIDs(), "").ForChat()
			for _, f := range frames {
				p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
			}
			turns := p.Turns()
			if len(turns) != 3 {
				t.Fatalf("projected %d turns, want 3:\n%s", len(turns), dumpTurns(turns))
			}
			if w := wakesOf(turns[1]); len(w) != 1 || w[0].Reason != marotte.WakeReasonJobCheckIn {
				t.Errorf("first wake: turn_wake entries = %+v, want one job_check_in:\n%s", w, dumpTurns(turns))
			}
			if w := wakesOf(turns[2]); len(w) != 1 || w[0].Reason != c.want {
				t.Errorf("second wake: turn_wake entries = %+v, want one %s:\n%s", w, c.want, dumpTurns(turns))
			}
		})
	}
}

// A buffered job end replayed after the check-in wake's turn_start leaves that wake the check-in's.
func TestEntryProjection_ABufferedEndInsideACheckInWakeLeavesItACheckIn(t *testing.T) {
	frames := [][2]any{
		turnStartFrame(t), agentChunkFrame(t, "started"), turnEndFrame(t, "end_turn"), pair(UserChunkKind, jobCheckIn(t)),
		turnStartFrame(t), pair(UserChunkKind, bufferedJobNotice(t, "completed")), wakeChunkFrame(t, "job-end-wake", "still running"),
		turnEndFrame(t, "end_turn"),
	}
	p := NewEntryProjection(seqIDs(), "").ForChat()
	for _, f := range frames {
		p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
	}
	turns := p.Turns()
	if w := wakesOf(turns[len(turns)-1]); len(w) != 1 || w[0].Reason != marotte.WakeReasonJobCheckIn {
		t.Fatalf("turn_wake entries = %+v, want one job_check_in:\n%s", w, dumpTurns(turns))
	}
}

// KAS's own replay of a check-in it woke the chat for (kiro-cli 3.8.0, live capture): the woken turn is the check-in's.
func TestEntryProjection_ACapturedCheckInWakeIsTheCheckIns(t *testing.T) {
	p := NewEntryProjection(seqIDs(), "").ForChat()
	for _, u := range loadKASCapture(t, "job_check_in").Replay {
		p.Ingest(u.Kind, u.Update)
	}
	turns := p.Turns()
	var got []marotte.EntryTurnWake
	for _, turn := range turns {
		got = append(got, wakesOf(turn)...)
	}
	if len(got) != 1 || got[0].Reason != marotte.WakeReasonJobCheckIn || len(wakesOf(turns[len(turns)-1])) != 1 {
		t.Fatalf("turn_wake entries = %+v, want one job_check_in on the last turn:\n%s", got, dumpTurns(turns))
	}
}

// KAS can replay a wake's first content ahead of its turn_start: the bracket that names the content's turn is that
// turn's, so the wake keeps one header and the check-in it opened over.
func TestEntryProjection_ALateBracketJoinsTheWakeItNames(t *testing.T) {
	chunk := func(text string) [2]any {
		return pair(replayFrame(t, marotte.ACPUpdateAgentChunk, text, "", map[string]any{
			"agentInitiated": true, "agentInitiatedReason": "job-end-wake", "messageId": "wake-say", "turnId": "kas-t",
		}))
	}
	bracket := pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": "kas-t"}))
	frames := [][2]any{pair(UserChunkKind, jobCheckIn(t)), chunk("still"), bracket, chunk(" running"), turnEndFrame(t, "end_turn")}
	for load := range 2 {
		p := NewEntryProjection(seqIDs(), "").ForChat()
		for _, f := range frames {
			p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
		}
		turns := p.Turns()
		if len(turns) != 1 {
			t.Fatalf("load %d: projected %d turns, want 1:\n%s", load, len(turns), dumpTurns(turns))
		}
		if w := wakesOf(turns[0]); len(w) != 1 || w[0].Reason != marotte.WakeReasonJobCheckIn {
			t.Errorf("load %d: turn_wake entries = %+v, want one job_check_in:\n%s", load, w, dumpTurns(turns))
		}
		var open marotte.EntryTurnOpen
		payloadOf(t, turns[0].Entries[0], &open)
		if open.KASTurnID != "kas-t" {
			t.Errorf("load %d: turn_open.kas_turn_id = %q, want the late bracket's", load, open.KASTurnID)
		}
	}
}

// Content naming another KAS turn than the closed turn before it opens that turn, so a late bracket joins it and
// nothing of the wake lands under the preceding prompt.
func TestEntryProjection_ALateBracketAfterACompletedTurnJoinsTheWakeItNames(t *testing.T) {
	chunk := func(kind marotte.ACPUpdateKind, text string) [2]any {
		return pair(replayFrame(t, kind, text, "", map[string]any{
			"agentInitiated": true, "agentInitiatedReason": "job-end-wake", "messageId": sayIDOf(kind), "turnId": "kas-wake",
		}))
	}
	frames := [][2]any{
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": "kas-first"})),
		pair(replayFrame(t, marotte.ACPUpdateAgentChunk, "started", "", map[string]any{"turnId": "kas-first"})),
		turnEndFrame(t, "end_turn"),
		pair(UserChunkKind, jobCheckIn(t)),
		chunk(marotte.ACPUpdateThoughtChunk, "still running"),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": "kas-wake"})),
		chunk(marotte.ACPUpdateAgentChunk, "leaving it"),
		turnEndFrame(t, "end_turn"),
	}
	p := NewEntryProjection(seqIDs(), "").ForChat()
	for _, f := range frames {
		p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
	}
	turns := p.Turns()
	if len(turns) != 2 {
		t.Fatalf("projected %d turns, want 2:\n%s", len(turns), dumpTurns(turns))
	}
	if w := wakesOf(turns[0]); len(w) != 0 || len(turns[0].Entries) != 3 {
		t.Errorf("the completed turn holds %d entries and wakes %+v, want only its own three:\n%s", len(turns[0].Entries), w, dumpTurns(turns))
	}
	if w := wakesOf(turns[1]); len(w) != 1 || w[0].Reason != marotte.WakeReasonJobCheckIn {
		t.Errorf("the wake's turn_wake entries = %+v, want one job_check_in:\n%s", w, dumpTurns(turns))
	}
	var open marotte.EntryTurnOpen
	payloadOf(t, turns[1].Entries[0], &open)
	if open.KASTurnID != "kas-wake" {
		t.Errorf("the wake's turn_open.kas_turn_id = %q, want kas-wake", open.KASTurnID)
	}
	if th, says := thinkingTextsOf(t, turns[1].Entries), saysOf(t, turns[1]); !slices.Equal(th, []string{"still running"}) ||
		!slices.Equal(says, []string{"leaving it"}) {
		t.Errorf("the wake's thoughts %q and says %q, want [still running] and [leaving it]:\n%s", th, says, dumpTurns(turns))
	}
}

// A completed turn whose bracket names no KAS turn takes no content naming one: that content is the next turn's, so
// its late bracket joins it and the completed turn keeps only its own entries, whether or not its own content named
// its KAS turn.
func TestEntryProjection_ALateBracketAfterAnUnnamedTurnJoinsTheWakeItNames(t *testing.T) {
	cases := []struct {
		name  string
		first [2]any
	}{
		{"its content named no KAS turn", agentChunkFrame(t, "started")},
		{"its content named its KAS turn", pair(replayFrame(t, marotte.ACPUpdateAgentChunk, "started", "", map[string]any{"turnId": "kas-first"}))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			chunk := func(kind marotte.ACPUpdateKind, text string) [2]any {
				return pair(replayFrame(t, kind, text, "", map[string]any{
					"agentInitiated": true, "agentInitiatedReason": "job-end-wake", "messageId": sayIDOf(kind), "turnId": "kas-wake",
				}))
			}
			frames := [][2]any{
				turnStartFrame(t), c.first, turnEndFrame(t, "end_turn"),
				pair(UserChunkKind, jobCheckIn(t)),
				chunk(marotte.ACPUpdateThoughtChunk, "still running"),
				pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": "kas-wake"})),
				chunk(marotte.ACPUpdateAgentChunk, "leaving it"),
				turnEndFrame(t, "end_turn"),
			}
			p := NewEntryProjection(seqIDs(), "").ForChat()
			for _, f := range frames {
				p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
			}
			turns := p.Turns()
			if len(turns) != 2 {
				t.Fatalf("projected %d turns, want 2:\n%s", len(turns), dumpTurns(turns))
			}
			if w := wakesOf(turns[0]); len(w) != 0 || len(turns[0].Entries) != 3 {
				t.Errorf("the completed turn holds %d entries and wakes %+v, want only its own three:\n%s", len(turns[0].Entries), w, dumpTurns(turns))
			}
			if w := wakesOf(turns[1]); len(w) != 1 || w[0].Reason != marotte.WakeReasonJobCheckIn {
				t.Errorf("the wake's turn_wake entries = %+v, want one job_check_in:\n%s", w, dumpTurns(turns))
			}
			var open marotte.EntryTurnOpen
			payloadOf(t, turns[1].Entries[0], &open)
			if open.KASTurnID != "kas-wake" {
				t.Errorf("the wake's turn_open.kas_turn_id = %q, want kas-wake", open.KASTurnID)
			}
			if th, says := thinkingTextsOf(t, turns[1].Entries), saysOf(t, turns[1]); !slices.Equal(th, []string{"still running"}) ||
				!slices.Equal(says, []string{"leaving it"}) {
				t.Errorf("the wake's thoughts %q and says %q, want [still running] and [leaving it]:\n%s", th, says, dumpTurns(turns))
			}
		})
	}
}

// The captured check-in wake with its first thought replayed ahead of its bracket projects as the in-order replay.
// A wake the model answered without thinking (kiro-cli 3.10.0) gets its first say chunk as a thought ahead of it.
func TestEntryProjection_ACapturedWakeKeepsItsShapeWhenItsThoughtBeatsItsBracket(t *testing.T) {
	replay := withWakeThought(t, loadKASCapture(t, "job_check_in").Replay)
	project := func(us []kasUpdate) []ProjectedTurn {
		p := NewEntryProjection(seqIDs(), "").ForChat()
		for _, u := range us {
			p.Ingest(u.Kind, u.Update)
		}
		return p.Turns()
	}
	want := project(replay)
	bracket, thought := -1, -1
	for i, u := range replay {
		if u.Kind == marotte.ACPUpdateSessionInfo && bytes.Contains(u.Update, []byte(`"kind":"turn_start"`)) {
			bracket = i
		}
	}
	for i := bracket + 1; bracket >= 0 && i < len(replay); i++ {
		if replay[i].Kind == marotte.ACPUpdateThoughtChunk {
			thought = i
			break
		}
	}
	if thought < 0 {
		t.Fatal("the capture has no thought after its last turn_start")
	}
	moved := slices.Clone(replay[:bracket])
	moved = append(moved, replay[thought])
	moved = append(moved, replay[bracket:thought]...)
	moved = append(moved, replay[thought+1:]...)
	got := project(moved)
	if len(got) != len(want) {
		t.Fatalf("projected %d turns, want %d:\n%s", len(got), len(want), dumpTurns(got))
	}
	for i := range want {
		if len(got[i].Entries) != len(want[i].Entries) || len(wakesOf(got[i])) != len(wakesOf(want[i])) {
			t.Errorf("turn %d: %d entries and %d wakes, want %d and %d:\n%s", i, len(got[i].Entries), len(wakesOf(got[i])),
				len(want[i].Entries), len(wakesOf(want[i])), dumpTurns(got))
		}
		g, w := got[i].Entries[0], want[i].Entries[0]
		if g.Ts != w.Ts || !bytes.Equal(g.Payload, w.Payload) {
			t.Errorf("turn %d: turn_open at %d with %s, want at %d with %s", i, g.Ts, g.Payload, w.Ts, w.Payload)
		}
	}
}

// withWakeThought is replay with a thought ahead of its last turn's first say chunk, recast from that chunk, when the
// turn holds none.
func withWakeThought(t *testing.T, replay []kasUpdate) []kasUpdate {
	t.Helper()
	bracket := -1
	for i, u := range replay {
		if u.Kind == marotte.ACPUpdateSessionInfo && bytes.Contains(u.Update, []byte(`"kind":"turn_start"`)) {
			bracket = i
		}
	}
	say := -1
	for i := bracket + 1; bracket >= 0 && i < len(replay); i++ {
		switch replay[i].Kind {
		case marotte.ACPUpdateThoughtChunk:
			return replay
		case marotte.ACPUpdateAgentChunk:
			if say < 0 {
				say = i
			}
		case marotte.ACPUpdateToolCall, marotte.ACPUpdateToolUpdate, marotte.ACPUpdatePlan, marotte.ACPUpdateModeChange,
			marotte.ACPUpdateSessionInfo, marotte.ACPUpdateAvailableCommands, marotte.ACPUpdateConfigOption,
			marotte.ACPUpdateUsage:
		}
	}
	if say < 0 {
		return replay
	}
	var f map[string]any
	if err := json.Unmarshal(replay[say].Update, &f); err != nil {
		t.Fatalf("decode %s update: %v", replay[say].Kind, err)
	}
	f["sessionUpdate"] = string(marotte.ACPUpdateThoughtChunk)
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Insert(slices.Clone(replay), say, kasUpdate{Kind: marotte.ACPUpdateThoughtChunk, Update: raw})
}

func hookReplayFrame(t *testing.T, op, status string, extra map[string]any) [2]any {
	t.Helper()
	kiro := map[string]any{"hook": map[string]any{
		"hookId": "h1", "operationId": op, "name": "gate", "status": status, "actionType": "runCommand",
	}}
	maps.Copy(kiro, extra)
	return pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "hook_update", kiro))
}

// A replayed hook is the live path's Hook fired card: in its lane inside a turn, and in the next turn when KAS
// recorded it between turns, as it does a UserPromptSubmit hook ahead of the prompt's row.
func TestEntryProjection_AReplayedHookIsItsCard(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		hookReplayFrame(t, "op-1", "completed", map[string]any{"agentSubtaskId": "sub-1"}),
		turnEndFrame(t, "end_turn"),
		hookReplayFrame(t, "op-2", "running", nil),
		hookReplayFrame(t, "op-2", "failed", nil),
		replayUserRow{id: "kas-rec-2", ts: "2026-09-15T09:00:00.000Z", text: "next"}.frame(t),
		turnStartFrame(t),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 2 {
		t.Fatalf("projected %d turns, want 2:\n%s", len(turns), dumpTurns(turns))
	}
	for i, want := range []struct {
		id, lane string
		status   marotte.ToolStatus
	}{{"hook-op-1", "sub-1", marotte.ToolCompleted}, {"hook-op-2", "", marotte.ToolFailed}} {
		var cards []marotte.Entry
		for _, e := range turns[i].Entries {
			if e.Kind == marotte.EntryKindToolCall {
				cards = append(cards, e)
			}
		}
		if len(cards) != 1 || cards[0].ID != want.id || cards[0].Lane != want.lane {
			t.Fatalf("turn %d tool calls = %+v, want only %s in lane %q:\n%s", i, cards, want.id, want.lane, dumpTurns(turns))
		}
		var call marotte.EntryToolCall
		payloadOf(t, cards[0], &call)
		if call.Kind != marotte.ToolKindHook || call.Status != want.status || call.Title != "Hook fired: gate" {
			t.Errorf("turn %d card = %+v, want a %s Hook fired: gate card", i, call, want.status)
		}
	}
}

// KAS replays a PostToolUse hook's systemMessage on its hook frame as the live path gets it, so a reload keeps the card
// marked as the hook's message.
func TestEntryProjection_AReplayedSystemMessageHookIsMarked(t *testing.T) {
	hook := map[string]any{
		"hookId": "h1", "operationId": "op-1", "name": "gate", "status": "completed", "actionType": "runCommand",
		"output": map[string]any{"result": map[string]any{"output": "2 lint issues", "isSystemMessage": true}},
	}
	turns := entryProject([][2]any{
		turnStartFrame(t),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "hook_update", map[string]any{"hook": hook})),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var calls []marotte.EntryToolCall
	for _, e := range turns[0].Entries {
		if e.Kind == marotte.EntryKindToolCall {
			var call marotte.EntryToolCall
			payloadOf(t, e, &call)
			calls = append(calls, call)
		}
	}
	if len(calls) != 1 || !calls[0].HookMessage || calls[0].Output != "2 lint issues" || calls[0].Status != marotte.ToolCompleted {
		t.Errorf("tool calls = %+v, want one completed hook card marked as the hook's message \"2 lint issues\"", calls)
	}
}

// A replayed pre-prompt hook says whether its card could have ended its prompt: KAS reports a UserPromptSubmit hook
// failed for any non-zero exit but blocks only on exit 2, an exit-0 decision or a plugin decision with no exit code,
// and a cancel ends the prompt.
func TestEntryProjection_APrePromptHookSaysWhetherItCouldHaveEndedItsPrompt(t *testing.T) {
	for name, tc := range map[string]struct {
		status   string
		exitCode any
		want     bool
	}{
		"a pass":                         {"completed", 0, false},
		"a block on exit 2":              {"failed", 2, true},
		"a block by an exit-0 decision":  {"failed", 0, true},
		"a failure with no exit code":    {"failed", nil, true},
		"a failure that does not block":  {"failed", 1, false},
		"a completed non-zero exit of 3": {"completed", 3, false},
		"a cancel":                       {"canceled", nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			hook := map[string]any{"hookId": "h1", "operationId": "op-1", "name": "gate", "status": tc.status, "actionType": "runCommand"}
			if tc.exitCode != nil {
				hook["output"] = map[string]any{"command": "gate.sh", "result": map[string]any{"exitCode": tc.exitCode}}
			}
			turns := entryProject([][2]any{
				pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "hook_update", map[string]any{"hook": hook})),
				replayUserRow{id: "kas-rec-1", ts: "2026-09-15T09:00:00.000Z", text: "go"}.frame(t),
				turnStartFrame(t),
				turnEndFrame(t, "end_turn"),
			})
			if len(turns) != 1 || len(turns[0].HooksBefore) != 1 {
				t.Fatalf("projected %d turns, want one with one pre-prompt hook:\n%s", len(turns), dumpTurns(turns))
			}
			if got := turns[0].HooksBefore[0].CouldHalt; got != tc.want {
				t.Errorf("CouldHalt = %v, want %v", got, tc.want)
			}
		})
	}
}

// triggerMap answers the trigger each live operation was named under, by operation id.
type triggerMap map[string]string

func (m triggerMap) ObservedHookTrigger(operationID string) (string, bool) {
	trigger, ok := m[operationID]
	return trigger, ok
}

// A replayed hook card names the trigger its live operation was named under, in the turn and between turns: with
// hooks.showStatus off the transcript keeps a quiet hook only when its trigger gates a tool call.
func TestEntryProjection_AReplayedHookCardNamesItsTrigger(t *testing.T) {
	p := NewEntryProjection(seqIDs(), "").WithHookTriggers(triggerMap{"op-1": "PreToolUse", "op-2": "PreToolUse"})
	for _, f := range [][2]any{
		turnStartFrame(t),
		hookReplayFrame(t, "op-1", "completed", nil),
		turnEndFrame(t, "end_turn"),
		hookReplayFrame(t, "op-2", "completed", nil),
		replayUserRow{id: "kas-rec-2", ts: "2026-09-15T09:00:00.000Z", text: "next"}.frame(t),
		turnStartFrame(t),
		turnEndFrame(t, "end_turn"),
	} {
		p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
	}
	turns := p.Turns()
	var triggers []string
	for i := range turns {
		for _, e := range turns[i].Entries {
			if e.Kind == marotte.EntryKindToolCall {
				var call marotte.EntryToolCall
				payloadOf(t, e, &call)
				triggers = append(triggers, call.HookTrigger)
			}
		}
	}
	if !slices.Equal(triggers, []string{"PreToolUse", "PreToolUse"}) {
		t.Errorf("hook card triggers = %q, want PreToolUse on both:\n%s", triggers, dumpTurns(turns))
	}
}

// KAS rewrites a moved call's stored result when its job ends, so the replay carries that end inside the call's turn.
// A job that outlived its turn is sealed as the live close sealed it: completed, the job running, its end filed apart.
// One that ended inside its turn keeps its result, and its end row follows the result as the live settle files it.
// Either row keeps the result's output.
func TestEntryProjection_AJobThatOutlivedItsTurnIsSealedAsLive(t *testing.T) {
	job := func(endedAt string) map[string]any {
		return map[string]any{"job": map[string]any{"id": "j1", "kind": "shell", "end": map[string]any{
			"status": "cancelled", "stopReason": "session_close", "startedAt": "2026-09-15T12:00:02.000Z", "endedAt": endedAt,
		}}}
	}
	cases := []struct {
		name, endedAt string
		want          marotte.EntryToolResult
		// endAfter is the entry kind the job's end row follows.
		endAfter marotte.EntryKind
	}{
		{
			"ended after the turn", "2026-09-15T12:05:00.000Z",
			marotte.EntryToolResult{Status: marotte.ToolCompleted, Job: &marotte.BackgroundJob{ID: "j1"}},
			marotte.EntryKindTurnClose,
		},
		{
			"ended inside the turn", "2026-09-15T12:00:05.000Z",
			marotte.EntryToolResult{Status: marotte.ToolFailed, Output: "cancelled"},
			marotte.EntryKindToolResult,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			update := toolUpdateFrame(t, "call-1", "failed", job(c.endedAt))
			var u map[string]any
			_ = json.Unmarshal(update[1].(json.RawMessage), &u)
			u["rawOutput"] = "cancelled"
			update[1] = mustJSON(t, u)
			turns := chatProject([][2]any{
				turnStartFrame(t),
				toolCallFrame(t, "call-1", nil),
				update,
				pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
					"turnEnd": map[string]any{"stopReason": "end_turn"}, "timestamp": "2026-09-15T12:00:10.000Z",
				})),
			})
			var got marotte.EntryToolResult
			payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &got)
			if got.Status != c.want.Status || got.Output != c.want.Output || (c.want.Job != nil && (got.Job == nil || got.Job.End != nil)) {
				t.Errorf("result = %+v (job %+v), want %+v", got, got.Job, c.want)
			}
			kinds := kindsOf(turns[0])
			at := slices.Index(kinds, c.endAfter)
			if at < 0 || at+1 >= len(kinds) || kinds[at+1] != marotte.EntryKindJobEnded || slices.Index(kinds, marotte.EntryKindJobEnded) != at+1 {
				t.Fatalf("entries = %v, want the job's one end right after its %s:\n%s", kinds, c.endAfter, dumpTurns(turns))
			}
			var end marotte.EntryJobEnded
			payloadOf(t, turns[0].Entries[at+1], &end)
			if end.JobID != "j1" || end.ToolCallID != "call-1" || end.Output != "cancelled" || end.End.EndedAt != c.endedAt {
				t.Errorf("job_ended = %+v, want j1's end with the result's output", end)
			}
		})
	}
}

// Two results in one turn can name the same job, and only one carries its end: the end row files after that
// result, and the other result is left as KAS stored it.
func TestEntryProjection_TwoResultsNamingOneJobFileOneEnd(t *testing.T) {
	ended := map[string]any{"job": map[string]any{"id": "j1", "kind": "shell", "end": map[string]any{
		"status": "completed", "startedAt": "2026-09-15T12:00:02.000Z", "endedAt": "2026-09-15T12:00:05.000Z",
	}}}
	running := map[string]any{"job": map[string]any{"id": "j1", "kind": "shell"}}
	for _, endFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("end first %v", endFirst), func(t *testing.T) {
			first, second := running, ended
			endCall := "call-2"
			if endFirst {
				first, second, endCall = ended, running, "call-1"
			}
			turns := chatProject([][2]any{
				turnStartFrame(t),
				toolCallFrame(t, "call-1", nil),
				toolUpdateFrame(t, "call-1", "completed", first),
				toolCallFrame(t, "call-2", nil),
				toolUpdateFrame(t, "call-2", "completed", second),
				pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
					"turnEnd": map[string]any{"stopReason": "end_turn"}, "timestamp": "2026-09-15T12:00:10.000Z",
				})),
			})
			ids := make([]string, 0, len(turns[0].Entries))
			for _, e := range turns[0].Entries {
				ids = append(ids, e.ID)
			}
			at := slices.Index(ids, marotte.ToolResultID(endCall))
			ends := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id != marotte.JobEndedID("j1") })
			if at < 0 || at+1 >= len(ids) || ids[at+1] != marotte.JobEndedID("j1") || len(ends) != 1 {
				t.Fatalf("want j1's one end right after %s's result:\n%s", endCall, dumpTurns(turns))
			}
			var end marotte.EntryJobEnded
			payloadOf(t, turns[0].Entries[at+1], &end)
			if end.ToolCallID != endCall || end.End.Status != marotte.BackgroundJobCompleted {
				t.Errorf("job_ended = %+v, want %s's completed end", end, endCall)
			}
		})
	}
}

// The captured job outlived its turn and was cancelled at session close. KAS rewrote its result with the output
// and end, and replays the end's notice without the output; the reload keeps both, as the live end row did, and
// files the end from the result when the notice is missing.
func TestEntryProjection_AnOutlivedJobsEndKeepsItsOutput(t *testing.T) {
	updates := testsupport.KASJobUpdates(t, "job_check_in", "shell")
	job, ended := updates[0].ID, updates[len(updates)-1].EndedAt
	if ended == "" {
		t.Fatal("the capture's last shell job update carries no endedAt")
	}
	for _, withNotice := range []bool{true, false} {
		t.Run(fmt.Sprintf("notice %v", withNotice), func(t *testing.T) {
			p := NewEntryProjection(seqIDs(), "").ForChat()
			for _, u := range loadKASCapture(t, "job_check_in").Replay {
				meta := kasMeta(t, u)
				if meta["replay"] != true {
					continue
				}
				if n, _ := meta["notification"].(map[string]any); !withNotice && n["jobId"] == job {
					continue
				}
				p.Ingest(u.Kind, u.Update)
			}
			turns := p.Turns()
			var res marotte.EntryToolResult
			payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &res)
			if res.Status != marotte.ToolCompleted || res.Job == nil || res.Job.ID != job || res.Job.End != nil {
				t.Errorf("card result = %+v (job %+v), want completed with its job running", res, res.Job)
			}
			var ends []marotte.Entry
			for _, turn := range turns {
				for _, e := range turn.Entries {
					if e.Kind == marotte.EntryKindJobEnded {
						ends = append(ends, e)
					}
				}
			}
			if len(ends) != 1 || ends[0].ID != marotte.JobEndedID(job) || ends[0].Turn != turns[len(turns)-1].Entries[0].Turn {
				t.Fatalf("job_ended entries = %+v, want one in the last turn:\n%s", ends, dumpTurns(turns))
			}
			var end marotte.EntryJobEnded
			payloadOf(t, ends[0], &end)
			if !strings.Contains(end.Output, "Command was cancelled") || end.End.Status != marotte.BackgroundJobCancelled ||
				end.End.EndedAt != ended || end.ToolCallID != "run_command_"+job {
				t.Errorf("job_ended = %+v, want the cancelled end with its output and card", end)
			}
		})
	}
}

// A step's run log holds no turn_wake live, so a projection not filing wakes files none.
func TestEntryProjection_AStepReplayFilesNoWake(t *testing.T) {
	turns := entryProject([][2]any{turnStartFrame(t), wakeChunkFrame(t, "send-message-wake", "on it"), turnEndFrame(t, "end_turn")})
	if len(turns) != 1 || len(wakesOf(turns[0])) != 0 {
		t.Errorf("want one unwoken turn:\n%s", dumpTurns(turns))
	}
}

// TestEntryProjection_TheEmptyBoundaryRowDoesNotHijackTheNextPrompt pins the id-change flush.
func TestEntryProjection_TheEmptyBoundaryRowDoesNotHijackTheNextPrompt(t *testing.T) {
	turns := entryProject([][2]any{
		pair(replaySteerFrame(t, "steering_boundary_65cbb64e", "")),
		replayUserRow{id: "kas-rec-1", ts: "2026-09-15T09:00:00.000Z", text: "a real question"}.frame(t),
		turnStartFrame(t),
		agentChunkFrame(t, "answering"),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	for _, e := range turns[0].Entries {
		if e.Kind == marotte.EntryKindSteer {
			t.Fatalf("projected the boundary row as a steer:\n%s", dumpTurns(turns))
		}
	}
	var payload marotte.EntryTurnOpen
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnOpen), &payload)
	if payload.Prompt == nil || payload.Prompt.ID != "kas-rec-1" {
		t.Errorf("turn_open prompt = %+v, want the reader's own row", payload.Prompt)
	}
}

// TestEntryProjection_TurnsIsIdempotent: the swap may read the projection more than
// once, so a second read must answer the same turns rather than closing another one.
func TestEntryProjection_TurnsIsIdempotent(t *testing.T) {
	p := NewEntryProjection(seqIDs(), "")
	for _, f := range [][2]any{turnStartFrame(t), agentChunkFrame(t, "hi"), turnEndFrame(t, "end_turn")} {
		p.Ingest(f[0].(marotte.ACPUpdateKind), f[1].(json.RawMessage))
	}
	first := p.Turns()
	second := p.Turns()
	if dumpTurns(first) != dumpTurns(second) {
		t.Errorf("second read differs:\nfirst:\n%s\nsecond:\n%s", dumpTurns(first), dumpTurns(second))
	}
}

// TestEntryProjection_TwoLoadsOfOneReplayAgree: the projection is deterministic given
// its id generator, which is what makes the merge's idempotence reachable at all.
func TestEntryProjection_TwoLoadsOfOneReplayAgree(t *testing.T) {
	for _, name := range []string{"steer", "compact", "delegate"} {
		r := loadKASCapture(t, name).Replay
		if a, b := dumpTurns(projectUpdates(r)), dumpTurns(projectUpdates(r)); a != b {
			t.Errorf("%s: two loads of one replay differ:\nfirst:\n%s\nsecond:\n%s", name, a, b)
		}
	}
}

// TestEntryProjection_AThinkingDeltaIsItsOwnEntry: a reasoning stream is its own action
// with its own say id, so it is a thinking entry rather than text.
func TestEntryProjection_AThinkingDeltaIsItsOwnEntry(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		pair(replayFrame(t, marotte.ACPUpdateThoughtChunk, "weighing two shapes", "", map[string]any{
			"messageId": "reason-1-say",
			"timestamp": "2026-09-15T14:00:00.000Z",
		})),
		agentChunkFrame(t, "picked the second"),
		turnEndFrame(t, "end_turn"),
	})
	want := []marotte.EntryKind{
		marotte.EntryKindTurnOpen,
		marotte.EntryKindThinking,
		marotte.EntryKindText,
		marotte.EntryKindTurnClose,
	}
	if got := kindsOf(turns[0]); !slices.Equal(got, want) {
		t.Errorf("entry kinds = %v, want %v:\n%s", got, want, dumpTurns(turns))
	}
}

// TestEntryProjection_TheCloserCarriesTheWiresOwnConclusion pins the outcome from
// ConcludeStopReason and the metering from the preceding turn_completion.
func TestEntryProjection_TheCloserCarriesTheWiresOwnConclusion(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "working"),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_completion", map[string]any{
			"promptTurnSummaries": []any{map[string]any{"unit": "credit", "usage": 0.5}},
			"elapsedTime":         1200.0,
		})),
		turnEndFrame(t, "cancelled"),
	})
	var payload marotte.EntryTurnClose
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnClose), &payload)
	if payload.Outcome != marotte.TurnOutcomeCancelled {
		t.Errorf("outcome = %q, want %q", payload.Outcome, marotte.TurnOutcomeCancelled)
	}
	if payload.StopReasonRaw != "cancelled" {
		t.Errorf("stop_reason_raw = %q, want the wire's own value", payload.StopReasonRaw)
	}
	if payload.Credits != 0.5 {
		t.Errorf("credits = %v, want 0.5", payload.Credits)
	}
	if payload.ElapsedMs != 1200 {
		t.Errorf("elapsed_ms = %v, want 1200", payload.ElapsedMs)
	}
}

// TestEntryProjection_TwoTurnCompletionsSumCreditsAndDuration pins the replay twin of
// turnlog.Turn.Meter: each metering frame reports its own share, so both fields sum.
func TestEntryProjection_TwoTurnCompletionsSumCreditsAndDuration(t *testing.T) {
	completion := func(credits, elapsedMs float64) [2]any {
		return pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_completion", map[string]any{
			"promptTurnSummaries": []any{map[string]any{"unit": "credit", "usage": credits}},
			"elapsedTime":         elapsedMs,
		}))
	}
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "first execution"),
		completion(0.5, 1200),
		agentChunkFrame(t, "second execution"),
		completion(0.25, 800),
		turnEndFrame(t, "end_turn"),
	})
	var payload marotte.EntryTurnClose
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnClose), &payload)
	if payload.Credits != 0.75 {
		t.Errorf("credits = %v, want 0.75", payload.Credits)
	}
	if payload.ElapsedMs != 2000 {
		t.Errorf("elapsed_ms = %v, want 2000", payload.ElapsedMs)
	}
}

// toolCallFrame builds a replayed tool_call. extra merges into _meta.kiro, so a test
// names only the discriminator it is about.
func toolCallFrame(t *testing.T, id string, extra map[string]any) [2]any {
	t.Helper()
	kiro := map[string]any{
		"replay":    true,
		"messageId": id + "-call",
		"timestamp": "2026-09-15T12:00:02.000Z",
	}
	maps.Copy(kiro, extra)
	return pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateToolCall),
		"toolCallId":    id,
		"title":         "Run Command",
		"kind":          "execute",
		"status":        "pending",
		"_meta":         map[string]any{"kiro": kiro},
	}))
}

func toolUpdateFrame(t *testing.T, id, status string, extra map[string]any) [2]any {
	t.Helper()
	kiro := map[string]any{
		"replay":    true,
		"messageId": id + "-result",
		"timestamp": "2026-09-15T12:00:07.000Z",
	}
	maps.Copy(kiro, extra)
	return pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateToolUpdate),
		"toolCallId":    id,
		"status":        status,
		"_meta":         map[string]any{"kiro": kiro},
	}))
}

// TestEntryProjection_ATurnWithNoTurnEndEmitsNoCloser pins that a replay ending inside a turn
// settles its calls and emits NO turn_close (an empty outcome would be rejected).
func TestEntryProjection_ATurnWithNoTurnEndEmitsNoCloser(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "half an answer"),
		toolCallFrame(t, "call-1", nil),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	kinds := kindsOf(turns[0])
	if slices.Contains(kinds, marotte.EntryKindTurnClose) {
		t.Errorf("entry kinds = %v, want no turn_close for a turn KAS never ended:\n%s",
			kinds, dumpTurns(turns))
	}
	result := entryOfKind(t, turns[0], marotte.EntryKindToolResult)
	var payload marotte.EntryToolResult
	payloadOf(t, result, &payload)
	if payload.Status != marotte.ToolAborted {
		t.Errorf("status = %q, want %q — the replay never settled the call", payload.Status, marotte.ToolAborted)
	}
	for _, e := range turns[0].Entries {
		if e.Kind != marotte.EntryKindTurnClose {
			continue
		}
		var c marotte.EntryTurnClose
		payloadOf(t, e, &c)
		if c.Outcome == "" {
			t.Errorf("turn_close carries an empty outcome, which the wire refuses:\n%s", e.Payload)
		}
	}
}

// TestEntryProjection_APayloadlessTurnEndClosesAsUnknown: a bracket with no turnEnd
// block still closes the turn, and the outcome it stamps is ConcludeStopReason's own
// answer for an unstated reason rather than an empty string the wire refuses.
func TestEntryProjection_APayloadlessTurnEndClosesAsUnknown(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "done"),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", infoKindTurnEnd, nil)),
	})
	closer := entryOfKind(t, turns[0], marotte.EntryKindTurnClose)
	var c marotte.EntryTurnClose
	payloadOf(t, closer, &c)
	if c.Outcome != marotte.TurnOutcomeUnknown {
		t.Errorf("outcome = %q, want %q for a bracket carrying no stop reason", c.Outcome, marotte.TurnOutcomeUnknown)
	}
}

// TestEntryProjection_AnUnsettlingUpdateLeavesTheCallForTheClose pins that a status-less or
// non-terminal update projects no tool_result (an empty status costs the client the window).
func TestEntryProjection_AnUnsettlingUpdateLeavesTheCallForTheClose(t *testing.T) {
	for name, status := range map[string]string{"statusless": "", "in_progress": "in_progress"} {
		t.Run(name, func(t *testing.T) {
			turns := entryProject([][2]any{
				turnStartFrame(t),
				toolCallFrame(t, "call-1", nil),
				toolUpdateFrame(t, "call-1", status, nil),
				turnEndFrame(t, "end_turn"),
			})
			var results []marotte.EntryToolResult
			for _, e := range turns[0].Entries {
				if e.Kind != marotte.EntryKindToolResult {
					continue
				}
				var payload marotte.EntryToolResult
				payloadOf(t, e, &payload)
				results = append(results, payload)
			}
			if len(results) != 1 {
				t.Fatalf("projected %d tool_result entries, want exactly the close's abort:\n%s",
					len(results), dumpTurns(turns))
			}
			if results[0].Status != marotte.ToolAborted {
				t.Errorf("tool_result status = %q, want %q — the update settled nothing",
					results[0].Status, marotte.ToolAborted)
			}
		})
	}
}

// TestEntryProjection_AContinuationIsSettledAtTurns pins that Turns() settles a continuation
// after the closer.
func TestEntryProjection_AContinuationIsSettledAtTurns(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "first"),
		turnEndFrame(t, "end_turn"),
		toolCallFrame(t, "call-2", nil),
		agentChunkFrame(t, "see the note ["),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	result := entryOfKind(t, turns[0], marotte.EntryKindToolResult)
	if result.ID != marotte.ToolResultID("call-2") {
		t.Errorf("result id = %q, want the continuation's call aborted", result.ID)
	}
	var payload marotte.EntryToolResult
	payloadOf(t, result, &payload)
	if payload.Status != marotte.ToolAborted {
		t.Errorf("status = %q, want %q", payload.Status, marotte.ToolAborted)
	}
	wantSays := []string{"first", "see the note ["}
	if got := saysOf(t, turns[0]); !slices.Equal(got, wantSays) {
		t.Errorf("says = %q, want %q — the continuation's held tail was lost:\n%s", got, wantSays, dumpTurns(turns))
	}
}

// TestEntryProjection_ASayChangeSettlesTheLanesCarry pins that a carry withheld at the end of
// say S belongs to S, settled at the next say or a thinking delta.
func TestEntryProjection_ASayChangeSettlesTheLanesCarry(t *testing.T) {
	say := func(kind marotte.ACPUpdateKind, id, text string) [2]any {
		return pair(replayFrame(t, kind, text, "", map[string]any{"messageId": id}))
	}
	t.Run("another say", func(t *testing.T) {
		turns := entryProject([][2]any{
			turnStartFrame(t),
			say(marotte.ACPUpdateAgentChunk, "s1-say", "first part ["),
			say(marotte.ACPUpdateAgentChunk, "s2-say", "second part"),
			turnEndFrame(t, "end_turn"),
		})
		wantSays := []string{"first part [", "second part"}
		if got := saysOf(t, turns[0]); !slices.Equal(got, wantSays) {
			t.Errorf("says = %q, want %q — the held tail moved to the next say:\n%s", got, wantSays, dumpTurns(turns))
		}
	})
	t.Run("a thinking delta over a text say", func(t *testing.T) {
		// The text say is wholly withheld, so its release decides where the entry is created.
		turns := entryProject([][2]any{
			turnStartFrame(t),
			say(marotte.ACPUpdateAgentChunk, "s1-say", "["),
			say(marotte.ACPUpdateThoughtChunk, "r1-say", "weighing"),
			say(marotte.ACPUpdateAgentChunk, "s2-say", "more"),
			turnEndFrame(t, "end_turn"),
		})
		want := []marotte.EntryKind{
			marotte.EntryKindTurnOpen,
			marotte.EntryKindText,
			marotte.EntryKindThinking,
			marotte.EntryKindText,
			marotte.EntryKindTurnClose,
		}
		if got := kindsOf(turns[0]); !slices.Equal(got, want) {
			t.Fatalf("entry kinds = %v, want %v — the text say must be sealed at the thinking delta:\n%s",
				got, want, dumpTurns(turns))
		}
		if got := saysOf(t, turns[0]); !slices.Equal(got, []string{"[", "more"}) {
			t.Errorf("says = %q, want each say to hold its own text:\n%s", got, dumpTurns(turns))
		}
	})
}

// TestEntryProjection_TheCompactionLandsAfterTheSayItsSeparatorSealed pins the live order:
// seal, then compaction.
func TestEntryProjection_TheCompactionLandsAfterTheSayItsSeparatorSealed(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "["),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", infoKindSeparator, nil)),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", infoKindSummary, map[string]any{
			"summaryMessage": map[string]any{"content": "the gist"},
		})),
		turnEndFrame(t, "end_turn"),
	})
	want := []marotte.EntryKind{
		marotte.EntryKindTurnOpen,
		marotte.EntryKindText,
		marotte.EntryKindCompaction,
		marotte.EntryKindTurnClose,
	}
	if got := kindsOf(turns[0]); !slices.Equal(got, want) {
		t.Errorf("entry kinds = %v, want %v — the released say must precede the compaction:\n%s",
			got, want, dumpTurns(turns))
	}
}

// TestEntryProjection_ReplayedRefusalChunkIsNotProse pins the refusal rule on replay.
func TestEntryProjection_ReplayedRefusalChunkIsNotProse(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "partial"),
		pair(replayFrame(t, marotte.ACPUpdateAgentChunk, "I cannot help", "", map[string]any{
			"refusal": map[string]any{"category": "c", "explanation": "I cannot help"},
		})),
		turnEndFrame(t, "content_filtered"),
	})
	if got := saysOf(t, turns[0]); !slices.Equal(got, []string{"partial"}) {
		t.Errorf("text entries = %q, want only the prose before the refusal:\n%s", got, dumpTurns(turns))
	}
	var payload marotte.EntryTurnClose
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnClose), &payload)
	want := marotte.RefusalInfo{Category: "c", Explanation: "I cannot help"}
	if payload.Refusal == nil || *payload.Refusal != want {
		t.Errorf("turn_close.refusal = %+v, want %+v", payload.Refusal, want)
	}
}

// TestEntryProjection_TurnEndStopDetailsRefusalFillsTurnClose: a replayed turn whose
// refusal reached no chunk still carries it on the turn_end, and that is the closer's
// refusal.
func TestEntryProjection_TurnEndStopDetailsRefusalFillsTurnClose(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "working"),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
			"turnEnd": map[string]any{
				"stopReason":  "refusal",
				"stopDetails": map[string]any{"refusal": map[string]any{"category": "c", "recommendedModel": "m"}},
			},
		})),
	})
	var payload marotte.EntryTurnClose
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnClose), &payload)
	want := marotte.RefusalInfo{Category: "c", RecommendedModel: "m"}
	if payload.Refusal == nil || *payload.Refusal != want {
		t.Errorf("turn_close.refusal = %+v, want %+v", payload.Refusal, want)
	}
}

// A replayed turn kiro-cli cut at its model-call limit projects the same close a live one records.
func TestEntryProjection_ATurnEndAtTheModelCallLimitKeepsItsKind(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "working"),
		turnEndFrame(t, "tool_use"),
	})
	var c marotte.EntryTurnClose
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnClose), &c)
	if c.Outcome != marotte.TurnOutcomeFailed || c.FailureKind != marotte.FailureKindModelCallLimit || c.FailureReason != marotte.ModelCallLimitTurnReason {
		t.Errorf("turn_close = {%s %q %q}, want {failed %q %q}", c.Outcome, c.FailureKind, c.FailureReason,
			marotte.FailureKindModelCallLimit, marotte.ModelCallLimitTurnReason)
	}
}

// A replayed failed turn carries the engine's own account: the display_error row
// replays before its turn_end, and turn_end itself carries no failure sentence.
func TestEntryProjection_ReplayedDisplayErrorIsTheFailedTurnsReason(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		agentChunkFrame(t, "working"),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "display_error", map[string]any{
			"displayError": map[string]any{"message": "Your connection was interrupted.", "errorType": "ge"},
		})),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
			"turnEnd": map[string]any{"stopReason": "error"},
		})),
	})
	var payload marotte.EntryTurnClose
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnClose), &payload)
	if payload.FailureReason != "Your connection was interrupted." {
		t.Errorf("turn_close.failure_reason = %q, want the replayed engine sentence", payload.FailureReason)
	}
}

// A display_error on a turn that then ended cleanly is not its verdict.
func TestEntryProjection_ReplayedDisplayErrorLeavesACleanTurnClean(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "display_error", map[string]any{
			"displayError": map[string]any{"message": "Sub-agent stalled.", "errorType": "ge"},
		})),
		agentChunkFrame(t, "recovered"),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
			"turnEnd": map[string]any{"stopReason": "end_turn"},
		})),
	})
	var payload marotte.EntryTurnClose
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnClose), &payload)
	if payload.FailureReason != "" {
		t.Errorf("turn_close.failure_reason = %q, want empty on a clean turn", payload.FailureReason)
	}
}

// A replayed turn the engine failed on its credential closes with the sign-in cause, worded without the outage
// the replay cannot know about.
func TestEntryProjection_AReplayedAuthClassClosesWithTheSignInCause(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "display_error", map[string]any{
			"displayError": map[string]any{"message": "Authentication failed. Please sign in again.", "errorType": "TokenExpiredError"},
		})),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
			"turnEnd": map[string]any{"stopReason": "error"},
		})),
	})
	var c marotte.EntryTurnClose
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindTurnClose), &c)
	if c.FailureKind != marotte.FailureKindSignIn || c.FailureReason != marotte.SignInFailedReason {
		t.Errorf("turn_close = {%q %q}, want {%q %q}", c.FailureKind, c.FailureReason,
			marotte.FailureKindSignIn, marotte.SignInFailedReason)
	}
}

func TestEntryProjection_AReplayedOffloadReachesTheResult(t *testing.T) {
	path := "/config/home/.kiro/sessions/ab12/sess_1/tool-outputs/execute_bash-0a1b2c3d.txt"
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", nil),
		toolUpdateFrame(t, "call-1", "completed", map[string]any{
			"outputTransformation": map[string]any{"kind": "offloaded", "absFilePath": path, "totalChars": 31000},
		}),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var payload marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &payload)
	if payload.Offload == nil || payload.Offload.Path != path || payload.Offload.TotalChars != 31000 {
		t.Errorf("tool_result offload = %+v, want path %q and 31000 chars", payload.Offload, path)
	}
}

func TestEntryProjection_WithSessionNamesItOnEveryTurnOpen(t *testing.T) {
	turns := projectWith(NewEntryProjection(seqIDs(), "").WithSession("s-1"), [][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", nil),
		turnStartFrame(t),
		toolCallFrame(t, "call-2", nil),
	})
	if len(turns) != 2 {
		t.Fatalf("projected %d turns, want 2:\n%s", len(turns), dumpTurns(turns))
	}
	for i := range turns {
		var open marotte.EntryTurnOpen
		payloadOf(t, entryOfKind(t, turns[i], marotte.EntryKindTurnOpen), &open)
		if open.SessionID != "s-1" {
			t.Errorf("turn %d turn_open session = %q, want s-1", i, open.SessionID)
		}
	}
}

func TestEntryProjection_AReplayedMcpAppReachesTheResult(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", nil),
		toolUpdateFrame(t, "call-1", "completed", map[string]any{
			"mcpApp": map[string]any{"serverName": "weather", "toolName": "forecast", "resourceUri": "ui://weather/v", "resultOmitted": true},
		}),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var payload marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &payload)
	want := marotte.ToolMcpApp{ServerName: "weather", ToolName: "forecast", ResourceURI: "ui://weather/v", ResultOmitted: true}
	if payload.McpApp == nil || payload.McpApp.ServerName != want.ServerName || payload.McpApp.ToolName != want.ToolName ||
		payload.McpApp.ResourceURI != want.ResourceURI || payload.McpApp.ResultOmitted != want.ResultOmitted || payload.McpApp.Result != nil {
		t.Errorf("tool_result mcp_app = %+v, want %+v", payload.McpApp, want)
	}
}

func TestEntryProjection_AnUnansweredMcpAppBindsNoView(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", nil),
		toolUpdateFrame(t, "call-1", "failed", map[string]any{
			"mcpApp": map[string]any{"serverName": "weather", "toolName": "forecast", "resourceUri": "ui://weather/v"},
		}),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var payload marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &payload)
	if payload.McpApp != nil {
		t.Errorf("tool_result mcp_app = %+v, want nil", payload.McpApp)
	}
}

// A reloaded chat keeps the safety check's badge: KAS maps its stored row back onto the replayed update.
func TestEntryProjection_AReplayedClassifierApprovalReachesTheResult(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", nil),
		toolUpdateFrame(t, "call-1", "completed", map[string]any{"trustClassifierApproved": true}),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var payload marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &payload)
	if !payload.ClassifierApproved {
		t.Errorf("tool_result classifier_approved = false, want the replayed trustClassifierApproved kept")
	}
}

// The replay builds its tool_call from the same frame decoder as the live path.
func TestEntryProjection_ToolCallCarriesMCPIdentity(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
			"sessionUpdate": string(marotte.ACPUpdateToolCall),
			"toolCallId":    "call-1",
			"title":         "@probe/echo_text",
			"kind":          "other",
			"status":        "pending",
			"_meta": map[string]any{"kiro": map[string]any{
				"replay": true, "messageId": "call-1-call", "timestamp": "2026-09-15T12:00:02.000Z",
				"serverName": "probe", "toolOrigin": "default",
			}},
		})),
		toolUpdateFrame(t, "call-1", "completed", nil),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var call marotte.EntryToolCall
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolCall), &call)
	want := marotte.MCPToolIdentity{ServerName: "probe", ToolName: "echo_text"}
	if call.MCP == nil || *call.MCP != want {
		t.Errorf("replayed tool_call mcp = %+v, want %+v", call.MCP, want)
	}
}

// TestEntryProjection_ACallTheLiveWireNeverOpenedIsDropped pins that a call KAS replays already settled, which
// reached the live chat only as a bare update the live fold drops, is not restored from its replay either; an
// unsettled call beside it is.
func TestEntryProjection_ACallTheLiveWireNeverOpenedIsDropped(t *testing.T) {
	settled := toolCallFrame(t, "call-settled", nil)
	var call map[string]any
	if err := json.Unmarshal(settled[1].(json.RawMessage), &call); err != nil {
		t.Fatal(err)
	}
	call["status"] = "completed"
	settled[1] = mustJSON(t, call)

	turns := entryProject([][2]any{
		turnStartFrame(t),
		settled,
		toolUpdateFrame(t, "call-settled", "completed", nil),
		toolCallFrame(t, "call-open", nil),
		toolUpdateFrame(t, "call-open", "completed", nil),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var sawOpen bool
	for _, e := range turns[0].Entries {
		switch e.ID {
		case "call-settled", marotte.ToolResultID("call-settled"):
			t.Errorf("the projection holds %s %q, which the live chat never showed:\n%s", e.Kind, e.ID, dumpTurns(turns))
		case "call-open":
			sawOpen = true
		}
	}
	if !sawOpen {
		t.Errorf("the projection lost the unsettled call:\n%s", dumpTurns(turns))
	}
}

// A call that raised an ask was on the live chat, its card holding the ask, though KAS records it only once it settled
// and so replays it settled: its call and result are restored. The shape is compact_inturn's approved shell call that
// failed to start.
func TestEntryProjection_ASettledCallThatAskedIsRestored(t *testing.T) {
	asked := toolCallFrame(t, "call-asked", nil)
	var call map[string]any
	if err := json.Unmarshal(asked[1].(json.RawMessage), &call); err != nil {
		t.Fatal(err)
	}
	call["status"] = "failed"
	asked[1] = mustJSON(t, call)
	ask := pair(marotte.ACPUpdateSessionInfo, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateSessionInfo),
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "pending_interaction", "replay": true,
			"pendingInteraction": map[string]any{
				"toolCallId": "call-asked", "interactionType": "tool_approval",
				"options": []any{map[string]any{"optionId": "accept", "name": "Allow", "kind": "allow_once"}},
			},
		}},
	}))
	answer := pair(marotte.ACPUpdateSessionInfo, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateSessionInfo),
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "interaction_resolved", "replay": true,
			"interactionResolved": map[string]any{"toolCallId": "call-asked", "outcome": "selected", "selectedOption": "accept"},
		}},
	}))

	turns := entryProject([][2]any{
		turnStartFrame(t),
		ask,
		answer,
		asked,
		toolUpdateFrame(t, "call-asked", "failed", nil),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var res marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &res)
	if res.Status != marotte.ToolFailed || res.Interaction == nil || res.Interaction.Choice != "allow_once" {
		t.Errorf("result = status %q interaction %+v, want failed with the allow_once answer", res.Status, res.Interaction)
	}
	if entryOfKind(t, turns[0], marotte.EntryKindToolCall).ID != "call-asked" {
		t.Errorf("the projection lost the asked call:\n%s", dumpTurns(turns))
	}
}

// A replayed failed edit's diff names a write that never happened, so the reloaded card draws none.
func TestEntryProjection_AFailedEditContributesNoDiff(t *testing.T) {
	update := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateToolUpdate),
		"toolCallId":    "call-1",
		"status":        "failed",
		"content":       []map[string]any{{"type": "diff", "path": "/w/a.go", "oldText": "package a\n", "newText": ""}},
		"_meta":         map[string]any{"kiro": map[string]any{"replay": true, "messageId": "call-1-result", "timestamp": "2026-09-15T12:00:07.000Z"}},
	}))
	turns := entryProject([][2]any{turnStartFrame(t), toolCallFrame(t, "call-1", nil), update, turnEndFrame(t, "end_turn")})
	var res marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &res)
	if len(res.Diffs) != 0 {
		t.Errorf("tool_result diffs = %+v, want none from a failed edit", res.Diffs)
	}
}

// A reloaded chat grades a replayed sub-agent result as the live fold did.
func TestEntryProjection_AReplayedDelegateStopGradesTheResult(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", map[string]any{"kind": "agent-subtask", "agentSubtaskId": "sub-1"}),
		toolUpdateFrame(t, "call-1", "completed", map[string]any{"stopReason": "max_turn_requests"}),
		turnEndFrame(t, "end_turn"),
	})
	var res marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &res)
	if res.Status != marotte.ToolFailed || res.DelegateStop != "max_turn_requests" {
		t.Errorf("tool_result status, delegate_stop = %q, %q; want failed, max_turn_requests", res.Status, res.DelegateStop)
	}
}

// A replayed job notice is the job's end, never a steer the merge would stamp dropped, and it names the card the
// replay moved; the moved card's turn seals it completed with its job, as the live closer does.
func TestJobNoticeIsNotASteer(t *testing.T) {
	frames := [][2]any{
		turnStartFrame(t),
		pair(marotte.ACPUpdateToolCall, jobCreate(t)),
		pair(marotte.ACPUpdateToolUpdate, jobMoved(t)),
		turnEndFrame(t, "end_turn"),
		pair(UserChunkKind, jobNotice(t, "completed")),
	}

	turns := chatProject(frames)

	var ended []marotte.Entry
	for i := range turns {
		for _, e := range turns[i].Entries {
			switch e.Kind {
			case marotte.EntryKindSteer:
				t.Errorf("the notice projected as a steer:\n%s", dumpTurns(turns))
			case marotte.EntryKindJobEnded:
				ended = append(ended, e)
			case marotte.EntryKindToolResult:
				var res marotte.EntryToolResult
				payloadOf(t, e, &res)
				if res.Status != marotte.ToolCompleted || res.Job == nil || res.Job.ID != jobID {
					t.Errorf("the moved card settled %+v, want completed with job 7", res)
				}
			default:
			}
		}
	}
	if len(ended) != 1 || ended[0].ID != marotte.JobEndedID(jobID) {
		t.Fatalf("job_ended entries = %d, want one with the job's id:\n%s", len(ended), dumpTurns(turns))
	}
	var got marotte.EntryJobEnded
	payloadOf(t, ended[0], &got)
	if got.ToolCallID != jobCallID || got.End.Status != marotte.BackgroundJobCompleted || got.End.DurationMs != jobDuration ||
		got.Description != `sleep 60 && echo "done"` {
		t.Errorf("job_ended = %+v, want completed card %s with the notice's description", got, jobCallID)
	}
}

// replayedRefusalFrames are the create and update kiro-cli 3.8.0's session/load replays for an invoke_sub_agent a
// PreToolUse hook refused, recorded over ACP: the create is already failed and stamps no subtask.
func replayedRefusalFrames(t *testing.T, output string) [][2]any {
	t.Helper()
	input := map[string]any{"name": "semantic_reviewer", "prompt": "Reply with the single word: pong"}
	return [][2]any{
		{marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
			"toolCallId": "toolu_refused", "title": "Invoke Agent", "kind": "other", "status": "failed",
			"rawInput": input,
			"_meta":    map[string]any{"kiro": map[string]any{"timestamp": "2026-12-03T00:52:50.220Z", "replay": true}},
		})},
		{marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
			"toolCallId": "toolu_refused", "status": "failed", "rawOutput": output,
			"_meta": map[string]any{"kiro": map[string]any{"timestamp": "2026-12-03T00:52:50.220Z", "replay": true}},
		})},
	}
}

// TestEntryProjection_FilesAHookRefusedCallAsTheLiveChatDoes pins that a replayed hook-refused call is filed as the
// live fold files its bare update: one ordinary call with no subtask and a failed result carrying the refusal.
func TestEntryProjection_FilesAHookRefusedCallAsTheLiveChatDoes(t *testing.T) {
	var live map[string]any
	if err := json.Unmarshal(refusedDelegateUpdate(t), &live); err != nil {
		t.Fatal(err)
	}
	turns := entryProject(replayedRefusalFrames(t, live["rawOutput"].(string)))
	var calls []marotte.Entry
	var results []marotte.EntryToolResult
	for i := range turns {
		for _, e := range turns[i].Entries {
			switch e.Kind {
			case marotte.EntryKindToolCall:
				calls = append(calls, e)
			case marotte.EntryKindToolResult:
				results = append(results, decodePayload[marotte.EntryToolResult](t, &e))
			default:
			}
		}
	}
	if len(calls) != 1 || len(results) != 1 {
		t.Fatalf("projected %d tool_call and %d tool_result entries, want 1 of each:\n%s", len(calls), len(results), dumpTurns(turns))
	}
	call := decodePayload[marotte.EntryToolCall](t, &calls[0])
	res := results[0]
	marotte.StampToolResult(&res, &call)

	tr, _, _, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, refusedDelegateUpdate(t), FrameAttribution{})
	var liveCall marotte.Entry
	var liveRes marotte.EntryToolResult
	for _, e := range *events {
		if p, ok := e.Payload.(marotte.EntryAppendedPayload); ok {
			switch p.Entry.Kind {
			case marotte.EntryKindToolCall:
				liveCall = p.Entry
			case marotte.EntryKindToolResult:
				liveRes = decodePayload[marotte.EntryToolResult](t, &p.Entry)
			default:
			}
		}
	}
	liveTool := decodePayload[marotte.EntryToolCall](t, &liveCall)

	if calls[0].ID != liveCall.ID || calls[0].Lane != liveCall.Lane {
		t.Errorf("tool_call id, lane = %q, %q; live %q, %q", calls[0].ID, calls[0].Lane, liveCall.ID, liveCall.Lane)
	}
	if call.AgentSubtaskID != "" || liveTool.AgentSubtaskID != "" {
		t.Errorf("tool_call subtask = %q, live %q; want none", call.AgentSubtaskID, liveTool.AgentSubtaskID)
	}
	if call.Title != "Invoke Agent" || string(call.Input) != `{"name":"semantic_reviewer","prompt":"Reply with the single word: pong"}` {
		t.Errorf("tool_call title %q input %s, want the replayed create's", call.Title, call.Input)
	}
	if res.Status != marotte.ToolFailed || res.HookRefusal == nil || liveRes.HookRefusal == nil ||
		*res.HookRefusal != *liveRes.HookRefusal {
		t.Errorf("tool_result status %q hook refusal %+v, want failed with the live refusal %+v", res.Status, res.HookRefusal, liveRes.HookRefusal)
	}
}

// TestEntryProjection_FilesARepeatedHookRefusalOnce pins that a hook refusal whose terminal update KAS repeats is
// filed once, as the live path files only a refusal not yet settled in the turn.
func TestEntryProjection_FilesARepeatedHookRefusalOnce(t *testing.T) {
	var live map[string]any
	if err := json.Unmarshal(refusedDelegateUpdate(t), &live); err != nil {
		t.Fatal(err)
	}
	frames := replayedRefusalFrames(t, live["rawOutput"].(string))
	turns := entryProject(append(frames, frames[1]))
	var calls, results int
	for i := range turns {
		for _, e := range turns[i].Entries {
			switch e.Kind {
			case marotte.EntryKindToolCall:
				calls++
			case marotte.EntryKindToolResult:
				results++
			default:
			}
		}
	}
	if calls != 1 || results != 1 {
		t.Fatalf("projected %d tool_call and %d tool_result entries for a repeated refusal, want 1 of each:\n%s", calls, results, dumpTurns(turns))
	}
}

// TestEntryProjection_DropsASettledCallNoHookRefused pins that a replayed create already settled, whose update no
// hook refused, still files nothing.
func TestEntryProjection_DropsASettledCallNoHookRefused(t *testing.T) {
	turns := entryProject(replayedRefusalFrames(t, "Sub-agent execution failed: Too many requests."))
	for i := range turns {
		for _, e := range turns[i].Entries {
			if e.Kind == marotte.EntryKindToolCall || e.Kind == marotte.EntryKindToolResult {
				t.Errorf("projected a %s entry for a settled call no hook refused", e.Kind)
			}
		}
	}
}

// toolEntriesOf is every turn's tool_call and tool_result entries, in order.
func toolEntriesOf(turns []ProjectedTurn) []marotte.Entry {
	var out []marotte.Entry
	for i := range turns {
		for _, e := range turns[i].Entries {
			if e.Kind == marotte.EntryKindToolCall || e.Kind == marotte.EntryKindToolResult {
				out = append(out, e)
			}
		}
	}
	return out
}

// refusalUpdate is a replayed failed update whose rawOutput is tool's intercept text; kiro merges into _meta.kiro.
func refusalUpdate(t *testing.T, id, tool string, kiro map[string]any) [2]any {
	t.Helper()
	meta := map[string]any{"replay": true}
	maps.Copy(meta, kiro)
	return pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": id, "status": "failed", "rawOutput": interceptOf(tool), "_meta": map[string]any{"kiro": meta},
	}))
}

// TestEntryProjection_FilesARepeatedRefusalOfAKnownCallOnce pins that a refusal of a call whose create the replay
// filed, in progress or restored for its ask, settles it once: a repeated terminal update files no second pair.
func TestEntryProjection_FilesARepeatedRefusalOfAKnownCallOnce(t *testing.T) {
	inProgress := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "in_progress",
		"_meta": map[string]any{"kiro": map[string]any{"replay": true}},
	}))
	asked := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "failed",
		"_meta": map[string]any{"kiro": map[string]any{"replay": true}},
	}))
	ask := pair(marotte.ACPUpdateSessionInfo, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateSessionInfo),
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "pending_interaction", "replay": true,
			"pendingInteraction": map[string]any{
				"toolCallId": "call-1", "interactionType": "tool_approval",
				"options": []any{map[string]any{"optionId": "accept", "name": "Allow", "kind": "allow_once"}},
			},
		}},
	}))
	refused := refusalUpdate(t, "call-1", "execute_bash", nil)
	cases := []struct {
		name   string
		frames [][2]any
	}{
		{name: "an in-progress create", frames: [][2]any{turnStartFrame(t), inProgress, refused, refused}},
		{name: "a create restored for its ask", frames: [][2]any{turnStartFrame(t), ask, asked, refused, refused}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			turns := entryProject(c.frames)
			got := toolEntriesOf(turns)
			if len(got) != 2 {
				t.Fatalf("projected %d tool entries, want the call and one result:\n%s", len(got), dumpTurns(turns))
			}
			if res := decodePayload[marotte.EntryToolResult](t, &got[1]); res.HookRefusal == nil || res.Output != interceptOf("execute_bash") {
				t.Errorf("tool_result refusal %+v output %q, want the refusal and its text", res.HookRefusal, res.Output)
			}
		})
	}
}

// TestEntryProjection_AReusedIDAfterAPromptIsItsOwnRefusal pins that a prompt KAS bracketed with no turn_start opens
// its turn before the update reads the call maps, so a refusal naming that turn's KAS id files there; one naming no
// turn belongs to the earlier turn holding the id final, a repeat that files nothing.
func TestEntryProjection_AReusedIDAfterAPromptIsItsOwnRefusal(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kiro  [2]map[string]any
		turn2 int
	}{
		{name: "the refusal names its turn", kiro: [2]map[string]any{{"turnId": "kas-1"}, {"turnId": "kas-2"}}, turn2: 2},
		{name: "the refusal names no turn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": "kas-1"}))
			turns := entryProject([][2]any{
				start,
				refusalUpdate(t, "toolu_wf", "run_workflow", tc.kiro[0]),
				replayUserRow{id: "u-2", ts: "2026-12-03T00:53:00.000Z", text: "again"}.frame(t),
				refusalUpdate(t, "toolu_wf", "run_workflow", tc.kiro[1]),
			})
			if len(turns) != 2 {
				t.Fatalf("turns = %d, want 2:\n%s", len(turns), dumpTurns(turns))
			}
			for i, want := range []int{2, tc.turn2} {
				got := toolEntriesOf(turns[i : i+1])
				if len(got) != want {
					t.Fatalf("turn %d projected %d tool entries, want %d:\n%s", i+1, len(got), want, dumpTurns(turns))
				}
				if want == 0 {
					continue
				}
				if call := decodePayload[marotte.EntryToolCall](t, &got[0]); call.Kind != marotte.ToolKindOther {
					t.Errorf("turn %d tool_call kind = %q, want the create default %q", i+1, call.Kind, marotte.ToolKindOther)
				}
			}
		})
	}
}

// TestEntryProjection_AHeldCreateOutlivesProgressAndMergesTheUpdate pins that a settled create is held through a
// progress update, so the refusal files its title and input, and that an update naming the issuer's lane places a
// create that named none.
func TestEntryProjection_AHeldCreateOutlivesProgressAndMergesTheUpdate(t *testing.T) {
	create := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "toolu_wf", "title": "Run Workflow", "status": "failed",
		"rawInput": map[string]any{"workflowPath": "agent://wf-coder"},
		"_meta":    map[string]any{"kiro": map[string]any{"replay": true}},
	}))
	progress := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": "toolu_wf", "status": "in_progress", "_meta": map[string]any{"kiro": map[string]any{"replay": true}},
	}))
	turns := entryProject([][2]any{
		turnStartFrame(t), create, progress, refusalUpdate(t, "toolu_wf", "run_workflow", map[string]any{"agentSubtaskId": "sub-9"}),
	})
	got := toolEntriesOf(turns)
	if len(got) != 2 {
		t.Fatalf("projected %d tool entries, want the refused call and its result:\n%s", len(got), dumpTurns(turns))
	}
	call := decodePayload[marotte.EntryToolCall](t, &got[0])
	if call.Title != "Run Workflow" || string(call.Input) != `{"workflowPath":"agent://wf-coder"}` {
		t.Errorf("tool_call title %q input %s, want the held create's", call.Title, call.Input)
	}
	if got[0].Lane != "sub-9" || got[1].Lane != "sub-9" {
		t.Errorf("lanes = %q, %q; want the update's issuer lane sub-9", got[0].Lane, got[1].Lane)
	}
}

// TestEntryProjection_ACallThatReachedATerminalIsNotRefused pins that a call any replayed frame showed reaching a
// terminal ran, so a later failed update quoting the intercept text files no hook refusal, as the live path rules.
func TestEntryProjection_ACallThatReachedATerminalIsNotRefused(t *testing.T) {
	meta := map[string]any{"kiro": map[string]any{"replay": true}}
	terminal := []map[string]any{{"type": "terminal", "terminalId": "term-1"}}
	running := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "in_progress", "_meta": meta,
	}))
	progress := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "status": "in_progress", "content": terminal, "_meta": meta,
	}))
	heldRan := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "failed", "content": terminal, "_meta": meta,
	}))
	refused := refusalUpdate(t, "call-1", "execute_bash", nil)
	cases := []struct {
		name      string
		frames    [][2]any
		wantCards int
	}{
		{name: "a terminal id on an earlier update", frames: [][2]any{turnStartFrame(t), running, progress, refused}, wantCards: 1},
		{name: "a terminal id on the held create", frames: [][2]any{turnStartFrame(t), heldRan, refused}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			turns := entryProject(c.frames)
			calls := 0
			for _, e := range toolEntriesOf(turns) {
				switch e.Kind {
				case marotte.EntryKindToolCall:
					calls++
				case marotte.EntryKindToolResult:
					if res := decodePayload[marotte.EntryToolResult](t, &e); res.HookRefusal != nil {
						t.Errorf("tool_result hook_refusal = %+v, want none for a call that ran", res.HookRefusal)
					}
				default:
				}
			}
			if calls != c.wantCards {
				t.Errorf("projected %d tool_call entries, want %d:\n%s", calls, c.wantCards, dumpTurns(turns))
			}
		})
	}
}

// replayedJobNotice is KAS's replayed notice for job j1, ended at endedAt: the end and its description, no output.
func replayedJobNotice(t *testing.T, endedAt string) [2]any {
	t.Helper()
	text := `[JOB NOTIFICATION]` + "\n\n" + `<notification id="notification-j1" jobId="j1" tool="execute_bash" kind="shell" ` +
		`status="completed" description="sleep 1">` + "\n</notification>"
	end := map[string]any{"status": "completed", "startedAt": "2026-09-15T12:00:02.000Z", "endedAt": endedAt}
	return pair(replayFrame(t, UserChunkKind, text, "", map[string]any{
		"source": "steer", "messageId": "notification-j1", "timestamp": endedAt,
		"notification": map[string]any{"kind": "system-notification", "status": "success", "jobId": "j1", "jobEnd": end},
	}))
}

// replayedJobResult is call c1's settled result naming job j1 with its end and output, as KAS rewrites it.
func replayedJobResult(t *testing.T, endedAt string) [2]any {
	t.Helper()
	return pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateToolUpdate), "toolCallId": "c1", "status": "completed",
		"rawOutput": "slept",
		"content":   []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "slept"}}},
		"_meta": map[string]any{"kiro": map[string]any{
			"replay": true, "messageId": "c1-result", "timestamp": "2026-09-15T12:00:03.000Z",
			"job": map[string]any{"id": "j1", "kind": "shell", "end": map[string]any{
				"status": "completed", "startedAt": "2026-09-15T12:00:02.000Z", "endedAt": endedAt,
			}},
		}},
	}))
}

// A job's one end row takes what each of its sources knows, whichever reached the replay first: the notice's
// description and the result's output and card.
func TestEntryProjection_AJobEndTakesBothSourcesInEitherOrder(t *testing.T) {
	const endedAt = "2026-09-15T12:00:05.000Z"
	closer := pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
		"turnEnd": map[string]any{"stopReason": "end_turn"}, "timestamp": "2026-09-15T12:00:10.000Z",
	}))
	for name, frames := range map[string][][2]any{
		"notice first": {
			turnStartFrame(t), toolCallFrame(t, "c1", nil), replayedJobNotice(t, endedAt),
			replayedJobResult(t, endedAt), closer,
		},
		"result first": {
			turnStartFrame(t), toolCallFrame(t, "c1", nil), replayedJobResult(t, endedAt), closer,
			turnStartFrame(t), replayedJobNotice(t, endedAt), closer,
		},
	} {
		t.Run(name, func(t *testing.T) {
			turns := chatProject(frames)
			var ends []marotte.Entry
			for _, turn := range turns {
				for _, e := range turn.Entries {
					if e.Kind == marotte.EntryKindJobEnded {
						ends = append(ends, e)
					}
				}
			}
			if len(ends) != 1 {
				t.Fatalf("want j1's one end row:\n%s", dumpTurns(turns))
			}
			var end marotte.EntryJobEnded
			payloadOf(t, ends[0], &end)
			if strings.TrimSpace(end.Output) != "slept" || end.ToolCallID != "c1" || end.Description != "sleep 1" ||
				end.End.Status != marotte.BackgroundJobCompleted || end.End.EndedAt != endedAt {
				t.Errorf("job_ended = %+v, want the result's output and card with the notice's description", end)
			}
		})
	}
}

// TestEntryProjection_ARefusalAfterTheTurnEndFilesNothing pins that a failed intercept update after turn_end files no
// second pair: it replaces the close's abort in place, and turn_close stays the turn's last entry.
func TestEntryProjection_ARefusalAfterTheTurnEndFilesNothing(t *testing.T) {
	running := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "in_progress",
		"_meta": map[string]any{"kiro": map[string]any{"replay": true}},
	}))
	turns := entryProject([][2]any{
		turnStartFrame(t), running, turnEndFrame(t, "end_turn"), refusalUpdate(t, "call-1", "execute_bash", nil),
	})
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	got := toolEntriesOf(turns)
	if len(got) != 2 || got[1].Kind != marotte.EntryKindToolResult {
		t.Fatalf("projected %d tool entries, want the call and its one result:\n%s", len(got), dumpTurns(turns))
	}
	res := decodePayload[marotte.EntryToolResult](t, &got[1])
	if res.Status != marotte.ToolFailed || res.Provisional || res.HookRefusal == nil ||
		!strings.Contains(res.Output, "destructive-guard: blocked [git-commit]") {
		t.Errorf("result = %+v, want the hook's refusal with its text, replacing the abort", res)
	}
	entries := turns[0].Entries
	if last := entries[len(entries)-1]; last.Kind != marotte.EntryKindTurnClose {
		t.Errorf("last entry is %s, want turn_close:\n%s", last.Kind, dumpTurns(turns))
	}
}

// TestEntryProjection_ACallAfterTheTurnEndSettlesInThatTurn pins that a frame after turn_end continues that turn: a
// create and its completed update filed after the close project completed with their output, not aborted.
func TestEntryProjection_ACallAfterTheTurnEndSettlesInThatTurn(t *testing.T) {
	completed := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "status": "completed", "rawOutput": "done",
		"_meta": map[string]any{"kiro": map[string]any{"replay": true}},
	}))
	turns := entryProject([][2]any{
		turnStartFrame(t), turnEndFrame(t, "end_turn"), toolCallFrame(t, "call-1", nil), completed,
	})
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	got := toolEntriesOf(turns)
	if len(got) != 2 || got[1].Kind != marotte.EntryKindToolResult {
		t.Fatalf("projected %d tool entries, want the call and its result:\n%s", len(got), dumpTurns(turns))
	}
	if res := decodePayload[marotte.EntryToolResult](t, &got[1]); res.Status != "completed" || res.Output != "done" {
		t.Errorf("tool_result status %q output %q, want completed with done", res.Status, res.Output)
	}
}

// TestEntryProjection_ACallThatRanBeforeTheTurnEndIsNotRefusedAfterIt pins that the close keeps a call that reached a
// terminal settled, so a failed intercept update after turn_end files no refusal for a call that ran.
func TestEntryProjection_ACallThatRanBeforeTheTurnEndIsNotRefusedAfterIt(t *testing.T) {
	meta := map[string]any{"kiro": map[string]any{"replay": true}}
	terminal := []map[string]any{{"type": "terminal", "terminalId": "term-1"}}
	progress := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "status": "in_progress", "content": terminal, "_meta": meta,
	}))
	heldRan := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "failed", "content": terminal, "_meta": meta,
	}))
	refused := refusalUpdate(t, "call-1", "execute_bash", nil)
	cases := []struct {
		name  string
		frame [2]any
	}{
		{name: "a create-less update with a terminal id", frame: progress},
		{name: "a held create with a terminal id", frame: heldRan},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			turns := entryProject([][2]any{turnStartFrame(t), c.frame, turnEndFrame(t, "end_turn"), refused})
			if got := toolEntriesOf(turns); len(got) != 0 {
				t.Errorf("projected %d tool entries, want none:\n%s", len(got), dumpTurns(turns))
			}
		})
	}
}

// TestEntryProjection_AnUnannouncedRefusalAfterTheTurnEndFilesOnePair pins that a hook refusal whose failed update is
// the call's only frame, landing after turn_end, files one card and result, as the live step path does after a close.
func TestEntryProjection_AnUnannouncedRefusalAfterTheTurnEndFilesOnePair(t *testing.T) {
	refused := refusalUpdate(t, "call-1", "execute_bash", nil)
	turns := entryProject([][2]any{turnStartFrame(t), turnEndFrame(t, "end_turn"), refused, refused})
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	got := toolEntriesOf(turns)
	if len(got) != 2 || got[0].Kind != marotte.EntryKindToolCall || got[1].Kind != marotte.EntryKindToolResult {
		t.Fatalf("projected %d tool entries, want one call and its result:\n%s", len(got), dumpTurns(turns))
	}
	if res := decodePayload[marotte.EntryToolResult](t, &got[1]); res.HookRefusal == nil {
		t.Errorf("tool_result hook_refusal = nil, want the refusal")
	}
}

// TestEntryProjection_ACompletionAfterTheTurnEndReplacesTheAbort pins that the close's abort of a call announced before
// turn_end is provisional: the call's completion after turn_end replaces it in place, and a refusal after that files
// nothing.
func TestEntryProjection_ACompletionAfterTheTurnEndReplacesTheAbort(t *testing.T) {
	meta := map[string]any{"kiro": map[string]any{"replay": true}}
	running := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "in_progress", "_meta": meta,
	}))
	completed := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "status": "completed", "rawOutput": "done", "_meta": meta,
	}))
	turns := entryProject([][2]any{
		turnStartFrame(t), running, turnEndFrame(t, "end_turn"), completed, refusalUpdate(t, "call-1", "execute_bash", nil),
	})
	got := toolEntriesOf(turns)
	if len(got) != 2 || got[1].Kind != marotte.EntryKindToolResult {
		t.Fatalf("projected %d tool entries, want the call and one result:\n%s", len(got), dumpTurns(turns))
	}
	res := decodePayload[marotte.EntryToolResult](t, &got[1])
	if res.Status != marotte.ToolCompleted || res.Output != "done" || res.Provisional || res.HookRefusal != nil {
		t.Errorf("tool_result = %+v, want the completion", res)
	}
	entries := turns[0].Entries
	if last := entries[len(entries)-1]; last.Kind != marotte.EntryKindTurnClose {
		t.Errorf("last entry is %s, want turn_close:\n%s", last.Kind, dumpTurns(turns))
	}
}

// TestEntryProjection_AReusedIDsFrameFilesInItsOwnTurn pins a reused call id's terminal frames: one naming its KAS
// turn settles that turn's card; one naming none belongs to the newest turn holding the id, a repeat of its final
// result filing nothing, so the older card keeps its close's abort rather than another turn's output.
func TestEntryProjection_AReusedIDsFrameFilesInItsOwnTurn(t *testing.T) {
	const aborted = "aborted"
	for _, tc := range []struct {
		name   string
		turnID bool
		// order lists the completions after turn 2's create, each as its output and the turn it ran in.
		order []struct {
			out  string
			turn int
		}
		want [2]string
	}{
		{name: "repeat after the newer final, live", order: repeatAfterFinal, want: [2]string{aborted, "two"}},
		{name: "older completion while the newer call runs, live", order: olderWhileOpen, want: [2]string{aborted, "one-done"}},
		{name: "repeat after the newer final, replay", turnID: true, order: repeatAfterFinal, want: [2]string{"one-done", "two"}},
		{name: "older completion while the newer call runs, replay", turnID: true, order: olderWhileOpen, want: [2]string{"one-done", "two"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := func(turn int) map[string]any {
				kiro := map[string]any{"replay": true}
				if tc.turnID {
					kiro["turnId"] = fmt.Sprintf("kas-%d", turn)
				}
				return map[string]any{"kiro": kiro}
			}
			start := func(turn int) [2]any {
				extra := map[string]any{"turnStart": true}
				maps.Copy(extra, meta(turn)["kiro"].(map[string]any))
				return pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", extra))
			}
			running := func(turn int) [2]any {
				return pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
					"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "in_progress", "_meta": meta(turn),
				}))
			}
			frames := [][2]any{start(1), running(1), turnEndFrame(t, "end_turn"), start(2), running(2)}
			for _, c := range tc.order {
				frames = append(frames, pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
					"toolCallId": "call-1", "status": "completed", "rawOutput": c.out, "_meta": meta(c.turn),
				})))
			}
			turns := entryProject(frames)
			if len(turns) != 2 {
				t.Fatalf("turns = %d, want 2:\n%s", len(turns), dumpTurns(turns))
			}
			for i, want := range tc.want {
				got := toolEntriesOf(turns[i : i+1])
				if len(got) != 2 || got[1].Kind != marotte.EntryKindToolResult {
					t.Fatalf("turn %d projected %d tool entries, want the call and one result:\n%s", i+1, len(got), dumpTurns(turns))
				}
				res := decodePayload[marotte.EntryToolResult](t, &got[1])
				if want == aborted {
					if res.Status != marotte.ToolAborted || !res.Provisional {
						t.Errorf("turn %d tool_result = %+v, want the close's abort", i+1, res)
					}
				} else if res.Status != marotte.ToolCompleted || res.Output != want {
					t.Errorf("turn %d tool_result = %+v, want completed %q", i+1, res, want)
				}
			}
		})
	}
}

// TestEntryProjection_AnotherToolsRefusalLeavesAnAbortedCall pins that a replayed intercept naming no turn, for a call
// id only a closed turn holds aborted, refusing another tool than its create, leaves that abort and files nothing.
func TestEntryProjection_AnotherToolsRefusalLeavesAnAbortedCall(t *testing.T) {
	start := func() [2]any {
		return pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true}))
	}
	turns := entryProject([][2]any{
		start(),
		pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
			"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "in_progress",
			"_meta": map[string]any{"kiro": map[string]any{"replay": true}},
		})),
		turnEndFrame(t, "end_turn"), start(),
		refusalUpdate(t, "call-1", "execute", nil),
	})
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want 2:\n%s", len(turns), dumpTurns(turns))
	}
	got := toolEntriesOf(turns[:1])
	if len(got) != 2 {
		t.Fatalf("turn 1 projected %d tool entries, want the call and its abort:\n%s", len(got), dumpTurns(turns))
	}
	if res := decodePayload[marotte.EntryToolResult](t, &got[1]); res.Status != marotte.ToolAborted {
		t.Errorf("turn 1 tool_result = %+v, want the close's abort", res)
	}
	if got := toolEntriesOf(turns[1:]); len(got) != 0 {
		t.Errorf("turn 2 projected %d tool entries, want none:\n%s", len(got), dumpTurns(turns))
	}
}

// repeatAfterFinal is turn 2 completing its reuse, KAS repeating that frame, then turn 1's own late completion.
var repeatAfterFinal = []struct {
	out  string
	turn int
}{{"two", 2}, {"two", 2}, {"one-done", 1}}

// olderWhileOpen is turn 1's late completion while turn 2's reuse runs, then turn 2's completion.
var olderWhileOpen = []struct {
	out  string
	turn int
}{{"one-done", 1}, {"two", 2}}

// TestEntryProjection_ADuplicateCreateReopensNoFinalCall pins that a create repeated after the call completed files no
// second card and the close aborts nothing; and that terminal progress before turn_end keeps a later failed intercept
// from refusing a call re-announced after it.
func TestEntryProjection_ADuplicateCreateReopensNoFinalCall(t *testing.T) {
	meta := map[string]any{"kiro": map[string]any{"replay": true}}
	running := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "in_progress", "_meta": meta,
	}))
	completed := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "status": "completed", "rawOutput": "done", "_meta": meta,
	}))
	progress := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "status": "in_progress", "_meta": meta,
		"content": []map[string]any{{"type": "terminal", "terminalId": "term-1"}},
	}))
	t.Run("a completed call", func(t *testing.T) {
		turns := entryProject([][2]any{turnStartFrame(t), running, completed, running, turnEndFrame(t, "end_turn")})
		got := toolEntriesOf(turns)
		if len(got) != 2 {
			t.Fatalf("projected %d tool entries, want the call and its completion:\n%s", len(got), dumpTurns(turns))
		}
		if res := decodePayload[marotte.EntryToolResult](t, &got[1]); res.Status != marotte.ToolCompleted {
			t.Errorf("tool_result status = %q, want completed", res.Status)
		}
	})
	t.Run("a call that ran", func(t *testing.T) {
		turns := entryProject([][2]any{
			turnStartFrame(t), progress, turnEndFrame(t, "end_turn"), running, refusalUpdate(t, "call-1", "execute_bash", nil),
		})
		for _, e := range toolEntriesOf(turns) {
			if e.Kind == marotte.EntryKindToolResult {
				if res := decodePayload[marotte.EntryToolResult](t, &e); res.HookRefusal != nil {
					t.Errorf("tool_result hook_refusal = %+v, want none for a call that ran:\n%s", res.HookRefusal, dumpTurns(turns))
				}
			}
		}
	})
}

// TestEntryProjection_APromptWithNoTurnStartReadsItsOwnAsks pins that a create after a prompt KAS bracketed with no
// turn_start is read against its own turn: an earlier turn's ask for a reused id restores no card.
func TestEntryProjection_APromptWithNoTurnStartReadsItsOwnAsks(t *testing.T) {
	meta := map[string]any{"kiro": map[string]any{"replay": true}}
	settled := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "title": "Run Command", "kind": "execute", "status": "completed", "_meta": meta,
	}))
	ask := pair(marotte.ACPUpdateSessionInfo, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateSessionInfo),
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "pending_interaction", "replay": true,
			"pendingInteraction": map[string]any{"toolCallId": "call-1", "interactionType": "tool_approval"},
		}},
	}))
	turns := entryProject([][2]any{
		turnStartFrame(t), ask, settled,
		replayUserRow{id: "u-2", ts: "2026-12-03T00:53:00.000Z", text: "again"}.frame(t),
		settled,
	})
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want 2:\n%s", len(turns), dumpTurns(turns))
	}
	if got := toolEntriesOf(turns[1:]); len(got) != 0 {
		t.Errorf("turn 2 projected %d tool entries, want none for a settled create it never asked about:\n%s", len(got), dumpTurns(turns))
	}
}

// TestEntryProjection_AnIDThatIsOnlyTheInvocationSuffixFilesNothing pins that a replayed id empty once the invocation
// suffix is trimmed files no card or result.
func TestEntryProjection_AnIDThatIsOnlyTheInvocationSuffixFilesNothing(t *testing.T) {
	meta := map[string]any{"kiro": map[string]any{"replay": true}}
	turns := entryProject([][2]any{
		turnStartFrame(t),
		pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
			"toolCallId": replayInvocationSuffix, "title": "Run Command", "kind": "execute", "status": "in_progress", "_meta": meta,
		})),
		pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
			"toolCallId": replayInvocationSuffix, "status": "completed", "_meta": meta,
		})),
		turnEndFrame(t, "end_turn"),
	})
	if got := toolEntriesOf(turns); len(got) != 0 {
		t.Errorf("projected %d tool entries, want none:\n%s", len(got), dumpTurns(turns))
	}
}

// jobResultAfter is call-1's terminal result naming job j1 with its end at endedAt and output out, replayed after its
// turn's turn_end; kiro merges into _meta.kiro.
func jobResultAfter(t *testing.T, status, endedAt, out string, kiro map[string]any) [2]any {
	t.Helper()
	meta := map[string]any{
		"replay": true, "messageId": "call-1-result", "timestamp": "2026-09-15T12:00:07.000Z",
		"job": map[string]any{"id": "j1", "kind": "shell", "end": map[string]any{
			"status": "completed", "startedAt": "2026-09-15T12:00:02.000Z", "endedAt": endedAt,
		}},
	}
	maps.Copy(meta, kiro)
	return pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"toolCallId": "call-1", "status": status, "rawOutput": out, "_meta": map[string]any{"kiro": meta},
	}))
}

// datedTurnEnd is a turn_end at 12:00:10, so a job end is inside or after its turn.
func datedTurnEnd(t *testing.T) [2]any {
	t.Helper()
	return pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
		"turnEnd": map[string]any{"stopReason": "end_turn"}, "timestamp": "2026-09-15T12:00:10.000Z",
	}))
}

// jobEndsOf is every job_ended entry of turns.
func jobEndsOf(turns []ProjectedTurn) []marotte.Entry {
	var ends []marotte.Entry
	for i := range turns {
		for _, e := range turns[i].Entries {
			if e.Kind == marotte.EntryKindJobEnded {
				ends = append(ends, e)
			}
		}
	}
	return ends
}

// A call the close sealed into its running job keeps that result when its job's end replays after the turn_end, in
// the same turn or under the next bracket, and the end files once as the job's row with the result's output.
func TestEntryProjection_AJobEndReplayedAfterTheCloseFilesItsRow(t *testing.T) {
	const endedAt = "2026-09-15T12:05:00.000Z"
	start := func(kas string) [2]any {
		return pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": kas}))
	}
	moved := toolUpdateFrame(t, "call-1", "in_progress", map[string]any{"job": map[string]any{"id": "j1", "kind": "shell"}})
	for name, tail := range map[string][][2]any{
		"same turn":    {jobResultAfter(t, "completed", endedAt, "slept", nil)},
		"next turn":    {start("kas-2"), jobResultAfter(t, "completed", endedAt, "slept", map[string]any{"turnId": "kas-1"})},
		"after notice": {start("kas-2"), replayedJobNotice(t, endedAt), jobResultAfter(t, "completed", endedAt, "slept", map[string]any{"turnId": "kas-1"})},
	} {
		t.Run(name, func(t *testing.T) {
			frames := append([][2]any{start("kas-1"), toolCallFrame(t, "call-1", nil), moved, datedTurnEnd(t)}, tail...)
			turns := chatProject(frames)
			var res marotte.EntryToolResult
			payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &res)
			if res.Status != marotte.ToolCompleted || res.Output != "" || res.Job == nil || res.Job.ID != "j1" || res.Job.End != nil {
				t.Errorf("result = %+v (job %+v), want the close's completed result with j1 running", res, res.Job)
			}
			ends := jobEndsOf(turns)
			if len(ends) != 1 {
				t.Fatalf("job_ended entries = %d, want one:\n%s", len(ends), dumpTurns(turns))
			}
			end := decodePayload[marotte.EntryJobEnded](t, &ends[0])
			if strings.TrimSpace(end.Output) != "slept" || end.ToolCallID != "call-1" || end.End.EndedAt != endedAt {
				t.Errorf("job_ended = %+v, want j1's end with the result's output", end)
			}
		})
	}
}

// A result replayed after turn_end over the close's provisional abort gets the close's job seal: an end inside the
// turn keeps the result and files its row right after it, one after the turn leaves the result completed with its job
// running and files the row after turn_close, or in the next turn once that opened. The result takes its own frame's
// time.
func TestEntryProjection_AResultAfterTheCloseIsSealedForItsJob(t *testing.T) {
	start := func(kas string) [2]any {
		return pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": kas}))
	}
	for _, c := range []struct {
		name, endedAt, status, output string
		after                         marotte.EntryKind
	}{
		{"ended inside the turn", "2026-09-15T12:00:05.000Z", "failed", "cancelled", marotte.EntryKindToolResult},
		{"ended after the turn", "2026-09-15T12:05:00.000Z", "completed", "", marotte.EntryKindTurnClose},
	} {
		for _, next := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, next bracket %v", c.name, next), func(t *testing.T) {
				frames := [][2]any{start("kas-1"), toolCallFrame(t, "call-1", nil), datedTurnEnd(t)}
				if next {
					frames = append(frames, start("kas-2"))
				}
				turns := chatProject(append(frames, jobResultAfter(t, "failed", c.endedAt, "cancelled", map[string]any{"turnId": "kas-1"})))
				if want := map[bool]int{false: 1, true: 2}[next]; len(turns) != want {
					t.Fatalf("turns = %d, want %d:\n%s", len(turns), want, dumpTurns(turns))
				}
				result := entryOfKind(t, turns[0], marotte.EntryKindToolResult)
				res := decodePayload[marotte.EntryToolResult](t, &result)
				if string(res.Status) != c.status || res.Output != c.output || (c.after == marotte.EntryKindTurnClose && (res.Job == nil || res.Job.End != nil)) {
					t.Errorf("result = %+v (job %+v), want %s %q, a running job's with no end on it", res, res.Job, c.status, c.output)
				}
				if result.Ts != replayTS("2026-09-15T12:00:07.000Z") {
					t.Errorf("result ts = %d, want its frame's", result.Ts)
				}
				// An end after its turn is held and files in the newest turn, after its content (fileHeldEnds).
				kinds, after := kindsOf(turns[0]), c.after
				if next && after == marotte.EntryKindTurnClose {
					kinds, after = kindsOf(turns[1]), marotte.EntryKindTurnOpen
				}
				at := slices.Index(kinds, after)
				ends := jobEndsOf(turns)
				if len(ends) != 1 || at < 0 || at+1 >= len(kinds) || kinds[at+1] != marotte.EntryKindJobEnded {
					t.Fatalf("entries = %v, want the job's one end right after its %s:\n%s", kinds, after, dumpTurns(turns))
				}
				if end := decodePayload[marotte.EntryJobEnded](t, &ends[0]); end.Output != "cancelled" || end.ToolCallID != "call-1" ||
					end.End.EndedAt != c.endedAt {
					t.Errorf("job_ended = %+v, want j1's end with the result's output", end)
				}
			})
		}
	}
}

// A hook-refused create replayed ahead of its turn's turn_start is filed in the turn its KAS id names, as an ordinary
// call there is, never after the previous turn's close.
func TestEntryProjection_ARefusalAheadOfItsBracketFilesInItsTurn(t *testing.T) {
	start := func(kas string) [2]any {
		return pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": kas}))
	}
	kasB := map[string]any{"turnId": "kas-b"}
	create := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"toolCallId": "toolu_wf", "title": "Run Workflow", "kind": "other", "status": "failed",
		"_meta": map[string]any{"kiro": map[string]any{"replay": true, "turnId": "kas-b"}},
	}))
	turns := entryProject([][2]any{
		start("kas-a"), agentChunkFrame(t, "first"), turnEndFrame(t, "end_turn"),
		create, refusalUpdate(t, "toolu_wf", "run_workflow", kasB),
		start("kas-b"), agentChunkFrame(t, "second"), turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want 2:\n%s", len(turns), dumpTurns(turns))
	}
	if n := len(toolEntriesOf(turns[:1])); n != 0 {
		t.Errorf("turn kas-a holds %d tool entries, want none:\n%s", n, dumpTurns(turns))
	}
	if n := len(toolEntriesOf(turns[1:])); n != 2 {
		t.Errorf("turn kas-b holds %d tool entries, want the refused call and its result:\n%s", n, dumpTurns(turns))
	}
}

// A bracket that named no KAS turn keeps none when a tool frame names one, as a content frame leaves it (ensureFrameTurn).
func TestEntryProjection_AnUnnamedBracketTakesNoIDFromAToolFrame(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t), toolCallFrame(t, "call-1", nil),
		toolUpdateFrame(t, "call-1", "completed", map[string]any{"turnId": "kas-x"}), turnEndFrame(t, "end_turn"),
	})
	open := decodePayload[marotte.EntryTurnOpen](t, &turns[0].Entries[0])
	if len(turns) != 1 || open.KASTurnID != "" {
		t.Errorf("turns = %d, turn_open kas id %q, want one turn with none:\n%s", len(turns), open.KASTurnID, dumpTurns(turns))
	}
}

// A prompt KAS bracketed with no turn_start takes the KAS id its first tool frame names, so that id's late turn_start
// is adopted as its bracket and opens no second turn.
func TestEntryProjection_AnUnnamedTurnTakesItsToolFramesID(t *testing.T) {
	for name, frame := range map[string][2]any{
		"create": toolCallFrame(t, "call-1", map[string]any{"turnId": "kas-x"}),
		"update": toolUpdateFrame(t, "call-1", "completed", map[string]any{"turnId": "kas-x"}),
	} {
		t.Run(name, func(t *testing.T) {
			turns := entryProject([][2]any{
				replayUserRow{id: "u-1", ts: "2026-09-15T12:00:00.000Z", text: "go"}.frame(t),
				frame,
				pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_start", map[string]any{"turnStart": true, "turnId": "kas-x"})),
				agentChunkFrame(t, "done"), turnEndFrame(t, "end_turn"),
			})
			if len(turns) != 1 {
				t.Fatalf("turns = %d, want 1:\n%s", len(turns), dumpTurns(turns))
			}
			if open := decodePayload[marotte.EntryTurnOpen](t, &turns[0].Entries[0]); open.KASTurnID != "kas-x" {
				t.Errorf("turn_open kas id = %q, want kas-x", open.KASTurnID)
			}
		})
	}
}

func TestEntryProjection_AReplayedCodeIndexReachesTheResult(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		toolCallFrame(t, "call-1", nil),
		toolUpdateFrame(t, "call-1", "completed", map[string]any{
			"toolId": "code_index_explore",
			"codeIndex": map[string]any{"outcome": "building", "folders": []any{map[string]any{
				"workspaceRoot": "/workspace/app", "outcome": "building",
				"build": map[string]any{"buildId": "b1", "state": "queued"},
			}}},
		}),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var payload marotte.EntryToolResult
	payloadOf(t, entryOfKind(t, turns[0], marotte.EntryKindToolResult), &payload)
	if c := payload.CodeIndex; c == nil || c.Outcome != "building" || len(c.Folders) != 1 ||
		c.Folders[0].Build == nil || c.Folders[0].Build.State != "queued" {
		t.Errorf("tool_result code_index = %+v, want one queued folder", c)
	}
}

// A replayed plugin handler's card reads its plugin and trigger from the id, with no live operation observed.
func TestEntryProjection_AReplayedPluginHandlerNamesItsPluginAndTrigger(t *testing.T) {
	turns := entryProject([][2]any{
		turnStartFrame(t),
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "hook_update", map[string]any{"hook": map[string]any{
			"hookId": "lint#SessionStart-1", "operationId": "op-1", "name": "lint#SessionStart-1", "status": "completed", "actionType": "runCommand",
		}})),
		turnEndFrame(t, "end_turn"),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var calls []marotte.EntryToolCall
	for _, e := range turns[0].Entries {
		if e.Kind == marotte.EntryKindToolCall {
			var call marotte.EntryToolCall
			payloadOf(t, e, &call)
			calls = append(calls, call)
		}
	}
	if len(calls) != 1 || calls[0].HookPlugin != "lint" || calls[0].HookTrigger != "SessionStart" ||
		calls[0].Title != "Hook fired: lint plugin, SessionStart handler 1" {
		t.Errorf("replayed cards = %+v, want lint's SessionStart handler 1", calls)
	}
}
