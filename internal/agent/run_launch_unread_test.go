package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func undecodedReply() error {
	return fmt.Errorf("%w: %w", marotte.ErrReplyUndecoded,
		&marotte.RPCError{Code: marotte.RPCCodeParseError, Message: "marotte could not decode kiro-cli's answer"})
}

func launchReq(t *testing.T) *http.Request {
	t.Helper()
	return httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/runs",
		strings.NewReader(`{"source":"bundled://publish","chat_id":"c1"}`))
}

// An invoke whose answer arrived unread may have started the run, so the run keeps its lease and its deadline,
// and the launch answers 502.
func TestLaunch_AnInvokeWhoseAnswerWasUnreadKeepsItsLease(t *testing.T) {
	t.Parallel()
	unread := map[string]error{
		"an undecoded answer": undecodedReply(),
		"an oversize answer":  &marotte.TransportError{Err: marotte.ErrFrameTooLarge},
	}
	for name, callErr := range unread {
		t.Run(name, func(t *testing.T) {
			h, _, br := attachHub(t)
			br.setCallErr(methodKiroWorkflowInvoke, callErr)

			rec := httptest.NewRecorder()
			h.runRoutes.handleLaunch(rec, launchReq(t))

			if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "History") {
				t.Errorf("POST /api/runs = %d %s, want %d sending the reader to History",
					rec.Code, rec.Body.String(), http.StatusBadGateway)
			}
			if _, held := h.runs.lease("wf_1"); !held {
				t.Error("the lease was released, so a run KAS may have started runs with no envelope")
			}
			if !h.runs.bounded("wf_1") {
				t.Error("the run's deadline was not armed, so nothing bounds a run KAS may have started")
			}
		})
	}

	t.Run("a parse error KAS itself sends", func(t *testing.T) {
		h, _, br := attachHub(t)
		br.setCallRPCErr(methodKiroWorkflowInvoke,
			&marotte.RPCError{Code: marotte.RPCCodeParseError, Message: "Parse error"})

		rec := httptest.NewRecorder()
		h.runRoutes.handleLaunch(rec, launchReq(t))

		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST /api/runs = %d %s, want %d", rec.Code, rec.Body.String(), http.StatusBadRequest)
		}
		if _, held := h.runs.lease("wf_1"); held {
			t.Error("the lease of a run KAS refused to start survived")
		}
	})
}

// A workflow/new whose answer was unread, or named no run, may have created one: 502 sending the reader to
// History.
func TestLaunch_ANewWhoseAnswerWasUnreadSendsTheReaderToHistory(t *testing.T) {
	t.Parallel()
	cases := map[string]func(br *fakeBridge){
		"an undecoded answer": func(br *fakeBridge) { br.setCallErr(methodKiroWorkflowNew, undecodedReply()) },
		"an oversize answer": func(br *fakeBridge) {
			br.setCallErr(methodKiroWorkflowNew, &marotte.TransportError{Err: marotte.ErrFrameTooLarge})
		},
		"an answer naming no run": func(br *fakeBridge) {
			br.mu.Lock()
			br.callResults[methodKiroWorkflowNew] = json.RawMessage(`{}`)
			br.mu.Unlock()
		},
	}
	for name, arm := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, br := attachHub(t)
			arm(br)

			rec := httptest.NewRecorder()
			h.runRoutes.handleLaunch(rec, launchReq(t))

			if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "History") {
				t.Errorf("POST /api/runs = %d %s, want %d sending the reader to History",
					rec.Code, rec.Body.String(), http.StatusBadGateway)
			}
		})
	}
}
