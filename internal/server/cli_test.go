package server

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport"
)

// Every settings, diagnostics and seed call runs the binary, so each carries KIRO_NO_AUTO_UPDATE=1 from kirorelease.SpawnEnv.
func TestExecCLIRunner_TurnsOffKiroCLISelfUpdate(t *testing.T) {
	cases := map[string]func() []string{
		"no overlay, as the unpinned runtime passes": nil,
		"an overlay that opts back in":               func() []string { return []string{"KIRO_NO_AUTO_UPDATE=0"} },
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			testsupport.EmptyEnv(t)
			cli, seen := testsupport.EnvRecorder(t, "KIRO_NO_AUTO_UPDATE")
			r := &execCLIRunner{cliPath: func() string { return cli }, env: env}
			if out, err := r.Run(t.Context(), "settings", "list"); err != nil {
				t.Fatalf("Run: %v: %s", err, out)
			}
			if got := seen(); got != "1" {
				t.Errorf("Run: kiro-cli saw KIRO_NO_AUTO_UPDATE %q, want 1", got)
			}
			if _, _, err := r.RunStdoutCapped(t.Context(), 1024, "--version"); err != nil {
				t.Fatalf("RunStdoutCapped: %v", err)
			}
			if got := seen(); got != "1" {
				t.Errorf("RunStdoutCapped: kiro-cli saw KIRO_NO_AUTO_UPDATE %q, want 1", got)
			}
		})
	}
}

// cwdRecorder is a fake kiro-cli that records the directory it ran in.
func cwdRecorder(t *testing.T) (path string, ranIn func() string) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "cwd")
	path = filepath.Join(dir, "kiro-cli")
	script := "#!/bin/sh\npwd -P > '" + out + "'\n"
	// Under ForkLock, so a concurrent fork cannot hold the file open for writing when it is executed (go.dev/issue/22315).
	syscall.ForkLock.RLock()
	err := os.WriteFile(path, []byte(script), 0o700) // #nosec G306 -- a fake kiro-cli must be executable
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	return path, func() string {
		b, err := os.ReadFile(out)
		if err != nil {
			return "never ran"
		}
		return strings.TrimSpace(string(b))
	}
}

// kiro-cli 3.5.0's `settings list` merges <cwd>/.kiro/settings/cli.json, so every spawn runs in
// the workspace, whichever option the caller passed first.
func TestExecCLIRunner_RunsInTheWorkspace(t *testing.T) {
	work := t.TempDir()
	want, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	cli, ranIn := cwdRecorder(t)
	resolve := func() string { return cli }
	cases := map[string][]Option{
		"workspace option after the binary":  {WithKiroCLI(resolve, nil), WithWorkDir(work)},
		"workspace option before the binary": {WithWorkDir(work), WithKiroCLI(resolve, nil)},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			s := New(opts...)
			if out, err := s.cliRunner.Run(t.Context(), "settings", "list"); err != nil {
				t.Fatalf("Run: %v: %s", err, out)
			}
			if got := ranIn(); got != want {
				t.Errorf("Run: kiro-cli ran in %q, want the workspace %q", got, want)
			}
			if _, _, err := s.cliRunner.RunStdoutCapped(t.Context(), 1024, settingsListArgs...); err != nil {
				t.Fatalf("RunStdoutCapped: %v", err)
			}
			if got := ranIn(); got != want {
				t.Errorf("RunStdoutCapped: kiro-cli ran in %q, want the workspace %q", got, want)
			}
		})
	}
}

// A relative workspace names no directory to run in, so kiro-cli keeps marotte's own.
func TestExecCLIRunner_ARelativeWorkspaceKeepsTheProcessDirectory(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	cli, ranIn := cwdRecorder(t)
	s := New(WithKiroCLI(func() string { return cli }, nil), WithWorkDir("workspace"))
	if out, err := s.cliRunner.Run(t.Context(), "settings", "list"); err != nil {
		t.Fatalf("Run: %v: %s", err, out)
	}
	if got := ranIn(); got != want {
		t.Errorf("kiro-cli ran in %q, want marotte's own %q", got, want)
	}
}
