package bridge

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

// replyThenFake is a kiro-cli that answers initialize and runs after at once, with no gate between the reply and it.
func replyThenFake(t *testing.T, head, after string) string {
	t.Helper()
	script := "#!/bin/sh\n" + head + `while IFS= read -r line; do
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  if [ "$method" = initialize ]; then
    printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"serverInfo":{"name":"fake"}}}\n' "$id"
    ` + after + `
  elif [ -n "$id" ]; then
    printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
  fi
done
`
	path := filepath.Join(t.TempDir(), "reply-then-kiro-cli")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func awaitLine(t *testing.T, logs *capture.Recorder, line string) bool {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if logs.AttrContains("kiro-cli stderr", "line", line) {
			return true
		}
	}
	return false
}

// A crash line kiro-cli writes right after a successful initialize reply, before it exits, is the owner's crash trace:
// it is logged, and the exit is not reported as one before initialize, however the reap and the reply race.
func TestStart_ACrashLineRightAfterTheInitializeReplyIsLogged(t *testing.T) {
	const crash = "fatal: engine stopped"
	for i := range 10 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			logs := capture.Default(t)
			e := NewEngine(replyThenFake(t, "", "printf '"+crash+"\\n' >&2; exit 3"), t.TempDir())
			t.Cleanup(e.Stop)
			_ = e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()})
			awaitHoldEnd(t, &e.earlyStderr)
			if !awaitLine(t, logs, crash) {
				t.Errorf("logs = %q, want the crash line written after initialize answered", logs.Messages())
			}
			if logs.Contains(earlyExitMsg) {
				t.Errorf("logs = %q, want no %q after initialize answered", logs.Messages(), earlyExitMsg)
			}
		})
	}
}

// stderr kiro-cli writes only after it answered initialize is logged as written, and nothing is reported as written
// before initialize.
func TestStart_StderrWrittenOnlyAfterTheReplyIsNotCountedAsEarly(t *testing.T) {
	const late = "warn: written after the answer"
	logs := capture.Default(t)
	e := NewEngine(replyThenFake(t, "", "printf '"+late+"\\n' >&2"), t.TempDir())
	t.Cleanup(e.Stop)
	if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !awaitLine(t, logs, late) {
		t.Errorf("logs = %q, want the line written after initialize answered", logs.Messages())
	}
	if logs.Contains(earlyStderrMsg) {
		t.Errorf("logs = %q, want no %q when nothing was written before initialize", logs.Messages(), earlyStderrMsg)
	}
}

// The crash signatures the exit record names are read on kiro-cli's raw text: an operand the redactor hides can be a
// word of the signature, and a line the hold drops can still carry one. Every record carries the engine generation.
// Not parallel: it sets an environment variable.
func TestStart_ACrashSignatureIsReadOnTheRawLine(t *testing.T) {
	const oom = "FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory"
	t.Run("an operand the redactor hides", func(t *testing.T) {
		t.Setenv(nodeOptionsVar, "--conditions=memory")
		logs := capture.Default(t)
		e := NewEngine(replyThenFake(t, "", "printf '"+oom+"\\n' >&2"), t.TempDir(), WithGeneration(7))
		t.Cleanup(e.Stop)
		if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if !awaitLine(t, logs, "JavaScript heap out of") {
			t.Fatalf("logs = %q, want the heap line written after initialize answered", logs.Messages())
		}
		if !e.Exit().JSHeapOOM {
			t.Error("Exit().JSHeapOOM = false, want true for a heap line whose last word NODE_OPTIONS names")
		}
		if v, ok := logs.AttrValue("kiro-cli stderr", "generation"); !ok || v != "7" {
			t.Errorf("kiro-cli stderr generation = %q (%v), want 7", v, ok)
		}
	})
	t.Run("a line the hold boundary cuts", func(t *testing.T) {
		logs := capture.Default(t)
		dir := t.TempDir()
		later := "later line"
		steps := []string{"printf ' of memory\\n" + later + "\\n' >&2"}
		e := NewEngine(boundaryFake(t, "printf 'JavaScript heap out' >&2\n", steps, dir), t.TempDir(), WithGeneration(7))
		t.Cleanup(e.Stop)
		if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		runSteps(t, e, dir, len(steps))
		if !awaitLine(t, logs, later) {
			t.Fatalf("logs = %q, want the line written after initialize answered", logs.Messages())
		}
		if !e.Exit().JSHeapOOM {
			t.Error("Exit().JSHeapOOM = false, want true for a heap line begun before initialize answered")
		}
		if logs.AttrContains("kiro-cli stderr", "line", "heap") {
			t.Errorf("logs = %q, want the line begun before initialize unlogged", logs.Messages())
		}
		if v, ok := logs.AttrValue(earlyStderrMsg, "generation"); !ok || v != "7" {
			t.Errorf("%s generation = %q (%v), want 7", earlyStderrMsg, v, ok)
		}
	})
}

// A stderr read sampled while stdout held less than the whole reply proves that read, and what the pipe still held
// unread then, was written before the reply, however late the reader takes it; a sample taken once the reply was
// written proves nothing.
func TestEarlyStderr_ASampleBeforeTheReplyEndOrdersTheText(t *testing.T) {
	cases := map[string]struct {
		replyEnd int64
		want     []string
	}{
		"the reply ends past the sample": {replyEnd: 60, want: []string{"after the answer"}},
		"the reply ends before it":       {replyEnd: 40, want: []string{"pre", "backlog", "after the answer"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
			var emitted []string
			var h earlyStderr
			h.hold(r, fixedStdout{n: 50, ok: true}, 1)
			h.attach(stderrLines{emit: func(line string) { emitted = append(emitted, line) }})
			if _, err := w.WriteString("backlog\n"); err != nil {
				t.Fatal(err)
			}
			h.took([]byte("pre\n"))
			h.answer(tc.replyEnd)
			h.took([]byte("backlog\n"))
			h.took([]byte("after the answer\n"))
			if !slices.Equal(emitted, tc.want) {
				t.Errorf("emitted = %q, want %q", emitted, tc.want)
			}
		})
	}
}
