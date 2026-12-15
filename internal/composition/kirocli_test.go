package composition

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/filemode"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/workspace"
	"github.com/cplieger/toolbelt/v3/pin"
)

// TestStartKiroCLIShapes pins the runtimes startKiroCLI returns for a configuration it cannot
// install from, since each answers /healthz differently and a wrong choice is silent.
func TestStartKiroCLIShapes(t *testing.T) {
	const goodDigest = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	onPath := fakeKiroCLIOnPath(t)
	tests := map[string]struct {
		cfg       Config
		wantPath  string
		wantGate  bool
		wantReady bool
		reason    pin.Reason
		rescan    bool
	}{
		"no pins resolves kiro-cli through PATH and installs nothing": {
			cfg:      Config{Tools: toolsRoot{dir: t.TempDir()}},
			wantPath: onPath,
		},
		"pins present but no tools dir falls back to PATH": {
			cfg:      Config{KiroCLIVersion: "2.14.2", KiroCLISHA256: goodDigest},
			wantPath: onPath,
		},
		"unusable pins report unready rather than pretending": {
			cfg:      Config{KiroCLIVersion: "2.14.2", KiroCLISHA256: "not-a-digest", Tools: toolsRoot{dir: t.TempDir()}},
			wantPath: "",
			wantGate: true,
			reason:   pin.ReasonUnavailable,
		},
		"a rejected tools dir reports unready": {
			cfg: Config{
				KiroCLIVersion: "2.14.2", KiroCLISHA256: goodDigest, KiroCLISHA256ARM64: goodDigest,
				Tools: checkToolsRoot("MAROTTE_TOOLS_DIR", filepath.Join(t.TempDir(), "a:b")),
			},
			wantPath: "",
			wantGate: true,
			reason:   pin.ReasonUnavailable,
		},
		"no pins and a rejected tools dir report unready": {
			cfg:      Config{Tools: checkToolsRoot("MAROTTE_TOOLS_DIR", filepath.Join(t.TempDir(), "a:b"))},
			wantPath: "",
			wantGate: true,
			reason:   pin.ReasonUnavailable,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := tc.cfg
			kiro := startKiroCLI(t.Context(), &cfg)
			defer kiro.stop()

			if got := kiro.cliPath(); got != tc.wantPath {
				t.Errorf("cliPath() = %q, want %q", got, tc.wantPath)
			}
			// Called unconditionally at every engine start, so a nil here panics on the first
			// start.
			if got := kiro.env(); tc.wantPath == "" && got != nil {
				t.Errorf("env() = %v, want nil when no version is active", got)
			}
			switch {
			case tc.wantGate && kiro.ready == nil:
				t.Fatal("no readiness verdict published; /healthz would report healthy with no usable kiro-cli")
			case !tc.wantGate && kiro.ready != nil:
				t.Fatal("a readiness verdict was published for an install this server does not own")
			}
			if tc.wantGate {
				ready, reason := kiro.ready()
				if ready != tc.wantReady || reason != tc.reason {
					t.Errorf("ready() = (%v, %s), want (%v, %s)", ready, reason, tc.wantReady, tc.reason)
				}
			}
			if (kiro.rescan != nil) != tc.rescan {
				t.Errorf("rescan wired = %v, want %v", kiro.rescan != nil, tc.rescan)
			}
		})
	}
}

// fakeKiroCLIOnPath puts an executable kiro-cli alone on PATH and returns its absolute path.
func fakeKiroCLIOnPath(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	cli := filepath.Join(bin, "kiro-cli")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil { // #nosec G306 -- PATH lookup needs an executable
		t.Fatalf("write fake kiro-cli: %v", err)
	}
	t.Setenv("PATH", bin)
	return cli
}

func TestUnmanagedKiroRuntime_KASNodeComesFromTheKiroCLIOnPATH(t *testing.T) {
	fakeKiroCLIOnPath(t)
	home := t.TempDir()
	entry := filepath.Join(home, ".local", "share", "kiro-cli", "runtime", "2.37.0-692ec22533745f1e")
	node := filepath.Join(entry, "node")
	if err := os.MkdirAll(entry, 0o750); err != nil {
		t.Fatalf("create runtime entry: %v", err)
	}
	for _, f := range []string{node, filepath.Join(entry, ".complete")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	kiro := unmanagedKiroRuntime()
	lookup := workspace.KASLookup{Env: kirocli.Env{Home: home}}
	if got := lookup.Find(workspace.KiroCLI{Binary: kiro.cliPath(), Version: kiro.version()}).Node; got != node {
		t.Errorf("Find(KiroCLI{cliPath(), version()}).Node = %q, want %q", got, node)
	}
}

// TestStartKiroCLIAdoptsACompleteVersionDirectory drives the managed path end to end with the
// pinned version already complete, so nothing is downloaded.
func TestStartKiroCLIAdoptsACompleteVersionDirectory(t *testing.T) {
	const version = "9.9.9"
	toolsDir := t.TempDir()
	versionDir := filepath.Join(toolsDir, "kiro-cli-versions", version)
	if err := os.MkdirAll(versionDir, 0o750); err != nil {
		t.Fatalf("create version dir: %v", err)
	}
	script := "#!/bin/sh\ncase \"$1\" in --version) printf 'kiro-cli " + version + "\\n' ;; esac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(versionDir, "kiro-cli"), []byte(script), 0o700); err != nil { // #nosec G306 -- a dispatcher fake must be executable
		t.Fatalf("write fake kiro-cli: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, ".complete"), []byte(version+"\n"), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	cfg := Config{
		KiroCLIVersion:     version,
		KiroCLISHA256:      strings.Repeat("a", 64),
		KiroCLISHA256ARM64: strings.Repeat("b", 64),
		Tools:              toolsRoot{dir: toolsDir},
	}
	// Not t.Context(): the manager must outlive the t.Cleanup(kiro.stop) teardown, and t.Context()
	// is cancelled before cleanups run.
	kiro := startKiroCLI(context.Background(), &cfg)
	t.Cleanup(kiro.stop)

	if kiro.ready == nil || kiro.rescan == nil {
		t.Fatalf("managed runtime is missing wiring: ready=%v rescan=%v",
			kiro.ready != nil, kiro.rescan != nil)
	}
	deadline := time.Now().Add(20 * time.Second)
	var reason pin.Reason
	for {
		ok, why := kiro.ready()
		if ok {
			break
		}
		reason = why
		if time.Now().After(deadline) {
			t.Fatalf("no version became active within the deadline; last readiness reason %s", reason)
		}
		time.Sleep(20 * time.Millisecond)
	}

	if got, want := kiro.cliPath(), filepath.Join(versionDir, "kiro-cli"); got != want {
		t.Errorf("cliPath() = %q, want the absolute version-directory path %q", got, want)
	}
	env := kiro.env()
	if len(env) != 1 || !strings.HasPrefix(env[0], "PATH="+versionDir+string(os.PathListSeparator)) {
		t.Errorf("env() = %v, want a single PATH entry leading with %q", env, versionDir)
	}
}

// TestKiroSettingsRequiresOnlyTheAutoUpdateGate asserts that app.disableAutoupdates is listed once,
// set to true, as the only Required assertion: kiro-cli updating itself would replace the binary
// whose digest was verified, and a best-effort setting must never gate readiness.
func TestKiroSettingsRequiresOnlyTheAutoUpdateGate(t *testing.T) {
	settings := kiroSettings()
	if len(settings) < 2 {
		t.Fatal("kiro-cli settings hold no best-effort entry; kiro-cli's own chat purge would stay on")
	}
	seen := map[string]bool{}
	for _, a := range settings {
		if seen[a.Name] {
			t.Errorf("setting %q is listed twice", a.Name)
		}
		seen[a.Name] = true
		gate := a.Name == "app.disableAutoupdates"
		if a.Required != gate {
			t.Errorf("setting %q has Required = %v, want %v: only the auto-update gate withholds readiness", a.Name, a.Required, gate)
		}
		if gate && !slices.Equal(a.Args, []string{"settings", "app.disableAutoupdates", "true"}) {
			t.Errorf("the auto-update gate has argv %v, want settings app.disableAutoupdates true", a.Args)
		}
		want := []string{"settings", a.Name}
		if len(a.Args) != 3 || !slices.Equal(a.Args[:2], want) || a.Args[2] == "" {
			t.Errorf("setting %q has argv %v, want %v plus a non-empty value", a.Name, a.Args, want)
		}
	}
	if !seen["app.disableAutoupdates"] {
		t.Error("app.disableAutoupdates is missing; a kiro-cli that can update itself would stay ready")
	}
}

func TestStartKiroCLIBootPassKeepsTheUserSettings(t *testing.T) {
	const version = "9.9.9"
	toolsDir := t.TempDir()
	store := filepath.Join(t.TempDir(), "settings.log")
	user := map[string]string{
		"chat.enableKnowledge":                   "false",
		"chat.enableSubagent":                    "false",
		"chat.enablePromptHints":                 "false",
		"hooks.showStatus":                       "false",
		"telemetry.enabled":                      "true",
		"chat.disableInheritingDefaultResources": "true",
	}
	var seeded strings.Builder
	for k, v := range user {
		seeded.WriteString(k + "=" + v + "\n")
	}
	if err := os.WriteFile(store, []byte(seeded.String()), 0o600); err != nil {
		t.Fatalf("Setup: write store: %v", err)
	}
	stageKiroVersion(t, toolsDir, version, "settings) [ $# -eq 3 ] && printf '%s=%s\\n' \"$2\" \"$3\" >>'"+store+"' ;;\n")
	cfg := pinnedKiroConfig(toolsDir, version)
	// Not t.Context(): the manager must outlive the t.Cleanup(kiro.stop) teardown.
	kiro := startKiroCLI(context.Background(), &cfg)
	t.Cleanup(kiro.stop)
	select {
	case <-kiro.installed:
	case <-time.After(20 * time.Second):
		t.Fatal("no version became active within the deadline")
	}

	data, err := os.ReadFile(store)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	final := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		final[k] = v
	}
	for k, want := range user {
		if got := final[k]; got != want {
			t.Errorf("after the boot assertion pass %s = %q, want the user's %q", k, got, want)
		}
	}
	for k, want := range map[string]string{"cleanup.periodDays": "0", "app.disableAutoupdates": "true"} {
		if got := final[k]; got != want {
			t.Errorf("after the boot assertion pass %s = %q, want marotte's %q", k, got, want)
		}
	}
}

func TestStartKiroSettingsSeed(t *testing.T) {
	t.Run("runs_once_the_install_is_active", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			installed := make(chan struct{})
			runs := 0
			stop := startKiroSettingsSeed(t.Context(), installed, func(context.Context) { runs++ })
			defer stop()
			synctest.Wait()
			if runs != 0 {
				t.Fatalf("the seed ran %d time(s) before any kiro-cli version was active, want 0", runs)
			}
			close(installed)
			synctest.Wait()
			if runs != 1 {
				t.Errorf("after the install became active the seed ran %d time(s), want 1", runs)
			}
		})
	})
	t.Run("never_runs_without_a_managed_install", func(t *testing.T) {
		ran := false
		stop := startKiroSettingsSeed(t.Context(), nil, func(context.Context) { ran = true })
		stop()
		if ran {
			t.Error("the seed ran with no managed install; it must leave a developer's own kiro-cli settings alone")
		}
	})
}

func TestManagedKiroRuntime_ActivationReachesTheSeed(t *testing.T) {
	const version = "9.9.9"
	t.Run("rescan_repairs_an_install_that_gave_up", func(t *testing.T) {
		toolsDir := t.TempDir()
		cfg := pinnedKiroConfig(toolsDir, version)
		mirror := httptest.NewTLSServer(http.NotFoundHandler())
		t.Cleanup(mirror.Close)
		installCfg := kiroInstallConfig(&cfg, toolsDir)
		installCfg.URLTemplate = mirror.URL + "/{version}/kiro-cli.zip"
		installCfg.MaxAttempts = 1
		mgr, err := pin.New(installCfg)
		if err != nil {
			t.Fatalf("Setup: pin.New: %v", err)
		}
		// Not t.Context(): the manager and the seed must outlive the t.Cleanup teardown.
		kiro := managedKiroRuntime(context.Background(), mgr)
		t.Cleanup(kiro.stop)
		seeded := make(chan struct{})
		stopSeed := startKiroSettingsSeed(context.Background(), kiro.installed, func(context.Context) { close(seeded) })
		t.Cleanup(stopSeed)

		waitKiroReason(t, &kiro, pin.ReasonUnavailable)
		select {
		case <-kiro.installed:
			t.Fatal("Setup: installed was closed although the only install attempt failed")
		default:
		}
		stageKiroVersion(t, toolsDir, version, "")
		if ok, err := kiro.rescan(t.Context()); !ok || err != nil {
			t.Fatalf("rescan() after staging %s on disk = (%v, %v), want (true, nil)", version, ok, err)
		}
		select {
		case <-seeded:
		case <-time.After(10 * time.Second):
			t.Fatal("a rescan activated a version after the install gave up, but the settings seed never ran")
		}
	})
	t.Run("install_and_rescan_both_succeed", func(t *testing.T) {
		toolsDir := t.TempDir()
		stageKiroVersion(t, toolsDir, version, "")
		cfg := pinnedKiroConfig(toolsDir, version)
		kiro := startKiroCLI(context.Background(), &cfg)
		t.Cleanup(kiro.stop)
		select {
		case <-kiro.installed:
		case <-time.After(20 * time.Second):
			t.Fatal("Setup: the staged version never became active")
		}
		for i := range 2 {
			if ok, err := kiro.rescan(t.Context()); !ok || err != nil {
				t.Fatalf("rescan() #%d after a successful install = (%v, %v), want (true, nil)", i+1, ok, err)
			}
		}
	})
}

func stageKiroVersion(t *testing.T, toolsDir, version, extraShellCaseArms string) {
	t.Helper()
	versionDir := filepath.Join(toolsDir, "kiro-cli-versions", version)
	if err := os.MkdirAll(versionDir, 0o750); err != nil {
		t.Fatalf("Setup: create version dir: %v", err)
	}
	script := "#!/bin/sh\ncase \"$1\" in\n--version) printf 'kiro-cli " + version + "\\n' ;;\n" + extraShellCaseArms + "esac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(versionDir, "kiro-cli"), []byte(script), 0o700); err != nil { // #nosec G306 -- a dispatcher fake must be executable
		t.Fatalf("Setup: write fake kiro-cli: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, ".complete"), []byte(version+"\n"), 0o600); err != nil {
		t.Fatalf("Setup: write sentinel: %v", err)
	}
}

func pinnedKiroConfig(toolsDir, version string) Config {
	return Config{
		KiroCLIVersion:     version,
		KiroCLISHA256:      strings.Repeat("a", 64),
		KiroCLISHA256ARM64: strings.Repeat("b", 64),
		Tools:              toolsRoot{dir: toolsDir},
	}
}

func waitKiroReason(t *testing.T, kiro *kiroRuntime, want pin.Reason) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		ready, reason := kiro.ready()
		if !ready && reason == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Setup: ready() = (%v, %s) at the deadline, want (false, %s)", ready, reason, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Open panics on a duplicate backend id or host callback, so building the compiled-in set is the check that none
// ships; the engine's backend must be among them, or the engine spawns with no sign-in.
func TestCompiledBackends_AreUnique(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	vault := signin.Open(ctx, t.TempDir(), filemode.OS(), signinBackends()...)
	t.Cleanup(func() {
		cancel()
		vault.Wait()
	})
	d, ok := vault.Declaration(engineBackend)
	if !ok {
		t.Fatalf("Declaration(%q) not found among the compiled-in backends", engineBackend)
	}
	if d.HostCallback == "" {
		t.Errorf("the engine backend %q declares no host callback, so KAS's token request goes unanswered", engineBackend)
	}
}
