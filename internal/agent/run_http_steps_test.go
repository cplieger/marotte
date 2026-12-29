package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

// stepRouteCase is one row of testdata/step_routes.json, the address oracle static-src/actions/runs.ts's
// step actions are held to as well.
type stepRouteCase struct {
	ID         string   `json:"id"`
	Desc       string   `json:"desc"`
	WorkflowID string   `json:"workflow_id"`
	NodePath   []string `json:"node_path"`
	PathQuery  string   `json:"path_query"`
}

// url is the case's step address, its verb's when verb is not "", as the client builds it.
func (c stepRouteCase) url(verb string) string {
	if verb == "" {
		return "/api/runs/" + c.WorkflowID + "/steps?" + c.PathQuery
	}
	return "/api/runs/" + c.WorkflowID + "/steps/" + verb + "?" + c.PathQuery
}

func stepRouteCases(t *testing.T) []stepRouteCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/step_routes.json")
	if err != nil {
		t.Fatalf("Setup: reading testdata/step_routes.json: %v", err)
	}
	var cases []stepRouteCase
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("Setup: testdata/step_routes.json = %d cases, err %v", len(cases), err)
	}
	return cases
}

// stepRouteHub serves the run routes behind the production canonical-path gate, which refuses an
// encoded "/" or "\" inside a path segment.
func stepRouteHub(t *testing.T, tc stepRouteCase) (*Runtime, *fakeBridge, http.Handler) {
	t.Helper()
	if len(tc.NodePath) != 2 {
		t.Fatalf("Setup: node path %q is not root, step", tc.NodePath)
	}
	rootID, stepID := tc.NodePath[0], tc.NodePath[1]
	h, _, br := newTestHub(t)
	h.runs.log = newRunLog(testsupport.ChatDB(t, t.TempDir()))
	hostRunOn(t, h, tc.WorkflowID, br)
	br.setCallResult(methodKiroWorkflowInspect,
		stepTreeInspect(t, tc.WorkflowID, marotte.RunStatusRunning, marotte.RunNodeStatusRunning, rootID, stepID, "sess_step"))
	br.setCallResult(marotte.MethodSessionSteer, json.RawMessage(`{"queued":true}`))
	h.runs.RunNodeStart(t.Context(), &translate.RunStep{RunID: tc.WorkflowID, NodePath: workflow.PathKey(tc.NodePath), SessionID: "sess_step"}, runChatOf(tc.WorkflowID))
	mux := http.NewServeMux()
	(&runRoutes{runs: h.Runs()}).register(mux)
	return h, br, httpreply.CanonicalPaths(mux)
}

// postStep posts body as marotte's page does, so the words it sends are the user's.
func postStep(t *testing.T, mux http.Handler, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("Setup: marshalling the body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(http.MethodPost, target, reader)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// releaseSteerClear answers the next _session/steer/clear with steerIDs and moves the chat session's lane
// past its reply, the barrier a remove or a clear awaits.
func releaseSteerClear(t *testing.T, h *Runtime, br *fakeBridge, workflowID string, seq uint64, steerIDs ...string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"messageIds": steerIDs})
	if err != nil {
		t.Fatalf("Setup: marshalling the clear reply: %v", err)
	}
	br.setCallResult(marotte.MethodSessionSteerClear, raw)
	gen := h.coord.turns.attachForwardNow(runChatOf(workflowID)).gen
	br.mu.Lock()
	br.deliveredSeq = seq
	br.mu.Unlock()
	h.coord.turns.observe(runChatOf(workflowID), gen, seq)
}

// Every step verb reaches the execution the client's URL names, whatever the run's id and the node path's
// root are, through the routes the server registers.
func TestStepRoutes_ReachTheStepTheClientAddresses(t *testing.T) {
	t.Parallel()
	for _, tc := range stepRouteCases(t) {
		t.Run(tc.ID, func(t *testing.T) {
			h, br, mux := stepRouteHub(t, tc)

			rec := postStep(t, mux, tc.url("message"), marotte.RunStepMessageRequest{Text: "hi", MessageID: "m-1"})
			var out marotte.RunStepMessageResponse
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil ||
				out.Verb != marotte.RunStepMessageSteer || out.SteerID != "steer-m-1" {
				t.Fatalf("%s (%s) POST %s = %d %s, want 200 steering steer-m-1",
					tc.ID, tc.Desc, tc.url("message"), rec.Code, rec.Body.String())
			}
			if got := br.paramsFor(marotte.MethodSessionSteer)["sessionId"]; got != marotte.SessionID("sess_step") {
				t.Errorf("%s: _session/steer sessionId = %v, want sess_step", tc.ID, got)
			}

			releaseSteerClear(t, h, br, tc.WorkflowID, 3, "steer-m-1")
			rec = postStep(t, mux, tc.url("steer-remove"), marotte.RunStepSteerRequest{SteerID: "steer-m-1"})
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":"steer-m-1"`) {
				t.Errorf("%s: POST %s = %d %s, want 200 deleting steer-m-1",
					tc.ID, tc.url("steer-remove"), rec.Code, rec.Body.String())
			}

			if rec := postStep(t, mux, tc.url("message"), marotte.RunStepMessageRequest{Text: "again", MessageID: "m-2"}); rec.Code != http.StatusOK {
				t.Fatalf("Setup: %s second message = %d %s", tc.ID, rec.Code, rec.Body.String())
			}
			releaseSteerClear(t, h, br, tc.WorkflowID, 6, "steer-m-2")
			rec = postStep(t, mux, tc.url("steer-clear"), nil)
			if rec.Code != http.StatusOK {
				t.Errorf("%s: POST %s = %d %s, want 200", tc.ID, tc.url("steer-clear"), rec.Code, rec.Body.String())
			}

			get := httptest.NewRecorder()
			mux.ServeHTTP(get, httptest.NewRequest(http.MethodGet, tc.url(""), nil))
			var transcript marotte.RunStepTranscript
			if get.Code != http.StatusOK || json.Unmarshal(get.Body.Bytes(), &transcript) != nil ||
				transcript.NodePath != workflow.PathKey(tc.NodePath) || transcript.State != marotte.RunStepTranscriptReady {
				t.Errorf("%s: GET %s = %d %s, want 200, ready, for node path %q",
					tc.ID, tc.url(""), get.Code, get.Body.String(), workflow.PathKey(tc.NodePath))
			}
			// The capture read finds the step the key names, or answers 404.
			capture := httptest.NewRecorder()
			mux.ServeHTTP(capture, httptest.NewRequest(http.MethodGet, tc.url("capture"), nil))
			if capture.Code != http.StatusOK {
				t.Errorf("%s: GET %s = %d %s, want 200", tc.ID, tc.url("capture"), capture.Code, capture.Body.String())
			}
		})
	}
}

// Discard all deletes the step's unread rows, so the step's log gets no note for them.
func TestStepRoutes_AClearLeavesTheStepsLogNoNote(t *testing.T) {
	t.Parallel()
	tc := stepRouteCases(t)[0]
	h, br, mux := stepRouteHub(t, tc)
	if rec := postStep(t, mux, tc.url("message"), marotte.RunStepMessageRequest{Text: "hi", MessageID: "m-1"}); rec.Code != http.StatusOK {
		t.Fatalf("Setup: message = %d %s", rec.Code, rec.Body.String())
	}
	releaseSteerClear(t, h, br, tc.WorkflowID, 3, "steer-m-1")

	rec := postStep(t, mux, tc.url("steer-clear"), nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s = %d %s, want 200", tc.url("steer-clear"), rec.Code, rec.Body.String())
	}
	if got := stepSteersAt(t, h, tc.WorkflowID); len(got) != 0 {
		t.Errorf("run log steers = %+v, want none for a discarded row", got)
	}
}

// A node path is a step of the run only when the run's own tree holds it.
func TestStepRoutes_APathTheRunsTreeDoesNotHoldIsUnknown(t *testing.T) {
	t.Parallel()
	tc := stepRouteCases(t)[0]
	_, br, mux := stepRouteHub(t, tc)

	rec := postStep(t, mux, "/api/runs/"+tc.WorkflowID+"/steps/message?path=wf_other%3Acoder",
		marotte.RunStepMessageRequest{Text: "hi", MessageID: "m-1"})
	if rec.Code != http.StatusNotFound {
		t.Errorf("POST a foreign path's message = %d %s, want 404", rec.Code, rec.Body.String())
	}
	if params := br.paramsFor(marotte.MethodSessionSteer); params != nil {
		t.Errorf("_session/steer params = %v, want nothing sent", params)
	}
	for _, verb := range []string{"steer-remove", "steer-clear"} {
		rec := postStep(t, mux, "/api/runs/"+tc.WorkflowID+"/steps/"+verb+"?path=wf_other%3Acoder",
			marotte.RunStepSteerRequest{SteerID: "steer-x"})
		if rec.Code != http.StatusNotFound {
			t.Errorf("POST a foreign path's %s = %d %s, want 404", verb, rec.Code, rec.Body.String())
		}
	}
}

// TestRunRoutes_NoStepStatusWrite pins that marotte serves no ordinary step-status write: KAS's
// update targets positionally, and continuing a step without an answer is a typed message.
func TestRunRoutes_NoStepStatusWrite(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	mux := http.NewServeMux()
	(&runRoutes{runs: h.Runs()}).register(mux)
	for _, body := range []string{`{"node_id":"review","status":"running"}`, `{"node_id":"review","status":"completed"}`} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/runs/wf_1/step", strings.NewReader(body)))
		if rec.Code != http.StatusNotFound {
			t.Errorf("POST /api/runs/wf_1/step %s = %d, want 404", body, rec.Code)
		}
	}
}
