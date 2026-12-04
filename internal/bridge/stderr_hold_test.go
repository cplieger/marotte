package bridge

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

const rejectedFlag = "--ghp_s3cr3t"

// echoFlagFake is a kiro-cli that writes its last argument to stderr, as kiro-cli quotes a flag it rejects, then
// exits, or answers initialize when serve is true.
func echoFlagFake(t *testing.T, serve bool) string {
	t.Helper()
	return stderrFake(t, `for a; do last=$a; done
echo "error: unexpected argument '$last' found" >&2
`, serve)
}

// echoNodeOptionsFake is a kiro-cli whose node quotes NODE_OPTIONS on stderr, as Node does for an option it rejects
// or a size it bounds.
func echoNodeOptionsFake(t *testing.T, serve bool) string {
	t.Helper()
	return stderrFake(t, "echo \"node: $NODE_OPTIONS is not allowed in NODE_OPTIONS\" >&2\n", serve)
}

// stderrFake is a kiro-cli that runs head, then exits 2, or answers initialize when serve is true.
func stderrFake(t *testing.T, head string, serve bool) string {
	t.Helper()
	tail := "exit 2\n"
	if serve {
		tail = `while IFS= read -r line; do
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  if [ "$method" = initialize ]; then
    printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"serverInfo":{"name":"fake"}}}\n' "$id"
  elif [ -n "$id" ]; then
    printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
  fi
done
`
	}
	script := "#!/bin/sh\n" + head + tail
	path := filepath.Join(t.TempDir(), "stderr-kiro-cli")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStart_AnExitBeforeInitializeWithOperatorFlagsLogsNoStderrText(t *testing.T) {
	logs := capture.Default(t)
	startExitingFake(t, echoFlagFake(t, false), []string{rejectedFlag})
	assertEarlyExitLogged(t, logs)
}

// Node quotes an option it rejects by name, so NODE_OPTIONS alone, with no operator flags and no heap limit, must not
// reach the log either. Not parallel: it sets an environment variable.
func TestStart_AnExitBeforeInitializeOverNodeOptionsLogsNoStderrText(t *testing.T) {
	t.Setenv(nodeOptionsVar, rejectedFlag+"Marker")
	logs := capture.Default(t)
	startExitingFake(t, echoNodeOptionsFake(t, false), nil)
	assertEarlyExitLogged(t, logs)
}

func startExitingFake(t *testing.T, cli string, extraArgs []string) {
	t.Helper()
	e := NewEngine(cli, t.TempDir())
	t.Cleanup(e.Stop)
	if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background(), ExtraArgs: extraArgs}); err == nil {
		t.Fatal("Start over a kiro-cli that exits = nil, want an error")
	}
}

func assertEarlyExitLogged(t *testing.T, logs *capture.Recorder) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !logs.Contains(earlyExitMsg) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !logs.Contains(earlyExitMsg) || !strings.Contains(earlyExitMsg, nodeOptionsVar) {
		t.Errorf("logs = %q, want %q naming %s", logs.Messages(), earlyExitMsg, nodeOptionsVar)
	}
	if v, ok := logs.AttrValue(earlyExitMsg, "stderr_bytes"); !ok || v == "0" {
		t.Errorf("stderr_bytes = %q (%v), want the held byte count", v, ok)
	}
	if v, ok := logs.AttrValue(earlyExitMsg, "status"); !ok || v != "exit_code=2" {
		t.Errorf("status = %q (%v), want exit_code=2", v, ok)
	}
	assertNoStderrText(t, logs)
}

func assertNoStderrText(t *testing.T, logs *capture.Recorder) {
	t.Helper()
	for _, r := range logs.Records() {
		text := r.Message
		r.Attrs(func(a slog.Attr) bool {
			text += " " + a.Value.String()
			return true
		})
		if strings.Contains(text, "s3cr3t") || strings.Contains(text, "unexpected argument") {
			t.Errorf("stderr text from before initialize reached the log: %s", text)
		}
	}
}

// Text written before initialize may quote an operator flag or NODE_OPTIONS even when kiro-cli goes on to start (Node
// warns an out-of-bounds size and runs), so it is counted, never logged. Not parallel: it sets an environment
// variable.
func TestStart_StderrBeforeInitializeIsCountedNotLogged(t *testing.T) {
	cases := map[string]struct {
		cli         func(*testing.T, bool) string
		nodeOptions string
		extraArgs   []string
	}{
		"operator flag":       {cli: echoFlagFake, extraArgs: []string{"-v"}},
		"node options":        {cli: echoNodeOptionsFake, nodeOptions: "--require=ghp_s3cr3t"},
		"out-of-bounds value": {cli: echoNodeOptionsFake, nodeOptions: "--max-old-space-size=18446744073709551615 --ghp_s3cr3t"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if tc.nodeOptions != "" {
				t.Setenv(nodeOptionsVar, tc.nodeOptions)
			}
			logs := capture.Default(t)
			e := NewEngine(tc.cli(t, true), t.TempDir())
			t.Cleanup(e.Stop)
			if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background(), ExtraArgs: tc.extraArgs}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_lines"); !ok || v != "1" {
				t.Errorf("stderr_lines = %q (%v), want 1 (logs %q)", v, ok, logs.Messages())
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v == "0" {
				t.Errorf("stderr_bytes = %q (%v), want the held byte count", v, ok)
			}
			if logs.Contains(earlyExitMsg) {
				t.Error("an engine that initialized logged the early-exit message")
			}
			if logs.Contains("kiro-cli stderr") {
				t.Errorf("logs = %q, want no stderr line from before initialize", logs.Messages())
			}
			assertNoStderrText(t, logs)
		})
	}
}

// A stop marotte starts before initialize (a cancelled Start, a handshake timeout, a shutdown during boot) is not
// kiro-cli failing on its inputs, so it must not send the operator to them; what was held is still only counted, and a
// silent kiro-cli logs nothing.
func TestStart_AStopBeforeInitializeLogsCountsNotAnEarlyExit(t *testing.T) {
	cases := map[string]struct {
		head      string
		wantLines string
	}{
		"stderr written": {head: "echo \"error: unexpected argument '" + rejectedFlag + "' found\" >&2\nexec sleep 30\n", wantLines: "1"},
		"silent":         {head: "exec sleep 30\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			setStdinEOFGrace(t, 50*time.Millisecond)
			setTeardownGrace(t, 50*time.Millisecond)
			logs := capture.Default(t)
			e := NewEngine(stderrFake(t, tc.head, false), t.TempDir())
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			if err := e.Start(ctx, &marotte.EngineOpts{Lifetime: context.Background()}); err == nil {
				t.Fatal("Start over a kiro-cli that never answers, with a cancelled ctx = nil, want an error")
			}
			e.Stop()
			awaitHoldEnd(t, &e.earlyStderr)
			if tc.wantLines == "" {
				if logs.Contains(earlyStderrMsg) {
					t.Errorf("logs = %q, want no %q from a kiro-cli that wrote nothing", logs.Messages(), earlyStderrMsg)
				}
			} else if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_lines"); !ok || v != tc.wantLines {
				t.Errorf("stderr_lines = %q (%v), want %s (logs %q)", v, ok, tc.wantLines, logs.Messages())
			}
			if logs.Contains(earlyExitMsg) {
				t.Errorf("logs = %q, want no %q for a stop marotte started", logs.Messages(), earlyExitMsg)
			}
			assertNoStderrText(t, logs)
		})
	}
}

// awaitHoldEnd waits for both the stderr drain and the reap, after which the hold has logged all it ever will.
func awaitHoldEnd(t *testing.T, h *earlyStderr) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		h.mu.Lock()
		done := h.drained && h.reaped
		h.mu.Unlock()
		if done {
			return
		}
	}
	t.Fatal("the stderr hold never saw both the drain and the reap")
}

// A malformed NODE_OPTIONS refuses the start before kiro-cli runs, with or without a heap limit, so Node never echoes
// the option. Not parallel: it sets an environment variable.
func TestStart_AMalformedNodeOptionsRefusesTheStartBeforeSpawning(t *testing.T) {
	for name, heap := range map[string]int{"heap limit": 1024, "no heap limit": 0} {
		t.Run(name, func(t *testing.T) { startOverMalformedNodeOptions(t, heap) })
	}
}

func startOverMalformedNodeOptions(t *testing.T, heapMiB int) {
	const inherited = `--max-old-space-size=ghp_s3cr3t`
	t.Setenv(nodeOptionsVar, inherited)
	logs := capture.Default(t)
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	script := "#!/bin/sh\ntouch '" + ran + "'\necho \"node: invalid value: $NODE_OPTIONS\" >&2\nexit 9\n"
	cli := filepath.Join(dir, "kiro-cli")
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(cli, dir)
	t.Cleanup(e.Stop)
	err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background(), HeapMiB: heapMiB})
	if err == nil {
		t.Fatalf("Start over a malformed NODE_OPTIONS with HeapMiB %d = nil, want a refusal", heapMiB)
	}
	if !strings.Contains(err.Error(), nodeOptionsVar) || strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("Start() error = %q, want it to name %s without its value", err, nodeOptionsVar)
	}
	time.Sleep(100 * time.Millisecond)
	if _, statErr := os.Stat(ran); statErr == nil {
		t.Error("kiro-cli was spawned over a malformed NODE_OPTIONS")
	}
	if logs.AttrContains("kiro-cli stderr", "line", "s3cr3t") {
		t.Error("Node's echo of NODE_OPTIONS reached the log")
	}
}
