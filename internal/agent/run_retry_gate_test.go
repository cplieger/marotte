package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// stepTree is an inspect reply for a run of status whose root is still running over a step left at stepStatus and a
// pending one: with stepStatus running, the tree runLoop's catch leaves when a throw outside every step fails the run.
func stepTree(t *testing.T, status marotte.RunStatus, stepStatus, parent string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"workflowId": "wf_1",
		"state": map[string]any{
			"workflowId": "wf_1", "status": status, "parentSessionId": parent, "workflowName": "publish",
			"root": map[string]any{
				"nodeId": "wf_1", "type": "sequence", "status": "running", "children": []any{
					map[string]any{"nodeId": "build", "type": stepNodeType, "status": stepStatus, "sessionId": "sess_build"},
					map[string]any{"nodeId": "verify", "type": stepNodeType, "status": "pending"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Setup: marshalling the inspect reply: %s", err)
	}
	return raw
}

// A retry of a run with no failed or stopped step is refused by the gate with the affordance's sentence, before the
// verb and before any of the retry's own work: no lease, no hand-back of a rule's hold.
func TestRetry_RefusedAtTheGateWhenNoStepFailed(t *testing.T) {
	t.Parallel()
	for _, status := range []marotte.RunStatus{marotte.RunStatusFailed, marotte.RunStatusAborted} {
		t.Run(string(status), func(t *testing.T) {
			h, br := seedChatParentedRun(t, true, "build")
			fc := &fakeConfirmer{retried: true}
			h.runs.mu.Lock()
			h.runs.confirmer = fc
			h.runs.mu.Unlock()
			br.setCallResult(methodKiroWorkflowInspect, stepTree(t, status, "running", "sess_owned"))

			rec := httptest.NewRecorder()
			h.runRoutes.handleRetry(rec, retryReq("wf_1"))

			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), noRetryableStepRefusal) {
				t.Errorf("the retry = %d %s, want 409 %q", rec.Code, rec.Body.String(), noRetryableStepRefusal)
			}
			if br.called(methodKiroWorkflowRetry) {
				t.Error("the retry verb was sent for a run KAS's retry resets nothing in")
			}
			if _, held := h.runs.lease("wf_1"); held {
				t.Error("the refused retry left a lease")
			}
			if n := fc.count("Retried"); n != 0 {
				t.Errorf("the refused retry reported itself to the confirmer %d times, want none", n)
			}
		})
	}
}

// The header view's controls come from the same tree as the gate's, so it offers no Retry the gate would refuse, for a
// run whose cell holds its read and for one read afresh.
func TestHeaderRead_ControlsWithholdRetryWhenNoStepFailed(t *testing.T) {
	t.Parallel()
	header := func(t *testing.T, h *Runtime) marotte.RunControlsResponse {
		t.Helper()
		rec := httptest.NewRecorder()
		h.runRoutes.handleRun(rec, runViewReq("wf_1", "header"))
		var got struct {
			Controls *marotte.RunControlsResponse `json:"controls"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil || got.Controls == nil {
			t.Fatalf("GET ?view=header = %d %s (%v), want 200 with controls", rec.Code, rec.Body.String(), err)
		}
		return *got.Controls
	}
	hubs := map[string]func(t *testing.T, reply json.RawMessage) *Runtime{
		"a held run": func(t *testing.T, reply json.RawMessage) *Runtime {
			h, _, _ := askCoreHub(t, "wf_1", reply)
			return h
		},
		"a run with no cell": func(t *testing.T, reply json.RawMessage) *Runtime {
			h, br := seedChatParentedRun(t, true)
			br.setCallResult(methodKiroWorkflowInspect, reply)
			return h
		},
	}
	for name, hub := range hubs {
		t.Run(name+", no step failed", func(t *testing.T) {
			got := header(t, hub(t, stepTree(t, marotte.RunStatusFailed, "running", testLaunchSession)))
			if len(got.Verbs) != 0 || got.Refused[verbRetry] != noRetryableStepRefusal {
				t.Errorf("controls = %+v, want no verb and retry refused with %q", got, noRetryableStepRefusal)
			}
		})
		t.Run(name+", a step failed", func(t *testing.T) {
			got := header(t, hub(t, stepTree(t, marotte.RunStatusFailed, "failed", testLaunchSession)))
			if !slices.Equal(got.Verbs, []string{verbRetry}) || len(got.Refused) != 0 {
				t.Errorf("controls = %+v, want Retry offered and nothing refused", got)
			}
		})
	}
}
