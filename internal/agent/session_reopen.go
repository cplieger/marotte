package agent

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

// markSessionsForReload is the one way a setting a session reads only at its door reaches resident chat sessions:
// each entry's life is marked (chatLifecycle.markReload) and closes from the chat's next door (reloadIfMarked).
func (rt *Runtime) markSessionsForReload(reason string) {
	marked := 0
	for _, sb := range rt.bridge.mgr.all() {
		if lc, ok := rt.coord.turns.closeOwner(sb); ok && lc.markReload(sb) {
			marked++
		}
	}
	slog.Info("open chats reload their session at their next message", "reason", reason, "marked", marked)
}

// reloadOpenChatsOnLessMemory reloads every open chat in the background once the device Memory choice is Use-only or
// Off, since only a new session reaches what KAS fixes at construction: Use-only's load route
// (kascap.SessionSpawn.LoadStatesMemory), and under memoryOffRule the memory tool grant and index. Waiting for the
// chat's next message is not enough: KAS starts turns of its own.
func (rt *Runtime) reloadOpenChatsOnLessMemory() {
	m := rt.config.DeviceMemory()
	if m == nil || (m.Mode != marotte.DeviceMemoryReadOnly && m.Mode != marotte.DeviceMemoryOff) {
		return
	}
	reloading := 0
	for chatID, sb := range rt.bridge.mgr.all() {
		lc, ok := rt.coord.turns.closeOwner(sb)
		if !ok {
			continue
		}
		lc.markReload(sb)
		reloading++
		rt.lifecycle.goUnlessDraining(func() { rt.coord.reloadWhenUnheld(chatID, lc, sb) })
	}
	slog.Info("open chats reload their session on a memory choice that keeps less", "mode", m.Mode, "reloading", reloading)
}

// MarkBotReload marks chatID's resident session for a reload, so an edited Bot's next open re-sends its role.
func (rt *Runtime) MarkBotReload(chatID marotte.ChatID) {
	if rt.coord.markChatReload(chatID) {
		slog.Info("bots: an edited Bot reloads its session at its next message", "chat_id", chatID)
	}
}

// markChatReload is markSessionsForReload's one-chat form. It reports whether it marked a resident session that was
// not marked yet.
func (bc *bridgeCoordinator) markChatReload(chatID marotte.ChatID) bool {
	sb := bc.bridge.mgr.get(chatID)
	lc, ok := bc.turns.closeOwner(sb)
	return ok && lc.markReload(sb)
}

// ModelWithdrawn marks chatID's session for a reload once the account stopped listing its model, so the chat's next
// message moves it to one the account has, as an opening does, in place of failing at the service.
func (bc *bridgeCoordinator) ModelWithdrawn(chatID marotte.ChatID) {
	if bc.markChatReload(chatID) {
		slog.Info("a chat's model is no longer listed; its next message moves it to another", "chat_id", chatID)
	}
}

// SecurityProfileChanged applies a persisted Settings profile change, the default for new chats: it reloads no
// resident session, since each chat keeps the profile its header names.
func (rt *Runtime) SecurityProfileChanged(ctx context.Context) {
	rt.reconcileSettingsWrite(ctx, "security profile")
	rt.Broadcast(ctx, marotte.NewEvent(marotte.EventPermissionsChanged, "",
		marotte.PermissionsChangedPayload{}))
}

// SettingsWritten is the after-write rule for a config.json write that brings none of its own. keys are the keys
// whose value changed; nil means either side did not parse, so any key may have moved.
func (rt *Runtime) SettingsWritten(ctx context.Context, keys []string) {
	if rt.membership != nil && (keys == nil || slices.Contains(keys, settings.KeyHistoryWindowHours) ||
		slices.Contains(keys, settings.KeyChatRetentionDays)) {
		rt.membership.HistoryWindowChanged()
	}
	if keys == nil || slices.Contains(keys, settings.KeySecurityProfile) {
		rt.SecurityProfileChanged(ctx)
		return
	}
	rt.ReconcileSessionSettings(ctx)
}

// sessionBaseline holds the session-door fingerprints every resident session opened under, or was marked to
// reload from. Set at construction, when none is resident yet.
type sessionBaseline struct {
	chat string
	mu   sync.Mutex
}

// ReconcileSessionSettings marks resident sessions for reload when a setting they read only at their door moved
// since the last reconcile, recomputes whether an engine restart is pending, and pushes the engine each live setting
// it has not confirmed, and returns once each push landed or failed. A config.json writer without its own after-write
// rule reaches it through SettingsWritten, which goes through SecurityProfileChanged when security_profile moved; a
// cli.json write calls it directly. An outside edit of config.json reaches it through the config.json watch's
// settings.Poll.
func (rt *Runtime) ReconcileSessionSettings(ctx context.Context) {
	rt.reconcileSettingsWrite(ctx, "session settings")
}

func (rt *Runtime) reconcileSettingsWrite(ctx context.Context, reason string) {
	deadline := time.Now().Add(ignorePushTimeout)
	rt.reconcileSessionSettings(ctx, reason, deadline)
	syncCtx, cancel := context.WithDeadline(ctx, deadline)
	rt.engine.syncLive(syncCtx, rt.liveSettings)
	cancel()
	rt.standing.refetchSoon()
}

// reconcileSessionSettings marks sessions for reload as the fingerprints moved, pushes the messaging switch to open
// chats, asks the engine owner whether a restart is now pending, and syncs what this server applies itself, waiting
// no later than deadline.
func (rt *Runtime) reconcileSessionSettings(ctx context.Context, reason string, deadline time.Time) {
	b := &rt.sessionSeen
	b.mu.Lock()
	chat, ok := rt.sessionFingerprint(ctx)
	reload := ok && chat != b.chat
	if ok {
		b.chat = chat
	}
	if reload {
		rt.markSessionsForReload(reason)
	}
	b.mu.Unlock()
	syncCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	// Read before the messaging push, which can spend the deadline and leave the read answering the default.
	retry := settings.RateLimitRetry(syncCtx, rt.lifecycle.configDir)
	rt.syncChatMessaging(syncCtx)
	if !retry {
		rt.coord.turns.endEveryAutoContinue()
	}
	rt.engine.reconcile(ctx)
	rt.syncProcessLive(syncCtx)
}
