package composition

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/logctl"
	"github.com/cplieger/marotte/internal/version"
)

// Not parallel: it swaps os.Stderr, where Build's logger writes, and slog's default.
func TestBuild_ARefusedStartSaysItsVersionFirst(t *testing.T) {
	capture.SwapDefault(t, slog.Default())
	log, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = log
	t.Cleanup(func() {
		os.Stderr = stderr
		log.Close()
	})

	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := Build(t.Context(), &Config{ConfigDir: t.TempDir(), WorkDir: missing}, nil); err == nil {
		t.Fatal("Build with a missing workspace = nil error, want a refusal")
	}

	raw, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(string(raw), "\n")
	if want := " msg=lifecycle.app.started app=marotte version=" + version.Build; !strings.HasSuffix(first, want) {
		t.Errorf("first log line of a refused start = %q, want it to end with %q", first, want)
	}
}

// A start whose folders another marotte holds ends right after the level is set, which is all this needs of one.
func TestBuild_TakesTheDebugLevelFromTheSettings(t *testing.T) {
	for _, tc := range []struct {
		name, stored string
		want         bool
	}{
		{name: "on", stored: `{"debug_logs":true}`, want: true},
		{name: "off", stored: `{"debug_logs":false}`},
		{name: "not stored", stored: `{}`},
		{name: "not readable", stored: `{"debug_logs":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := stampConfig(t)
			if err := os.WriteFile(filepath.Join(cfg.ConfigDir, "config.json"), []byte(tc.stored), 0o600); err != nil {
				t.Fatal(err)
			}
			held, err := claimFolders(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer runtime.KeepAlive(held)
			logctl.SetDebug(!tc.want)
			t.Cleanup(func() { logctl.SetDebug(false) })

			if _, err := Build(t.Context(), cfg, nil); err == nil || !strings.Contains(err.Error(), "refusing to start") {
				t.Fatalf("Build over held folders = %v, want a refusal", err)
			}
			if got := logctl.Debug(); got != tc.want {
				t.Errorf("debug after a start with %s = %v, want %v", tc.stored, got, tc.want)
			}
		})
	}
}
