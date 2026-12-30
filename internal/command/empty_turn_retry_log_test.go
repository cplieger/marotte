package command

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

// failedRefreshBridges fails the retry's refresh with a write error, so the session stays as it was.
type failedRefreshBridges struct {
	*recoveryBridges
}

var errRefreshWrite = errors.New("chat header: disk full")

func (*failedRefreshBridges) RefreshForRetry(context.Context, marotte.ChatID, Bridge) error {
	return errRefreshWrite
}

// A refresh that fails changed no session and retried nothing, so no log line may claim a recreated or cleared
// session, or a retry.
func TestLaunchRetry_AFailedRefreshLogsNoSessionChangeAndNoRetry(t *testing.T) {
	logs := capture.Default(t)
	outcome := &recoveryOutcome{}
	roles := promptRolesOf(&failedRefreshBridges{recoveryBridges: &recoveryBridges{benchDeps: newBenchDeps()}})
	roles.admission = outcome
	roles.turnOutcome = outcome
	_, err := launchRetry(t.Context(), roles, "c1", &EntryLaunch{
		Kind: marotte.RunKindRetry, Row: marotte.QueuedPrompt{ID: "m1", Text: "q"},
		Replaces: "t-0", Res: testReservation("c1", true),
	})

	if !errors.Is(err, errRefreshWrite) {
		t.Fatalf("launchRetry = %v, want the refresh's error", err)
	}
	for _, msg := range logs.Messages() {
		if strings.Contains(msg, "recreat") || strings.Contains(msg, "clear session") || strings.Contains(msg, "retrying") {
			t.Errorf("log %q claims a session change or a retry the failed refresh did not make", msg)
		}
	}
}
