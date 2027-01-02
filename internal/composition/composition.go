// Package composition wires all marotte services together and manages application lifecycle.
package composition

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/lifecycle"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/agent"
	"github.com/cplieger/marotte/internal/auth"
	"github.com/cplieger/marotte/internal/beat"
	"github.com/cplieger/marotte/internal/buildstamp"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/git"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/logctl"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp"
	"github.com/cplieger/marotte/internal/mcp/prewarm"
	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/powers"
	"github.com/cplieger/marotte/internal/preview"
	"github.com/cplieger/marotte/internal/push"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/ruleengine"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/server"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/specapproval"
	"github.com/cplieger/marotte/internal/sshhosts"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/version"
	"github.com/cplieger/marotte/internal/workspace"
	"github.com/cplieger/toolbelt/v3"
)

// App holds all wired-up services for the marotte server.
type App struct {
	again          *atomic.Bool
	Runtime        *agent.Runtime
	Server         *server.Server
	purgeScheduler *archive.PurgeScheduler
	mcpPrewarm     *prewarm.Runner
	tools          *toolsSlot
	// stopKiro cancels the background kiro-cli install, so shutdown need not wait it out.
	stopKiro func()
	// stopLeaseSweep stops the boot lease sweep and WAITS: a sweep in flight issues
	// one `inspect` per lease over the agent engine the teardown below is about to stop.
	stopLeaseSweep func()
	// stopKiroSeed stops the kiro-cli settings seed and waits for its goroutine.
	stopKiroSeed func()
	// stopKiroSettingsWatch stops the kiro-cli cli.json watch and waits for a report in flight.
	stopKiroSettingsWatch func()
	// stopToolsWatch stops the tools.json watch between ticks.
	stopToolsWatch func()
	// stopPRPoller stops the PR-status poller and waits for its goroutine.
	stopPRPoller func()
	// stopForgeKeeper stops the forge credential keeper and waits for its goroutine.
	stopForgeKeeper func()
	// stopForges ends the forge reads that run behind their callers and saves a renewed token, and waits.
	stopForges func()
	// stopAdmin ends the socket git's helper asks at, and waits for the answers under way.
	stopAdmin func()
	// stopGit ends the git status scans and actions that run on without their request, and waits.
	stopGit func()
	// stopMCPCallbacks ends the MCP store's change callbacks, and waits.
	stopMCPCallbacks func()
	// stopForgeSteering ends the forge steering syncs and waits for them.
	stopForgeSteering func()
	// stopKASHeal stops the KAS MCP file heal loop and waits for its goroutine.
	stopKASHeal func()
	// stopTempSweep stops the boot's stale temp cleanup and waits for its goroutine.
	stopTempSweep func()
	// stopRecentExpiry stops the Recently closed expiry runner and waits for its goroutine.
	stopRecentExpiry func()
	// stopSlowStart takes away the page that says marotte is still starting (saySlowStart).
	stopSlowStart func()
	// stopStoreSweep stops the removal of deleted chats' entries, stopSearchIndex the text index, stopBackups the nightly
	// backup, and closeStore closes the chats' database.
	stopStoreSweep  func()
	stopSearchIndex func()
	stopBackups     func()
	// stopKeyLook stops the look for a key file that was put back.
	stopKeyLook func()
	// stopConditions stops the look for what is wrong with marotte.
	stopConditions func()
	closeStore     func()
	// stopRuleEngine stops the Bots' rule engine and waits for its pass in flight.
	stopRuleEngine func()
	// stopToolsSteering waits for the boot's environment.md regeneration, which reads the tools engine.
	stopToolsSteering func()
	// stopBotFiles waits for the boot's pass over the Bots' files, which reads the chat store.
	stopBotFiles func()
	// stopSessionSweep stops the orphan session sweep and waits: a round in flight reads the runtime's resident sessions.
	stopSessionSweep func()
	// stopStepPrune stops the step-log prune's loop and waits for its evaluation in flight.
	stopStepPrune func()
	// stopApp ends the app's LIFETIME: what every process-bound component is parented on.
	stopApp func()
	// waitSignIn waits for the sign-in vault's goroutines, which end with the app's lifetime.
	waitSignIn func()
	// roots is never closed: the claims last until the process exits (heldRoots).
	roots *heldRoots
	// sshHosts is the SSH hosts service, nil when the SSH directory was refused.
	sshHosts *sshhosts.Service
	// sshDir's lock is the one-writer claim on ~/.ssh; Shutdown releases it last, after sshHosts.
	sshDir *sshhosts.Dir
}

// Build constructs all services and wires them together. staticFS is the embedded
// web UI; cfg must be treated as read-only from here on.
func Build(ctx context.Context, cfg *Config, staticFS fs.FS) (*App, error) {
	// Before anything that can refuse the start, so that its log says which version it was.
	logctl.Install()
	lifecycle.Begin(nil, "marotte", version.Build)

	if err := validateConfig(ctx, cfg); err != nil {
		return nil, fmt.Errorf("config validation failed:\n  %w", err)
	}

	again := new(atomic.Bool)
	// The app's lifetime: Build's ctx is context.Background() in production, so every
	// component whose work must not outlive the process is parented on appCtx.
	appCtx, stopApp := context.WithCancel(ctx)
	built := false
	defer cancelUnless(&built, stopApp)

	// The three paths a boot's blast radius derives from, on one line. KIRO_HOME decides whose KAS
	// session trees a sweep may delete and does not follow the config dir. After Install, or it
	// bypasses logfmt.
	slog.Info("boot paths resolved",
		"config_dir", cfg.ConfigDir, "work_dir", cfg.WorkDir, "kiro_home", workspace.KiroHome())
	logNotifyPosture(cfg)

	// Before the first write into any root: every writer below would otherwise run in a second
	// instance too, rendering its own state over the live one's.
	roots, claimErr := claimFolders(cfg)
	if claimErr != nil {
		return nil, fmt.Errorf("refusing to start: %w", claimErr)
	}
	// Before the first engine start, whose own leases carry the same stamp.
	sweepOwnSessionLeases(roots)

	// Backgrounded: the listener binds first, so a first-boot download is an unready verdict rather
	// than a missing server. Below Install because its early returns log synchronously.
	kiro := startKiroCLI(ctx, cfg)

	stopSlowStart := saySlowStart(cfg.ListenAddr, slowStart)
	defer cancelUnless(&built, stopSlowStart)
	db, err := store.Open(ctx, cfg.ConfigDir, version.Build, setupParts...)
	if err != nil {
		return nil, fmt.Errorf("refusing to start: %w", err)
	}
	closeStore := func() { shutdownWithin("the chats' database", db.Close) }
	defer cancelUnless(&built, closeStore)
	if db.Lost() {
		hint, left := db.LostText(ctx)
		slog.Error("the data is gone: until a person has chosen on the page between a backup and a fresh start, no agent and no Bot starts, no backup is made and nothing is deleted", "left", left, "hint", hint)
	}
	agentDirs := settings.AgentDirs{Workspace: cfg.WorkDir, Config: cfg.ConfigDir}
	set, chatsCame := openSettings(ctx, db, cfg, agentDirs)
	// Without the key marotte starts all the same, and who needs it says why.
	key := newKeyFile(ctx, db)
	seal, err := db.Keys().Sealer(ctx)
	if err != nil {
		seal = sealed.NewEphemeral() // the places in a list of the calls need one until the next start
	}
	settingsCalls, err := set.Handler(seal)
	if err != nil {
		return nil, fmt.Errorf("the calls of the settings: %w", err)
	}
	envAllow := func(name string) bool { return slices.Contains(set.Now().BridgeEnv, name) }
	logctl.SetDebug(set.Now().DebugLogs)
	rule.SetZone(set.Now().Zone())
	steer := newSteering(cfg, kiro.cliPath, func() []string {
		granted, _, _ := agentDirs.Assess(set.Now().AdditionalDirectories)
		return granted
	}, func() bool { return set.Now().BotsByAgents })
	regenerateSteering(ctx, steer.Generate)
	versions := &subject.Versions{}
	chatStore, err := chat.NewStore(db, chatsDir(cfg.ConfigDir), chat.WithVersions(versions))
	if err != nil {
		return nil, err
	}
	// Before the rule engine and the page, either of which can start a Bot's turn.
	restoreMemories(ctx, db, chatStore.Dir())
	own := newOwnLoops() // after all that can take long with a large database, or a lease ends before its job begins
	// The sign-in the agent engine is answered from, on the app's lifetime: its poll and renewals outlive a request.
	vault := signin.Open(own.watch(appCtx, loopSignIn), db.Setup(), db.Keys(), signinBackends()...)
	// A key that signs in waits for the yes to settings nobody here has confirmed.
	vault.KeepAPIKeyBack(func() bool { return !set.Now().May(settingsapi.Trusts) })
	startQASignIn(appCtx, vault, engineBackend)

	mcpStore, err := mcp.New(appCtx, cfg.ConfigDir, nil,
		mcp.WithWaitForReady(func(context.Context) (bool, bool) {
			v := set.Now()
			return v.MCPWaitForReady, v.Known()
		}),
		mcp.WithEnvProbe(kiroCLIEnvProbe(envAllow)))
	if err != nil {
		return nil, err
	}

	powersMgr := powers.NewManager(
		powers.NewCatalog(),
		mcpStore, kiro.cliPath, kiro.env, envAllow,
		filepath.Join(workspace.KiroHome(), "powers", "installed"),
	)

	leaseStore := openRunLeaseStore(ctx, db)

	presence := push.NewPresence()
	pushSvc := push.New(appCtx, set, db.Setup(), db.Keys(), push.WithPresence(presence))

	removes := removesIn(appCtx, roots, cfg.ConfigDir, workspace.KiroHome())
	// The second argument is whom this reaper answers for; only the workspace root is correct.
	sessionReaper := kirosession.New(filepath.Join(workspace.KiroHome(), kirocli.SessionsDirName), cfg.WorkDir, removes)
	// Closed by the server once its listener has bound; the destructive session sweep
	// waits on it. Created here because the sweep starts before the server is built.
	listenerBound := make(chan struct{})
	tabStore := openTabStore(ctx, db, set.Now().HistoryWindow())
	approvalStore := specapproval.NewStore(db.Setup())
	lockedSettings := new(lateLockSink)
	static, build, err := servedBundle(staticFS)
	if err != nil {
		return nil, err
	}
	// Before the deny list: the SSH directory it protects is the one the gate opened.
	home := os.Getenv("HOME")
	sshRunner := sshhosts.NewRunner(envAllow)
	sshDir, sshOff := openSSHDir(appCtx, home, os.Getuid(), sshRunner, sshhosts.DirSeams{})
	sshDirs, sshFiles := sshProtected(home, sshDir, cfg.BrowseRoots)
	sensitive := browseSensitive(cfg.ConfigDir, workspace.KiroHome(), sshDirs, sshFiles)
	set.CheckRootsWith(func(label, dir string) error { return sensitive.CheckRoot(filebrowse.Root{Label: label, Dir: dir}) })
	h := agent.New(own.watch(appCtx, loopRuns), cfg.WorkDir, engineSource{kiro: kiro, allow: envAllow}, chatStore,
		agent.WithSignIn(vault, engineBackend),
		agent.WithConfigDir(cfg.ConfigDir), agent.WithSettings(set), agent.WithStore(db), agent.WithMCPConfig(mcpStore), agent.WithPush(pushSvc),
		agent.WithSensitive(sensitive),
		agent.WithKASMCPRenderer(mcpStore),
		agent.WithDebugLogs(logctl.Debug, logctl.SetDebug),
		agent.WithPresence(presence),
		agent.WithTelemetryOffEnv(cfg.TelemetryOffVar),
		agent.WithBuild(build),
		agent.WithPowers(powersMgr),
		agent.WithSessionReaper(sessionReaper),
		agent.WithRunLeases(leaseStore),
		agent.WithServerAddr(cfg.LocalAddr),
		agent.WithTabs(tabStore),
		agent.WithSpecApprovals(approvalStore),
		agent.WithVersions(versions),
		agent.WithGovernanceLocksHook(lockedSettings.run),
		agent.WithEngineTrustHook(steeringTrustHook(steer)))
	chat.WithBroadcaster(h)(chatStore)
	chat.WithEpoch(h.Epoch)(chatStore)
	warmChats(ctx, tabStore, chatStore)
	stopStoreSweep := runBackground(own.watch(appCtx, loopChats), "deleted chats' entries", db.Run)
	stopSearchIndex := runBackground(appCtx, "chat search index", chatStore.RunIndex)
	stopBotFiles := runBackground(appCtx, "bot files", func(ctx context.Context) { syncBotFiles(ctx, chatStore) })
	stopRecentExpiry := runBackground(own.watch(appCtx, loopClosed), "recently closed expiry", h.Membership().RunRecentExpiry)
	// The manager notifies nothing before the routes serve, the keeper runs or a forge snapshot
	// is read, all after forgeNotify is wired below; forgeNotifier.notify logs a call that comes earlier.
	forgeNotify := &forgeNotifier{hub: h}
	socket := adminSocket(cfg.ConfigDir)
	forgesManager := forges.NewManager(cfg.ConfigDir, socket, db.Setup(), db.Keys(), forgeNotify.notify)
	forgesManager.Load(ctx)
	h.SetGitAccounts(gitAccounts(forgesManager))
	h.SetGitLook(forgesManager.Look)
	stopRuleEngine := startRuleEngine(own.watch(appCtx, loopRules), chatStore, h, set.WhenStarted())
	// Once at boot, so a Power installed from a shell before this start gets its
	// servers with no tab open; the runtime renders it again on every lock change.
	h.SyncPowers(ctx)

	// On the APP's lifetime, never Build's, or the sweep outlives App.Shutdown; backgrounded because a boot must
	// not wait.
	stopLeaseSweep := startLeaseSweep(appCtx, h.Runs().BootSweep, h.EngineReady())
	stopSessionSweep := startSessionSweep(own.watch(appCtx, loopKiroSession), sessionReaper, sessionHolders(chatStore, h), storeMadeAt(db, chatsCame), listenerBound)

	mcpRegistry := mcp.NewRegistryProxy()
	mcpPrewarm := prewarm.NewRunner(appCtx, mcpStore)
	mcpPrewarm.OnStatus = func(pkg string, serverIDs []string, state marotte.MCPPrewarmState) {
		h.Broadcast(ctx, marotte.NewEvent(marotte.EventMCPPrewarm, "", marotte.MCPPrewarmPayload{
			Package:   pkg,
			ServerIDs: serverIDs,
			State:     state,
		}))
	}
	mcpStore.SetIdentityProviderChange(h.IdentityProviderChange())
	mcpStore.SetIdentityProviderSignOut(h.SignOutOrganization)
	mcpStore.SetIdentityProviderStatus(h.MCPIdentityProviderStatus)
	mcpStore.SetClientSecretSetter(h)
	h.SetMCPOAuthClients(mcpStore)
	mcpStore.SetOnChange(func(ctx context.Context) {
		h.Broadcast(ctx, marotte.NewEvent(marotte.EventMCPConfigChanged, "", marotte.MCPConfigChangedPayload{}))
		mcpPrewarm.Run(ctx)
		// Nothing to forward: the persist renders KAS's own config file, whose watcher reconnects
		// in place, so a change reaches every LIVE session. A provider change also restarts the
		// engine (agent.Runtime.IdentityProviderChange).
	})
	mcpPrewarm.Run(ctx)

	steer.SetMCPSnapshot(func() steering.MCPSnapshot {
		return steering.MCPSnapshot{Servers: h.MCPSnapshot()}
	})
	h.SetMCPOnChange(func() { regenerateSteering(appCtx, steer.Generate) })
	steer.SetMemoryOn(deviceMemoryOn(h))
	healer := &kasHealer{heal: mcpStore.HealKASConfig, afterHeal: h.SyncPowers, every: kasHealInterval}
	h.SetPreSessionOpen(beforeSessionOpen(steer, healer))
	stopKASHeal := runBackground(appCtx, "kas mcp config heal", healer.run)
	h.SetChatSteering(steer.ChatDocs)

	adminMux := http.NewServeMux()
	forgesManager.RegisterGit(adminMux)
	key.changed = func(ctx context.Context) error {
		return errors.Join(vault.Reload(ctx), h.ReopenSecretStore(ctx), pushSvc.Reload(ctx), forgesManager.Reload(ctx))
	}
	key.registerNewKey(adminMux)
	stopAdmin := serveAdmin(socket, adminMux)

	stores := retentionStores{reaper: sessionReaper, clock: newAgeClock(ctx, db.Setup()), removes: removes}
	backups, err := newChatBackups(db, chatStore, stores.backups(set), func() *time.Location { return set.Now().Zone() }, db.Keys().ID)
	if err != nil {
		return nil, err
	}
	watch := watchConditions(ctx, cfg, db, backups, own, h.Broadcast)
	key.seen = watch.Again
	stopKeyLook := runBackground(own.watch(appCtx, loopKeyFile), "key file", key.run)
	stopConditions := runBackground(own.watch(appCtx, loopConditions), "what is wrong with marotte", watch.Run)
	stopBackups := runBackground(own.watch(appCtx, loopBackup), "nightly backup of the chats", backups.run)

	tools, err := wireToolsEngine(cfg, func() string { return set.Now().ToolCatalogURL }, h, newToolsGitHub(forgesManager.GitHub))
	if err != nil {
		return nil, err
	}
	stopToolsSteering := wireToolsSteering(appCtx, tools, steer)

	gitHandler := git.NewHandler(cfg.WorkDir, git.WithShowMax(filebrowse.WholeFileMax), git.WithEnvAllow(envAllow))
	ensureUploadDir()
	userHome, _ := os.UserHomeDir()
	fileChange := &fileChanges{hub: h, tabs: h.Membership(), slash: h, standing: h, workDir: cfg.WorkDir, kiroHome: workspace.KiroHome(), home: userHome}
	// The agent's file tools never reach tools.json: no workspace or additional directory may cover the config directory.
	fileHandler, err := filebrowse.New(sensitive, cfg.BrowseRoots,
		filebrowse.WithOwner(tools.manifest, tools),
		filebrowse.WithLiveRoots(func(context.Context) []filebrowse.Root {
			v := set.Now()
			return append(listRoots(settings.KeyBrowseRoots, v.BrowseRoots, nil), additionalDirRoots(agentDirs.Assess(v.AdditionalDirectories))...)
		}),
		filebrowse.WithChangeNotify(fileChange.changed),
		filebrowse.WithOpenInEditor(h.Membership().EditorTabAt))
	if err != nil {
		return nil, err
	}
	fileHandler.AllowToolOutputs(filepath.Join(workspace.KiroHome(), kirocli.SessionsDirName))
	fileHandler.AllowKiroSteering(workspace.KiroSteeringDir())
	proxies := trustedProxies(appCtx, cfg.TrustedProxies)
	authHandler := auth.NewHandler(vault, engineBackend,
		auth.WithTrustedProxies(proxies),
		auth.WithSignInHealth(h.SignInHealth))
	forgesHTTP := forges.NewHTTPHandler(forgesManager)

	prPoller := newPRStatusPoller(forgesManager, gitHandler, h, prPollGate(presence, pushSvc),
		forges.WithInventoryPush(versions, h), forges.WithViewers(presence))
	forgesHTTP.SetPoller(prPoller)
	forgeSteer := forgeNotify.wire(appCtx, prPoller, forgesManager, steer)
	forgeSteer.kick()
	stopPRPoller := runBackground(own.watch(ctx, loopPRs), "pr status poller", prPoller.Run)
	stopForgeKeeper := runBackground(own.watch(ctx, loopGitSignIns), "forge credential keeper", forges.NewKeeper(forgesManager).Run)

	// The transcript GET reads both. Injected post-construction because the store cannot import
	// the agent.
	chat.WithLiveTurn(h.TurnLiveAt)(chatStore)
	chat.WithOpenTurns(h.OpenTurns)(chatStore)
	chat.WithTakenDraft(h.TakenDraft)(chatStore)
	chat.WithHookStatusShown(h.Config().HookStatusShown)(chatStore)
	told := settledRuntime{Runtime: h, tools: tools}
	set.OnReadAgain(func(ctx context.Context, changed []string) {
		asked(ctx, db) // the start could not say it
		told.SettingsWritten(ctx, changed)
	})
	runsThatGo := h.RunsThatGo
	if !removes {
		runsThatGo = nil
	}
	set.CountsBackups(backups.tooMany)
	set.CountsLosses(countsLosses(chatStore, sessionReaper, runsThatGo))
	purgeScheduler := wireRetention(appCtx, set, chatStore, h, &stores)
	purgeScheduler.Start(own.watch(appCtx, loopRetention))
	stopStepPrune := runBackground(own.watch(appCtx, loopStepLogs), "step-log prune", func(ctx context.Context) { h.RunStepLogPrune(ctx, stores.prunesStepLogs(set)) })

	previewSigner, err := preview.NewSigner()
	if err != nil {
		return nil, fmt.Errorf("preview signer: %w", err)
	}
	// After the last failing step, so a refused Build leaves no service to close.
	sshOpt, sshSvc := wireSSHHosts(appCtx, sshDir, sshOff, sshRunner, h, steer)

	srv := server.New(
		server.WithSteering(steer),
		server.WithAgent(told),
		server.WithChats(chatStore),
		server.WithGit(gitHandler),
		server.WithFiles(fileHandler),
		server.WithDocDeleter(fileHandler),
		server.WithFileChanges(fileChange.changed),
		server.WithAuth(authHandler),
		server.WithPush(pushSvc),
		server.WithMCPConfig(mcpStore),
		server.WithMCPStatus(h.MCPRegistry()),
		server.WithMCPRegistry(mcpRegistry),
		server.WithForges(forgesHTTP),
		sshOpt,
		server.WithPreview(preview.New(cfg.WorkDir, sensitive, previewSigner, slog.Default())),
		server.WithMetrics(obs.Handler()),
		server.WithTools(tools),
		server.WithAccountUsage(h),
		server.WithChatBackups(backups.page),
		server.WithKeyFile(key),
		server.WithPolicy(h.Config()),
		server.WithGovernanceLocks(h.Config()),
		server.WithKiroDefaults(h.Config()),
		server.WithDefaultModels(h),
		// The recycle a security-profile change needs, or the policy view describes the
		// profile that was in force before it.
		server.WithPolicyReload(h),
		server.WithStaticFS(static),
		server.WithKiroCLI(kiro.cliPath, kiro.env, envAllow),
		server.WithKiroVersion(kiro.version),
		server.WithMovedVariables(movedStillSet()),
		server.WithKiroReady(kiro.ready),
		server.WithKiroRescan(kiro.rescan),
		server.WithConditions(func() []health.Condition { return own.now(watch) }, slices.Concat(watch.Checks(), own.checks())),
		server.WithStartFresh(func(ctx context.Context) error { return startFresh(ctx, db, again) }),
		server.WithAuthUnavailable(h.SignInRefused),
		server.WithListenAddr(cfg.ListenAddr),
		server.WithConfigDir(cfg.ConfigDir),
		server.WithSettings(set),
		server.WithSettingsCalls(settingsCalls),
		server.WithSensitive(sensitive),
		server.WithKASNode(func() string {
			return cfg.KASLookup.Find(workspace.KiroCLI{Binary: kiro.cliPath(), Version: kiro.version()}).Node
		}),
		server.WithTabs(tabStore),
		server.WithSpecApprovals(approvalStore),
		server.WithWorkDir(cfg.WorkDir),
		server.WithTrustedProxies(proxies),
		server.WithHostPolicy(cfg.HostPolicy),
		server.WithNotifyGate(cfg.NotifyGate),
		server.WithNotifyDeliverer(h.Notifier()),
		// ListenAndServe is callable twice and a second close panics.
		server.WithOnListen(sync.OnceFunc(func() { close(listenerBound) })),
	)
	lockedSettings.bind(appCtx, srv.ApplyGovernanceLocks)
	// The watch first: going live drops the kept document, so a seed listing before it would
	// not be kept for the first read.
	stopKiroSettingsWatch := startKiroSettingsWatch(srv.WatchKiroSettings)
	stopKiroSeed := startKiroSettingsSeed(appCtx, kiro.installed, srv.SeedKiroSettings)
	stopToolsWatch := startToolsWatch(own.watch(appCtx, loopTools), tools)

	// Backgrounded: the walk covers every folder below configDir, the home and the installed tools
	// included, and can take minutes there. Nothing at boot reads its result.
	stopTempSweep := runBackground(appCtx, "stale temp cleanup", func(ctx context.Context) {
		sweepStaleTemps(ctx, cfg.ConfigDir, cfg.WorkDir)
	})
	go own.run(appCtx)
	built = true
	return &App{
		again:                 again,
		Runtime:               h,
		Server:                srv,
		purgeScheduler:        purgeScheduler,
		mcpPrewarm:            mcpPrewarm,
		tools:                 tools,
		stopKiro:              kiro.stop,
		stopLeaseSweep:        stopLeaseSweep,
		stopKiroSeed:          stopKiroSeed,
		stopKiroSettingsWatch: stopKiroSettingsWatch,
		stopToolsWatch:        stopToolsWatch,
		stopPRPoller:          stopPRPoller,
		stopForgeKeeper:       stopForgeKeeper,
		stopForges:            func() { shutdownWithin("forge reads", forgesManager.Shutdown) },
		stopAdmin:             func() { shutdownWithin("git's questions for a sign-in", stopAdmin) },
		stopGit:               func() { shutdownWithin("git work", gitHandler.Shutdown) },
		stopMCPCallbacks:      func() { shutdownWithin("mcp change callbacks", mcpStore.Shutdown) },
		stopForgeSteering:     forgeSteer.close,
		stopKASHeal:           stopKASHeal,
		stopTempSweep:         stopTempSweep,
		stopRecentExpiry:      stopRecentExpiry,
		stopSlowStart:         stopSlowStart,
		stopStoreSweep:        stopStoreSweep,
		stopSearchIndex:       stopSearchIndex,
		stopBackups:           stopBackups,
		stopKeyLook:           stopKeyLook,
		stopConditions:        stopConditions,
		closeStore:            closeStore,
		stopRuleEngine:        stopRuleEngine,
		stopToolsSteering:     stopToolsSteering,
		stopBotFiles:          stopBotFiles,
		stopSessionSweep:      stopSessionSweep,
		stopStepPrune:         stopStepPrune,
		stopApp:               stopApp,
		waitSignIn:            vault.Wait,
		roots:                 roots,
		sshHosts:              sshSvc,
		sshDir:                sshDir,
	}, nil
}

// servedBundle is the page's files and the stamp of their build.
func servedBundle(staticFS fs.FS) (static fs.FS, build string, err error) {
	if static, err = fs.Sub(staticFS, "static"); err != nil {
		return nil, "", err
	}
	if build, err = buildstamp.Read(static); err != nil {
		return nil, "", fmt.Errorf("bundle build stamp: %w", err)
	}
	return static, build, nil
}

func deviceMemoryOn(h *agent.Runtime) func() bool {
	return func() bool {
		m := h.Config().DeviceMemory()
		return m != nil && m.Mode != marotte.DeviceMemoryOff
	}
}

func beforeSessionOpen(steer *steering.Generator, healer *kasHealer) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := renderForTrust(ctx, steer); err != nil {
			return err
		}
		healer.healOnce(ctx, "session_open")
		return nil
	}
}

// openSettings opens the settings, which a person has to confirm when something here is older than they are or came with
// a restore. chatsCame says the latter; in doubt it is true.
func openSettings(ctx context.Context, db *store.DB, cfg *Config, dirs settings.AgentDirs) (set *settings.Store, chatsCame bool) {
	unasked, err := db.Unasked(ctx)
	unasked = unasked || err != nil
	set = settings.Open(ctx, db.Setup(), dirs, settings.Past{
		// The file of the version before counts as a sign alone.
		HasData: !db.Created() || isThere(filepath.Join(cfg.ConfigDir, "config.json")) || holdsAnything(chatsDir(cfg.ConfigDir)) || holdsAnything(filepath.Join(workspace.KiroHome(), kirocli.SessionsDirName)),
		Unasked: unasked,
	})
	if err == nil && set.Known() {
		asked(ctx, db)
	}
	if unasked {
		// Also for the starts after this one: the command has done it for a restore, and nobody for a file that was copied in.
		err = errors.Join(err, store.Remade(ctx, cfg.ConfigDir))
	}
	if err != nil {
		slog.Warn("settings: whether the chats came with a restore is not known; the next start asks again", "error", err)
	}
	return set, unasked
}

// asked says that a person is asked about the settings over the chats of db.
func asked(ctx context.Context, db *store.DB) {
	if err := db.Asked(ctx); err != nil {
		slog.Warn("settings: that you were asked about them could not be saved, so the next start asks again", "error", err)
	}
}

func isThere(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// holdsAnything reports whether dir has an entry; in doubt it does.
func holdsAnything(dir string) bool {
	entries, err := os.ReadDir(dir)
	return len(entries) > 0 || err != nil && !errors.Is(err, fs.ErrNotExist)
}

// browseSensitive is the deny list the file browser, its search and exports, the preview, the docs scanner, prompt
// mentions and attachments, and the agent's file and search requests share:
// the config dir's entries, SSH's paths, and kiro-cli's key folder (the gateway key) wherever KIRO_HOME points.
func browseSensitive(configDir, kiroHome string, dirs, files []string) filebrowse.Sensitive {
	dirs = append(slices.Clone(dirs), filepath.Join(kiroHome, "keys"))
	return filebrowse.NewSensitive(configDir).WithProtectedDirs(dirs...).WithProtectedFiles(files...)
}

// startFresh takes a person's word to begin with nothing, and ends marotte for a start with files that open (App.Again).
func startFresh(ctx context.Context, db *store.DB, again *atomic.Bool) error {
	if err := db.StartFresh(ctx); err != nil {
		return err
	}
	slog.Info("marotte begins with nothing in the place of the data that is gone, and starts again")
	again.Store(true)
	return syscall.Kill(os.Getpid(), syscall.SIGTERM)
}

// Again says that marotte ended to start again.
func (a *App) Again() bool { return a.again != nil && a.again.Load() }

// Run starts the HTTP server and blocks until shutdown, which the server handles itself.
func (a *App) Run() error {
	callIfSet(a.stopSlowStart)
	err := a.Server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		slog.Info("HTTP server shut down cleanly")
		return nil
	}
	if err != nil {
		slog.Error("HTTP server", "error", err)
		a.shutdownHub()
	}
	return err
}

// Shutdown stops background services, mostly in reverse order; a comment marks each step whose
// position is load-bearing. Every member is treated as optional: a panic on a service never
// started would abort the teardown of the rest.
func (a *App) Shutdown() {
	callIfSet(a.stopSlowStart) // still up when Run was never reached
	// Early: its tick reaches the engine Close ends.
	callIfSet(a.stopToolsWatch)
	callIfSet(a.stopPRPoller)
	callIfSet(a.stopForgeKeeper)
	callIfSet(a.stopAdmin)
	// Before the runtime's teardown: a fill that stores a repository page notifies the hub.
	callIfSet(a.stopForges)
	callIfSet(a.stopGit)
	callIfSet(a.stopKASHeal)
	callIfSet(a.stopTempSweep)
	// Before the runtime's teardown: an expiry in flight emits through the runtime's hub.
	callIfSet(a.stopRecentExpiry)
	// Before the runtime's teardown: a delivery in flight places its prompt through the runtime.
	callIfSet(a.stopRuleEngine)
	// Before stopKiro because this stop WAITS: a sweep reaches KAS over the agent engine the
	// runtime teardown is about to stop, so the reverse order leaves one mid-inspect.
	callIfSet(a.stopLeaseSweep)
	callIfSet(a.stopBotFiles)
	callIfSet(a.stopSessionSweep)
	callIfSet(a.stopStepPrune)
	callIfSet(a.stopKiroSeed)
	callIfSet(a.stopKiroSettingsWatch)
	callIfSet(a.stopKiro)
	if a.purgeScheduler != nil {
		a.purgeScheduler.Stop()
	}
	// Before the prewarm stop: a callback in flight may still queue an install, which that stop
	// then cancels and waits for.
	callIfSet(a.stopMCPCallbacks)
	if a.mcpPrewarm != nil {
		a.mcpPrewarm.Stop()
	}
	// Immediately BEFORE the runtime's teardown and no earlier: sooner would signal the
	// push service's Done while the poller that consults it is still running.
	callIfSet(a.stopApp)
	a.shutdownHub()
	// After the runtime's teardown, which closes the turns that are still open.
	callIfSet(a.stopStoreSweep)
	callIfSet(a.stopSearchIndex)
	callIfSet(a.stopBackups)
	callIfSet(a.stopKeyLook)
	callIfSet(a.stopConditions)
	// After the runtime's teardown, which may still call the vault, and before the database closes: the vault saves a
	// renewal last.
	callIfSet(a.waitSignIn)
	callIfSet(a.closeStore)
	// With stopToolsSteering and for its reason: a sync's Generate queues behind the boot
	// regeneration and reads the engine Close ends.
	callIfSet(a.stopForgeSteering)
	// Last: the boot regeneration may wait in Inventory, which takes no ctx (each probe keeps
	// toolbelt's own 10s timeout), so the wait can outlast a stop and must not hold back the two
	// above. A job event after the hub's teardown is dropped.
	callIfSet(a.stopToolsSteering)
	if a.tools != nil {
		a.tools.close()
	}
	// After stopToolsSteering: a steering regeneration reads the SSH hosts. Close waits for the running
	// verification jobs, then the directory's lock goes.
	if a.sshHosts != nil {
		_ = a.sshHosts.Close()
	}
	if a.sshDir != nil {
		_ = a.sshDir.Close()
	}
	runtime.KeepAlive(a.roots)
}

// hubStopGrace bounds the runtime teardown App.Shutdown owns: the signal context is already
// cancelled here, so a derived budget would be zero. 10s is the runtime's PTY teardown ceiling.
const hubStopGrace = 10 * time.Second

// shutdownHub tears the runtime down on that budget and LOGS an expiry: both callers are
// terminal paths with nobody above them to return an error to.
func (a *App) shutdownHub() {
	if a.Runtime == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), hubStopGrace)
	defer cancel()
	if err := a.Runtime.Shutdown(ctx); err != nil {
		slog.Error("agent runtime shutdown did not finish within the grace period",
			"grace", hubStopGrace, "error", err)
	}
}

// App's function members have no nil-safe receiver.
func callIfSet(fn func()) {
	if fn != nil {
		fn()
	}
}

// cancelUnless calls cancel unless *built is true, read at call time through the pointer.
// Named rather than a closure so it does not count against Build's complexity ceiling.
func cancelUnless(built *bool, cancel context.CancelFunc) {
	if !*built {
		cancel()
	}
}

// chatRetention is the purge window: 0 deletes nothing, more deletes what is older. Days kept 0 deletes at the close, and
// -1 never.
func chatRetention(ctx context.Context, st *settings.Store) time.Duration {
	days, ok := st.DaysKept(ctx)
	if !ok || days <= 0 {
		return 0
	}
	return time.Duration(days) * 24 * time.Hour
}

// runRetention says how the run purge and the run-log sweep treat finished runs: every one, whatever its chat, ages out
// Days kept after its end (agent.PurgeFinishedRuns owns the settle a zero window still waits), none under Keep forever.
func runRetention(ctx context.Context, st *settings.Store) agent.RunRetention {
	days, ok := st.DaysKept(ctx)
	if !ok || days < 0 {
		return agent.RunRetention{}
	}
	return agent.RunRetention{Window: time.Duration(days) * 24 * time.Hour, Enabled: true}
}

// cleanupStaleTemps is a var so a test can hold the cleanup open.
var cleanupStaleTemps = filesafe.CleanupStaleTemps

// sweepStaleTemps removes orphan temps left by SIGKILL between CreateTemp and Rename, sparing
// anything under an hour old. configDir is swept recursively (no hand-kept writer list), workDir
// flat and first, because each pass takes its cutoff when it starts and configDir's can last.
// Failed and Unreadable are reported apart.
func sweepStaleTemps(ctx context.Context, configDir, workDir string) {
	const tempMaxAge = time.Hour
	for _, sweep := range []struct {
		dir  string
		opts []filesafe.SweepOption
	}{
		{workDir, nil},
		{configDir, []filesafe.SweepOption{filesafe.WithRecursive(true)}},
	} {
		res, err := cleanupStaleTemps(ctx, sweep.dir, tempMaxAge, sweep.opts...)
		if err != nil {
			slog.Debug("stale temp cleanup failed", "dir", sweep.dir, "error", err)
		}
		if res.Failed > 0 {
			slog.Warn("stale temp cleanup could not reclaim every orphan; they are accumulating on the volume",
				"dir", sweep.dir, "failed", res.Failed,
				"hint", "check ownership and mode on the paths logged at debug level")
		}
		if res.Unreadable > 0 {
			slog.Warn("stale temp cleanup could not enter every subdirectory; it may be hiding uncounted orphans",
				"dir", sweep.dir, "unreadable", res.Unreadable)
		}
		slog.Debug("stale temp cleanup done", "dir", sweep.dir, "removed", res.Removed)
	}
}

// eventHub is where the forge notifier broadcasts; *agent.Runtime is one.
type eventHub interface {
	Broadcast(ctx context.Context, evt marotte.ServerEvent)
}

// forgeNotifier is the forge manager's notify. Its poller and steering are
// set by wire after the manager is built, so a call before that logs and broadcasts
// nothing rather than dereferencing nil or silently skipping the drop.
type forgeNotifier struct {
	hub    eventHub
	poller *forges.PRStatusPoller
	steer  *forgeSteering
}

// notify drops a replaced account's inventory before any tab is told, so no
// tab re-reads the old account's entry, then syncs the steering file behind
// the caller.
func (n *forgeNotifier) notify(ctx context.Context, c forges.Change) {
	if n.poller == nil || n.steer == nil {
		slog.Error("forges: a change was notified before the forge poller was wired", "connection", c.ID)
		return
	}
	if c.AccountChanged {
		n.poller.DropInventory(c.ID)
	}
	n.hub.Broadcast(ctx, marotte.NewEvent(marotte.EventForgesChanged, "", marotte.ForgesChangedPayload{}))
	n.steer.kick()
}

// wire makes n notify poller and a steering sync over m that renders into steer,
// and returns that sync for the caller's boot run.
func (n *forgeNotifier) wire(appCtx context.Context, poller *forges.PRStatusPoller, m *forges.Manager,
	steer *steering.Generator,
) *forgeSteering {
	s := newForgeSteering(appCtx, m, steer.Generate)
	n.poller, n.steer = poller, s
	steer.SetForgeSnapshot(func() steering.ForgeSnapshot { return forgeSnapshot(m) })
	return s
}

// forgeSteering regenerates the steering file when its forge section moved.
type forgeSteering struct {
	// lifetime is a child of the app's, which close also ends: sync runs behind
	// context-free callers and must not outlive the process. gate orders each
	// kick's syncs.Add before close's end, so none is added once Wait may run.
	lifetime context.Context
	end      context.CancelFunc
	m        *forges.Manager
	generate func(context.Context) error
	last     steering.ForgeSnapshot
	syncs    sync.WaitGroup
	gate     sync.Mutex
	mu       sync.Mutex
}

func newForgeSteering(appCtx context.Context, m *forges.Manager, generate func(context.Context) error) *forgeSteering {
	lifetime, end := context.WithCancel(appCtx)
	return &forgeSteering{lifetime: lifetime, end: end, m: m, generate: generate}
}

// kick runs sync behind the caller, unless close has begun.
func (s *forgeSteering) kick() {
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.lifetime.Err() != nil {
		return
	}
	s.syncs.Go(s.sync)
}

// close cancels the syncs kick started, refuses any later kick, and waits for
// those in flight with no bound: a sync waits out a Generate that holds its lock
// past the cancel.
func (s *forgeSteering) close() {
	s.gate.Lock()
	s.end()
	s.gate.Unlock()
	s.syncs.Wait()
}

// shutdownWithin runs a component's Shutdown bounded by backgroundStopGrace, and logs when the
// grace runs out; what names the work it ends.
func shutdownWithin(what string, shutdown func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), backgroundStopGrace)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		slog.Warn("background work did not stop within the shutdown grace", "work", what, "grace", backgroundStopGrace, "error", err)
	}
}

// sync regenerates the steering file when the snapshot it renders moved.
func (s *forgeSteering) sync() {
	// Taken under mu, so last is never replaced by a snapshot older than it.
	s.mu.Lock()
	snap := forgeSnapshot(s.m)
	changed := !reflect.DeepEqual(s.last, snap)
	s.last = snap
	s.mu.Unlock()
	// Generate scans the workspace, so an unmoved snapshot skips it.
	if changed {
		regenerateSteering(s.lifetime, s.generate)
	}
}

// forgeSnapshot builds the steering forge snapshot from memory: one provider per connection, read
// live so a sign-in or a sign-out reaches the next chat at once.
func forgeSnapshot(m *forges.Manager) steering.ForgeSnapshot {
	rows := m.List()
	providers := make([]steering.ForgeProvider, 0, len(rows))
	for i := range rows {
		f := &rows[i]
		providers = append(providers, steering.ForgeProvider{
			Kind:  string(f.Kind),
			Host:  f.Host,
			User:  f.Username,
			Email: f.Email,
		})
	}
	return steering.ForgeSnapshot{Providers: providers}
}

// wireToolsEngine starts the tools engine in its slot. An error is a failure the boot stops on;
// a survivable one leaves the slot down with its reason.
func wireToolsEngine(cfg *Config, catalogURL func() string, h *agent.Runtime, github toolbelt.ForgeReader) (*toolsSlot, error) {
	tools := newToolsSlot(filepath.Join(cfg.ConfigDir, toolsManifestName), func() (*toolbelt.Engine, error) {
		return buildToolsEngine(cfg, catalogURL(), h, github)
	})
	tools.follow = func(e *toolbelt.Engine) error {
		return e.SetRefresh(cmp.Or(catalogURL(), defaultCatalogURL), cfg.ToolCatalogRefresh)
	}
	toolsDir, _ := cfg.Tools.use()
	tools.labels = folderLabels{{toolsDirVar, toolsDir}, {configDirVar, cfg.ConfigDir}}
	if err := tools.start(); err != nil {
		return nil, err
	}
	return tools, nil
}

// settledRuntime lets the tools engine hear of a save of the settings too.
type settledRuntime struct {
	*agent.Runtime
	tools *toolsSlot
}

func (r settledRuntime) SettingsWritten(ctx context.Context, keys []string) {
	r.Runtime.SettingsWritten(ctx, keys)
	if slices.Contains(keys, settings.KeyToolCatalogURL) {
		r.tools.catalogMoved()
	}
}

// bakedCommands are commands the Dockerfile's runtime stage installs; the engine reports which of
// them a host has.
var bakedCommands = []string{
	"git", "jq", "curl", "rg", "unzip", "xz", "ssh", "scp", "sftp", "ssh-keygen", "ssh-add", "ssh-keyscan",
	"openssl", "tar", "bash",
}

// defaultCatalogURL is where the catalog comes from when nobody set another place. A var for the tests.
var defaultCatalogURL = toolbelt.DefaultCatalogURL

// A failed enqueue only logs, since installed tools persist on the volume. A toolbelt.New failure
// is returned as is, for the slot to classify.
func buildToolsEngine(cfg *Config, catalogURL string, h *agent.Runtime, github toolbelt.ForgeReader) (*toolbelt.Engine, error) {
	toolsDir, err := cfg.Tools.use()
	if err != nil {
		return nil, err
	}
	catalogRefresh := &toolbelt.CatalogRefresh{
		URL:      cmp.Or(catalogURL, defaultCatalogURL),
		Require:  cfg.ToolCatalogRequire,
		Interval: cfg.ToolCatalogRefresh,
	}
	toolsEngine, err := toolbelt.New(&toolbelt.Config{
		ConfigDir:       cfg.ConfigDir,
		ToolsDir:        toolsDir,
		CatalogPath:     cfg.ToolCatalogPath,
		Refresh:         catalogRefresh,
		CatalogOverlays: cfg.ToolCatalogOverlays,
		Seed:            toolbelt.DefaultSeed(),
		System:          bakedCommands,
		GitHub:          github,
		OnJobChanged: func(j *toolbelt.Job) {
			h.Broadcast(context.Background(), marotte.NewEvent(marotte.EventToolJobChanged, "",
				marotte.ToolJobChangedPayload{Job: *j}))
			warnIfRateLimited(j)
			// Async because a job callback fires under the queue lock and must not
			// block; the call itself is idempotent.
			if j.State == toolbelt.JobDone {
				h.KickCodeIntelligence()
			}
		},
		OnJobOutput: func(jobID string, lines []string) {
			h.Broadcast(context.Background(), marotte.NewEvent(marotte.EventToolJobOutput, "",
				marotte.ToolJobOutputPayload{JobID: jobID, Lines: lines}))
		},
	})
	if err != nil {
		return nil, err
	}
	// The gate agent/code_intel.go consults; the boot fire below covers a volume that
	// already has servers but no lsp.json, later fires ride the job callback above.
	// Wired before the first job is enqueued: a job that finishes fires that callback
	// on the queue's goroutine, which reads what this sets.
	h.SetCodeIntelligence(filepath.Join(cfg.WorkDir, ".kiro", "settings", "lsp.json"), func() bool {
		inv, ierr := toolsEngine.Inventory()
		if ierr != nil {
			return false
		}
		for i := range inv.Tools {
			if inv.Tools[i].Lsp && !inv.Tools[i].Disabled && inv.Tools[i].Installed {
				return true
			}
		}
		return false
	})
	if _, _, rerr := toolsEngine.Reconcile(toolbelt.ReconcileFull); rerr != nil {
		slog.Warn("tools: boot reconcile not enqueued", "error", rerr)
	}
	if _, rerr := toolsEngine.RefreshCatalog(); rerr != nil {
		slog.Warn("tools: boot catalog refresh not enqueued", "error", rerr)
	}
	h.KickCodeIntelligence()
	return toolsEngine, nil
}

func newSteering(cfg *Config, kiroCLI func() string, additionalDirs func() []string, botsByAgents func() bool) *steering.Generator {
	toolsDir, _ := cfg.Tools.use()
	return steering.New(steering.Config{
		WorkDir: cfg.WorkDir, ConfigDir: cfg.ConfigDir, ToolsDir: toolsDir, ServerAddr: cfg.LocalAddr, KiroCLI: kiroCLI,
		AdditionalDirs: additionalDirs, BotsByAgents: botsByAgents,
	})
}

// steeringTrustHook renders environment.md for the trust of the engine about to spawn.
func steeringTrustHook(steer *steering.Generator) func(ctx context.Context, untrusted bool) error {
	return func(ctx context.Context, untrusted bool) error {
		steer.SetWorkspaceUntrusted(untrusted)
		return renderForTrust(ctx, steer)
	}
}

var errUntrustedSteering = errors.New("environment.md could not be rewritten for the untrusted agent engine, " +
	"so it may still route to repository .kiro content (see the server log)")

// renderForTrust regenerates environment.md and fails closed while the trust is untrusted and no untrusted render has
// landed: the file on disk may still route the agent to repository `.kiro/` steering and hook commands.
func renderForTrust(ctx context.Context, steer *steering.Generator) error {
	regenerateSteering(ctx, steer.Generate)
	if steer.UntrustedNotWritten() {
		return errUntrustedSteering
	}
	return nil
}

// regenerateSteering runs generate and logs its failure at ERROR, except the ctx's own error, which
// is a quiet stop. It judges the error alone, so a write failing while a cancel is pending logs.
func regenerateSteering(ctx context.Context, generate func(context.Context) error) {
	err := generate(ctx)
	if err == nil || isCtxErr(err) {
		return
	}
	slog.Error("steering: environment.md not written", "error", err)
}

// isCtxErr reports a cancellation or deadline at any depth.
func isCtxErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// wireToolsSteering lists the engine's installed tools in environment.md and regenerates it off the
// boot path, since a first inventory runs every tool's probe; without that regeneration the file
// lists no tools until the next session opens. stop cancels that regeneration and waits for it with
// no grace, unlike runBackground: the engine's Inventory ignores the context, and Shutdown closes
// the engine right after stop.
func wireToolsSteering(appCtx context.Context, tools *toolsSlot, steer *steering.Generator) (stop func()) {
	steer.SetToolsSnapshot(tools.installedTools)
	ctx, cancel := context.WithCancel(appCtx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		regenerateSteering(ctx, steer.Generate)
	}()
	return func() {
		cancel()
		<-done
	}
}

// warnIfRateLimited names the reset and the fix for a tools job that failed at a git site's
// rate limit, which at boot no Settings screen is open to show.
func warnIfRateLimited(j *toolbelt.Job) {
	if j.State != toolbelt.JobFailed || j.ErrorCode != toolbelt.ErrorCodeForgeRateLimited || j.RateLimit == nil {
		return
	}
	var hint string
	switch {
	case j.RateLimit.Family != forgeapi.FamilyGitHub.String():
		hint = "retry after the reset"
	case j.RateLimit.Secondary:
		hint = "GitHub's secondary rate limit was reached; retry after the reset"
	case j.RateLimit.Authenticated:
		hint = "the connected GitHub account's limit was reached; retry after the reset"
	default:
		hint = "connect a GitHub account in Settings -> Integrations to raise the limit"
	}
	resets := "unknown"
	if j.RateLimit.ResetAt > 0 {
		resets = time.UnixMilli(int64(j.RateLimit.ResetAt)).Format(time.RFC3339)
	}
	slog.Warn("tools: a git site's rate limit failed a tools job",
		"job", j.ID, "kind", j.Kind, "site", j.RateLimit.Family, "authenticated", j.RateLimit.Authenticated,
		"secondary", j.RateLimit.Secondary, "resets_at", resets, "hint", hint)
}

// logRootIntegrityRefusal reports a refusal one line per offending path, then the consequence. It
// does not touch /healthz: only the tools subsystem is off, and the Tools tab says why.
func logRootIntegrityRefusal(err error) {
	refusal, ok := errors.AsType[*toolbelt.RootIntegrityError](err)
	if !ok {
		slog.Error("tools engine disabled: a folder of the tools cannot be used")
		return
	}
	for _, f := range refusal.Findings {
		slog.Error("tools: this is no folder the tools can be installed in",
			"path", managedFolder(f.Path), "reason", f.Reason)
	}
	slog.Warn("tools engine disabled: marotte is running without the tools subsystem; "+
		"Settings -> Tools says why",
		"finding_count", len(refusal.Findings),
		"hint", "put a real directory in the place of each path above, then save tools.json in the file browser or restart")
}

// managedFolder names a folder of a toolbelt.RootIntegrityFinding by the setting it lies under.
func managedFolder(name string) string {
	switch name {
	case "ConfigDir":
		return configDirVar
	case "ToolsDir":
		return toolsDirVar
	}
	return toolsDirVar + "/" + name
}

// warnIfNoLSPEnabled nudges when no language server is enabled: kiro-cli scans PATH at
// session start, so a box without one silently lacks code intelligence.
func warnIfNoLSPEnabled(e *toolbelt.Engine) {
	inv, err := e.Inventory()
	if err != nil {
		return
	}
	for i := range inv.Tools {
		if inv.Tools[i].Lsp && !inv.Tools[i].Disabled {
			return
		}
	}
	slog.Warn("no language servers enabled; kiro code intelligence will be limited",
		"hint", "enable gopls (Go), typescript-language-server (TypeScript), or pyright (Python) in Settings -> Tools")
}

// ensureUploadDir creates the composer's upload target so the file handler can mount it, warning
// rather than failing. Needed because filebrowse's per-upload MkdirAll runs inside the mount's
// os.Root, and openMounts skips a root it cannot open.
func ensureUploadDir() {
	if err := os.MkdirAll(marotte.DefaultUploadDir, 0o755); err != nil {
		slog.Warn("composer uploads will be refused until this directory exists",
			"path", marotte.DefaultUploadDir, "error", err)
	}
}

// openTabStore opens the open-tab set under the History window, ALWAYS returning a store: no store would take the four tab
// commands down.
func openTabStore(ctx context.Context, db *store.DB, window time.Duration) *tabs.Store {
	st, err := tabs.NewStore(ctx, db, window)
	if err != nil {
		slog.Error("the open tabs could not be read; none is shown and none can be opened until marotte starts again", "error", err)
	}
	return st
}

// warmChats opens the log of each chat an open tab shows, so its read position is projected from the first request.
func warmChats(ctx context.Context, st *tabs.Store, chats *chat.Store) {
	open, _ := st.List()
	for _, t := range open {
		if t.Kind != marotte.TabKindChat {
			continue
		}
		if err := chats.Warm(ctx, marotte.ChatID(t.Ref)); err != nil {
			slog.Warn("chat log not opened at boot, its unread state waits for the next read",
				"chat_id", logsafe.Field(t.Ref), "error", err)
		}
	}
}

// syncBotFiles writes each Bot's file that is not its record's, once at a start.
func syncBotFiles(ctx context.Context, chats *chat.Store) {
	if err := chats.SyncBotFiles(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("bots: their files were not checked at this start", "error", err)
	}
}

// openRunLeaseStore opens the durable run-lease store, ALWAYS returning one: a lease
// carries a run's wall clock and its origin, so refusing to open the store would
// leave every run unbounded, the opposite of what the record is for.
func openRunLeaseStore(ctx context.Context, db *store.DB) *runlease.Store {
	st, err := runlease.NewStore(ctx, db)
	if err != nil {
		slog.Error("the run leases could not be read; runs from before this start are not bounded and no run is removed", "error", err)
	}
	return st
}

// startRuleEngine builds the Bots' rule engine over the chat store and the runtime, wires it into the runtime, and
// runs it until ctx ends.
func startRuleEngine(ctx context.Context, chats ruleengine.Store, h *agent.Runtime, confirmed <-chan struct{}) (stop func()) {
	eng := ruleengine.New(h.RuleDeps(chats))
	h.SetRuleEngine(eng)
	return runBackground(ctx, "rule engine", func(bctx context.Context) {
		for waits := true; waits; { // no Bot acts before
			select {
			case <-confirmed:
				waits = false
			case <-beat.Tick(bctx):
				beat.Turned(bctx)
			case <-bctx.Done():
				return
			}
		}
		if err := eng.Run(bctx); err != nil {
			slog.Error("the rule engine stopped", "error", err)
		}
	})
}

// gitAccounts reads m's accounts as the Bots' rules do.
func gitAccounts(m *forges.Manager) func() ([]rule.Account, bool) {
	return func() ([]rule.Account, bool) {
		rows, usable := m.Accounts()
		out := make([]rule.Account, len(rows))
		for i := range rows {
			r := &rows[i]
			out[i] = rule.Account{ID: r.ID, Forge: string(r.Kind), Login: r.Username, SignInAgain: r.MustSignInAgain()}
		}
		return out, usable
	}
}

// startLeaseSweep runs the boot lease sweep and RETRIES it once the first agent engine
// is ready. sweep is a method VALUE rather than the run surface, so the retry POLICY is
// testable with no agent runtime behind it.
func startLeaseSweep(ctx context.Context, sweep func(context.Context) bool,
	engineReady <-chan struct{},
) (stop func()) {
	return runBackground(ctx, "lease sweep", func(bctx context.Context) {
		if sweep(bctx) {
			return
		}
		select {
		case <-engineReady:
			sweep(bctx)
		case <-bctx.Done():
		}
	})
}

var (
	_ kirosession.Holder = (*chat.Store)(nil)
	_ kirosession.Holder = (*agent.Runtime)(nil)
)

// sessionHolders is every record outside KAS's own state that names a KAS session marotte will load again. A new
// one joins here; TestSessionHolders_HoldEveryPersistedSessionField fails on a stored session field none holds.
func sessionHolders(chats *chat.Store, residents *agent.Runtime) kirosession.Holders {
	return kirosession.Holders{
		Records: []kirosession.Holder{chats},
		Live:    []kirosession.Holder{residents},
	}
}

// storeMadeAt is when the chats' store was made, for the session sweep, and this start when nobody knows.
func storeMadeAt(db *store.DB, chatsCame bool) time.Time {
	if chatsCame { // the ones they took the place of can come back
		return time.Now()
	}
	at, err := db.MadeAt()
	if err != nil {
		slog.Warn("when the chats' database was made cannot be read, so Kiro sessions from before this start stay", "error", err)
		return time.Now()
	}
	return at
}

// startSessionSweep runs the orphan session sweep once gate closes, then hourly; stop cancels it and waits.
func startSessionSweep(ctx context.Context, r *kirosession.Reaper, h kirosession.Holders, since time.Time,
	gate <-chan struct{},
) (stop func()) {
	sweep := kirosession.NewOrphanSweep(r, h, since)
	return runBackground(ctx, "orphan session sweep", func(bctx context.Context) { sweep.Run(bctx, gate) })
}

// newPRStatusPoller builds the CI-flip notifier that fills the pull-request inventory. git answers
// which repos are checked out and their origins, forges joins them to connections; the lookup runs
// per sweep, so a later clone or connection is watched without a restart.
func newPRStatusPoller(mgr *forges.Manager,
	gitHandler *git.Handler, notifier forges.PRNotifier, gate func() forges.Gate, opts ...forges.PollerOption,
) *forges.PRStatusPoller {
	origins := func(rctx context.Context) []forges.RepoOrigin {
		remotes := gitHandler.RepoRemotes(rctx)
		out := make([]forges.RepoOrigin, 0, len(remotes))
		for _, r := range remotes {
			out = append(out, forges.RepoOrigin{Dir: r.Name, WebBase: r.WebBase, Slug: r.Slug})
		}
		return out
	}
	return forges.NewPRStatusPoller(forges.NewManagerPRSource(mgr, origins), notifier, gate, opts...)
}

// prPollGate opens the PR-status poller's sweep while a client is connected on the
// stream, or while the pull-request notice is enabled and a subscription exists to
// receive it. A subscription alone keeps nothing open: a browser stays subscribed
// with every tab closed, and the notice defaults off.
func prPollGate(presence *push.Presence, svc *push.Service) func() forges.Gate {
	return func() forges.Gate {
		return forges.Gate{Present: presence.AnyPresent(), Push: svc.Wants(marotte.PushKindPRStatus)}
	}
}

// backgroundStopGrace bounds how long a stop function waits for its goroutine. The wait stops a
// sweep inside a forge subprocess outliving Shutdown; cancellation reaches the subprocess through
// its context, so anything slower is a bug to log.
const backgroundStopGrace = 5 * time.Second

// runBackground starts fn on a cancellable child of ctx and returns the stop function that holds
// the cancel, since Build's context.Background() has no owner.
func runBackground(ctx context.Context, name string, fn func(context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(ctx)
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(backgroundStopGrace):
			slog.Warn("background loop did not stop within the shutdown grace",
				"loop", name, "grace", backgroundStopGrace)
		}
	}
}

// lateLockSink carries governance lock changes to a writer bound after the runtime
// that publishes them is built.
type lateLockSink struct {
	apply func(context.Context)
	mu    sync.Mutex
}

func (l *lateLockSink) run(ctx context.Context) {
	l.mu.Lock()
	apply := l.apply
	l.mu.Unlock()
	if apply != nil {
		apply(ctx)
	}
}

// bind installs the writer and applies the locks in force once, because a change
// published before the bind reached no writer.
func (l *lateLockSink) bind(ctx context.Context, apply func(context.Context)) {
	l.mu.Lock()
	l.apply = apply
	l.mu.Unlock()
	apply(ctx)
}

// kiroCLIEnvProbe answers an MCP ${NAME} reference from the environment kiro-cli inherits: this process's,
// read after DropListenerEnv, minus the bridge's credential screen. A withheld name reads withheld whether
// or not it is set, since setting it would not reach kiro-cli. A value starting with "()" is one KAS
// refuses to expand.
func kiroCLIEnvProbe(allow kirorelease.EnvAllow) mcp.EnvProbe {
	return func(name string) mcp.EnvRefCause {
		if kirorelease.Withholds(name, allow) {
			return mcp.EnvRefWithheld
		}
		v, ok := os.LookupEnv(name)
		if !ok || strings.HasPrefix(strings.TrimSpace(v), "()") {
			return mcp.EnvRefUnset
		}
		return mcp.EnvRefResolved
	}
}
