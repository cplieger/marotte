package agent

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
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
		path: map[string]string{"id": "wf_1"}, query: "path=n1",
		body:  marotte.RunStepMessageRequest{Text: "go on", MessageID: "m1"},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleStepMessage(w, r) },
	},
	{
		name: "step end", status: marotte.RunStatusPaused,
		path: map[string]string{"id": "wf_1"}, query: "path=n1",
		body:  marotte.RunStepEndRequest{Status: marotte.RunStepEndCompleted},
		serve: func(h *Runtime, w http.ResponseWriter, r *http.Request) { h.runRoutes.handleStepEnd(w, r) },
	},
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

// Every HTTP control that restarts or advances work refuses a run no chat here started, such as an earlier release's or
// one from kiro-cli in the Shell, sending nothing.
func TestRunControls_ARunNoChatHereStartedIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range advancingControls {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, _, br := newTestHub(WithConfigDir(t.TempDir()))
			t.Cleanup(func() { shutdownHub(t, h) })
			br.setCallResult(methodKiroWorkflowInspect, inspectLaunched(t, "wf_1", c.status, "sess_elsewhere", "publish"))
			before := len(br.callLog())
			rec := httptest.NewRecorder()

			c.serve(h, rec, runPost(t, c.body, c.path, c.query))

			refusedForItsChat(t, rec, br, before, "run_no_chat", "not started from a chat here")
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
					WorkflowID: "wf_1", Recipe: "publish",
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

// The page and the controls answer of a run no chat here started offer only what stops it, and say why; a chat file
// nobody could read withholds nothing, since that chat may have started it.
func TestControls_ARunNoChatHereStartedOffersOnlyItsStops(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup   func(t *testing.T, h *Runtime)
		status  marotte.RunStatus
		want    []string
		refused []string
		noChat  bool
	}{
		"paused":  {status: marotte.RunStatusPaused, want: []string{verbCancel}, refused: []string{verbResume}, noChat: true},
		"running": {status: marotte.RunStatusRunning, want: []string{verbPause, verbCancel}, noChat: true},
		"failed":  {status: marotte.RunStatusFailed, want: []string{}, refused: []string{verbRetry}, noChat: true},
		"a chat unread": {
			status: marotte.RunStatusFailed, want: []string{verbRetry},
			setup: func(t *testing.T, h *Runtime) { unreadableChat(t, h.chatStore.(*testChatStore), "c-broken") },
		},
		"started here": {
			status: marotte.RunStatusFailed, want: []string{verbRetry},
			setup: func(t *testing.T, h *Runtime) { seedRunChat(t, h, "wf_1") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _, _ := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			if tc.setup != nil {
				tc.setup(t, h)
			}

			got := h.runs.controls(t.Context(), "wf_1", launchedHead(tc.status, testLaunchSession, "publish"))

			if !slices.Equal(got.Verbs, tc.want) {
				t.Errorf("verbs = %v, want %v", got.Verbs, tc.want)
			}
			if got.NoChat != tc.noChat {
				t.Errorf("no_chat = %v, want %v", got.NoChat, tc.noChat)
			}
			if refused := slices.Sorted(maps.Keys(got.Refused)); !slices.Equal(refused, tc.refused) {
				t.Errorf("refused = %v, want %v", refused, tc.refused)
			}
			for _, why := range got.Refused {
				if why != noChatRefusal {
					t.Errorf("the refusal says %q, want %q", why, noChatRefusal)
				}
			}
		})
	}
}
