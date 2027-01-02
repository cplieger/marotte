package agent

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp"
	"github.com/cplieger/marotte/internal/push"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/settings"
)

// surfaceLock serializes the live pushes to one surface and is ready at its zero value. A channel rather than a
// sync.Mutex, so a waiter can give up with its caller and testing/synctest counts a parked waiter as durably blocked.
type surfaceLock struct {
	ch   chan struct{}
	once sync.Once
}

// lock takes a free lock even after ctx ended: a sync whose caller left still delivers what it found.
func (l *surfaceLock) lock(ctx context.Context) bool {
	l.once.Do(func() { l.ch = make(chan struct{}, 1) })
	select {
	case l.ch <- struct{}{}:
		return true
	default:
	}
	select {
	case l.ch <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (l *surfaceLock) unlock() { <-l.ch }

// heldContext is the context a lock holder pushes under: once it holds the lock, its caller leaving is no push
// failure to log or retry.
func heldContext(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }

// engineLive is what the engine last confirmed of the ignore list and the shell timeout; nil files or !terminalKnown
// is unconfirmed. Content collection's record is the engine's own (RefreshContentCollection).
type engineLive struct {
	ignoreFiles       []string
	terminalTimeoutMs int
	terminalKnown     bool
}

// syncLive sends the engine each live setting it has not confirmed, once for every session. They are read under the
// engine's live lock, so a later push never carries an older read. A down engine reads them itself at its spawn. A failed push keeps the record, so the next use resends.
func (o *engineOwner) syncLive(ctx context.Context, read func() *settings.Values) {
	if !o.liveLock.lock(ctx) {
		return
	}
	defer o.liveLock.unlock()
	ctx = heldContext(ctx)
	h, gen := o.current()
	if h == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, ignorePushTimeout)
	if cc, err := h.RefreshContentCollection(cctx); err != nil {
		slog.Error("content collection not pushed; model requests may still be opted in",
			"generation", gen, "enabled", cc.Enabled, "opt_in", cc.OptIn, "error", err)
	}
	cancel()
	now := read()
	if files := settings.AgentIgnoreList(now.AgentIgnoreFiles); !slices.Equal(o.live.ignoreFiles, files) &&
		notifyLive(ctx, h, marotte.MethodPolicyIgnoreFilesChanged, map[string]any{marotte.ParamIgnoreFiles: files}) {
		o.live.ignoreFiles = files
	}
	if ms := now.TerminalCommandTimeoutMs; (!o.live.terminalKnown || o.live.terminalTimeoutMs != ms) &&
		notifyLive(ctx, h, marotte.MethodTerminalSettingsChanged, marotte.TerminalSettingsParams(ms)) {
		o.live.terminalTimeoutMs, o.live.terminalKnown = ms, true
	}
}

func notifyLive(ctx context.Context, h engineHandle, method string, params any) bool {
	cctx, cancel := context.WithTimeout(ctx, ignorePushTimeout)
	defer cancel()
	if err := h.Notify(cctx, method, params); err != nil {
		slog.Warn("live setting not pushed; it is resent at the next chat message or settings write",
			"method", method, "error", err)
		return false
	}
	return true
}

// processLive serializes the syncs of the settings this server applies itself (log level, notification toggles)
// and of the KAS MCP file it renders. Each sync compares the settings with what its collaborator reports in force,
// so a value applied before the runtime existed, or never applied, is compared as it stands.
type processLive struct{ lock surfaceLock }

// syncProcessLive gives up once ignorePushTimeout or ctx's deadline passes, whichever is first, across the lock wait and
// the MCP render alike; what it skipped is retried at the next chat message or settings write.
func (rt *Runtime) syncProcessLive(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, ignorePushTimeout)
	defer cancel()
	p := &rt.processLive
	if !p.lock.lock(ctx) {
		warnIfLockWaitTimedOut(ctx, "settings: another live-settings sync held the lock past the bound; "+
			"the MCP render, log level and notification preferences are retried at the next chat message or settings write")
		return
	}
	defer p.lock.unlock()
	deadline, _ := ctx.Deadline()
	ctx = heldContext(ctx)
	now := rt.lifecycle.settings.Now()
	if !now.Known() {
		return
	}
	if rt.mcpRender != nil {
		if rendered, known := rt.mcpRender.RenderedWaitForReady(); !known || rendered != now.MCPWaitForReady {
			rctx, rcancel := context.WithDeadline(ctx, deadline)
			err := rt.mcpRender.RenderKASConfig(rctx)
			rcancel()
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				slog.Warn("settings: the MCP render waited past the bound; it is retried at the next chat message or settings write",
					"error", err)
			case errors.Is(err, mcp.ErrKASUnreadable):
				// The store reports each unreadable file state once.
			case err != nil:
				slog.Error("settings: re-rendering the MCP config failed; it is retried at the next chat message or settings write",
					"error", err)
			}
		}
	}
	if rt.debugLogs != nil && rt.setDebugLogs != nil && rt.debugLogs() != now.DebugLogs {
		rt.setDebugLogs(now.DebugLogs)
	}
	rt.syncRuleZone(ctx, now.Zone())
	if prefs := push.ResolvePreferences(now); rt.push != nil && !maps.Equal(rt.push.Preferences(), prefs) {
		rt.push.SetPreferences(prefs)
	}
}

// syncRuleZone lets the Bots' rules go by loc, and each page see when their next one is due by it.
func (rt *Runtime) syncRuleZone(ctx context.Context, loc *time.Location) {
	if !rule.SetZone(loc) || rt.rules == nil {
		return
	}
	rt.rules.ZoneMoved()
	chats, err := rt.chatStore.List(ctx)
	if err != nil {
		slog.Warn("bots: the pages do not show the next runs in the new time zone yet", "error", err)
	}
	for i := range chats {
		if chats[i].Bot != nil {
			rt.chatStore.AnnounceHeader(ctx, marotte.ChatID(chats[i].ID))
		}
	}
}

// warnIfLockWaitTimedOut logs msg when a lock wait under ctx ended on its deadline; a caller who left needs no line.
func warnIfLockWaitTimedOut(ctx context.Context, msg string) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		slog.Warn(msg)
	}
}
