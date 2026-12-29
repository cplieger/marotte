package agent

import (
	"context"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// grantLease leases the run workflowID chatID launched.
func (rs *Runs) grantLease(ctx context.Context, workflowID, recipe string, chatID marotte.ChatID) {
	_ = rs.grant(ctx, &runlease.Lease{WorkflowID: workflowID, Recipe: recipe, ChatID: string(chatID)})
}

// runChatOf is the chat a test's run was started from, one for each run.
func runChatOf(workflowID string) marotte.ChatID { return marotte.ChatID("c-" + workflowID) }

// hostRunOn makes br, on the session workflowID was launched from, the resident session of its chat.
func hostRunOn(t *testing.T, h *Runtime, workflowID string, br *fakeBridge) {
	t.Helper()
	chatID := runChatOf(workflowID)
	br.mu.Lock()
	br.sessionID = testLaunchSession
	br.mu.Unlock()
	seedRunChat(t, h, workflowID)
	h.insertBridgeNow(chatID, testBridge(br, bridgeReady))
}

// unreadableChat leaves a chat whose record does not decode, so every owner scan is incomplete.
func unreadableChat(t *testing.T, cs *testChatStore, chatID string) {
	t.Helper()
	testsupport.SpoilChatHead(t, cs.Dir(), chatID)
}
