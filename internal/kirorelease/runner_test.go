package kirorelease

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/testsupport/pidfile"
)

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

// TestRunner_RunStdoutCapped_SeparatesStderr verifies the production
// runner captures STDOUT only and does not merge stderr into the result.
func TestRunner_RunStdoutCapped_SeparatesStderr(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	r := &Runner{Path: func() string { return sh }}
	out, truncated, err := r.RunStdoutCapped(t.Context(), 1024, "-c", "printf OUT; printf ERRLINE 1>&2")
	if err != nil {
		t.Fatalf("RunStdoutCapped: %v", err)
	}
	if truncated {
		t.Errorf("truncated = true, want false for tiny output")
	}
	if string(out) != "OUT" {
		t.Errorf("stdout = %q, want %q (stderr must not be merged)", out, "OUT")
	}
	if strings.Contains(string(out), "ERRLINE") {
		t.Errorf("stderr leaked into stdout: %q", out)
	}
}

// TestRunner_RunStdoutCapped_Truncates verifies the production runner
// caps stdout and reports truncation.
func TestRunner_RunStdoutCapped_Truncates(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	r := &Runner{Path: func() string { return sh }}
	out, truncated, err := r.RunStdoutCapped(t.Context(), 10, "-c", "printf ABCDEFGHIJKLMNOPQRST")
	if err != nil {
		t.Fatalf("RunStdoutCapped: %v", err)
	}
	if !truncated {
		t.Errorf("truncated = false, want true (20 bytes into a 10-byte cap)")
	}
	if string(out) != "ABCDEFGHIJ" {
		t.Errorf("out = %q, want prefix %q", out, "ABCDEFGHIJ")
	}
}

// Run keeps the first outputCap bytes of a command's combined output: a byte written after the cap is gone.
func TestRunner_Run_CapsTheOutput(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	r := &Runner{Path: func() string { return sh }}
	out, err := r.Run(t.Context(), "-c", "head -c "+strconv.Itoa(outputCap*2)+" /dev/zero; printf E 1>&2")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out) != outputCap || bytes.Contains(out, []byte("E")) {
		t.Errorf("len(out) = %d, holds the late E %v; want the first %d bytes only", len(out), bytes.Contains(out, []byte("E")), outputCap)
	}
}

// A failed Run counts every byte kiro-cli wrote, past the capture cap and for a silent run alike.
func TestRunner_Run_AFailureCountsTheBytesWritten(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	r := &Runner{Path: func() string { return sh }}
	for name, tc := range map[string]struct {
		script string
		want   int
	}{
		"silent":    {script: "exit 3", want: 0},
		"multiline": {script: `printf 'one\ntwo\n' 1>&2; exit 3`, want: 8},
		"over cap":  {script: "head -c " + strconv.Itoa(outputCap+8*1024) + " /dev/zero; exit 3", want: outputCap + 8*1024},
	} {
		out, err := r.Run(t.Context(), "-c", tc.script)
		if err == nil {
			t.Fatalf("%s: Run succeeded, want exit 3", name)
		}
		if got := OutputBytes(err, out); got != tc.want {
			t.Errorf("%s: OutputBytes = %d, want %d (captured %d)", name, got, tc.want, len(out))
		}
	}
}

// A call with no arguments logs its captured stderr under a fixed label, and does not panic.
func TestRunner_RunStdoutCapped_AZeroArgumentCallLogsAFixedLabel(t *testing.T) {
	dir := t.TempDir()
	cli := filepath.Join(dir, "kiro-cli")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nprintf ERRLINE 1>&2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	logs := captureLogs(t)
	r := &Runner{Path: func() string { return cli }}
	if _, _, err := r.RunStdoutCapped(t.Context(), 1024); err != nil {
		t.Fatalf("RunStdoutCapped: %v", err)
	}
	if got := logs.String(); !strings.Contains(got, `command="(no verb)"`) || !strings.Contains(got, "bytes=7") {
		t.Errorf("log = %s, want the fixed label and the stderr byte count", got)
	}
}

// TestRunner_RunStdoutCapped_LogsCapturedStderr pins that captured stderr is logged,
// and that an empty stderr logs nothing. Not parallel: it swaps the slog default.
func TestRunner_RunStdoutCapped_LogsCapturedStderr(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	r := &Runner{Path: func() string { return sh }}

	t.Run("stderr_is_counted_never_logged", func(t *testing.T) {
		logs := captureLogs(t)
		if _, _, err := r.RunStdoutCapped(t.Context(), 1024, "-c", "printf OUT; printf ERRLINE 1>&2"); err != nil {
			t.Fatalf("RunStdoutCapped: %v", err)
		}
		if !strings.Contains(logs.String(), "bytes=7") || strings.Contains(logs.String(), "ERRLINE") {
			t.Errorf("log = %s, want stderr's byte count and none of its text", logs.String())
		}
	})

	t.Run("a_silent_run_logs_nothing", func(t *testing.T) {
		logs := captureLogs(t)
		if _, _, err := r.RunStdoutCapped(t.Context(), 1024, "-c", "printf OUT"); err != nil {
			t.Fatalf("RunStdoutCapped: %v", err)
		}
		if strings.Contains(logs.String(), "cli stderr captured") {
			t.Errorf("a run with no stderr logged a capture:\n%s", logs.String())
		}
	})
}

// TestRunner_DeadlineKillsTheWholeSession: a kiro-cli call can fork, so the fake CLI
// forks a child that holds the output pipe; the deadline must end the call and the child.
func TestRunner_DeadlineKillsTheWholeSession(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	r := &Runner{Path: func() string { return sh }}
	cases := map[string]func(ctx context.Context, script string) error{
		"Run": func(ctx context.Context, script string) error {
			_, err := r.Run(ctx, "-c", script)
			return err
		},
		"RunStdoutCapped": func(ctx context.Context, script string) error {
			_, _, err := r.RunStdoutCapped(ctx, 1024, "-c", script)
			return err
		},
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "child.pid")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- call(ctx, `sleep 30 &
echo $! > "`+pidFile+`.tmp"
mv "`+pidFile+`.tmp" "`+pidFile+`"
sleep 30`)
			}()
			// A fixed deadline can kill the fake CLI between its fork and its record, leaving
			// the child unknown, so the context ends only once the child is recorded.
			child := pidfile.Await(t, pidFile)
			t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
			cancel()
			start := time.Now()
			err := <-done
			elapsed := time.Since(start)
			if err == nil {
				t.Error("a call past its context's end returned nil")
			}
			if limit := waitDelay + time.Second; elapsed > limit {
				t.Errorf("the call returned after %s, want under %s: the forked child held the pipe", elapsed, limit)
			}
			gone := time.Now().Add(2 * time.Second)
			for processAlive(child) {
				if !time.Now().Before(gone) {
					t.Fatalf("the forked child %d outlived the deadline", child)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

// processAlive treats a zombie as dead: an orphan waits on PID 1 to reap it.
func processAlive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] != 'Z'
}

// TestRunner_AppliesTheEnvironmentOverlay pins that the resolver's names reach the
// child and land LAST, so an inherited value of the same name loses.
func TestRunner_AppliesTheEnvironmentOverlay(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	t.Setenv("MAROTTE_OVERLAY_PROBE", "inherited")
	r := &Runner{
		Path: func() string { return sh },
		Env:  func() []string { return []string{"MAROTTE_OVERLAY_PROBE=overlaid"} },
	}

	out, _, err := r.RunStdoutCapped(t.Context(), 1024, "-c", `printf %s "$MAROTTE_OVERLAY_PROBE"`)
	if err != nil {
		t.Fatalf("RunStdoutCapped: %v", err)
	}
	if got := string(out); got != "overlaid" {
		t.Errorf("child read MAROTTE_OVERLAY_PROBE=%q, want %q: the overlay has to reach the "+
			"spawn and has to win over an inherited value of the same name", got, "overlaid")
	}
}

// TestRunner_NoOverlayInheritsTheParentEnvironment pins that a nil resolver does not
// blank the child's environment.
func TestRunner_NoOverlayInheritsTheParentEnvironment(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	t.Setenv("MAROTTE_OVERLAY_PROBE", "inherited")
	r := &Runner{Path: func() string { return sh }}

	out, _, err := r.RunStdoutCapped(t.Context(), 1024, "-c", `printf %s "$MAROTTE_OVERLAY_PROBE"`)
	if err != nil {
		t.Fatalf("RunStdoutCapped: %v", err)
	}
	if got := string(out); got != "inherited" {
		t.Errorf("child read MAROTTE_OVERLAY_PROBE=%q, want %q", got, "inherited")
	}
	// Guard the premise: the variable must have reached the test process.
	if os.Getenv("MAROTTE_OVERLAY_PROBE") != "inherited" {
		t.Fatal("Setup: the probe variable is not set in the test process")
	}
}

// Every settings, diagnostics and seed call runs the binary, so each carries KIRO_NO_AUTO_UPDATE=1 from SpawnEnv.
func TestRunner_TurnsOffKiroCLISelfUpdate(t *testing.T) {
	cases := map[string]func() []string{
		"no overlay, as the unpinned runtime passes": nil,
		"an overlay that opts back in":               func() []string { return []string{"KIRO_NO_AUTO_UPDATE=0"} },
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			testsupport.EmptyEnv(t)
			cli, seen := testsupport.EnvRecorder(t, "KIRO_NO_AUTO_UPDATE")
			r := &Runner{Path: func() string { return cli }, Env: env}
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

// kiro-cli's `settings list` merges <cwd>/.kiro/settings/cli.json, so an absolute Dir is where every spawn runs.
func TestRunner_RunsInTheDir(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	work := t.TempDir()
	want, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Path: func() string { return sh }, Dir: func() string { return work }}
	if out, err := r.Run(t.Context(), "-c", "pwd -P"); err != nil || strings.TrimSpace(string(out)) != want {
		t.Errorf("Run ran in %q (err %v), want %q", strings.TrimSpace(string(out)), err, want)
	}
	if out, _, err := r.RunStdoutCapped(t.Context(), 1024, "-c", "pwd -P"); err != nil || strings.TrimSpace(string(out)) != want {
		t.Errorf("RunStdoutCapped ran in %q (err %v), want %q", strings.TrimSpace(string(out)), err, want)
	}
}

// A relative Dir names no directory to run in, so kiro-cli keeps marotte's own.
func TestRunner_ARelativeDirKeepsTheProcessDirectory(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Path: func() string { return sh }, Dir: func() string { return "workspace" }}
	if out, err := r.Run(t.Context(), "-c", "pwd -P"); err != nil || strings.TrimSpace(string(out)) != want {
		t.Errorf("Run ran in %q (err %v), want marotte's own %q", strings.TrimSpace(string(out)), err, want)
	}
}

// A one-shot kiro-cli command inherits the screened environment, and Allow passes a screened name through.
func TestRunner_ScreensCredentialShapedNames(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	t.Setenv(KiroAPIKeyVar, "k-leak")
	for name, tc := range map[string]struct {
		allow EnvAllow
		want  string
	}{
		"no allowlist":             {want: ""},
		"the key is allowlisted":   {allow: func(name string) bool { return name == KiroAPIKeyVar }, want: "k-leak"},
		"another name allowlisted": {allow: func(name string) bool { return name == "GH_TOKEN" }, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := &Runner{Path: func() string { return sh }, Allow: tc.allow}
			out, err := r.Run(t.Context(), "-c", `printf %s "$`+KiroAPIKeyVar+`"`)
			if err != nil {
				t.Fatalf("Run: %v: %s", err, out)
			}
			if got := string(out); got != tc.want {
				t.Errorf("kiro-cli saw %s=%q, want %q", KiroAPIKeyVar, got, tc.want)
			}
		})
	}
}

// kiro-cli exiting 0 with a child left behind did its work: both runs answer what it wrote.
func TestRunner_ALeftoverChildIsNoFailure(t *testing.T) {
	r := Runner{Path: func() string { return "/bin/sh" }}
	for name, run := range map[string]func(args ...string) ([]byte, error){
		"Run": func(args ...string) ([]byte, error) { return r.Run(t.Context(), args...) },
		"RunStdoutCapped": func(args ...string) ([]byte, error) {
			out, _, err := r.RunStdoutCapped(t.Context(), 100, args...)
			return out, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "child.pid")
			out, err := run("-c", `echo done; sleep 60 & echo $! > "`+pidFile+`"`)
			child := pidfile.Await(t, pidFile)
			t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
			if err != nil || string(out) != "done\n" {
				t.Errorf("%s = %q, %v, want its output and no error", name, out, err)
			}
		})
	}
}
