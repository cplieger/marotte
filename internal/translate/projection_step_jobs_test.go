package translate

import (
	"encoding/json"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/workflow"
)

// A step's settled call whose job ended files no job_ended row live (jobEndOfCall and HandleSystemNotice are the chat's),
// so the step's replay fallback files none either, whether the result or the notice states the end.
func TestStepJobEnd_TheReplayFallbackFilesWhatTheRunLogFiles(t *testing.T) {
	const endedAt = "2026-09-15T12:00:05.000Z"
	call := toolCallFrame(t, "c1", nil)
	result := replayedJobResult(t, endedAt)
	notice := replayedJobNotice(t, endedAt)

	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	path := []string{"wf_1", "build"}
	attr := FrameAttribution{Step: true, RunID: "wf_1", SessionID: "sess_step", NodePath: workflow.PathKey(path)}
	deps.RunNodeStart(t.Context(), &RunStep{RunID: attr.RunID, NodePath: attr.NodePath}, "c1")
	tr.HandleToolCall(t.Context(), "c1", call[1].(json.RawMessage), attr)
	tr.HandleToolCallUpdate(t.Context(), "c1", result[1].(json.RawMessage), attr)
	tr.HandleSystemNotice(t.Context(), "c1", notice[1].(json.RawMessage), attr)
	live := deps.runEntries(attr.RunID, attr.NodePath)

	turns := entryProject([][2]any{
		turnStartFrame(t), call, result, notice,
		pair(replayFrame(t, marotte.ACPUpdateSessionInfo, "", "turn_end", map[string]any{
			"turnEnd": map[string]any{"stopReason": "end_turn"}, "timestamp": "2026-09-15T12:00:10.000Z",
		})),
	})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	for name, entries := range map[string][]marotte.Entry{"run log": live, "replay": turns[0].Entries} {
		var res *marotte.EntryToolResult
		for i := range entries {
			switch entries[i].Kind {
			case marotte.EntryKindJobEnded:
				t.Errorf("%s filed a job_ended row %s for a step's job", name, entries[i].Payload)
			case marotte.EntryKindToolResult:
				r := decodePayload[marotte.EntryToolResult](t, &entries[i])
				res = &r
			default:
			}
		}
		if res == nil || res.Job == nil || res.Job.End == nil || res.Job.End.EndedAt != endedAt {
			t.Errorf("%s result = %+v, want c1's result carrying j1's end", name, res)
		}
	}
}
