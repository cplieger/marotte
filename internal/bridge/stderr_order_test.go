package bridge

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

// replyThenFake is a kiro-cli that runs before, answers initialize and runs after, with no gate between them.
func replyThenFake(t *testing.T, before, after string) string {
	t.Helper()
	script := "#!/bin/sh\n" + `while IFS= read -r line; do
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  if [ "$method" = initialize ]; then
    ` + before + `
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

// awaitLine waits for the fixed record of a forwarded stderr line: its byte count, never its text.
func awaitLine(t *testing.T, logs *capture.Recorder, line string) bool {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if loggedLineOf(logs, line) {
			return true
		}
	}
	return false
}

// loggedLineOf reports whether a "kiro-cli stderr" record counts line's bytes.
func loggedLineOf(logs *capture.Recorder, line string) bool {
	want := strconv.Itoa(len(line))
	for _, r := range logs.Records() {
		if r.Message != "kiro-cli stderr" {
			continue
		}
		found := false
		r.Attrs(func(a slog.Attr) bool {
			found = a.Key == "bytes" && a.Value.String() == want
			return !found
		})
		if found {
			return true
		}
	}
	return false
}

func awaitMessage(t *testing.T, logs *capture.Recorder, msg string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !logs.Contains(msg) && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
}

// A line kiro-cli writes immediately before its initialize reply is usually read only after the reply; it is counted,
// never logged.
func TestStart_StderrWrittenJustBeforeTheReplyIsNotLogged(t *testing.T) {
	const marker = "review-marker before the reply"
	for i := range 40 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			logs := capture.Default(t)
			e := NewEngine(replyThenFake(t, "printf '"+marker+"\\n' >&2", ""), t.TempDir())
			t.Cleanup(e.Stop)
			if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			awaitMessage(t, logs, earlyStderrMsg)
			if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v != strconv.Itoa(len(marker)+1) {
				t.Errorf("stderr_bytes = %q (%v), want %d (logs %q)", v, ok, len(marker)+1, logs.Messages())
			}
			assertNoStderrText(t, logs, "review-marker")
		})
	}
}

// A crash line kiro-cli writes after marotte dispatched a successful initialize reply, before it exits, is the owner's
// crash trace: it is logged, and the exit is not reported as one before initialize.
func TestStart_ACrashLineRightAfterTheInitializeReplyIsLogged(t *testing.T) {
	const crash = "fatal: engine stopped"
	for i := range 10 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			logs := capture.Default(t)
			dir := t.TempDir()
			e := NewEngine(boundaryFake(t, "", []string{"printf '" + crash + "\\n' >&2; kill $$"}, dir), t.TempDir())
			t.Cleanup(e.Stop)
			if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "gate.0"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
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

// stderr kiro-cli writes only after marotte dispatched the initialize reply is logged as written, and nothing is
// reported as written before initialize.
func TestStart_StderrWrittenOnlyAfterTheReplyIsNotCountedAsEarly(t *testing.T) {
	const late = "warn: written after the answer"
	logs := capture.Default(t)
	dir := t.TempDir()
	steps := []string{"printf '" + late + "\\n' >&2"}
	e := NewEngine(boundaryFake(t, "", steps, dir), t.TempDir())
	t.Cleanup(e.Stop)
	if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	runSteps(t, e, dir, len(steps))
	if !awaitLine(t, logs, late) {
		t.Errorf("logs = %q, want the line written after initialize answered", logs.Messages())
	}
	if logs.Contains(earlyStderrMsg) {
		t.Errorf("logs = %q, want no %q when nothing was written before initialize", logs.Messages(), earlyStderrMsg)
	}
}

// The crash signatures the exit record names are read on kiro-cli's raw text: a word of the signature can be an
// operand NODE_OPTIONS names, and a line the hold hides can still carry one. Every record carries the engine generation.
// Not parallel: it sets an environment variable.
func TestStart_ACrashSignatureIsReadOnTheRawLine(t *testing.T) {
	const oom = "FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory"
	t.Run("an operand NODE_OPTIONS names", func(t *testing.T) {
		t.Setenv(nodeOptionsVar, "--conditions=memory")
		logs := capture.Default(t)
		dir := t.TempDir()
		steps := []string{"printf '" + oom + "\\n' >&2"}
		e := NewEngine(boundaryFake(t, "", steps, dir), t.TempDir(), WithGeneration(7))
		t.Cleanup(e.Stop)
		if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		runSteps(t, e, dir, len(steps))
		if !awaitLine(t, logs, oom) {
			t.Fatalf("logs = %q, want the heap line written after initialize answered", logs.Messages())
		}
		if e.Exit().StderrCause != stderrJSHeapOOM {
			t.Error("Exit().StderrCause is not js_heap_oom for a heap line whose last word NODE_OPTIONS names")
		}
		if v, ok := logs.AttrValue("kiro-cli stderr", "generation"); !ok || v != "7" {
			t.Errorf("kiro-cli stderr generation = %q (%v), want 7", v, ok)
		}
	})
	t.Run("a line written with the reply", func(t *testing.T) {
		logs := capture.Default(t)
		e := NewEngine(replyThenFake(t, "printf '"+oom+"\\n' >&2", "exit 3"), t.TempDir(), WithGeneration(7))
		t.Cleanup(e.Stop)
		_ = e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()})
		awaitHoldEnd(t, &e.earlyStderr)
		awaitMessage(t, logs, earlyStderrMsg)
		if e.Exit().StderrCause != stderrJSHeapOOM {
			t.Error("Exit().StderrCause is not js_heap_oom for a heap line written with the reply")
		}
		assertNoStderrText(t, logs, "heap")
		if logs.Contains(earlyExitMsg) {
			t.Errorf("logs = %q, want no %q after initialize answered", logs.Messages(), earlyExitMsg)
		}
		if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v != strconv.Itoa(len(oom)+1) {
			t.Errorf("stderr_bytes = %q (%v), want %d", v, ok, len(oom)+1)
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
		if e.Exit().StderrCause != stderrJSHeapOOM {
			t.Error("Exit().StderrCause is not js_heap_oom for a heap line begun before initialize answered")
		}
		assertNoStderrText(t, logs, "heap")
		if v, ok := logs.AttrValue(earlyStderrMsg, "generation"); !ok || v != "7" {
			t.Errorf("%s generation = %q (%v), want 7", earlyStderrMsg, v, ok)
		}
	})
}

// pipeHold is a hold over a real stderr pipe, recording what it forwards; send writes s and routes one read of it.
func pipeHold(t *testing.T) (h *earlyStderr, w *os.File, send func(string), emitted *[]string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	h, emitted = &earlyStderr{}, &[]string{}
	h.hold(r, 1)
	h.attach(stderrLines{emit: func(line string, _ int) { *emitted = append(*emitted, line) }})
	read := h.reader(r)
	send = func(s string) {
		if _, err := w.WriteString(s); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 64)
		n, err := read(buf)
		if err != nil {
			t.Fatal(err)
		}
		h.took(buf[:n])
	}
	return h, w, send, emitted
}

// Every stderr byte written before answer ran is counted and hidden, whether it was routed before the answer, read but
// not yet routed, or still unread in the pipe; only bytes written after it are forwarded.
func TestEarlyStderr_TextWrittenBeforeTheAnswerStaysUnlogged(t *testing.T) {
	cases := map[string]func(t *testing.T, h *earlyStderr, w *os.File, send func(string)){
		"read before the answer": func(t *testing.T, h *earlyStderr, _ *os.File, send func(string)) {
			send("pre\n")
			h.answer()
		},
		"unread at the answer": func(t *testing.T, h *earlyStderr, w *os.File, send func(string)) {
			if _, err := w.WriteString("pre\n"); err != nil {
				t.Fatal(err)
			}
			h.answer()
			send("")
		},
		"read but not yet routed at the answer": func(t *testing.T, h *earlyStderr, w *os.File, _ func(string)) {
			if _, err := w.WriteString("pre\n"); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 64)
			n, err := h.readPipe(buf)
			if err != nil {
				t.Fatal(err)
			}
			h.answer()
			h.took(buf[:n])
		},
	}
	for name, before := range cases {
		t.Run(name, func(t *testing.T) {
			logs := capture.Default(t)
			h, w, send, emitted := pipeHold(t)
			before(t, h, w, send)
			send("after the answer\n")
			if !slices.Equal(*emitted, []string{"after the answer"}) {
				t.Errorf("emitted = %q, want only the line written after the answer", *emitted)
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v != "4" {
				t.Errorf("stderr_bytes = %q (%v), want 4", v, ok)
			}
		})
	}
}
