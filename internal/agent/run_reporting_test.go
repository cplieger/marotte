package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// runPost is a POST to a run's route with body and query, its path values set as the mux would.
func runPost(t *testing.T, body any, values map[string]string, query string) *http.Request {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("Setup: marshalling the body: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/runs/wf_1?"+query, bytes.NewReader(raw))
	for k, v := range values {
		req.SetPathValue(k, v)
	}
	return req
}

// runControl is one HTTP control that restarts or advances a run, served on h.
type runControl struct {
	serve  func(h *Runtime, w http.ResponseWriter, r *http.Request)
	body   any
	path   map[string]string
	name   string
	query  string // a step verb's path=, as the client sends it
	status marotte.RunStatus
}

var advancingControls = []runControl{
	{
		name: "retry", status: marotte.RunStatusFailed, path: map[string]string{"id": "wf_1"},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleRetry(w, r) },
	},
	{
		name: "resume", status: marotte.RunStatusPaused, path: map[string]string{"id": "wf_1"},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleResume(w, r) },
	},
	{
		name: "extend", status: marotte.RunStatusPaused, path: map[string]string{"id": "wf_1"},
		body:  marotte.RunExtendRequest{NodeID: "n1", Iterations: 1},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleExtend(w, r) },
	},
	{
		name: "finish-loop", status: marotte.RunStatusPaused, path: map[string]string{"id": "wf_1"},
		body:  marotte.RunFinishLoopRequest{NodeID: "n1"},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleFinishLoop(w, r) },
	},
	{
		name: "answer", status: marotte.RunStatusPaused, path: map[string]string{"id": "wf_1"},
		body:  marotte.RunAnswerRequest{AskID: "a1", Text: "yes"},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleAnswer(w, r) },
	},
	{
		name: "step message", status: marotte.RunStatusPaused,
		path: map[string]string{"id": "wf_1", "verb": "message"}, query: "path=n1",
		body:  marotte.RunStepMessageRequest{Text: "go on", MessageID: "m1"},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleStepPost(w, r) },
	},
	{
		name: "step end", status: marotte.RunStatusPaused,
		path: map[string]string{"id": "wf_1", "verb": "end"}, query: "path=n1",
		body:  marotte.RunStepEndRequest{Status: marotte.RunStepEndCompleted},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleStepPost(w, r) },
	},
}

// forgetLaunchOrigin removes the launch origin marotte records beside a host session, as a run launched before
// that record existed has none.
func forgetLaunchOrigin(t *testing.T, h *Runtime, workflowID string) {
	t.Helper()
	err := os.Remove(filepath.Join(h.runs.log.root, workflowID, hostOriginFileName))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Setup: %v", err)
	}
}

// legacyParentlessRun leaves wf_1 as a run an API caller launched with no chat before a launch required one: a host
// session marotte recorded, no launch rule's origin, and a manual lease while the run is not terminal.
func legacyParentlessRun(t *testing.T, h *Runtime, br *fakeBridge, status marotte.RunStatus) {
	t.Helper()
	launchableRecipe(br, "wf_1")
	if _, _, err := launchHosted(t, h, "bundled://publish"); err != nil {
		t.Fatalf("Setup: Launch = %v", err)
	}
	l, held := h.runs.lease("wf_1")
	if !held || l.ParentSessionID == "" {
		t.Fatalf("Setup: lease %+v held %v, want one naming its host session", l, held)
	}
	if status.Terminal() {
		h.runs.observeComplete(t.Context(), marotte.RunHostChatID("wf_1"), runCompleteFrame(t, "wf_1", string(status)))
	} else {
		l.Origin, l.ScheduleID = runlease.OriginManual, ""
		if err := h.runs.leaseStore().Put(t.Context(), &l); err != nil {
			t.Fatalf("Setup: Put: %v", err)
		}
	}
	forgetLaunchOrigin(t, h, "wf_1")
	br.setCallResult(methodKiroWorkflowInspect, inspectLaunched(t, "wf_1", status, l.ParentSessionID, "publish"))
	br.setCallResult(methodKiroWorkflowRetry, retryReply(t, "wf_1", "running", "n1"))
}

// refusedForItsChat fails t unless rec is the 409 code with a sentence naming why, and the control sent kiro-cli
// nothing past the run's own read.
func refusedForItsChat(t *testing.T, rec *httptest.ResponseRecorder, br *fakeBridge, before int, code, why string) {
	t.Helper()
	var got struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusConflict || got.Code != code {
		t.Errorf("answer = %d %s, want 409 code %s", rec.Code, rec.Body.String(), code)
	}
	if !strings.Contains(got.Error, why) {
		t.Errorf("error = %q, want it to say %q", got.Error, why)
	}
	for _, m := range br.callLog()[before:] {
		if m != methodKiroWorkflowInspect {
			t.Errorf("the refused control called %s, want only the run's read", m)
		}
	}
}

// Every HTTP control that restarts or advances work refuses a legacy parentless run, one no chat and no launch rule
// reports on, sending nothing.
func TestRunControls_ALegacyParentlessRunIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range advancingControls {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, _, br := newTestHub(WithConfigDir(t.TempDir()))
			t.Cleanup(func() { shutdownHub(t, h) })
			legacyParentlessRun(t, h, br, c.status)
			before := len(br.callLog())
			rec := httptest.NewRecorder()

			c.serve(h, rec, runPost(t, c.body, c.path, c.query))

			refusedForItsChat(t, rec, br, before, "run_no_chat", "reports to no chat")
		})
	}
}

// Every HTTP control that restarts or advances work refuses a run whose reporting chat no tab shows.
func TestRunControls_ARunWhoseChatIsClosedIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range advancingControls {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, _, br := attachHub(t)
			h.coord.chatHasTab = func(marotte.ChatID) bool { return false }
			if !c.status.Terminal() {
				l := runlease.Lease{
					WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginAttached,
					ChatID: string(attachChat), ParentSessionID: chatSession,
				}
				if err := h.runs.leaseStore().Put(t.Context(), &l); err != nil {
					t.Fatalf("Setup: Put: %v", err)
				}
			}
			br.setCallResult(methodKiroWorkflowInspect, inspectLaunched(t, "wf_1", c.status, chatSession, "publish"))
			br.setCallResult(methodKiroWorkflowRetry, retryReply(t, "wf_1", "running", "n1"))
			before := len(br.callLog())
			rec := httptest.NewRecorder()

			c.serve(h, rec, runPost(t, c.body, c.path, c.query))

			refusedForItsChat(t, rec, br, before, "run_chat_closed", "chat this run reports to is closed")
		})
	}
}

// A scheduled run reports to its launch rule, so a person still resumes and retries it over HTTP.
func TestRunControls_AScheduledRunIsStillResumedAndRetried(t *testing.T) {
	t.Parallel()
	t.Run("resume", func(t *testing.T) {
		t.Parallel()
		h, _, br := newTestHub(WithConfigDir(t.TempDir()))
		t.Cleanup(func() { shutdownHub(t, h) })
		launchableRecipe(br, "wf_1")
		if _, _, err := launchHosted(t, h, "bundled://publish"); err != nil {
			t.Fatalf("Setup: Launch = %v", err)
		}
		l, _ := h.runs.lease("wf_1")
		br.setCallResult(methodKiroWorkflowInspect, inspectLaunched(t, "wf_1", marotte.RunStatusPaused, l.ParentSessionID, "publish"))
		rec := httptest.NewRecorder()

		h.runRoutes.handleResume(rec, runPost(t, nil, map[string]string{"id": "wf_1"}, ""))

		if rec.Code != http.StatusOK {
			t.Errorf("POST resume = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if !br.called(methodKiroWorkflowResume) {
			t.Error("the scheduled run's resume was never sent")
		}
	})
	t.Run("retry", func(t *testing.T) {
		t.Parallel()
		h, _, br := newTestHub(WithConfigDir(t.TempDir()))
		t.Cleanup(func() { shutdownHub(t, h) })
		host := launchFailedParentless(t, h, br)
		br.setCallResult(methodKiroWorkflowInspect, inspectLaunched(t, "wf_1", marotte.RunStatusFailed, host, "publish"))
		br.setCallResult(methodKiroWorkflowRetry, retryReply(t, "wf_1", "running", "n1"))
		rec := httptest.NewRecorder()

		h.runRoutes.handleRetry(rec, retryReq("wf_1"))

		if rec.Code != http.StatusOK {
			t.Errorf("POST retry = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if !br.called(methodKiroWorkflowRetry) {
			t.Error("the scheduled run's retry was never sent")
		}
	})
}

// marotte's own resume of a scheduled run interrupted by a cause nobody chose still runs: the chat requirement binds
// the HTTP controls a person sends, not the heal.
func TestResumeIfInterrupted_AScheduledRunIsStillResumed(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(WithConfigDir(t.TempDir()))
	t.Cleanup(func() { shutdownHub(t, h) })
	launchableRecipe(br, "wf_1")
	if _, _, err := launchHosted(t, h, "bundled://publish"); err != nil {
		t.Fatalf("Setup: Launch = %v", err)
	}
	br.setCallResult(methodKiroWorkflowInspect, inspectPaused(t, "wf_1", stalePauseReason))

	h.runs.resumeIfInterrupted(t.Context(), marotte.RunHostChatID("wf_1"), "wf_1")

	if !slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Errorf("the heal sent no resume for the scheduled run: %v", br.callLog())
	}
}
