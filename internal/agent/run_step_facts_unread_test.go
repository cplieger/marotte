package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/workflow"
)

// A run read whose log could not be read answers 503, never a 200 whose empty step_starts and step_ends replace the
// facts a client already holds.
func TestHandleRun_AnUnreadRunLogIsUnavailableNotEmptyStepFacts(t *testing.T) {
	t.Parallel()
	h, _ := hostedLeasedRun(t, repeatInspect(t, 1))
	h.runs.log = newRunLog(testsupport.ChatDB(t, t.TempDir()))
	startStepTurn(t, h, workflow.PathKey([]string{"wf_1", "lane", "iter-0", "build"}))
	_, body := getRun(t, h, "wf_1")
	var first struct {
		StepStarts map[string]json.RawMessage `json:"step_starts"`
	}
	if err := json.Unmarshal([]byte(body), &first); err != nil || len(first.StepStarts) == 0 {
		t.Fatalf("first read step_starts = %v (%v), want the started step: %.300s", first.StepStarts, err, body)
	}

	unreadableRunLog(t, h)
	for _, query := range []string{"", "?view=glance"} {
		req := httptest.NewRequest(http.MethodGet, "/api/runs/wf_1"+query, nil)
		req.SetPathValue("id", "wf_1")
		rec := httptest.NewRecorder()
		h.runRoutes.handleRun(rec, req)
		if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), `"step_starts"`) {
			t.Errorf("GET %q with an unreadable run log = %d %.300s, want 503 carrying no step facts (step_starts %s)",
				query, rec.Code, rec.Body.String(), stepStartsOf(rec.Body.Bytes()))
		}
		if rec.Code == http.StatusServiceUnavailable && rec.Header().Get("Retry-After") == "" {
			t.Errorf("GET %q: 503 without Retry-After", query)
		}
	}
}

func stepStartsOf(body []byte) string {
	var x struct {
		StepStarts json.RawMessage `json:"step_starts"`
	}
	_ = json.Unmarshal(body, &x)
	return string(x.StepStarts)
}
