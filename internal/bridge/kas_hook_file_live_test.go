package bridge_test

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"golang.org/x/sys/unix"
)

var kasHookFile = flag.Bool("kas-hook-file", false,
	"run TestKASFollowsAHookFileSwappedIn: drive the kiro-cli named by MAROTTE_LIVE_KIRO_CLI over a hook file marotte rewrites")

const liveHookDoc = `{
  "version": "v1",
  "hooks": [
    {"name": "probe", "trigger": "Manual", "action": {"type": "command", "command": "true"}}
  ]
}
`

// TestKASFollowsAHookFileSwappedIn proves the pinned kiro-cli lists the enabled flag a file holds after marotte
// swaps it in with renameat2(RENAME_EXCHANGE), as it does after a hand edit, so the toggle need not call
// _kiro/hooks/setEnabled. It spends no model credits but starts kiro-cli, so it needs MAROTTE_LIVE_KIRO_CLI and
// -kas-hook-file.
func TestKASFollowsAHookFileSwappedIn(t *testing.T) {
	if !*kasHookFile {
		t.Skip("-kas-hook-file not set")
	}
	bin, pin := liveKiroCLI(t)
	c := newCapture(t, &captureEnv{cli: bin, kiroCLI: pin})
	t.Cleanup(c.shutdown)
	dir := filepath.Join(c.work, ".kiro", "hooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "probe.json")
	if err := os.WriteFile(file, []byte(liveHookDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	e, err := c.startEngine(ctx, marotte.EngineFeatures{})
	if err != nil {
		t.Fatal(err)
	}
	listed := func() (enabled bool, reason string) {
		t.Helper()
		resp, err := e.Call(ctx, "_kiro/hooks/list", map[string]any{"workspacePaths": []string{c.work}, "includeDisabled": true})
		if err != nil || resp.Error != nil {
			t.Fatalf("hooks/list: %v %v", err, resp.Error)
		}
		var res struct {
			Hooks []struct {
				ID   string `json:"id"`
				Meta struct {
					Enabled        bool   `json:"enabled"`
					DisabledReason string `json:"disabledReason"`
				} `json:"_meta"`
			} `json:"hooks"`
		}
		if err := json.Unmarshal(resp.Result, &res); err != nil {
			t.Fatal(err)
		}
		for _, h := range res.Hooks {
			if strings.HasPrefix(h.ID, file) {
				return h.Meta.Enabled, h.Meta.DisabledReason
			}
		}
		t.Fatalf("hooks/list names no hook of %s: %s", file, resp.Result)
		return false, ""
	}
	await := func(what string, want bool) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			got, reason := listed()
			if reason != "" {
				t.Fatalf("the hook is disabled for %q, so its flag cannot be read off the list", reason)
			}
			if got == want {
				t.Logf("%s: listed enabled=%v", what, got)
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: listed enabled=%v 30 s later, want %v", what, got, want)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	await("the file as written", true)

	swapped := strings.Replace(liveHookDoc, `"command": "true"}`, `"command": "true"}, "enabled": false`, 1)
	tmp := filepath.Join(dir, ".probe.json.swap")
	if err := os.WriteFile(tmp, []byte(swapped), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, file, unix.RENAME_EXCHANGE); err != nil {
		t.Fatalf("renameat2: %v", err)
	}
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	await("after the exchange", false)

	if err := os.WriteFile(file, []byte(liveHookDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	await("after a hand edit back", true)
}
