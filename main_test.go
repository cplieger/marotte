package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/composition"
	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/testsupport/testchild"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/web-terminal-engine/v6/osc52copy"
)

// TestMain runs runMain when invoked the way git invokes the helper, Docker the healthcheck or
// kiro-cli its clipboard tool, so the test drives the real argv dispatch.
func TestMain(m *testing.M) {
	if slices.Contains(osc52copy.Names(), filepath.Base(os.Args[0])) ||
		len(os.Args) > 1 && (os.Args[1] == forges.HelperCommand || os.Args[1] == composition.HealthCommand) {
		os.Exit(runMain())
	}
	os.Exit(testhome.Main(m))
}

// runHelperGet runs the built binary as git runs its credential helper for
// forge.test over cfgDir, and answers its stdout, its stderr and its error.
func runHelperGet(t *testing.T, cfgDir string) (stdout, stderr string, err error) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, forges.HelperCommand, "--config-dir", cfgDir, "get")
	cmd.Env = testchild.Env("MAROTTE_BUNDLED_TOOLS=" + filepath.Join(cfgDir, "absent.json"))
	cmd.Stdin = strings.NewReader("protocol=https\nhost=forge.test\n\n")
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	err = cmd.Run()
	return out.String(), diag.String(), err
}

// The helper branch dispatches before any boot work, so it writes no boot warning: over a config dir holding no
// store it answers nothing and exits 0.
func TestRunMain_HelperBranchWritesNoBootWarning(t *testing.T) {
	stdout, stderr, err := runHelperGet(t, t.TempDir())
	if err != nil || stderr != "" || stdout != "" {
		t.Errorf("marotte %s get with no store = %v, stdout %q, stderr %q; want exit 0 and nothing",
			forges.HelperCommand, err, stdout, stderr)
	}
}

// A running server holds the instance lock on its folders, so a healthcheck that took it, or did
// any other boot work, would be refused or would write into them.
func TestRunMain_HealthBranchProbesWhileTheServerHoldsItsFolders(t *testing.T) {
	cfgDir, home := t.TempDir(), t.TempDir()
	held, err := os.Open(cfgDir)
	if err != nil {
		t.Fatalf("Setup: open config dir: %v", err)
	}
	t.Cleanup(func() { _ = held.Close() })
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("Setup: lock config dir as a running server does: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, composition.HealthCommand)
	cmd.Env = testchild.Env(
		"LISTEN_ADDR="+srv.Listener.Addr().String(),
		"KIRO_CONFIG_DIR="+cfgDir,
		"MAROTTE_TOOLS_DIR="+filepath.Join(home, "tools"),
		"HOME="+home,
		"KIRO_HOME="+filepath.Join(home, ".kiro"),
		"MAROTTE_BUNDLED_TOOLS="+filepath.Join(home, "absent.json"),
	)
	var diag bytes.Buffer
	cmd.Stderr = &diag
	if err := cmd.Run(); err != nil {
		t.Errorf("marotte %s against a healthy server exited with %v; stderr %q", composition.HealthCommand, err, diag.String())
	}
	for _, dir := range []string{cfgDir, home} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		if len(entries) != 0 {
			t.Errorf("marotte %s wrote into %s: %v, want nothing", composition.HealthCommand, dir, entries)
		}
	}
}
