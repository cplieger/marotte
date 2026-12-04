package agent

import (
	"context"
	"log/slog"
	"sync"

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
		slog.Warn("unknown security profile; falling back", "value", id, "fallback", policyfile.DefaultProfile,
			"run_fallback", policyfile.DefaultRunProfile)
		return policyfile.DefaultProfile
	}
	return id
}

// securityPresets resolves a security profile id into the KAS preset ids a chat or observer session opens with
// (SessionOpts.Presets); runPresets resolves a parentless run host's.
func securityPresets(id string) []string {
	p, _ := policyfile.ProfileFor(knownProfile(id))
	return p.Presets
}

// runProfile is the profile a parentless run's host opens on: the stored id when it names a profile, else
// policyfile.DefaultRunProfile, so an unknown value counts as no choice.
func runProfile(id string) string {
	if _, ok := policyfile.ProfileFor(id); ok {
		return id
	}
	return policyfile.DefaultRunProfile
}

// runPresets is runProfile's presets.
func runPresets(id string) []string {
	p, _ := policyfile.ProfileFor(runProfile(id))
	return p.Presets
}

// settingsProfile is the profile a chat with none of its own is pinned to at its door.
func (rt *Runtime) settingsProfile(ctx context.Context) string {
	chat, _, _ := rt.SecurityProfileChoice(ctx)
	return chat
}

// SecurityProfileChoice is, from one snapshot of config.json, the Settings profile a chat with none of its own is
// pinned to (settingsProfile), the one a parentless run's host opens on (runProfile), and whether a readable
// generation names a known profile; while none does the chat profile is policyfile.DefaultProfile.
func (rt *Runtime) SecurityProfileChoice(ctx context.Context) (chat, run string, saved bool) {
	doc, _ := rt.configDocument(ctx)
	run = runProfile(doc.session.profile)
	if _, ok := policyfile.ProfileFor(doc.session.profile); ok {
		return doc.session.profile, run, true
	}
	return policyfile.DefaultProfile, run, false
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

// parkedProfiles holds, per chat, the profile a turn runs on while a pick made during it waits for the turn's close.
// mu is held from each header move or land's header read through the append of its line, so each move is filed once
// and the lines fall in the order the header moved: the chat's last line names the profile it runs.
type parkedProfiles struct {
	from map[marotte.ChatID]string
	mu   sync.Mutex
}

// moveProfile writes to into chatID's header and files the profile_switched entry where the agent starts running
// under it: at once between turns, else at the turn's close (landParkedProfile), since the reload waits for it. A
// finalizing turn and a standing park both still owe that land, so either parks.
func (bc *bridgeCoordinator) moveProfile(ctx context.Context, chatID marotte.ChatID, to string) (found, changed bool, err error) {
	p := &bc.parkedProfiles
	p.mu.Lock()
	from := ""
	if _, err = bc.chatStore.Mutate(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
		found = exists
		if !exists || c.SecurityProfile == to {
			return false
		}
		from, c.SecurityProfile = c.SecurityProfile, to
		changed = true
		return true
	}); err != nil || !changed {
		p.mu.Unlock()
		return found, false, err
	}
	if _, parked := p.from[chatID]; parked || bc.turns.turnUnlanded(chatID) {
		if !parked {
			if p.from == nil {
				p.from = map[marotte.ChatID]string{}
			}
			p.from[chatID] = from
		}
		p.mu.Unlock()
		return found, true, nil
	}
	bc.appendProfileSwitched(ctx, chatID, from, to)
	p.mu.Unlock()
	return found, true, nil
}

// landParkedProfile files a closed turn's parked move against the profile the chat ends it on, and nothing when the
// picks came back to the one it started on.
func (bc *bridgeCoordinator) landParkedProfile(ctx context.Context, chatID marotte.ChatID) {
	p := &bc.parkedProfiles
	p.mu.Lock()
	from, parked := p.from[chatID]
	delete(p.from, chatID)
	to, ok := "", false
	if parked {
		var rec *marotte.Chat
		if rec, ok = recordOrSkip(ctx, bc.chatStore, chatID, "parked security profile"); ok {
			to = rec.SecurityProfile
		}
	}
	if ok && to != from {
		bc.appendProfileSwitched(ctx, chatID, from, to)
	}
	p.mu.Unlock()
}

// appendProfileSwitched writes one profile_switched entry after the newest close; an unstarted chat gets none.
func (bc *bridgeCoordinator) appendProfileSwitched(ctx context.Context, chatID marotte.ChatID, from, to string) {
	ctx = durable.Context(ctx)
	if !bc.conversationStarted(ctx, chatID) {
		return
	}
	if err := translate.AppendBetweenTurns(ctx, broadcastFunc(bc.broadcast), bc.chatStore, chatID,
		marotte.EntryKindProfileSwitched, "", marotte.EntryProfileSwitched{From: from, To: to}); err != nil {
		slog.Error("set_security_profile: record the switch between turns", "chat_id", chatID, "error", err)
	}
}

// reloadChatProfile reloads chatID's resident session on the profile its header now names, in the background so the
// chat's next send does not wait on the load. A run's host session and a chat with none resident are left alone: the
// next door sends the header's profile.
func (rt *Runtime) reloadChatProfile(chatID marotte.ChatID) {
	sb := rt.bridge.mgr.get(chatID)
	lc, ok := rt.coord.turns.closeOwner(chatID, sb)
	if !ok {
		return
	}
	lc.markReload(sb)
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
			slog.Warn("a chat's session could not reload on its new security profile; its next message reloads it",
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
		if lc.blockerLocked(0) == holdKinds {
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
