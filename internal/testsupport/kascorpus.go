package testsupport

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// KASJobUpdate is a recorded _kiro/job/update's params.
type KASJobUpdate struct {
	SessionID string `json:"sessionId"`
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	EndedAt   string `json:"endedAt"`
}

// KASJobUpdates is the inbound job updates of kind in KAS capture name (internal/translate/testdata/kas), in pipe
// order, read from the capture so a re-capture moves them with it. It fails t when the capture holds none.
func KASJobUpdates(t testing.TB, name, kind string) []KASJobUpdate {
	t.Helper()
	path := filepath.Join(RepoRoot(t), "internal", "translate", "testdata", "kas", name+".jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("KASJobUpdates: %v", err)
	}
	var out []KASJobUpdate
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		var l struct {
			Dir   string `json:"dir"`
			Frame struct {
				Method string       `json:"method"`
				Params KASJobUpdate `json:"params"`
			} `json:"frame"`
		}
		if json.Unmarshal(line, &l) == nil && l.Dir == "in" && l.Frame.Method == "_kiro/job/update" && l.Frame.Params.Kind == kind {
			out = append(out, l.Frame.Params)
		}
	}
	if len(out) == 0 {
		t.Fatalf("KASJobUpdates: %s holds no %s job update", path, kind)
	}
	return out
}
