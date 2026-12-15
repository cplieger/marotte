package agent

import (
	"context"
	"net/http"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
)

// The runtime's dependency contracts, declared at the consumer, each naming only what it invokes.

// ConfiguredNames is ownership; EnabledNames gates the live-control routes.
type mcpNameSets interface {
	EnabledNames(ctx context.Context) map[string]struct{}
	ConfiguredNames(ctx context.Context) map[string]struct{}
}

// kasMCPRenderer is *mcp.Store, called on the chat-open path: RenderKASConfig gives up when ctx ends, and
// RenderedWaitForReady must not block.
type kasMCPRenderer interface {
	RenderKASConfig(ctx context.Context) error
	RenderedWaitForReady() (waitForReady, known bool)
}

// RouteRegistrar mounts its own routes under a sub-tree of /api/*.
type RouteRegistrar interface {
	RegisterRoutes(mux *http.ServeMux)
}

// Delete is absent: only cmdDeleteChat may remove a chat.
type bridgeChatRecords interface {
	// HeldSubmission is what the chat's log holds of row's id (chat.Held), read under the chat's lifecycle lock.
	HeldSubmission(ctx context.Context, chatID marotte.ChatID, row *marotte.QueuedPrompt) (chat.Held, error)
	// Lookup answers found=false with a nil error only for a missing record; an error is an unread one.
	Lookup(ctx context.Context, id marotte.ChatID) (c *marotte.Chat, found bool, err error)
	// ChatGone is the chat-gone read (the digest's, and a failed generation's): true only for a
	// proven absence, an error for an unknown one.
	ChatGone(ctx context.Context, id marotte.ChatID) (bool, error)
	// PublishIfPresent publishes a ready generation under the chat's lock once its record loads, so
	// no delete lands between the verdict and the publication.
	PublishIfPresent(ctx context.Context, id marotte.ChatID, publish func()) chat.Presence
	// Mutate is the header write primitive (chat.Store.Mutate owns what it announces).
	Mutate(ctx context.Context, id marotte.ChatID, mutate func(c *marotte.Chat, exists bool) bool) (string, error)
	// All answers every entry of the chat's log in file order.
	All(ctx context.Context, chatID marotte.ChatID) ([]marotte.Entry, error)
	// ResentKeys are the steer keys the surviving turns' prompts resent, read from the log's index.
	ResentKeys(ctx context.Context, chatID marotte.ChatID) (map[string]bool, error)
	// HoldsTurnsOf reports whether a surviving turn was sent on session, read from the log's index.
	HoldsTurnsOf(ctx context.Context, chatID marotte.ChatID, session string) (bool, error)
	// OpenTurn appends a turn_open and answers it; init writes a missing header, nil refuses.
	OpenTurn(ctx context.Context, chatID marotte.ChatID, spec *chat.TurnSpec, init func(c *marotte.Chat)) (*marotte.Entry, error)
	// Sink is the chat's log as the accumulator's sink.
	Sink(chatID marotte.ChatID) chat.EntrySink
	// AppendBetweenTurns files a lane-less entry after the newest turn's close.
	AppendBetweenTurns(ctx context.Context, chatID marotte.ChatID, e *marotte.Entry) ([]*marotte.Entry, error)
	// NewestTurn is the chat log's newest surviving turn; held is false for a log with none.
	NewestTurn(ctx context.Context, chatID marotte.ChatID) (turn string, held bool, err error)
	// AppendAfterTurn files a lane-less entry into the named surviving turn, after what it holds.
	AppendAfterTurn(ctx context.Context, chatID marotte.ChatID, turn string, e *marotte.Entry) error
	// AppendLate files a late tool_result in the turn holding its call.
	AppendLate(ctx context.Context, chatID marotte.ChatID, late *chat.LateResult) ([]*marotte.Entry, error)
	// WriteCounters rewrites the header's turn_count and last_turn_outcome, outside every registry lock.
	WriteCounters(ctx context.Context, chatID marotte.ChatID) error
}

type chatRecords interface {
	bridgeChatRecords
	turnRecords

	List(ctx context.Context) ([]marotte.ChatHeader, error)
	// SubagentEntries is a child's log under its chat, read under the chat's record lock.
	SubagentEntries(ctx context.Context, chatID marotte.ChatID, session string) ([]marotte.Entry, error)
	subagentStore
	// SessionOwners is the membership coordinator's fresh chain read, passed on
	// as command.sessionClaims.
	SessionOwners(ctx context.Context) chat.OwnerScan
	// Dir is the store's directory, which holds one directory per chat.
	Dir() string
	// Hold, Rollback, Release, SwapTabForStop and ReconcileKeep are the keep-fact writes command.membershipChats
	// passes on.
	Hold(ctx context.Context, id marotte.ChatID, key string, scope chat.KeepScope) (chat.Claim, error)
	Rollback(ctx context.Context, claim *chat.Claim) error
	Release(ctx context.Context, id marotte.ChatID, key string, ev chat.Evidence) error
	SwapTabForStop(ctx context.Context, id marotte.ChatID) (chat.Claim, bool)
	SessionInTeardown(sessionID string) bool
	ReconcileKeep(ctx context.Context, id marotte.ChatID, fn func(r *chat.KeepRecord)) error
	// HoldOrPend, EndStop and the unattributed marks are the run keep-fact writes (runChatReader).
	HoldOrPend(ctx context.Context, id marotte.ChatID, key string, scope chat.KeepScope) (chat.Claim, error)
	EndStop(ctx context.Context, claim *chat.Claim)
	HoldUnattributed(workflowID string)
	ClearUnattributed(workflowID string)
	// SetDraft and SetAttachments are passed on to the command dispatcher.
	SetDraft(ctx context.Context, id marotte.ChatID, text string) (*marotte.ComposerState, error)
	SuggestDraft(ctx context.Context, id marotte.ChatID, text, source string) (*marotte.ComposerState, bool, error)
	SetAttachments(ctx context.Context, id marotte.ChatID, paths []string) (*marotte.ComposerState, error)
	// DeleteIf and DeleteDoomed are the membership coordinator's conditional deletes: a guarded user delete, and a
	// close's doomed record.
	DeleteIf(ctx context.Context, id marotte.ChatID, record marotte.RecordID, doomed func(*marotte.Chat) bool) (sessionChain []string, deleted bool, err error)
	DeleteDoomed(ctx context.Context, sample chat.DoomedSample, doomed func(*marotte.Chat) bool) (chat.DoomedOutcome, []string, error)
	InTeardown(id marotte.ChatID) bool
	EndTeardown(id marotte.ChatID, chain []string)
	// Revert and the other log reads are command.chatStore's and translate.chatRecords'.
	Revert(ctx context.Context, chatID marotte.ChatID, turn, kasMessageID string) (record *marotte.Entry, minted []*marotte.Entry, err error)
	PromptTarget(ctx context.Context, chatID marotte.ChatID, promptID string) (marotte.PromptTarget, bool, error)
	PromptReceipt(ctx context.Context, chatID marotte.ChatID, promptID string) (marotte.PromptReceipt, error)
	PromptAttachmentPaths(ctx context.Context, chatID marotte.ChatID, watermark string) ([]string, error)
	PromptTexts(ctx context.Context, id marotte.ChatID) ([]string, error)
	EmptyCompactions(ctx context.Context, id marotte.ChatID) (int, error)
	UnsettledWorkflowMessages(ctx context.Context, id marotte.ChatID) ([]marotte.WorkflowMessage, error)
	WakeCauses(ctx context.Context, id marotte.ChatID, session string) (marotte.WakeCauses, error)
	AwaitsRunName(ctx context.Context, id marotte.ChatID, run string) (bool, error)
	DepartedName(id marotte.ChatID) (string, bool)
	TurnCount(ctx context.Context, chatID marotte.ChatID) (uint64, bool, error)
	ReadBound(ctx context.Context, chatID marotte.ChatID) (uint64, error)
	TurnPage(ctx context.Context, chatID marotte.ChatID, turn string, from uint64) (*chat.TurnPage, error)
	// TurnSeq is a turn's newest sealed seq: the digest's live_turn version.
	TurnSeq(ctx context.Context, chatID marotte.ChatID, turn string) (uint64, bool, error)
	// NewestRevert is the provenance a resume's projection snapshots at open.
	NewestRevert(ctx context.Context, chatID marotte.ChatID) (string, bool)
	// Reconcile is the resume merge's locked swap over the chat's log and header.
	Reconcile(ctx context.Context, chatID marotte.ChatID, swap func(l *chat.EntryLog, h chat.EntryHeader) (bool, error)) (version string, changed bool, err error)
}

type pushNotifier interface {
	HasSubscribers() bool
	// Raise records n about chatID at its tab's read position and returns the push fan-out, run outside every lock.
	Raise(ctx context.Context, chatID marotte.ChatID, n *marotte.NotificationPayload, position uint64) func(context.Context)
	// Settled ends every notice about subject announcing ask (NotificationPayload.Ask).
	Settled(subject marotte.PushSubject, ask string)
}

// pushService is the runtime's view of push: the notice ledger plus the preference and lifecycle calls it owns.
type pushService interface {
	pushNotifier

	// SetFrames sets the publisher of the page's notification frame.
	SetFrames(publish func(marotte.ChatID, marotte.NotificationPayload))
	// View records a page's view report under its profile's tag.
	View(tag string, v marotte.PageView)
	// Shown and Declined are a page's report about the notice id.
	Shown(tag, id string)
	Declined(tag, id string)
	// Seen ends the notices about a tab at a read position up to marker; TabClosed forgets the tab.
	Seen(kind marotte.TabKind, ref string, marker uint64)
	TabClosed(kind marotte.TabKind, ref string)

	// SetPreferences sets each toggle prefs names; a kind it omits keeps its toggle.
	SetPreferences(prefs map[marotte.PushKind]bool)
	// Preferences returns the per-kind notification toggles in force.
	Preferences() map[marotte.PushKind]bool
	// Close cancels in-flight pushes so shutdown does not block on their timeout.
	Close()
}

// One ACP-session contract at several widths; *bridge.Session satisfies the widest.

type acpSession interface {
	SessionID() marotte.SessionID
}

// Returns ctx.Err() if ctx is cancelled before the response arrives.
type acpCaller interface {
	Call(ctx context.Context, method string, params any) (*marotte.RPCResponse, error)
}

// acpResponder answers an inbound request from kiro-cli; unanswered, it wedges the turn.
type acpResponder interface {
	Respond(ctx context.Context, id int64, result any, err error) error
}

// generationOrigin is an origin that knows its engine generation: every engineHandle and engineSession.
type generationOrigin interface {
	// Generation is the engine generation the answer reaches.
	Generation() uint64
}

// acpSessionCaller is one call on a session, used outside the session mutex.
type acpSessionCaller interface {
	acpCaller
	acpSession

	// CallAt is Call plus the lane position the response arrived at. It refuses session/prompt.
	CallAt(ctx context.Context, method string, params any) (*marotte.RPCResponse, uint64, error)
	// PromptAt writes the session/prompt, running commit under the engine's write lock first (bridge.Session.PromptAt).
	PromptAt(ctx context.Context, params any, commit func() error) (*marotte.RPCResponse, uint64, error)
}

// No mutators.
type acpSessionFacts interface {
	acpSession
	generationOrigin

	ModelID() marotte.ModelID
	// CurrentMode returns the active mode id, empty when the agent has none.
	CurrentMode() string
	// SessionTitle returns KAS's own title; creation always yields "New Session".
	SessionTitle() string
	// SessionTitleSetByUser reports KAS's titleSetByUser latch on the session.
	SessionTitleSetByUser() bool
	// Modes returns the session modes the agent supports; empty if it has none.
	Modes() []marotte.SessionMode
	// Catalog returns every advertised model unfiltered, for ApplyServedModels.
	Catalog() []marotte.SessionModel
	// PolicyErrors returns the rules KAS reported skipping when the session opened.
	PolicyErrors() []marotte.PolicyErrorItem
}

// engineSession is one session on the agent engine (*bridge.Session). It has no way to stop the engine. Safe for
// concurrent use.
type engineSession interface {
	acpSessionFacts
	acpSessionCaller
	acpResponder

	// NotifCh yields the frames routed to this session, each with its lane position, and closes when the session
	// closes or the engine ends.
	NotifCh() <-chan marotte.Notification
	// Notify sends a JSON-RPC notification (no response expected).
	Notify(ctx context.Context, method string, params any) error
	// CallLate is Call, handing the answer to late once ctx ended after the write (bridge.Session.CallLate).
	CallLate(
		ctx context.Context, method string, params any, late func(*marotte.RPCResponse, error),
	) (*marotte.RPCResponse, error)
	// SetModel swaps the model in session via session/set_config_option ("model").
	SetModel(ctx context.Context, modelID string) error
	// EnsureEffort sets the session's effort level (set_config_option "effortLevel"), skipping
	// the call when the last reported level matches; SetModel clears that cache.
	EnsureEffort(ctx context.Context, level string) error
	// ObserveEffort records a level the session reported on `config_option_update`.
	ObserveEffort(level string)
	// EnsureThinking sets thinking "on" or "off", sending only when the session reported otherwise.
	EnsureThinking(ctx context.Context, choice string) error
	// ObserveThinking records a thinking value the session reported.
	ObserveThinking(value string)
	// EnsureMessaging sets the sessionToolsMessaging switch, sending only where the session offers it and reported
	// the other value. KAS refuses it while a turn runs.
	EnsureMessaging(ctx context.Context, on bool) error
	// ObserveMessaging records a sessionToolsMessaging value the session reported.
	ObserveMessaging(value string)
	// HealConfigOption records the value a config_option_update offered for an asserted option and asserts the
	// session door's own value when it differs, sending nothing more for that option once the session refused one.
	HealConfigOption(ctx context.Context, id, reported string) error
	// SessionLoadSeq returns the lane position of the `session/load` response; zero on session/new, and also legal,
	// so pair it with the load returning.
	SessionLoadSeq() uint64
	// SupervisedApplied reports whether the session accepted `autopilot: off`; the request itself is on the chat record.
	SupervisedApplied() bool
	// Close sends session/close: KAS quiesces and disposes the session in memory and keeps its persisted state. ctx
	// bounds only the caller's wait. A refused close returns its error with the session still open.
	Close(ctx context.Context) error
	// Release lets go of the session at once: its lane closes, so its forward drains and exits, and the bridge owns
	// its close from then (bridge.Session.Release).
	Release()
	// Released reports whether the session was released, by Release or by a Close its holder stopped waiting for.
	Released() bool
	// Open reports whether calls may use the session: its door succeeded, no close is under way, its engine lives.
	Open() bool
	// AwaitAbandonedPrompt waits for the answer to the last session/prompt abandoned after its write and returns its
	// lane position; false at once when none is outstanding, or when ctx ends or the session closes first.
	AwaitAbandonedPrompt(ctx context.Context) (uint64, bool)
}
