package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/keylock"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

// Runs owns the workflow-run surface: launch, cancel, retry, the durable lease, the deadline and turn-cap
// arms. It holds collaborators, not a *Runtime; `mu` guards bounds.
type Runs struct {
	chats     runChatReader
	translate runTranslator
	perms     runPermClaimer
	bus       runBroadcaster
	leases    *runlease.Store `wiring:"optional"`
	// launchLocks serializes, per recipe name, a launch's single-run check through its lease grant (launchAs) and a
	// retry's through its verb (lockRetryRecipe).
	launchLocks *keylock.Set[string]
	// log is the run record: one entry log per run under <configDir>/runs, its open step turns and hosts.
	log     *runLog `wiring:"optional"`
	bridges *bridgeManager
	coord   *bridgeCoordinator
	// signIn is the sign-in's health a step's refused credential reports to; signInAsks its ask book, which each step
	// turn marks at its open, nil with no vault.
	signIn     *signInHealth
	signInAsks *signInAsks `wiring:"optional"`
	// notices queues per launching chat the finished runs whose notice KAS put in its steering buffer (run_notices.go).
	notices map[marotte.ChatID][]runNotice
	// plans holds each run's newest plan revision (run_plan.go), under mu.
	plans runPlans
	// engine is the one agent engine every read and stop is an engine call on; router routes the run's frames.
	engine *engineOwner
	router *engineRouter
	// mutations are the driving and stopping writes whose effect is not observed yet (run_mutations.go).
	mutations *runMutations
	// doorSettings is a host door's inputs (Runtime.readSessionSettings).
	doorSettings func(context.Context) sessionSettings
	// servedModels is GET /api/config-template's model list (Runtime.servedModels), for checkRunDefaults.
	servedModels func(context.Context) ([]marotte.SessionModel, bool)
	// dropMCPSessions ends the MCP views of a deleted run's step sessions (mcpRegistry.dropSessions).
	dropMCPSessions func(context.Context, []marotte.SessionID)
	// now dates a resume's output for the heal budget (healHeadway); a field for tests.
	now func() time.Time
	// runEnded asks the retention purge for a pass when a run ends.
	runEnded  func() `wiring:"optional"`
	lifecycle *lifetime
	// workDir is the root projected diff paths are relative to, a value so step tests need no lifetime.
	workDir string
	// hookTriggers names a replayed step hook card's trigger (Runtime.hookTriggers).
	hookTriggers hookTriggerNamer
	steers       *stepSteers
	// asks is the ask core's per-run cells (run_asks.go).
	asks runAsks
	// attention is the run-attention ledger (run_attention.go); notifyChat is the notify door it wakes a chat through.
	attention  *runAttention
	notifyChat func(ctx context.Context, chat marotte.ChatID, text string) (command.NotifyReceipt, error)
	// stepReplays holds the step-transcript reads in flight (step_replay.go).
	stepReplays stepReplays
	// unconfirmed answers a retried step message whose engine died before replying (run_message.go).
	unconfirmed unconfirmedSends
	// life admits every step-session mutation against a Delete (run_lifecycle.go).
	life runLifecycle
	// purgeFailed holds the runs whose retention removal failed recently (run_purge.go).
	purgeFailed purgeFailures
	// warned holds the retention WARNs logged once per process (run_purge.go).
	warned warnedOnce
	// logSweep is the orphaned run-log sweep's poison set and pace (run_log_sweep.go).
	logSweep logSweepState
	// recorded is the keep-state reconcile's runs/ attribution, which RunsParentedBy reads (run_owner.go).
	recorded recordedRuns
	// store is kiro-cli's run store on disk (kirosession.Reaper); nil with no reaper.
	store runDiskStore `wiring:"optional"`
	// marks throttles the run keep marks' progress refresh and keeps ended unattributed runs (run_keepstate.go).
	marks runMarks
	// retries marks each run whose retry KAS has not shown taking effect, the purge's retry in flight (run_purge.go).
	retries retryMarks
	// retrySends is the per-run count of retry verbs sent, read under the recipe's launch lock to tell a retry
	// overtaken since its gate read (Runs.retry).
	retrySends retrySends
	// sweep pauses the running runs while the gate is closed (run_gate.go).
	sweep gateSweep
	// hosts serializes, per run, making its launching session resident (ensureResident). hosts, resumes and
	// sweep.turns are built in New; a nil set panics on its first lock.
	hosts *keylock.Set[string]
	// resumes serializes, per run, every resume marotte writes, so an automatic one reads the run after any other.
	resumes *keylock.Set[string]
	bounds  runBoundsState
	// signals watches for KAS moving a paused step's lane on early (run_signal_tripwire.go).
	signals signalTripwire
	// gate holds run work while the engine's sign-in cannot be answered (run_gate.go).
	gate runGate
	// recipes shares one listRecipes call among its readers and holds the last answer (run_recipes.go).
	recipes recipeCatalog
	// cancelRetryBase is the refused-cancel ladder's first wait (retryTermination), a field because untracked
	// timers can outlive whoever set a package var. Zero means defaultCancelRetryBase.
	cancelRetryBase time.Duration
	// sweepRetryBase, releaseRetryBase and orphanResumeDelay are the gate's retry gaps and the resume sweep's re-read
	// delay (defaultSweepRetryBase, defaultReleaseRetryBase, defaultOrphanResumeDelay), per runtime so a test's
	// shortened gaps reach its runtime alone.
	sweepRetryBase    time.Duration
	releaseRetryBase  time.Duration
	orphanResumeDelay time.Duration
	// healBaseDelay is the heal ladder's first delay (defaultHealBaseDelay), and unattendedAskBudget the Bot turn
	// floor's wait on one ask (unattendedApprovalBudget). Per runtime as the gaps above.
	healBaseDelay       time.Duration
	unattendedAskBudget time.Duration
	// deleteStopWindow and deleteRetryBase are awaitRemoval's window and first wait (runStopWindow,
	// defaultDeleteRetryBase when zero), per runtime as the gaps above.
	deleteStopWindow time.Duration
	deleteRetryBase  time.Duration
	// revs mints every run read's revision (run_rev.go).
	revs revMint
	// launching counts the launches in flight (Runs.launchAttached), which engineBusy counts as busy.
	launching atomic.Int32
	mu        sync.Mutex
}

// runDiskStore is kiro-cli's run store on disk as the run surface reads and removes it.
type runDiskStore interface {
	RunsOnDisk() ([]kirosession.RunState, error)
	RunCandidates(window time.Duration) (kirosession.RunCandidates, error)
	RemoveFinishedRun(workflowID string, endedBefore kirosession.R, opts kirosession.RemoveOptions) (kirosession.RunRemoval, error)
	TrimRunSteps(workflowID string, endedBefore kirosession.R, opts kirosession.RemoveOptions) (kirosession.RunRemoval, error)
	Clock() (kirosession.R, bool)
	Settle() (kirosession.SettleReport, error)
	FreeRunLog(workflowID string) (bool, error)
	Resolve(workflowID string) kirosession.RunPresence
	FinishedRunSteps() (kirosession.StepInventory, error)
	SessionFolders() (map[string]int, error)
}

var _ runDiskStore = (*kirosession.Reaper)(nil)

// runChatReader is the chat store as the run surface uses it: session chains, the chat owning a run's parent session,
// and the run keep facts.
type runChatReader interface {
	Lookup(ctx context.Context, id marotte.ChatID) (c *marotte.Chat, found bool, err error)
	// SessionOwners is one fresh owner scan, the attribution every run keep fact and the purge teardown share.
	SessionOwners(ctx context.Context) chat.OwnerScan
	HoldOrPend(ctx context.Context, id marotte.ChatID, key string, scope chat.KeepScope) (chat.Claim, error)
	Release(ctx context.Context, id marotte.ChatID, key string, ev chat.Evidence) error
	EndStop(ctx context.Context, claim *chat.Claim)
	HoldUnattributed(workflowID string)
	ClearUnattributed(workflowID string)
	SessionInTeardown(sessionID string) bool
}

// useLog installs the run record.
func (rs *Runs) useLog(l *runLog) {
	l.admit = rs.admitLog
	l.asks = rs.signInAsks
	rs.log = l
}

type runTranslator interface {
	HandleRunStart(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse)
	HandleRunComplete(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse)
	RecordInspect(ctx context.Context, s *workflow.State)
	// RunName is the run's display name the translator has learned, "" when none yet.
	RunName(workflowID string) string
	// ForgetRunSteps drops a run's step-session entries; the gate is the caller's, since `paused` reaches `run_complete` on a live run.
	ForgetRunSteps(ctx context.Context, workflowID string)
	// SessionNotifySignal reads a `_kiro/session/notify` frame naming a run, or false.
	SessionNotifySignal(msg *marotte.RPCResponse) (translate.NotifySignal, bool)
	// HandleWorkflowMessage records the workflow message a `_kiro/session/notify` frame carries.
	HandleWorkflowMessage(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse)
}

// runBroadcaster publishes a run's asks, the only run event marotte originates.
type runBroadcaster interface {
	Broadcast(ctx context.Context, evt marotte.ServerEvent)
}

// runPermClaimer is the decision tracker as the run surface uses it: claim, drop and look up a run's decisions.
// Run-scoped because a step's ask is keyed to the launching chat.
type runPermClaimer interface {
	TakePendingPermOn(origin acpResponder, acpID int64, settledBy marotte.SettledBy) (command.AskReply, bool)
	ClearPendingPermsForRun(ctx context.Context, workflowID string)
	stepAskRefs(chatID marotte.ChatID, workflowID, nodeID, session string) []askRef
	SupersedeAsks(ctx context.Context, chatID marotte.ChatID, refs []askRef)
}

// Runs exposes the run surface to the composition root (orphan sweep).
func (rt *Runtime) Runs() *Runs { return rt.runs }
