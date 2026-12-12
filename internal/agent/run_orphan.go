package agent

// Restart orphans: runs marotte launched whose owning process died. The boot sweep asks "is this system
// idle", the admission backstop "may this run start". No automatic relaunch. A run absent from a good
// list starts a persisted clock; six continuous hours releases the lease as bookkeeping.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/workflow"
)

// orphanSweepBudget bounds the boot sweep: sequential `inspect`s at 45s each could hold boot for minutes.
const orphanSweepBudget = 2 * time.Minute

const leaseAbsenceBudget = 6 * time.Hour

const reasonLeaseAbsent = "no terminal signal was seen and the run stayed absent for 6 hours"

const reasonRunNotFound = "the run was gone after the server restarted, so how it ended is unknown"

// reasonOrphaned is the schedule row's reason for a run swept after its process died; the next slot is the recovery.
const reasonOrphaned = "stopped because the server restarted while it was running. Run it again, or wait for the next slot"

// reasonOrphanedTriggered is reasonOrphaned for an event rule's run: a trigger has no next slot, and the swept
// event is not queued again.
const reasonOrphanedTriggered = "stopped because the server restarted while it was running; its event is not launched again. " +
	"Run it by hand if it is still needed"

func orphanedReason(l *runlease.Lease) string {
	if l.RuleID != "" {
		return reasonOrphanedTriggered
	}
	return reasonOrphaned
}

// bootHeld reports a run the trigger confirmer holds until its launch bound: neither the sweep nor the admission
// backstop may cancel it, since a resume's run_start may still confirm it.
func (rs *Runs) bootHeld(workflowID string) bool {
	return rs.confirmer != nil && rs.confirmer.BootHeld(workflowID)
}

// sweepOrphaned clears every lease whose run a dead process left paused. Best-effort: skipping costs a stale
// row, cancelling a live run destroys work. Reports whether it reached KAS.
func (rs *Runs) sweepOrphaned(ctx context.Context) (reached bool) {
	if len(rs.leaseStore().List()) == 0 {
		// No leases: nothing to ask.
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, orphanSweepBudget)
	defer cancel()

	runs, err := rs.listRaw(cctx)
	if err != nil {
		// Leave every lease; the admission backstop is the second chance.
		slog.Warn("boot: run list unavailable, skipping the orphan sweep", "error", err)
		return false
	}
	status := make(map[string]marotte.RunStatus, len(runs))
	for i := range runs {
		status[runs[i].WorkflowID] = marotte.RunStatus(runs[i].Status)
	}
	rs.reconcileLeasePresence(cctx, status, time.Now(), true)

	held := rs.leaseStore().List()
	// Read once per pass: a run its resume confirms mid-pass leaves the set, and this pass must still skip it.
	bootHeld := make(map[string]bool, len(held))
	for i := range held {
		bootHeld[held[i].WorkflowID] = rs.bootHeld(held[i].WorkflowID)
	}
	for i := range held {
		l := &held[i]
		st, known := status[l.WorkflowID]
		if !known {
			// Absence starts a clock and clears nothing.
			continue
		}
		switch {
		case l.Origin.ChatParented():
			// A chat's session parents the run, so it heals with that chat.
		case bootHeld[l.WorkflowID]:
			// Its launch bound decides it.
		case st == marotte.RunStatusPaused && rs.restartPaused(cctx, l.WorkflowID):
			rs.clearOrphaned(cctx, l)
		}
	}
	return true
}

// BootSweep is the boot pass: the finder of the sign-in gate's pauses, which retries on its own, the orphan sweep,
// then one read of every leased run's asks. Reports whether the sweep reached KAS; when it did not, nothing was read.
// Its loop outlives Shutdown, so the pass is held on inflight and none runs once draining.
func (rs *Runs) BootSweep(ctx context.Context) (reached bool) {
	release, ok := rs.lifecycle.enterUnlessDraining()
	if !ok {
		return false
	}
	defer release()
	rs.findHoldsAsync()
	reached = rs.sweepOrphaned(ctx)
	// After the sweep, which releases the orphans; a clock needs no answer from KAS.
	rs.watchParkedSlots()
	leases := rs.leaseStore().List()
	for i := range leases {
		rs.watchUnattendedPause(leases[i].WorkflowID)
	}
	if !reached {
		return false
	}
	rs.askBootPass(ctx)
	return true
}

// askBootPass reads each leased run through the engine, one at a time. A chat-parented run's chat session is made
// resident for it, which resumes that chat's restart-paused runs now rather than at the user's return.
func (rs *Runs) askBootPass(ctx context.Context) {
	ctx = asAutomaticVerb(ctx)
	leases := rs.leaseStore().List()
	if len(leases) == 0 {
		return
	}
	started := time.Now()
	read := 0
	for i := range leases {
		if rs.bootReadOne(ctx, &leases[i]) {
			read++
		}
	}
	slog.Info("boot: read every leased run's questions", "leases", len(leases), "read", read,
		"took", time.Since(started).Round(time.Millisecond))
}

// bootReadOne is askBootPass's read of one leased run, reporting whether it was read. A chat-parented run's chat
// session is held resident until the read ends, so no chat's hold outlives its own run's read.
func (rs *Runs) bootReadOne(ctx context.Context, l *runlease.Lease) bool {
	c := rs.cellFor(l.WorkflowID)
	if c == nil {
		return false
	}
	if l.Origin.ChatParented() {
		_, release, err := rs.ensureResident(ctx, l.WorkflowID)
		defer release()
		if err != nil {
			slog.Warn("boot: a chat-parented run's chat could not be reopened", "workflow_id", l.WorkflowID, "error", err)
		}
	}
	if _, err := rs.readAsks(ctx, c); err != nil {
		slog.Warn("boot: a leased run could not be read", "workflow_id", l.WorkflowID, "error", err)
		return false
	}
	return true
}

// releaseIfOver drops a run's lease and bounds (forgetBounds) when KAS says it is over, for a stop with no terminal
// frame. Unknown needs no check, since a landed cancel proved KAS resolved the id; an unreadable run is left; a running
// run is a no-op.
func (rs *Runs) releaseIfOver(ctx context.Context, workflowID string) {
	if workflowID == "" {
		return
	}
	if _, held := rs.lease(workflowID); !held {
		// Already released.
		return
	}
	res, ok := rs.inspect(ctx, workflowID)
	if !ok || res.WorkflowID != workflowID || !res.State.Status.Terminal() {
		return
	}
	slog.Info("releasing the lease of a run that stopped without a terminal frame",
		"workflow_id", workflowID, "status", res.State.Status)
	if l, held := rs.lease(workflowID); held {
		rs.recordScheduleEnding(ctx, ruleRun(&l), res.State.Status, res.State.StopReason)
	}
	rs.forgetBounds(ctx, workflowID)
}

// reconcileLeasePresence settles every lease against one run list: terminal releases, listed resets the
// absence clock, absent starts or spends it. Absence never cancels. Boot passes inspectAbsent.
func (rs *Runs) reconcileLeasePresence(ctx context.Context, status map[string]marotte.RunStatus, now time.Time, inspectAbsent bool) {
	held := rs.leaseStore().List()
	for i := range held {
		l := &held[i]
		st, known := status[l.WorkflowID]
		if known {
			if st.Terminal() {
				slog.Info("releasing the lease of a run with terminal status",
					"workflow_id", l.WorkflowID, "recipe", l.Recipe, "status", st)
				rs.recordScheduleEnding(ctx, ruleRun(l), st, "")
				rs.forgetBounds(ctx, l.WorkflowID)
				continue
			}
			if !l.FirstAbsentAt.IsZero() {
				rs.setFirstAbsentAt(ctx, l.WorkflowID, time.Time{})
			}
			continue
		}

		if inspectAbsent {
			if _, ending, over, err := rs.readEnding(ctx, l.WorkflowID); err == nil && over {
				slog.Info(goneLeaseMessage(ending), "workflow_id", l.WorkflowID, "recipe", l.Recipe)
				rs.settleOver(ctx, l, ending)
				continue
			}
		}
		rs.observeAbsentLease(ctx, l, now)
	}
}

// settleOver releases the lease of a run an inspect proved over (readEnding), recording its slot's ending.
func (rs *Runs) settleOver(ctx context.Context, l *runlease.Lease, ending launchrule.Outcome) {
	rs.recordSlotEnding(ctx, ruleRun(l), ending)
	rs.forgetBounds(ctx, l.WorkflowID)
}

// goneLeaseMessage words the boot line for releasing an absent run's lease: a terminal reply confirmed the run is
// over, while an unknown ending means the engine no longer knows the run.
func goneLeaseMessage(ending launchrule.Outcome) string {
	if ending.Status == launchrule.StatusUnknown {
		return "boot: releasing the lease of a run the engine no longer knows"
	}
	return "boot: releasing the lease of a run inspect confirmed is over"
}

// readEnding asks KAS about one run. A run that is over reports its slot's ending: a terminal reply's, or unknown
// when KAS no longer knows the run. Any other run reports its status; err is a read that failed or answered about
// another run.
func (rs *Runs) readEnding(
	ctx context.Context, workflowID string,
) (status marotte.RunStatus, ending launchrule.Outcome, over bool, err error) {
	r, err := rs.rawInspect(ctx, workflowID)
	if err != nil {
		if workflowNotFound(err) {
			return "", launchrule.Outcome{Status: launchrule.StatusUnknown, Reason: reasonRunNotFound}, true, nil
		}
		return "", launchrule.Outcome{}, false, err
	}
	var res inspectRunState
	if json.Unmarshal(r.raw, &res) != nil || res.WorkflowID != workflowID {
		return "", launchrule.Outcome{}, false, errInspectUndecoded
	}
	if !res.State.Status.Terminal() {
		return res.State.Status, launchrule.Outcome{}, false, nil
	}
	return res.State.Status, runEnding(res.State.Status, res.State.StopReason), true, nil
}

// workflowNotFound reports KAS's WorkflowNotFoundError from a search that covered every session (kiro-cli 2.37.0
// acp-server.js): KAS sets searchIncomplete when a relayed session it could not reach may still hold the run.
func workflowNotFound(err error) bool {
	if errors.Is(err, errRunRemovedOnDisk) {
		return true
	}
	e, ok := errors.AsType[*marotte.RPCError](err)
	if !ok {
		return false
	}
	var data struct {
		ErrorType        string `json:"errorType"`
		SearchIncomplete bool   `json:"searchIncomplete"`
	}
	return json.Unmarshal(e.Data, &data) == nil && data.ErrorType == "WorkflowNotFoundError" && !data.SearchIncomplete
}

// Only leaseAbsenceBudget of unbroken absence releases, and the row says the outcome is unknown.
func (rs *Runs) observeAbsentLease(ctx context.Context, l *runlease.Lease, now time.Time) {
	if l.FirstAbsentAt.IsZero() {
		rs.setFirstAbsentAt(ctx, l.WorkflowID, now)
		return
	}
	if now.Sub(l.FirstAbsentAt) < leaseAbsenceBudget {
		return
	}

	slog.Warn("run stayed absent past the lease budget; no terminal signal was ever seen",
		"workflow_id", l.WorkflowID, "recipe", l.Recipe, "first_absent_at", l.FirstAbsentAt)
	rs.recordScheduleOutcome(ctx, ruleRun(l), launchrule.Outcome{Status: launchrule.StatusUnknown, Reason: reasonLeaseAbsent})
	rs.forgetBounds(ctx, l.WorkflowID)
}

func (rs *Runs) setFirstAbsentAt(ctx context.Context, workflowID string, at time.Time) {
	if err := rs.leaseStore().SetFirstAbsentAt(ctx, workflowID, at); err != nil {
		slog.Warn("run lease absence clock not persisted",
			"workflow_id", workflowID, "error", err)
	}
}

// clearBlockingOrphan is the admission backstop: clear a blocking row if it is marotte's own orphan.
// Reads KAS's list, which also sees runs marotte did not launch.
func (rs *Runs) clearBlockingOrphan(ctx context.Context, workflowID string, status marotte.RunStatus) bool {
	if status != marotte.RunStatusPaused {
		// A running row is not an orphan.
		return false
	}
	l, held := rs.lease(workflowID)
	if !held || l.Origin.ChatParented() || rs.bootHeld(workflowID) {
		// No lease means the TUI's; a chat-parented run belongs to its chat; a boot-held run's launch bound decides it.
		return false
	}
	if !rs.restartPaused(ctx, workflowID) {
		return false
	}
	return rs.clearOrphaned(ctx, &l)
}

// clearOrphaned is the shared release: claim, then re-read and cancel in one transition, under the run's resume lock
// so no resume of marotte's lands between them, then record and release, as finishTermination orders it. A resume
// from outside marotte can still land between the read and the cancel; do not drop the auto-cancel without a
// compare-and-cancel.
func (rs *Runs) clearOrphaned(ctx context.Context, l *runlease.Lease) bool {
	if !rs.claimTermination(l.WorkflowID) {
		// Already ending; the winner releases.
		return false
	}
	switch c, err := rs.transition(ctx, l.WorkflowID, &runRequest{want: orphanCancel}); {
	case err != nil:
		rs.releaseTermination(l.WorkflowID)
		slog.Error("could not cancel a restart-orphaned run; its recipe stays busy until the next try",
			"workflow_id", l.WorkflowID, "error", err)
		return false
	case c.act != actCancelOrphan:
		// No longer an orphan: hand the claim back.
		rs.releaseTermination(l.WorkflowID)
		slog.Info("a run stopped reading as restart-orphaned before its cancel; leaving it alone",
			"workflow_id", l.WorkflowID, "recipe", l.Recipe)
		return false
	}
	rs.recordEnd(l.WorkflowID, runEndOrphaned)
	// ERROR: the restart lost a run someone asked for.
	slog.Error(logMsgRunOrphaned, "workflow_id", l.WorkflowID, "recipe", l.Recipe,
		"origin", string(l.Origin), "schedule_id", l.ScheduleID, "rule_id", l.RuleID)
	countUnattendedFailure(l, obs.RunOrphaned)
	// The schedule's row too, or every later slot is refused as an overlap.
	rs.recordScheduleOutcome(ctx, ruleRun(l), launchrule.Outcome{Status: launchrule.StatusFailed, Reason: orphanedReason(l)})
	rs.forgetBounds(ctx, l.WorkflowID)
	return true
}

// restartPaused reports whether KAS says a run's owning process died (seenRestartPaused): a selection only, since
// the cancel's own transition reads the run again.
func (rs *Runs) restartPaused(ctx context.Context, workflowID string) bool {
	return workflowID != "" && rs.readPauseState(ctx, workflowID).seen == seenRestartPaused
}

// inspectRunState is what the pause predicates read off `_kiro/workflow/inspect`, detail included, so this
// guard sees what pauseFrame's gate sees.
type inspectRunState struct {
	State struct {
		PauseDetail  *pauseDetail `json:"pauseDetail"`
		PausePending *struct {
			Initiator string `json:"initiator"`
		} `json:"pausePending"`
		Status        marotte.RunStatus `json:"status"`
		PauseReason   string            `json:"pauseReason"`
		StopInitiator string            `json:"stopInitiator"`
		StopReason    string            `json:"stopReason"`
		WorkflowID    string            `json:"workflowId"`
		// ParentSessionID is the run's launching session, how RunOwner attributes an unleased run.
		ParentSessionID string `json:"parentSessionId"`
	} `json:"state"`
	WorkflowID string `json:"workflowId"`
}

// names reports whether the reply is about workflowID, as workflow.DecodeInspect decides it: every id it names is
// workflowID, and it names one.
func (r *inspectRunState) names(workflowID string) bool {
	top, inner := r.WorkflowID, r.State.WorkflowID
	return (top != "" || inner != "") && (top == "" || top == workflowID) && (inner == "" || inner == workflowID)
}

// heldForSignIn reports the sign-in gate's own landed pause, which KAS attributes to the user; a later user pause
// replaces its reason.
func (r *inspectRunState) heldForSignIn() bool {
	st := &r.State
	return st.Status == marotte.RunStatusPaused && st.PausePending == nil &&
		st.StopInitiator == initiatorUser && isHoldReason(st.StopReason)
}

// userParked mirrors KAS's test for a user pause, pending or landed; neither the sweep nor a heal may touch one.
func (r *inspectRunState) userParked() bool {
	st := &r.State
	return (st.PausePending != nil && st.PausePending.Initiator == initiatorUser) ||
		(st.Status == marotte.RunStatusPaused && st.StopInitiator == initiatorUser)
}

// inspect reads one run's inspect reply, false when it cannot be read or decoded at all.
func (rs *Runs) inspect(ctx context.Context, workflowID string) (inspectRunState, bool) {
	res, _, err := rs.readInspect(ctx, workflowID)
	return res, err == nil
}

var errInspectUndecoded = errors.New("a run's inspect reply could not be decoded")

// readInspect is inspect with the reply and its failure: the RPC's, or errInspectUndecoded.
func (rs *Runs) readInspect(ctx context.Context, workflowID string) (inspectRunState, inspectRead, error) {
	r, err := rs.rawInspect(ctx, workflowID)
	if err != nil {
		slog.Warn("could not read a run's state",
			"workflow_id", workflowID, "error", err)
		return inspectRunState{}, inspectRead{}, err
	}
	var res inspectRunState
	if !unmarshalKeepingReadable(r.raw, &res) {
		return inspectRunState{}, inspectRead{}, errInspectUndecoded
	}
	return res, r, nil
}

// errRunRemovedOnDisk is an inspect of a run marotte's removal record names as removed: kiro-cli may still answer it
// from memory, and workflowNotFound reads this as gone.
var errRunRemovedOnDisk = errors.New("marotte removed this run")

// inspectRead is one `_kiro/workflow/inspect` reply: its bytes and their one decode for the run asked about,
// undecoded saying why in is not OK.
type inspectRead struct {
	undecoded error
	raw       json.RawMessage
	in        workflow.Inspect
}

// rawInspect issues `_kiro/workflow/inspect` and types its failure, so callers use errors.Is. Every
// reply about the run seeds the step-session registry before any caller acts on it: after a restart it is
// the only attribution a step's unmarked frames get, and a caller may send to a step from this read.
// A reply that does not decode seeds nothing and is still answered.
func (rs *Runs) rawInspect(ctx context.Context, workflowID string) (inspectRead, error) {
	if rs.store != nil && rs.store.Resolve(workflowID) == kirosession.PresenceRemoved {
		return inspectRead{}, errRunRemovedOnDisk
	}
	cctx, cancel := context.WithTimeout(ctx, sessionListTimeout)
	defer cancel()
	raw, err := rs.engine.rawCall(cctx, "workflow inspect call", methodKiroWorkflowInspect,
		map[string]any{keyWorkflowID: workflowID})
	// Checked again after the call, which a removal may outlast; on success too, since kiro-cli answers from memory a
	// run it loaded before marotte removed it.
	if rs.store != nil && rs.store.Resolve(workflowID) == kirosession.PresenceRemoved {
		if err != nil {
			return inspectRead{}, fmt.Errorf("%w: %w", errRunRemovedOnDisk, workflow.Classify(err))
		}
		return inspectRead{}, errRunRemovedOnDisk
	}
	if err != nil {
		return inspectRead{}, workflow.Classify(err)
	}
	in, undecoded := workflow.DecodeInspect(workflowID, raw)
	if in.OK {
		rs.translate.RecordInspect(context.WithoutCancel(ctx), in.State)
		rs.seedRouterSteps(workflowID, in.State)
		rs.signals.observe(workflowID, in.State)
	}
	return inspectRead{raw: raw, in: in, undecoded: undecoded}, nil
}

// seedRouterSteps teaches the router every step session an inspect names, so a step's frames after a restart reach
// its run's owner before any node_start is read again.
func (rs *Runs) seedRouterSteps(workflowID string, s *workflow.State) {
	if rs.router == nil {
		return
	}
	var ids []string
	for _, st := range workflow.Steps(s) {
		if st.SessionID != "" {
			ids = append(ids, st.SessionID)
		}
	}
	rs.router.seedSteps(workflowID, ids)
}

// observeInspected reads workflowID once and feeds its status to the run clock: an executing run is armed, a stopped
// one disarmed. It decides a run mutation no frame settled.
func (rs *Runs) observeInspected(ctx context.Context, workflowID string) error {
	r, err := rs.rawInspect(ctx, workflowID)
	if err != nil {
		if workflowNotFound(err) {
			return nil
		}
		return err
	}
	if r.undecoded != nil {
		return r.undecoded
	}
	switch marotte.RunStatus(r.in.State.Status) {
	case marotte.RunStatusRunning:
		if !rs.bounded(workflowID) {
			rs.armDeadline(ctx, workflowID)
		}
	case marotte.RunStatusPaused:
		if rs.bounded(workflowID) {
			rs.parkDeadline(ctx, workflowID)
			rs.watchUnattendedPause(workflowID)
		}
	default:
		if rs.bounded(workflowID) {
			rs.disarmDeadline(ctx, workflowID)
		}
	}
	return nil
}
