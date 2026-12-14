package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
)

// engineHooks binds the engine owner to the runtime.
func (rt *Runtime) engineHooks() engineHooks {
	return engineHooks{
		resolve: rt.resolveEngine,
		spawned: rt.signin.engineSpawned,
		trust:   rt.trustHook,
		options: func(gen uint64) []bridge.Option {
			return []bridge.Option{
				bridge.WithGeneration(gen),
				bridge.WithRouter(genRouter{r: rt.router, gen: gen}),
				bridge.WithExitHook(func(bridge.ExitInfo) { rt.engine.onExit(gen) }),
				bridge.WithThroughputHook(func(code marotte.ThroughputOff) { rt.engine.throughputDegraded(gen, code) }),
				bridge.WithDetachHandler(func(d bridge.DetachedSession) {
					if h, _ := rt.engine.current(); h != nil {
						rt.answerDetached(h, d)
					}
				}),
			}
		},
		attach:    rt.attachEngineLane,
		interrupt: rt.snapshotInterrupted,
		claim:     rt.claimInterrupt,
		resume:    rt.resumeInterrupted,
		busy:      rt.engineBusy,
		publish:   rt.publishEngineStatus,
		ready:     rt.onEngineReady,
		ended:     rt.onEngineEnded,
		exit:      rt.onEngineExit,
		configReadable: func(ctx context.Context) bool {
			_, src := rt.configDocument(ctx)
			return src == fromDocument
		},
		configHeld: rt.configDoc.held,
		passClosed: func(id marotte.SessionID) { rt.reapSessions([]string{string(id)}) },
	}
}

// snapshotInterrupted is what an end of generation gen interrupts, from memory only: the runs the clock reads
// executing, the runs with an open step turn, the runs a driving write or a read-loop start left unsettled, less the
// runs with an unsettled stop; and the chats with an open turn. held is a restart's own snapshot, grown with the
// starts the read loop journalled after it.
func (rt *Runtime) snapshotInterrupted(gen uint64, held *interruptSet) interruptSet {
	set := interruptSet{runs: rt.interruptedRuns(gen, held)}
	if held != nil {
		set.chats = held.chats
		return set
	}
	for chatID := range rt.bridge.mgr.all() {
		if !marotte.IsRunHostChat(chatID) && rt.coord.turns.live(chatID) {
			set.chats = append(set.chats, chatID)
		}
	}
	slices.Sort(set.chats)
	return set
}

// interruptedRuns is snapshotInterrupted's run half, sorted.
func (rt *Runtime) interruptedRuns(gen uint64, held *interruptSet) []string {
	drive, stop := rt.runs.mutations.snapshot(gen)
	runs := map[string]bool{}
	if held != nil {
		for _, id := range held.runs {
			runs[id] = true
		}
	} else {
		for _, id := range rt.executingRuns() {
			runs[id] = true
		}
	}
	for _, id := range slices.Concat(drive, rt.router.takeStarted(gen)) {
		runs[id] = true
	}
	for _, id := range stop {
		delete(runs, id)
	}
	return slices.Sorted(maps.Keys(runs))
}

// executingRuns is every leased run still executing: bounded, or with a step turn open.
func (rt *Runtime) executingRuns() []string {
	var out []string
	leases := rt.runs.leaseStore().List()
	for i := range leases {
		if l := &leases[i]; l.Bounded() || (rt.runs.log != nil && rt.runs.log.hasOpen(l.WorkflowID)) {
			out = append(out, l.WorkflowID)
		}
	}
	return out
}

// claimInterrupt names cause on each snapshotted chat's open turns, first-wins, so whichever closer wins records
// the turn interrupted by the restart.
func (rt *Runtime) claimInterrupt(set interruptSet, cause string) {
	for _, chatID := range set.chats {
		for _, t := range rt.coord.turns.openTurnIDs(chatID) {
			rt.coord.turns.interrupt(chatID, t.ID, marotte.InterruptCause(cause))
		}
	}
}

// resumeInterrupted drives each run an engine end interrupted once the next engine is ready, through the one resume
// primitive (Runs.resumeIfInterrupted, which claims the heal budget): a chat-parented run by making its chat
// resident (the rehydrate path resumes every run of the chat's chain), a parentless one by loading its host session.
func (rt *Runtime) resumeInterrupted(ctx context.Context, set interruptSet) {
	chats := map[marotte.ChatID]bool{}
	for _, wf := range set.runs {
		l, leased := rt.runs.lease(wf)
		if !leased {
			continue
		}
		if l.Origin.ChatParented() && l.ChatID != "" {
			chats[marotte.ChatID(l.ChatID)] = true
			continue
		}
		rt.lifecycle.goUnlessDraining(func() { rt.resumeParentless(ctx, wf) })
	}
	for chatID := range chats {
		rt.lifecycle.goUnlessDraining(func() { rt.reopenForResume(ctx, chatID) })
	}
}

// reopenForResume makes an interrupted run's chat resident, whose rehydrate resumes the chain's runs, and opens it
// again on Runs.orphanResumeDelay while the open fails: a chat whose load failed holds no session, and nothing else
// reopens a chat with no tab or prompt. A chat that is gone ends the tries.
func (rt *Runtime) reopenForResume(ctx context.Context, chatID marotte.ChatID) {
	reopen := func(ctx context.Context) (failed bool) {
		_, release, err := rt.coord.openBridge(ctx, chatID, "")
		release()
		if err == nil || errors.Is(err, command.ErrChatGone) {
			return false
		}
		slog.Warn("an interrupted run's chat could not be reopened to resume it; trying again later",
			"chat_id", chatID, "delay", rt.runs.orphanResumeDelay, "error", err)
		return true
	}
	if !reopen(ctx) {
		return
	}
	rt.runs.retryResumeLater(rt.runs.runtimeSweep, reopen, func(tries int) {
		slog.Error("an interrupted run's chat could not be reopened by any try; its runs stay paused until it opens",
			"chat_id", chatID, "tries", tries)
	})
}

// resumeParentless resumes a parentless run, whose heal loads its host session, trying again as a chat's rehydrate
// does: once while KAS may still list it running, an unreadable run included, and while its resume fails.
func (rt *Runtime) resumeParentless(ctx context.Context, workflowID string) {
	resume := func(ctx context.Context) (failed bool) {
		return rt.runs.healResume(ctx, marotte.RunHostChatID(workflowID), workflowID) == resumeFailed
	}
	if !resume(ctx) {
		if st, ok := rt.runs.inspect(ctx, workflowID); ok && st.State.Status != marotte.RunStatusRunning {
			return
		}
	}
	rt.runs.retryResumeLater(rt.runs.runtimeSweep, resume, func(tries int) {
		slog.Error("an interrupted run could not be resumed by any try; it stays paused until it is resumed",
			"workflow_id", workflowID, "tries", tries)
	})
}

// engineBusy is what a restart now would interrupt: the chats with an open turn and the runs the snapshot would
// hold, by name, each run with its launching chat's name.
func (rt *Runtime) engineBusy() engineBusy {
	ctx := rt.lifecycle.shutdownCtx
	var b engineBusy
	all := rt.bridge.mgr.all()
	b.sessions = len(all)
	for chatID := range all {
		if !marotte.IsRunHostChat(chatID) && rt.coord.turns.live(chatID) {
			b.turns = append(b.turns, marotte.EngineBusyTurn{ChatID: chatID, Name: rt.coord.chatName(ctx, chatID)})
		}
	}
	slices.SortFunc(b.turns, func(x, y marotte.EngineBusyTurn) int {
		return compareChatIDs(x.ChatID, y.ChatID)
	})
	_, gen := rt.engine.current()
	drive, _ := rt.runs.mutations.snapshot(gen)
	leases := rt.runs.leaseStore().List()
	for i := range leases {
		if l := &leases[i]; l.Bounded() || (rt.runs.log != nil && rt.runs.log.hasOpen(l.WorkflowID)) || slices.Contains(drive, l.WorkflowID) {
			b.runs = append(b.runs, marotte.EngineBusyRun{
				WorkflowID: l.WorkflowID,
				Name:       rt.runs.leasedRunName(l),
				ChatName:   rt.coord.chatName(ctx, marotte.ChatID(l.ChatID)),
			})
		}
	}
	b.unsettled = !rt.runs.mutations.empty()
	b.launching = rt.runs.launching.Load() > 0
	return b
}

func compareChatIDs(x, y marotte.ChatID) int {
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	}
	return 0
}

func (rt *Runtime) publishEngineStatus(st *marotte.EngineStatus) {
	rt.bus.Broadcast(rt.lifecycle.shutdownCtx, marotte.NewEvent(marotte.EventEngineStatus, "", *st))
}

// onEngineReady runs after each generation is ready. The first one makes the boot observer pass (seedBoot), on which
// the administrator rules are read too.
func (rt *Runtime) onEngineReady(uint64) {
	rt.bootPass.Do(func() {
		rt.lifecycle.goUnlessDraining(func() {
			ctx, cancel := context.WithTimeout(rt.lifecycle.shutdownCtx, bootSeedTimeout)
			defer cancel()
			if err := rt.seedBoot(ctx); err != nil {
				slog.Warn("the boot observer pass ended before KAS sent all it sends at a session door; the next chat's session door sends it",
					"error", err)
			}
		})
	})
	rt.standing.refetchSoon()
	rt.hookTriggers.stale()
	// A spawn moves the vault's Answerability silently (signin.Vault.EngineSpawned).
	rt.runs.gateMoved()
	rt.signInHealth.recompute()
	// Off the supervisor: it must be back on the engine's end while the init's observer pass runs.
	rt.KickCodeIntelligence()
}

// bootSeedTimeout bounds the boot observer pass: its door plus KAS's pushes after it. A var so the package's tests
// whose fake withholds a seed (noGovernance, noDoorSeeds) do not hold the boot pass for it.
var bootSeedTimeout = 12 * time.Second

// seedBoot holds the boot observer pass open until KAS sent what it sends only at a session door, the governance
// profile, the slash menu and the steering documents, or ctx ends. kiro-cli 3.2.1 sends the last two after the
// session/new answer and drops them for a session closed before then.
func (rt *Runtime) seedBoot(ctx context.Context) error {
	seeds := []struct {
		ch   <-chan struct{}
		name string
	}{
		{rt.config.governance.warm, "governance profile"},
		{rt.slash.seeded, "slash menu"},
		{rt.steeringIssues.seeded, "steering documents"},
	}
	return rt.observe(ctx, func(ctx context.Context, _ engineSession) error {
		for _, s := range seeds {
			select {
			case <-s.ch:
			case <-ctx.Done():
				return fmt.Errorf("no %s: %w", s.name, ctx.Err())
			}
		}
		return nil
	})
}

// onEngineEnded runs once generation gen ended and was reaped: its unsettled mutations go (their writes meet a dead
// engine), its open step turns end, and every MCP server it ran is reported gone. The recipe catalog goes stale too:
// KAS sends no recipes_changed for the next engine's first listing, so an edit made while no engine ran would
// otherwise leave it fresh.
func (rt *Runtime) onEngineEnded(gen uint64) {
	rt.runs.mutations.dropGeneration(gen)
	rt.runs.askEngineEnded()
	rt.runs.recipes.invalidate()
	rt.mcpRegistry.clearAll()
	if rt.slash.forgetChats() {
		rt.Broadcast(rt.lifecycle.shutdownCtx, marotte.NewEvent(marotte.EventSlashCommandsChanged, "", marotte.SlashCommandsChangedPayload{}))
	}
}

// onEngineExit retires the state generation gen held in KAS's process memory as the engine exits, a failed start
// included: its sign-in secrets, its code index statuses and its Kiro notices. A frame of gen a lane still holds is
// refused when it is handled.
func (rt *Runtime) onEngineExit(gen uint64) {
	rt.inbound.secrets.EndGeneration(gen)
	rt.codeIndex.retire(gen + 1)
	rt.retireKiroNotices(gen)
}

// closeSession releases a session the registry let go of; bridge.Session.Release owns every outcome after it.
func (*Runtime) closeSession(s engineSession) { s.Release() }

// onSignInChange applies a committed sign-in edge: a pending sign-out or account switch withdraws the running engine's
// Kiro notices at once, since that engine answers for the old account until its restart, which waits for idle; the
// engine fingerprint holds the pending account and a pending sign-out, and the first sign-in reloads resident sessions
// (markSessionsForReload), so their model lists follow the account.
func (rt *Runtime) onSignInChange(c signin.Change) {
	rt.kiroNoticesAccountChanged()
	rt.engine.reconcile(rt.lifecycle.shutdownCtx)
	rt.coord.dropForeignResends()
	if c.To == signin.StatusSignedIn && c.From != signin.StatusSignedIn {
		rt.markSessionsForReload("sign-in")
	}
}
