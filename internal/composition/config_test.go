package composition

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/marotte/internal/workspace"
	"github.com/cplieger/toolbelt/v3"
)

func TestConfigFromEnv_Defaults(t *testing.T) {
	t.Setenv("KIRO_CLI_VERSION", "")
	cfg := ConfigFromEnv()

	if cfg.WorkDir == "" {
		t.Error("WorkDir is empty, want default")
	}
	if cfg.ConfigDir == "" {
		t.Error("ConfigDir is empty, want default")
	}
	if cfg.KiroCLIVersion != "" {
		t.Errorf("KiroCLIVersion = %q, want empty outside the container", cfg.KiroCLIVersion)
	}
}

func TestDropListenerEnv(t *testing.T) {
	for _, name := range []string{"LISTEN_ADDR", "ALLOWED_HOSTS"} {
		t.Setenv(name, "set-by-the-operator")
	}
	if err := DropListenerEnv(); err != nil {
		t.Fatalf("DropListenerEnv() = %v", err)
	}
	for _, name := range []string{"LISTEN_ADDR", "ALLOWED_HOSTS"} {
		if v, ok := os.LookupEnv(name); ok {
			t.Errorf("%s = %q after DropListenerEnv, want unset so children do not inherit it", name, v)
		}
	}
}

func TestConfigFromEnv_Overrides(t *testing.T) {
	t.Setenv("KIRO_WORK_DIR", "/custom/work")
	t.Setenv("KIRO_CONFIG_DIR", "/custom/config")
	t.Setenv("KIRO_CLI_VERSION", "9.9.9")
	t.Setenv("KIRO_CLI_SHA256", "abc")
	t.Setenv("KIRO_CLI_SHA256_ARM64", "def")

	cfg := ConfigFromEnv()

	if cfg.WorkDir != "/custom/work" {
		t.Errorf("WorkDir = %q, want /custom/work", cfg.WorkDir)
	}
	if cfg.ConfigDir != "/custom/config" {
		t.Errorf("ConfigDir = %q, want /custom/config", cfg.ConfigDir)
	}
	if cfg.KiroCLIVersion != "9.9.9" || cfg.KiroCLISHA256 != "abc" || cfg.KiroCLISHA256ARM64 != "def" {
		t.Errorf("pins = %q/%q/%q, want the three exported literals verbatim",
			cfg.KiroCLIVersion, cfg.KiroCLISHA256, cfg.KiroCLISHA256ARM64)
	}
}

func TestConfigFromEnv_NamesTheTelemetryOptOut(t *testing.T) {
	t.Setenv("KIRO_DISABLE_TELEMETRY", "")
	if err := os.Unsetenv("KIRO_DISABLE_TELEMETRY"); err != nil {
		t.Fatalf("Setup: unset KIRO_DISABLE_TELEMETRY: %v", err)
	}
	t.Setenv("Q_DISABLE_TELEMETRY", "")
	if got := ConfigFromEnv().TelemetryOffVar; got != "Q_DISABLE_TELEMETRY" {
		t.Errorf("TelemetryOffVar with an empty Q_DISABLE_TELEMETRY set = %q, want Q_DISABLE_TELEMETRY", got)
	}
}

func TestConfigFromEnv_RelativeDirsBecomeAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Setup: Getwd: %v", err)
	}
	t.Setenv("KIRO_CONFIG_DIR", "data/")
	t.Setenv("KIRO_WORK_DIR", "./work")

	cfg := ConfigFromEnv()

	wantConfig, wantWork := filepath.Join(cwd, "data"), filepath.Join(cwd, "work")
	if cfg.ConfigDir != wantConfig {
		t.Errorf("ConfigFromEnv() ConfigDir = %q, want %q", cfg.ConfigDir, wantConfig)
	}
	if cfg.WorkDir != wantWork {
		t.Errorf("ConfigFromEnv() WorkDir = %q, want %q", cfg.WorkDir, wantWork)
	}
	if want := filepath.Join(wantConfig, "tools"); cfg.Tools.dir != want {
		t.Errorf("ConfigFromEnv() Tools.dir = %q, want %q", cfg.Tools.dir, want)
	}
	wantRoots := []filebrowse.Root{{Dir: wantConfig, Label: "KIRO_CONFIG_DIR"}, {Dir: wantWork, Label: "KIRO_WORK_DIR"}}
	for _, want := range wantRoots {
		if !slices.Contains(cfg.BrowseRoots, want) {
			t.Errorf("ConfigFromEnv() BrowseRoots = %v, want it to hold %v", cfg.BrowseRoots, want)
		}
	}
}

func TestConfigFromEnv_RelativeToolsDirBecomesAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Setup: Getwd: %v", err)
	}
	t.Setenv("MAROTTE_TOOLS_DIR", "./tools-elsewhere/")

	cfg := ConfigFromEnv()

	if want := filepath.Join(cwd, "tools-elsewhere"); cfg.Tools.dir != want {
		t.Errorf("ConfigFromEnv() Tools.dir = %q, want %q", cfg.Tools.dir, want)
	}
}

// TestConfigFromEnv_RemovedOverridesAreIgnored pins that the catalog refresh variable is
// inert: set, it changes nothing.
func TestConfigFromEnv_RemovedOverridesAreIgnored(t *testing.T) {
	t.Setenv("MAROTTE_TOOL_CATALOG_REFRESH", "off")

	cfg := ConfigFromEnv()

	if cfg.ToolCatalogRefresh != toolbelt.DefaultCatalogRefresh {
		t.Errorf("ToolCatalogRefresh = %v, want toolbelt's default %v", cfg.ToolCatalogRefresh, toolbelt.DefaultCatalogRefresh)
	}
}

func containsIP(prefixes []netip.Prefix, ipStr string) bool {
	ip := netip.MustParseAddr(ipStr)
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// TestParseAllowedHosts pins the ALLOWED_HOSTS gate: active whatever the list holds, it admits any
// IP-literal Host, localhost and the listed names, and refuses any other name from any peer.
func TestParseAllowedHosts(t *testing.T) {
	type probe struct {
		host, peer string
		want       bool
	}
	const remote, loopback = "192.0.2.50:44444", "127.0.0.1:54321"
	check := func(t *testing.T, policy *httpserver.HostPolicy, probes []probe) {
		t.Helper()
		if !policy.Active() {
			t.Fatal("policy is inactive; the Host gate must stay active whatever ALLOWED_HOSTS holds")
		}
		for _, p := range probes {
			req := httptest.NewRequest(http.MethodGet, "http://"+p.host+"/x", nil)
			req.RemoteAddr = p.peer
			if got := policy.Allows(req); got != p.want {
				t.Errorf("Allows(Host %q, peer %s) = %v, want %v", p.host, p.peer, got, p.want)
			}
		}
	}
	// What every policy admits and refuses beside its list, unset, all-invalid and valid alike.
	beside := []probe{
		{"127.0.0.1:9847", loopback, true},
		{"[::1]:9847", "[::1]:54321", true},
		{"localhost:9847", loopback, true},
		{"192.0.2.77:9847", remote, true},
		{"[2001:db8::5]:9847", remote, true},
		{"localhost", remote, true},
		{"localhost:9847", remote, true},
		{"LOCALHOST.:9847", remote, true},
		{"localhost.evil.example", remote, false},
		{"attacker.evil:8080", remote, false},
		{"attacker.evil:8080", loopback, false},
		{"marotte", remote, false},
		{"marotte", loopback, false},
	}

	for _, raw := range []string{"", "   ", " , ,"} {
		t.Run(fmt.Sprintf("unset or blank %q admits IP literals and localhost only", raw), func(t *testing.T) {
			check(t, parseAllowedHosts(raw), append(beside,
				probe{"evil.example", remote, false},
				probe{"marotte.example.com", remote, false},
			))
		})
	}

	t.Run("set entries add exactly those names", func(t *testing.T) {
		policy := parseAllowedHosts("marotte.example.com, Grafana.Example.COM.")
		check(t, policy, append(beside,
			probe{"MAROTTE.example.com:8080", remote, true},
			probe{"grafana.example.com", remote, true},
			probe{"other.example.com", remote, false},
		))
		req := httptest.NewRequest(http.MethodGet, "http://attacker.evil:8080/x", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		policy.Middleware(httpreply.RefuseHost)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("a refused Host reached the handler")
		})).ServeHTTP(rec, req)
		var refusal struct{ Error string }
		if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil || rec.Code != http.StatusForbidden || refusal.Error != httpreply.MsgHostNotAllowed {
			t.Errorf("a refused Host = %d %s (decode error %v), want 403 with error %q",
				rec.Code, strings.TrimSpace(rec.Body.String()), err, httpreply.MsgHostNotAllowed)
		}
	})

	t.Run("a bad entry is dropped by position and the rest still serve", func(t *testing.T) {
		logs := captureDefaultLogger(t)
		policy := parseAllowedHosts("http://bad.example.com, marotte.example.com, :8080")
		check(t, policy, append(beside,
			probe{"marotte.example.com", remote, true},
			probe{"bad.example.com", remote, false},
		))
		out := logs.String()
		if !strings.Contains(out, "ALLOWED_HOSTS") || !strings.Contains(out, `"positions":"1, 3"`) {
			t.Errorf("logs = %q, want one warning naming ALLOWED_HOSTS and positions 1, 3", out)
		}
		if strings.Contains(out, "bad.example.com") {
			t.Errorf("logs = %q, must not echo a dropped entry's text", out)
		}
	})

	t.Run("an all-invalid list still admits IP literals and localhost", func(t *testing.T) {
		logs := captureDefaultLogger(t)
		check(t, parseAllowedHosts(":8080"), append(beside, probe{"marotte.example.com", remote, false}))
		if out := logs.String(); !strings.Contains(out, `"positions":"1"`) {
			t.Errorf("logs = %q, want the warning naming position 1", out)
		}
	})
}

// proxiesOf is what counts as a trusted proxy for a value of TRUSTED_PROXIES, read as the start reads it.
func proxiesOf(t *testing.T, raw string) []netip.Prefix {
	t.Helper()
	t.Setenv("TRUSTED_PROXIES", raw)
	return trustedProxies(t.Context(), ConfigFromEnv().TrustedProxies)()
}

// A malformed entry is left out, named by its position alone, and every other entry counts.
func TestTrustedProxies(t *testing.T) {
	for name, tc := range map[string]struct {
		raw          string
		in, out      []string
		wantRefusals string
	}{
		"unset":                        {out: []string{"10.0.0.5", "198.51.100.4"}},
		"only spaces":                  {raw: "   ", out: []string{"10.0.0.5"}},
		"an address":                   {raw: "203.0.113.7", in: []string{"203.0.113.7"}, out: []string{"203.0.113.8"}},
		"an IPv6 address":              {raw: "2001:db8::1", in: []string{"2001:db8::1"}, out: []string{"2001:db8::2"}},
		"a network of one address":     {raw: "203.0.113.7/32", in: []string{"203.0.113.7"}, out: []string{"203.0.113.8"}},
		"an IPv4 address in IPv6 form": {raw: "::ffff:203.0.113.7", in: []string{"203.0.113.7"}, out: []string{"203.0.113.8"}},
		"a network":                    {raw: "198.51.100.0/24", in: []string{"198.51.100.0", "198.51.100.255"}, out: []string{"198.51.101.0"}},
		"several, with spaces and empty ones": {
			raw: "  203.0.113.7 ,, 198.51.100.0/24,", in: []string{"203.0.113.7", "198.51.100.4"}, out: []string{"203.0.113.8"},
		},
		"malformed ones between good ones": {
			raw: "203.0.113.7, ghp_madeup, 198.51.100.4, 203.0.113.0/99", in: []string{"203.0.113.7", "198.51.100.4"},
			out: []string{"203.0.113.8"}, wantRefusals: `"positions":"2, 4"`,
		},
		"an address with a zone": {raw: "fe80::1%eth0", out: []string{"fe80::1"}, wantRefusals: `"positions":"1"`},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureDefaultLogger(t)
			got := proxiesOf(t, tc.raw)
			for _, ip := range tc.in {
				if !containsIP(got, ip) {
					t.Errorf("%q trusts %v, want %s in it", tc.raw, got, ip)
				}
			}
			for _, ip := range tc.out {
				if containsIP(got, ip) {
					t.Errorf("%q trusts %v, want %s left out", tc.raw, got, ip)
				}
			}
			out := logs.String()
			if warned := strings.Contains(out, "TRUSTED_PROXIES"); warned != (tc.wantRefusals != "") || !strings.Contains(out, tc.wantRefusals) {
				t.Errorf("logs = %q, want refusals %q", out, tc.wantRefusals)
			}
			if strings.Contains(out, "ghp_madeup") || strings.Contains(out, "fe80") {
				t.Errorf("logs = %q, want no entry quoted", out)
			}
		})
	}
}

// TestTrustedProxies_ClientIPResolution asserts that the parsed set, fed to httpserver.ClientIP as server.go does,
// resolves the real client only from a trusted peer.
func TestTrustedProxies_ClientIPResolution(t *testing.T) {
	const (
		peer      = "198.51.100.4"
		xffClient = "203.0.113.9"
	)
	newReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/whoami", nil)
		r.RemoteAddr = peer + ":5000"
		r.Header.Set("X-Forwarded-For", xffClient)
		return r
	}

	t.Run("unconfigured: XFF ignored, socket peer wins", func(t *testing.T) {
		trusted := proxiesOf(t, "")
		if got := httpserver.ClientIP(newReq(), trusted...); got != peer {
			t.Errorf("ClientIP unconfigured = %q, want socket peer %q", got, peer)
		}
	})
	t.Run("configured, peer trusted: XFF client wins", func(t *testing.T) {
		trusted := proxiesOf(t, "198.51.100.4")
		if got := httpserver.ClientIP(newReq(), trusted...); got != xffClient {
			t.Errorf("ClientIP trusted peer = %q, want XFF client %q", got, xffClient)
		}
	})
	t.Run("configured by its network: XFF client wins", func(t *testing.T) {
		trusted := proxiesOf(t, "198.51.100.0/24")
		if got := httpserver.ClientIP(newReq(), trusted...); got != xffClient {
			t.Errorf("ClientIP peer in a trusted network = %q, want XFF client %q", got, xffClient)
		}
	})
	t.Run("configured, peer NOT trusted: XFF ignored", func(t *testing.T) {
		trusted := proxiesOf(t, "10.0.0.5")
		if got := httpserver.ClientIP(newReq(), trusted...); got != peer {
			t.Errorf("ClientIP untrusted peer = %q, want socket peer %q", got, peer)
		}
	})
}

// TestBundledToolsFiles pins how a catalog-overlay path that fails to resolve is reported, default
// and explicit alike.
func TestBundledToolsFiles(t *testing.T) {
	t.Run("a resolvable explicit path is used", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "bundled-tools.json")
		if err := os.WriteFile(path, []byte(`{"entries":{}}`), 0o600); err != nil {
			t.Fatalf("Setup: write bundled tools: %v", err)
		}
		logs := captureDefaultLogger(t)

		got := bundledToolsFiles(path)
		if len(got) != 1 || got[0] != path {
			t.Errorf("bundledToolsFiles(%q) = %v, want [%s]", path, got, path)
		}
		if strings.Contains(logs.String(), "bundled tools file does not resolve") {
			t.Errorf("logs = %q, must not warn about a path that resolved", logs.String())
		}
	})

	t.Run("an explicit path that does not resolve is dropped and named", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "absent.json")
		logs := captureDefaultLogger(t)

		if got := bundledToolsFiles(path); got != nil {
			t.Errorf("bundledToolsFiles(%q) = %v, want nil", path, got)
		}
		if !strings.Contains(logs.String(), "MAROTTE_BUNDLED_TOOLS") {
			t.Errorf("logs = %q, want a warning naming the variable the operator set", logs.String())
		}
		if !strings.Contains(logs.String(), `"explicit":true`) {
			t.Errorf("logs = %q, want \"explicit\":true so a typo is distinguishable from the "+
				"out-of-container case", logs.String())
		}
	})

	t.Run("a missing default warns too, marked not explicit", func(t *testing.T) {
		absent := filepath.Join(t.TempDir(), "bundled-tools.json")
		restore := defaultBundledTools
		defaultBundledTools = absent
		t.Cleanup(func() { defaultBundledTools = restore })

		logs := captureDefaultLogger(t)

		if got := bundledToolsFiles(""); got != nil {
			t.Errorf("bundledToolsFiles(\"\") = %v, want nil outside the image", got)
		}
		if !strings.Contains(logs.String(), "bundled tools file does not resolve") {
			t.Errorf("logs = %q, want a warning: the seeded language servers live only in "+
				"that file, so its absence is not a silent condition", logs.String())
		}
		if !strings.Contains(logs.String(), `"explicit":false`) {
			t.Errorf("logs = %q, want \"explicit\":false so nobody reads it as an operator mistake",
				logs.String())
		}
	})
}

func rootDirs(roots []filebrowse.Root) []string {
	dirs := make([]string, len(roots))
	for i, r := range roots {
		dirs[i] = r.Dir
	}
	return dirs
}

// TestBrowseRoots pins the lenient parser: the standard mounts always survive, and only a real
// malformed entry is reported.
func TestBrowseRoots(t *testing.T) {
	t.Run("several valid extras all survive alongside the standard mounts", func(t *testing.T) {
		logs := captureDefaultLogger(t)

		got := rootDirs(browseRoots("/work", "/config", "/srv/a:/srv/b:/srv/c"))
		want := []string{"/work", "/config", marotte.DefaultUploadDir, "/srv/a", "/srv/b", "/srv/c"}
		if !slices.Equal(got, want) {
			t.Errorf("browseRoots() = %v, want %v", got, want)
		}
		if strings.Contains(logs.String(), "MAROTTE_BROWSE_ROOTS") {
			t.Errorf("logs = %q, must stay silent for a list with nothing malformed in it", logs.String())
		}
	})

	t.Run("a malformed entry is dropped, named, and does not take the mounts down", func(t *testing.T) {
		logs := captureDefaultLogger(t)

		got := rootDirs(browseRoots("/work", "/config", "relative/path:/srv/ok"))
		want := []string{"/work", "/config", marotte.DefaultUploadDir, "/srv/ok"}
		if !slices.Equal(got, want) {
			t.Errorf("browseRoots() = %v, want %v", got, want)
		}
		if !strings.Contains(logs.String(), "MAROTTE_BROWSE_ROOTS") {
			t.Errorf("logs = %q, want a warning naming the variable", logs.String())
		}
	})
}

// TestParseAllowedHosts_WarnsOnlyOnADroppedEntry pins the parser's one warning, and its silence.
func TestParseAllowedHosts_WarnsOnlyOnADroppedEntry(t *testing.T) {
	for _, raw := range []string{"", "marotte.example.com, 192.0.2.5"} {
		t.Run(fmt.Sprintf("%q is parsed silently", raw), func(t *testing.T) {
			logs := captureDefaultLogger(t)
			parseAllowedHosts(raw)
			if out := logs.String(); out != "" {
				t.Errorf("logs = %q, must stay silent for a list that drops nothing", out)
			}
		})
	}

	t.Run("a dropped entry is reported", func(t *testing.T) {
		logs := captureDefaultLogger(t)
		parseAllowedHosts("http://marotte.example.com, localhost")
		if out := logs.String(); !strings.Contains(out, "ALLOWED_HOSTS") || !strings.Contains(out, `"positions":"1"`) {
			t.Errorf("logs = %q, want a warning naming ALLOWED_HOSTS and position 1", out)
		}
	})
}

// The key's presence is the only fact the boot report needs, so the value never
// enters Config: a Config is logged, diffed and handed around freely.
func TestConfigFromEnv_RecordsKiroAPIKeyPresenceNotValue(t *testing.T) {
	const secret = "kiro-api-key-test-value"
	t.Setenv("KIRO_API_KEY", secret)
	cfg := ConfigFromEnv()
	if !cfg.KiroAPIKeySet {
		t.Error("KiroAPIKeySet = false with KIRO_API_KEY set, want true")
	}
	if dump := fmt.Sprintf("%+v", cfg); strings.Contains(dump, secret) {
		t.Errorf("Config carries the API key value: %s", dump)
	}

	t.Setenv("KIRO_API_KEY", "")
	if ConfigFromEnv().KiroAPIKeySet {
		t.Error("KiroAPIKeySet = true with KIRO_API_KEY empty, want false")
	}
}

// Only a key that is both set and allowlisted reaches the engine; the account surface and the engine's
// restart reasons follow this one answer.
func TestAPIKeyReachesEngine(t *testing.T) {
	cases := []struct {
		name   string
		keySet bool
		allow  string
		want   bool
	}{
		{name: "key unset", allow: "KIRO_API_KEY"},
		{name: "key set, not allowlisted", keySet: true, allow: "GH_TOKEN"},
		{name: "key set and allowlisted", keySet: true, allow: "GH_TOKEN,KIRO_API_KEY", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := apiKeyReachesEngine(&Config{KiroAPIKeySet: tc.keySet, BridgeEnvAllow: kirorelease.ParseEnvAllowlist(tc.allow)})
			if got != tc.want {
				t.Errorf("apiKeyReachesEngine(keySet=%t, allow=%q) = %t, want %t", tc.keySet, tc.allow, got, tc.want)
			}
		})
	}
}

// An allowlisted API key replaces the signed-in account as the agent's identity, which
// earns a boot line. Not allowlisted is already named by the per-spawn drop warning.
//
// Not parallel: it swaps the slog default.
func TestLogBridgeEnvPosture(t *testing.T) {
	const identityMsg = "KIRO_API_KEY reaches kiro-cli"
	cases := []struct {
		name     string
		keySet   bool
		allow    string
		wantWarn bool
	}{
		{name: "key unset", allow: "KIRO_API_KEY"},
		{name: "key set, not allowlisted", keySet: true, allow: "GH_TOKEN"},
		{name: "key set and allowlisted", keySet: true, allow: "GH_TOKEN,KIRO_API_KEY", wantWarn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureDefaultLogger(t)
			logBridgeEnvPosture(&Config{
				KiroAPIKeySet:  tc.keySet,
				BridgeEnvAllow: kirorelease.ParseEnvAllowlist(tc.allow),
			})
			if got := strings.Contains(logs.String(), identityMsg); got != tc.wantWarn {
				t.Errorf("logBridgeEnvPosture(keySet=%t, allow=%q) warned = %t, want %t; logs:\n%s",
					tc.keySet, tc.allow, got, tc.wantWarn, logs.String())
			}
		})
	}
}

func TestConfigFromEnv_KASLookupReadsKiroCLIsVariables(t *testing.T) {
	t.Setenv("KIRO_KAS_NODE_PATH", "/opt/node")
	t.Setenv("KIRO_RUNTIME_DIR", "/config/home/.cache/kiro-cli-runtime")
	t.Setenv("XDG_DATA_HOME", "/data")
	testhome.SetVar(t, "HOME", "/home/u")
	want := workspace.KASLookup{
		NodeOverride: "/opt/node",
		Env:          kirocli.Env{RuntimeDir: "/config/home/.cache/kiro-cli-runtime", DataHome: "/data", Home: "/home/u"},
	}
	if got := ConfigFromEnv().KASLookup; got != want {
		t.Errorf("KASLookup = %+v, want %+v", got, want)
	}
}
