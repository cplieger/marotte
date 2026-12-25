package agent

// The runtime side of a run lease: is a blocking row marotte's orphan, when must the run end, and which chats
// keep it.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/workflow"
)

// launchOrigin is what a lease records of who launched its run.
type launchOrigin struct {
	// chatID is the parent chat of an agent's run (runStartLaunch) or an attached one, empty for a parentless one.
	chatID string
	origin runlease.Origin
}

// launchRequest is a launch a person waits on (POST /api/runs): how it answers before the run can exist.
type launchRequest struct {
	// sent runs just before workflow/new is written, the first step that may create a run.
	sent func()
	// prepareBy bounds every step before workflow/new.
	prepareBy time.Duration
	// chatStamp is the chat gate stamp (attachableChat) the launch's door presents.
	chatStamp uint64
}

// prepareContext bounds the steps before workflow/new by the request's prepareBy: a timeout there is an engine that
// did not answer before anything was created (unanswered).
func (q *launchRequest) prepareContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, q.prepareBy)
}

func (q *launchRequest) markSent() {
	if q.sent != nil {
		q.sent()
	}
}

// manualLaunch is a parentless run's retry.
func manualLaunch() launchOrigin {
	return launchOrigin{origin: runlease.OriginManual}
}

// retryLaunch leases a retried run as its gate found it: an agent's run keeps its launching chat, whose session hosts
// the retry.
func retryLaunch(o *runOrigin) launchOrigin {
	if o.parent.chat == "" {
		return manualLaunch()
	}
	return launchOrigin{origin: runlease.OriginAgent, chatID: string(o.parent.chat)}
}

// grantRetryLease leases a retried run from Retry's read of its origin, parent session included: the retry's run_start finds
// the lease held and adds no chat to it. A parentless retry's host session reloads with the security the origin
// carries (retryHostSecurity), else with the profile's presets as they are now, recorded here.
func (rs *Runs) grantRetryLease(ctx context.Context, workflowID string, o *runOrigin, holders []marotte.ChatID) {
	var host *runlease.HostSecurity
	if o.parent.chat == "" {
		host = rs.retrySecurity(ctx, o)
	}
	lo := retryLaunch(o)
	rs.grantKeeping(ctx, workflowID, o.recipe, &lo, host, &leaseKeep{chats: chatIDs(holders)})
	rs.recordParentSession(ctx, workflowID, o.parent.session)
}

// retrySecurity is the security a parentless retry's host session reloads with: the origin's, else the profile's
// presets as they are now.
func (rs *Runs) retrySecurity(ctx context.Context, o *runOrigin) *runlease.HostSecurity {
	if o.host != nil {
		return o.host
	}
	return hostSecurityOf(rs.doorSettings(ctx).RunPresets)
}

// leaseStore returns the lease registry, in memory when the runtime has no durable store (every unit
// test): a lease carries the run's clock. WithRunLeases adds durability.
func (rs *Runs) leaseStore() *runlease.Store {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.leases == nil {
		rs.leases = runlease.NewMemory()
	}
	return rs.leases
}

// ruleTaps answers the rule engine's taps, nil when none is wired.
func (rs *Runs) ruleTaps() ruleTaps {
	if rs.coord == nil || rs.coord.turns == nil {
		return nil
	}
	return rs.coord.turns.rules
}

// launchDepth is the chain depth a run chatID's agent launches now takes (ruleengine.Engine.LaunchDepth); 0 with no
// rule engine.
func (rs *Runs) launchDepth(chatID marotte.ChatID) int {
	if taps := rs.ruleTaps(); taps != nil {
		return taps.LaunchDepth(chatID)
	}
	return 0
}

// leaseKeep is what a grant records beyond its origin: the run's keep facts and its chain depth.
type leaseKeep struct {
	// chats hold the run's keep fact, recorded as the lease's KeepChats.
	chats []string
	// depth is the chain depth of the turn whose agent launched the run (observeStart); a person's launch, a Retry
	// included, takes 0.
	depth int
	// unattributed records a run whose launching chat could not be named (observeStart).
	unattributed bool
}

// grantKeeping records a run's lease with keep (leaseKeep) on it: an attached launch's before anything executes, and a
// started or retried run's. host is a parentless run's host-session security input, nil for a chat-parented run. A
// persist failure is logged: the in-memory lease still bounds the run.
func (rs *Runs) grantKeeping(
	ctx context.Context, workflowID, recipe string, o *launchOrigin, host *runlease.HostSecurity, keep *leaseKeep,
) {
	if !ids.ValidChatID(workflowID) {
		slog.Warn("run lease not granted: the workflow id is not a plain name", "workflow_id", logsafe.Field(workflowID))
		return
	}
	l := runlease.Lease{
		StartedAt:    time.Now(),
		WorkflowID:   workflowID,
		ChatID:       o.chatID,
		Recipe:       recipe,
		Origin:       o.origin,
		Host:         host,
		KeepChats:    keep.chats,
		Unattributed: keep.unattributed,
		Depth:        keep.depth,
	}
	if err := rs.leaseStore().Put(ctx, &l); err != nil {
		slog.Error("run lease not persisted; this run's envelope will not survive a restart",
			"workflow_id", workflowID, "recipe", recipe, "origin", o.origin, "error", err)
	}
	rs.beginLife(workflowID)
	rs.attention.granted(workflowID)
	// Named from the grant on, so every pending_snapshot names every run marotte answers for.
	rs.cellFor(workflowID)
}

// Idempotent: the terminal frame and cancel both release. Every path that ends a run comes here, so
// the run's asks end here too, after the store forgot the lease.
func (rs *Runs) releaseLease(ctx context.Context, workflowID string) {
	if workflowID == "" {
		return
	}
	l, held := rs.lease(workflowID)
	if err := rs.leaseStore().Release(ctx, workflowID); err != nil {
		slog.Warn("run lease not released on disk", "workflow_id", workflowID, "error", err)
	}
	if held && l.Unattributed {
		rs.marks.handOff(workflowID, l.ParentSessionID)
	}
	rs.marks.forget(workflowID)
	rs.endLife(workflowID)
	rs.endAsks(ctx, workflowID)
	rs.quietEdge()
	if held && rs.coord != nil {
		chatID := marotte.ChatID(l.ChatID)
		if _, back := rs.coord.returnPending(ctx, chatID); back != "" && rs.coord.markChatReload(chatID) {
			slog.Info("a chat goes back at its next message to the session its running workflows were launched from",
				"chat_id", chatID, "launch_session", back)
		}
		rs.coord.releaseIfUnheld(chatID)
	}
}

// recordParentSession stamps the run's parent session on its lease, the one host its asks are read through.
func (rs *Runs) recordParentSession(ctx context.Context, workflowID, session string) {
	if session == "" {
		return
	}
	l, held := rs.lease(workflowID)
	if !held || l.ParentSessionID == session {
		return
	}
	if err := rs.leaseStore().SetParentSessionID(ctx, workflowID, session); err != nil {
		slog.Warn("a run's parent session was not recorded on disk", "workflow_id", workflowID, "error", err)
	}
}

// originFromLease routes a verb on a leased run from its lease alone. A lease with no recorded parent session names no
// host, so the verb is refused. Only a run with no lease is looked up in the run list.
func (rs *Runs) originFromLease(ctx context.Context, workflowID string) runOrigin {
	l, held := rs.lease(workflowID)
	if !held {
		return rs.originOf(ctx, workflowID)
	}
	if l.ParentSessionID == "" {
		return runOrigin{err: fmt.Errorf("%w: the run's lease records no launching session", errLaunchSessionUnavailable)}
	}
	return runOrigin{
		parent: runParent{chat: marotte.ChatID(l.ChatID), session: l.ParentSessionID},
		recipe: l.Recipe,
	}
}

func (rs *Runs) lease(workflowID string) (runlease.Lease, bool) {
	return rs.leaseStore().Get(workflowID)
}

// autoResumeStopped reports whether marotte stopped resuming the run on its own (stopAutoResume).
func (rs *Runs) autoResumeStopped(workflowID string) bool {
	l, held := rs.lease(workflowID)
	return held && !l.AutoResumeStoppedAt.IsZero()
}

// stopAutoResume records that marotte no longer resumes the paused run on its own, until a resume or pause it did
// not write moves the run (endAutoResumeStop). The record lands after KAS's pause frame, so it is announced, also
// on a failed write: the store keeps the stamp in memory, where the run read finds it. KAS tells neither the user
// nor the launching agent of the pause, so both are told here.
func (rs *Runs) stopAutoResume(ctx context.Context, workflowID string, throttled bool) error {
	err := rs.leaseStore().SetAutoResumeStoppedAt(ctx, workflowID, time.Now())
	rs.announcePaused(ctx, workflowID)
	rs.notifyAutoResumeStop(ctx, workflowID, throttled)
	return err
}

// throttledPause reports whether a pause's detail is a model throttle.
func throttledPause(d *pauseDetail) bool {
	return d != nil && workflow.ThrottleCode(d.Code)
}

// notifyAutoResumeStop pushes the stop under the run, and has the run-attention ledger read the run again, which wakes
// the launching agent: the heal reads the run outside its cell, so the cell may hold no read of the pause.
func (rs *Runs) notifyAutoResumeStop(ctx context.Context, workflowID string, throttled bool) {
	l, held := rs.lease(workflowID)
	if !held || rs.coord == nil {
		return
	}
	n := notice.AutoResumeStopped(notice.RunTarget(workflowID, rs.leasedRunName(&l)), throttled)
	rs.coord.Notify(ctx, marotte.ChatID(l.ChatID), &n)
	rs.attention.stopped(workflowID, throttled)
	rs.attention.recompute(workflowID)
	if c := rs.cellFor(workflowID); c != nil {
		rs.kickCell(c)
	}
}

// autoResumeStopNoteText is the stop's next move, as the health read serves it, naming the run by id for the
// launching agent's workflow tools.
func autoResumeStopNoteText(workflowID, name string, throttled bool) string {
	cause := "for a cause nobody chose"
	if throttled {
		cause = "for model throttling"
	}
	run := workflowID
	if name != "" {
		run = name + " (" + workflowID + ")"
	}
	return "marotte stopped resuming workflow run " + run + " on its own: it kept pausing " + cause +
		" again soon after each resume. It stays paused until it is resumed (" + runResume + ") or ended."
}

// endAutoResumeStop drops a run's stop and the spent heal budget behind it, reporting whether it had one: the run
// moved by someone else's hand, so its next involuntary pause is resumed again.
func (rs *Runs) endAutoResumeStop(ctx context.Context, workflowID string) bool {
	if !rs.autoResumeStopped(workflowID) {
		return false
	}
	rs.clearHeals(workflowID)
	if err := rs.leaseStore().SetAutoResumeStoppedAt(ctx, workflowID, time.Time{}); err != nil {
		slog.Warn("a run marotte stopped resuming was moved, but the cleared stop was not recorded on disk",
			"workflow_id", workflowID, "error", err)
	}
	return true
}

// announcePaused sends the paused run's chat a run-level `paused` frame, on which the run view reads the run again:
// a change to marotte's own record of the run comes with no frame from KAS.
func (rs *Runs) announcePaused(ctx context.Context, workflowID string) {
	l, held := rs.lease(workflowID)
	if !held {
		return
	}
	rs.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventRunProgress, marotte.ChatID(l.ChatID),
		marotte.RunProgressPayload{WorkflowID: workflowID, Kind: marotte.RunProgressPaused}))
}

// endAutoResumeStopAfter is endAutoResumeStop once a person's write succeeded, returning its error.
func (rs *Runs) endAutoResumeStopAfter(ctx context.Context, workflowID string, err error) error {
	if err == nil {
		rs.endAutoResumeStop(ctx, workflowID)
	}
	return err
}

// rewindCancelWait bounds a rewind's wait for a cancelled run's lease; KAS stops at the next node
// boundary, so it covers a tool call finishing. A var for tests.
var rewindCancelWait = 20 * time.Second

const rewindCancelPoll = 50 * time.Millisecond

// LiveRuns filters workflowIDs to those still leased, labelled by display name, satisfying command.runCutter.
func (rs *Runs) LiveRuns(workflowIDs []string) []command.LiveRunRef {
	var live []command.LiveRunRef
	for _, id := range workflowIDs {
		if l, ok := rs.lease(id); ok {
			live = append(live, command.LiveRunRef{ID: id, Label: rs.leasedRunName(&l)})
		}
	}
	return live
}

// CancelRun cancels one run for the reader and waits for its lease release. command.ErrRunStillLive
// when the wait runs out; the cancel landed either way.
func (rs *Runs) CancelRun(ctx context.Context, workflowID string) error {
	if err := rs.cancelAs(ctx, workflowID, userStop(stopWhyRewound)); err != nil {
		return err
	}
	deadline := time.NewTimer(rewindCancelWait)
	defer deadline.Stop()
	tick := time.NewTicker(rewindCancelPoll)
	defer tick.Stop()
	for {
		if _, held := rs.lease(workflowID); !held {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return command.ErrRunStillLive
		case <-tick.C:
		}
	}
}
