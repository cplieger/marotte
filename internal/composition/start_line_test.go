package composition

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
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
	for _, want := range []string{"lifecycle.app.started", "app=marotte", "version=" + version.Build} {
		if !strings.Contains(first, want) {
			t.Errorf("first log line of a refused start = %q, want it to hold %q", first, want)
		}
	}
}
