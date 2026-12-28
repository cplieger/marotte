package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/workflow"
)

// faultedInspectMux is the run routes over an engine whose every inspect fails with err.
func faultedInspectMux(t *testing.T, err *marotte.RPCError) *http.ServeMux {
	t.Helper()
	h, _, br := newTestHub(t)
	br.setCallRPCErr(methodKiroWorkflowInspect, err)
	br.setCallResult(methodKiroWorkflowList, kasRuns(t))
	mux := http.NewServeMux()
	(&runRoutes{runs: h.runs, epoch: testEpoch}).register(mux)
	return mux
}

// Only KAS's WorkflowNotFoundError from a search that reached every session proves a run absent. Any other refusal,
// an incomplete search included, says nothing about the run, so every read answers a retryable 502, never the 404
// a client treats as final.
func TestRunReads_ARefusalThatIsNotAnAbsenceIsNotNotFound(t *testing.T) {
	t.Parallel()
	refusals := map[string]*marotte.RPCError{
		"an incomplete search": incompleteNotFoundErr(),
		"an internal error": {
			Code: -32603, Message: "Internal error", Data: json.RawMessage(`{"details":"session not idle"}`),
		},
		"a parse error KAS itself sends": {Code: marotte.RPCCodeParseError, Message: "Parse error"},
	}
	targets := []string{
		"/api/runs/wf_1",
		"/api/runs/wf_1?view=header",
		"/api/runs/wf_1?view=glance",
		"/api/runs/wf_1/steps/capture?path=review",
	}
	for name, refusal := range refusals {
		for _, target := range targets {
			t.Run(name+" on "+target, func(t *testing.T) {
				mux := faultedInspectMux(t, refusal)
				rec := httptest.NewRecorder()

				mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))

				if rec.Code != http.StatusBadGateway {
					t.Errorf("GET %s = %d %s, want 502", target, rec.Code, rec.Body.String())
				}
			})
		}
	}
}

// An engine reply that carries no state, or names another run, describes nothing about the run asked for: its
// missing status, step or capture is no proof of absence, so no route answers the 404 a client treats as final.
func TestRunReads_AReplyNotNamingTheRunIsNotNotFound(t *testing.T) {
	t.Parallel()
	replies := map[string]string{
		"an empty reply": `{}`,
		"another run's reply": `{"workflowId":"wf_other","state":{"workflowId":"wf_other","status":"running",` +
			`"root":{"nodeId":"wf","type":"sequence","children":[{"nodeId":"review","type":"step","capturedOutput":"x"}]}}}`,
		"a reply naming no run": `{"state":{"status":"running","root":{"nodeId":"wf","type":"sequence"}}}`,
	}
	step := url.QueryEscape(workflow.PathKey([]string{"wf", "review"}))
	targets := []struct{ method, target string }{
		{http.MethodGet, "/api/runs/wf_1/controls"},
		{http.MethodGet, "/api/runs/wf_1/steps/capture?path=" + step},
		{http.MethodPost, "/api/runs/wf_1/pause"},
		{http.MethodPost, "/api/runs/wf_1/extend"},
	}
	for name, reply := range replies {
		for _, tc := range targets {
			t.Run(name+" on "+tc.method+" "+tc.target, func(t *testing.T) {
				h, _, br := newTestHub(t)
				br.setCallResult(methodKiroWorkflowInspect, json.RawMessage(reply))
				br.setCallResult(methodKiroWorkflowList, kasRuns(t))
				mux := http.NewServeMux()
				(&runRoutes{runs: h.runs, epoch: testEpoch}).register(mux)
				rec := httptest.NewRecorder()
				body := ""
				if strings.HasSuffix(tc.target, "/extend") {
					body = `{"node_id":"loop","iterations":1}`
				}

				mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.target, strings.NewReader(body)))

				if rec.Code == http.StatusNotFound || rec.Code < 300 {
					t.Errorf("%s %s = %d %s, want a 5xx", tc.method, tc.target, rec.Code, rec.Body.String())
				}
			})
		}
	}
}

// The step transcript answers a typed partial: a reply that does not name the run leaves the step unavailable,
// never gone.
func TestStepTranscript_AReplyNotNamingTheRunIsUnavailableNotGone(t *testing.T) {
	t.Parallel()
	step := url.QueryEscape(workflow.PathKey([]string{"wf", "review"}))
	for name, reply := range map[string]string{
		"an empty reply":      `{}`,
		"another run's reply": `{"workflowId":"wf_other","state":{"workflowId":"wf_other","status":"running","root":{"nodeId":"wf","type":"sequence"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub(t)
			br.setCallResult(methodKiroWorkflowInspect, json.RawMessage(reply))
			br.setCallResult(methodKiroWorkflowList, kasRuns(t))
			mux := http.NewServeMux()
			(&runRoutes{runs: h.runs, epoch: testEpoch}).register(mux)
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/runs/wf_1/steps?path="+step, nil))

			var got marotte.RunStepTranscript
			if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
				t.Fatalf("GET = %d %s, want 200 with a transcript", rec.Code, rec.Body.String())
			}
			if got.State != marotte.RunStepTranscriptUnavailable {
				t.Errorf("state = %q, want %q", got.State, marotte.RunStepTranscriptUnavailable)
			}
		})
	}
}

// otherRunReplies are inspect replies that do not describe wf_1, each with a launching session, a running status and
// a step capture that a read serving them as wf_1 would hand out.
var otherRunReplies = map[string]string{
	"another run's reply": `{"workflowId":"wf_other","state":{"workflowId":"wf_other","status":"running",` +
		`"parentSessionId":"sess_other","root":{"nodeId":"wf","type":"sequence",` +
		`"children":[{"nodeId":"review","type":"step","capturedOutput":"other run capture"}]}}}`,
	"a reply naming no run": `{"state":{"status":"running","parentSessionId":"sess_other","root":{"nodeId":"wf",` +
		`"type":"sequence","children":[{"nodeId":"review","type":"step","capturedOutput":"other run capture"}]}}}`,
	"another run's reply with a type drift": `{"workflowId":"wf_other","state":{"workflowId":"wf_other",` +
		`"status":"running","createdAt":7,"parentSessionId":"sess_other","root":{"nodeId":"wf","type":"sequence",` +
		`"children":[{"nodeId":"review","type":"step","capturedOutput":"other run capture"}]}}}`,
}

// The run document and its views never serve a reply about another run, or none, as the run asked for: it would show
// that run's steps and capture, and offer its pause and cancel, under wf_1.
func TestRunReads_TheDocumentRefusesAReplyNotNamingTheRun(t *testing.T) {
	t.Parallel()
	runs := map[string]func(*testing.T, *Runtime){
		"an unleased run": func(*testing.T, *Runtime) {},
		"a leased run": func(t *testing.T, h *Runtime) {
			leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ParentSessionID: testLaunchSession})
		},
	}
	for name, reply := range otherRunReplies {
		for run, setup := range runs {
			for _, target := range []string{"/api/runs/wf_1", "/api/runs/wf_1?view=header", "/api/runs/wf_1?view=glance"} {
				t.Run(name+" for "+run+" on "+target, func(t *testing.T) {
					t.Parallel()
					h, _, br := newTestHub(t)
					t.Cleanup(func() { shutdownHub(t, h) })
					br.setCallResult(methodKiroWorkflowInspect, json.RawMessage(reply))
					setup(t, h)
					br.setCallResult(methodKiroWorkflowList, kasRuns(t))
					mux := http.NewServeMux()
					(&runRoutes{runs: h.runs, epoch: testEpoch}).register(mux)
					rec := httptest.NewRecorder()

					mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))

					body := rec.Body.String()
					if rec.Code != http.StatusBadGateway {
						t.Errorf("GET %s = %d %s, want 502", target, rec.Code, body)
					}
					for _, leak := range []string{"wf_other", "other run capture", "controls", "sess_other"} {
						if strings.Contains(body, leak) {
							t.Errorf("GET %s carries %q: %s", target, leak, body)
						}
					}
				})
			}
		}
	}
}

// An unleased run's origin is never read from a reply about another run, or none: that run's launching session would
// become this run's host.
func TestOriginOf_AReplyNotNamingTheRunIsUnreadable(t *testing.T) {
	t.Parallel()
	for name, reply := range otherRunReplies {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _, br := newTestHub(t)
			t.Cleanup(func() { shutdownHub(t, h) })
			br.setCallResult(methodKiroWorkflowInspect, json.RawMessage(reply))

			o := h.runs.originOf(t.Context(), "wf_1")

			if !errors.Is(o.err, errRunHostStart) || o.parent.session != "" {
				t.Errorf("originOf = parent %q err %v, want no parent and errRunHostStart", o.parent.session, o.err)
			}
		})
	}
}

// A step message's pre-check never reads another run's steps as this run's: the reply is undecodable, not a step
// that may be sent to.
func TestPreRefuse_AReplyAboutAnotherRunIsUndecodable(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroWorkflowInspect, json.RawMessage(`{"workflowId":"wf_2","state":{"workflowId":"wf_2",`+
		`"status":"running","root":{"nodeId":"wf","type":"sequence","children":[`+
		`{"nodeId":"build","type":"step","status":"running","sessionId":"sess_build"}]}}}`))

	err := h.runs.preRefuse(t.Context(), "wf_1", workflow.PathKey([]string{"wf", "build"}))

	if !errors.Is(err, errRunStateUndecodable) {
		t.Errorf("preRefuse = %v, want errRunStateUndecodable", err)
	}
}
