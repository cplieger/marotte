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

// TestParseAllowedHosts pins the ALLOWED_HOSTS gate: active whatever the list holds, it admits the
// listed names (localhost when the list is unset), any IP-literal Host and this host's own loopback
// requests, and refuses any other name.
func TestParseAllowedHosts(t *testing.T) {
	type probe struct {
		host, peer string
		want       bool
	}
	const remote, loopback = "192.168.1.50:44444", "127.0.0.1:54321"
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
	// What every policy admits and refuses beside its list, unset included.
	beside := []probe{
		{"127.0.0.1:9847", loopback, true},
		{"[::1]:9847", "[::1]:54321", true},
		{"localhost:9847", loopback, true},
		{"192.168.1.77:9847", remote, true},
		{"[2001:db8::5]:9847", remote, true},
		{"attacker.evil:8080", remote, false},
		{"marotte", remote, false},
	}
	// A set list admits localhost from another peer only when it lists localhost.
	unlistedLocalhost := []probe{
		{"localhost", remote, false},
		{"localhost:9847", remote, false},
	}

	for _, raw := range []string{"", "   ", " , ,"} {
		t.Run(fmt.Sprintf("unset or blank %q admits loopback, IP literals and localhost only", raw), func(t *testing.T) {
			check(t, parseAllowedHosts(raw), append(beside,
				probe{"localhost", remote, true},
				probe{"localhost:9847", remote, true},
				probe{"LOCALHOST.:9847", remote, true},
				probe{"localhost.evil.example", remote, false},
				probe{"evil.example", remote, false},
				probe{"marotte.example.com", remote, false},
			))
		})
	}

	t.Run("set entries admit exactly those names", func(t *testing.T) {
		policy := parseAllowedHosts("marotte.example.com, Grafana.Example.COM.")
		if policy.Size() != 2 {
			t.Fatalf("policy size = %d, want 2", policy.Size())
		}
		check(t, policy, append(append(beside, unlistedLocalhost...),
			probe{"MAROTTE.example.com:8080", remote, true},
			probe{"grafana.example.com", remote, true},
			probe{"other.example.com", remote, false},
		))
		req := httptest.NewRequest(http.MethodGet, "http://attacker.evil:8080/x", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		policy.Middleware()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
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
		if policy.Size() != 1 {
			t.Fatalf("policy size = %d, want 1 (entries 1 and 3 dropped)", policy.Size())
		}
		check(t, policy, append(append(beside, unlistedLocalhost...),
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

	t.Run("an all-invalid list keeps the gate active", func(t *testing.T) {
		policy := parseAllowedHosts(":8080")
		if policy.Size() != 0 {
			t.Fatalf("policy size = %d, want 0", policy.Size())
		}
		check(t, policy, append(append(beside, unlistedLocalhost...), probe{"marotte.example.com", remote, false}))
	})

	t.Run("a listed localhost is admitted from another peer", func(t *testing.T) {
		check(t, parseAllowedHosts("marotte.example.com, localhost"), append(beside,
			probe{"localhost", remote, true},
			probe{"localhost:9847", remote, true},
			probe{"localhost.evil.example", remote, false},
			probe{"marotte.example.com", remote, true},
		))
	})
}

// TestParseTrustedProxies pins the CIDR/IP list parser: an empty or
// whitespace-only value yields nil (the unconfigured, spoof-safe
// socket-peer default), single-address CIDRs and bare IPs parse to that
// address, whitespace and empty entries are skipped, and a malformed entry
// or a range is dropped (fail-safe) rather than aborting the parse.
func TestParseTrustedProxies(t *testing.T) {
	t.Run("empty yields nil (unconfigured default)", func(t *testing.T) {
		if got := parseTrustedProxies(""); got != nil {
			t.Errorf("parseTrustedProxies(%q) = %v, want nil", "", got)
		}
	})
	t.Run("whitespace-only yields nil", func(t *testing.T) {
		if got := parseTrustedProxies("   "); got != nil {
			t.Errorf("parseTrustedProxies(spaces) = %v, want nil", got)
		}
	})

	tests := []struct {
		name        string
		raw         string
		wantLen     int
		contains    []string
		notContains []string
	}{
		{
			name:        "a single-address CIDR",
			raw:         "10.0.0.5/32",
			wantLen:     1,
			contains:    []string{"10.0.0.5"},
			notContains: []string{"10.0.0.6"},
		},
		{
			name:    "a range is refused, so no subnet is ever trusted",
			raw:     "10.0.0.0/8",
			wantLen: 0,
		},
		{
			name:        "several addresses",
			raw:         "10.0.0.5,192.168.1.1",
			wantLen:     2,
			contains:    []string{"10.0.0.5", "192.168.1.1"},
			notContains: []string{"10.0.0.6", "172.16.0.1"},
		},
		{
			name:        "bare IPv4 becomes a single host",
			raw:         "203.0.113.7",
			wantLen:     1,
			contains:    []string{"203.0.113.7"},
			notContains: []string{"203.0.113.8"},
		},
		{
			name:        "bare IPv6 becomes a single host",
			raw:         "2001:db8::1",
			wantLen:     1,
			contains:    []string{"2001:db8::1"},
			notContains: []string{"2001:db8::2"},
		},
		{
			name:     "whitespace around entries is trimmed",
			raw:      "  10.0.0.5 , 192.168.9.9 ",
			wantLen:  2,
			contains: []string{"10.0.0.5", "192.168.9.9"},
		},
		{
			name:     "malformed and range entries are skipped, valid ones kept",
			raw:      "10.0.0.5, not-an-ip, 192.168.0.0/16, 192.168.1.1",
			wantLen:  2,
			contains: []string{"10.0.0.5", "192.168.1.1"},
		},
		{
			name:     "empty entries are skipped",
			raw:      "10.0.0.1,,,",
			wantLen:  1,
			contains: []string{"10.0.0.1"},
		},
		{
			name:        "an IPv4-mapped address becomes its IPv4 address",
			raw:         "::ffff:10.0.0.1/128",
			wantLen:     1,
			contains:    []string{"10.0.0.1"},
			notContains: []string{"10.0.0.2"},
		},
		{
			name:    "a zoned address is malformed",
			raw:     "fe80::1%eth0",
			wantLen: 0,
		},
		{
			name:    "all-malformed yields empty",
			raw:     "nonsense, also-bad",
			wantLen: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseTrustedProxies(tc.raw)
			if len(got) != tc.wantLen {
				t.Fatalf("parseTrustedProxies(%q) len = %d, want %d (got %v)",
					tc.raw, len(got), tc.wantLen, got)
			}
			for _, ip := range tc.contains {
				if !containsIP(got, ip) {
					t.Errorf("parseTrustedProxies(%q) should contain %s", tc.raw, ip)
				}
			}
			for _, ip := range tc.notContains {
				if containsIP(got, ip) {
					t.Errorf("parseTrustedProxies(%q) should NOT contain %s", tc.raw, ip)
				}
			}
		})
	}
}

// TestConfigFromEnv_TrustedProxies pins that TRUSTED_PROXIES flows from
// the environment into Config: unset leaves the spoof-safe nil default,
// and a comma-separated value parses to the network set.
func TestConfigFromEnv_TrustedProxies(t *testing.T) {
	t.Run("unset yields nil (socket-peer default)", func(t *testing.T) {
		t.Setenv("TRUSTED_PROXIES", "")
		if cfg := ConfigFromEnv(); cfg.TrustedProxies != nil {
			t.Errorf("TrustedProxies = %v, want nil when unset", cfg.TrustedProxies)
		}
	})
	t.Run("set parses to network set", func(t *testing.T) {
		t.Setenv("TRUSTED_PROXIES", "10.0.0.5, 192.168.1.1")
		cfg := ConfigFromEnv()
		if len(cfg.TrustedProxies) != 2 {
			t.Fatalf("len(TrustedProxies) = %d, want 2", len(cfg.TrustedProxies))
		}
		if !containsIP(cfg.TrustedProxies, "10.0.0.5") {
			t.Error("TrustedProxies should contain 10.0.0.5")
		}
	})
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
		trusted := parseTrustedProxies("")
		if got := httpserver.ClientIP(newReq(), trusted...); got != peer {
			t.Errorf("ClientIP unconfigured = %q, want socket peer %q", got, peer)
		}
	})
	t.Run("configured, peer trusted: XFF client wins", func(t *testing.T) {
		trusted := parseTrustedProxies("198.51.100.4")
		if got := httpserver.ClientIP(newReq(), trusted...); got != xffClient {
			t.Errorf("ClientIP trusted peer = %q, want XFF client %q", got, xffClient)
		}
	})
	t.Run("configured, peer NOT trusted: XFF ignored", func(t *testing.T) {
		trusted := parseTrustedProxies("10.0.0.5")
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

// TestParseTrustedProxies_ReportsOnlyRealRejections pins the report half of the lenient parser.
func TestParseTrustedProxies_ReportsOnlyRealRejections(t *testing.T) {
	t.Run("a well-formed list is parsed silently", func(t *testing.T) {
		logs := captureDefaultLogger(t)
		if got := parseTrustedProxies("10.0.0.5, 192.0.2.10"); len(got) != 2 {
			t.Errorf("parseTrustedProxies() = %v, want 2 addresses", got)
		}
		if strings.Contains(logs.String(), "TRUSTED_PROXIES") {
			t.Errorf("logs = %q, must stay silent for a list with nothing malformed in it", logs.String())
		}
	})

	t.Run("a malformed entry is reported and the valid subset survives", func(t *testing.T) {
		logs := captureDefaultLogger(t)
		if got := parseTrustedProxies("10.0.0.5, not-an-ip"); len(got) != 1 {
			t.Errorf("parseTrustedProxies() = %v, want the one valid address", got)
		}
		if !strings.Contains(logs.String(), "TRUSTED_PROXIES") {
			t.Errorf("logs = %q, want a warning naming the variable", logs.String())
		}
	})
}

// TestParseTrustedInstallUIDs pins the one report marotte emits about a list whose entries assert
// privilege.
func TestParseTrustedInstallUIDs(t *testing.T) {
	t.Run("a well-formed list is parsed silently", func(t *testing.T) {
		logs := captureDefaultLogger(t)
		if got := parseTrustedInstallUIDs("1000,1001"); !slices.Equal(got, []int{1000, 1001}) {
			t.Errorf("parseTrustedInstallUIDs() = %v, want [1000 1001]", got)
		}
		if strings.Contains(logs.String(), "TRUSTED_INSTALL_UIDS") {
			t.Errorf("logs = %q, must stay silent for a list with nothing unusable in it", logs.String())
		}
	})

	t.Run("an unusable entry is reported by count, never by value", func(t *testing.T) {
		logs := captureDefaultLogger(t)
		if got := parseTrustedInstallUIDs("1000,hunter2"); !slices.Equal(got, []int{1000}) {
			t.Errorf("parseTrustedInstallUIDs() = %v, want [1000]", got)
		}
		out := logs.String()
		if !strings.Contains(out, "TRUSTED_INSTALL_UIDS") {
			t.Errorf("logs = %q, want a warning naming the variable", out)
		}
		if strings.Contains(out, "hunter2") {
			t.Errorf("logs = %q, must not echo the refused text: any key can carry a secret", out)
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
		RuntimeDir:   "/config/home/.cache/kiro-cli-runtime",
		DataHome:     "/data",
		Home:         "/home/u",
	}
	if got := ConfigFromEnv().KASLookup; got != want {
		t.Errorf("KASLookup = %+v, want %+v", got, want)
	}
}
