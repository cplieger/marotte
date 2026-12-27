package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// compactionSelectMsg is a _kiro/compaction/select KAS would send: one old 40,000-token tool result and three newer
// ones, at 100,000 of an 80,000 ceiling, which the policy trims in place.
func compactionSelectMsg(t *testing.T, id int64) *marotte.RPCResponse {
	t.Helper()
	tool := func(id string, result int) map[string]any {
		return map[string]any{"id": id, "kind": "tool", "tool": "read_file", "input": "{}",
			"head": strings.Repeat("a", 1000), "tokens": result + 10, "resultTokens": result}
	}
	return &marotte.RPCResponse{ID: &id, Method: methodKiroCompactionSelect, Params: mustJSON(t, map[string]any{
		"sessionId": "sess_1", "compactionId": "cmp_1", "trigger": "auto",
		"budget": map[string]int{"currentTokens": 100_000, "ceilingTokens": 80_000, "summaryMaxTokens": 5_000},
		"goal":   []string{}, "pinned": []string{},
		"items": []any{tool("t1", 40_000), tool("k1", 5_000), tool("k2", 5_000), tool("k3", 5_000)},
	})}
}

// assertTrimAnswer checks an answer is the in-place select of t1, not a refusal.
func assertTrimAnswer(t *testing.T, result any, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("compaction select answered error %v, want a select", err)
	}
	raw, mErr := json.Marshal(result)
	if mErr != nil {
		t.Fatal(mErr)
	}
	var got struct {
		KasSummary *bool  `json:"kasSummary"`
		Mode       string `json:"mode"`
		Decisions  []struct {
			ID     string `json:"id"`
			Action string `json:"action"`
		} `json:"decisions"`
	}
	if uErr := json.Unmarshal(raw, &got); uErr != nil {
		t.Fatal(uErr)
	}
	if got.Mode != "select" || got.KasSummary == nil || *got.KasSummary || len(got.Decisions) != 1 ||
		got.Decisions[0].ID != "t1" || got.Decisions[0].Action != "truncate" {
		t.Errorf("answer = %s, want an in-place select truncating t1", raw)
	}
}

func TestChatLaneAnswersCompactionSelect(t *testing.T) {
	t.Parallel()
	origin := newRecordingTermBridge()
	h := hubWithBridge(t, t.TempDir(), origin)

	h.translateACPEvent("c1", origin, compactionSelectMsg(t, 7))

	r := origin.awaitResponseTo(t, 7)
	assertTrimAnswer(t, r.result, r.err)
}

func TestRunHostAnswersCompactionSelect(t *testing.T) {
	t.Parallel()
	origin := newRecordingTermBridge()
	h := hubWithBridge(t, t.TempDir(), origin)
	host := marotte.RunHostChatID("wf_1")
	h.insertBridgeNow(host, testBridge(origin, bridgeReady))

	h.translateACPEvent(host, origin, compactionSelectMsg(t, 7))

	r := origin.awaitResponseTo(t, 7)
	assertTrimAnswer(t, r.result, r.err)
}

func TestEngineLaneAnswersCompactionSelect(t *testing.T) {
	t.Parallel()
	h, src := declRuntime(t, &declBackend{callback: "_test/auth/token"})
	before := len(src.lane.answeredIDs())

	h.engineFrame(src.current(), compactionSelectMsg(t, 9))

	awaitAnswers(t, src, before, 9)
	r, _ := src.lane.responseTo(9)
	assertTrimAnswer(t, r.result, r.err)
}
