package bridge

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/marotte/internal/agentshell"
	"github.com/cplieger/marotte/internal/kascap"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/nodeopts"
	"github.com/cplieger/marotte/internal/testsupport"
	"golang.org/x/sys/unix"
)

// The engine carries KIRO_NO_AUTO_UPDATE=1 from kirorelease.SpawnEnv whatever HOME and parent environment it starts under.
func TestProcessEnv_TurnsOffKiroCLISelfUpdate(t *testing.T) {
	t.Run("an env -i parent and no overlay, as the unpinned runtime starts it", func(t *testing.T) {
		testsupport.EmptyEnv(t)
		e := NewEngine("kiro-cli", t.TempDir())
		e.lifecycleCtx = t.Context()
		if v, ok := envValue(mustProcessEnv(t, e), "KIRO_NO_AUTO_UPDATE"); v != "1" {
			t.Errorf("KIRO_NO_AUTO_UPDATE = %q (set %v), want 1", v, ok)
		}
	})
	t.Run("an inherited and an overlaid opt-out", func(t *testing.T) {
		t.Setenv("KIRO_NO_AUTO_UPDATE", "0")
		e := NewEngine("kiro-cli", t.TempDir(), WithEnv([]string{"KIRO_NO_AUTO_UPDATE=0"}))
		e.lifecycleCtx = t.Context()
		if v, ok := envValue(mustProcessEnv(t, e), "KIRO_NO_AUTO_UPDATE"); v != "1" {
			t.Errorf("KIRO_NO_AUTO_UPDATE = %q (set %v), want 1", v, ok)
		}
	})
}

// kiro-cli's opt-out is the variable's presence, so an empty value still turns telemetry off.
func TestTelemetryOffVar(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		name string
		want string
	}{
		{name: "none set"},
		{name: "kiro opt-out", env: map[string]string{"KIRO_DISABLE_TELEMETRY": "1"}, want: "KIRO_DISABLE_TELEMETRY"},
		{name: "an empty q opt-out counts", env: map[string]string{"Q_DISABLE_TELEMETRY": ""}, want: "Q_DISABLE_TELEMETRY"},
		{
			name: "both set names the kiro one",
			env:  map[string]string{"Q_DISABLE_TELEMETRY": "1", "KIRO_DISABLE_TELEMETRY": "1"},
			want: "KIRO_DISABLE_TELEMETRY",
		},
		{name: "an unrelated variable", env: map[string]string{"KIRO_DISABLE_TOOLKIT_TELEMETRY": "1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(name string) (string, bool) { v, ok := tc.env[name]; return v, ok }
			if got := TelemetryOffVar(lookup); got != tc.want {
				t.Errorf("TelemetryOffVar over %v = %q, want %q", tc.env, got, tc.want)
			}
		})
	}
}

// A hook or stdio MCP server the engine spawns reads the engine's session and group, never the
// server's, so `kill -- -<id>` inside it cannot reach marotte.
func TestStartProcess_EngineChildrenReadTheEnginesOwnSession(t *testing.T) {
	dir := t.TempDir()
	ids := filepath.Join(dir, "ids")
	script := "#!/bin/sh\nsh -c 'cut -d\" \" -f5,6 /proc/$$/stat > \"" + ids + ".tmp\"; mv \"" + ids + ".tmp\" \"" + ids + "\"'\ncat >/dev/null\n"
	scriptPath := filepath.Join(dir, "fake-kiro-cli")
	syscall.ForkLock.RLock()
	err := os.WriteFile(scriptPath, []byte(script), 0o755) // #nosec G306 -- the fake must be executable
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatalf("Setup: write fake kiro-cli: %v", err)
	}
	b := NewEngine(scriptPath, dir)
	// Not t.Context(): CommandContext binds the subprocess to lifecycleCtx, which must outlive t.Cleanup(b.Stop).
	b.lifecycleCtx = context.Background()
	t.Cleanup(b.Stop)
	if err := b.startProcess(); err != nil {
		t.Fatalf("Setup: startProcess: %v", err)
	}
	waitForFile(t, ids)
	raw, err := os.ReadFile(ids)
	if err != nil {
		t.Fatalf("read ids: %v", err)
	}
	f := strings.Fields(string(raw))
	if len(f) != 2 {
		t.Fatalf("the engine's child recorded %q, want its group and session", raw)
	}
	pgrp, pErr := strconv.Atoi(f[0])
	sid, sErr := strconv.Atoi(f[1])
	if pErr != nil || sErr != nil {
		t.Fatalf("parse ids %q: %v %v", raw, pErr, sErr)
	}
	self, err := unix.Getsid(0)
	if err != nil {
		t.Fatalf("Setup: getsid: %v", err)
	}
	engine := b.cmd.Process.Pid
	if sid != engine || sid == self {
		t.Errorf("the engine's child is in session %d, want the engine's own %d (the server's is %d)", sid, engine, self)
	}
	if pgrp != engine || pgrp == syscall.Getpgrp() {
		t.Errorf("the engine's child is in group %d, want the engine's own %d (the server's is %d)", pgrp, engine, syscall.Getpgrp())
	}
}

// The overlay is marotte's own and os/exec keeps a key's last value, so the screen never touches it, even for a
// name the inherited half would lose.
func TestProcessEnv_OverlayIsExemptAndStaysLast(t *testing.T) {
	testsupport.EmptyEnv(t)
	t.Setenv("PATH", "/usr/bin")
	t.Setenv("GITHUB_TOKEN", "leak")
	const overlayPath = "PATH=/config/tools/kiro-cli-versions/2.18.1:/usr/bin"
	e := NewEngine("kiro-cli", t.TempDir(), WithEnv([]string{overlayPath, "GH_TOKEN=deliberate"}))
	e.lifecycleCtx = t.Context()
	env := mustProcessEnv(t, e)
	if _, ok := envValue(env, "GITHUB_TOKEN"); ok {
		t.Errorf("processEnv = %q, want the inherited GITHUB_TOKEN dropped", env)
	}
	if v, _ := envValue(env, "GH_TOKEN"); v != "deliberate" {
		t.Errorf("processEnv GH_TOKEN = %q, want the overlay's deliberate", v)
	}
	inherited, overlaid := slices.Index(env, "PATH=/usr/bin"), slices.Index(env, overlayPath)
	if inherited < 0 || overlaid < inherited {
		t.Errorf("processEnv = %q, want the overlay PATH after the inherited one", env)
	}
}

func TestProcessEnv_GivesAProxyItsScheme(t *testing.T) {
	testsupport.EmptyEnv(t)
	want := map[string]string{
		"HTTPS_PROXY": "http://proxy.example:8080", "http_proxy": "http://user:pw@proxy.example:8080",
		"ALL_PROXY": "socks5://proxy.example:1080", "https_proxy": "", "NO_PROXY": "example.com,10.0.0.0/8",
	}
	t.Setenv("HTTPS_PROXY", "proxy.example:8080")
	t.Setenv("http_proxy", "user:pw@proxy.example:8080")
	t.Setenv("ALL_PROXY", "socks5://proxy.example:1080")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "example.com,10.0.0.0/8")
	e := NewEngine("kiro-cli", t.TempDir())
	e.lifecycleCtx = t.Context()
	env := mustProcessEnv(t, e)
	for name, v := range want {
		if got, ok := envValue(env, name); !ok || got != v {
			t.Errorf("%s = %q (set %v), want %q", name, got, ok, v)
		}
	}
}

// The overlay is appended with nothing inherited too.
func TestProcessEnv_OverlayLandsWithNothingInherited(t *testing.T) {
	testsupport.EmptyEnv(t)
	overlay := []string{"PATH=/config/tools/kiro-cli-versions/2.18.1", "MAROTTE_HOME=/config"}
	e := NewEngine("kiro-cli", t.TempDir(), WithEnv(overlay))
	e.lifecycleCtx = t.Context()
	env := mustProcessEnv(t, e)
	if len(env) < len(overlay) || !slices.Equal(env[:len(overlay)], overlay) {
		t.Errorf("processEnv = %q, want it to start with the overlay %q", env, overlay)
	}
}

// envDumpFake writes a fake kiro-cli that records its spawn environment before the handshake.
func envDumpFake(t *testing.T, dir, dumpPath string) string {
	t.Helper()
	script := `#!/bin/sh
env > "` + dumpPath + `"
while IFS= read -r line; do
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  case "$method" in
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"serverInfo":{"name":"fake"}}}\n' "$id"
      ;;
    *)
      if [ -n "$id" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      fi
      ;;
  esac
done
`
	scriptPath := filepath.Join(dir, "env-dump-kiro-cli")
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake script: %v", err)
	}
	return scriptPath
}

// The screen holds through a real spawn and the dropped names are logged, the operator's only notice. Not parallel:
// it sets an environment variable and swaps the slog default.
func TestStart_ScreensCredentialsOutOfTheSpawnAndNamesThem(t *testing.T) {
	const probe = "MAROTTE_SPAWN_PROBE_TOKEN"
	t.Setenv(probe, "shh")

	dir := t.TempDir()
	dumpPath := filepath.Join(dir, "child.env")
	scriptPath := envDumpFake(t, dir, dumpPath)

	logs := captureLogs(t)

	b := NewEngine(scriptPath, dir)
	t.Cleanup(b.Stop)
	if err := b.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	dump, err := os.ReadFile(dumpPath)
	if err != nil {
		t.Fatalf("read the child environment dump: %v", err)
	}
	if strings.Contains(string(dump), probe) {
		t.Errorf("%s reached the kiro-cli environment; the spawn does not apply the credential screen", probe)
	}
	if !strings.Contains(logs.String(), probe) {
		t.Errorf("the spawn dropped %s without naming it in the log:\n%s", probe, logs.String())
	}
}

// exitingFake writes a fake kiro-cli that answers every request and exits with status 3, unasked, on a test/exit
// notification. Written under ForkLock against ETXTBSY (golang/go#22315).
func exitingFake(t *testing.T, dir string) string {
	t.Helper()
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  case "$method" in
    test/exit) exit 3 ;;
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"serverInfo":{"name":"fake"}}}\n' "$id"
      ;;
    *)
      if [ -n "$id" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      fi
      ;;
  esac
done
`
	scriptPath := filepath.Join(dir, "exiting-kiro-cli")
	syscall.ForkLock.RLock()
	err := os.WriteFile(scriptPath, []byte(script), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatalf("write fake script: %v", err)
	}
	return scriptPath
}

// The reap line says who ended kiro-cli, and its generation joins it to the engine start. Not parallel: it swaps the
// slog default.
func TestReap_LineNamesThePathAndTheGeneration(t *testing.T) {
	const (
		reaped      = `level=DEBUG msg="kiro-cli reaped" generation=7 `
		endedItself = `level=WARN msg="kiro-cli ended on its own" generation=7 wait="exit status 3"`
	)
	cases := []struct {
		name string
		// end ends the started engine and returns once its teardown is done.
		end  func(t *testing.T, b *Engine, cancelLifetime context.CancelFunc)
		want string
	}{
		{
			name: "marotte stops it",
			end:  func(_ *testing.T, b *Engine, _ context.CancelFunc) { b.Stop() },
			want: reaped,
		},
		{
			name: "it ends itself",
			end: func(t *testing.T, b *Engine, _ context.CancelFunc) {
				if err := b.Notify(t.Context(), "test/exit", nil); err != nil {
					t.Fatalf("Notify(test/exit): %v", err)
				}
				<-b.Done()
			},
			want: endedItself,
		},
		{
			name: "its lifetime ends",
			end: func(_ *testing.T, b *Engine, cancelLifetime context.CancelFunc) {
				cancelLifetime()
				<-b.Done()
			},
			want: reaped,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			logs := captureLogs(t)
			// Not t.Context(): the lifetime must outlive t.Cleanup(b.Stop) in the cases that do not end it.
			lifetime, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			b := NewEngine(exitingFake(t, dir), dir, WithGeneration(7))
			t.Cleanup(b.Stop)
			if err := b.Start(t.Context(), &marotte.EngineOpts{Lifetime: lifetime}); err != nil {
				t.Fatalf("Start: %v", err)
			}

			tc.end(t, b, cancel)

			var lines []string
			for line := range strings.SplitSeq(logs.String(), "\n") {
				if strings.Contains(line, `msg="kiro-cli reaped"`) || strings.Contains(line, `msg="kiro-cli ended on its own"`) {
					lines = append(lines, line)
				}
			}
			if len(lines) != 1 || !strings.Contains(lines[0], tc.want) {
				t.Errorf("reap lines = %q, want exactly one containing %q", lines, tc.want)
			}
		})
	}
}

func spawnEnvDump(t *testing.T, opts *marotte.EngineOpts) []string {
	t.Helper()
	dir := t.TempDir()
	dumpPath := filepath.Join(dir, "child.env")
	scriptPath := envDumpFake(t, dir, dumpPath)
	b := NewEngine(scriptPath, dir)
	t.Cleanup(b.Stop)
	opts.Lifetime = context.Background()
	if err := b.Start(context.Background(), opts); err != nil {
		t.Fatalf("Start: %v", err)
	}
	dump, err := os.ReadFile(dumpPath)
	if err != nil {
		t.Fatalf("read the child environment dump: %v", err)
	}
	return strings.Split(string(dump), "\n")
}

// The one engine serves chats, whose titles name History rows, so it never turns KAS's LLM session title off.
func TestStart_NeverDisablesSessionTitles(t *testing.T) {
	for _, line := range spawnEnvDump(t, &marotte.EngineOpts{Knowledge: true, DisableTelemetry: true}) {
		if strings.HasPrefix(line, "KIRO_DISABLE_SESSION_TITLE_LLM=") {
			t.Errorf("engine environment carries %q; the switch has no per-session seat", line)
		}
	}
}

// The setting decides both flags in both positions whatever marotte inherited: kiro-cli defaults them on, so
// off must reach the engine as an explicit false. Not parallel: it sets environment variables.
func TestStart_SpawnEnvCarriesModelFallback(t *testing.T) {
	names := []string{"KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED", "KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED"}
	for _, name := range names {
		t.Setenv(name, "ambient")
	}
	for _, tc := range []struct {
		value string
		on    bool
	}{{"true", true}, {"false", false}} {
		env := spawnEnvDump(t, &marotte.EngineOpts{Features: marotte.EngineFeatures{ModelFallback: tc.on}})
		for _, name := range names {
			var got []string
			for _, line := range env {
				if strings.HasPrefix(line, name+"=") {
					got = append(got, line)
				}
			}
			if want := []string{name + "=" + tc.value}; !slices.Equal(got, want) {
				t.Errorf("child environment with ModelFallback %v carries %q, want %q", tc.on, got, want)
			}
		}
	}
}

// One switch turns both of kiro-cli's telemetry paths off: KAS's export through telemetryEnabled and the Rust
// binary's toolkit client through the variable. On, an inherited value must not survive, since its mere presence
// disables the client. Not parallel: it sets an environment variable.
func TestStart_TelemetrySwitchDrivesTheToolkitClient(t *testing.T) {
	t.Setenv(toolkitTelemetryEnvVar, "ambient")
	for _, tc := range []struct {
		name    string
		want    []string
		disable bool
	}{
		{name: "switch off", disable: true, want: []string{toolkitTelemetryEnvVar + "=1"}},
		{name: "switch on", disable: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := kascap.Capabilities(&kascap.EngineSpawn{DisableTelemetry: tc.disable})["telemetryEnabled"]; got != !tc.disable {
				t.Errorf("DisableTelemetry %v: initialize telemetryEnabled = %v, want %v", tc.disable, got, !tc.disable)
			}
			lines := spawnEnvDump(t, &marotte.EngineOpts{DisableTelemetry: tc.disable})
			var carried []string
			for _, line := range lines {
				if isToolkitTelemetryEnv(line) {
					carried = append(carried, line)
				}
			}
			if !slices.Equal(carried, tc.want) {
				t.Errorf("DisableTelemetry %v: child environment carries %q, want %q", tc.disable, carried, tc.want)
			}
		})
	}
}

// Debug logs on spawns KAS at debug, the lowest level that writes workflow.step.close_skipped_session_busy and
// close_session_disposed; off leaves no inherited level behind. Not parallel: it sets an environment variable.
func TestStart_DebugLogsDriveTheKASLogLevel(t *testing.T) {
	t.Setenv("KIRO_LOG_LEVEL", "trace")
	for _, tc := range []struct {
		name  string
		want  []string
		debug bool
	}{
		{name: "debug logs on", debug: true, want: []string{"KIRO_LOG_LEVEL=debug"}},
		{name: "debug logs off", debug: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var carried []string
			for _, line := range spawnEnvDump(t, &marotte.EngineOpts{DebugLogs: tc.debug}) {
				if strings.HasPrefix(line, "KIRO_LOG_LEVEL=") {
					carried = append(carried, line)
				}
			}
			if !slices.Equal(carried, tc.want) {
				t.Errorf("DebugLogs %v: child environment carries %q, want %q", tc.debug, carried, tc.want)
			}
		})
	}
}

// The parent pins the child locale over the inherited value. The screen passes LANG through, and os/exec keeps the
// last assignment, so a locale appended before it is a no-op; the ambient value is set for that reason.
func TestStart_ChildEnvironmentPinsTheLocale(t *testing.T) {
	t.Setenv(localeEnvVar, "ambient-should-lose")

	dir := t.TempDir()
	dumpPath := filepath.Join(dir, "child.env")
	scriptPath := envDumpFake(t, dir, dumpPath)

	b := NewEngine(scriptPath, dir)
	t.Cleanup(b.Stop)
	if err := b.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background()}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	dump, err := os.ReadFile(dumpPath)
	if err != nil {
		t.Fatalf("read the child environment dump: %v", err)
	}
	lines := strings.Split(string(dump), "\n")
	// Composed through the production function so the expected value cannot go stale.
	if want := localeEnv()[0]; !slices.Contains(lines, want) {
		t.Errorf("child environment is missing %q; every spawned tool then chooses its own output encoding:\n%s",
			want, dump)
	}
	if slices.Contains(lines, localeEnvVar+"=ambient-should-lose") {
		t.Errorf("the inherited %s survived; the pin must be appended AFTER the screen so it wins",
			localeEnvVar)
	}
}

// KAS runs every command it hosts with SHELL, so the engine carries the agent shell and never an inherited SHELL. Not
// parallel: it sets an environment variable.
func TestEngineEnv_ShellNamesTheAgentShell(t *testing.T) {
	t.Setenv("SHELL", "/usr/bin/zsh")
	for _, tc := range []struct {
		name       string
		agentShell string
		want       []string
	}{
		{name: "agent shell", agentShell: "/opt/marotte/agent-shell/bash", want: []string{"SHELL=/opt/marotte/agent-shell/bash"}},
		{name: "no agent shell"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var carried []string
			for _, line := range spawnEnvDump(t, &marotte.EngineOpts{AgentShell: tc.agentShell}) {
				if strings.HasPrefix(line, "SHELL=") {
					carried = append(carried, line)
				}
			}
			if !slices.Equal(carried, tc.want) {
				t.Errorf("AgentShell %q: engine environment carries %q, want %q", tc.agentShell, carried, tc.want)
			}
		})
	}
}

// The engine carries the agent command memory limit for the agent shell alone, in bytes, and never an inherited one.
// Not parallel: it sets an environment variable.
func TestEngineEnv_CarriesTheAgentCommandMemoryLimit(t *testing.T) {
	t.Setenv(agentshell.DataLimitVar, "1")
	const link = "/opt/marotte/agent-shell/bash"
	for _, tc := range []struct {
		name       string
		agentShell string
		mib        int
		want       []string
	}{
		{name: "a limit", agentShell: link, mib: 16384, want: []string{agentshell.DataLimitVar + "=17179869184"}},
		{name: "off", agentShell: link},
		{name: "no agent shell", mib: 16384},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var carried []string
			for _, line := range spawnEnvDump(t, &marotte.EngineOpts{AgentShell: tc.agentShell, AgentMemoryMiB: tc.mib}) {
				if strings.HasPrefix(line, agentshell.DataLimitVar+"=") {
					carried = append(carried, line)
				}
			}
			if !slices.Equal(carried, tc.want) {
				t.Errorf("engine environment carries %q, want %q", carried, tc.want)
			}
		})
	}
}

// TestEngineEnv_NodeOptionsComposedByNodeopts pins that a heap setting reaches the engine's NODE_OPTIONS through
// nodeopts.WithHeapLimit, with the inherited options kept, and that 0 leaves the inherited value untouched. Not
// parallel: it sets an environment variable.
func TestEngineEnv_NodeOptionsComposedByNodeopts(t *testing.T) {
	const inherited = `--report-on-signal --title="a b"`
	t.Setenv(nodeOptionsVar, inherited)
	want, err := nodeopts.WithHeapLimit(inherited, 1024)
	if err != nil {
		t.Fatalf("WithHeapLimit: %v", err)
	}
	if lines := spawnEnvDump(t, &marotte.EngineOpts{HeapMiB: 1024}); !slices.Contains(lines, nodeOptionsVar+"="+want) {
		t.Errorf("engine environment with a 1024 MiB limit lacks %s=%s:\n%s", nodeOptionsVar, want, strings.Join(lines, "\n"))
	}
	if lines := spawnEnvDump(t, &marotte.EngineOpts{}); !slices.Contains(lines, nodeOptionsVar+"="+inherited) {
		t.Errorf("engine environment with no limit changed the inherited %s", nodeOptionsVar)
	}
}

// A malformed inherited value refuses the limit, never repaired into something else, and the refusal does not quote it.
func TestEngineEnv_AMalformedNodeOptionsRefusesTheLimit(t *testing.T) {
	const inherited = `--title="unterminated s3cr3t`
	got, err := withHeapLimit([]string{"PATH=/bin", nodeOptionsVar + "=" + inherited}, 1024)
	if err == nil {
		t.Fatalf("withHeapLimit(malformed) = %q, nil; want a refusal", got)
	}
	if !strings.Contains(err.Error(), nodeOptionsVar) || strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("withHeapLimit(malformed) error = %q, want it to name %s without its value", err, nodeOptionsVar)
	}
}

func mustProcessEnv(t *testing.T, e *Engine) []string {
	t.Helper()
	env, err := e.processEnv()
	if err != nil {
		t.Fatalf("processEnv: %v", err)
	}
	return env
}
