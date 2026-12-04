package bridge

import (
	"context"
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
	script := "#!/bin/sh\nfor a; do last=$a; done\necho \"error: unexpected argument '$last' found\" >&2\n" + tail
	path := filepath.Join(t.TempDir(), "echo-flag-kiro-cli")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStart_AnExitBeforeInitializeWithOperatorFlagsLogsNoStderrText(t *testing.T) {
	logs := capture.Default(t)
	e := NewEngine(echoFlagFake(t, false), t.TempDir())
	t.Cleanup(e.Stop)
	if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background(), ExtraArgs: []string{rejectedFlag}}); err == nil {
		t.Fatal("Start over a kiro-cli that exits = nil, want an error")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !logs.Contains(earlyExitMsg) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !logs.Contains(earlyExitMsg) {
		t.Errorf("logs = %q, want %q", logs.Messages(), earlyExitMsg)
	}
	if v, ok := logs.AttrValue(earlyExitMsg, "stderr_bytes"); !ok || v == "0" {
		t.Errorf("stderr_bytes = %q (%v), want the held byte count", v, ok)
	}
	if logs.Contains("kiro-cli stderr") || logs.AttrContains("kiro-cli stderr", "line", "s3cr3t") {
		t.Error("kiro-cli's stderr line reached the log before initialize, quoting the operator flag")
	}
}

func TestStart_HeldStderrIsReleasedOnceInitializeAnswers(t *testing.T) {
	logs := capture.Default(t)
	e := NewEngine(echoFlagFake(t, true), t.TempDir())
	t.Cleanup(e.Stop)
	if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background(), ExtraArgs: []string{"-v"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !logs.AttrContains("kiro-cli stderr", "line", "unexpected argument '-v'") {
		t.Errorf("logs = %q, want the held stderr line once initialize answered", logs.Messages())
	}
	if strings.Contains(strings.Join(logs.Messages(), "\n"), earlyExitMsg) {
		t.Error("an engine that initialized logged the early-exit message")
	}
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
