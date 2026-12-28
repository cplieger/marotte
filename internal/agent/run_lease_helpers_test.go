package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// grantLease leases the run workflowID chatID launched, with no keep facts.
func (rs *Runs) grantLease(ctx context.Context, workflowID, recipe string, chatID marotte.ChatID) {
	rs.grantKeeping(ctx, workflowID, recipe, chatID, &leaseKeep{})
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

// unreadableChat leaves a chat directory whose header does not decode, so every owner scan is incomplete.
func unreadableChat(t *testing.T, cs *testChatStore, chatID string) {
	t.Helper()
	dir := filepath.Join(cs.Dir(), chatID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("Setup: %s", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chat.json"), []byte("{"), 0o600); err != nil {
		t.Fatalf("Setup: %s", err)
	}
}
