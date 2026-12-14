package composition

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/envx/v3"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notify"
	"github.com/cplieger/marotte/internal/pathless"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/workspace"
	"github.com/cplieger/toolbelt/v3"
	"github.com/cplieger/toolbelt/v3/pin"
)

// Config holds all environment/flag values needed to build the app.
type Config struct {
	WorkDir   string
	ConfigDir string
	VapidSub  string
	// TelemetryOffVar names the first kiro-cli telemetry opt-out variable set (bridge.TelemetryOffVar), "" for none.
	TelemetryOffVar string
	// KiroCLIVersion and the two digests are the Renovate-pinned literals
	// entrypoint.sh declares and exports. They are the manager's whole input:
	// no version means no managed install (bare `go run`), and a malformed
	// digest fails manager construction rather than a 528 MB download.
	KiroCLIVersion     string
	KiroCLISHA256      string
	KiroCLISHA256ARM64 string
	// KASLookup is the environment kiro-cli finds its KAS runtime from; a reader resolves it per
	// use (KASLookup.Find), because the runtime is unpacked at the engine's first start.
	KASLookup workspace.KASLookup
	// Tools is the tools engine's and the kiro-cli install's root (bin/, opt/, npm/, python/,
	// kiro-cli-versions/) on the persistent volume, with the server's verdict on it.
	Tools toolsRoot
	// ToolCatalogPath is the compiled tool catalog baked into the
	// image (missing = degraded catalog search). With the runtime
	// refresh below it is only the first-boot/offline fallback.
	ToolCatalogPath string
	// ToolCatalogURL is the published catalog the engine refreshes
	// from at boot and on the ToolCatalogRefresh schedule.
	ToolCatalogURL string
	// ToolCatalogOverlays are the bundled-tools files the engine re-applies to every loaded
	// catalog: the tools marotte needs or recommends, plus their UI copy, which the published
	// catalog lacks. A missing file warns and is dropped (see bundledToolsFiles).
	ToolCatalogOverlays []string
	// ToolCatalogRequire lists the tool names a fetched catalog must
	// resolve before it replaces the current one — the embedded
	// required-tools.txt, injected by main.
	ToolCatalogRequire []string
	// TrustedProxies are the reverse-proxy addresses whose X-Forwarded-For httpserver may trust, from
	// TRUSTED_PROXIES, each a single-address prefix. Empty trusts nothing and logs the unspoofable socket peer.
	TrustedProxies []netip.Prefix
	// TrustedInstallUIDs names identities whose write access to the tools tree does not fail the
	// kiro-cli install's custody check or the tools engine's integrity check, from
	// TRUSTED_INSTALL_UIDS. Empty (the default) refuses any tree another identity can write.
	// Never compiled in: only the deployment knows which account is already as privileged as
	// this process.
	TrustedInstallUIDs []int
	// HostPolicy is the always-active Host gate from ALLOWED_HOSTS (parseAllowedHosts), applied
	// before the CSRF check.
	HostPolicy *httpserver.HostPolicy
	// BridgeEnvAllow re-permits names the bridge's credential screen would drop, from
	// kirorelease.EnvAllowVar. Nil is the shipped and right configuration.
	BridgeEnvAllow map[string]struct{}
	// BrowseRoots is the file browser's allow-list: WorkDir, ConfigDir, marotte.DefaultUploadDir,
	// plus MAROTTE_BROWSE_ROOTS grants (colon-separated absolute paths). Everything else is denied.
	BrowseRoots []filebrowse.Root
	// notifyErr is a configured but unusable notify token, which validateConfig makes fatal.
	notifyErr error
	// listenErr is an unusable LISTEN_ADDR, which validateConfig makes fatal.
	listenErr error
	// ListenAddr is the server's net.Listen address, from LISTEN_ADDR.
	ListenAddr string
	// LocalAddr is the host:port a process in the container reaches the server at.
	LocalAddr string
	// ACPArgs are operator kiro-cli launch flags from MAROTTE_KIRO_ACP_ARGS, filtered by
	// bridge.ParseACPArgs and appended to the agent engine's argv. An escape hatch for a flag
	// upstream adds, not a capability switch.
	ACPArgs []string
	// ToolCatalogRefresh is the engine refresh cadence (toolbelt's 24h default), with no env override.
	ToolCatalogRefresh time.Duration
	// NotifyGate admits the notify route's bearer token from notify.TokenEnv; the zero Gate is
	// the door off. It holds the token's digest only.
	NotifyGate notify.Gate
	// KiroAPIKeySet records whether kirorelease.KiroAPIKeyVar is present. The value
	// is never read into Config.
	KiroAPIKeySet bool
}

// ConfigFromEnv reads configuration from environment variables with
// sensible defaults.
func ConfigFromEnv() Config {
	paths := resolveBootPaths(envx.Source{})
	configDir := paths.configDir
	workDir := absDir(workDirVar, cmp.Or(envx.String(workDirVar), "/workspace"))
	notifyGate, notifyErr := notifyGateFromEnv()
	listenAddr, localAddr, listenErr := listenAddrFromEnv()
	return Config{
		NotifyGate:          notifyGate,
		notifyErr:           notifyErr,
		listenErr:           listenErr,
		ListenAddr:          listenAddr,
		LocalAddr:           localAddr,
		WorkDir:             workDir,
		ConfigDir:           configDir,
		KiroCLIVersion:      envx.String("KIRO_CLI_VERSION"),
		KiroCLISHA256:       envx.String("KIRO_CLI_SHA256"),
		KiroCLISHA256ARM64:  envx.String("KIRO_CLI_SHA256_ARM64"),
		VapidSub:            cmp.Or(envx.String("VAPID_SUBJECT"), "mailto:marotte@noreply.invalid"),
		Tools:               paths.tools,
		KASLookup:           workspace.KASLookupFromEnv(),
		ToolCatalogPath:     cmp.Or(envx.String("MAROTTE_TOOL_CATALOG"), "/opt/marotte/tool-catalog.json"),
		ToolCatalogURL:      cmp.Or(envx.String("MAROTTE_TOOL_CATALOG_URL"), toolbelt.DefaultCatalogURL),
		ToolCatalogRefresh:  toolbelt.DefaultCatalogRefresh,
		ToolCatalogOverlays: bundledToolsFiles(os.Getenv("MAROTTE_BUNDLED_TOOLS")),
		TrustedProxies:      parseTrustedProxies(os.Getenv("TRUSTED_PROXIES")),
		TrustedInstallUIDs:  parseTrustedInstallUIDs(os.Getenv("TRUSTED_INSTALL_UIDS")),
		HostPolicy:          parseAllowedHosts(os.Getenv(httpreply.AllowedHostsSetting)),
		BrowseRoots:         browseRoots(workDir, configDir, os.Getenv("MAROTTE_BROWSE_ROOTS")),
		ACPArgs:             bridge.ParseACPArgs(os.Getenv("MAROTTE_KIRO_ACP_ARGS")),
		BridgeEnvAllow:      kirorelease.ParseEnvAllowlist(os.Getenv(kirorelease.EnvAllowVar)),
		KiroAPIKeySet:       os.Getenv(kirorelease.KiroAPIKeyVar) != "",
		TelemetryOffVar:     bridge.TelemetryOffVar(os.LookupEnv),
	}
}

// DropListenerEnv unsets LISTEN_ADDR and ALLOWED_HOSTS, for a caller that has run ConfigFromEnv:
// every child inherits marotte's environment, and apps an agent runs read both as their own.
func DropListenerEnv() error {
	return errors.Join(os.Unsetenv(listenAddrVar), os.Unsetenv("ALLOWED_HOSTS"))
}

// absDir makes a configured directory absolute against the startup cwd: the browse roots, the file
// API and the config-file doors treat the config dir as an absolute identity, and a relative tools
// dir would give toolbelt's bin/ symlinks targets resolved against bin/ itself. A failed Getwd
// leaves the value cleaned and relative, with a warning that names envVar but not the value.
func absDir(envVar, dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		slog.Warn("config: cannot make the directory absolute", "env", envVar, "error", err)
		return filepath.Clean(dir)
	}
	return abs
}

// apiKeyReachesEngine reports whether kirorelease.KiroAPIKeyVar is set AND allowlisted, so the agent
// engine authenticates with the key rather than the vault's sign-in.
func apiKeyReachesEngine(cfg *Config) bool {
	if !cfg.KiroAPIKeySet {
		return false
	}
	_, allowed := cfg.BridgeEnvAllow[kirorelease.KiroAPIKeyVar]
	return allowed
}

// logBridgeEnvPosture warns once at boot when an allowlisted API key reaches
// kiro-cli. Not allowlisted needs no line: the per-spawn drop warning names it.
func logBridgeEnvPosture(cfg *Config) {
	if !apiKeyReachesEngine(cfg) {
		return
	}
	slog.Warn(kirorelease.KiroAPIKeyVar + " reaches kiro-cli because " + kirorelease.EnvAllowVar +
		" allows it: the agent engine authenticates with it ahead of marotte's sign-in, " +
		"so the agent runs as the key's identity, not the signed-in account marotte shows")
}

// defaultBundledTools is the image path of marotte's bundled-tools file (shipped by the Dockerfile
// beside the binary). A var, not a const, so a test can point the default at an absent path; never
// reassigned in production.
var defaultBundledTools = "/opt/marotte/bundled-tools.json"

// A missing file warns: it is the only place gopls, typescript, typescript-language-server and
// pyright exist, so every DefaultSeed template would fail at enable time. Non-fatal, so a bare `go
// run` still works.
func bundledToolsFiles(explicit string) []string {
	path := filepath.Clean(cmp.Or(explicit, defaultBundledTools))
	if _, err := os.Stat(path); err != nil { // #nosec G703 -- operator-supplied env var, cleaned above; an existence probe that reads no content
		attrs := []any{"env", "MAROTTE_BUNDLED_TOOLS", "explicit", explicit != "", "error", pathless.Cause(err)}
		if explicit == "" {
			attrs = append(attrs, "path", path)
		}
		slog.Warn("config: bundled tools file does not resolve; the seeded language servers "+
			"will not resolve at enable time", attrs...)
		return nil
	}
	return []string{path}
}

// browseRoots assembles the file browser's allow-list: the three standard mounts plus
// MAROTTE_BROWSE_ROOTS grants, malformed entries logged and skipped so a typo cannot take the UI
// down. The uploads directory is a standard mount because an upload with no "dir" targets it, and
// an ungranted target is a 403.
func browseRoots(workDir, configDir, raw string) []filebrowse.Root {
	extra, invalid := filebrowse.ParseBrowseRoots(raw)
	if len(invalid) > 0 {
		slog.Warn("config: ignoring malformed MAROTTE_BROWSE_ROOTS entries (want absolute paths, colon-separated)",
			"rejected", strings.Join(invalid, ", "))
	}
	roots := make([]filebrowse.Root, 0, 3+len(extra))
	roots = append(roots,
		filebrowse.Root{Dir: workDir, Label: workDirVar},
		filebrowse.Root{Dir: configDir, Label: configDirVar},
		filebrowse.Root{Dir: marotte.DefaultUploadDir, Label: "the uploads directory"})
	return append(roots, extra...)
}

const (
	configDirVar = "KIRO_CONFIG_DIR"
	workDirVar   = "KIRO_WORK_DIR"
	toolsDirVar  = "MAROTTE_TOOLS_DIR"
)

// additionalDirRoots labels each granted additional directory by its position in the stored list;
// an unreadable config.json mounts none.
func additionalDirRoots(granted []string, positions []int, err error) []filebrowse.Root {
	if err != nil {
		return nil
	}
	roots := make([]filebrowse.Root, len(granted))
	for i, dir := range granted {
		roots[i] = filebrowse.Root{Dir: dir, Label: fmt.Sprintf("%s entry %d", settings.KeyAdditionalDirectories, positions[i])}
	}
	return roots
}

// Unset yields nil. LENIENT and fail-SAFE: a malformed entry, a range included, is logged by its
// position and skipped, falling back to the socket peer, never trusting a forwarded header.
func parseTrustedProxies(raw string) []netip.Prefix {
	var prefixes []netip.Prefix
	var rejected []int
	for i, entry := range strings.Split(raw, ",") {
		parsed, invalid := httpserver.ParseCIDRs([]string{entry})
		prefixes = append(prefixes, parsed...)
		if len(invalid) > 0 {
			rejected = append(rejected, i+1)
		}
	}
	if len(rejected) > 0 {
		slog.Warn("config: ignoring malformed TRUSTED_PROXIES entries (want one IP address each, not a range)",
			"positions", listPositions(rejected))
	}
	return prefixes
}

// listPositions renders one-based list positions for a warning about rejected entries. A rejected
// entry is reported by where it sits, never by its text: an operator who pastes a credential into
// the wrong setting must not find it in the log, and they can read the value in their own config.
func listPositions(positions []int) string {
	parts := make([]string, len(positions))
	for i, p := range positions {
		parts[i] = strconv.Itoa(p)
	}
	return strings.Join(parts, ", ")
}

// Unset yields nil, fully enforcing. Each entry ASSERTS the uid is already as privileged as this
// process. Malformed entries drop with one warning that reports a count, never the values.
func parseTrustedInstallUIDs(raw string) []int {
	uids, rejected := pin.ParseIdentities(raw)
	if rejected > 0 {
		slog.Warn("config: ignoring unusable TRUSTED_INSTALL_UIDS entries (want whole numbers above 0)",
			"invalid_count", rejected,
			"hint", "list only numeric uids, comma-separated, each an account already at least as privileged as this server")
	}
	return uids
}

// parseAllowedHosts parses ALLOWED_HOSTS into the Host gate that closes the DNS-rebinding hole
// CSRF alone leaves open (CWE-346). The gate is active whatever the list holds: beside the listed
// names it admits any IP-literal Host, which names no domain a rebinding page could hold, and a
// request from this host's own loopback. A malformed entry is dropped and warned by position.
func parseAllowedHosts(raw string) *httpserver.HostPolicy {
	entries := httpserver.SplitHostSetting(raw)
	// An unset or blank list admits localhost by name, so a published port opened at
	// http://localhost:<port> (a bridge peer, not loopback) is served; a rebinding page's
	// request carries its own name, never localhost. httpserver's WithLocalhostHost (ballot
	// 13434) is the library form: on a pin that ships it, use it and drop this default.
	if !slices.ContainsFunc(entries, func(e string) bool { return e != "" }) {
		entries = []string{"localhost"}
	}
	policy, refused := httpserver.ParseHostSetting(httpreply.AllowedHostsSetting, entries,
		httpserver.WithLoopbackExempt(true),
		httpserver.WithIPLiteralHosts(true),
		httpserver.WithHostResponder(httpreply.RefuseHost))
	if len(refused.Setting) > 0 {
		rejected := make([]int, len(refused.Setting))
		for i, p := range refused.Setting {
			rejected[i] = p + 1
		}
		slog.Warn("config: dropping malformed ALLOWED_HOSTS entries; they cannot match any browser-sent Host",
			"positions", listPositions(rejected),
			"hint", "use bare hostnames only (no scheme, path, or CIDR), e.g. marotte.example.com; IP addresses need no entry")
	}
	return policy
}

// notifyGateFromEnv reads notify.TokenEnv through envx's file convention. Unset is the door off
// with no error; a configured but unusable token is an error.
func notifyGateFromEnv() (notify.Gate, error) {
	value, err := envx.Secret(notify.TokenEnv)
	if _, missing := errors.AsType[*envx.MissingError](err); missing {
		return notify.Gate{}, nil
	}
	if err != nil {
		return notify.Gate{}, err
	}
	return notify.ParseToken(value.Reveal())
}

// logNotifyPosture writes the boot's one line on whether the notify route admits a token.
func logNotifyPosture(cfg *Config) {
	if !cfg.NotifyGate.On() {
		slog.Info("notify route is off: " + notify.TokenEnv + " is unset, so POST /api/sessions/{session}/notify answers 401")
		return
	}
	slog.Info("notify route is on: " + notify.TokenEnv + " admits POST /api/sessions/{session}/notify and nothing else")
}
