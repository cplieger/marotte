package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notify"
	"github.com/cplieger/marotte/internal/preview"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/specapproval"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/toolbelt/v3/pin"
)

// Server holds shared state and registers all HTTP handlers.
type Server struct {
	forges     routeHandler
	ssh        routeHandler
	mcpConfig  routeHandler
	chats      routeHandler
	git        gitHandler
	files      routeHandler
	docDeleter docDeleter
	// fileChanges hears every file the docs page creates or deletes; nil hears nothing.
	fileChanges  func(ctx context.Context, ch filebrowse.Change)
	auth         routeHandler
	push         routeHandler
	mcpStatus    routeHandler
	accountUsage AccountUsageProvider
	chatBackups  func(context.Context) marotte.ChatBackups
	keyFile      keyFile
	policy       policyProvider
	policyReload policyReloader
	// governance answers the administrator's lock map; nil means nothing is locked.
	governance governanceLocks
	// kiroDefaults fills GET /api/settings' kiro_defaults; nil leaves it empty.
	kiroDefaults kiroDefaultsReader
	// defaultModels checks a chat.defaultModel write; nil checks nothing.
	defaultModels defaultModelSource
	agent         chatEngine
	steering      SteeringGenerator
	mcpRegistry   routeHandler
	staticFS      fs.FS
	// tabs is the open-tab set; nil (no config dir) answers an empty collection at version 0.
	tabs tabReader
	// preview serves /preview/ and its grant and stamp endpoints; nil leaves them unmounted.
	preview routeHandler
	// metrics serves GET /metrics; nil leaves the route unmounted.
	metrics http.Handler
	// specApprovals is the spec-phase approval record; nil (no config dir) means
	// the spec GET carries no approvals.
	specApprovals specApprovalReader
	cliRunner     cliRunner
	// kiroVersion is the install manager's active kiro-cli version; nil or "" means none.
	kiroVersion func() string
	// moved are the environment variables that do nothing any more and are still set.
	moved []marotte.MovedVariable
	// toolCatalogURL is the address of the settings that the tools engine was made with.
	toolCatalogURL string
	// kiroDocs memoizes the .kiro inventory; a pointer so the zero Server needs no init.
	kiroDocs *docsCache
	tools    toolsSource
	// kiroReady is the install manager's readiness verdict, re-read per /healthz.
	kiroReady func() (bool, pin.Reason)
	// kiroRescan re-derives the active version from disk; nil leaves the repair route unmounted.
	kiroRescan func(context.Context) (bool, error)
	// chatsUnavailable reports the database of the chats not open; nil reports none.
	chatsUnavailable func() bool
	// setupUnavailable reports the same of the database of what was set up.
	setupUnavailable func() bool
	// conditions says what is wrong with marotte itself, and standing are the checks of /healthz on that and on marotte's
	// own jobs.
	conditions func() []health.Condition
	standing   []health.Check
	// startFresh is store.DB's, and ends marotte, which begins again.
	startFresh func(context.Context) error
	// authUnavailable reads a latch, never a probe (see WithAuthUnavailable).
	authUnavailable func() bool
	// hostPolicy is the ALLOWED_HOSTS gate; nil accepts any Host.
	hostPolicy *httpserver.HostPolicy
	// notifyDeliverer is the chats the notify route delivers into; nil leaves the route unmounted.
	notifyDeliverer notify.Deliverer
	// onListen fires once per successful bind, before serving: the evidence that this process
	// serves its config dir.
	onListen   func()
	listenAddr string
	// settings is what people set.
	settings *settings.Store
	// settingsCalls are the calls below /api/settings/, nil for none.
	settingsCalls http.Handler
	configDir     string
	workDir       string
	// kasNode resolves the node binary KAS runs on; nil or "" means it cannot be located.
	kasNode func() string
	// sensitive is the file browser's deny list; the zero value is the one rooted at /config.
	sensitive filebrowse.Sensitive
	// heldKiroPrefs keeps the user's value of each kiro-cli setting a lock pins.
	heldKiroPrefs heldKiroPrefs
	kiroSettings  kiroSettingsCache
	// trustedProxies feeds clientIP; nil logs the unspoofable socket peer.
	trustedProxies func() []netip.Prefix
	acctUsage      acctUsageCache
	cliTimeouts    cliTimeouts
	// ready is true between listener bind and the shutdown signal.
	ready atomic.Bool
	// ignoredPublicWarned latches clientIP's one warning per process.
	ignoredPublicWarned atomic.Bool
	// notifyGate is the notify route's credential; the zero Gate is the door off.
	notifyGate notify.Gate
}

// Option configures a Server at construction time.
type Option func(*Server)

// WithSteering sets the steering generator used to produce environment.md for kiro-cli.
func WithSteering(g SteeringGenerator) Option { return func(s *Server) { s.steering = g } }

// WithAgent sets the agent runtime that owns the agent engine, its sessions and SSE broadcasts.
func WithAgent(a chatEngine) Option { return func(s *Server) { s.agent = a } }

// WithChats sets the chat store, whose own router owns the chat HTTP surface.
func WithChats(c routeHandler) Option { return func(s *Server) { s.chats = c } }

// WithGit sets the git handler for the /api/git endpoints.
func WithGit(g gitHandler) Option { return func(s *Server) { s.git = g } }

// WithFiles sets the file handler for workspace file read/write endpoints.
func WithFiles(f routeHandler) Option { return func(s *Server) { s.files = f } }

// WithDocDeleter sets what removes a Kiro docs row's files; nil answers the delete route 503.
func WithDocDeleter(d docDeleter) Option { return func(s *Server) { s.docDeleter = d } }

// WithFileChanges has the docs page's create and delete routes report the files they changed to fn before answering.
func WithFileChanges(fn func(ctx context.Context, ch filebrowse.Change)) Option {
	return func(s *Server) { s.fileChanges = fn }
}

// WithAuth sets the auth handler for login, logout, and whoami endpoints.
func WithAuth(a routeHandler) Option { return func(s *Server) { s.auth = a } }

// WithPush sets the push service used for Web Push notification delivery.
func WithPush(p routeHandler) Option { return func(s *Server) { s.push = p } }

// WithMCPConfig sets the route handler for MCP server configuration endpoints.
func WithMCPConfig(r routeHandler) Option { return func(s *Server) { s.mcpConfig = r } }

// WithMCPStatus sets the route handler for the MCP runtime status endpoint.
func WithMCPStatus(r routeHandler) Option { return func(s *Server) { s.mcpStatus = r } }

// WithMCPRegistry sets the route handler for the MCP registry proxy endpoint.
func WithMCPRegistry(r routeHandler) Option { return func(s *Server) { s.mcpRegistry = r } }

// WithPreview sets the sandboxed web-preview routes.
func WithPreview(r routeHandler) Option { return func(s *Server) { s.preview = r } }

// WithMetrics sets the Prometheus exposition GET /metrics serves. It sits behind the same
// ALLOWED_HOSTS gate as every route and has no login of its own.
func WithMetrics(h http.Handler) Option { return func(s *Server) { s.metrics = h } }

// WithForges sets the route handler for forge (GitHub/GitLab/Gitea) HTTP endpoints.
func WithForges(r routeHandler) Option { return func(s *Server) { s.forges = r } }

// WithSSH sets the route handler for the /api/ssh keys and hosts endpoints; nil leaves them unmounted.
func WithSSH(r routeHandler) Option { return func(s *Server) { s.ssh = r } }

// WithTools sets the source of the tools engine backing the /api/tools surface.
func WithTools(src toolsSource) Option { return func(s *Server) { s.tools = src } }

// keyFile is the file every saved secret is sealed with.
type keyFile interface {
	State(ctx context.Context) (marotte.KeyFile, error)
	BeginAnew(ctx context.Context) error
}

// WithStartFresh sets what takes a person's word to begin with nothing in the place of data that is gone.
func WithStartFresh(startFresh func(context.Context) error) Option {
	return func(s *Server) { s.startFresh = startFresh }
}

// WithKeyFile sets the key file; nil leaves its routes unmounted.
func WithKeyFile(k keyFile) Option { return func(s *Server) { s.keyFile = k } }

// WithChatBackups sets the source of GET /api/backups; nil leaves it unmounted.
func WithChatBackups(read func(context.Context) marotte.ChatBackups) Option {
	return func(s *Server) { s.chatBackups = read }
}

// WithAccountUsage sets the provider backing GET /api/account/usage.
func WithAccountUsage(p AccountUsageProvider) Option {
	return func(s *Server) { s.accountUsage = p }
}

// WithPolicy sets the Cedar policy provider backing GET /api/permissions and
// POST /api/permissions/explain. The rule writer needs no provider.
func WithPolicy(p policyProvider) Option {
	return func(s *Server) { s.policy = p }
}

// WithGovernanceLocks sets the lock map a write to a locked kiro-cli setting is
// checked against.
func WithGovernanceLocks(g governanceLocks) Option {
	return func(s *Server) { s.governance = g }
}

// WithKiroDefaults sets what GET /api/settings reports an unset three-state setting resolves to.
func WithKiroDefaults(k kiroDefaultsReader) Option {
	return func(s *Server) { s.kiroDefaults = k }
}

// WithDefaultModels sets what a chat.defaultModel write is checked against: the workspace's pin and the served
// model list.
func WithDefaultModels(d defaultModelSource) Option {
	return func(s *Server) { s.defaultModels = d }
}

// WithPolicyReload wires what a security-profile change needs after it persisted. Optional:
// unwired, live sessions keep the old presets and no client is told.
func WithPolicyReload(p policyReloader) Option {
	return func(s *Server) { s.policyReload = p }
}

// WithStaticFS sets the embedded filesystem serving the compiled web UI.
func WithStaticFS(staticFS fs.FS) Option {
	return func(s *Server) { s.staticFS = staticFS }
}

// WithKiroCLI sets the resolvers for the kiro-cli binary and its environment: resolvers
// because the install manager selects (and can switch) the active version after the bind.
// allow re-permits names the credential screen drops (kirorelease.Runner.Allow). kiro-cli runs
// in the WithWorkDir directory, whichever option comes first.
func WithKiroCLI(resolvePath func() string, resolveEnv func() []string, allow kirorelease.EnvAllow) Option {
	return func(s *Server) {
		s.cliRunner = &kirorelease.Runner{
			Path: resolvePath, Env: resolveEnv, Allow: allow, Dir: func() string { return s.workDir },
		}
	}
}

// WithKiroVersion sets the resolver for the active kiro-cli version GET /api/version answers,
// "" while none is active; unset, the answer names no kiro-cli version.
func WithKiroVersion(version func() string) Option {
	return func(s *Server) { s.kiroVersion = version }
}

// WithKiroReady sets the kiro-cli readiness verdict /healthz reports. Unset
// leaves the probe reflecting only that the listener is up.
func WithKiroReady(ready func() (bool, pin.Reason)) Option {
	return func(s *Server) { s.kiroReady = ready }
}

// WithChatsUnavailable sets the chats' leg /healthz reports. The handler runs per request, so it is a read of memory.
func WithChatsUnavailable(unavailable func() bool) Option {
	return func(s *Server) { s.chatsUnavailable = unavailable }
}

// WithAuthUnavailable sets the sign-in leg /healthz reports. It must be a LATCH read,
// not a probe: the handler runs per request. Unset leaves readiness with no auth leg.
func WithAuthUnavailable(unavailable func() bool) Option {
	return func(s *Server) { s.authUnavailable = unavailable }
}

// WithKiroRescan sets the disk-rescan hook the loopback repair route exposes.
// Unset leaves the route unmounted.
func WithKiroRescan(rescan func(context.Context) (bool, error)) Option {
	return func(s *Server) { s.kiroRescan = rescan }
}

// WithListenAddr sets the net.Listen address ListenAndServe binds. ListenAndServe refuses an empty one.
func WithListenAddr(addr string) Option { return func(s *Server) { s.listenAddr = addr } }

// WithSettings gives what people set; without it the defaults hold.
func WithSettings(st *settings.Store) Option { return func(s *Server) { s.settings = st } }

// WithSettingsCalls serves the calls of settings.Store.Handler.
func WithSettingsCalls(h http.Handler) Option { return func(s *Server) { s.settingsCalls = h } }

// WithToolCatalogURL says with which address of the settings the tools engine was made.
func WithToolCatalogURL(url string) Option { return func(s *Server) { s.toolCatalogURL = url } }

// WithMovedVariables names the environment variables that do nothing any more and are still set.
func WithMovedVariables(v []marotte.MovedVariable) Option { return func(s *Server) { s.moved = v } }

// WithConfigDir sets the configuration directory, which the page names.
func WithConfigDir(d string) Option { return func(s *Server) { s.configDir = d } }

// WithSensitive sets the deny list the `.kiro` docs scan refuses, the same value
// the file browser holds.
func WithSensitive(sensitive filebrowse.Sensitive) Option {
	return func(s *Server) { s.sensitive = sensitive }
}

// WithTabs wires the open-tab set GET /api/tabs reads. A nil store stays a nil INTERFACE
// (not a typed nil), so the handler's unwired branch is taken.
func WithTabs(st *tabs.Store) Option {
	return func(s *Server) {
		if st == nil {
			return
		}
		s.tabs = st
	}
}

// WithSpecApprovals wires the spec-phase approval record the spec GET reads. A nil store
// stays a nil INTERFACE (not a typed nil), so the handler's unwired branch is taken.
func WithSpecApprovals(st *specapproval.Store) Option {
	return func(s *Server) {
		if st == nil {
			return
		}
		s.specApprovals = st
	}
}

// WithKASNode sets how the node binary KAS runs on is found, which compiles hook matchers exactly
// as KAS will. It is called per request, because kiro-cli names its runtime entry only at its first
// start. Unset, a hook with a matcher cannot be created.
func WithKASNode(node func() string) Option { return func(s *Server) { s.kasNode = node } }

// WithWorkDir sets the workspace directory served by the file handler and git endpoints, and the
// directory kiro-cli runs in when it is absolute.
func WithWorkDir(d string) Option { return func(s *Server) { s.workDir = d } }

// WithTrustedProxies sets what answers, for each request, the reverse-proxy networks trusted when resolving the
// access-log client_ip. None trusts nothing, so the socket peer is logged.
func WithTrustedProxies(trusted func() []netip.Prefix) Option {
	return func(s *Server) { s.trustedProxies = trusted }
}

// WithHostPolicy sets the exact-match Host allowlist the security middleware
// applies before the CSRF check — the anti-DNS-rebinding gate. A nil policy
// accepts any Host.
func WithHostPolicy(p *httpserver.HostPolicy) Option {
	return func(s *Server) { s.hostPolicy = p }
}

// WithNotifyGate sets the notify route's credential, which the server refuses on every other route.
func WithNotifyGate(g notify.Gate) Option {
	return func(s *Server) { s.notifyGate = g }
}

// WithNotifyDeliverer mounts the notify route over d, the chats it delivers into.
func WithNotifyDeliverer(d notify.Deliverer) Option {
	return func(s *Server) { s.notifyDeliverer = d }
}

// WithOnListen registers a callback fired once the listener has SUCCESSFULLY bound (a bind
// failure never fires it). It runs on the bind goroutine ahead of serving, so it must not block.
func WithOnListen(fn func()) Option {
	return func(s *Server) { s.onListen = fn }
}

// New constructs a Server with the given options applied.
func New(opts ...Option) *Server {
	s := &Server{
		cliTimeouts: defaultCLITimeouts(),
		kiroDocs:    &docsCache{},
		settings:    settings.InMemory(settings.AgentDirs{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// routes is the route table ListenAndServe serves.
//
// Every route is a PLAIN PATH with the method gated in the handler: ServeMux's 405 fires only
// when no pattern matched, and the "/" SPA mount matches everything. Do not put a method
// back on a pattern here.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/", spaHandler(s.staticFS))
	registerAPIFallback(mux)
	s.agent.RegisterRoutes(mux)
	if s.notifyDeliverer != nil {
		mux.Handle(notify.Pattern, notify.NewHandler(s.notifyGate, s.notifyDeliverer))
	}
	mux.HandleFunc("/api/version", s.handleVersion)
	mux.HandleFunc("/api/diagnostics", s.handleDiagnostics)
	mux.HandleFunc("/api/kiro-settings", s.handleKiroSettings)
	s.chats.RegisterRoutes(mux)
	mux.HandleFunc(healthzPath, s.handleHealth)
	// Without it the "/" single-page app answers a stray trailing slash 200, which a prober reads as healthy.
	mux.Handle(healthzPath+"/", unknownEndpoint)
	// Registered explicitly, or the "/" single-page app answers a scrape with its HTML.
	if s.metrics != nil {
		mux.Handle(metricsPath, requireGET(s.metrics))
	}
	// Only when this server owns the install, so the route is absent rather than a misleading 503.
	if s.kiroRescan != nil {
		mux.Handle(kiroRescanPath, loopbackOnly(kiroRescanSurface, http.HandlerFunc(s.handleKiroRescan)))
	}
	mux.Handle(pprofPath, pprofHandler())
	s.auth.RegisterRoutes(mux)
	mux.HandleFunc("/api/steering", s.handleSteering)
	mux.HandleFunc("GET /api/bots/guide", s.handleBotGuide)
	// The exact app-owned pattern wins over toolbelt's subtree for EVERY method, keeping
	// "status" out of its {name} handlers.
	if s.tools != nil {
		api := &toolsAPI{src: s.tools}
		mux.Handle(toolsAPIPrefix, api)
		mux.Handle(toolsAPIPrefix+"/", api)
	}
	mux.HandleFunc("/api/tools/status", handleToolStatus)
	s.git.RegisterRoutes(mux)
	s.files.RegisterRoutes(mux)
	mux.HandleFunc("/api/settings", s.handleSettings)
	if s.settingsCalls != nil {
		mux.Handle("/api/settings/", s.tellsTheEngine(s.settingsCalls))
	}
	mux.HandleFunc("/api/tabs", s.handleTabs)
	mux.HandleFunc("/api/workspace/kiro-docs", s.handleKiroDocs)
	mux.HandleFunc("/api/workspace/kiro-docs/new", s.handleKiroDocNew)
	mux.HandleFunc("/api/workspace/kiro-docs/delete", s.handleKiroDocDelete)
	mux.HandleFunc("/api/specs", s.handleSpec)
	s.mcpConfig.RegisterRoutes(mux)
	s.mcpStatus.RegisterRoutes(mux)
	s.mcpRegistry.RegisterRoutes(mux)
	if s.forges != nil {
		s.forges.RegisterRoutes(mux)
	}
	if s.ssh != nil {
		s.ssh.RegisterRoutes(mux)
	}
	mux.HandleFunc("/api/permissions", s.handlePolicyView)
	mux.HandleFunc("/api/permissions/explain", s.handlePolicyExplain)
	mux.HandleFunc("/api/permissions/rules", s.handlePolicyRules)
	mux.HandleFunc("/api/permissions/profile", s.handlePolicyProfile)
	mux.HandleFunc("/api/account/usage", s.handleAccountUsage)
	if s.chatBackups != nil {
		mux.HandleFunc("/api/backups", s.handleChatBackups)
	}
	if s.conditions != nil {
		mux.HandleFunc("/api/conditions", s.handleConditions)
	}
	if s.keyFile != nil {
		mux.HandleFunc("/api/key-file", s.handleKeyFile)
		mux.HandleFunc("/api/key-file/new", s.handleNewKey)
	}
	if s.startFresh != nil {
		mux.HandleFunc("/api/store/start-fresh", s.handleStartFresh)
	}
	s.push.RegisterRoutes(mux)
	if s.preview != nil {
		s.preview.RegisterRoutes(mux)
	}
	s.registerTestHooks(mux)
	return mux
}

// ListenAndServe registers all routes and starts the HTTP server, blocking until SIGTERM/SIGINT.
func (s *Server) ListenAndServe() error {
	if s.listenAddr == "" {
		return errors.New("no listen address")
	}
	cspPolicy, err := buildCSPPolicy(s.staticFS)
	if err != nil {
		return fmt.Errorf("build CSP: %w", err)
	}

	// Inside securityMiddleware (only CSRF-checked requests are deduped) and inside the access
	// logger (a replay is still logged).
	idem := newIdempotencyCache(idempotencyTTL)
	defer idem.stop()

	// MaxHeaderValueCount is left at its default: a 431 is answered BELOW the middleware chain,
	// with no access-log line, request id or client_ip.
	handler := s.servedHandler(cspPolicy, idem)
	srv := httpserver.New(handler)
	srv.Addr = s.listenAddr

	// Bound up front so port-in-use surfaces synchronously.
	ln, err := listen(srv.Addr)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	s.ready.Store(true)
	// AFTER the bind, so nothing can read a failed bind as ownership.
	if s.onListen != nil {
		s.onListen()
	}
	// The bound ADDRESS, not the configured one: a misdirected boot's own output then says
	// which listener it got.
	slog.Info("Kiro Web UI listening", "addr", ln.Addr().String())

	// The pre-drain hook keeps the agent-before-server order: readiness flips, the runtime stops
	// bridges and streams, and only then does the HTTP drain run.
	runErr := httpserver.Run(ctx, srv, ln, httpserver.WithShutdownGrace(shutdownGrace), httpserver.WithPreDrain(func(drainCtx context.Context) {
		slog.Info("received signal, shutting down", "cause", context.Cause(ctx))
		s.preDrain(drainCtx)
	}))
	s.ready.Store(false) // no-op on the signal path; covers a serve failure
	return runErr
}

// preDrain is what runs before the HTTP drain, which waits for the handlers: a git action does not end with its request,
// so git is asked to end here, beside the agent runtime, or the drain would take the time it needs to clean up.
func (s *Server) preDrain(ctx context.Context) {
	s.ready.Store(false)
	var git sync.WaitGroup
	git.Go(func() {
		if err := s.git.Shutdown(ctx); err != nil {
			slog.Error("git did not end within the grace period", "error", err)
		}
	})
	if err := s.agent.Shutdown(ctx); err != nil {
		slog.Error("agent runtime shutdown did not finish within the grace period", "error", err)
	}
	git.Wait()
}

// shutdownGrace bounds the whole drain: it covers the engine stop (bridge.StopCeiling) plus the rest of the runtime's
// shutdown, and stays under Docker's default 10 s stop timeout, past which the container's processes are SIGKILLed.
const shutdownGrace = 9 * time.Second

// clientIP is the access log's client_ip. The first request whose ignored forwarding header names a
// public address warns once, because a reverse proxy missing from TRUSTED_PROXIES otherwise makes
// every line log the proxy's address silently.
func (s *Server) clientIP(r *http.Request) string {
	var trusted []netip.Prefix
	if s.trustedProxies != nil {
		trusted = s.trustedProxies()
	}
	res := httpserver.ResolveClient(r, trusted...)
	if res.IgnoredPublic && s.ignoredPublicWarned.CompareAndSwap(false, true) {
		slog.Warn("a peer outside TRUSTED_PROXIES forwarded a public client address; client_ip logs the peer instead",
			"peer", res.Peer.String(),
			"hint", "if a reverse proxy sits in front of marotte, add its address to TRUSTED_PROXIES; a client sending its own X-Forwarded-For also triggers this")
	}
	return res.IP.String()
}

const msgUnknownAPIEndpoint = "unknown endpoint"

const metricsPath = "/metrics"

func requireGET(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if httpreply.RequireMethod(w, r, http.MethodGet) {
			next.ServeHTTP(w, r)
		}
	})
}

// registerAPIFallback puts a 404 under the /api/ subtree, so an unmatched API path is not
// answered 200 with index.html by "/". Both spellings, or GET /api draws a 301.
func registerAPIFallback(mux *http.ServeMux) {
	mux.Handle(strings.TrimSuffix(apiPathPrefix, "/"), unknownEndpoint)
	mux.Handle(apiPathPrefix, unknownEndpoint)
}

// unknownEndpoint is the 404 for a path no route claims outside the single-page app.
var unknownEndpoint = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	httpreply.NotFound(w, msgUnknownAPIEndpoint)
})

// epochHeader names the server process on every /api answer: the hub's epoch, fixed for the process.
const epochHeader = "Marotte-Epoch"

// apiHeaders marks every /api answer uncacheable and names its process in epochHeader; a handler that
// sets Cache-Control itself still wins. Scoped by path so a non-API answer keeps its own policy, none
// included. The cleaned path counts too, so httpreply.CanonicalPaths' 400 for /x/../api/version carries both.
func (s *Server) apiHeaders(next http.Handler) http.Handler {
	noStore := httpserver.NoStore()(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean, _ := httpserver.CanonicalRequestPath(r.URL.Path)
		if isAPIPath(r.URL.Path) || isAPIPath(clean) {
			w.Header().Set(epochHeader, s.agent.Epoch())
			noStore.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// servedHandler is what ListenAndServe serves: the route table under the middleware stack.
func (s *Server) servedHandler(cspPolicy string, idem *idempotencyCache) http.Handler {
	return httpserver.Chain(s.routes(), s.middlewareStack(cspPolicy, idem)...)
}

// middlewareStack returns the middleware wrapping the route mux, OUTERMOST FIRST: access log,
// /api headers, recovery, security (CSP + ALLOWED_HOSTS + canonical path + CSRF), notify-token
// confinement, Fetch Metadata, the no-engine-wait read mark, compression, dedup. A method so the ORDER, a security property, is assertable without a port.
func (s *Server) middlewareStack(cspPolicy string, idem *idempotencyCache) []httpserver.Middleware {
	return []httpserver.Middleware{
		httpserver.Logging(
			// Skipped by path, or the long-lived stream logs one open-forever line.
			httpserver.WithSkipPaths("/api/events"),
			// The shell PTY is silenced by RESPONSE, not path, so every handshake refusal keeps its line.
			httpserver.WithSkipUpgrades(true),
			// A prober and a scraper call these every 15 to 60s, so their access lines log at Debug
			// whatever the status; a refused one surfaces through its gate's own Warn.
			httpserver.WithProbeLogLevel(healthzPath, metricsPath),
			httpserver.WithClientIPFunc(s.clientIP),
			// A preview path, an app view path and a mount's routes each carry a credential, so they log as the route
			// template.
			httpserver.WithTemplatePathsUnder(preview.PathPrefix, marotte.McpAppPathPrefix, marotte.McpAppMountPathPrefix),
		),
		// OUTSIDE every gate, so each gate's refusal carries it too.
		s.apiHeaders,
		httpserver.Recoverer(httpserver.WithRecoverResponder(httpreply.Refuse)),
		func(next http.Handler) http.Handler { return securityMiddleware(cspPolicy, s.hostPolicy, next) },
		confineNotifyToken(s.notifyGate),
		fetchMetadataGate,
		readsWithoutEngineWait,
		// OUTSIDE the dedup cache: the cache stores identity bytes, and a replay is coded for the
		// retry's own Accept-Encoding.
		compressJSON(),
		idem.middleware,
	}
}

func requirePOST(w http.ResponseWriter, r *http.Request) bool {
	return httpreply.RequireMethod(w, r, http.MethodPost)
}

// decodeBody applies LimitBody, decodes JSON into v, and returns true on success. On
// failure it writes a 400 and returns false.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return httpreply.DecodeBody(w, r, v, "bad request")
}

// healthzPath is the health route: no login, method gated to GET and HEAD.
const healthzPath = "/healthz"

// handleHealth answers 200 {"status":"ok"}, or 503 {"status":"unhealthy","reasons":[...]}
// listing every standing fault: not serving (startup or drain), a database that does not open, what is wrong with marotte
// itself as "code: sentence", the kiro-cli install verdict, then sign-in. runtime-health.ts reads them.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodHead)
		return
	}
	// One read of each leg per request, so a verdict moving mid-request cannot drop every reason.
	kiroFault := ""
	if s.kiroReady != nil {
		if ok, why := s.kiroReady(); !ok {
			kiroFault = cmp.Or(kiroReasonText(why), reasonUnavailable)
		}
	}
	chatsOK := s.chatsUnavailable == nil || !s.chatsUnavailable()
	setupOK := s.setupUnavailable == nil || !s.setupUnavailable()
	authOK := s.authUnavailable == nil || !s.authUnavailable()
	serving := s.ready.Load()
	checks := []health.Check{
		{Signal: health.SignalFunc(func() bool { return serving }), Reason: "starting up or shutting down"},
		{Signal: health.SignalFunc(func() bool { return chatsOK }), Reason: reasonChats},
		{Signal: health.SignalFunc(func() bool { return setupOK }), Reason: reasonSetup},
	}
	checks = append(checks, s.standing...)
	for _, reason := range []string{reasonInstalling, reasonRetrying, reasonUnavailable, reasonSettings} {
		checks = append(checks, health.Check{Signal: health.SignalFunc(func() bool { return kiroFault != reason }), Reason: reason})
	}
	checks = append(checks, health.Check{Signal: health.SignalFunc(func() bool { return authOK }), Reason: reasonSignIn})
	health.CheckHandler(checks...).ServeHTTP(w, r)
}

// confineNotifyToken refuses the notify token on every path but the notify route, so a leaked
// token opens no other door.
func confineNotifyToken(gate notify.Gate) httpserver.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !notify.IsRoute(r.URL.Path) && gate.Carries(r) {
				httpreply.Forbidden(w, "this token admits only POST /api/sessions/{session}/notify")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// listen binds addr. Its refusal names LISTEN_ADDR and the failure class, never the address: net.OpError carries it,
// and the boot logs this error.
func listen(addr string) (net.Listener, error) {
	lc := listenConfig()
	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err == nil {
		return ln, nil
	}
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return nil, fmt.Errorf("LISTEN_ADDR: %w", errno)
	}
	return nil, errors.New("LISTEN_ADDR: the address could not be bound")
}
