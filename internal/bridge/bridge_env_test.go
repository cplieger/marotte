package bridge

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/marotte/internal/kascap"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/nodeopts"
)

func envNames(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			name = kv
		}
		out = append(out, name)
	}
	return out
}

// A credential-shaped inherited name does not reach the spawn. One case per family: a family the rules miss is the
// mistake that matters.
func TestScreenBridgeEnv_DropsCredentialShapedNames(t *testing.T) {
	cases := map[string]struct{ name, value string }{
		"forge token":            {"GITHUB_TOKEN", "ghp_live"},
		"cloud key id":           {"AWS_ACCESS_KEY_ID", "AKIAEXAMPLE"},
		"cloud secret":           {"AWS_SECRET_ACCESS_KEY", "wJalr"},
		"package registry":       {"NPM_TOKEN", "npm_live"},
		"oauth client secret":    {"OIDC_CLIENT_SECRET", "s3cr3t"},
		"an unforeseen spelling": {"SOME_VENDOR_API_TOKEN", "tok"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			env, dropped := screenBridgeEnv([]string{c.name + "=" + c.value}, nil, nil)
			if len(env) != 0 {
				t.Errorf("env = %v, want the credential dropped", env)
			}
			if !slices.Equal(dropped, []string{c.name}) {
				t.Errorf("dropped = %v, want [%s]", dropped, c.name)
			}
			// Assert on the value, so a mask-the-value shortcut fails.
			for _, kv := range env {
				if strings.Contains(kv, c.value) {
					t.Errorf("value survived in %q", kv)
				}
			}
		})
	}
}

// Each named credential spelling, one at a time, so narrowing a suffix rule to an exact list fails here.
func TestScreenBridgeEnv_DropsEveryNameTheDecisionNames(t *testing.T) {
	named := []string{
		"GH_TOKEN", "GITHUB_TOKEN", "GITLAB_TOKEN", "GITEA_SERVER_TOKEN", "NPM_TOKEN",
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_SECURITY_TOKEN",
		"KIRO_API_KEY",
	}
	for _, name := range named {
		t.Run(name, func(t *testing.T) {
			env, dropped := screenBridgeEnv([]string{name + "=x"}, nil, nil)
			if len(env) != 0 || len(dropped) != 1 {
				t.Errorf("%s: env = %v, dropped = %v, want dropped", name, env, dropped)
			}
		})
	}
}

// The agent's children are compilers, package managers and git; a screen taking an ordinary build variable gets
// switched off.
func TestScreenBridgeEnv_KeepsTheAmbientBuildEnvironment(t *testing.T) {
	inherited := []string{
		"PATH=/usr/bin", "HOME=/config/home", "TERM=xterm", "LANG=C.UTF-8", "TZ=UTC",
		"CGO_ENABLED=1", "GOFLAGS=-mod=mod", "GOMODCACHE=/config/go/pkg/mod",
		"CARGO_HOME=/config/cargo", "npm_config_registry=https://registry.npmjs.org",
		"AWS_REGION=eu-west-1", "AWS_PROFILE=default",
		// Names that only contain a credential word are kept.
		"TOKEN_BUCKET_SIZE=64", "SECRET_DIR=/run/secrets", "TOKENIZER=bpe",
		"AWS_DEFAULT_REGION=eu-west-1", "SSH_AUTH_SOCK=/run/ssh-agent",
	}
	env, dropped := screenBridgeEnv(inherited, nil, nil)
	if len(dropped) != 0 {
		t.Errorf("dropped = %v, want nothing", dropped)
	}
	if !slices.Equal(env, inherited) {
		t.Errorf("env = %v, want the inherited environment unchanged", env)
	}
}

// A name that is only the suffix reaches nobody.
func TestScreenBridgeEnv_BareSuffixIsNotACredential(t *testing.T) {
	for _, name := range []string{"_TOKEN", "_SECRET"} {
		env, dropped := screenBridgeEnv([]string{name + "=x"}, nil, nil)
		if len(dropped) != 0 || len(env) != 1 {
			t.Errorf("%s: env = %v, dropped = %v, want kept", name, env, dropped)
		}
	}
}

// The overlay is marotte's own and os/exec keeps a key's last value, so the screen never touches it, even for a
// name the inherited half would lose.
func TestScreenBridgeEnv_OverlayIsExemptAndStaysLast(t *testing.T) {
	env, dropped := screenBridgeEnv(
		[]string{"PATH=/usr/bin", "GITHUB_TOKEN=leak"},
		[]string{"PATH=/config/tools/kiro-cli-versions/2.18.1:/usr/bin", "GH_TOKEN=deliberate"},
		nil,
	)
	if !slices.Equal(dropped, []string{"GITHUB_TOKEN"}) {
		t.Errorf("dropped = %v, want only the inherited credential", dropped)
	}
	want := []string{
		"PATH=/usr/bin",
		"PATH=/config/tools/kiro-cli-versions/2.18.1:/usr/bin",
		"GH_TOKEN=deliberate",
	}
	if !slices.Equal(env, want) {
		t.Errorf("env = %v, want %v (overlay unfiltered and last)", env, want)
	}
}

// The overlay is appended with nothing inherited too.
func TestScreenBridgeEnv_OverlayLandsWithNothingInherited(t *testing.T) {
	overlay := []string{"PATH=/config/tools/kiro-cli-versions/2.18.1", "MAROTTE_HOME=/config"}
	env, dropped := screenBridgeEnv(nil, overlay, nil)
	if !slices.Equal(env, overlay) {
		t.Errorf("screenBridgeEnv(nil, %v, nil) env = %v, want %v", overlay, env, overlay)
	}
	if len(dropped) != 0 {
		t.Errorf("screenBridgeEnv(nil, %v, nil) dropped = %v, want nothing", overlay, dropped)
	}
}

// The override keeps a false positive from being a reason to disable the screen.
func TestScreenBridgeEnv_OperatorOverridePassesTheNameThrough(t *testing.T) {
	inherited := []string{"BUILDKITE_AGENT_TOKEN=needed", "GITHUB_TOKEN=leak"}
	env, dropped := screenBridgeEnv(inherited, nil, ParseEnvAllowlist("BUILDKITE_AGENT_TOKEN"))
	if !slices.Equal(envNames(env), []string{"BUILDKITE_AGENT_TOKEN"}) {
		t.Errorf("env = %v, want only the allowed name", env)
	}
	if !slices.Equal(dropped, []string{"GITHUB_TOKEN"}) {
		t.Errorf("dropped = %v, want the unallowed credential", dropped)
	}
}

// An exact-name credential yields to the allowlist: a headless API-key deployment opts in by naming it.
func TestScreenBridgeEnv_AllowlistedExactNamePassesThrough(t *testing.T) {
	env, dropped := screenBridgeEnv([]string{KiroAPIKeyVar + "=k"}, nil, ParseEnvAllowlist(KiroAPIKeyVar))
	if !slices.Equal(env, []string{KiroAPIKeyVar + "=k"}) || len(dropped) != 0 {
		t.Errorf("screenBridgeEnv(allowlisted %s) env = %v, dropped = %v, want it kept", KiroAPIKeyVar, env, dropped)
	}
}

func TestWithholds(t *testing.T) {
	allow := ParseEnvAllowlist("BUILDKITE_AGENT_TOKEN")
	tests := []struct {
		name string
		want bool
	}{
		{name: "GITHUB_TOKEN", want: true},
		{name: "AWS_SECRET_ACCESS_KEY", want: true},
		{name: "AWS_ACCESS_KEY_ID", want: true},
		{name: "CLIENT_SECRET", want: true},
		{name: "BUILDKITE_AGENT_TOKEN", want: false},
		{name: "_TOKEN", want: false},
		{name: "AWS_REGION", want: false},
		{name: "PATH", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Withholds(tt.name, allow); got != tt.want {
				t.Errorf("Withholds(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

func TestParseEnvAllowlist(t *testing.T) {
	cases := map[string]struct {
		raw  string
		want []string
	}{
		"empty":              {"", nil},
		"blank":              {"   ", nil},
		"all separators":     {" , , ", nil},
		"single":             {"GH_TOKEN", []string{"GH_TOKEN"}},
		"several with space": {"GH_TOKEN, NPM_TOKEN ,X_SECRET", []string{"GH_TOKEN", "NPM_TOKEN", "X_SECRET"}},
		"trailing separator": {"GH_TOKEN,", []string{"GH_TOKEN"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := ParseEnvAllowlist(c.raw)
			if len(got) != len(c.want) {
				t.Fatalf("ParseEnvAllowlist(%q) has %d entries, want %d", c.raw, len(got), len(c.want))
			}
			for _, w := range c.want {
				if _, ok := got[w]; !ok {
					t.Errorf("ParseEnvAllowlist(%q) missing %q", c.raw, w)
				}
			}
		})
	}
}

// An entry with no `=` must not make the screen index past the string.
func TestScreenBridgeEnv_MalformedEntryIsKeptWhole(t *testing.T) {
	env, dropped := screenBridgeEnv([]string{"NOTANASSIGNMENT", "ALSO_A_TOKEN"}, nil, nil)
	if !slices.Equal(env, []string{"NOTANASSIGNMENT"}) {
		t.Errorf("env = %v, want the non-assignment kept", env)
	}
	if !slices.Equal(dropped, []string{"ALSO_A_TOKEN"}) {
		t.Errorf("dropped = %v, want the credential-shaped bare name", dropped)
	}
}

// FuzzScreenBridgeEnv pins on arbitrary input that no credential-shaped name survives and nothing else is lost.
func FuzzScreenBridgeEnv(f *testing.F) {
	f.Add("PATH=/usr/bin\nGITHUB_TOKEN=ghp\nHOME=/config/home")
	f.Add("AWS_SECRET_ACCESS_KEY=x\nAWS_REGION=eu-west-1")
	f.Add("=leading\n_TOKEN=bare\nA_SECRET=y")
	f.Add("no-equals\nGOFLAGS=-mod=mod")
	f.Fuzz(func(t *testing.T, raw string) {
		inherited := strings.Split(raw, "\n")
		env, dropped := screenBridgeEnv(inherited, nil, nil)
		if len(env)+len(dropped) != len(inherited) {
			t.Fatalf("accounting: %d kept + %d dropped != %d inherited", len(env), len(dropped), len(inherited))
		}
		for _, kv := range env {
			name, _, ok := strings.Cut(kv, "=")
			if !ok {
				name = kv
			}
			if Withholds(name, nil) {
				t.Errorf("credential-shaped name %q survived", name)
			}
		}
		for _, name := range dropped {
			if !Withholds(name, nil) {
				t.Errorf("dropped %q, which is not credential-shaped", name)
			}
		}
	})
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

// ssh resolves the uid's home through nss_wrapper, so the three variables ensure_identity exports reach kiro-cli and
// every ssh it runs.
func TestScreenBridgeEnv_KeepsTheIdentityMapping(t *testing.T) {
	inherited := []string{
		"LD_PRELOAD=/opt/marotte/libnss_wrapper.so",
		"NSS_WRAPPER_PASSWD=/data/home/.cache/marotte/nss/passwd",
		"NSS_WRAPPER_GROUP=/data/home/.cache/marotte/nss/group",
	}
	env, dropped := screenBridgeEnv(inherited, nil, nil)
	if !slices.Equal(env, inherited) || len(dropped) != 0 {
		t.Errorf("screenBridgeEnv = %q dropped %q, want %q kept", env, dropped, inherited)
	}
}
