package agent

import (
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/agentshell"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// A cold-governance fake pushes no profile, so its boot observer pass gives up quickly rather than holding inflight
// work past joinInflight's bound. holdRouter is installed before m.Run, so no parallel test swaps the logger.
func TestMain(m *testing.M) {
	// A link named bash to this binary is the agent shell (agentShellLink).
	if agentshell.Invoked(os.Args[0]) {
		_ = agentshell.Exec(os.Args)
		os.Exit(127)
	}
	slog.SetDefault(slog.New(holdRouter))
	governanceWarmTimeout = 100 * time.Millisecond
	bootSeedTimeout = 100 * time.Millisecond
	root, err := os.MkdirTemp("", "marotte-agent-chats-")
	if err != nil {
		panic("test chat root: " + err.Error())
	}
	// A read cost carries each chat path's length, which then no longer depends on the host's temporary directory.
	testChatRoot, err = testsupport.FixedLengthUnder(root)
	if err != nil {
		panic("test chat root: " + err.Error())
	}
	code := testhome.Main(m)
	_ = os.RemoveAll(root)
	os.Exit(code)
}
