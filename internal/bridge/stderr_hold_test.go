package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

const rejectedFlag = "--ghp_s3cr3t"

// echoFlagFake is a kiro-cli that writes its last argument to stderr, as kiro-cli quotes a flag it rejects, then
// exits, or answers initialize when serve is true.
func echoFlagFake(t *testing.T, serve bool) string {
	t.Helper()
	return stderrFake(t, `for a; do last=$a; done
say "error: unexpected argument '$last' found"
`, serve)
}

// echoNodeOptionsFake is a kiro-cli whose node quotes NODE_OPTIONS on stderr, as Node does for an option it rejects
// or a size it bounds.
func echoNodeOptionsFake(t *testing.T, serve bool) string {
	t.Helper()
	return stderrFake(t, "say \"node: $NODE_OPTIONS is not allowed in NODE_OPTIONS\"\n", serve)
}

// realNodeFake is a kiro-cli whose node is the real one, so its stderr is what Node writes for the NODE_OPTIONS it
// inherits; it then serves.
func realNodeFake(t *testing.T, serve bool) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	return stderrFake(t, "'"+node+"' -e 1 2>>\"$W\"; cat \"$W\" >&2\n", serve)
}

// stderrFake is a kiro-cli that runs head, then exits 2, or answers initialize when serve is true. head's say writes a
// line to stderr and records it in the file writtenOf reads, so a test compares exact raw totals.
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
	dir := t.TempDir()
	script := "#!/bin/sh\nW='" + filepath.Join(dir, "written") + "'\nsay() { printf '%s\\n' \"$1\" | tee -a \"$W\" >&2; }\n" + head + tail
	path := filepath.Join(dir, "stderr-kiro-cli")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// writtenOf is what the stderrFake at cli wrote to stderr through say: raw bytes and lines, a cut last line counting.
func writtenOf(t *testing.T, cli string) (n, lines int) {
	t.Helper()
	b, err := readWritten(cli)
	if err != nil {
		t.Fatal(err)
	}
	lines = bytes.Count(b, []byte{'\n'})
	if len(b) > 0 && b[len(b)-1] != '\n' {
		lines++
	}
	return len(b), lines
}

func readWritten(cli string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(cli), "written"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// argvFake is a kiro-cli that records its arguments one per line, then refuses its last flag by name, any =value
// dropped, as kiro-cli refuses an argument it does not know, and exits 2.
func argvFake(t *testing.T) string {
	t.Helper()
	return stderrFake(t, `printf '%s\n' "$@" > "${W%/*}/argv"
for a; do last=${a%%=*}; done
say "error: unexpected argument '$last' found"
`, false)
}

// Untrusted reaches the spawned argv as exactly one --workspace-trust=untrusted, and only kiro-cli's refusal of that
// flag names its cause: a refused typo among the operator's flags names none.
func TestStart_UntrustedReachesTheArgvAndOnlyItsRefusalNamesTheCause(t *testing.T) {
	cases := map[string]struct {
		cause     stderrCause
		extra     []string
		flags     int
		untrusted bool
	}{
		"untrusted, refused by an older kiro-cli": {untrusted: true, flags: 1, cause: stderrWorkspaceTrustRefused},
		"untrusted, an operator typo refused":     {untrusted: true, extra: []string{"--bogus"}, flags: 1},
		"trusted":                                 {},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_ = capture.Default(t)
			cli := argvFake(t)
			e := NewEngine(cli, t.TempDir())
			t.Cleanup(e.Stop)
			opts := &marotte.EngineOpts{Lifetime: context.Background(), Untrusted: tc.untrusted, ExtraArgs: tc.extra}
			if err := e.Start(context.Background(), opts); err == nil {
				t.Fatal("Start over a kiro-cli that exits = nil, want an error")
			}
			e.Stop()
			<-e.Done()
			raw, err := os.ReadFile(filepath.Join(filepath.Dir(cli), "argv"))
			if err != nil {
				t.Fatal(err)
			}
			argv := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
			trust, exact := 0, 0
			for _, a := range argv {
				if strings.HasPrefix(a, workspaceTrustFlag) {
					trust++
				}
				if a == workspaceTrustFlag+"=untrusted" {
					exact++
				}
			}
			if trust != tc.flags || exact != tc.flags {
				t.Errorf("argv = %q, want %d %s=untrusted and no other trust argument", argv, tc.flags, workspaceTrustFlag)
			}
			if got := e.Exit().StderrCause; got != tc.cause {
				t.Errorf("Exit().StderrCause = %q, want %q", got, tc.cause)
			}
		})
	}
}

func TestStart_AnExitBeforeInitializeWithOperatorFlagsLogsNoStderrText(t *testing.T) {
	logs := capture.Default(t)
	cli := echoFlagFake(t, false)
	startExitingFake(t, cli, []string{rejectedFlag})
	assertEarlyExitLogged(t, logs, cli)
}

// Node quotes an option it rejects by name, so NODE_OPTIONS alone, with no operator flags and no heap limit, must not
// reach the log either. Not parallel: it sets an environment variable.
func TestStart_AnExitBeforeInitializeOverNodeOptionsLogsNoStderrText(t *testing.T) {
	t.Setenv(nodeOptionsVar, rejectedFlag+"Marker")
	logs := capture.Default(t)
	cli := echoNodeOptionsFake(t, false)
	startExitingFake(t, cli, nil)
	assertEarlyExitLogged(t, logs, cli)
}

func startExitingFake(t *testing.T, cli string, extraArgs []string) {
	t.Helper()
	e := NewEngine(cli, t.TempDir())
	t.Cleanup(e.Stop)
	if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background(), ExtraArgs: extraArgs}); err == nil {
		t.Fatal("Start over a kiro-cli that exits = nil, want an error")
	}
}

func assertEarlyExitLogged(t *testing.T, logs *capture.Recorder, cli string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !logs.Contains(earlyExitMsg) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !logs.Contains(earlyExitMsg) || !strings.Contains(earlyExitMsg, nodeOptionsVar) {
		t.Errorf("logs = %q, want %q naming %s", logs.Messages(), earlyExitMsg, nodeOptionsVar)
	}
	if n, _ := writtenOf(t, cli); n == 0 {
		t.Fatal("the fake wrote nothing to stderr")
	} else if v, ok := logs.AttrValue(earlyExitMsg, "stderr_bytes"); !ok || v != strconv.Itoa(n) {
		t.Errorf("stderr_bytes = %q (%v), want %d", v, ok, n)
	}
	if v, ok := logs.AttrValue(earlyExitMsg, "status"); !ok || v != "exit_code=2" {
		t.Errorf("status = %q (%v), want exit_code=2", v, ok)
	}
	assertNoStderrText(t, logs)
}

func assertNoStderrText(t *testing.T, logs *capture.Recorder, markers ...string) {
	t.Helper()
	markers = append(markers, "s3cr3t", "unexpected argument")
	for _, r := range logs.Records() {
		text := r.Message
		r.Attrs(func(a slog.Attr) bool {
			text += " " + a.Value.String()
			return true
		})
		for _, m := range markers {
			if strings.Contains(text, m) {
				t.Errorf("stderr text from before initialize reached the log: %s", text)
			}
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
		marker      string
		extraArgs   []string
	}{
		"operator flag":           {cli: echoFlagFake, extraArgs: []string{"-v"}, marker: "unexpected argument"},
		"a preload node refuses":  {cli: realNodeFake, nodeOptions: "--require=ghp_s3cr3t", marker: "s3cr3t"},
		"a size node bounds, run": {cli: realNodeFake, nodeOptions: "--max-old-space-size=18446744073709551615", marker: "18446744073709551615"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if tc.nodeOptions != "" {
				t.Setenv(nodeOptionsVar, tc.nodeOptions)
			}
			logs := capture.Default(t)
			cli := tc.cli(t, true)
			e := NewEngine(cli, t.TempDir())
			t.Cleanup(e.Stop)
			if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background(), ExtraArgs: tc.extraArgs}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			n, lines := writtenOf(t, cli)
			if n == 0 {
				t.Fatal("the fake wrote nothing to stderr")
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_lines"); !ok || v != strconv.Itoa(lines) {
				t.Errorf("stderr_lines = %q (%v), want %d (logs %q)", v, ok, lines, logs.Messages())
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v != strconv.Itoa(n) {
				t.Errorf("stderr_bytes = %q (%v), want %d", v, ok, n)
			}
			if logs.Contains(earlyExitMsg) {
				t.Error("an engine that initialized logged the early-exit message")
			}
			if logs.Contains("kiro-cli stderr") {
				t.Errorf("logs = %q, want no stderr line from before initialize", logs.Messages())
			}
			assertNoStderrText(t, logs, tc.marker)
		})
	}
}

// kiro-cli's own start notices say nothing about marotte's flags or NODE_OPTIONS, so they send no operator there; one
// other line beside them does. The lines are recorded ones of kiro-cli 3.12.0 (workspace trust) and 3.14.0 (root), and
// the sandbox line of its relay.
func TestStart_KiroCLIsOwnStartNoticesGiveNoHint(t *testing.T) {
	const notices = `say "workspace-trust: 1 of your MCP servers can start npx with this folder as its working directory, so it can run code from this folder"
say "[sandbox] Sandbox is unavailable. Tool execution may not be isolated."
say "Warning: Kiro CLI is running as root. Tools and commands can create root-owned files or change permissions. Restart without sudo unless elevated access is intentional."
say "Hide this warning: kiro-cli settings app.warnOnElevatedPrivileges false"
`
	cases := map[string]struct {
		head      string
		want, not capture.Message
	}{
		"only notices":               {head: notices, want: startNoticesMsg, not: earlyStderrMsg},
		"a refused flag beside them": {head: notices + "say \"error: unexpected argument '--x' found\"\n", want: earlyStderrMsg, not: startNoticesMsg},
		"a line cut short":           {head: notices + "printf '[sandbox] cut' | tee -a \"$W\" >&2\n", want: earlyStderrMsg, not: startNoticesMsg},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			logs := capture.Default(t)
			cli := stderrFake(t, tc.head, true)
			e := NewEngine(cli, t.TempDir())
			t.Cleanup(e.Stop)
			if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			n, _ := writtenOf(t, cli)
			if v, ok := logs.AttrValue(tc.want, "stderr_bytes"); !ok || v != strconv.Itoa(n) {
				t.Errorf("stderr_bytes = %q (%v), want %d under %q (logs %q)", v, ok, n, tc.want, logs.Messages())
			}
			if logs.Contains(string(tc.not)) {
				t.Errorf("logs = %q, want none of %q", logs.Messages(), tc.not)
			}
			assertNoStderrText(t, logs, "npx")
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
		"stderr written": {head: "say \"error: unexpected argument '" + rejectedFlag + "' found\"\ntouch \"$W.ready\"\nexec sleep 30\n", wantLines: "1"},
		"silent":         {head: "touch \"$W.ready\"\nexec sleep 30\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			setStdinEOFGrace(t, 50*time.Millisecond)
			setTeardownGrace(t, 50*time.Millisecond)
			logs := capture.Default(t)
			cli := stderrFake(t, tc.head, false)
			e := NewEngine(cli, t.TempDir())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go cancelOnceHeld(cancel, cli, &e.earlyStderr)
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
			} else if n, _ := writtenOf(t, cli); n == 0 {
				t.Error("the fake wrote nothing to stderr")
			} else if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v != strconv.Itoa(n) {
				t.Errorf("stderr_bytes = %q (%v), want %d", v, ok, n)
			}
			if logs.Contains(earlyExitMsg) {
				t.Errorf("logs = %q, want no %q for a stop marotte started", logs.Messages(), earlyExitMsg)
			}
			assertNoStderrText(t, logs)
		})
	}
}

// cancelOnceHeld cancels the start once the fake at cli is ready and the hold has counted all it wrote, so the stop
// lands after the stderr and never races it.
func cancelOnceHeld(cancel context.CancelFunc, cli string, h *earlyStderr) {
	defer cancel()
	ready := filepath.Join(filepath.Dir(cli), "written.ready")
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(ready); err != nil {
			continue
		}
		b, err := readWritten(cli)
		h.mu.Lock()
		held := h.bytes
		h.mu.Unlock()
		if err == nil && held == len(b) {
			return
		}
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
	assertNoStderrText(t, logs, "s3cr3t")
}

// A writer that outlives kiro-cli's own exit still holds the stderr pipe; what it writes before its end is counted, so
// the reap must not close the pipe under the reader.
func TestStart_AnEarlyExitCountsStderrAWriterWritesAfterTheReap(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid not available")
	}
	const head, tail = "head without newline", "tail from a lingering writer\n"
	logs := capture.Default(t)
	// The fake exits only once the writer has left its group, so the reap's group kill cannot reach it first.
	ready := filepath.Join(t.TempDir(), "ready")
	cli := stderrFake(t, "printf '"+head+"' >&2\nsetsid sh -c \"touch '"+ready+"'; sleep 0.3; printf '"+
		strings.TrimSuffix(tail, "\n")+"\\\\n' >&2\" </dev/null >/dev/null &\nwhile [ ! -e '"+ready+"' ]; do sleep 0.01; done\n", false)
	startExitingFake(t, cli, nil)
	deadline := time.Now().Add(5 * time.Second)
	for !logs.Contains(earlyExitMsg) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if v, ok := logs.AttrValue(earlyExitMsg, "stderr_bytes"); !ok || v != strconv.Itoa(len(head)+len(tail)) {
		t.Errorf("stderr_bytes = %q (%v), want %d (logs %q)", v, ok, len(head)+len(tail), logs.Messages())
	}
	assertNoStderrText(t, logs)
}

// boundaryFake is a kiro-cli that runs head and answers initialize, then runs each step once dir/gate.N exists and
// touches dir/done.N after it.
func boundaryFake(t *testing.T, head string, steps []string, dir string) string {
	t.Helper()
	var after strings.Builder
	for i, step := range steps {
		fmt.Fprintf(&after, "while [ ! -e '%[1]s/gate.%[2]d' ]; do sleep 0.01; done; %[3]s; touch '%[1]s/done.%[2]d'; ", dir, i, step)
	}
	script := "#!/bin/sh\n" + head + `while IFS= read -r line; do
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  if [ "$method" = initialize ]; then
    printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"serverInfo":{"name":"fake"}}}\n' "$id"
    ( ` + after.String() + ` ) &
  elif [ -n "$id" ]; then
    printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
  fi
done
`
	path := filepath.Join(t.TempDir(), "boundary-kiro-cli")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// runSteps opens each gate in turn and waits until the fake ran the step and marotte read all it wrote, so every step
// reaches the reader in its own read.
func runSteps(t *testing.T, e *Engine, dir string, steps int) {
	t.Helper()
	for i := range steps {
		if err := os.WriteFile(filepath.Join(dir, "gate."+strconv.Itoa(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, err := os.Stat(filepath.Join(dir, "done."+strconv.Itoa(i)))
			if n, ok := e.earlyStderr.unread(); err == nil && ok && n == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("step %d never ran or was never read", i)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// Text kiro-cli wrote before marotte dispatched its initialize reply stays unlogged even when marotte reads it later: a
// line it finishes afterwards, in the same write as a later line or in writes of its own, and lines still unread in the
// pipe. A line it writes afterwards is still logged, and each engine generation holds on its own.
func TestStart_StderrWrittenBeforeInitializeStaysUnloggedAfterIt(t *testing.T) {
	backlogLine := "error: unexpected argument 'review-marker' found\r\n"
	cases := map[string]struct {
		steps     func(later string) []string
		head      string
		wantBytes int
		wantLines string
	}{
		"a line spanning the answer": {
			head:      "printf 'review-marker partial' >&2\n",
			steps:     func(later string) []string { return []string{"printf ' review-marker rest\\n" + later + "\\n' >&2"} },
			wantBytes: len("review-marker partial"), wantLines: "1",
		},
		"a line ended in writes of its own": {
			head: "printf 'review-marker partial' >&2\n",
			steps: func(later string) []string {
				return []string{"printf ' review-marker rest' >&2", "printf '\\n' >&2", "printf '" + later + "\\n' >&2"}
			},
			wantBytes: len("review-marker partial"), wantLines: "1",
		},
		"a line past the forwarding cap": {
			head:      "head -c 70000 /dev/zero | tr '\\0' x >&2; printf '\\n' >&2\n",
			steps:     func(later string) []string { return []string{"printf '" + later + "\\n' >&2"} },
			wantBytes: 70001, wantLines: "1",
		},
		"lines unread at the answer": {
			head:      "i=0; while [ $i -lt 2000 ]; do printf \"error: unexpected argument 'review-marker' found\\r\\n\" >&2; i=$((i+1)); done\n",
			steps:     func(later string) []string { return []string{"printf '" + later + "\\n' >&2"} },
			wantBytes: 2000 * len(backlogLine), wantLines: "2000",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			for gen := 1; gen <= 2; gen++ {
				later := "later crash line " + strconv.Itoa(gen)
				assertGenerationHolds(t, tc.head, tc.steps(later), later, tc.wantBytes, tc.wantLines)
			}
		})
	}
}

func assertGenerationHolds(t *testing.T, head string, steps []string, laterLine string, wantBytes int, wantLines string) {
	t.Helper()
	logs := capture.Default(t)
	dir := t.TempDir()
	e := NewEngine(boundaryFake(t, head, steps, dir), t.TempDir())
	defer e.Stop()
	if err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	runSteps(t, e, dir, len(steps))
	deadline := time.Now().Add(5 * time.Second)
	for !loggedLineOf(logs, laterLine) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !loggedLineOf(logs, laterLine) {
		t.Errorf("logs = %q, want the line %q written after initialize", logs.Messages(), laterLine)
	}
	if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v != strconv.Itoa(wantBytes) {
		t.Errorf("stderr_bytes = %q (%v), want %d", v, ok, wantBytes)
	}
	if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_lines"); !ok || v != wantLines {
		t.Errorf("stderr_lines = %q (%v), want %s", v, ok, wantLines)
	}
	for _, r := range logs.Records() {
		text := r.Message
		r.Attrs(func(a slog.Attr) bool {
			text += " " + a.Value.String()
			return true
		})
		if strings.Contains(text, "review-marker") {
			t.Errorf("stderr text written before initialize reached the log: %s", text)
			break
		}
	}
}
