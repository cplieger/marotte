package agent

import (
	"log/slog"
	"os"
	"testing"
	"time"
)

// A cold-governance fake pushes no profile, so its boot observer pass gives up quickly rather than holding inflight
// work past joinInflight's bound. holdRouter is installed before m.Run, so no parallel test swaps the logger. HOME
// and USERPROFILE point at a temp directory for the whole run, so a test that sets none (a parallel one cannot)
// never writes or removes a file under the real home, such as a deleted chat's ~/.kiro/bots/<id>.
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(holdRouter))
	governanceWarmTimeout = 100 * time.Millisecond
	bootSeedTimeout = 100 * time.Millisecond
	root, err := os.MkdirTemp("", "marotte-agent-chats-")
	if err != nil {
		panic("test chat root: " + err.Error())
	}
	testChatRoot = root
	home, err := os.MkdirTemp("", "marotte-agent-home-")
	if err != nil {
		panic("test home: " + err.Error())
	}
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if err := os.Setenv(key, home); err != nil {
			panic("test home: " + err.Error())
		}
	}
	code := m.Run()
	_ = os.RemoveAll(root)
	_ = os.RemoveAll(home)
	os.Exit(code)
}
