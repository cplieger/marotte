package agent

import (
	"cmp"
	"context"
	"log/slog"

	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/translate"
)

// securityProfileID is the stored security_profile; empty when absent or invalid.
func securityProfileID(d settings.Document) string {
	var id string
	d.Into(settings.KeySecurityProfile, &id)
	return id
}

// knownProfile is id when it names a profile, else the default profile. Empty is the default; an unknown id falls
// back loudly rather than to nothing, which means Custom and would drop the fs_read floor on a typo.
func knownProfile(id string) string {
	if id == "" {
		return policyfile.DefaultProfile
	}
	if _, ok := policyfile.ProfileFor(id); !ok {
		slog.Warn("unknown security profile; falling back", "value", id, "fallback", policyfile.DefaultProfile)
		return policyfile.DefaultProfile
	}
	return id
}

// securityPresets resolves a security profile id into the KAS preset ids a chat or observer session opens with
// (SessionOpts.Presets).
func securityPresets(id string) []string {
	p, _ := policyfile.ProfileFor(knownProfile(id))
	return p.Presets
}

// settingsProfile is the profile a chat with none of its own is pinned to at its door.
func (rt *Runtime) settingsProfile(ctx context.Context) string {
	id, _ := rt.SecurityProfileChoice(ctx)
	return id
}

// SecurityProfileChoice is, from one snapshot of config.json, the Settings profile a chat with none of its own is
// pinned to (settingsProfile), and whether a readable generation names a known profile; while none does it is
// policyfile.DefaultProfile.
func (rt *Runtime) SecurityProfileChoice(ctx context.Context) (id string, saved bool) {
	doc, _ := rt.configDocument(ctx)
	if _, ok := policyfile.ProfileFor(doc.session.profile); ok {
		return doc.session.profile, true
	}
	return policyfile.DefaultProfile, false
}

// pinSecurityProfile gives a chat with no profile of its own the Settings profile at its door, so a later Settings
// change leaves it on the profile it opened with.
func (bc *bridgeCoordinator) pinSecurityProfile(ctx context.Context, chatID marotte.ChatID, rec *marotte.Chat) {
	if rec.SecurityProfile != "" {
		return
	}
	id := bc.settingsProfile(ctx)
	pinned := id
	if _, err := bc.chatStore.Mutate(durable.Context(ctx), chatID, func(c *marotte.Chat, ex bool) bool {
		if !ex || c.SecurityProfile != "" {
			pinned = c.SecurityProfile
			return false
		}
		c.SecurityProfile = id
		return true
	}); err != nil {
		slog.Error("security profile: pin the chat to the Settings profile", "chat_id", chatID, "error", err)
		return
	}
	rec.SecurityProfile = pinned
}

// MoveChatProfile is set_security_profile's header write and its effects on chatID alone (command.profileMover).
func (rt *Runtime) MoveChatProfile(ctx context.Context, chatID marotte.ChatID, to string) (found, changed bool, err error) {
	found, changed, err = rt.coord.moveProfile(ctx, chatID, to)
	if changed {
		rt.reloadChatProfile(chatID)
	}
	return found, changed, err
}

// moveProfile writes to into chatID's header. A chat with an open session goes on under the profile that session opened
// with (Chat.RunningProfile) until its next one, which files the line (landProfile); with none open the line stands here.
// The chat's profileLocks entry is held through the append, so the lines fall in the order the header moved.
func (bc *bridgeCoordinator) moveProfile(ctx context.Context, chatID marotte.ChatID, to string) (found, changed bool, err error) {
	unlock, err := bc.profileLocks.Lock(ctx, chatID)
	if err != nil {
		return false, false, err
	}
	defer unlock()
	open := bc.bridge.mgr.get(chatID) != nil
	from := ""
	if _, err = bc.chatStore.Mutate(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
		found = exists
		if !exists || c.SecurityProfile == to {
			return false
		}
		from = cmp.Or(c.RunningProfile, c.SecurityProfile)
		c.SecurityProfile = to
		if !open {
			c.RunningProfile = to
		}
		changed = true
		return true
	}); err != nil || !changed {
		return found, false, err
	}
	if !open {
		bc.appendProfileSwitched(ctx, chatID, from, to)
	}
	return found, true, nil
}

// landProfile records that chatID's session opened with opened, and files the line when the last one ran another. A pick
// made while it opened goes on waiting.
func (bc *bridgeCoordinator) landProfile(ctx context.Context, chatID marotte.ChatID, opened string) {
	ctx = durable.Context(ctx)
	unlock, err := bc.profileLocks.Lock(ctx, chatID)
	if err != nil {
		slog.Error("security profile: note what the chat's session runs", "chat_id", chatID, "error", err)
		return
	}
	defer unlock()
	from := ""
	if _, err := bc.chatStore.Mutate(durable.Context(ctx), chatID, func(c *marotte.Chat, exists bool) bool {
		if !exists || c.RunningProfile == opened {
			return false
		}
		from, c.RunningProfile = c.RunningProfile, opened
		return true
	}); err != nil {
		slog.Error("security profile: note what the chat's session runs", "chat_id", chatID, "error", err)
		return
	}
	if from != "" {
		bc.appendProfileSwitched(ctx, chatID, from, opened)
	}
}

// appendProfileSwitched writes one profile_switched entry; an unstarted chat gets none, nor does a profile that came
// back to where it was.
func (bc *bridgeCoordinator) appendProfileSwitched(ctx context.Context, chatID marotte.ChatID, from, to string) {
	ctx = durable.Context(ctx)
	if from == to || !bc.conversationStarted(ctx, chatID) {
		return
	}
	if err := translate.AppendBetweenTurns(ctx, broadcastFunc(bc.broadcast), bc.chatStore, chatID,
		marotte.EntryKindProfileSwitched, "", marotte.EntryProfileSwitched{From: from, To: to}); err != nil {
		slog.Error("security profile: record the switch", "chat_id", chatID, "error", err)
	}
}

// reloadChatProfile reloads chatID's resident session on the profile its header now names, in the background so the
// chat's next send does not wait on the load. It ends the session's background jobs, which the page asks about first,
// since a stricter profile must not wait for a job that never ends. A chat with none resident is left alone: the next
// door sends the header's profile.
func (rt *Runtime) reloadChatProfile(chatID marotte.ChatID) {
	sb := rt.bridge.mgr.get(chatID)
	lc, ok := rt.coord.turns.closeOwner(sb)
	if !ok {
		return
	}
	lc.markReloadCuttingJobs(sb)
	rt.lifecycle.goUnlessDraining(func() { rt.coord.reloadWhenUnheld(chatID, lc, sb) })
}

// reloadWhenUnheld loads chatID's next generation once nothing holds sb's marked reload. It waits itself because a
// kept chat's closer never closes it, so a reload a turn held would otherwise wait for the next send. A close the
// session refuses ends it, leaving the mark to the chat's next send, so a refusing session is never asked again here.
func (bc *bridgeCoordinator) reloadWhenUnheld(chatID marotte.ChatID, lc *chatLifecycle, sb *sharedBridge) {
	ctx, cancel := bc.lifecycle.derivedContext()
	defer cancel()
	for lc.awaitReloadUnheld(ctx, sb) && !bc.configHeld() && bc.bridge.mgr.get(chatID) == sb {
		refused := lc.closeRefusalCount()
		if err := bc.LoadSession(ctx, chatID); err != nil {
			slog.Warn("a chat's session could not reload in the background; its next message reloads it",
				"chat_id", chatID, "error", err)
			return
		}
		if lc.closeRefusalCount() != refused {
			return
		}
	}
}

// awaitReloadUnheld blocks until no hold refuses sb's marked reload, reporting whether the reload is still owed: false
// once the mark is gone (a door reloaded the chat), the life ended or ctx did.
func (lc *chatLifecycle) awaitReloadUnheld(ctx context.Context, sb *sharedBridge) bool {
	for {
		lc.mu.Lock()
		if lc.ended || lc.reloadFor != sb {
			lc.mu.Unlock()
			return false
		}
		if lc.blockerLocked(sb, 0) == holdKinds {
			lc.mu.Unlock()
			return true
		}
		changed := lc.changed
		lc.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}
