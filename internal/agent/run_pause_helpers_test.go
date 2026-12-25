package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

const stepQuestionReason = "Step requested user input via send_message."

// pauseRun delivers a parentless run's `_kiro/workflow/paused` frame through the bounds' handler, with the empty
// chat id every parentless lifecycle frame arrives with.
func pauseRun(t *testing.T, h *Runtime, workflowID, reason string) {
	t.Helper()
	park := h.runs.observePaused(func(context.Context, marotte.ChatID, *marotte.RPCResponse) {})
	park(t.Context(), "", pausedFrame(t, workflowID, reason))
}

// waitForEndReason polls until workflowID records why it was stopped, "" when nothing did within the window.
func waitForEndReason(h *Runtime, workflowID string, within time.Duration) string {
	stop := time.Now().Add(within)
	for time.Now().Before(stop) {
		if r := h.runs.endReason(workflowID); r != "" {
			return r
		}
		time.Sleep(time.Millisecond)
	}
	return h.runs.endReason(workflowID)
}

// refuseCancelOnce makes br refuse the first cancel and answer every later one from its script.
func refuseCancelOnce(br *fakeBridge) {
	var refused atomic.Bool
	br.mu.Lock()
	defer br.mu.Unlock()
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method == methodKiroWorkflowCancel && refused.CompareAndSwap(false, true) {
			return nil, nil, false, errors.New("owner is live")
		}
		return nil, nil, false, nil
	}
}
