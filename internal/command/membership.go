package command

// The membership coordinator: every operation on the open tabs and on the chats they show, one at a time. What such an
// operation changes, a chat's record and its tab, is one save of one database, so it lands whole or not at all. Lock
// order is Membership.mu -> tabs.Store -> chat record locks -> the save. Every tab mutation comes through here, pin
// and reorder included, because tabs.Store emits no events of its own and this lock keeps the frames in version order.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/tabs"
)

// reasonTabsFull is the machine reason errTabsFull's 409 carries, so a client tells the tab limit from the other
// 409s an open can meet (a run being purged, the idempotency layer's request already in progress).
const reasonTabsFull = "tabs_full"

// IsTabsFull reports whether err is a create or open refused because MaxOpenTabs tabs are open.
func IsTabsFull(err error) bool { return errors.Is(err, errTabsFull) }

// The coordinator's own refusals.
var (
	errTabsFull = errors.New("too many tabs are open. Close a tab first")
	// errTabsUnavailable is the 503 for a build with no tab store wired; every
	// HTTP door adds the status.
	errTabsUnavailable = errors.New("the tab store is unavailable")
	// errOpenChatUnknown is the 404 for an open_tab, or a fresh create, naming a chat
	// that is gone — the delete-ordering gate's refusal.
	errOpenChatUnknown = errors.New("that chat no longer exists")
	// errChatUnread is the 503 for that gate when the record exists but could
	// not be read: the 404 would tell the client the chat is gone.
	errChatUnread = errors.New("could not read that conversation. Try again")
	// errChatPurging is the 409 for a tab of a chat whose retention teardown still runs.
	errChatPurging = errors.New("this chat is being deleted")
	// errSessionClaimed is the 409 for a resume of a session another chat's chain holds.
	errSessionClaimed = errors.New("this session already belongs to a chat")
	// errRunPurging is the 409 for an open_tab naming a run the retention purge or its launcher's teardown is deleting.
	errRunPurging = errors.New("that workflow run is being deleted")
	// errRunLauncherUnread is the 503 for a new run tab whose launching chat
	// could not be read: open_tab never re-parents an open tab, so guessing top level would stick.
	errRunLauncherUnread = errors.New("could not tell which chat launched that workflow run. Try again")
	// errRunUnknown is the 503 for a new run tab of a run no source names, so its launcher is unknown.
	errRunUnknown = errors.New("this run could not be found, so the chat that launched it is unknown")
	// errSessionParentsRun is the 409 for a resume of a session that launched a live or shown run.
	errSessionParentsRun = errors.New("this session launched a run that is still live or open; open that run's chat instead")
	// errCloseRaced is the 409 for a close that would have deleted a chat which changed under it: a Bot was started, or
	// another record came to the id.
	errCloseRaced = errors.New("this chat changed while it was being closed; close it again")
	// errSuppliedParentClosed is OpenTab's retry signal, never answered: the
	// caller's parent tab closed before mu, so the run owner is asked after all.
	errSuppliedParentClosed = errors.New("the supplied parent tab is not open")
	// errTabUnknown is the 404 for a pin or a reparent naming an id the set does
	// not hold.
	errTabUnknown = errors.New("that tab is not open")
	// errRunsUnavailable is the 503 for a run tab's ack with no run surface wired.
	errRunsUnavailable = errors.New("the workflow runs are unavailable")
	// errParentNotChat is the 409 for a reparent whose parent is not an open chat
	// tab: only a chat can hold sub-tabs.
	errParentNotChat = errors.New("the parent must be an open chat tab")
)

// TabSet is the open-tab set as this package uses it, declared at the consumer since internal/tabs exports no interface
// of its own. commit is the save a change belongs to (Membership.with), nil for the tabs alone. List is here beyond the
// mutations because the capacity reservation needs the count and every event needs the expanded order, which no
// mutation returns; Subtree is what a Close of an id will remove. Recent is read before and after each mutation,
// because no mutation reports whether the list changed.
type TabSet interface {
	Open(ctx context.Context, spec marotte.OpenTab, commit tabs.Commit) (subject marotte.TabSubject, created bool, version uint64, err error)
	Close(ctx context.Context, id string, unlisted []string, facts map[string]tabs.RecentFacts, commit tabs.Commit) ([]marotte.TabSubject, uint64, error)
	Forget(ctx context.Context, ref string, commit tabs.Commit) (uint64, error)
	ExpireRecent(ctx context.Context) (uint64, error)
	SetRecentWindow(ctx context.Context, window time.Duration) (uint64, error)
	RecentExpiry() (time.Time, bool)
	Recent() []marotte.RecentClose
	Reorder(ctx context.Context, ids []string) (uint64, error)
	SetPinned(ctx context.Context, id string, pinned bool, order []string) (uint64, error)
	SetSeen(ctx context.Context, id string, seen uint64) (uint64, error)
	Reparent(ctx context.Context, id, parent string) (uint64, error)
	Retarget(ctx context.Context, id, ref string) (uint64, error)
	List() ([]marotte.TabSubject, uint64)
	Subtree(id string) []marotte.TabSubject
	// Err is why the tabs could not be read at the start, nil when they were.
	Err() error
}

// membershipChats is the chat store as the coordinator uses it: the handlers' chatStore plus the save of several chats
// together with their tabs (chat.Store.Save).
type membershipChats interface {
	chatStore
	Save(ctx context.Context, edits []chat.Edit, also func(ctx context.Context, c *store.Change) error) ([]chat.Edited, error)
	// SessionInTeardown names a session of a deleted chat whose teardown still runs; EndTeardown ends that fence.
	SessionInTeardown(sessionID string) bool
	EndTeardown(id marotte.ChatID, chain []string)
}

var _ membershipChats = (*chat.Store)(nil)

// runOwner is the run surface as the coordinator uses it: who owns a run, which runs a
// session parents, and a run's read bound. Declared here, at the consumer;
// *agent.Runs satisfies it.
type runOwner interface {
	// RunOwner may read the run from the engine: never call it under mu. An error means
	// the owner could not be read.
	RunOwner(ctx context.Context, workflowID string) (RunOwner, error)
	// RunsParentedBy answers the runs whose parent is sessionID: live is every leased or
	// non-terminal one, all adds the terminal ones. An error means some source could not be read.
	RunsParentedBy(ctx context.Context, sessionID string) (live, all []string, err error)
	// RunReadBound is the run's read position now, the clamp for an ack_tab.
	RunReadBound(ctx context.Context, workflowID string) (uint64, error)
}

// runVerdict is what RunOwner could establish about a run.
type runVerdict int

const (
	// RunOwned names the chat.
	RunOwned runVerdict = iota + 1
	// RunNoChat is a run the engine answered for whose parent session no chat owns.
	RunNoChat
	// RunUnknown is a run no lease or inspect reply names, so its launcher is
	// unknown. Never read as RunNoChat.
	RunUnknown
)

// RunOwner is the one attribution answer for a run: the chat that started it, whose session chain holds Session, the
// run's launching session.
type RunOwner struct {
	Chat    marotte.ChatID
	Session string
	Verdict runVerdict
}

// chatCloser is the tab-close teardown for a chat tab: cancel the turn, stop the chat's runs with stopRuns (a person's
// close), tear the bridge down, keep the record. Bound in RegisterDefaults.
type chatCloser func(ctx context.Context, chatID marotte.ChatID, stopRuns bool)

// chatDeleter is the delete grade of the same teardown, for a chat the close deleted;
// its session chain travels in.
type chatDeleter func(ctx context.Context, chatID marotte.ChatID, sessionChain []string, cause RunStopCause)

// A nil read means retention on — the fail-toward-keeping direction.
type retentionRead func(ctx context.Context) bool

// closeTeardownBudget bounds one teardown job, counted from its start; the session's own close outlives it
// (bridge.Session.Release).
const closeTeardownBudget = time.Minute

// retentionTeardownWait bounds DeleteByAge's wait for the deleted chat's teardown, so one stuck chat costs a purge
// pass this much and no more. A var for tests.
var retentionTeardownWait = closeTeardownBudget

// Membership owns every operation that spans the chat store and the tab set.
//
// Safe for concurrent use; the zero value is not usable, construct with
// newMembership. A nil TabSet means no tab store was wired: the chat half
// of every operation still runs and the tab half reports
// errTabsUnavailable.
type Membership struct {
	chats      membershipChats
	tabs       TabSet
	bus        broadcaster
	teardown   chatTeardown
	closeChat  chatCloser
	deleteChat chatDeleter
	retention  retentionRead
	// teardowns runs every committed close's teardown after the commit answered (teardownRunner).
	teardowns teardownQueue
	// impact reads what a close stops, for the check of a confirmation; nil leaves every close unchecked.
	impact closeImpactReader
	// notices hears each ack's stored marker and each tab no open tab shows any more; nil hears nothing.
	notices noticeLedger
	// runs answers a run's owners and a session's runs. Nil refuses every new run tab
	// and every create that claims a session, since neither can then be checked.
	runs runOwner
	// retentionWake asks the purge scheduler for a pass now; nil leaves its timer.
	retentionWake func()
	// rules is the rule engine's index (SetRuleIndex); nil tells nobody.
	rules RuleIndex
	// supervisedDefault reads the workspace-wide Supervised default a fresh
	// record is seeded from. Nil reads as false — see supervisedDefaultValue.
	supervisedDefault func(context.Context) bool
	// newModel is the model a create naming none opens on.
	newModel defaultModel
	// ops is the create ledger, op_id -> chat id, so a retry resolves to the chat
	// its first attempt made. Here rather than in the handlers because resolving
	// an op and reserving a tab slot must happen in the same critical section.
	ops *createLedger
	// sessions is the fresh session-chain read a session bind decides on.
	sessions sessionClaims
	// purgingRuns holds the runs AdmitRunPurge admitted and whose removal has not
	// returned; OpenTab refuses them. Guarded by mu.
	purgingRuns map[string]struct{}
	// recentWake tells RunRecentExpiry the list or the window changed, so it re-reads the oldest expiry. Coalescing, buffer 1.
	recentWake chan struct{}
	// historyWindow reads the History window setting; nil keeps the window the tab store was opened with.
	historyWindow func(context.Context) time.Duration
	// windowStale tells RunRecentExpiry to apply historyWindow before it next sleeps.
	windowStale atomic.Bool
	// mu is THE operation lock, held across the reservation, the mint, the save and the event.
	mu sync.Mutex
}

// membershipDeps is Membership's constructor argument; each optional field's comment says what its nil does.
type membershipDeps struct {
	Chats membershipChats
	// Tabs nil answers every tab mutation 503 and opens chats with no tab.
	Tabs      TabSet
	Bus       broadcaster
	Teardown  chatTeardown
	CloseChat chatCloser
	// DeleteChat or Retention nil makes a tab close only close: no chat is deleted with it.
	DeleteChat chatDeleter
	Retention  retentionRead
	// SupervisedDefault answers the workspace-wide Supervised default a new record is seeded from.
	// A function so the coordinator keeps no filesystem knowledge and cannot disagree with the
	// prompt path's reader; nil is false.
	SupervisedDefault func(context.Context) bool
	// DefaultModel is the model a create naming none opens on; nil opens it on KAS's own default.
	DefaultModel defaultModel
	// Runs nil refuses every new run tab and every create that claims a session's runs (503).
	Runs runOwner
	// Sessions answers the run purge's claim check. Nil spares every run with a
	// parent session (the fail-toward-keeping direction).
	Sessions sessionClaims
	// Lifecycle is the runtime lifetime the teardown runner runs on; nil runs each job after the commit's unlock.
	Lifecycle lifecycleAccess
	// Teardowns replaces the runner, for a test that records where each job is enqueued.
	Teardowns teardownQueue
	// Impact reads what a close stops; nil leaves every close unchecked.
	Impact closeImpactReader
	// Notices nil tells no ledger about acks and closes.
	Notices noticeLedger
	// HistoryWindow reads the History window RunRecentExpiry applies; nil keeps the tab store's own.
	HistoryWindow func(context.Context) time.Duration
}

// newMembership builds the coordinator.
func newMembership(deps *membershipDeps) *Membership {
	m := &Membership{
		chats:             deps.Chats,
		tabs:              deps.Tabs,
		bus:               deps.Bus,
		teardown:          deps.Teardown,
		closeChat:         deps.CloseChat,
		deleteChat:        deps.DeleteChat,
		retention:         deps.Retention,
		runs:              deps.Runs,
		sessions:          deps.Sessions,
		supervisedDefault: deps.SupervisedDefault,
		newModel:          deps.DefaultModel,
		ops:               newCreateLedger(),
		purgingRuns:       map[string]struct{}{},
		recentWake:        make(chan struct{}, 1),
		teardowns:         deps.Teardowns,
		impact:            deps.Impact,
		notices:           deps.Notices,
		historyWindow:     deps.HistoryWindow,
	}
	m.windowStale.Store(m.historyWindow != nil)
	if m.teardowns == nil {
		m.teardowns = newTeardownRunner(deps.Lifecycle, m.runJob)
	}
	return m
}

// runJob runs one teardown grade. It never runs under mu.
func (m *Membership) runJob(ctx context.Context, job *teardownJob) {
	switch job.grade {
	case gradeClose:
		if m.closeChat != nil {
			m.closeChat(ctx, job.chatID, job.stopRuns)
		}
	case gradeCloseDelete:
		m.deleteChat(ctx, job.chatID, job.chain, job.cause)
	case gradeDelete, gradeRetention:
		m.teardown.DeleteChatStateByChain(ctx, job.chatID, job.chain, job.cause)
	}
	if job.grade != gradeClose {
		// Last, after the sessions went: the id stays fenced until nothing of the old record is left.
		m.chats.EndTeardown(job.chatID, job.chain)
	}
}

// enqueueAll hands each job to the runner. Caller holds mu, in the section of the commit the jobs tear down; it
// runs the returned funcs, in order, after unlocking.
func (m *Membership) enqueueAll(jobs []teardownJob) []func() {
	var after []func()
	for i := range jobs {
		if _, run := m.teardowns.enqueue(&jobs[i]); run != nil {
			after = append(after, run)
		}
	}
	return after
}

func runAll(fns []func()) {
	for _, fn := range fns {
		fn()
	}
}

// supervisedDefaultValue answers the Supervised default for a fresh record; an unwired reader is
// false rather than a panic.
func (m *Membership) supervisedDefaultValue(ctx context.Context) bool {
	if m.supervisedDefault == nil {
		return false
	}
	return m.supervisedDefault(ctx)
}

// ChatCreate is one create-and-open request: what to write on the new
// record, and where its tab goes.
type ChatCreate struct {
	// Init fills the new record's fields, called inside chat.Store.Mutate under
	// that chat's record lock; it must not reach either store.
	Init func(c *marotte.Chat)
	// OpID correlates every attempt of one create gesture, so a repeat resolves
	// to the chat the first attempt made instead of minting a second one.
	OpID string
	// ChatID is the id the envelope supplied, or empty to mint one. A supplied id
	// bypasses the ledger: Mutate's exists branch is already idempotent for it.
	ChatID marotte.ChatID
	// RequireChat is a fresh create's precondition, checked under the operation lock
	// so a delete cannot land between the check and the mint.
	RequireChat marotte.ChatID
	// ClaimSession is the session the new record binds when the client named it: the create is refused when
	// another chat's chain already holds it, so no session sits on two chains.
	ClaimSession string
	// ParentChat names the chat whose tab the new tab hangs under, empty for a
	// top-level tab. A chat id rather than a tab id, so it resolves inside the
	// operation lock; outside it, a parent tab closing would leave Parent naming
	// nothing.
	ParentChat marotte.ChatID
	// Bot says Init makes a Bot, whose tab stands in its own section at the top level.
	Bot bool
	// NoTab writes the record and claims the session without reserving or opening a tab: the record a tabless chat
	// keeps, so a session already running has a chat when every tab slot is taken.
	NoTab bool
}

// ChatOpened is what a create answers with.
type ChatOpened struct {
	// Chat is the record as it was saved, or on a replay as it is there already.
	Chat *marotte.Chat
	// Subject is the tab. Zero-valued only when no tab store is wired.
	Subject marotte.TabSubject
	Version uint64
	// Replay reports that this op_id had already created its chat.
	Replay bool
}

// TabOpened is what an open answers with.
type TabOpened struct {
	Subject marotte.TabSubject
	Version uint64
	// Created is false for an already-open (Kind, Ref), which mutates nothing and
	// emits no event, so a caller waiting on that event would wait forever.
	Created bool
}

// CreateChatAndOpen writes a chat record and opens its tab in one save. Returns errOpenChatUnknown (404) when a required
// chat is absent, errChatUnread (503) when it, the session owners or the session's runs could not be read,
// errSessionClaimed (409) when another chat holds it, errSessionParentsRun (409) when it launched a live or shown run,
// and errTabsFull (409) at MaxOpenTabs unless NoTab. A replay, or an id that is there already, writes no record and opens
// the chat's tab.
func (m *Membership) CreateChatAndOpen(ctx context.Context, req *ChatCreate) (ChatOpened, error) {
	// Hoisted above every lock because the read is file I/O; resolved unconditionally (it is
	// cached) so no conditional resolve has to run inside the lock.
	supervisedDefault := m.supervisedDefaultValue(ctx)
	// Before mu: the answer is an engine read.
	runs := m.sessionRuns(ctx, req.ClaimSession)

	m.mu.Lock()
	defer m.mu.Unlock()

	prior, replay := m.priorChat(req)
	if req.RequireChat != "" && !replay {
		if err := m.requireRecord(ctx, req.RequireChat); err != nil {
			return ChatOpened{}, err
		}
	}

	// Reserve before anything mints. peek rather than resolve: a repeat whose tab
	// is already open needs no slot, and refusing it would strand the chat.
	if err := m.reserveChatSlot(req, prior); err != nil {
		return ChatOpened{}, err
	}

	chatID := prior
	if chatID == "" {
		chatID, _ = m.ops.resolve(req.OpID, marotte.NewChatID)
	}
	if err := m.refuseClaim(ctx, req.ClaimSession, chatID, &runs); err != nil {
		return ChatOpened{}, err
	}
	opened, c, err := m.createAndOpen(ctx, req, chatID, supervisedDefault)
	if err != nil {
		return ChatOpened{}, err
	}
	return ChatOpened{Chat: c, Subject: opened.Subject, Version: opened.Version, Replay: replay}, nil
}

// createAndOpen is CreateChatAndOpen's save. With no tab registry, or for a NoTab create, it opens nothing and answers
// the zero TabOpened. c is the chat's record as it was saved, or as it is there already. Caller holds mu.
func (m *Membership) createAndOpen(ctx context.Context, req *ChatCreate, chatID marotte.ChatID, supervised bool) (opened TabOpened, c *marotte.Chat, err error) {
	c, found, err := m.chats.Lookup(ctx, chatID)
	if err != nil {
		return TabOpened{}, nil, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	tabless := m.tabs == nil || req.NoTab
	// Owns is STATED rather than defaulted, because its zero value is a legal value: a chat tab owns the chat it
	// shows, so the client counts it and runs its local teardown on close.
	spec := marotte.OpenTab{Kind: marotte.TabKindChat, Ref: string(chatID), Bot: req.Bot, Owns: true}
	if !tabless && !req.Bot {
		spec.Parent = m.tabForChat(req.ParentChat)
	}
	if found {
		if !tabless {
			opened, err = m.openChatTab(ctx, spec, req.OpID)
		}
		return opened, c, err
	}
	create := chat.Edit{Chat: chatID, Mutate: func(made *marotte.Chat, exists bool) bool {
		c = made
		if exists {
			return false
		}
		// BEFORE Init, so Init stays the per-command override channel: a fork
		// inherits its parent's posture on top of this.
		c.SupervisedMode = supervised
		req.Init(c)
		return true
	}}
	if tabless {
		_, err = m.chats.Save(ctx, []chat.Edit{create}, nil)
	} else {
		opened, err = m.openTab(ctx, spec, req.OpID, create)
	}
	return opened, c, createRefusal(err)
}

// reserveChatSlot is reserveSlot for req's chat tab; a NoTab create needs no slot.
func (m *Membership) reserveChatSlot(req *ChatCreate, prior marotte.ChatID) error {
	if req.NoTab {
		return nil
	}
	return m.reserveSlot(marotte.TabKindChat, string(prior))
}

// createRefusal maps the save's outcome: an id or a bound session whose teardown is running, then a recently deleted
// id, are the client's to retry later, not server faults.
func createRefusal(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, chat.ErrInTeardown):
		return StatusError(http.StatusConflict, errChatPurging)
	case errors.Is(err, chat.ErrTombstoned):
		return StatusError(http.StatusConflict, chat.ErrTombstoned)
	}
	return tabStatus(err)
}

// resolvedChat reports the chat an op_id has already created, without minting
// one. Exists for fork_chat: a fork's record cannot be built until KAS answers
// session/fork, and that round trip must not happen under the operation lock
// (a bridge Call has no client-side timeout).
func (m *Membership) resolvedChat(opID string) (marotte.ChatID, bool) {
	return m.ops.peek(opID)
}

// OpenTab opens a tab for something that already exists; it never mints a chat. A chat's tab opens only while its record
// is there, in one save with the chat's use, and a run's with the use of the chat that started it (openRunTab).
func (m *Membership) OpenTab(ctx context.Context, spec marotte.OpenTab, opID string) (TabOpened, error) {
	if m.tabs == nil {
		return TabOpened{}, StatusError(http.StatusServiceUnavailable, errTabsUnavailable)
	}
	opened, err := m.openTabLocked(ctx, spec, opID, m.runLauncher(ctx, spec))
	if errors.Is(err, errSuppliedParentClosed) {
		spec.Parent = ""
		opened, err = m.openTabLocked(ctx, spec, opID, m.runLauncher(ctx, spec))
	}
	return opened, err
}

// launcherAnswer is the run owner's answer for a run tab, read before mu.
type launcherAnswer struct {
	err   error
	owner RunOwner
}

// openTabLocked is OpenTab's critical section.
func (m *Membership) openTabLocked(ctx context.Context, spec marotte.OpenTab, opID string, launcher launcherAnswer) (TabOpened, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch spec.Kind {
	case marotte.TabKindChat:
		return m.openChatTab(ctx, spec, opID)
	case marotte.TabKindRun:
		return m.openRunTab(ctx, spec, opID, launcher)
	case marotte.TabKindSubagent:
		return m.openSubagentTab(ctx, spec, opID)
	case marotte.TabKindEditor, marotte.TabKindSettings, marotte.TabKindGit,
		marotte.TabKindFiles, marotte.TabKindDocs, marotte.TabKindSpec, marotte.TabKindWeb:
	}
	opened, err := m.openTab(ctx, spec, opID)
	return opened, openRefusal(err)
}

// openSubagentTab opens the page of a sub-agent, a use of its chat when that is still there. Caller holds mu.
func (m *Membership) openSubagentTab(ctx context.Context, spec marotte.OpenTab, opID string) (TabOpened, error) {
	ref, _, _ := strings.Cut(spec.Ref, "/")
	owner, err := m.presentChat(ctx, marotte.ChatID(ref))
	if err != nil {
		return TabOpened{}, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	var uses []chat.Edit
	if owner != "" {
		spec.Chat, uses = string(owner), []chat.Edit{{Chat: owner}}
	}
	opened, err := m.openTab(ctx, spec, opID, uses...)
	return opened, openRefusal(err)
}

// openChatTab opens a chat's tab. Whether it is a Bot's, which stands at the top level, comes from the record, never the
// caller. The open is a use of the chat, and a closed Bot's is its reopen: closed_at goes and its rules are armed
// afresh. Caller holds mu.
func (m *Membership) openChatTab(ctx context.Context, spec marotte.OpenTab, opID string) (TabOpened, error) {
	edit := chat.Edit{Chat: marotte.ChatID(spec.Ref)}
	c, found, err := m.chats.Lookup(ctx, edit.Chat)
	if err != nil {
		return TabOpened{}, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	spec.Bot = found && c.Bot != nil
	if spec.Bot {
		spec.Parent = ""
		if c.Bot.ClosedAt != 0 {
			edit.Mutate = reopenBot
		}
	}
	opened, err := m.openTab(ctx, spec, opID, edit)
	if err == nil && edit.Mutate != nil {
		reindex(m.rules, edit.Chat)
	}
	return opened, openRefusal(err)
}

// reopenBot is a closed Bot's record once its tab opens.
func reopenBot(c *marotte.Chat, exists bool) bool {
	if !exists || c.Bot == nil || c.Bot.ClosedAt == 0 {
		return false
	}
	b := *c.Bot
	b.ClosedAt = 0
	armBot(&b, time.Now())
	c.Bot = &b
	return true
}

// closeBot answers a Bot's record once its tab closed at a time in Unix ms and it was kept, with what its rules hold
// waiting dropped.
func closeBot(at int64) func(c *marotte.Chat, exists bool) bool {
	return func(c *marotte.Chat, exists bool) bool {
		if !exists || c.Bot == nil || c.Bot.ClosedAt != 0 {
			return false
		}
		b := *c.Bot
		b.ClosedAt = at
		disarmBot(&b, false)
		c.Bot = &b
		return true
	}
}

// BeginMessage answers stamp(), the life stamp a message from from (nil for a page's) into chatID presents to its
// submit, where its intent begins: a close that commits after it ends the message. Where the message can be refused,
// the chat's tab is checked and the stamp taken in one hold of mu; no message opens a tab. Into a chat with no tab,
// a chat the user closed, a rule's message refuses with 409 bot_closed, which tells the rule engine to drop the event;
// any other outside caller's refuses with 410 session_closed; a page's refuses with 409 chat_closed for a Bot, since
// no turn runs in a closed Bot, and takes its stamp for any other chat. A rule's message into a Bot whose closed_at is
// set refuses with 409 bot_closed too. A chat with no record takes its stamp, left to the submit's own refusal; one
// whose record cannot be read, or every one while the tabs could not be read, refuses with 503, which a rule sends again.
func (m *Membership) BeginMessage(ctx context.Context, chatID marotte.ChatID, from *marotte.Caller, stamp func() uint64) (uint64, error) {
	c, ok, err := m.chats.Lookup(ctx, chatID)
	if err != nil {
		return 0, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	if m.tabs == nil || !ok || (from == nil && c.Bot == nil) {
		return stamp(), nil
	}
	if err := m.tabs.Err(); err != nil {
		return 0, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errTabsUnavailable, err))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	shown := m.tabForChat(chatID) != ""
	rule := from != nil && from.Kind == marotte.CallerKindRule
	switch {
	case rule && !shown:
		return 0, StatusErrorReason(http.StatusConflict, reasonBotClosed, errBotClosed)
	case rule && c.Bot != nil:
		if refusal := m.refuseClosedBot(ctx, chatID); refusal != nil {
			return 0, refusal
		}
	case shown:
	case from != nil:
		return 0, StatusErrorReason(http.StatusGone, reasonSessionClosed, errSessionClosed)
	default:
		return 0, StatusErrorReason(http.StatusConflict, reasonChatClosed, errChatClosed)
	}
	return stamp(), nil
}

// refuseClosedBot re-reads chatID under mu, so a close that committed after BeginMessage's first read is seen:
// 409 bot_closed for a Bot now closed or gone, 503 for a record that cannot be read. Caller holds mu.
func (m *Membership) refuseClosedBot(ctx context.Context, chatID marotte.ChatID) error {
	c, ok, err := m.chats.Lookup(ctx, chatID)
	if err != nil {
		return StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	if !ok || c.Bot == nil || c.Bot.ClosedAt != 0 {
		return StatusErrorReason(http.StatusConflict, reasonBotClosed, errBotClosed)
	}
	return nil
}

// SetRuleIndex wires the rule engine, which every Bot close and reopen tells to read the Bot again; a setter because
// the engine is built after the coordinator.
func (m *Membership) SetRuleIndex(rules RuleIndex) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules = rules
}

// openRunTab opens a run tab. An open one only gains focus. A new one is refused unless its owner was read
// (refuseRunTab); it hangs under the tab of the chat that started the run and is a use of that chat. open_tab never
// re-parents an open tab, so a run whose launcher could not be read never opens top level. Caller holds mu.
func (m *Membership) openRunTab(ctx context.Context, spec marotte.OpenTab, opID string, launcher launcherAnswer) (TabOpened, error) {
	var uses []chat.Edit
	if !m.runTabOpen(spec.Ref) {
		if err := m.refuseRunTab(spec, &launcher); err != nil {
			return TabOpened{}, err
		}
		owner, err := m.presentChat(ctx, launcher.owner.Chat)
		if err != nil {
			return TabOpened{}, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errRunLauncherUnread, err))
		}
		spec.Chat = string(owner)
		if owner != "" {
			uses = []chat.Edit{{Chat: owner}}
			if spec.Parent == "" {
				if spec.Parent, err = m.launcherTab(ctx, owner); err != nil {
					return TabOpened{}, err
				}
			}
		}
	}
	opened, err := m.openTab(ctx, spec, opID, uses...)
	return opened, openRefusal(err)
}

// presentChat is chatID while its record is there, else "".
func (m *Membership) presentChat(ctx context.Context, chatID marotte.ChatID) (marotte.ChatID, error) {
	if chatID == "" {
		return "", nil
	}
	_, found, err := m.chats.Lookup(ctx, chatID)
	if err != nil || !found {
		return "", err
	}
	return chatID, nil
}

// refuseRunTab is a new run tab's refusals, in order: the finished-run purge is deleting the run; its owner could not
// be read, or no source names it; the caller's parent closed; a launcher's teardown still runs, which only the
// run's parent session still names once the launcher's record is gone. Caller holds mu.
func (m *Membership) refuseRunTab(spec marotte.OpenTab, launcher *launcherAnswer) error {
	if _, purging := m.purgingRuns[spec.Ref]; purging {
		return StatusError(http.StatusConflict, errRunPurging)
	}
	if launcher.err != nil {
		return StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errRunLauncherUnread, launcher.err))
	}
	if launcher.owner.Verdict == RunUnknown {
		return StatusError(http.StatusServiceUnavailable, errRunUnknown)
	}
	// The store would promote a run under a closed parent, and open_tab never re-parents an open tab.
	if spec.Parent != "" && !m.tabOpen(spec.Parent) {
		return errSuppliedParentClosed
	}
	if launcher.owner.Session != "" && m.chats.SessionInTeardown(launcher.owner.Session) {
		return StatusError(http.StatusConflict, errRunPurging)
	}
	return nil
}

// runLauncher asks the run owner who owns a run tab's run: one rule for every door (a
// notification, a deep link, a run card), so no door has to hold the run's launch history.
// Called before mu, because the answer may be an engine read.
func (m *Membership) runLauncher(ctx context.Context, spec marotte.OpenTab) launcherAnswer {
	if spec.Kind != marotte.TabKindRun {
		return launcherAnswer{}
	}
	if m.runs == nil {
		return launcherAnswer{err: errRunsUnavailable}
	}
	owner, err := m.runs.RunOwner(ctx, spec.Ref)
	return launcherAnswer{owner: owner, err: err}
}

// launcherTab is the tab a new run tab nests under: the launching chat's open tab, else that chat's tab reopened, so a
// run whose chat still exists never opens top level. Both slots are counted before either opens. Caller holds mu.
func (m *Membership) launcherTab(ctx context.Context, launcher marotte.ChatID) (string, error) {
	if id := m.tabForChat(launcher); id != "" {
		return id, nil
	}
	if open, _ := m.tabs.List(); len(open)+2 > tabs.MaxOpenTabs {
		return "", StatusErrorReason(http.StatusConflict, reasonTabsFull, errTabsFull)
	}
	// No op_id: the client settles its pending open on the first frame naming
	// the op, and that frame must be the run's.
	opened, err := m.openChatTab(ctx, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: string(launcher), Owns: true}, "")
	return opened.Subject.ID, err
}

// closeTab closes a tab and its descendants. Each chat whose tab goes is kept, a Bot marked closed, or deleted when
// doomedRecord dooms it, all in one save with the tabs. An id that is not open closes nothing and is not an error.
//
// Under mu it holds each closed chat's life gate, refuses a stale impact with 409 close_impact_changed (holds released,
// nothing saved), then saves and enqueues each chat's teardown; it answers without waiting for the teardowns
// (teardownRunner.enqueue owns the draining exception).
func (m *Membership) closeTab(ctx context.Context, id, opID string, byPerson bool, impact *marotte.CloseImpact) (closed []marotte.TabSubject, version uint64, err error) {
	if m.tabs == nil {
		return nil, 0, StatusError(http.StatusServiceUnavailable, errTabsUnavailable)
	}
	m.mu.Lock()
	// Held before the impact read and the save and committed before the unlock, so no device sees the tab gone
	// while a chat it closed still admits work, and no work begins between the check and the save.
	chats := m.subtreeChats(id)
	holds := m.holdAll(chats)
	if check, ok := m.checkImpact(ctx, impact, chats, byPerson); !ok {
		releaseAll(holds)
		m.mu.Unlock()
		return nil, 0, check.refusal(errCloseImpactChanged, "tab", id)
	}
	l := m.leaving(ctx, chats, true)
	l.tab, l.holds, l.opID = id, holds, opID
	closed, version, err = m.leave(ctx, &l)
	if err != nil {
		m.mu.Unlock()
		if errors.Is(err, errCloseRaced) || errors.Is(err, chat.ErrRecordReplaced) {
			return nil, 0, StatusError(http.StatusConflict, errCloseRaced)
		}
		return nil, 0, StatusError(http.StatusInternalServerError, err)
	}
	after := m.enqueueAll(l.jobs(closed, byPerson && m.closeChat != nil))
	m.mu.Unlock()
	runAll(after)
	if slices.ContainsFunc(closed, func(t marotte.TabSubject) bool { return t.Kind == marotte.TabKindRun }) {
		// The closed tab may have been what kept a finished run past its age, so wake the purge now rather than after an
		// idle back-off of up to an hour. After the lock, because the wake reads a field it guards.
		m.wakeRetention()
	}
	return closed, version, nil
}

// leaving is one save in which chats lose their tabs or go.
type leaving struct {
	// tab goes with all below it; "" when there is none, and then the line of forget in Recently closed goes.
	tab    string
	forget marotte.ChatID
	opID   string
	holds  map[marotte.ChatID]ChatHold
	// facts is what each kept chat's line in Recently closed carries; unlisted names the chats that get none.
	facts    map[string]tabs.RecentFacts
	unlisted []string
	edits    []chat.Edit
	edited   []chat.Edited
}

// leaving decides what the end of chats' tabs does to each: a chat doomedRecord dooms goes with deletes and else only
// stays off Recently closed, a Bot that is kept is marked closed, and for any other chat the close is a use. A chat
// whose record cannot be read is kept as it is. Caller holds mu.
func (m *Membership) leaving(ctx context.Context, chats []marotte.ChatID, deletes bool) leaving {
	l := leaving{facts: make(map[string]tabs.RecentFacts, len(chats))}
	deletes = deletes && m.deleteChat != nil
	retained := m.retention == nil || m.retention(ctx)
	for _, id := range chats {
		c, found, err := m.chats.Lookup(ctx, id)
		if err != nil {
			slog.Warn("tabs: a closing chat's record could not be read, so the close keeps it", "chat_id", id, keyError, err)
		}
		if err != nil || !found {
			continue
		}
		l.facts[string(id)] = tabs.RecentFacts{Name: c.Name, Bot: c.Bot != nil, Record: c.Record}
		goes := doomedRecord(c, retained)
		if goes {
			l.unlisted = append(l.unlisted, string(id))
		}
		l.edits = append(l.edits, leavingEdit(c, goes && deletes, retained))
	}
	return l
}

// leavingEdit is what the end of c's tab does to its record. A deletion is refused with errCloseRaced once the record is
// no longer one the close dooms: a Bot was started.
func leavingEdit(c *marotte.Chat, deletes, retained bool) chat.Edit {
	edit := chat.Edit{Chat: marotte.ChatID(c.ID)}
	switch {
	case deletes:
		edit.Delete, edit.Record = true, c.Record
		edit.Check = func(now *marotte.Chat) error {
			if !doomedRecord(now, retained) {
				return errCloseRaced
			}
			return nil
		}
	case c.Bot != nil && c.Bot.ClosedAt == 0:
		edit.Mutate = closeBot(time.Now().UnixMilli())
	}
	return edit
}

// leave saves l and tells the pages, and answers the tabs that went. On an error, and when the tab was closed already,
// nothing changed and the holds are given back; else they are committed. Caller holds mu.
func (m *Membership) leave(ctx context.Context, l *leaving) (closed []marotte.TabSubject, version uint64, err error) {
	var recent []marotte.RecentClose
	was, commit := uint64(0), m.with(l.edits, &l.edited)
	if m.tabs != nil {
		recent, was = m.tabs.Recent(), m.version()
	}
	switch {
	case m.tabs == nil:
		l.edited, err = m.chats.Save(ctx, l.edits, nil)
	case l.tab == "":
		version, err = m.tabs.Forget(ctx, string(l.forget), commit)
	default:
		closed, version, err = m.tabs.Close(ctx, l.tab, l.unlisted, l.facts, commit)
	}
	if err != nil || (l.tab != "" && len(closed) == 0) {
		releaseAll(l.holds)
		return nil, version, err
	}
	commitAll(l.holds)
	if version != was {
		frame := &marotte.TabsChangedPayload{Recent: m.recentChange(recent), Version: version, OpID: l.opID}
		if len(closed) > 0 {
			frame.RemovedIDs, frame.Order = subjectIDs(closed), m.order()
		}
		m.emit(ctx, frame)
		m.noticeClosed(closed)
	}
	for i := range l.edits {
		switch e := &l.edits[i]; {
		case e.Delete:
			slog.Info("chat deleted", "chat_id", e.Chat)
		case e.Mutate != nil:
			reindex(m.rules, e.Chat)
		}
	}
	return closed, version, nil
}

// jobs is one teardown job per chat whose tab is in closed, each carrying that chat's committed hold: the delete grade
// for a chat l deleted, else the close grade, which stops the chat's runs with stopRuns.
func (l *leaving) jobs(closed []marotte.TabSubject, stopRuns bool) []teardownJob {
	var jobs []teardownJob
	for i := range closed {
		if closed[i].Kind != marotte.TabKindChat {
			continue
		}
		chatID := marotte.ChatID(closed[i].Ref)
		job := teardownJob{chatID: chatID, hold: l.holds[chatID], grade: gradeClose, stopRuns: stopRuns}
		if chain, deleted := l.deleted(chatID); deleted {
			job = teardownJob{chatID: chatID, hold: job.hold, grade: gradeCloseDelete, chain: chain, cause: RunStopTabClosed}
		}
		jobs = append(jobs, job)
	}
	return jobs
}

// deleted answers the session chain of a chat l deleted, false for one it did not.
func (l *leaving) deleted(chatID marotte.ChatID) (chain []string, ok bool) {
	for i := range l.edited {
		if l.edits[i].Chat == chatID && l.edited[i].Deleted {
			return l.edited[i].Chain, true
		}
	}
	return nil, false
}

// with is the save of a change to the tabs together with edits, whose outcomes go to out; without edits the tabs save
// alone.
func (m *Membership) with(edits []chat.Edit, out *[]chat.Edited) tabs.Commit {
	if len(edits) == 0 {
		return nil
	}
	return func(ctx context.Context, write func(context.Context, *store.Change) error) (err error) {
		*out, err = m.chats.Save(ctx, edits, write)
		return err
	}
}

// subtreeChats is every chat a Close of id will take; none for "". Caller holds mu.
func (m *Membership) subtreeChats(id string) []marotte.ChatID {
	if m.tabs == nil || id == "" {
		return nil
	}
	var chats []marotte.ChatID
	for _, t := range m.tabs.Subtree(id) {
		if t.Kind == marotte.TabKindChat {
			chats = append(chats, marotte.ChatID(t.Ref))
		}
	}
	return chats
}

// holdAll holds each chat's life gate. Caller holds mu.
func (m *Membership) holdAll(chats []marotte.ChatID) map[marotte.ChatID]ChatHold {
	holds := make(map[marotte.ChatID]ChatHold, len(chats)+1)
	for _, chatID := range chats {
		holds[chatID] = m.teardown.HoldChat(chatID)
	}
	return holds
}

func commitAll(holds map[marotte.ChatID]ChatHold) {
	for _, h := range holds {
		h.Commit()
	}
}

func releaseAll(holds map[marotte.ChatID]ChatHold) {
	for _, h := range holds {
		h.Release()
	}
}

// doomedRecord reports whether the close of c's tab deletes it: a Bot draft at every Days kept, no started
// Bot ever, and any other chat only with retention off.
func doomedRecord(c *marotte.Chat, retained bool) bool {
	if c.Bot != nil {
		return c.Bot.StartedAt == 0
	}
	return !retained
}

// reorderTabs replaces the order. ids must name every open tab exactly
// once; tabs.ErrOrderMismatch maps to 409.
//
// No base-version precondition: the exact-set check is the precondition,
// and a version one would discard a valid drag whenever an unrelated pin
// landed first.
func (m *Membership) reorderTabs(ctx context.Context, ids []string, opID string) (uint64, error) {
	if m.tabs == nil {
		return 0, StatusError(http.StatusServiceUnavailable, errTabsUnavailable)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.version()
	recent := m.tabs.Recent()
	version, err := m.tabs.Reorder(ctx, ids)
	if err != nil {
		return 0, tabStatus(err)
	}
	// An order identical to the one already held commits nothing and must
	// emit nothing.
	if version != before {
		m.emit(ctx, &marotte.TabsChangedPayload{Order: m.order(), Recent: m.recentChange(recent), Version: version, OpID: opID})
	}
	return version, nil
}

// setPinned pins or unpins one tab, idempotent in both directions. A non-nil order is the drop
// between sections: the landing order rides the same write (reorderTabs' 409 on a mismatch, which
// applies nothing) and the one frame carries the subject and the order.
//
// An id that is not open is errTabUnknown (404), unlike a close: a pin is
// a statement about a tab, so success would tell the caller its tab is
// pinned when it is not. A Bot's tab is 409 bot_tab either way: its place is its section.
func (m *Membership) setPinned(ctx context.Context, id string, pinned bool, order []string, opID string) (uint64, error) {
	if m.tabs == nil {
		return 0, StatusError(http.StatusServiceUnavailable, errTabsUnavailable)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	open, before := m.tabs.List()
	i := indexOfTab(open, id)
	if i < 0 {
		return 0, StatusError(http.StatusNotFound, errTabUnknown)
	}
	if open[i].Bot {
		return 0, StatusErrorReason(http.StatusConflict, reasonBotTab, errBotTab)
	}
	recent := m.tabs.Recent()
	version, err := m.tabs.SetPinned(ctx, id, pinned, order)
	if err != nil {
		return 0, tabStatus(err)
	}
	if version != before {
		if changed, ok := m.subject(id); ok {
			frame := &marotte.TabsChangedPayload{Changed: &changed, Recent: m.recentChange(recent), Version: version, OpID: opID}
			if order != nil {
				frame.Order = m.order()
			}
			m.emit(ctx, frame)
		}
	}
	return version, nil
}

// ackTab advances a chat or run tab's seen marker to seen, clamped to the position the tab's
// state names now, and answers the version and the marker as stored. The marker never moves
// backward (tabs.Store.SetSeen), so a lagging window's older ack is a no-op. An id that is not
// open, or closed during the bound read, is a no-op too, unlike a pin: an ack racing a close on
// another device is normal.
//
// The bound read may open a chat log or ask KAS, so it runs between two sections of mu, never
// under it.
func (m *Membership) ackTab(ctx context.Context, id string, seen uint64, opID string) (version, stored uint64, err error) {
	if m.tabs == nil {
		return 0, 0, StatusError(http.StatusServiceUnavailable, errTabsUnavailable)
	}
	m.mu.Lock()
	sub, open := m.subject(id)
	current := m.version()
	m.mu.Unlock()
	if !open {
		return current, 0, nil
	}
	var bound uint64
	switch sub.Kind {
	case marotte.TabKindChat:
		bound, err = m.chats.ReadBound(ctx, marotte.ChatID(sub.Ref))
	case marotte.TabKindRun:
		if m.runs == nil {
			return 0, 0, StatusError(http.StatusServiceUnavailable, errRunsUnavailable)
		}
		bound, err = m.runs.RunReadBound(ctx, sub.Ref)
	default:
		return 0, 0, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if err != nil {
		slog.Warn("tab ack: read bound not read", "tab", id, "error", err)
		return 0, 0, StatusError(http.StatusInternalServerError, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.version()
	recent := m.tabs.Recent()
	version, err = m.tabs.SetSeen(ctx, id, min(seen, bound))
	if err != nil {
		slog.Warn("tab ack not persisted", "tab", id, "error", err)
		return 0, 0, StatusError(http.StatusInternalServerError, err)
	}
	changed, ok := m.subject(id)
	if version != before && ok {
		m.emit(ctx, &marotte.TabsChangedPayload{Changed: &changed, Recent: m.recentChange(recent), Version: version, OpID: opID})
	}
	if ok && changed.Seen > 0 && m.notices != nil {
		m.notices.Seen(changed.Kind, changed.Ref, changed.Seen)
	}
	return version, changed.Seen, nil
}

// reparent hangs one open tab under an open chat tab and returns the subject
// as it now reads. Idempotent when the parent is unchanged: nothing commits,
// nothing is emitted.
//
// errTabUnknown (404) for an id that is not open, like a pin; 409 bot_tab for a Bot's tab, which stays top level so
// no other chat's close reaches it; 409 when parent is not an open TabKindChat tab or sits inside the tab's own subtree. The
// frame carries Order beside Changed because the row moved.
func (m *Membership) reparent(ctx context.Context, id, parent, opID string) (marotte.TabSubject, uint64, error) {
	if m.tabs == nil {
		return marotte.TabSubject{}, 0, StatusError(http.StatusServiceUnavailable, errTabsUnavailable)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	open, before := m.tabs.List()
	i := indexOfTab(open, id)
	if i < 0 {
		return marotte.TabSubject{}, 0, StatusError(http.StatusNotFound, errTabUnknown)
	}
	if open[i].Bot {
		return marotte.TabSubject{}, 0, StatusErrorReason(http.StatusConflict, reasonBotTab, errBotTab)
	}
	if p := indexOfTab(open, parent); p < 0 || open[p].Kind != marotte.TabKindChat {
		return marotte.TabSubject{}, 0, StatusError(http.StatusConflict, errParentNotChat)
	}
	recent := m.tabs.Recent()
	version, err := m.tabs.Reparent(ctx, id, parent)
	if err != nil {
		if errors.Is(err, tabs.ErrCycle) {
			return marotte.TabSubject{}, 0, StatusError(http.StatusConflict, err)
		}
		return marotte.TabSubject{}, 0, StatusError(http.StatusInternalServerError, err)
	}
	changed, ok := m.subject(id)
	if !ok {
		return marotte.TabSubject{}, 0, StatusError(http.StatusInternalServerError, errTabUnknown)
	}
	if version != before {
		m.emit(ctx, &marotte.TabsChangedPayload{
			Changed: &changed, Order: m.order(), Recent: m.recentChange(recent), Version: version, OpID: opID,
		})
	}
	return changed, version, nil
}

// DeleteChatAndCloseTabs is the delete path: the record, its tab with all below it and its line in Recently closed go in
// one save, and it answers; the chat's work is torn down in the background from the session chain the removed record
// held. A chat whose tab sat under its tab is closed and kept. The record is the admission barrier: once it is gone every
// later open is refused and a bridge opening on it settles ErrChatGone, and the teardown closes any bridge that opened
// before. A failed delete tears nothing down, so the chat keeps working. check is the record and kind the press read:
// the record goes only while it is still that record of that kind (at that spec version when set), checked under the
// record's lock that every Bot view write takes.
func (m *Membership) DeleteChatAndCloseTabs(ctx context.Context, chatID marotte.ChatID, opID string, impact *marotte.CloseImpact, check DeleteCheck) error {
	m.mu.Lock()
	tab := m.tabForChat(chatID)
	under := slices.DeleteFunc(m.subtreeChats(tab), func(id marotte.ChatID) bool { return id == chatID })
	holds := m.holdAll(under)
	// Only the descendants are compared: the confirm already says the chat itself goes with whatever it is doing. A
	// descendant's close is not a person's, so its runs go on and are not compared.
	if stale, ok := m.checkImpact(ctx, impact, under, false); !ok {
		releaseAll(holds)
		m.mu.Unlock()
		return stale.refusal(errDeleteImpactChanged, "chat_id", chatID)
	}
	holds[chatID] = m.teardown.HoldChat(chatID)
	l := m.leaving(ctx, under, false)
	l.tab, l.forget, l.holds, l.opID = tab, chatID, holds, opID
	l.unlisted = append(l.unlisted, string(chatID))
	l.edits = append(l.edits, chat.Edit{Chat: chatID, Record: check.Record, Delete: true, Check: check.refuse})
	closed, _, err := m.leave(ctx, &l)
	if err != nil {
		m.mu.Unlock()
		return deleteRefusal(err)
	}
	chain, _ := l.deleted(chatID)
	jobs := []teardownJob{{chatID: chatID, hold: holds[chatID], chain: chain, cause: RunStopChatDeleted, grade: gradeDelete}}
	for _, job := range l.jobs(closed, false) {
		if job.chatID != chatID {
			jobs = append(jobs, job)
		}
	}
	after := m.enqueueAll(jobs)
	m.mu.Unlock()
	runAll(after)
	return nil
}

// DeleteCheck is the record a delete's press read: its identity (Chat.Record), its kind, and, when a Bot's setup was
// read, its Bot.SpecVersion.
type DeleteCheck struct {
	Version *int
	Record  marotte.RecordID
	Bot     bool
}

// refuse is why c is not what the press read, nil when it is.
func (d DeleteCheck) refuse(c *marotte.Chat) error {
	switch {
	case (c.Bot != nil) != d.Bot:
		return errDeleteChatReplaced
	case d.Version != nil && c.Bot != nil && c.Bot.SpecVersion != *d.Version:
		return errDeleteBotChanged
	}
	return nil
}

// deleteRefusal maps a delete's outcome: another record or kind answers 409 chat_replaced, a Bot edited since 409
// bot_changed, and no record 409 chat_not_found.
func deleteRefusal(err error) error {
	switch {
	case errors.Is(err, chat.ErrRecordReplaced), errors.Is(err, errDeleteChatReplaced):
		return StatusErrorReason(http.StatusConflict, reasonChatReplaced, errDeleteChatReplaced)
	case errors.Is(err, errDeleteBotChanged):
		return StatusErrorReason(http.StatusConflict, reasonBotChanged, errDeleteBotChanged)
	case errors.Is(err, chat.ErrChatNotFound), errors.Is(err, chat.ErrTombstoned):
		// No record at the id: the confirm's record is gone, so nothing of the id is torn down.
		return StatusErrorReason(http.StatusConflict, reasonChatGone, errDeleteChatGone)
	}
	return StatusError(http.StatusInternalServerError, err)
}

// DeleteByAge deletes chatID while it is still record, no turn of it runs, nobody used it since cutoff and nothing keeps
// it (chat.Edit's UnusedSince), false when that is no longer so. It waits for the chat's teardown at most retentionTeardownWait, so one
// stuck chat never stops the pass; the job then finishes on its own.
func (m *Membership) DeleteByAge(ctx context.Context, chatID marotte.ChatID, record marotte.RecordID, cutoff time.Time) (bool, error) {
	m.mu.Lock()
	hold := m.teardown.HoldChat(chatID)
	if !hold.Idle() {
		hold.Release()
		m.mu.Unlock()
		return false, nil
	}
	l := leaving{
		forget: chatID, holds: map[marotte.ChatID]ChatHold{chatID: hold},
		edits: []chat.Edit{{Chat: chatID, Record: record, Delete: true, UnusedSince: cutoff}},
	}
	if _, _, err := m.leave(ctx, &l); err != nil {
		m.mu.Unlock()
		if errors.Is(err, chat.ErrInUse) || errors.Is(err, chat.ErrRecordReplaced) || errors.Is(err, chat.ErrChatNotFound) ||
			errors.Is(err, chat.ErrTombstoned) {
			return false, nil
		}
		return false, err
	}
	chain, _ := l.deleted(chatID)
	done, run := m.teardowns.enqueue(&teardownJob{chatID: chatID, hold: hold, chain: chain, cause: RunStopRetention, grade: gradeRetention})
	m.mu.Unlock()
	if run != nil {
		run()
	}
	wait := time.NewTimer(retentionTeardownWait)
	defer wait.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-wait.C:
		slog.Debug("a deleted chat's teardown is still running; the purge goes on", "chat_id", chatID)
	}
	return true, nil
}

// SetRetentionWake registers the callback that asks the retention purge for a pass now; a setter
// because the purge scheduler is built after the coordinator. Closing a run's tab owes it: a finished run a tab kept
// contributes no deadline, so without a wake the pass backs off to the one-hour ceiling.
func (m *Membership) SetRetentionWake(wake func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.retentionWake = wake
}

// WakeRetention asks the purge to reconsider, if a scheduler is wired. A run that
// just finished owes it as much as a closed tab: with retention off, a finished run
// no tab shows is purgeable from that moment.
func (m *Membership) WakeRetention() { m.wakeRetention() }

func (m *Membership) wakeRetention() {
	m.mu.Lock()
	wake := m.retentionWake
	m.mu.Unlock()
	if wake != nil {
		wake()
	}
}

// errRunPurgeKept is AdmitRunPurge's refusal of a run something still keeps.
var errRunPurgeKept = errors.New("the run is shown in a tab or its launching chat's teardown still runs")

// AdmitRunPurge answers whether retention may remove workflowID, launched from parentSessionID, refusing while a tab
// shows the run, its session is in a chat's teardown, or the tabs could not be read. A chat holding that session does
// not keep the run: the launching session is never removed with it. On nil the run is marked purging until the caller
// runs done, so OpenTab refuses it. The checks and the mark share mu, so no tab opens between the decision and the
// removal.
func (m *Membership) AdmitRunPurge(_ context.Context, workflowID, parentSessionID string) (done func(), refused error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.runKept(workflowID, parentSessionID); err != nil {
		return nil, err
	}
	m.purgingRuns[workflowID] = struct{}{}
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.purgingRuns, workflowID)
	}, nil
}

// RunPurgeKept is AdmitRunPurge's refusal now, nil for none, without admitting anything.
func (m *Membership) RunPurgeKept(workflowID, parentSessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runKept(workflowID, parentSessionID)
}

// runKept runs under mu.
func (m *Membership) runKept(workflowID, parentSessionID string) error {
	if m.tabs != nil {
		if err := m.tabs.Err(); err != nil {
			return fmt.Errorf("the open tabs could not be read, so no run is removed: %w", err)
		}
	}
	if m.runTabOpen(workflowID) || (parentSessionID != "" && m.chats.SessionInTeardown(parentSessionID)) {
		return errRunPurgeKept
	}
	return nil
}

// requireRecord is a fresh create's precondition: 404 when the record is gone, 503 when it could
// not be read. Caller holds mu.
func (m *Membership) requireRecord(ctx context.Context, chatID marotte.ChatID) error {
	_, found, err := m.chats.Lookup(ctx, chatID)
	if err != nil {
		return StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	if !found {
		return StatusError(http.StatusNotFound, errOpenChatUnknown)
	}
	return nil
}

// openRefusal maps what an open's save says of the chat it uses: a chat in teardown first, then one that is gone, then
// the tabs' own refusals. An error with a status of its own stays.
func openRefusal(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, chat.ErrInTeardown):
		return StatusError(http.StatusConflict, errChatPurging)
	case errors.Is(err, chat.ErrChatNotFound), errors.Is(err, chat.ErrTombstoned):
		return StatusError(http.StatusNotFound, errOpenChatUnknown)
	}
	return tabStatus(err)
}

// refuseClaim is a claimed session's refusals: another chat owns it, or it launched a live or shown run. Caller holds
// mu.
func (m *Membership) refuseClaim(ctx context.Context, sessionID string, chatID marotte.ChatID, runs *parentedRuns) error {
	if err := m.refuseClaimedSession(ctx, sessionID, chatID); err != nil {
		return err
	}
	return m.refuseRunParent(sessionID, runs)
}

// refuseClaimedSession refuses binding sessionID when another chat's chain holds it, or when no owner
// was found on an owner scan that could not read every record. Caller holds mu, so two resumes of
// one session serialise.
func (m *Membership) refuseClaimedSession(ctx context.Context, sessionID string, chatID marotte.ChatID) error {
	if sessionID == "" {
		return nil
	}
	if m.sessions == nil {
		return StatusError(http.StatusServiceUnavailable, errChatUnread)
	}
	scan := m.sessions.SessionOwners(ctx)
	owners := scan.Owners.Of(sessionID)
	if slices.ContainsFunc(owners, func(o marotte.ChatID) bool { return o != chatID }) {
		slog.Info("refused binding a session another chat holds", "acp_session", sessionID, "chat_id", chatID)
		return StatusError(http.StatusConflict, errSessionClaimed)
	}
	if len(owners) == 0 && !scan.Complete {
		slog.Warn("could not read every chat, so a session was not bound", "acp_session", sessionID, "chat_id", chatID)
		return StatusError(http.StatusServiceUnavailable, errChatUnread)
	}
	return nil
}

// parentedRuns is the run owner's answer for a claimed session, read before mu.
type parentedRuns struct {
	err       error
	live, all []string
}

func (m *Membership) sessionRuns(ctx context.Context, sessionID string) parentedRuns {
	if sessionID == "" {
		return parentedRuns{}
	}
	if m.runs == nil {
		return parentedRuns{err: errRunsUnavailable}
	}
	live, all, err := m.runs.RunsParentedBy(ctx, sessionID)
	return parentedRuns{live: live, all: all, err: err}
}

// refuseRunParent refuses binding a session that launched a live run or one an open run tab shows: the new chat
// would own that run, and its purge would delete it. Caller holds mu.
func (m *Membership) refuseRunParent(sessionID string, runs *parentedRuns) error {
	if runs.err != nil {
		slog.Warn("could not read the runs a session launched, so it was not bound", "acp_session", sessionID, keyError, runs.err)
		return StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, runs.err))
	}
	if len(runs.live) > 0 || slices.ContainsFunc(runs.all, m.runTabOpen) {
		slog.Info("refused binding a session that launched a live or shown run", "acp_session", sessionID)
		return StatusError(http.StatusConflict, errSessionParentsRun)
	}
	return nil
}

// tabOpen reports whether the set holds id. Caller holds mu.
func (m *Membership) tabOpen(id string) bool {
	open, _ := m.tabs.List()
	return slices.ContainsFunc(open, func(t marotte.TabSubject) bool { return t.ID == id })
}

// Caller holds mu.
func (m *Membership) runTabOpen(workflowID string) bool {
	if m.tabs == nil {
		return false
	}
	open, _ := m.tabs.List()
	return slices.ContainsFunc(open, func(t marotte.TabSubject) bool {
		return t.Kind == marotte.TabKindRun && t.Ref == workflowID
	})
}

// openTab opens in one save with edits and, when a tab was made, emits. Its error is the save's own. Caller holds mu.
func (m *Membership) openTab(ctx context.Context, spec marotte.OpenTab, opID string, edits ...chat.Edit) (TabOpened, error) {
	recent := m.tabs.Recent()
	var edited []chat.Edited
	subject, created, version, err := m.tabs.Open(ctx, spec, m.with(edits, &edited))
	if err != nil {
		return TabOpened{}, err
	}
	if created {
		slog.Info("tab opened", "kind", spec.Kind, "ref", spec.Ref)
		m.emit(ctx, &marotte.TabsChangedPayload{
			Changed: &subject,
			Order:   m.order(),
			Recent:  m.recentChange(recent),
			Version: version,
			OpID:    opID,
		})
	}
	return TabOpened{Subject: subject, Version: version, Created: created}, nil
}

// noticeClosed tells the notice ledger each closed subject no open tab still shows. Caller holds mu.
func (m *Membership) noticeClosed(closed []marotte.TabSubject) {
	if m.notices == nil {
		return
	}
	open, _ := m.tabs.List()
	for _, t := range closed {
		if indexOfSubject(open, t.Kind, t.Ref) < 0 {
			m.notices.TabClosed(t.Kind, t.Ref)
		}
	}
}

// reserveSlot refuses when opening a tab for (kind, ref) would have to mint one
// and the set is already at MaxOpenTabs. A subject already open needs no slot,
// which lets a retry finish its own tab write at the limit.
//
// Caller holds mu.
func (m *Membership) reserveSlot(kind marotte.TabKind, ref string) error {
	if m.tabs == nil {
		return nil
	}
	open, _ := m.tabs.List()
	for _, t := range open {
		if t.Kind == kind && t.Ref == ref {
			return nil
		}
	}
	if len(open) >= tabs.MaxOpenTabs {
		return StatusErrorReason(http.StatusConflict, reasonTabsFull, errTabsFull)
	}
	return nil
}

// priorChat returns the chat this create already resolves to, without
// minting: the envelope's id when supplied, else whatever the ledger
// already holds for the op.
func (m *Membership) priorChat(req *ChatCreate) (id marotte.ChatID, replay bool) {
	if req.ChatID != "" {
		return req.ChatID, false
	}
	return m.ops.peek(req.OpID)
}

// tabForChat returns the id of the tab showing chatID, or "" when none is
// open. Caller holds mu.
func (m *Membership) tabForChat(chatID marotte.ChatID) string {
	if m.tabs == nil || chatID == "" {
		return ""
	}
	open, _ := m.tabs.List()
	if i := indexOfSubject(open, marotte.TabKindChat, string(chatID)); i >= 0 {
		return open[i].ID
	}
	return ""
}

// order is the expanded order every event carries: every open tab
// including children. Caller holds mu.
func (m *Membership) order() []string {
	open, _ := m.tabs.List()
	return subjectIDs(open)
}

// version is the collection version as the store currently holds it.
// Caller holds mu.
func (m *Membership) version() uint64 {
	_, v := m.tabs.List()
	return v
}

// subject reads one tab back after a mutation that returned only a
// version. Caller holds mu.
func (m *Membership) subject(id string) (marotte.TabSubject, bool) {
	open, _ := m.tabs.List()
	if i := indexOfTab(open, id); i >= 0 {
		return open[i], true
	}
	return marotte.TabSubject{}, false
}

// Workspace-global: the arrangement is not per chat.
func (m *Membership) emit(ctx context.Context, p *marotte.TabsChangedPayload) {
	if m.bus == nil {
		return
	}
	m.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventTabsChanged, "", *p))
}

func tabStatus(err error) error {
	switch {
	case errors.Is(err, tabs.ErrTooMany):
		return StatusErrorReason(http.StatusConflict, reasonTabsFull, errTabsFull)
	case errors.Is(err, tabs.ErrOrderMismatch):
		// 409 rather than 400: the caller's view of the set is not the
		// server's, a conflict to re-list from rather than a malformed body.
		return StatusError(http.StatusConflict, err)
	case errors.Is(err, tabs.ErrBadKind), errors.Is(err, tabs.ErrBadRef):
		return StatusError(http.StatusBadRequest, err)
	}
	return StatusError(http.StatusInternalServerError, err)
}

func subjectIDs(subjects []marotte.TabSubject) []string {
	out := make([]string, 0, len(subjects))
	for _, t := range subjects {
		out = append(out, t.ID)
	}
	return out
}

func indexOfTab(open []marotte.TabSubject, id string) int {
	return slices.IndexFunc(open, func(t marotte.TabSubject) bool { return t.ID == id })
}

func indexOfSubject(open []marotte.TabSubject, kind marotte.TabKind, ref string) int {
	return slices.IndexFunc(open, func(t marotte.TabSubject) bool { return t.Kind == kind && t.Ref == ref })
}
