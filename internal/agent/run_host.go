package agent

// The run host: launching a workflow run and the session that holds it. An agent-launched run is parented on its
// chat's session by KAS, and an attached launch creates it on that chat's session too; a scheduled or triggered one
// gets one host session under the synthetic chat id `run:<workflowId>`, which has no chat file.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/schedule"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/trigger"
	"github.com/cplieger/marotte/internal/workflow"
)

// Workflow RPC param keys, shared across the five verbs.
const (
	keyWorkflowID     = "workflowId"
	keyWorkspacePaths = "workspacePaths"
)

// unanswered wraps a launch's err with errEngineSlow when the engine ran out of time or was not ready. Only for an err
// that leaves no run behind, since a retry could double one: a failure before workflow/new was written, or an invoke
// failure whose run unstarted deletes. A done ctx is a caller that abandoned the launch, not the engine's fault.
func unanswered(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, marotte.ErrBridgeExited) {
		return fmt.Errorf("%w: %w", errEngineSlow, err)
	}
	return err
}

var errLaunchUnconfirmed = errors.New("the run was created and its start was sent, but the answer was lost or " +
	"could not be read, so whether it started is unknown. Open the run from History to see where it is")

// errUntrustedRepositoryRecipe is an unattended launch of a recipe under a workspace root on an untrusted engine,
// which KAS 3.9.0 does not load (recipeRoots drops repository roots, judge excludes any source inside a workspace
// root), so the row names the trust mode instead of KAS's not-found text.
var errUntrustedRepositoryRecipe = errors.New("the agent engine is untrusted (Settings → Workspace trust), so " +
	"repository workflow recipes do not load; switch to Trusted or keep the recipe in ~/.kiro/workflows")

// errTrustUnsettled is an unattended launch of a repository recipe while no engine is ready and the next one's trust
// is not yet known to be trusted; the launch is retried.
var errTrustUnsettled = errors.New("the agent engine is starting and its Workspace trust is not settled yet")

var errLaunchNewUnconfirmed = errors.New("the engine's answer to the launch was lost or could not be read, " +
	"so a run may have been created. Check History before launching again")

// launchTimeout bounds each half of a launch, extended through an engine stall (engineOwner.stallAware): the steps up
// to and including `workflow/new`, then the created run's lease and `invoke`. A var so a test can shorten it.
var launchTimeout = 120 * time.Second

// launch starts one attended run of the recipe for POST /api/runs and returns its workflow id, its name and KAS's
// launch warnings, attached to chatID, whose session parents it. A launch the chat cannot take, an empty chatID
// included, is refused with a *attachRefusalError before defaults' model is checked or the sign-in gate is read.
// lifetime.answerBudget bounds every engine step before workflow/new except the chat record's read after the chat's
// door, which stays detached (openChatSeat owns why); sent, when set, runs just before workflow/new is written.
func (rs *Runs) launch(
	ctx context.Context, source string, inputs map[string]string, defaults marotte.RunDefaults, chatID marotte.ChatID,
	sent func(),
) (id, name string, warnings []string, err error) {
	stamp, err := rs.attachableChat(ctx, chatID)
	if err != nil {
		return "", "", nil, err
	}
	if err := rs.checkRunDefaults(ctx, defaults); err != nil {
		return "", "", nil, err
	}
	return rs.launchAs(ctx, source, inputs, defaults, attachedLaunch(chatID),
		&launchRequest{sent: sent, prepareBy: rs.lifecycle.answerBudget, chatStamp: stamp})
}

// LaunchScheduled launches an unattended run for a schedule. slotAt is its next slot; zero leaves the idle window.
// Only the inputs the recipe declares are sent; the caller's map is not modified. The sign-in gate's refusal wraps
// schedule.ErrNoRunCanStart; an engine that did not answer before the run was created wraps schedule.ErrEngineBusy.
func (rs *Runs) LaunchScheduled(
	ctx context.Context, source string, row launchrule.Row, inputs map[string]string, defaults marotte.RunDefaults,
	slotAt time.Time,
) (id, name string, err error) {
	// The schedule runner outlives Shutdown, so a launch is held on inflight and refused once draining.
	release, ok := rs.lifecycle.enterUnlessDraining()
	if !ok {
		return "", "", errRuntimeDraining
	}
	defer release()
	id, name, _, err = rs.launchAs(ctx, source, inputs, defaults, scheduledLaunch(row, slotAt), nil)
	switch {
	case errors.Is(err, errRunsNeedSignIn) || errors.Is(err, errRunsProviderDown):
		err = fmt.Errorf("%w: %w", schedule.ErrNoRunCanStart, err)
	case errors.Is(err, errEngineSlow):
		err = fmt.Errorf("%w: %w", schedule.ErrEngineBusy, err)
	case errors.Is(err, errLaunchUnconfirmed):
		// The runner records any error as a failed slot; the run may be running, and its ending settles the row.
		err = nil
	}
	return id, name, err
}

var (
	_ trigger.Effects  = (*Runs)(nil)
	_ trigger.Launcher = (*Runs)(nil)
)

// LaunchTriggered launches an unattended run of an event rule's queued event. Once workflow/new created the run it
// returns the run's id with whatever error followed, so the rule can name, keep or cancel that one run; an error
// before it (a refused or uncheckable pick, a drain, a busy recipe) returns no id, marked with its class (classLaunch).
func (rs *Runs) LaunchTriggered(
	ctx context.Context, source, ruleID, eventKey, coalesceKey string, inputs map[string]string,
	defaults marotte.RunDefaults,
) (workflowID string, err error) {
	// The trigger runner outlives Shutdown, so a launch is held on inflight and refused once draining.
	release, ok := rs.lifecycle.enterUnlessDraining()
	if !ok {
		return "", classLaunch(errRuntimeDraining)
	}
	defer release()
	if dErr := rs.checkRunDefaults(ctx, defaults); dErr != nil {
		return "", classLaunch(dErr)
	}
	o := triggeredLaunch(ruleID, eventKey, coalesceKey, trigger.EventLabel(inputs))
	workflowID, _, _, err = rs.launchAs(ctx, source, inputs, defaults, o, nil)
	if workflowID == "" {
		err = classLaunch(err)
	}
	return workflowID, err
}

// refuseOnTrust refuses an unattended launch of a recipe under a workspace root by the engine's trust
// (engineOwner.recipeTrust): blocked on a ready untrusted engine, retried while the trust is unsettled.
func (rs *Runs) refuseOnTrust(ctx context.Context, source string, o *launchOrigin) error {
	if o.origin != runlease.OriginScheduled && o.origin != runlease.OriginTriggered {
		return nil
	}
	blocked, unsettled := rs.engine.recipeTrust()
	switch {
	case !blocked && !unsettled, !rs.lifecycle.inWorkspaceRoot(ctx, source):
		return nil
	case blocked:
		return errUntrustedRepositoryRecipe
	}
	return fmt.Errorf("%w: %w", errEngineSlow, errTrustUnsettled)
}

func (rs *Runs) launchAs(
	ctx context.Context, source string, inputs map[string]string, defaults marotte.RunDefaults, o launchOrigin,
	req *launchRequest,
) (id, name string, warnings []string, err error) {
	if tErr := rs.refuseOnTrust(ctx, source, &o); tErr != nil {
		return "", "", nil, tErr
	}
	// One admission from before workflow/new through invoke, so no run is created that the gate then never starts.
	a, gErr := rs.admitRunWork(refuseClosed, "", "")
	if gErr != nil {
		return "", "", nil, gErr
	}
	defer func() { a.settle(id) }()
	// Counted before the launch's first engine call: until the invoke is written nothing else
	// counts the run as busy, and an automatic restart would end the seat's session under workflow/new.
	rs.launching.Add(1)
	defer func() {
		rs.launching.Add(-1)
		rs.engine.poke()
	}()
	cctx, cancel := rs.engine.stallAware(ctx, launchTimeout)
	defer cancel()
	pctx, pcancel := req.prepareContext(cctx)
	defer pcancel()

	recipe, err := rs.launchTarget(ctx, pctx, source, inputs, &o)
	if err != nil {
		return "", "", nil, err
	}
	unlock, bErr := rs.lockIdleRecipe(pctx, recipe.Name, &o)
	if bErr != nil {
		return "", "", nil, unanswered(ctx, bErr)
	}
	defer unlock()
	inputs, dropped := o.sentInputs(inputs, recipe.Inputs)
	if byRule(o.origin) {
		// Before the door: KAS's reset reconnects unconditionally, so a reset after the host's acquire began a fresh
		// connect would connect twice and close the good one.
		rs.resetFailedMCP(pctx)
	}

	seat, err := rs.openSeat(ctx, pctx, &o, req.stamp())
	if err != nil {
		return "", "", nil, err
	}
	defer seat.release()
	parent := seat.sb.SessionID()
	if seat.hosted() {
		defer rs.launchHosts.claim(string(parent))()
	} else if seat.life.endedNow() {
		return "", "", nil, rs.closedSinceCheck(ctx, seat.chat)
	}
	req.markSent()
	var wfID string
	err = seat.sb.useRun(cctx, func(ctx context.Context, s engineSession) error {
		var nErr error
		wfID, warnings, nErr = rs.workflowNew(ctx, s, recipe.Source, inputs, defaults, parent, o.runLabel(recipe.Name))
		return nErr
	})
	if err != nil {
		return "", "", nil, rs.newFailed(ctx, seat, err)
	}
	// The run exists: a caller that stops waiting now must not leave it half launched, its row naming a run that
	// nothing tracks, so its start drops the caller's cancel. It gets a budget of its own: a slow workflow/new can
	// spend the first, and the engine refuses a call on a done ctx before writing it, so the run would never start.
	rctx, rcancel := rs.engine.stallAware(context.WithoutCancel(ctx), launchTimeout)
	defer rcancel()
	if sErr := rs.startLaunched(rctx, a, seat, wfID, recipe.Name, &o, unlock); sErr != nil {
		return wfID, recipe.Name, warnings, sErr
	}
	logLaunched(wfID, recipe.Name, dropped)
	return wfID, recipe.Name, warnings, nil
}

// launchTarget resolves the recipe o launches. ctx is the caller's, for unanswered.
func (rs *Runs) launchTarget(
	ctx, pctx context.Context, source string, inputs map[string]string, o *launchOrigin,
) (marotte.Recipe, error) {
	recipe, err := rs.launchRecipe(pctx, source, inputs)
	if err != nil {
		return marotte.Recipe{}, unanswered(ctx, err)
	}
	if o.origin == runlease.OriginAttached && !isAgentSource(source) {
		// A person's or a script's run yields to its recipe's next slot.
		o.slotAt = rs.attachedSlot(recipe.Source)
	}
	return recipe, nil
}

// launchSeat is the session a launch creates its run on: a new host session, or an attached chat's own session.
type launchSeat struct {
	sb *sharedBridge
	// relay holds a host session's frames until the run names its lane (hostRun); nil on a chat's session.
	relay *hostRelay
	// host is a host session's security, recorded on the lease; nil on a chat's session.
	host *runlease.HostSecurity
	// release ends the launch's open hold on a chat's session (openBridge); a no-op for a host session.
	release func()
	// life is the attached chat's life, which counts the launch as its work (openChatSeat); nil for a host session.
	life *chatLifecycle
	// chat is the attached chat, "" for a host session.
	chat marotte.ChatID
}

// hosted reports a host session the launch opened and owns, as opposed to a chat's session, which stays the chat's.
func (s *launchSeat) hosted() bool { return s.chat == "" }

// openSeat opens the session o's run is created on, an attached chat's door at stamp. ctx is the caller's, for
// unanswered.
func (rs *Runs) openSeat(ctx, pctx context.Context, o *launchOrigin, stamp uint64) (*launchSeat, error) {
	if o.origin == runlease.OriginAttached {
		return rs.openChatSeat(ctx, pctx, marotte.ChatID(o.chatID), stamp)
	}
	return rs.openHostSeat(ctx, pctx)
}

// openHostSeat opens a parentless run's host session. Its presets are resolved once and recorded on the lease: a
// reload after a restart applies these, never the profile as it is then.
func (rs *Runs) openHostSeat(ctx, pctx context.Context) (*launchSeat, error) {
	settings := rs.doorSettings(pctx)
	seat := &launchSeat{
		sb:      newSharedBridge(runHostLife{ctx: rs.lifecycle.shutdownCtx}),
		host:    hostSecurityOf(settings.RunPresets),
		release: func() {},
	}
	door := &marotte.SessionOpts{
		Role: marotte.SessionRoleHost, Presets: settings.RunPresets, AdditionalDirectories: settings.AdditionalDirectories,
	}
	_, release, oErr := rs.engine.openSession(pctx, door,
		func(s engineSession) error {
			seat.relay = newHostRelay(s, func(msg *marotte.RPCResponse) { rs.answerEarly(s, msg) })
			seat.sb.attach(seat.relay)
			return nil
		})
	if oErr != nil {
		return nil, unanswered(ctx, fmt.Errorf("%w: %w", errRunHostStart, oErr))
	}
	release()
	if seat.sb.SessionID() == "" {
		seat.sb.closeOwned(rs.bridges.closeSession)
		return nil, fmt.Errorf("%w: the host session's door answered no session id", errRunHostStart)
	}
	return seat, nil
}

// newFailed settles a launch whose workflow/new failed, so no run is known to exist: a host session closes, and a
// chat's typed refusal of its session becomes the launch's (attachNewRefusal).
func (rs *Runs) newFailed(ctx context.Context, seat *launchSeat, err error) error {
	if seat.hosted() {
		seat.sb.closeOwned(rs.bridges.closeSession)
	} else if refusal := attachNewRefusal(err); refusal != nil {
		return refusal
	}
	if ctx.Err() == nil && (verdictOf(err) == kasUnconfirmed || ctxAfterWrite(err)) {
		return fmt.Errorf("%w: %w", errLaunchNewUnconfirmed, err)
	}
	return unanswered(ctx, err)
}

// hostRun names a host session's lane after its run: run:<wfID> is registered and its forward starts, the frames
// the relay held delivered first.
func (rs *Runs) hostRun(ctx context.Context, seat *launchSeat, wfID string) error {
	rs.launchHosts.name(string(seat.sb.SessionID()), wfID)
	if !rs.bridges.insert(marotte.RunHostChatID(wfID), seat.sb) {
		seat.sb.closeOwned(rs.bridges.closeSession)
		return fmt.Errorf("workflow %s %w", wfID, errHostSessionTaken)
	}
	seat.sb.setReady()
	seat.sb.settled.settle(nil)
	_ = seat.sb.useRun(ctx, func(_ context.Context, s engineSession) error {
		rs.coord.goRunForward(marotte.RunHostChatID(wfID), s)
		return nil
	})
	seat.relay.begin()
	return nil
}

// lockIdleRecipe takes the recipe's launch lock and runs the single-run check under it. The caller holds the lock until
// the run's lease is granted, when KAS already lists the created run as active, so an overlapping launch finds it
// busy; a retry holds the same lock (lockRetryRecipe). unlock is idempotent.
func (rs *Runs) lockIdleRecipe(ctx context.Context, recipe string, o *launchOrigin) (unlock func(), err error) {
	if o.event != nil && rs.confirmer == nil {
		return nil, errNoTriggerConfirmer
	}
	release, err := rs.launchLocks.Lock(ctx, recipe)
	if err != nil {
		return nil, err
	}
	unlock = sync.OnceFunc(release)
	if err := rs.recipeIdle(ctx, recipe, o.ruleID()); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// startLaunched leases, routes and invokes a run workflow/new created on seat, releasing the recipe's launch lock once
// the lease is granted. A host session's lane is named after the lease, so a run whose lane is taken is settled as
// one never started (unstarted) rather than left unleased.
func (rs *Runs) startLaunched(
	ctx context.Context, a runAdmission, seat *launchSeat, wfID, recipe string, o *launchOrigin, unlock func(),
) error {
	err := rs.leaseLaunched(ctx, wfID, recipe, o, seat.host)
	unlock()
	if err != nil {
		// Only a triggered launch, always on a host session, fails here, before its lane is named.
		seat.sb.closeOwned(rs.bridges.closeSession)
		return err
	}
	if seat.hosted() {
		if err := rs.hostRun(ctx, seat, wfID); err != nil {
			return rs.unstarted(durable.Context(ctx), wfID, o, err)
		}
	}
	parent := seat.sb.SessionID()
	rs.recordParentSession(ctx, wfID, string(parent))
	rs.recordHost(ctx, wfID, string(parent), seat.host, o.origin)
	// Visible to Route before invoke is written, so the run's first frame reaches its parent session's lane.
	rs.router.registerOwner(wfID, parent)
	if _, err := rs.write(ctx, a, seat.sb, wfID, methodKiroWorkflowInvoke,
		map[string]any{keyWorkflowID: wfID}, mutationDrive); err != nil {
		return rs.invokeFailed(durable.Context(ctx), wfID, recipe, o, err)
	}
	// After invoke, so a run that never started leaves no timer.
	rs.armDeadline(ctx, wfID)
	return nil
}

// leaseLaunched grants a created run's lease before anything can execute (runlease.Lease). A triggered launch first
// names its attempt; an error from either step means the run must not be invoked, and the launch sends no cancel:
// NameAttempt's error means the confirmer already queued one, trigger.ErrLeaseNotGranted that the caller queues it.
func (rs *Runs) leaseLaunched(
	ctx context.Context, wfID, recipe string, o *launchOrigin, host *runlease.HostSecurity,
) error {
	switch {
	case o.origin == runlease.OriginAttached:
		rs.grantAttached(ctx, wfID, recipe, o)
		return nil
	case o.event == nil:
		rs.grantLease(ctx, wfID, recipe, *o, host)
		return nil
	}
	// Owned from the naming through the grant, so a cancel the rule queues meanwhile runs once the lease is written.
	release := rs.owners.holdAlways(wfID)
	defer release()
	if err := rs.confirmer.NameAttempt(o.event.ruleID, o.event.eventKey, wfID); err != nil {
		return err
	}
	if !rs.grantLease(ctx, wfID, recipe, *o, host) {
		// After a restart nothing would name the run, so its run_start would mint a lease that confirms nothing.
		return trigger.ErrLeaseNotGranted
	}
	return nil
}

func logLaunched(wfID, recipe string, dropped []string) {
	attrs := []any{"workflow_id", wfID, "recipe", recipe}
	if len(dropped) > 0 {
		attrs = append(attrs, "dropped_inputs", logsafe.Field(strings.Join(dropped, ",")))
	}
	slog.Info("workflow run launched", attrs...)
}

// invokeFailed settles a launch whose invoke failed and returns its error. For an attached or scheduled launch,
// an unconfirmed (verdictOf) or deadline-outlived answer may have started the run, so it keeps its lease, route and
// session under an armed deadline (errLaunchUnconfirmed); a refusal is a run never started (unstarted). A triggered
// launch returns with its lease and host session kept and its deadline unarmed, whatever the error: a lost reply can
// follow a run_start that already confirmed the event and armed it, and the attempt table decides from what the error
// proves.
func (rs *Runs) invokeFailed(ctx context.Context, wfID, recipe string, o *launchOrigin, err error) error {
	err = fmt.Errorf("workflow invoke: %w", err)
	if o.event != nil {
		return err
	}
	if verdictOf(err) == kasUnconfirmed || ctxAfterWrite(err) {
		rs.armDeadline(ctx, wfID)
		slog.Warn("a workflow run's start was sent but its answer was lost; kept as launched",
			"workflow_id", wfID, "recipe", recipe, "error", err)
		return fmt.Errorf("%w: %w", errLaunchUnconfirmed, err)
	}
	return rs.unstarted(ctx, wfID, o, unanswered(ctx, err))
}

// unstarted settles a leased run that was created and never started, and returns err. A triggered launch keeps its
// lease with its deadline unarmed, and the attempt table decides from what err proves. Any other run is deleted
// (removeUninvoked). A scheduled launch first records the failure on its schedule row; an attached launch has no
// row.
func (rs *Runs) unstarted(ctx context.Context, wfID string, o *launchOrigin, err error) error {
	if o.event != nil {
		return err
	}
	rs.recordScheduleOutcome(ctx, launchrule.Run{ScheduleID: o.scheduleRow().ID, WorkflowID: wfID},
		launchrule.Outcome{Status: launchrule.StatusFailed, Reason: launchrule.ReasonText(err.Error())})
	return rs.removeUninvoked(ctx, wfID, err)
}

// errLaunchUnremoved is a run never started whose delete failed, so it exists and holds its recipe.
var errLaunchUnremoved = errors.New("the run was created but could not be started, and marotte could not remove it, " +
	"so it holds its recipe until its deadline stops it. Open the run from History to delete it")

// removeUninvoked deletes a created run that never started, then drops marotte's record of it; refused is why it did
// not start. KAS lists a created, never-invoked run as running whatever became of its session
// (testdata/kas-probe/cancel-uninvoked.json), so a run left behind unleased would hold its recipe for good
// (recipeIdle). One KAS keeps stays leased under an armed deadline.
func (rs *Runs) removeUninvoked(ctx context.Context, wfID string, refused error) error {
	got, err := rs.deleteCall(ctx, wfID, runStop{})
	if got == kasTook || workflowNotFound(err) {
		rs.teardownDeleted(ctx, wfID)
		return refused
	}
	rs.armDeadline(ctx, wfID)
	slog.Warn("a workflow run that never started could not be deleted; kept until its deadline",
		"workflow_id", wfID, "error", err)
	return fmt.Errorf("%w: %w", errLaunchUnremoved, errors.Join(refused, err))
}

// sentInputs is what the launch sends of inputs: an unattended launch sends only the inputs its recipe declares,
// naming the rest in dropped, since nobody is there to fix a stored input its recipe no longer has.
func (o *launchOrigin) sentInputs(inputs, declared map[string]string) (sent map[string]string, dropped []string) {
	if o.origin != runlease.OriginScheduled && o.origin != runlease.OriginTriggered {
		return inputs, nil
	}
	return declaredInputs(inputs, declared)
}

func declaresEvery(declared, inputs map[string]string) bool {
	for k := range inputs {
		if _, ok := declared[k]; !ok {
			return false
		}
	}
	return true
}

func declaredInputs(inputs, declared map[string]string) (kept map[string]string, dropped []string) {
	kept = make(map[string]string, len(inputs))
	for k, v := range inputs {
		if _, ok := declared[k]; ok {
			kept[k] = v
		} else {
			dropped = append(dropped, k)
		}
	}
	slices.Sort(dropped)
	return kept, dropped
}

// runStop is who a stop tells KAS asked. The zero value attributes nothing: an attributed stop tells the agent the user stopped it.
type runStop struct {
	why    string
	byUser bool
}

// KAS caps reason and statusReason at 500 characters (marotte.RunStepEndReasonMax) and refuses a reason sent without an
// initiator.
const (
	initiatorUser      = "user"
	stopWhyTabClosed   = "tab closed"
	stopWhyChatDeleted = "chat deleted"
	stopWhyRewound     = "chat rewound"
)

// why is set only when the cause is not the stop button.
func userStop(why string) runStop { return runStop{byUser: true, why: why} }

func (s runStop) apply(params map[string]any) {
	if !s.byUser {
		return
	}
	params["initiator"] = initiatorUser
	if s.why != "" {
		params["reason"] = s.why
	}
}

// controlCaller is who sent a person's run control over REST, as callerOf reads the request.
type controlCaller int

const (
	// callerPage is marotte's own page: the reader's gesture.
	callerPage controlCaller = iota
	// callerAPI is any other caller, such as an agent's curl, which KAS would otherwise record as the user.
	callerAPI
)

// apiCallerReason rides beside initiator "user" on a callerAPI control, so KAS and userParked still read it as a
// person's while the client words it as an agent's (static-src/run-store.ts, testdata/pause_reasons.json).
const apiCallerReason = "asked through marotte's run API by a caller outside its page"

// stop is the attribution c's pause or stop carries.
func (c controlCaller) stop() runStop {
	if c == callerAPI {
		return userStop(apiCallerReason)
	}
	return userStop("")
}

// words is who a person's words on a run are from: nil for the page's, which are the user's own, else an unnamed API
// caller.
func (c controlCaller) words() *marotte.Caller {
	if c == callerAPI {
		return &marotte.Caller{}
	}
	return nil
}

// cancel stops a run on caller's behalf. A lost termination claim returns nil; a refused RPC is
// returned, and retryTermination retries it.
func (rs *Runs) cancel(ctx context.Context, workflowID string, caller controlCaller) error {
	return rs.cancelAs(ctx, workflowID, caller.stop())
}

// cancelAs is Cancel attributed to stop.
func (rs *Runs) cancelAs(ctx context.Context, workflowID string, stop runStop) error {
	if workflowID == "" {
		return errors.New("missing workflow id")
	}
	if !rs.claimTermination(workflowID) {
		return nil
	}
	return rs.finishTermination(ctx, workflowID, "", stop, func(ctx context.Context) error {
		// Parked or released: marotte no longer bounds this run.
		if !rs.bounded(workflowID) {
			return nil
		}
		return rs.cancelAs(ctx, workflowID, stop)
	})
}

var errNoTriggerConfirmer = errors.New("a triggered launch needs the launch rules, which are not wired")

// cancelRPC issues the cancel verb only. The host session stays resident: the run certifies the cancel at its node
// boundary, and its terminal `run_complete` releases the host.
func (rs *Runs) cancelRPC(ctx context.Context, workflowID string, stop runStop) error {
	params := map[string]any{keyWorkflowID: workflowID}
	stop.apply(params)
	err := rs.stopVerb(ctx, workflowID, methodKiroWorkflowCancel, params)
	if err != nil {
		return fmt.Errorf("workflow cancel call: %w", err)
	}
	return nil
}

// delete removes a run and everything kept about it, on the user's behalf; unrecoverable, and a refused
// delete leaves everything. A finished run is removed on disk; a live one is cancelled, then removed once kiro-cli
// lets it go (awaitRemoval), and the engine's delete is the last resort. errRunDeleting refuses a run another delete
// holds; errDeleteUnconfirmed reports an engine delete whose outcome is still being read back.
func (rs *Runs) delete(ctx context.Context, workflowID string) error {
	return rs.deleteAs(ctx, workflowID, userStop(""), viaDelete)
}

var errDeleteUnconfirmed = errors.New("the delete reached the run's agent but its answer was lost; " +
	"the run takes no messages until marotte reads back whether it is gone")

// deleteReconcileRetry is how long an unconfirmed delete waits before its run is read again. A var for tests.
var deleteReconcileRetry = 30 * time.Second

// deleteAs is Delete attributed to stop, for via (viaDelete, viaChatDelete or viaStop).
func (rs *Runs) deleteAs(ctx context.Context, workflowID string, stop runStop, via string) error {
	if workflowID == "" {
		return errors.New("missing workflow id")
	}
	d, err := rs.life.beginDelete(ctx, workflowID)
	if err != nil {
		return err
	}
	return rs.deleteHeld(ctx, d, stop, via)
}

// deleteHeld deletes the run d holds closed (deleteSteps) and settles d once the outcome is known. A run kiro-cli no
// longer finds is torn down all the same, and its not-found error returned.
func (rs *Runs) deleteHeld(ctx context.Context, d *runDeletion, stop runStop, via string) error {
	workflowID := d.workflowID
	var got kasVerdict
	var err error
	rs.stopSerialized(ctx, workflowID, func(sctx context.Context) bool {
		got, err = rs.deleteSteps(sctx, workflowID, stop, via)
		return got != kasRefused
	})
	switch got {
	case kasRefused:
		if workflowNotFound(err) {
			// No later list names the run, so nothing else would drop marotte's record of it.
			rs.teardownDeleted(ctx, workflowID)
		}
		d.settle()
		return err
	case kasUnconfirmed:
		slog.Warn("a workflow delete was sent but its answer was lost; reading the run back",
			"workflow_id", workflowID, "error", err)
		return rs.reconcileDelete(ctx, d, err)
	case kasTook:
	}
	rs.teardownDeleted(ctx, workflowID)
	d.settle()
	return nil
}

// deleteSteps removes the run on disk, kasTook once it is gone. A run kiro-cli has no state of goes to the engine's
// delete, which answers a gone run with success. A live or still-held run is cancelled and waited for (awaitRemoval),
// except on viaStop, whose stop window already spent its cancels, and one still held after that gets the engine's
// delete. No store sends the engine's delete.
func (rs *Runs) deleteSteps(ctx context.Context, workflowID string, stop runStop, via string) (kasVerdict, error) {
	if rs.store == nil {
		return rs.deleteCall(ctx, workflowID, stop)
	}
	scan := rs.chats.SessionOwners(ctx)
	try := func(opts kirosession.RemoveOptions) error {
		rem, err := rs.store.RemoveFinishedRun(workflowID, kirosession.AnyEnd, opts)
		if err == nil {
			logRemoved(&rem, via, len(scan.Owners.Of(rem.State.ParentSessionID)) > 0)
		}
		if rem.Owed > 0 {
			slog.Warn("run delete: the chat list could not all be read; the run is removed and its step logs wait for a complete read",
				"workflow_id", workflowID, "steps", rem.Owed)
		}
		return err
	}
	opts := kirosession.RemoveOptions{Held: chatHeld(scan), ScanComplete: scan.Complete}
	err := try(opts)
	if removalWaitable(err) && via != viaStop {
		err = rs.awaitRemoval(durable.Context(ctx), workflowID, stop, err, func(bound kirosession.R) error {
			opts.SettleBound = bound
			return try(opts)
		})
	}
	switch {
	case err == nil, errors.Is(err, kirosession.ErrRunRemoved):
		return kasTook, nil
	case errors.Is(err, kirosession.ErrRunAbsent):
		return rs.deleteCall(ctx, workflowID, stop)
	case removalWaitable(err):
		slog.Warn("run delete: the run did not end within the stop window; asking the engine to delete it",
			"workflow_id", workflowID, "error", err, "window", rs.deleteWindow())
		return rs.deleteCall(ctx, workflowID, stop)
	}
	return kasRefused, err
}

// defaultDeleteRetryBase and deleteRetryCeiling are awaitRemoval's first wait and its longest.
const (
	defaultDeleteRetryBase = time.Second
	deleteRetryCeiling     = 10 * time.Second
)

func (rs *Runs) deleteWindow() time.Duration { return cmp.Or(rs.deleteStopWindow, runStopWindow) }

// awaitRemoval cancels a run the removal found live or held, retried while the cancel fails, and attempts the removal
// again at 1, 2, 4 and 8 s and then every 10 s until the stop window ends; the window's last attempt lets an unsettled
// checkpoint cleanup go, logged by logRemoved. It answers the last attempt's error, or the runtime's shutdown.
func (rs *Runs) awaitRemoval(
	ctx context.Context, workflowID string, stop runStop, first error, attempt func(settleBound kirosession.R) error,
) error {
	deadline := time.Now().Add(rs.deleteWindow())
	wait := cmp.Or(rs.deleteRetryBase, defaultDeleteRetryBase)
	cancelOwed := errors.Is(first, kirosession.ErrRunNotFinished) || errors.Is(first, kirosession.ErrRunOwned)
	for {
		if cancelOwed {
			cctx, cancel := context.WithDeadline(ctx, deadline)
			err := rs.cancelRPC(cctx, workflowID, stop)
			cancel()
			if err != nil {
				slog.Warn("run delete: the run's cancel failed; retrying until the stop window ends",
					"workflow_id", workflowID, "error", err)
			} else {
				cancelOwed = false
			}
		}
		left := time.Until(deadline)
		if left <= 0 {
			return attempt(kirosession.AnyEnd)
		}
		t := time.NewTimer(min(wait, left))
		select {
		case <-t.C:
		case <-rs.lifecycle.shutdownCtx.Done():
			t.Stop()
			return rs.lifecycle.shutdownCtx.Err()
		}
		wait = min(wait*2, deleteRetryCeiling)
		if err := attempt(0); !removalWaitable(err) {
			return err
		}
	}
}

// deleteCall sends the delete once the engine is ready, then waits for its answer detached from ctx: a delete KAS
// may have applied is waited out, never abandoned.
func (rs *Runs) deleteCall(ctx context.Context, workflowID string, stop runStop) (kasVerdict, error) {
	params := map[string]any{keyWorkflowID: workflowID}
	stop.apply(params)
	h, _, release, err := rs.engine.acquire(ctx)
	if err != nil {
		return kasRefused, err
	}
	defer release()
	_, err = h.Call(durable.Context(ctx), methodKiroWorkflowDelete, params)
	err = workflow.Classify(err)
	return verdictOf(err), err
}

// reconcileDelete settles a delete whose answer was lost by reading the run back: one KAS still has
// reopens, one KAS no longer knows is torn down here, and an unreadable answer keeps the run closed and
// asks again later.
func (rs *Runs) reconcileDelete(ctx context.Context, d *runDeletion, cause error) error {
	switch rs.readBack(ctx, d.workflowID) {
	case runKept:
		slog.Info("a run whose delete was unconfirmed is still there, so it takes messages again",
			"workflow_id", d.workflowID)
		rs.clearStopping(ctx, d.workflowID)
		d.settle()
		return cause
	case runGone:
		rs.teardownDeleted(ctx, d.workflowID)
		d.settle()
		return nil
	case runUnread:
	}
	rs.reconcileLater(d)
	return fmt.Errorf("%w: %w", errDeleteUnconfirmed, cause)
}

func (rs *Runs) reconcileLater(d *runDeletion) {
	rs.lifecycle.afterUnlessDraining(deleteReconcileRetry, func() {
		ctx := rs.lifecycle.shutdownCtx
		if ctx.Err() != nil {
			return
		}
		if rs.reconcileDelete(ctx, d, errDeleteUnconfirmed) == nil {
			slog.Info("an unconfirmed workflow delete was confirmed", "workflow_id", d.workflowID)
		}
	})
}

type readBackVerdict int

const (
	runUnread readBackVerdict = iota
	runKept
	runGone
)

func (rs *Runs) readBack(ctx context.Context, workflowID string) readBackVerdict {
	r, err := rs.rawInspect(ctx, workflowID)
	if err != nil {
		if workflowNotFound(err) {
			return runGone
		}
		slog.Warn("could not read back a run whose delete was unconfirmed", "workflow_id", workflowID, "error", err)
		return runUnread
	}
	if r.undecoded != nil {
		return runUnread
	}
	return runKept
}

// teardownDeleted drops everything marotte keeps about a run that is gone from KAS's store.
func (rs *Runs) teardownDeleted(ctx context.Context, workflowID string) {
	rs.dropMCPSessions(ctx, rs.router.forgetWorkflow(workflowID))
	rs.translate.ForgetRunSteps(ctx, workflowID)
	rs.retries.clear(workflowID)
	rs.retrySends.forget(workflowID)
	rs.deleteRunLog(ctx, workflowID)
	rs.coord.closeBridge(ctx, marotte.RunHostChatID(workflowID), marotte.TurnOutcomeInterrupted)
	rs.forgetBounds(ctx, workflowID)
	rs.clearEnd(workflowID)
	if _, err := rs.freeRunLog(workflowID); err != nil {
		slog.Warn("run log: remove run directory", "workflow_id", workflowID, "error", err)
	}
	slog.Info("workflow run deleted", "workflow_id", workflowID)
}

// pause is caller's ask that a run stop, cancelling its in-flight turn; the reply confirms the ask. runTransitions
// decides it as a person's.
func (rs *Runs) pause(ctx context.Context, workflowID string, caller controlCaller) error {
	_, err := rs.transition(ctx, workflowID, &runRequest{want: personPause, verb: verbPause, caller: caller})
	return err
}

// resume is caller's re-drive of a paused run with a fresh executing budget. runTransitions decides it as a person's.
func (rs *Runs) resume(ctx context.Context, workflowID string, caller controlCaller) error {
	_, err := rs.transition(ctx, workflowID, &runRequest{want: personResume, verb: verbResume, caller: caller})
	return err
}

// Below clientRequestBudget, from which it is derived: the retry's own deadline, never a browser abort, decides
// whether it released a lease it minted. It bounds the host session's load and the call. A var for tests.
var retryTimeout = clientRequestBudget - 5*time.Second

// clientRequestBudget is the timeout @cplieger/reactive/fetch hard-wires into every apiAction.
const clientRequestBudget = 30 * time.Second

var errRetryRunDeleting = errors.New("this run is being deleted or checked for deletion, so nothing was retried. " +
	"Try again in a moment")

// errRetryRunOwned is a retry that waited out retryTimeout for the run's owner (runOwners): its launch rule's cancel
// or another retry of it.
var errRetryRunOwned = errors.New("this run is still being cancelled or retried, so nothing was retried. " +
	"Try again in a moment")

// errRetryOvertaken is a retry another request's retry of the same run overtook while it waited for the run's owner.
var errRetryOvertaken = errors.New("this run was retried by another request while this one waited, so nothing was " +
	"retried. Refresh to see where it is")

// errRetryRecipeLocked is a retry that waited out its deadline for the recipe's launch lock (Runs.launchLocks).
var errRetryRecipeLocked = errors.New("another launch or retry of this recipe is still starting, so nothing was " +
	"retried. Try again in a moment")

// errRetryBlockerUnread is a retry refused because another leased run of its recipe could not be read: retrying
// blind could allow a second live run.
var errRetryBlockerUnread = errors.New("kiro-cli did not answer a read of another live run of this recipe in " +
	"time, so nothing was retried. Try again in a moment")

// errRetryOutcomeUnknown reports a retry verb sent and not answered within retryTimeout: KAS may be running it, so
// the lease stays and the REST layer answers 504 still_applying.
var errRetryOutcomeUnknown = errors.New(
	"kiro-cli has not answered the retry yet and may still be running it. The run updates when it does",
)

// errRetryOutcomeUnreadable reports a retry KAS may have taken whose report was lost or unreadable. The run may be
// executing, so the remedy is refreshing, not retrying.
var errRetryOutcomeUnreadable = errors.New(
	"the retry was sent but its report was lost or could not be read, so which steps it reset " +
		"is unknown. Refresh the run to see where it is",
)

type kasRetryOutcome struct {
	WorkflowID     string   `json:"workflowId"`
	Status         string   `json:"status"`
	RetriedNodeIDs []string `json:"retriedNodeIds"`
}

// retry resets a failed or aborted run's failed work and reports what it reset, hosted from the origin the gate's read
// of the run (aff) names, refused while another run of its recipe is live (lockRetryRecipe). sent is
// rs.retrySends.at(workflowID) read before the gate's read. The caller bounds ctx by retryTimeout, the gate's read
// included (handleRetry).
func (rs *Runs) retry(
	ctx context.Context, workflowID string, aff *runAffordance, sent uint64,
) (out marotte.RunRetriedResponse, err error) {
	if workflowID == "" {
		return out, errors.New("missing workflow id")
	}
	// The purge re-reads a run under its delete hold and deletes on that answer, so no retry may run inside the hold.
	lease, err := rs.life.admit(workflowID)
	if err != nil {
		return out, command.StatusError(http.StatusConflict, errRetryRunDeleting)
	}
	defer lease.end()
	origin, holders, err := rs.retryOrigin(ctx, workflowID, aff)
	if err != nil {
		return out, err
	}
	recipe := origin.recipe
	unlock, err := rs.lockRetryRecipe(ctx, recipe, workflowID)
	if err != nil {
		return out, err
	}
	defer unlock()
	own, event, err := rs.ownForRetry(ctx, workflowID, sent)
	if err != nil {
		return out, err
	}
	defer own()
	// The lease before the verb, since retry's `run_start` can beat the reply, and before the host session's load,
	// which reads its presets from it.
	minted := rs.leaseForRetry(ctx, workflowID, &origin, holders, aff, event)
	rs.markRunAlive(ctx, workflowID, holders)
	host, release, err := rs.ensureResident(ctx, workflowID)
	defer release()
	if err != nil {
		if minted {
			rs.releaseLease(ctx, workflowID)
		}
		return out, rs.retryResidencyErr(ctx, err)
	}
	err = rs.controlSerialized(ctx, workflowID, func(sctx context.Context) error {
		var cErr error
		out, cErr = rs.retryCall(sctx, host, workflowID)
		return cErr
	})
	if errors.Is(err, errRetryOutcomeUnreadable) || errors.Is(err, errRetryOutcomeUnknown) {
		// The retry may be running; tearing down would kill the work mid-node. ctx may be spent and the client may
		// have left, so the re-arm's writes run detached.
		rs.rearmRetried(durable.Context(ctx), workflowID, &origin, holders)
		return out, err
	}
	if err != nil {
		// Return the minted lease, except on a context error after the write, where KAS may have taken the retry and
		// would run deadline-less.
		if minted && !ctxAfterWrite(err) {
			rs.releaseLease(ctx, workflowID)
		}
		return out, err
	}
	// Only on success: a refused retry re-drove nothing.
	rs.rearmRetried(ctx, workflowID, &origin, holders)
	slog.Info("workflow run retried",
		"workflow_id", workflowID, "recipe", recipe,
		"retried_nodes", len(out.RetriedNodeIDs), "status", out.Status)
	return out, nil
}

// retryOrigin is the origin a retry hosts the run from and the chats holding its marks, from the gate's read (aff):
// reused throughout, since nothing can learn it once the run re-drives, and two reads can disagree. A run nothing
// live reports on is refused (unreported).
func (rs *Runs) retryOrigin(
	ctx context.Context, workflowID string, aff *runAffordance,
) (runOrigin, []marotte.ChatID, error) {
	origin := originOfHead(&aff.head)
	if err := rs.unroutableOrigin(workflowID, &origin); err != nil {
		return origin, nil, err
	}
	holders, launchers, err := rs.retryHolders(ctx, workflowID, &origin)
	if err != nil {
		return origin, nil, err
	}
	if err := rs.unreported(ctx, workflowID, origin.parent.session, launchers); err != nil {
		return origin, nil, err
	}
	if err := rs.retryHostSecurity(ctx, workflowID, &origin); err != nil {
		return origin, nil, err
	}
	return origin, holders, nil
}

// lockRetryRecipe takes recipe's launch lock for a retry of workflowID and runs its single-run check
// (recipeIdleLeased) under it. The caller holds the lock until the verb returns, not only through the lease grant as
// a launch does: the retried run reads failed in KAS's list until KAS answers, so a launch admitted earlier would see
// no live row and its lease reconcile would release the retry's fresh lease.
func (rs *Runs) lockRetryRecipe(ctx context.Context, recipe, workflowID string) (unlock func(), err error) {
	unlock, err = rs.launchLocks.Lock(ctx, recipe)
	if err != nil {
		return nil, command.StatusError(http.StatusServiceUnavailable, errRetryRecipeLocked)
	}
	if err := rs.recipeIdleLeased(ctx, recipe, workflowID); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// ownForRetry makes the retry the run's owner (runOwners), then hands an abandoned run back to the person
// (handBackAbandoned), answering a live attempt's event. A retry sent since sent was read is decided on a stale
// gate read, so it is refused before any side effect; every retry verb is sent under the owner (retryCall), which
// makes the count under the hold exact. release is nil exactly when err is not.
func (rs *Runs) ownForRetry(
	ctx context.Context, workflowID string, sent uint64,
) (release func(), event *trigger.RetriedEvent, err error) {
	release, err = rs.owners.hold(ctx, workflowID)
	if err != nil {
		return nil, nil, command.StatusError(http.StatusConflict, errRetryRunOwned)
	}
	if rs.retrySends.at(workflowID) != sent {
		release()
		return nil, nil, command.StatusError(http.StatusConflict, errRetryOvertaken)
	}
	event, err = rs.handBackAbandoned(ctx, workflowID)
	if err != nil {
		release()
		return nil, nil, err
	}
	return release, event, nil
}

// leaseForRetry renews the run's lease for the retry, or grants one, reporting whether it minted one: a live
// attempt's run (event) is re-leased as that event's, so its run_start confirms the event, and any other from origin.
func (rs *Runs) leaseForRetry(
	ctx context.Context, workflowID string, origin *runOrigin, holders []marotte.ChatID, aff *runAffordance,
	event *trigger.RetriedEvent,
) (minted bool) {
	if l, held := rs.lease(workflowID); held && (l.ScheduleID != "" || l.RuleID != "") {
		rs.settleMissedEnd(ctx, &l, marotte.RunStatus(aff.head.Status))
	}
	if l, held := rs.lease(workflowID); held {
		// A manual or agent lease is the one this origin would grant; the run under it is a new one all the same, and
		// a person's launch, so depth 0.
		rs.restartLife(ctx, workflowID)
		rs.recordKeepChats(ctx, &l, holders)
		if err := rs.leaseStore().SetDepth(ctx, workflowID, 0); err != nil {
			slog.Warn("run lease: a retry's depth was not recorded on disk", "workflow_id", workflowID, "error", err)
		}
		return false
	}
	if event != nil {
		rs.grantEventRetryLease(ctx, workflowID, origin, holders, event)
		return true
	}
	rs.grantRetryLease(ctx, workflowID, origin, holders)
	return true
}

// retryCall issues the verb and decodes its report.
func (rs *Runs) retryCall(
	ctx context.Context, host *drivenHost, workflowID string,
) (marotte.RunRetriedResponse, error) {
	none := marotte.RunRetriedResponse{}
	r, known := rs.recordedNow()
	rs.retries.mark(workflowID, time.Now(), r, known)
	rs.retrySends.bump(workflowID)
	resp, err := host.call(ctx, rs, workflowID, methodKiroWorkflowRetry, map[string]any{keyWorkflowID: workflowID})
	if err != nil && ctx.Err() == nil && verdictOf(err) == kasUnconfirmed {
		return none, fmt.Errorf("%w: %w", errRetryOutcomeUnreadable, err)
	}
	if err != nil {
		return none, fmt.Errorf("workflow retry: %w", rs.retryDeadlineErr(ctx, err))
	}
	// Past here KAS accepted the verb: any failure is a lost report.
	if resp == nil || len(resp.Result) == 0 {
		return none, fmt.Errorf("%w: the reply carried no outcome", errRetryOutcomeUnreadable)
	}
	var out kasRetryOutcome
	if uErr := json.Unmarshal(resp.Result, &out); uErr != nil {
		return none, fmt.Errorf("%w: undecodable outcome: %w", errRetryOutcomeUnreadable, uErr)
	}
	// The reply must be about the run asked for.
	if out.WorkflowID != "" && out.WorkflowID != workflowID {
		return none, fmt.Errorf("%w: the reply names run %q, not %q",
			errRetryOutcomeUnreadable, out.WorkflowID, workflowID)
	}
	// Never nil on the wire.
	nodes := out.RetriedNodeIDs
	if nodes == nil {
		nodes = []string{}
	}
	return marotte.RunRetriedResponse{Status: out.Status, RetriedNodeIDs: nodes}, nil
}

// retrySends counts, per run, the retry verbs marotte sent. Unlike retryMarks, nothing drops a count while the run
// exists. The zero value is ready.
type retrySends struct {
	n  map[string]uint64
	mu sync.Mutex
}

func (s *retrySends) bump(workflowID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.n == nil {
		s.n = map[string]uint64{}
	}
	s.n[workflowID]++
}

func (s *retrySends) at(workflowID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n[workflowID]
}

// forget drops workflowID's count: the run is gone.
func (s *retrySends) forget(workflowID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.n, workflowID)
}

// retryResidencyErr labels a failed load of the run's session: errRunHostSlow for this call's deadline or the load's
// own budget running out, else the load failure itself.
func (*Runs) retryResidencyErr(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return errRunHostSlow
	}
	return fmt.Errorf("retry: load the run's session: %w", err)
}

// retryDeadlineErr labels a verb this call's deadline ended: errRetryOutcomeUnknown once it was written, since KAS may
// still apply it, else errRunHostSlow.
func (*Runs) retryDeadlineErr(ctx context.Context, err error) error {
	switch {
	case ctx.Err() == nil:
		return err
	case errors.Is(err, marotte.ErrNotWritten):
		return fmt.Errorf("%w: %w", errRunHostSlow, err)
	}
	return fmt.Errorf("%w: %w", errRetryOutcomeUnknown, err)
}

// errStepStatusRefused means KAS declined the update (a terminal run, a step that is not paused, a caller
// that is not the owning parent, or a paused step given a status other than completed or failed); the REST
// layer answers 409.
var errStepStatusRefused = errors.New("this run's step status was not changed")

// updateStatusAction is `_kiro/workflow/update`'s step-status action, sent explicitly because the tool schema requires it.
const updateStatusAction = "update_status"

// stepStatusRefusal returns KAS's reason for a declined update, else "". `Updated` is a *bool so absent reads as taken.
func stepStatusRefusal(resp *marotte.RPCResponse) string {
	if resp == nil || len(resp.Result) == 0 {
		return ""
	}
	var reply struct {
		Updated *bool  `json:"updated"`
		Message string `json:"message"`
	}
	if json.Unmarshal(resp.Result, &reply) != nil {
		return ""
	}
	if reply.Updated == nil || *reply.Updated {
		return ""
	}
	if reply.Message == "" {
		return "KAS gave no reason"
	}
	return reply.Message
}

// The node statuses marotte writes: a finished repeat, and a person's end of a paused step.
const (
	runStepCompleted = string(marotte.RunStepEndCompleted)
	runStepFailed    = string(marotte.RunStepEndFailed)
)

// stepFailedByHandReason is a failed end's statusReason when the person gave none, in place of KAS's default, which
// names its wire verb to the launching agent and every other client.
const stepFailedByHandReason = "Marked failed by hand."

// updateNodeStatus writes a person's status on the node nodeID names, a repeat paused at its cap or a paused step, and
// arms the run's deadline; KAS's decline is errStepStatusRefused with its reason. reason is kept only on a failed end,
// the one status whose reason KAS keeps on a paused step. A callerAPI end omits initiator: KAS records only an end
// carrying initiator user as the user's (markedDoneBy on a paused step, forcedInitiator on a repeat).
func (rs *Runs) updateNodeStatus(ctx context.Context, host *drivenHost, workflowID, nodeID, status, reason string, caller controlCaller) error {
	params := map[string]any{
		keyWorkflowID: workflowID,
		"action":      updateStatusAction,
		"status":      status,
		"nodeId":      nodeID,
	}
	if caller != callerAPI {
		params["initiator"] = initiatorUser
	}
	if status == runStepFailed {
		params["statusReason"] = cmp.Or(reason, stepFailedByHandReason)
	}
	resp, err := host.call(ctx, rs, workflowID, methodKiroWorkflowUpdate, params)
	if err != nil {
		if marotte.ReplyUnread(err) {
			// KAS may have ended the step and re-driven the run, so it is bounded as an end that took.
			rs.armDeadline(ctx, workflowID)
		}
		return err
	}
	if refusal := stepStatusRefusal(resp); refusal != "" {
		return fmt.Errorf("%w: %s", errStepStatusRefused, refusal)
	}
	rs.armDeadline(ctx, workflowID)
	return nil
}

// answerInput answers one parked step with the words, as a `session/prompt` to its own session;
// from is the API caller that sent them, nil for the user's own. The ask is checked against a
// fresh read of the run's host under the run's serializer, after marotte's own pending send was
// registered; the serializer is released before the prompt, whose refused arm can last a whole
// ordinary turn.
func (rs *Runs) answerInput(ctx context.Context, workflowID, askID, text string, from *marotte.Caller) (err error) {
	if workflowID == "" || askID == "" {
		return errors.New("missing workflow id or ask id")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("an answer cannot be empty")
	}
	c := rs.cellFor(workflowID)
	if c == nil {
		return errAskGone
	}
	host, releaseHost, err := rs.residentUntil(rs.lifecycle.answerDeadline())(ctx, workflowID)
	defer releaseHost()
	if err != nil {
		return err
	}
	lease, err := rs.life.admit(workflowID)
	if err != nil {
		// A delete KAS keeps reopens the run, so this is not "gone".
		return errAskStopping
	}
	defer lease.end()
	defer rs.kickCell(c)
	if aErr := c.acquire(ctx); aErr != nil {
		return aErr
	}
	held := true
	release := func() {
		if held {
			held = false
			c.release()
		}
	}
	defer release()
	if refusal := c.holdRefusal(); refusal != nil {
		return refusal
	}
	p := rs.registerPending(ctx, c)
	r, err := rs.readAsks(ctx, c)
	if err != nil {
		rs.clearPending(ctx, c, p)
		slog.Warn("could not read a run before answering it", "workflow_id", workflowID, "error", err)
		return errAskUnreadable
	}
	ask, err := askByID(r.asks, askID)
	if err != nil {
		rs.clearPending(ctx, c, p)
		return err
	}
	at := stepAddr{workflowID: workflowID, nodePath: workflow.PathKey(ask.NodePath), session: ask.StepSessionID}
	unlock, err := rs.steers.lock(ctx, workflowID)
	if err != nil {
		rs.clearPending(ctx, c, p)
		return err
	}
	defer unlock()
	c.sendingPending(p, ask.StepSessionID)
	release()
	got, err := rs.sendStepWords(ctx, host, at, text, "answer-"+askID, from)
	if got == kasRefused {
		rs.clearPending(ctx, c, p)
		return err
	}
	rs.repliedPending(ctx, c, p)
	if err != nil {
		return err
	}
	slog.Info("answered a parked workflow step", "workflow_id", workflowID,
		"node_path", scrubLog(at.nodePath))
	return nil
}

// "" for parentless.
type runParent struct {
	chat    marotte.ChatID
	session string
}

// err says why parent cannot route a verb. host is the security a parentless retry's host session reloads with, nil
// for the profile as it is now.
type runOrigin struct {
	err    error
	host   *runlease.HostSecurity
	parent runParent
	recipe string
}

// originOfHead is the origin a run's inspect state names, its chat left for the caller's owner scan to resolve.
func originOfHead(head *runHead) runOrigin {
	o := runOrigin{recipe: head.WorkflowName, parent: runParent{session: head.ParentSessionID}}
	if o.parent.session == "" {
		o.err = fmt.Errorf("%w: kiro-cli names no launching session for the run", errLaunchSessionUnavailable)
	}
	return o
}

// errRunUnread is a person's verb whose read of the run kiro-cli did not answer, before anything was sent. Answered
// 503: a later try usually succeeds.
var errRunUnread = errors.New("kiro-cli did not answer a read of this run in time, so nothing was sent to it. " +
	"Try again in a moment")

// runReadErr labels a failed read of a run errRunUnread when the engine did not answer it (a deadline, a cancel or an
// engine end), else returns err itself.
func runReadErr(err error) error {
	if isCtxErr(err) || errors.Is(err, marotte.ErrBridgeExited) {
		return fmt.Errorf("%w: %w", errRunUnread, err)
	}
	return err
}

// errLauncherUnread is a verb on an unleased run whose launching chat an unreadable chat file may hide. Answered 503.
var errLauncherUnread = errors.New("a chat file could not be read, so which chat launched this run is unknown " +
	"and nothing was sent to it. Try again")

// originOf reads an unleased run's origin by key. An ownerless parent is trusted only after a complete chat scan, or
// as the run's recorded host (parentlessHost): loading a chat's session as a run host replays that chat's transcript
// into the run.
func (rs *Runs) originOf(ctx context.Context, workflowID string) runOrigin {
	r, err := rs.rawInspect(ctx, workflowID)
	if workflowNotFound(err) {
		return runOrigin{err: errRunNotListed}
	}
	if err != nil {
		slog.Warn("could not read a run, so its parent chat and recipe are unknown",
			"workflow_id", workflowID, "error", err)
		if rErr := runReadErr(err); rErr != err {
			return runOrigin{err: rErr}
		}
		return runOrigin{err: fmt.Errorf("%w: reading the run: %w", errRunHostStart, err)}
	}
	if errors.Is(r.undecoded, workflow.ErrOtherRun) {
		return runOrigin{err: fmt.Errorf("%w: %w", errRunHostStart, r.undecoded)}
	}
	head, err := headOf(r.raw)
	if err != nil {
		return runOrigin{err: fmt.Errorf("%w: the run's state is undecodable: %w", errRunHostStart, err)}
	}
	if head.Status == "" {
		return runOrigin{err: errRunNotListed}
	}
	o := originOfHead(&head)
	if o.err != nil {
		return o
	}
	var complete bool
	o.parent.chat, complete = rs.chatForSession(ctx, o.parent.session)
	if o.parent.chat == "" && !complete && !rs.parentlessHost(ctx, workflowID, o.parent.session) {
		o.err = command.StatusError(http.StatusServiceUnavailable, errLauncherUnread)
	}
	return o
}

// unroutableOrigin is origin's error when nothing else names the run's launching session: a leased or resident run
// routes from its lease or its resident host (ensureResident), and an origin naming a parent session is routable.
func (rs *Runs) unroutableOrigin(workflowID string, origin *runOrigin) error {
	if origin.parent.session != "" || rs.residentRunHost(workflowID) != nil {
		return nil
	}
	if _, held := rs.lease(workflowID); held {
		return nil
	}
	return origin.err
}

// isCtxErr reports a cancellation or deadline at any depth: KAS may have taken a verb whose context ended.
func isCtxErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// ctxAfterWrite reports a ctx error that ended a call after its write, so kiro-cli may have taken the call.
func ctxAfterWrite(err error) bool {
	return isCtxErr(err) && !errors.Is(err, marotte.ErrNotWritten)
}

// Host requests and the three ask kinds reuse the chat handlers; lifecycle frames go
// workspace-global with an empty chat id; session/update goes to the run's own log
// (`runs/<workflowId>/entries.jsonl`) as run-scoped entry events.
func (rt *Runtime) dispatch(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	if msg.ID != nil {
		rt.dispatchRequest(ctx, chatID, origin, msg)
		return
	}
	// Before the prefix test.
	if msg.Method == methodKiroSessionNotify {
		rt.runs.onNotify(ctx, chatID, msg)
		return
	}
	// Keeps the run's chat id, so a toast names the run.
	if rt.dispatchWorkspace(ctx, chatID, origin, msg) {
		return
	}
	if strings.HasPrefix(msg.Method, "_kiro/workflow/") {
		if fn, ok := rt.chatHandlers[msg.Method]; ok {
			fn(ctx, "", msg)
		}
		if msg.Method == methodWFRunComplete {
			rt.releaseEndedHost(chatID, msg)
		}
		return
	}
	if msg.Method == marotte.MethodSessionUpdate {
		rt.handleRunStepFrame(ctx, chatID, msg)
		return
	}
	if _, ok := rt.noopMethods[msg.Method]; ok {
		return
	}
	slog.Debug("run host session: unhandled notification", "method", msg.Method, "chat_id", chatID)
}

// An unmatched one is refused, since silence wedges the step.
func (rt *Runtime) dispatchRequest(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	switch {
	case rt.inbound.handleFSRequest(ctx, chatID, origin, msg),
		rt.inbound.handleKiroFSRequest(ctx, chatID, origin, msg),
		rt.inbound.handleKiroClientRequest(ctx, chatID, origin, msg),
		rt.inbound.handleKiroSearchRequest(ctx, chatID, origin, msg),
		rt.inbound.handleKiroSecretRequest(ctx, chatID, origin, msg),
		// A step session takes its step's agent as its mode, so a spec, quick-spec or bug-fix step pulls too.
		rt.inbound.handleKiroWorkspaceRequest(ctx, chatID, origin, msg):
		return
	case strings.HasPrefix(msg.Method, methodTermPrefix):
		rt.handleTerminalRequest(ctx, chatID, origin, msg.Method, msg)
		return
	}
	if fn, ok := rt.askHandlers[msg.Method]; ok {
		fn(ctx, chatID, origin, msg)
		return
	}
	slog.Warn("run host session: refusing unexpected request", "method", msg.Method, "chat_id", chatID)
	_ = respondOn(ctx, rt.bridge.mgr, chatID, origin, msg, nil, &marotte.RPCError{
		Code:    marotte.RPCCodeMethodNotFound,
		Message: "unsupported on a run's host session: " + msg.Method,
	})
}

// releaseEndedHost closes a parentless run's host session once its run is terminal; a paused run keeps it resident,
// so resume, retry, Continue and answers need no reload. A goroutine, since this runs on the session's own forward.
func (rt *Runtime) releaseEndedHost(chatID marotte.ChatID, msg *marotte.RPCResponse) {
	var p struct {
		Status marotte.RunStatus `json:"status"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || !p.Status.Terminal() {
		return
	}
	if rt.bridge.mgr.get(chatID) == nil {
		return
	}
	slog.Info("a run ended, closing its host session", "chat_id", chatID, "status", p.Status)
	rt.lifecycle.goUnlessDraining(func() {
		rt.coord.closeBridge(rt.lifecycle.shutdownCtx, chatID, marotte.TurnOutcomeInterrupted)
	})
}

const agentSourcePrefix = "agent://"

// agentNamePattern is KAS's own check on the name after agent://.
var agentNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func isAgentSource(source string) bool { return strings.HasPrefix(source, agentSourcePrefix) }

// launchRecipe resolves a recipe source, from the held catalog when it names the source and declares every input the
// launch names, else from a live listing, or an agent:// source. The launch needs only the recipe's name and declared
// inputs, because KAS's workflow/new validates the source itself. A stale hold answers once a fresh listing has run
// recipeListPatience long: the launch then takes the stale hold's name and declared inputs, and an unattended one
// drops an input those declarations lack (sentInputs), which KAS would only have warned about. An agent run needs a
// prompt, and its recipe name is KAS's `agent-<name>`, so one live run per agent. KAS refuses an unregistered agent.
func (rs *Runs) launchRecipe(ctx context.Context, source string, inputs map[string]string) (marotte.Recipe, error) {
	if !isAgentSource(source) {
		held, stale := rs.recipes.heldCatalog()
		if i := slices.IndexFunc(held, func(r marotte.Recipe) bool { return r.Source == source }); i >= 0 &&
			declaresEvery(held[i].Inputs, inputs) {
			if !stale {
				return held[i], nil
			}
			recipes, _, err := rs.recipes.display(ctx, rs.lifecycle, rs.fetchRecipes, recipeListPatience)
			if err != nil {
				return marotte.Recipe{}, err
			}
			return findRecipe(recipes, source)
		}
		return rs.recipeBySource(ctx, source)
	}
	name := strings.TrimPrefix(source, agentSourcePrefix)
	if !agentNamePattern.MatchString(name) {
		return marotte.Recipe{}, errAgentNameInvalid
	}
	if strings.TrimSpace(inputs["prompt"]) == "" {
		return marotte.Recipe{}, errAgentPromptRequired
	}
	return marotte.Recipe{Name: "agent-" + name, Source: source}, nil
}

func (rs *Runs) recipeBySource(ctx context.Context, source string) (marotte.Recipe, error) {
	if source == "" {
		return marotte.Recipe{}, errMissingRecipeSource
	}
	recipes, err := rs.recipes.live(ctx, rs.lifecycle, rs.fetchRecipes)
	if err != nil {
		return marotte.Recipe{}, err
	}
	return findRecipe(recipes, source)
}

func findRecipe(recipes []marotte.Recipe, source string) (marotte.Recipe, error) {
	for _, r := range recipes {
		if r.Source == source {
			return r, nil
		}
	}
	return marotte.Recipe{}, fmt.Errorf("%w %q", errUnknownRecipe, source)
}

// errRunListUnavailable is a launch refused because KAS's run list could not be read.
var errRunListUnavailable = errors.New("run list unavailable")

// errHostSessionTaken is a created run whose id already has a host session, which the launch then does not own.
var errHostSessionTaken = errors.New("already has a host session")

// recipeIdle enforces the single-run rule (one live run per recipe, globally) against KAS's run list, the only source that sees runs
// marotte did not launch. The leases explain a blocking row as marotte's own orphan.
// ruleID names the event rule of a triggered launch, which is handed the run list's statuses; empty for any other.
func (rs *Runs) recipeIdle(ctx context.Context, name, ruleID string) error {
	runs, err := rs.list(ctx, nil)
	if err != nil {
		// Launching blind could allow a second live run.
		return fmt.Errorf("%w: %w", errRunListUnavailable, err)
	}
	status := make(map[string]marotte.RunStatus, len(runs))
	for i := range runs {
		status[runs[i].WorkflowID] = runs[i].Status
	}
	rs.reconcileLeasePresence(ctx, status, time.Now(), false)
	if ruleID != "" && rs.confirmer != nil {
		rs.confirmer.PruneAbandoned(ruleID, status)
	}

	for i := range runs {
		// WorkflowName is the recipe; Name carries any stamped label, which made this guard fail open. The lease's
		// recipe counts too: a launch from a held catalog keys it on a name a rename since moved off the listed run.
		l, leased := rs.lease(runs[i].WorkflowID)
		if !runs[i].Status.Active() || (runs[i].WorkflowName != name && (!leased || l.Recipe != name)) {
			continue
		}
		if busy := rs.blockingRun(ctx, runs[i].WorkflowID, name, runs[i].Status); busy != nil {
			return busy
		}
	}
	return nil
}

// blockingRun is the single-run rule's verdict on one active run of recipe: nil for marotte's own restart orphan,
// which it clears (clearBlockingOrphan), else the refusal naming the run and its lease's slot.
func (rs *Runs) blockingRun(
	ctx context.Context, workflowID, recipe string, status marotte.RunStatus,
) *schedule.BusyError {
	if rs.clearBlockingOrphan(ctx, workflowID, status) {
		slog.Info("cleared a restart-orphaned run that was holding its recipe",
			"workflow_id", workflowID, "recipe", recipe)
		return nil
	}
	busy := &schedule.BusyError{WorkflowID: workflowID}
	if l, held := rs.lease(workflowID); held {
		busy.ScheduleID, busy.SlotAt = l.ScheduleID, l.SlotAt
	}
	return busy
}

// recipeIdleLeased is the single-run rule for a retry of except, whose budget affords no run list: it reads
// marotte's leases of recipe and confirms each with one inspect, so a live run marotte never leased goes unseen.
// A lease whose run is over is settled; an unread one refuses, as recipeIdle does on an unread list.
func (rs *Runs) recipeIdleLeased(ctx context.Context, recipe, except string) error {
	held := rs.leaseStore().List()
	for i := range held {
		l := &held[i]
		if l.Recipe != recipe || l.WorkflowID == except {
			continue
		}
		status, ending, over, err := rs.readEnding(ctx, l.WorkflowID)
		if err != nil {
			slog.Warn("retry refused: another leased run of its recipe could not be read",
				"workflow_id", except, "other_workflow_id", l.WorkflowID, "recipe", recipe, "error", err)
			return command.StatusError(http.StatusServiceUnavailable, errRetryBlockerUnread)
		}
		if over {
			slog.Info("releasing the lease of a run inspect confirmed is over",
				"workflow_id", l.WorkflowID, "recipe", recipe)
			rs.settleOver(ctx, l, ending)
			continue
		}
		if busy := rs.blockingRun(ctx, l.WorkflowID, recipe, status); busy != nil {
			return busy
		}
	}
	return nil
}

// `plan` rides through as raw JSON (marotte.Recipe).
type kasRecipe struct {
	Inputs          map[string]string `json:"inputs"`
	Name            string            `json:"name"`
	Description     string            `json:"description"`
	ValidationError string            `json:"validationError"`
	Source          string            `json:"source"`
	Plan            json.RawMessage   `json:"plan"`
	BuiltIn         bool              `json:"builtIn"`
}

// recipeList is the list a person opens: a fresh listing, or the held catalog once that listing outlasts
// recipeListPatience, stale when kiro-cli reported a catalog change or its engine restarted since that hold's listing
// began. The listing runs on the runtime's lifetime, which waits for the engine, so a read that must not wait is
// answered here while no engine is ready: the held catalog, or still loading when there is none.
func (rs *Runs) recipeList(ctx context.Context) (recipes []marotte.Recipe, stale bool, err error) {
	if marotte.EngineWaitRefused(ctx) && !rs.engine.isReady() {
		if held, heldStale := rs.recipes.heldNow(rs.lifecycle, rs.fetchRecipes); held != nil {
			return held, heldStale, nil
		}
		return nil, false, classifyRecipeListErr(fmt.Errorf("%w: the agent engine is not ready", marotte.ErrBridgeExited))
	}
	return rs.recipes.display(ctx, rs.lifecycle, rs.fetchRecipes, recipeListPatience)
}

// fetchRecipes walks KAS's whole catalog; KAS admits every recipe file on each call.
func (rs *Runs) fetchRecipes(ctx context.Context) ([]marotte.Recipe, error) {
	raw, err := rs.engine.rawCall(ctx, "workflow listRecipes call", methodKiroWorkflowListRecipes,
		map[string]any{keyWorkspacePaths: []string{rs.lifecycle.workDir}})
	if err != nil {
		return nil, err
	}
	var list struct {
		Recipes []kasRecipe `json:"recipes"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]marotte.Recipe, 0, len(list.Recipes))
	for _, r := range list.Recipes {
		if r.Name == "" || r.Source == "" {
			continue
		}
		docKey, _ := translate.DocKeyFromAbs(r.Source)
		out = append(out, marotte.Recipe{
			Name:            r.Name,
			Description:     r.Description,
			ValidationError: r.ValidationError,
			Source:          r.Source,
			DocKey:          docKey,
			Inputs:          r.Inputs,
			Plan:            r.Plan,
			BuiltIn:         r.BuiltIn,
		})
	}
	return out, nil
}

// workflowNew creates the run on bridge and returns its id and KAS's launch warnings, each also logged, since the log
// is the only place an unattended launch's warnings reach. parent is the id of the session bridge is on, so frames
// route back to that session. workspacePaths stays for pre-0.63.3 engines.
func (rs *Runs) workflowNew(
	ctx context.Context, bridge engineSession, source string, inputs map[string]string,
	defaults marotte.RunDefaults, parent marotte.SessionID, label string,
) (id string, warnings []string, err error) {
	// Always a map: KAS answers "inputs is not iterable" without one.
	in := map[string]any{}
	for k, v := range inputs {
		in[k] = v
	}
	params := map[string]any{
		"workflowPath":    source,
		keyWorkspacePaths: []string{rs.lifecycle.workDir},
		"inputs":          in,
		"parentSessionId": string(parent),
	}
	if label != "" {
		params["runLabel"] = label
	}
	if defaults.Model != "" {
		params["modelId"] = defaults.Model
	}
	if defaults.Effort != "" {
		params["effortLevel"] = defaults.Effort
	}
	resp, err := bridge.CallLate(ctx, methodKiroWorkflowNew, params, rs.deleteLateRun)
	if cErr := workflow.Classify(err); cErr != nil {
		if ctx.Err() != nil && !errors.Is(cErr, marotte.ErrNotWritten) {
			return "", nil, fmt.Errorf("workflow new: kiro-cli did not answer in time and may have created the run: %w", cErr)
		}
		return "", nil, fmt.Errorf("workflow new: %w", cErr)
	}
	var res struct {
		WorkflowID string   `json:"workflowId"`
		Warnings   []string `json:"warnings"`
	}
	if err := json.Unmarshal(resp.Result, &res); err != nil || res.WorkflowID == "" {
		return "", nil, fmt.Errorf("%w: workflow new: reply carried no workflowId", errLaunchNewUnconfirmed)
	}
	for _, w := range res.Warnings {
		slog.Warn("workflow launch warning", "workflow_id", res.WorkflowID, "source", logsafe.Field(source),
			"warning", logsafe.Field(w))
	}
	return res.WorkflowID, res.Warnings, nil
}

// deleteLateRun deletes the run named by a workflow/new answer that came after its launch stopped waiting: nothing
// leases or starts that run, and KAS lists a created, never-invoked run as running for good (removeUninvoked).
func (rs *Runs) deleteLateRun(resp *marotte.RPCResponse, err error) {
	if err != nil && !marotte.ReplyUnread(err) {
		return
	}
	var res struct {
		WorkflowID string `json:"workflowId"`
	}
	if err != nil || json.Unmarshal(resp.Result, &res) != nil || res.WorkflowID == "" {
		slog.Warn("kiro-cli answered a launch after it stopped waiting and the answer could not be read, so a run "+
			"may exist that nothing started; check History", "error", err)
		return
	}
	rs.removeLateRun(res.WorkflowID, lateRunRetry, false)
}

// lateRunRetry is the wait before a late run's failed delete goes again, doubled after each failure up to
// deleteReconcileRetry. A var for tests.
var lateRunRetry = time.Second

// removeLateRun deletes workflowID and tries again until KAS confirms it gone or marotte stops: the run holds no
// lease, so no orphan sweep or deadline would ever clear it from its recipe.
func (rs *Runs) removeLateRun(workflowID string, wait time.Duration, warned bool) {
	release, ok := rs.lifecycle.enterUnlessDraining()
	if !ok {
		return
	}
	defer release()
	ctx, cancel := rs.engine.stallAware(rs.lifecycle.shutdownCtx, launchTimeout)
	defer cancel()
	got, err := rs.deleteCall(ctx, workflowID, runStop{})
	if got == kasTook || workflowNotFound(err) {
		slog.Warn("a workflow run created after its launch stopped waiting was deleted", "workflow_id", workflowID)
		return
	}
	if !warned {
		slog.Warn("a workflow run created after its launch stopped waiting could not be deleted yet; marotte keeps "+
			"trying, and if it restarts first, delete the run from History", "workflow_id", workflowID, "error", err)
	}
	rs.lifecycle.afterUnlessDraining(wait, func() {
		rs.removeLateRun(workflowID, min(2*wait, deleteReconcileRetry), true)
	})
}

// stalePauseReason is KAS's STALE_RUNNING_PAUSE_REASON for a run whose owner died. A literal: only this reason licenses a cancel.
const stalePauseReason = "Interrupted by agent restart; the previously running step was paused for resume."

// resumableReasonPrefixes open the reasons KAS's pauseVerdict gives a stop nobody chose, licensing a resume
// only. Prefixes, because KAS rewords the tails between releases and interpolates the network code; the
// interruption arm carries no pauseDetail, so its prefix is its only arm. TestPauseReasonsMatchBundle
// (internal/kascap) checks them against the pinned agent server.
var resumableReasonPrefixes = []string{
	"Step interrupted (agent shutdown or connection reset);",
	"Model service error (service 5xx or throttling);",
	"Transient connection error (",
}

// transientErrorClass is the `pauseDetail.class` KAS stamps for every transient fault; it reaches a
// parallel branch's pause, whose prose KAS re-renders.
const transientErrorClass = "transient-error"

// pauseDetail is KAS's pause classification on the `paused` frame and in inspect, one declaration for
// the predicate path. `occurredAt` is deliberately absent: only run_ask.go reads it.
type pauseDetail struct {
	Class string `json:"class"`
	Code  string `json:"code"`
}

// resumablePause reports whether marotte should resume a pause unasked: reason OR detail, since detail-less
// pauses and re-rendered prose each need one arm. restartPaused (run_orphan.go) cancels and never reads a detail.
func resumablePause(reason string, detail *pauseDetail) bool {
	if detail != nil && detail.Class == transientErrorClass {
		return true
	}
	if reason == stalePauseReason {
		return true
	}
	return slices.ContainsFunc(resumableReasonPrefixes, func(p string) bool { return strings.HasPrefix(reason, p) })
}

// defaultOrphanResumeDelay is when the resume sweep re-reads a run KAS still lists running after an engine end:
// KAS judges a run's owner dead 135 s after its last beat (staleAfterMs, 4.5 beats of 30 s)
// and allows one beat of reader drift (kiro-cli 2.29.1). Runs.orphanResumeDelay carries it.
const defaultOrphanResumeDelay = 165 * time.Second

// resumeInterruptedRuns resumes the restart-paused runs this chat's session chain launched, and sweeps again after
// Runs.orphanResumeDelay while KAS has not yet reconciled one; never resumeAll, which would undo deliberate pauses. Each
// later sweep is lc's work, so once the chat's life ended the sweeps stand down: its next open runs its own. Each
// carries ctx's failed return (withFailedReturn).
func (rs *Runs) resumeInterruptedRuns(ctx context.Context, lc *chatLifecycle, chatID marotte.ChatID) {
	if s := rs.resumeChainRuns(ctx, chatID, lc.endedNow); s.running || s.failed {
		slog.Info("rehydrate: a run is still listed running, or the chat's runs could not be listed or resumed; sweeping again later",
			"chat_id", chatID, "delay", rs.orphanResumeDelay)
		begin := func() (context.Context, func(), bool) {
			sweepCtx, done, ok := lc.beginWork(workSweep)
			if !ok {
				slog.Debug("rehydrate: the chat closed; its later run sweeps stand down", "chat_id", chatID)
				return nil, done, false
			}
			return carryFailedReturn(ctx, sweepCtx), done, true
		}
		rs.retryResumeLater(begin, func(ctx context.Context) bool { return rs.resumeChainRuns(ctx, chatID, lc.endedNow).failed },
			func(sweeps int) {
				slog.Error("rehydrate: the chat's runs could not be listed or resumed by any sweep; the chat's next reopen tries again",
					"chat_id", chatID, "sweeps", sweeps)
			})
	}
}

// maxResweeps bounds a resume's tries, the caller's first included (retryResumeLater).
const maxResweeps = 5

// retryResumeLater follows the caller's one try: it calls try after Runs.orphanResumeDelay, again while it reports a
// failed resume, until maxResweeps tries in all, then spent with that count. Each try runs on the context begin
// answers and calls its done when it returns; a refused begin, or a stopping runtime, tries nothing more.
func (rs *Runs) retryResumeLater(begin func() (context.Context, func(), bool), try func(context.Context) (failed bool), spent func(tries int)) {
	var after func(tries int)
	after = func(tries int) {
		if tries >= maxResweeps {
			spent(tries)
			return
		}
		rs.lifecycle.afterUnlessDraining(rs.orphanResumeDelay, func() {
			ctx, done, ok := begin()
			if !ok {
				return
			}
			failed := try(ctx)
			done()
			if failed {
				after(tries + 1)
			}
		})
	}
	after(1)
}

// runtimeSweep is a sweep outside any chat's life, on the runtime's lifetime: it always begins.
func (rs *Runs) runtimeSweep() (context.Context, func(), bool) {
	ctx, cancel := rs.lifecycle.derivedContext()
	return ctx, cancel, true
}

// chainSweep is what one resume sweep left unreconciled: a run still listed running, which after an engine end KAS
// reads until its staleness window passes, or a run list or automatic resume that failed.
type chainSweep struct {
	running bool
	failed  bool
}

// resumeChainRuns is one resume sweep of chatID's session chain, standing down before a resume once ended reports
// the chat's life over.
func (rs *Runs) resumeChainRuns(ctx context.Context, chatID marotte.ChatID, ended func() bool) (s chainSweep) {
	rec, found, err := rs.chats.Lookup(ctx, chatID)
	if err != nil {
		slog.Warn("rehydrate: chat record unreadable, retrying the resume sweep", "chat_id", chatID, "error", err)
		s.failed = true
		return s
	}
	if !found {
		return s
	}
	chain := make(map[string]bool, len(rec.PriorACPSessionIDs)+1)
	chain[rec.ACPSessionID] = true
	for _, id := range rec.PriorACPSessionIDs {
		chain[id] = true
	}

	runs, err := rs.listRaw(ctx)
	if err != nil {
		slog.Warn("rehydrate: run list unavailable, skipping resume sweep", "chat_id", chatID, "error", err)
		s.failed = true
		return s
	}
	for i := range runs {
		r := &runs[i]
		if !chain[r.ParentSessionID] {
			continue
		}
		switch marotte.RunStatus(r.Status) {
		case marotte.RunStatusPaused:
			if ended() {
				return s
			}
			if rs.healResume(ctx, chatID, r.WorkflowID) == resumeFailed {
				s.failed = true
			}
		case marotte.RunStatusRunning:
			s.running = true
		case marotte.RunStatusCompleted, marotte.RunStatusFailed, marotte.RunStatusAborted, marotte.RunStatusCancelled:
		}
	}
	// The chat's session is resident again, so every run it hosts is read again.
	rs.kickChat(chatID)
	return s
}

// maxAutoHeals bounds automatic resumes no lasting progress separates; a fourth try against a dead network says nothing.
const maxAutoHeals = 3

// healHeadwayWindow is how long after a resume's first output frame its steps must still produce one, with no pause
// between, for the resume to count as succeeded and refund its heal (healHeadway).
const healHeadwayWindow = 10 * time.Second

// defaultHealBaseDelay is the first automatic resume's delay, doubling (5s, 10s, 20s), so a deliberate cancel
// can land first. Runs.healBaseDelay carries it.
const defaultHealBaseDelay = 5 * time.Second

// healRecheckWait bounds how long a question pause's heal waits for its step's turn end, which KAS streams on the
// step's session and so can land after the pause frame. A var for tests.
var healRecheckWait = 3 * time.Second

// healPaused resumes a run KAS just parked for a reason nobody chose, and finds the gate's own landed pause
// (findHolds), off the `_kiro/workflow/paused` frame. After `next`, so the client renders the pause first.
func (rs *Runs) healPaused(
	next func(context.Context, marotte.ChatID, *marotte.RPCResponse),
) func(context.Context, marotte.ChatID, *marotte.RPCResponse) {
	return func(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse) {
		next(ctx, chatID, msg)
		f := decodePauseFrame(msg)
		if f.WorkflowID == "" {
			return
		}
		if isHoldReason(f.InitiatorReason) {
			// Every run kind's: a parentless run's frame names no chat.
			rs.findHoldsAsync(f.WorkflowID)
			return
		}
		if chatID == "" {
			chatID = rs.parentlessRunChat(f.WorkflowID)
		}
		if chatID == "" {
			return
		}
		plan := rs.healsPause(ctx, chatID, &f)
		if plan == healNone {
			return
		}
		rs.shutHeadway(f.WorkflowID)
		if plan == healRecheck {
			rs.recheckAfterAskTurnEnds(ctx, chatID, &f)
			return
		}
		rs.scheduleHeal(ctx, chatID, &f, plan)
	}
}

// recheckAfterAskTurnEnds is scheduleHeal for a question pause, once its asking step's turn ended (awaitAskTurnEnds).
func (rs *Runs) recheckAfterAskTurnEnds(ctx context.Context, chatID marotte.ChatID, f *pauseFrame) {
	if rs.log == nil || rs.log.askTurnEnd(f.WorkflowID) == nil {
		rs.scheduleHeal(ctx, chatID, f, healRecheck)
		return
	}
	rs.lifecycle.goUnlessDraining(func() {
		hctx, cancel := rs.lifecycle.derivedContext()
		defer cancel()
		if rs.awaitAskTurnEnds(hctx, f.WorkflowID) {
			rs.scheduleHeal(hctx, chatID, f, healRecheck)
		}
	})
}

// scheduleHeal reads the paused run f names again through resumeIfInterrupted, after a delay that doubles with each
// heal spent, or at once past the budget, where a read that would heal records marotte's stop instead.
func (rs *Runs) scheduleHeal(ctx context.Context, chatID marotte.ChatID, f *pauseFrame, plan healPlan) {
	workflowID := f.WorkflowID
	// The resume claims the heal (resumeIfInterrupted); the count here spaces the attempts and stops them at the
	// budget.
	spent := rs.healsSpent(workflowID)
	// Before the frame's cell read is kicked, so a run the heal takes never reads engine_paused first.
	rs.attention.healing(workflowID, spent+1)
	if spent >= maxAutoHeals {
		rs.lifecycle.goUnlessDraining(func() {
			hctx, cancel := rs.lifecycle.derivedContext()
			defer cancel()
			rs.healResumeMarked(hctx, chatID, workflowID)
		})
		return
	}
	delay := rs.healBaseDelay * time.Duration(1<<spent)
	level, what := slog.LevelInfo, "scheduling the automatic resume of an involuntarily paused run"
	if plan == healRecheck {
		level, what = slog.LevelDebug, "scheduling a re-read of a step's question pause, which a throttle may have caused"
	}
	slog.Log(ctx, level, what, "workflow_id", scrubLog(workflowID), "chat_id", chatID,
		"pause_reason", scrubLog(f.PauseReason), "delay", delay)
	rs.lifecycle.afterUnlessDraining(delay, func() {
		hctx, cancel := rs.lifecycle.derivedContext()
		defer cancel()
		rs.healResumeMarked(hctx, chatID, workflowID)
	})
}

// healResume is resumeIfInterrupted under the run's healing mark (runAttention.healing), which a resume that did not
// take the run clears, so the run reads engine_paused rather than healthy.
func (rs *Runs) healResume(ctx context.Context, chatID marotte.ChatID, workflowID string) resumeOutcome {
	rs.attention.healing(workflowID, rs.healsSpent(workflowID)+1)
	return rs.healResumeMarked(ctx, chatID, workflowID)
}

// healResumeMarked is healResume once the mark is set.
func (rs *Runs) healResumeMarked(ctx context.Context, chatID marotte.ChatID, workflowID string) resumeOutcome {
	out := rs.resumeIfInterrupted(ctx, chatID, workflowID)
	if out != resumeWritten && out != resumeHeld {
		rs.attention.healed(workflowID)
	}
	return out
}

// awaitAskTurnEnds waits until every open step turn of the run that asked has ended (runLog.askTurnEnd), or
// healRecheckWait passes; false when ctx ends first. A turn_end, not a display_error, settles it: the throttle is
// read off the turn's `error` stop (runTurn.transientFailure).
func (rs *Runs) awaitAskTurnEnds(ctx context.Context, workflowID string) bool {
	timer := time.NewTimer(healRecheckWait)
	defer timer.Stop()
	for end := rs.log.askTurnEnd(workflowID); end != nil; end = rs.log.askTurnEnd(workflowID) {
		select {
		case <-end:
		case <-timer.C:
			slog.Info("a step's question pause is read without its turn end, which did not arrive in time",
				"workflow_id", scrubLog(workflowID), "wait", healRecheckWait)
			return true
		case <-ctx.Done():
			return false
		}
	}
	return true
}

// healPlan is what healPaused schedules for a pause frame.
type healPlan int

const (
	healNone healPlan = iota
	// healResumes is a pause marotte resumes unasked.
	healResumes
	// healRecheck is a step's question pause, re-read once its step's turn ended (readPauseState decides).
	healRecheck
)

// askPauseReason is KAS 3.1.0's pauseReason for a step's warning, which it also gives a throttle that fails the
// turn after that warning was answered (Runs.throttledAsks).
const askPauseReason = "Step requested user input via send_message."

// healsPause plans the frame's heal: a resume for resumablePause or a step turn of the run that failed on a transient
// model error, a re-read for a question pause whose step's turn end may land after this frame (it streams on the
// step's session), none otherwise.
func (rs *Runs) healsPause(ctx context.Context, chatID marotte.ChatID, f *pauseFrame) healPlan {
	var failed stepFailure
	if rs.log != nil {
		failed = rs.log.failedStep(f.WorkflowID)
	}
	if resumablePause(f.PauseReason, f.PauseDetail) || failed.transient {
		return healResumes
	}
	if f.PauseReason == askPauseReason && f.PauseDetail == nil {
		return healRecheck
	}
	// Without this a decline is silent; Debug because deliberate pauses land here too, Info after a failed turn.
	level := slog.LevelDebug
	if failed.path != "" {
		level = slog.LevelInfo
	}
	slog.Log(ctx, level, "a paused run was left alone: its pause is not one marotte resumes unasked",
		"workflow_id", scrubLog(f.WorkflowID), "chat_id", chatID,
		"pause_reason", scrubLog(f.PauseReason),
		"pause_class", scrubLog(pauseClassOf(f.PauseDetail)),
		"pause_code", scrubLog(pauseCodeOf(f.PauseDetail)),
		"failed_step", scrubLog(failed.path), "failed_code", scrubLog(failed.code))
	return healNone
}

// parentlessRunChat is the chat id a parentless run's heal is addressed by, as resumeParentless addresses it; "" for
// a chat-parented run, whose frames name its chat, and for a run marotte holds no lease for.
func (rs *Runs) parentlessRunChat(workflowID string) marotte.ChatID {
	if l, held := rs.lease(workflowID); held && !l.Origin.ChatParented() {
		return marotte.RunHostChatID(workflowID)
	}
	return ""
}

// pauseFrame is the fields the heal reads off `_kiro/workflow/paused`, decoded separately
// from lifecycleFrame. Pointer first for govet's fieldalignment.
type pauseFrame struct {
	PauseDetail     *pauseDetail `json:"pauseDetail"`
	WorkflowID      string       `json:"workflowId"`
	PauseReason     string       `json:"pauseReason"`
	InitiatorReason string       `json:"initiatorReason"`
}

// pauseClassOf names a pause's class for a log line only; predicates compare the field directly.
func pauseClassOf(d *pauseDetail) string {
	if d == nil {
		return "(none)"
	}
	return d.Class
}

func pauseCodeOf(d *pauseDetail) string {
	if d == nil {
		return "(none)"
	}
	return d.Code
}

// unmarshalKeepingReadable decodes data into dst, keeping every field that decoded when one field's type
// drifted: `encoding/json` finishes the object on a type mismatch. A syntax error is not tolerated.
func unmarshalKeepingReadable(data []byte, dst any) bool {
	err := json.Unmarshal(data, dst)
	if err == nil {
		return true
	}
	var typeErr *json.UnmarshalTypeError
	return errors.As(err, &typeErr)
}

func decodePauseFrame(msg *marotte.RPCResponse) pauseFrame {
	var f pauseFrame
	if msg == nil || len(msg.Params) == 0 {
		return f
	}
	if !unmarshalKeepingReadable(msg.Params, &f) {
		return pauseFrame{}
	}
	return f
}

// healProgress refills a run's per-stall budgets when a node completes.
func (rs *Runs) healProgress(
	next func(context.Context, marotte.ChatID, *marotte.RPCResponse),
) func(context.Context, marotte.ChatID, *marotte.RPCResponse) {
	return func(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse) {
		if f := decodeNodeFrame(msg); f.WorkflowID != "" {
			rs.clearHeals(f.WorkflowID)
			// The cancel ladder too: a refusal speaks only for its moment (maxCancelRetries).
			rs.clearCancelRetries(f.WorkflowID)
			// And the idle window. Both run populations reach this: the run host session reuses chatHandlers for every `_kiro/workflow/*` method.
			rs.refillDeadline(ctx, f.WorkflowID)
		}
		next(ctx, chatID, msg)
	}
}

type nodeFrame struct {
	WorkflowID string `json:"workflowId"`
}

func decodeNodeFrame(msg *marotte.RPCResponse) nodeFrame {
	var f nodeFrame
	if msg == nil || len(msg.Params) == 0 {
		return f
	}
	if json.Unmarshal(msg.Params, &f) != nil {
		return nodeFrame{}
	}
	return f
}

// resumeOutcome is what one automatic resume did; only resumeFailed is worth another try.
type resumeOutcome int

const (
	resumeWritten resumeOutcome = iota + 1
	// resumeSkipped: not a pause marotte resumes unasked, or the run's heal budget is spent (recorded as marotte's
	// stop, no pause written), or a scheduled run ended.
	resumeSkipped
	resumeHeld
	// resumeFailed: the run could not be read, its session made resident or its resume written, or a scheduled run
	// past its heal budget could not be ended.
	resumeFailed
)

// resumeIfInterrupted is every automatic resume: it resumes a run paused for a cause nobody chose under the run's
// heal budget, or holds it while the sign-in gate is closed.
func (rs *Runs) resumeIfInterrupted(ctx context.Context, chatID marotte.ChatID, workflowID string) resumeOutcome {
	out, _ := rs.retryResume(ctx, chatID, workflowID, false)
	return out
}

// retryResume is resumeIfInterrupted for one try of a resume its caller retries: charged says an earlier try's heal
// still stands, so this try claims none. It reports whether a heal stands after this try. runTransitions decides it.
func (rs *Runs) retryResume(
	ctx context.Context, chatID marotte.ChatID, workflowID string, charged bool,
) (resumeOutcome, bool) {
	c, _ := rs.transition(ctx, workflowID, &runRequest{want: healResume, chatID: chatID, charged: charged})
	return c.outcome, c.charged
}

func isStatusRefusal(err error) bool {
	_, _, ok := command.StatusOf(err)
	return ok
}

// errRunListPartial is a workflow/list reply with no runs array: it proves no run absent, so it is no empty list.
var errRunListPartial = errors.New("the run list reply carries no runs array")

// listRaw lists runs with their raw parent session ids, for callers that scope by
// session chain rather than by resolved chat. A reply with no runs array is errRunListPartial.
func (rs *Runs) listRaw(ctx context.Context) ([]kasWorkflowRun, error) {
	cctx, cancel := context.WithTimeout(ctx, sessionListTimeout)
	defer cancel()
	// workspacePaths is a required array (methodKiroWorkflowList).
	raw, err := rs.engine.rawCall(cctx, "workflow list call", methodKiroWorkflowList,
		map[string]any{keyWorkspacePaths: []string{rs.lifecycle.workDir}})
	if err != nil {
		return nil, err
	}
	var list kasWorkflowRuns
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	if list.Runs == nil {
		return nil, errRunListPartial
	}
	return *list.Runs, nil
}

// runInventory answers every run with its launching session and status, for a teardown that must reach every run a
// chat launched: KAS's run list, else the run state KAS keeps on disk, since KAS has no by-parent read and an
// unanswered list is not a chat that launched nothing.
func (rs *Runs) runInventory(ctx context.Context) ([]kasWorkflowRun, error) {
	runs, err := rs.listRaw(ctx)
	if err == nil || rs.store == nil {
		return runs, err
	}
	states, dErr := rs.store.RunsOnDisk()
	if dErr != nil {
		return nil, errors.Join(err, dErr)
	}
	slog.Warn("the run list could not be read; using the run state kiro-cli keeps on disk", "error", err, "runs", len(states))
	out := make([]kasWorkflowRun, len(states))
	for i := range states {
		out[i] = kasWorkflowRun{WorkflowID: states[i].WorkflowID, Status: states[i].Status, ParentSessionID: states[i].ParentSessionID}
	}
	return out, nil
}

// deleteForSessions deletes every run these sessions launched, whatever its status: KAS refuses a session
// delete while the session owns a live run.
func (rs *Runs) deleteForSessions(ctx context.Context, chatID marotte.ChatID, sessionChain []string, stop runStop) {
	if len(sessionChain) == 0 {
		return
	}
	// The same test RunHolders attributes every run keep fact by, so this deletes exactly the runs whose facts
	// would have kept the chat.
	owners := chat.OwnersOfChain(chatID, sessionChain)
	runs, err := rs.runInventory(ctx)
	if err != nil {
		slog.Warn("delete: no run inventory could be read, skipping run delete", "chat_id", chatID, "error", err)
		return
	}
	for i := range runs {
		r := &runs[i]
		if len(owners.Of(r.ParentSessionID)) == 0 {
			continue
		}
		if dErr := rs.deleteAs(ctx, r.WorkflowID, stop, viaChatDelete); dErr != nil {
			slog.Warn("delete: run delete failed", "workflow_id", r.WorkflowID, "chat_id", chatID, "error", dErr)
		}
	}
}
