package translate

import (
	"context"
	"log/slog"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/turnlog"
)

// turnAccess resolves the accumulator a frame's content folds into and files the
// entries that belong to no open turn.
type turnAccess interface {
	// OwnTurn returns the chat's own open turn without opening one, for a frame
	// that may fold into a turn but must never start one.
	OwnTurn(chatID marotte.ChatID) (*turnlog.Turn, bool)
	// TurnFoldTarget returns the chat's own open turn, opening a wire_turn_start
	// turn under kasTurn (the frame's KAS turn id, "" when it names none) when none
	// is open. Nil when the open was refused (a dead ctx, a write error), and the
	// caller drops the frame. Never called with a step frame: a step's content is
	// the run log's.
	TurnFoldTarget(ctx context.Context, chatID marotte.ChatID, kasTurn string) *turnlog.Turn
	// PromptTurn returns the chat's prompt-class turn awaiting or holding its
	// bracket, the one a turn_bind joins; false when none is open.
	PromptTurn(chatID marotte.ChatID) (*turnlog.Turn, bool)
	// StopCauseAfter is the stop cause recorded for the chat's turns at or after the named turn's
	// open (the newest stop's, a teardown's holding against a later stop of the same turns); none
	// for no such stop or a turn the chat does not hold (a run's step turn).
	StopCauseAfter(chatID marotte.ChatID, turnID string) marotte.TurnStopCause
	// AppendBetweenTurns files a chat's lane-less entry after its newest turn's
	// turn_close, minting a closed event carrier on an empty log. The carrier's
	// turn_open and turn_close, when it minted one, come back for the announcement.
	AppendBetweenTurns(ctx context.Context, chatID marotte.ChatID, e *marotte.Entry) ([]*marotte.Entry, error)
	// NewestTurn is the chat's newest turn no revert took, the one AppendBetweenTurns files after; false for none.
	NewestTurn(ctx context.Context, chatID marotte.ChatID) (string, bool)
	// AppendAfterTurn files a chat's lane-less entry into the named turn after what it holds, and refuses a turn a
	// revert took or the log does not hold.
	AppendAfterTurn(ctx context.Context, chatID marotte.ChatID, turn string, e *marotte.Entry) error
	// AppendLate files a chat's tool_result that no open turn holds, with call for a hook-refused call kiro-cli
	// never announced, in the chat's turn holding the call (chat.EntryLog.AppendLate); it answers what it filed.
	AppendLate(ctx context.Context, chatID marotte.ChatID, late *chat.LateResult) ([]*marotte.Entry, error)
}

// RunStep names the step a run-log turn opens for: NodePath is its workflow.PathKey.
type RunStep struct {
	RunID     string
	NodePath  string
	SessionID string
	// NodeType is KAS's node type off node_start, empty when a step frame opened the turn first.
	NodeType string
	// NodeID is the step's node id, which its asks name it by; empty when the frame's source knew none.
	NodeID string
	// Path is NodePath's segments when the opening frame carried them, since the key is never split back.
	Path []string
}

// RunAppender is the run registry as the content handlers reach it for a step's
// frame: the run's log keys a turn on the node PATH, so every method takes both.
type RunAppender interface {
	// RunNodeStart opens the step's turn on the run's node_start frame, the run
	// turn's opening bracket, recording chatID as the run's host when it is the
	// run's first turn; a path already open is a no-op on the log.
	RunNodeStart(ctx context.Context, step *RunStep, chatID marotte.ChatID)
	// RunNodeComplete closes the turn of the step at path (its workflow.PathKey)
	// with KAS's status mapped onto the outcome, the run turn's closing bracket; a
	// path with no open turn closes nothing.
	RunNodeComplete(ctx context.Context, runID string, path []string, status, reason string)
	// RunFoldTarget returns the run's open turn for the step, opening one when its
	// path has no turn yet and recording chatID as the run's host. False for a
	// path whose turn already closed, where RunAppendAfterClosed files a late entry,
	// and for an open the store refused.
	RunFoldTarget(ctx context.Context, step *RunStep, chatID marotte.ChatID) (*turnlog.Turn, bool)
	// RunOpenTurn returns the step path's open turn without opening one, for a read that
	// must never start a turn.
	RunOpenTurn(runID, nodePath string) (*turnlog.Turn, bool)
	// RunAppendAfterClosed files a non-tool entry after the turn_close of the path's newest
	// closed turn, the run log's between-turns rule, and announces it.
	RunAppendAfterClosed(ctx context.Context, runID, nodePath string, e *marotte.Entry) error
	// RunAppendLate files a step's tool_result that no open turn of the path holds, with call for a hook-refused
	// call kiro-cli never announced, in the path's turn holding the call (chat.EntryLog.AppendLate), and announces
	// what it filed.
	RunAppendLate(ctx context.Context, runID, nodePath string, late *chat.LateResult) error
	// RunMeter folds a step's turn_completion into its open turn's aggregate; false
	// when the path has no open turn, which the caller logs at Debug.
	RunMeter(runID, nodePath string, credits, elapsedMs float64) bool
	// RunStopReason records a step's last turn_end stop reason on its open turn;
	// false when the path has no open turn.
	RunStopReason(runID, nodePath string, raw marotte.StopReason) bool
	// RunStepError records a model error KAS displayed for a step on its open turn; false with none.
	RunStepError(runID, nodePath string, e marotte.EngineError) bool
	// RunTurnStart records a step's turn_start on its open turn; false with none.
	RunTurnStart(runID, nodePath string) bool
	// RunNodePaused ends the step's steering turn at its node_paused: the execution reading the
	// buffer has stopped. The log's turn stays open.
	RunNodePaused(ctx context.Context, runID string, path []string)
	// RunPlanUpdate records a run's queued plan revision, or settles it with KAS's outcome.
	RunPlanUpdate(ctx context.Context, chatID marotte.ChatID, runID string, u marotte.RunPlanUpdate)
	// RunPlanRejection notes a person's rejection of a run's launch plan in the launching chat;
	// kasID is KAS's id for the rejection.
	RunPlanRejection(ctx context.Context, chatID marotte.ChatID, runID, kasID, reason string)
	// RunSteer files a step steer's durable entry in the path's open turn, else after its newest
	// closed one.
	RunSteer(ctx context.Context, runID, nodePath, steerID string, steer *marotte.EntrySteer)
	// RunSteerDelivered files a workflow message's take-up where RunSteer would file a steer, and
	// reports whether it landed.
	RunSteerDelivered(ctx context.Context, runID, nodePath string, d *marotte.EntrySteerDelivered) bool
	// RunSteerCleared files a step's steering clear under clearID where RunSteer would file a steer,
	// and reports whether it landed.
	RunSteerCleared(ctx context.Context, runID, nodePath, clearID string, c *marotte.EntrySteerCleared) bool
	// RunUnsettledWorkflowMessages is the run log's workflow messages nothing has settled
	// (marotte.WorkflowMessageFold.Unsettled), oldest first, every step's.
	RunUnsettledWorkflowMessages(ctx context.Context, runID string) ([]marotte.WorkflowMessage, error)
}

// SubagentAppender is the sub-agent sessions' records and logs as a child's frames reach them: one log per child
// under its parent chat, whose turns the child's own frames bracket.
type SubagentAppender interface {
	// SubagentRecord writes the chat's record of the child, merged over the one held; it runs before anything is
	// filed for the child.
	SubagentRecord(ctx context.Context, chatID marotte.ChatID, child *chat.SubagentChild) error
	// SubagentFoldTarget returns the child's open turn, opening one when none is open; false when the open was refused.
	SubagentFoldTarget(ctx context.Context, chatID marotte.ChatID, session string) (*turnlog.Turn, bool)
	// SubagentOpenTurn returns the child's open turn without opening one.
	SubagentOpenTurn(chatID marotte.ChatID, session string) (*turnlog.Turn, bool)
	// SubagentPrompt opens the child's next turn on p, or holds p for the next turn the child opens while one is open.
	SubagentPrompt(ctx context.Context, chatID marotte.ChatID, session string, p *marotte.EntryPrompt)
	// SubagentAccepted is kiro-cli taking the redirect marotte wrote to the child, under the user message id it
	// assigned: the redirect's words become the prompt of the child's next turn. A no-op when none waits.
	SubagentAccepted(ctx context.Context, chatID marotte.ChatID, session, messageID string)
	// SubagentTurnEnd closes the child's open turn with c; a no-op when none is open.
	SubagentTurnEnd(ctx context.Context, chatID marotte.ChatID, session string, c marotte.TurnConclusion)
	// SubagentAppendLate files a child's tool_result no open turn holds in the child's turn holding the call
	// (chat.EntryLog.AppendLate), and announces it.
	SubagentAppendLate(ctx context.Context, chatID marotte.ChatID, session string, late *chat.LateResult) error
}

// turnBoundary is the wire's own turn bracket, which KAS emits for every
// turn, agent-initiated included.
type turnBoundary interface {
	// WireTurnStart binds the bracket to the pending prompt whose turn id it echoes, or closes a turn
	// whose own end never arrived.
	WireTurnStart(ctx context.Context, chatID marotte.ChatID, frame TurnStartFrame)
	// WireTurnEnd closes the chat's open turn with the wire's own outcome. A no-op when none is open or
	// the open one is a prompt its turn_start has not bound. The wire carries no stop prose, so the failure reason is
	// the outcome's own default.
	WireTurnEnd(ctx context.Context, chatID marotte.ChatID, stop marotte.StopReason)
	// WireTurnActivity carries KAS's own report of whether the chat's session runs a turn
	// (focus_update's activity.turnActive), the backstop for a turn_end that never arrives.
	WireTurnActivity(chatID marotte.ChatID, active bool)
}

// TurnStartFrame is what a live turn_start says about the turn it opens.
type TurnStartFrame struct {
	// KASTurnID is KAS's id for the turn.
	KASTurnID string
	// Tag is the userMessageTag of the prompt the turn runs: the marotte turn id a chat prompt sent,
	// another value for a prompt marotte did not tag, empty for an agent-initiated turn.
	Tag string
}

// lineRecorder records the changed lines a frame's diffs describe.
type lineRecorder interface {
	RecordFromDiffs(chatID marotte.ChatID, diffs []marotte.ToolDiff, turn int, kind string)
}

// sentSteers answers whose words a mid-turn steer this server sent carries, total
// by construction: an unknown id still gets an answer.
type sentSteers interface {
	SteerOrigin(chatID marotte.ChatID, steerID string) marotte.SteerOrigin
	// SteerInFlight answers the steer sent into key's buffer that KAS has not queued or refused yet.
	SteerInFlight(key marotte.ChatID) (steerID string, ok bool)
	// SteerQueued ends steerID's flight at its steering_queued.
	SteerQueued(key marotte.ChatID, steerID string)
}

// steerBuffer is the host's record of KAS's steering buffer and of the user's own steers:
// nothing can read that buffer back. Separate from sentSteers because the lifetimes differ
// (a TTL'd origin vs KAS's buffer).
type steerBuffer interface {
	// SteerWaiting folds steering_queued; true means an agent row the caller broadcasts.
	SteerWaiting(chatID marotte.ChatID, p *marotte.SteerQueuedPayload) (marotte.SteerQueuedPayload, bool)
	// SteerForgotten folds an acknowledgement-evidenced read and answers what was
	// read, with its text, which no frame carries here, and in Replaces the row keys
	// an id that is not a row's own carries.
	SteerForgotten(chatID marotte.ChatID, steerIDs []string) []marotte.SteerQueuedPayload
	// SteerRead folds steering_injected for the one id it names and answers, in Replaces, the row
	// keys that id carries when it is not a row's own (nil otherwise), and the rows' Caller.
	SteerRead(chatID marotte.ChatID, steerID string) marotte.SteerQueuedPayload
	// SteerCleared folds steering_cleared and answers the AGENT rows it named. A
	// user row gets no entry at a clear: the host writes one at the row's own
	// terminal transition, so a row resent after the clear is never noted unread.
	SteerCleared(chatID marotte.ChatID, steerIDs []string) []marotte.SteerQueuedPayload
}

// chatRecords is the chat store's HEADER as this package uses it. Every write
// lands after the frame that caused it, so chat.ErrTombstoned is an expected
// outcome here.
type chatRecords interface {
	// Lookup answers found=false with a nil error only for a missing header; an error is an unread one.
	Lookup(ctx context.Context, id marotte.ChatID) (c *marotte.Chat, found bool, err error)
	// Mutate is the header write primitive (chat.Store.Mutate owns what it announces).
	Mutate(ctx context.Context, id marotte.ChatID, mutate func(c *marotte.Chat, exists bool) bool) (string, error)
	// PromptTexts is every prompt the chat's log holds, in turn order: what KAS
	// derives a session title from, so the focus filter can tell a derivation
	// from an agent's own title.
	PromptTexts(ctx context.Context, id marotte.ChatID) ([]string, error)
	// EmptyCompactions is how many empty-summary compaction entries the chat's log
	// holds, which numbers the next one's id.
	EmptyCompactions(ctx context.Context, id marotte.ChatID) (int, error)
	// UnsettledWorkflowMessages is the chat log's workflow messages nothing has settled
	// (marotte.WorkflowMessageFold.Unsettled), oldest first.
	UnsettledWorkflowMessages(ctx context.Context, id marotte.ChatID) ([]marotte.WorkflowMessage, error)
	// WakeCauses is what the chat's log holds that can have started its open turn on session
	// (chat.Store.WakeCauses).
	WakeCauses(ctx context.Context, id marotte.ChatID, session string) (marotte.WakeCauses, error)
	// AwaitsRunName reports whether the chat's log holds a wake leaving run unnamed that no run_named
	// names (chat.Store.AwaitsRunName).
	AwaitsRunName(ctx context.Context, id marotte.ChatID, run string) (bool, error)
	// DepartedName is the name a chat had when its record was deleted, for a notice
	// its bridge raises before teardown; false for a chat that was not deleted.
	DepartedName(id marotte.ChatID) (string, bool)
}

// Roles is the wiring-time role set: the host names which of its interfaces
// answers each role once, at construction.
type Roles struct {
	// Bus is the event fan-out.
	Bus Broadcaster
	// Chats is the chat store.
	Chats chatRecords
	// Turns is the open turn's accumulator.
	Turns turnAccess
	// Runs is the run registry's appender, for a workflow step's frames.
	Runs RunAppender
	// Subagents is the sub-agent sessions' logs, for a child session's frames.
	Subagents SubagentAppender
	// Bracket is the wire's own turn bracket.
	Bracket turnBoundary
	// Lines is the changed-line tracker.
	Lines lineRecorder
	// Steers answers whose words a steer carries.
	Steers sentSteers
	// SteerBuffer is the projection of KAS's steering buffer a reconnect replays.
	SteerBuffer steerBuffer
	// PendingPerms registers an unanswered decision for reconnect replay.
	PendingPerms pendingPermAdder
	// Push sends a web-push notification.
	Push pusher
	// Sessions resolves a chat's parent ACP session.
	Sessions sessionResolver
	// Terminals reads an agent terminal's rendered output.
	Terminals terminalReader
	// HookTriggers names a live hook operation's trigger.
	HookTriggers hookTriggers
	// Catalog is where a live config_option_update's model list lands.
	Catalog modelCatalog
	// Slash is the slash-menu catalog; SteeringIssues KAS's steering
	// configuration issues. Either may be nil.
	Slash          SlashCatalog
	SteeringIssues SteeringIssues
	MCP            mcpRecorder
	Governance     governanceAccess
	RunOrigin      runOriginAccess
	RunBounds      runBoundsAccess
	// TurnInterrupt ends a turn kiro-cli abandoned without answering.
	TurnInterrupt turnInterruptAccess
	// Metering is the per-turn accounting a turn_completion frame writes.
	Metering turnMetering
	// Compaction hears each compaction_update's start and terminal, and a landed summary.
	Compaction compactionObserver
	// AppViews names the MCP App card an elicitation's tool call id is.
	AppViews appViewCalls
	// LocalSessions adopts a session a chat's create_session created; nil adopts none.
	LocalSessions localSessionAdopter
	// Jobs hears of each change of a chat's running background jobs.
	Jobs jobHolder
	// Reloads gives a chat a fresh session at its next message.
	Reloads sessionReloader
	// WorkDir is the workspace root. Last for fieldalignment.
	WorkDir string
}

// sessionReloader marks a chat whose session cannot answer its next message as it stands.
type sessionReloader interface {
	// ModelWithdrawn hears that the account no longer lists the model the chat runs.
	ModelWithdrawn(chatID marotte.ChatID)
}

// Broadcaster publishes a domain event to every connected client.
type Broadcaster interface {
	Broadcast(ctx context.Context, evt marotte.ServerEvent)
}

// pendingPermAdder registers an unanswered decision for reconnect replay.
type pendingPermAdder interface {
	// PendingPermsAdd records the ask KAS sent as acpID with the bridge it arrived on, which carries
	// its answer and whose end retires it, and returns evt carrying the ask's own id: the request_id
	// a client sees and echoes, since acpID restarts with every engine generation. kasAskID is KAS's
	// askId for the ask, "" when KAS sent none. False means it was answered at once, so there is no
	// card to show.
	PendingPermsAdd(ctx context.Context, acpID int64, kasAskID string, evt marotte.ServerEvent, origin AskOrigin) (marotte.ServerEvent, bool)
	// PendingPermsWithdraw retires the chat's ask KAS filed as askID and stopped waiting on,
	// reporting whether one was open.
	PendingPermsWithdraw(chatID marotte.ChatID, askID string) bool
}

// AskOrigin is the bridge a server-to-client ask arrived on: every answer to it goes back there,
// a declined one included (KAS's sendRequest has no timeout).
type AskOrigin interface {
	Respond(ctx context.Context, requestID int64, result any, err error) error
}

// pusher shows a notification on the page and as a Web Push.
type pusher interface {
	// NoticeTarget names the tab a notification about chatID, or about its run, opens.
	NoticeTarget(ctx context.Context, chatID marotte.ChatID, runID string) notice.Target
	Notify(ctx context.Context, chatID marotte.ChatID, n *marotte.NotificationPayload)
}

// sessionResolver answers a chat's parent ACP session id, or "" when no bridge
// is running, and the chat whose resident session an ACP session id is.
type sessionResolver interface {
	ParentACPSession(chatID marotte.ChatID) string
	ChatForACPSession(sessionID string) (marotte.ChatID, bool)
}

// hookTriggers answers a live hook operation's canonical trigger from its session's hook definitions. It never
// blocks: a hook it cannot name yet is a miss.
type hookTriggers interface {
	HookTrigger(op HookOperation) (trigger string, ok bool)
}

// HookOperation is one live hook execution: the session it ran in, the KAS hook id that defines it, and its
// operation id.
type HookOperation struct {
	SessionID   string
	HookID      string
	OperationID string
}

// modelCatalog is the workspace's model vocabulary, which a live config_option_update updates with every advertised
// model, hidden ones included. SetModels reports whether the picker's list changed.
type modelCatalog interface {
	SetModels(models []marotte.SessionModel) bool
}

// terminalReader returns an agent terminal's rendered output: plain text with
// escapes parsed off, plus the spans styling it. ok reports whether the terminal
// is known, not whether it printed anything — a registered terminal that produced
// no output answers ("", nil, true).
type terminalReader interface {
	Output(terminalID string) (text string, spans []marotte.TextSpan, ok bool)
}

// governanceAccess is the runtime's governance cache: the account profile and the
// administrator rules it composes into the lock map.
type governanceAccess interface {
	// SetGovernance replaces the cached account profile.
	//deadset:ignore DS1102 -- the tests seed the profile through it; production caches it in agent.Settings.applyGovernance
	SetGovernance(ctx context.Context, state marotte.GovernanceStatePayload)
	// PolicyChanged reports a policy notification's errors, so the administrator
	// rules are read again and a fatal administration error fails them closed.
	// reloaded marks a completed reload, whose errors are the whole set.
	PolicyChanged(ctx context.Context, errs []marotte.PolicyErrorItem, reloaded bool)
}

// mcpRecorder keeps each session's MCP view.
type mcpRecorder interface {
	// RecordSessionStatus replaces sessionID's view with its whole frame, whose identity provider block is the
	// engine's one organization sign-in.
	RecordSessionStatus(ctx context.Context, sessionID marotte.SessionID, status MCPSessionStatus)
	// NoteMCPCallDisconnected reports an open call to server, in sessionID of chatID, that KAS failed because the
	// server's transport is gone while KAS still lists it connected.
	NoteMCPCallDisconnected(ctx context.Context, chatID marotte.ChatID, sessionID marotte.SessionID, server string)
}

// appViewCalls answers whether a tool call id names an MCP App card whose view is calling its server's tools: KAS
// passes such a call's appToolCallId as the toolCallId of the elicitations it raises.
type appViewCalls interface {
	// ViewCallFor answers the card for toolCallID in chatID read on session, with the tool its in-flight calls run
	// when they are of one tool.
	ViewCallFor(chatID marotte.ChatID, session, toolCallID string) (*marotte.MCPToolIdentity, ViewCallState)
}

// ViewCallState is what an app card's view is doing when an elicitation names the card.
type ViewCallState int

const (
	// ViewCallNone is no app card: the id is an ordinary tool call's.
	ViewCallNone ViewCallState = iota
	// ViewCallLive is a card with a view call in flight, which owns the ask.
	ViewCallLive
	// ViewCallIdle is a card with no call in flight: the call that asked has ended.
	ViewCallIdle
)

// Translator holds the package's stateful translate logic, one field per role.
type Translator struct {
	bus            Broadcaster
	chats          chatRecords
	turns          turnAccess
	runs           RunAppender
	subagentLogs   SubagentAppender
	bracket        turnBoundary
	lines          lineRecorder
	steers         sentSteers
	steerBuffer    steerBuffer
	pendingPerms   pendingPermAdder
	push           pusher
	sessions       sessionResolver
	terminals      terminalReader
	hookTriggers   hookTriggers
	catalog        modelCatalog
	slash          SlashCatalog
	steeringIssues SteeringIssues
	mcp            mcpRecorder
	governance     governanceAccess
	runOrigin      runOriginAccess
	runBounds      runBoundsAccess
	turnInterrupt  turnInterruptAccess
	metering       turnMetering
	compaction     compactionObserver
	appViews       appViewCalls
	localSessions  localSessionAdopter
	jobHolds       jobHolder
	reloads        sessionReloader
	// steps maps a workflow step's ACP session id to its run and node, fed from the
	// wire (node_start) and from an inspect read.
	steps *stepRegistry
	read  *readSteers
	// steerHooks are the UserPromptSubmit cards held for the steer KAS ran them on.
	steerHooks *steerHooks
	wakes      *wakeLedger
	wakeMem    *wakeMemory
	runNames   *runNames
	slotWaits  *slotWaits
	// internalCalls are the dropped internal calls awaiting their settle (isInternalTool).
	internalCalls   *internalCalls
	jobs            *jobRegistry
	children        *subagentSessions
	summaryFails    *summaryStreaks
	openCompactions *openCompactions
	workDir         string // last for fieldalignment, as in Roles
}

// New constructs a Translator over the roles the host supplies.
func New(r *Roles, opts ...Option) *Translator {
	t := &Translator{
		bus:             r.Bus,
		chats:           r.Chats,
		turns:           r.Turns,
		runs:            r.Runs,
		subagentLogs:    r.Subagents,
		bracket:         r.Bracket,
		lines:           r.Lines,
		steers:          r.Steers,
		steerBuffer:     r.SteerBuffer,
		pendingPerms:    r.PendingPerms,
		push:            r.Push,
		sessions:        r.Sessions,
		terminals:       r.Terminals,
		hookTriggers:    r.HookTriggers,
		catalog:         r.Catalog,
		slash:           r.Slash,
		steeringIssues:  r.SteeringIssues,
		workDir:         r.WorkDir,
		mcp:             r.MCP,
		governance:      r.Governance,
		runOrigin:       r.RunOrigin,
		runBounds:       r.RunBounds,
		turnInterrupt:   r.TurnInterrupt,
		metering:        r.Metering,
		compaction:      r.Compaction,
		appViews:        r.AppViews,
		localSessions:   r.LocalSessions,
		jobHolds:        r.Jobs,
		reloads:         r.Reloads,
		steps:           newStepRegistry(),
		read:            newReadSteers(),
		steerHooks:      &steerHooks{},
		wakes:           newWakeLedger(),
		wakeMem:         newWakeMemory(),
		runNames:        newRunNames(),
		slotWaits:       &slotWaits{},
		internalCalls:   &internalCalls{},
		jobs:            &jobRegistry{},
		children:        &subagentSessions{},
		summaryFails:    &summaryStreaks{},
		openCompactions: &openCompactions{},
	}
	for _, o := range opts {
		o(t)
	}
	return t
}

// Option configures a Translator.
type Option func(*Translator)

// runOriginAccess answers where a run-shaped fact came from. In-memory on the host: a
// run that outlives a restart reports false afterwards.
type runOriginAccess interface {
	// ReadRun asks for one read of a run's state in the background; its reply reaches RecordInspect,
	// and done runs once the read ends, answered or not.
	ReadRun(workflowID string, done func())
	// LeaseChat is the chat a live run's lease names, false with no lease; it reads no engine state.
	LeaseChat(workflowID string) (marotte.ChatID, bool)
	// RunNotice CONSUMES the finished run whose completion notice KAS queued into
	// chatID's steering buffer and whose label the notice's text quotes, answering its
	// id and the instant it finished (Unix ms). False when no recorded run matches, in
	// which case the notice is written without provenance rather than with a guess.
	RunNotice(chatID marotte.ChatID, text string) (workflowID string, producedTs int64, ok bool)
	// ForgetRunNotices drops n of chatID's recorded notices, oldest first, for a clear
	// that names that many notice ids and no text.
	ForgetRunNotices(chatID marotte.ChatID, n int)
}

// runBoundsAccess reports the observable progress that rolls a run's idle window
// forward. Detection belongs here (the step's frames pass through this package) while
// the bound belongs on the host, which owns the bridges and the only stop verb.
type runBoundsAccess interface {
	// RunMadeProgress reports that a run's step did something observable, so its idle window may
	// roll forward. Called per step frame: cheap, idempotent, a no-op for an unbounded run. Keyed
	// on the RUN, because the window is the run's.
	RunMadeProgress(workflowID string)
}

// turnInterruptAccess carries terminal signals that arrive without a response frame: detected
// here, terminated on the host. Advisory; a compaction failure does not prove the turn ended.
type turnInterruptAccess interface {
	// CompactionFailed reports a failure recorded in turnID; the host decides whether that turn is bounded.
	CompactionFailed(chatID marotte.ChatID, turnID, detail string)
}

type jobHolder interface {
	// JobsChanged is told that a chat's running jobs changed (Translator.RunsJob), with no lock held.
	JobsChanged(chatID marotte.ChatID)
}

// localSessionAdopter hosts a session KAS created for a chat, whose frames and asks reach a chat only once one claims
// it.
type localSessionAdopter interface {
	// LocalSessionCreated reports that creator's live create_session call created session with prompt as its task. It
	// returns at once; the adoption runs in the background.
	LocalSessionCreated(ctx context.Context, creator marotte.ChatID, session, prompt string)
}

// compactionObserver hears kiro-cli's compaction lifecycle (compaction_update), which the header's Compacting mark and
// the reader's Compact press read.
type compactionObserver interface {
	// ObserveCompactionCompleted hears kiro-cli's compaction land on chatID, after its entry was written.
	ObserveCompactionCompleted(chatID marotte.ChatID)
	// ObserveCompactionRunning hears compaction id start on chatID; press is the number of the Compact press it is
	// (BeginPressCompaction), 0 for none.
	ObserveCompactionRunning(ctx context.Context, chatID marotte.ChatID, id string, press uint64)
	// ObserveCompactionEnded hears compaction id reach its outcome, after that outcome's entry, row or toast went out;
	// press as above.
	ObserveCompactionEnded(ctx context.Context, chatID marotte.ChatID, id string, outcome CompactionOutcome, press uint64)
}

// turnMetering is the per-turn accounting a turn_completion frame writes, split
// in two because a step's credits belong to the launching chat while the
// conversation turn count and duration are the conversation's.
type turnMetering interface {
	// AccumulateSpend adds a step turn_completion's credit spend to the launching chat.
	AccumulateSpend(ctx context.Context, chatID marotte.ChatID, credits float64)
	// StageConversationTurnSummary accumulates a conversation turn's reported
	// duration, so several frames for one turn sum.
	StageConversationTurnSummary(ctx context.Context, chatID marotte.ChatID, elapsedMs float64)
}

// header reads chatID's header for a read that only labels or annotates: an unread header reads as none, logged
// unless ctx ended.
func (t *Translator) header(ctx context.Context, chatID marotte.ChatID, op string) (*marotte.Chat, bool) {
	c, found, err := t.chats.Lookup(ctx, chatID)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn(op+": chat header unreadable, skipped", "chat_id", chatID, "error", err)
		}
		return nil, false
	}
	return c, found
}
