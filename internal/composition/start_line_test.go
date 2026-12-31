package composition

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/logctl"
	"github.com/cplieger/marotte/internal/store"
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

func TestBuild_TakesTheDebugLevelFromTheSettings(t *testing.T) {
	for _, tc := range []struct {
		name, general string
		want          bool
	}{
		{name: "on", general: `{"debug_logs":true}`, want: true},
		{name: "off", general: `{"debug_logs":false}`},
		{name: "not stored"},
		{name: "not readable", general: `{"debug_logs":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := stampConfig(t)
			if tc.general != "" {
				storeSection(t, cfg.ConfigDir, "general", tc.general)
			}
			logctl.SetDebug(!tc.want)
			t.Cleanup(func() { logctl.SetDebug(false) })

			app, err := Build(t.Context(), cfg, fstest.MapFS{"static/index.html": {Data: []byte("x")}})
			if err != nil {
				t.Fatal(err)
			}
			defer app.Shutdown()
			if got := logctl.Debug(); got != tc.want {
				t.Errorf("debug after a start with %s = %v, want %v", tc.general, got, tc.want)
			}
		})
	}
}

// storeSection puts a section into the marotte.db of configDir, making both, as an earlier start left it.
func storeSection(t *testing.T, configDir, section, body string) {
	t.Helper()
	db, err := store.Open(t.Context(), configDir, "test", setupParts...)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Setup().Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `insert or replace into settings_sections values(?, ?, 'tag', '', '', 'x', 1, null)`, section, body)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
}
