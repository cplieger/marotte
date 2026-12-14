package agent

// Every terminal step of the per-chat turn lifecycle goes through finalizeTurn.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/turnlog"
	"github.com/cplieger/marotte/internal/wirenum"
)

// turnState is the per-chat turn state machine.
type turnState int

const (
	turnIdle turnState = iota
	turnOpen
	// turnFinalizing IS the exclusion: an operation that finds it WAITS, so a
	// finalize's persistence and broadcast need no held lock.
	turnFinalizing
)

// errTurnSlotHeld is openTurn's refusal when the slot the source needs is held: a
// prompt while one is still owed its bracket, or any other source over an open turn.
var errTurnSlotHeld = errors.New("the chat's turn slot is held")

// activeTurn is everything true of one turn, whoever opened it. ID, Seq, Chat, Opened, Source, Log and done are
// written once at open and read lock-free; the rest are guarded by the owning chatLifecycle's mutex. Log guards itself.
type activeTurn struct {
	// Opened is when the turn began, and the only source of its elapsed time.
	Opened time.Time
	// reapStallUntil is when an engine stall stops deferring this turn's compaction reap; zero outside a stall.
	reapStallUntil time.Time
	// reapChainAt is when this turn's compaction-reap chain began; only a tool started at or after it extends the budget.
	reapChainAt time.Time
	// closeFacts are the close's facts the run list reads at finish (runList.turnClosed); nil reads as a broken close.
	closeFacts *listClose
	// Log is this turn's accumulator over the chat's entry log, so one turn's open
	// lane cannot extend the next turn's entry.
	Log *turnlog.Turn
	// cancel trips this turn's own prompt call, from startTurn until endPromptCall; nil for a turn with none (KAS's).
	cancel    context.CancelCauseFunc
	reapTimer *time.Timer
	// done is closed once, at finalize.
	done chan struct{}
	// lc is the owning lifecycle, carried rather than re-resolved: after a close, the chat's lifecycle by id is
	// another life's or none.
	lc *chatLifecycle
	// opened is the turn_open entry as written, which the turn_opened frame carries.
	opened *marotte.Entry
	// caller is the opening prompt's caller, nil for a turn no prompt opened or the user's.
	caller *marotte.Caller
	// graceTimer is a stop's budget on this turn's call (armCallGraceLocked).
	graceTimer *time.Timer
	// messageID and resends are the turn's prompt id and the unread steer keys it carries, set at openTurn: the ids
	// a close's confirmation may name the turn by (closeWork).
	messageID string
	// ID is the turn_open entry's id: every handle on the turn.
	ID string
	// Model is the model answering, stamped at startTurn for a prompt and at open
	// for every other source.
	Model string
	Chat  marotte.ChatID
	// Interrupt is the first cause claimed for this turn.
	Interrupt marotte.InterruptCause
	// statusDesc is the description declared during this turn, the agent_finished push body. On the turn: the chat's copy outlives turns.
	statusDesc string
	// kasTurn is KAS's id for a wire turn, from its bracket or the content that opened it; "" when none named one.
	kasTurn string
	// openStop is why the turn is stopped as it opens (stopAtOpen), "" for none: chainStopReason for a wake whose run
	// was launched at rule.MaxDepth or deeper, pausedStopReason for kiro-cli's own turn on a paused Bot.
	openStop string
	// result is immutable once done is closed.
	result  marotte.TurnResult
	resends []string
	// openRev is the liveness revision this turn's open minted, which its turn_opened states (announceTurnOpened).
	openRev      marotte.LiveRev
	reapArmedSeq uint64
	// idleArms counts KAS's idle reports that armed this turn's idle close (WireTurnActivity); an expiry carrying an
	// older count, or arriving after kasIdle cleared, must not act.
	idleArms     uint64
	reapArmedGen uint64
	// reapArmID names the newest reap arm; an expiry carrying an older id is a stale
	// timer whose Stop lost the race and must not act.
	reapArmID uint64
	// admission is the reservation a prompt-class turn opened under (openLocked), zero for none.
	admission uint64
	// NeedSeq is the read-loop position of the session/prompt response a local settle must wait for; zero means none waiting.
	NeedSeq uint64
	// sendStops is the chat's stopCount when the gate let this turn's prompt through; the gate refuses a later attempt
	// once it moved, so it stays the first attempt's, and each attempt's write commit refuses once it moves.
	sendStops uint64
	// Seq is the chat's open sequence, stamped at open and never persisted: the
	// registry's own order, distinct from the transcript's n.
	Seq uint64
	// askMark is where the sign-in's ask book stood when the turn opened (signInAsks.refusalFor).
	askMark uint64
	// holds is how many completion handles are outstanding, and what bounds
	// retention: a result a waiter still holds a handle for is never evicted.
	holds  int
	Source marotte.TurnOpenSource
	// acked is whether a wire turn_start bound to this turn: for an acknowledgeable source, one echoing its id as the tag.
	acked bool
	// bracketed is whether a wire turn_start opened or adopted this wire turn, so its turn_end is owed; a fold opens
	// one with no bracket, which may never close, and admission must not refuse a prompt beside it (bracketedWireLocked).
	bracketed bool
	// kasIdle is whether KAS's newest activity report since this turn opened said no turn runs.
	kasIdle bool
	// sent is whether the send gate let this prompt-class turn's session/prompt go at least once (markSentLocked); a
	// write commit may still refuse each frame (sendCommitLocked).
	sent bool
	// stopped is whether the reader's stop keeps this unsent prompt from being sent (ArmStopGrace).
	stopped bool
	// finalizing is whether a closer holds this turn's claim: a second claim and a
	// fold both treat a finalizing turn as absent.
	finalizing bool
	// unattended is whether nobody watches the turn (startsUnattended) and no user steer has reached it since: the
	// Bot turn floor answers its asks (permissionWithBotFloor).
	unattended bool
	// automatic is startsUnattended at open, kept through a steer: the turn is still the one nobody started by hand,
	// so its clean end notifies under bot_rule.
	automatic bool
}

type chatLifecycle struct {
	// gateAt is when armGateLocked runs the taker again: the model gate opens then for a gated entry it held.
	gateAt time.Time
	// compactedAt is when kiro-cli last compacted the chat, the resendCompact remedy (remediedSince).
	compactedAt time.Time
	// gateContinue is the id of the list's continue last put in the model gate's queue; empty for none.
	gateContinue string
	// ctx is the life's: cancelled with marotte.ErrChatClosedDuringCall when the life ends, and every wait of the
	// life's work selects on it.
	ctx   context.Context
	steps map[string]struct{}
	// role holds a Bot chat's session on its role; only keepRoleLocked changes it.
	role botRoleKeeper
	// reloadFor is the entry a reload is marked for (markReload), so a later generation never inherits the mark.
	reloadFor *sharedBridge
	// call is the sent prompt whose session/prompt is unanswered, from its send to endPromptCall; it outlives the
	// turn when a later turn_start closed it. One: the admission reservation serializes calls.
	call *activeTurn
	// stops holds the send hold of each stop in progress, by token (requestStop).
	stops map[uint64]struct{}
	// retained holds finalized turns whose handles are not all released, so a waiter can read a result after the chat moved on.
	retained map[string]*activeTurn
	// fwdExits holds, per forward generation still running, the channel its
	// goroutine closes on exit.
	fwdExits map[uint64]chan struct{}
	// leaseCuts holds each running session lease's cancel, by leaseSeq token (beginLease).
	leaseCuts map[uint64]context.CancelCauseFunc
	// ask is the chat's one pending close and closing its one granted close (session_close_owner.go).
	ask     *closeAsk
	closing *closeGrant
	// quiet is closed once the life ended and none of its work runs (turn_life.go).
	quiet chan struct{}
	// tails, steps, opens and wakes are the hold records of holdTail, holdStep, holdOpen and holdWake. opens maps
	// each open id to its door's opener token (0 for a non-prompt door); it is outside work, so quiet never waits on it.
	tails map[uint64]struct{}
	// reg is the registry the life belongs to, whose reservations and effects host the run list uses.
	reg *turnRegistry
	// pending is the prompt-class turn awaiting its wire bracket, usually own
	// itself. One rather than a queue: admission serializes prompt-class sources.
	pending *activeTurn
	// endIdle is the idle statement the life's end owes, published by forget; nil when the life ended idle.
	endIdle *marotte.LiveRev
	// own is the chat's own open turn that frames fold into; at most one.
	own    *activeTurn
	opens  map[uint64]uint64
	cancel context.CancelCauseFunc
	// changed is closed and replaced on every state change, under mu. A channel, not a Cond, which would re-take the
	// lock the finalize needs.
	changed chan struct{}
	wakes   map[string]*time.Timer
	// closedIDs are the ids of the life's newest finished turns, a ring at closedAt: a prompt's reply settles right
	// after its turn closed, and its wait must stay in the life that turn belonged to (awaitClosePosition).
	closedIDs [recentCloses]string
	// admissionMessage is the prompt message id of the held reservation, "" for none.
	admissionMessage string
	// compactPress is the reader's Compact call running on the chat, nil for none (compactPresses); it sets
	// Chat.Compacting (setMark).
	compactPress *compactCall
	chatID       marotte.ChatID
	// runFinal is the list the life's end left, owed to the record once the ending caller released its locks
	// (writeFinalRun); runWritten is the record version this life last wrote.
	runFinal []marotte.RunEntry
	// runSteers are the steers the life's end took off the list (takeEndedSteers).
	runSteers []marotte.RunEntry
	// attentionLost is the attention entries the life's end took off the list, for writeFinalRun to hand on.
	attentionLost []string
	// run is the chat's one ordered list of what runs next (run_list.go); only its advance takes an entry.
	run runList
	// work counts the life's running goroutines by kind (beginWork).
	work [workKinds]int
	// kas is KAS's execution state for the chat's session; only kasStepLocked changes it.
	kas kasExec
	// leaseSeq is the last token beginLease issued; tokens start at 1. openSeq is the last open id holdOpenLocked issued.
	leaseSeq   uint64
	runWritten uint64
	// admission names the held reservation, re-minted by each reserveLocked.
	admission uint64
	// observedSeq is the read loop position the FOLDER has reached. Advanced for
	// every frame consumed, not only the ones that touch a turn — see observe.
	observedSeq uint64
	// fwdGen names the attached forward goroutine, registry-wide (turnRegistry.fwdGens): a new bridge restarts its
	// sequence at zero, so positions compare only within a generation.
	fwdGen uint64
	// reservedSource is who holds the admission slot while reserved; the reservation is not a Turn.
	reservedSource marotte.TurnOpenSource
	// closedAt counts the writes to closedIDs; modulo recentCloses it is the next slot.
	closedAt int
	// stamp is the gate stamp that created the life; every reservation carries it.
	stamp uint64
	state turnState
	// stopSeq is nextSeq when a stop was last requested: every turn at or below it was open then. Zero is no stop.
	stopSeq uint64
	// rev is the liveness revision this life last minted (mintLocked), 0 for none.
	rev uint64
	// nextSeq is the open sequence the newest record took; openLocked increments it
	// before assigning, so the next record takes nextSeq+1.
	nextSeq uint64
	openSeq uint64
	// epoch names this lifecycle among the chat's; a fence from another epoch never holds. Re-minted when the life
	// ends, so a surviving drain opens nothing.
	epoch uint64
	// closeRefusals counts closes the life's session refused, leaving it open (noteCloseRefused).
	closeRefusals uint64
	// stopCount counts requestStop calls; atomic so a send's write commit reads it under the engine's write lock
	// without mu (sendCommitLocked).
	stopCount atomic.Uint64
	mu        sync.Mutex
	// factsMu pairs each take of the steer record's facts with its apply to run (bridgeCoordinator.endsApplied).
	factsMu sync.Mutex
	// markMu serializes Chat.Compacting's writes, so the last one reflects the last change (setMark).
	markMu sync.Mutex
	// closer is whether a closer goroutine runs for this life; only the request that set it starts one (askClose).
	closer bool
	// ended is set once, when the life ends (endLifeLocked); an ended life admits nothing.
	ended bool
	// admissionOpened is whether a turn opened under the held reservation.
	admissionOpened bool
	// reserved is whether the admission slot is held.
	reserved bool
	// inFrame is whether the forward goroutine is consuming a frame (beginFrame to observe).
	inFrame bool
	// stopCause is the cause of the stops stopSeq records (requestStop decides it).
	stopCause    marotte.TurnStopCause
	runFinalOwed bool
	// forwardGone is whether the attached forward goroutine has exited, so a settle
	// waiting on a position that can no longer advance stops waiting.
	forwardGone bool
	// gatePark is whether a goroutine waits out a held close to run the list's taker again (parkGateLocked).
	gatePark bool
	// summaryRunning is kiro-cli's own summary between its running frame and its outcome; it sets Chat.Compacting
	// (setMark).
	summaryRunning bool
}

// turnRegistry holds one lifecycle per chat. Lock order registry.mu -> lifecycle.mu -> chat store: opens and
// closers append under the lifecycle mutex, so log and registry agree.
type turnRegistry struct {
	// gates is the life gate every creation of a chat's life state and every reservation checks.
	gates *chatGates
	// lifeParent is the context every life's is a child of: the runtime's lifetime. Nil is context.Background.
	lifeParent context.Context
	chats      map[marotte.ChatID]*chatLifecycle
	// ending holds each dropped life's turn fact release in flight, closed once it is done: no new life at the id is
	// created before, or the release would delete the fact the new life holds.
	ending map[marotte.ChatID]chan struct{}
	// steps is every chat's open hosted step turns (holdStep), which a lifecycle created later starts from.
	steps map[marotte.ChatID]map[string]struct{}
	// records writes the chat's turn keep fact; required by newTurnRegistry.
	records turnRecords
	// runHost carries out what the chats' run lists owe outside them; nil carries out nothing. Set once at construction.
	runHost runEffectsHost
	// gate spaces the turns marotte starts on its own under the account's model rate limit, for every chat.
	gate *modelGate
	// account is the account a prompt would run under now (signinLink.account); nil checks none. Set once at
	// construction.
	account func() resendAccount
	// onIdle runs, with no lock held, each time a chat leaves its last open turn or admission: an engine restart
	// pending on quiescence re-checks there, and so does the chat's release check. Set once at construction.
	onIdle func(marotte.ChatID, marotte.LiveRev)
	// claimHook runs just before a named claim's section and each send-gate section; nil in production. A test sets
	// it before driving the frames, closers or prompt that read it.
	claimHook func()
	// openHook runs at the top of openTurn, before its section; nil in production, set as claimHook is.
	openHook func()
	// rules is the rule engine's turn taps (Runtime.SetRuleEngine); nil taps nothing. Set before the runtime serves.
	rules ruleTaps
	// tailHook runs in a close tail just before its end (ended false), where the run list takes what runs next, and
	// again once a live life's tail ended (ended true); nil in production, set as claimHook is.
	tailHook func(chatID marotte.ChatID, ended bool)
	// sendRole runs a Bot role keeper's claimed set_mode (chatLifecycle.sendRoleLocked); nil claims none. Set once at
	// construction.
	sendRole roleSender
	// spawnRole starts sendRole's work unless Shutdown began, reporting whether it did; nil claims none. Set with
	// sendRole.
	spawnRole func(work func()) bool
	// closerHook runs in a chat's closer once it took a grant, before its re-check; nil in production, set as
	// claimHook is.
	closerHook func(marotte.ChatID)
	// openReleaseHook runs at the top of an open hold's release func, with the door's opener token; nil in
	// production, set as claimHook is.
	openReleaseHook func(chatID marotte.ChatID, opener uint64)
	// busyWalkHook runs in busyState after it read its floor, before its walk; nil in production, set as claimHook is.
	busyWalkHook func()
	// revEpoch names this process's liveness revisions: a new process starts revs again under another epoch.
	revEpoch string
	epochs   atomic.Uint64
	// revs mints the liveness revisions of every chat (mintLocked).
	revs atomic.Uint64
	// admissions mints reservation tokens registry-wide, so a release clears its own slot and no later life's.
	admissions atomic.Uint64
	// tailSeq mints close-tail tokens registry-wide, so a token never names another life's tail.
	tailSeq atomic.Uint64
	fwdGens atomic.Uint64
	// stopTokens mints each stop's send-hold token.
	stopTokens atomic.Uint64
	// offerTokens mints each steer offer's token (orderFacts.newOffer).
	offerTokens atomic.Uint64
	mu          sync.Mutex
}

// turnRecords is the chat store as the turn registry writes the turn keep fact: held with the reservation, released
// at the lifecycle's idle transition, both under the lifecycle mutex (lock order lifecycle.mu -> chat record lock).
type turnRecords interface {
	HoldTurn(ctx context.Context, chatID marotte.ChatID) error
	EndTurn(ctx context.Context, chatID marotte.ChatID) (announce bool)
	AnnounceHeader(ctx context.Context, chatID marotte.ChatID)
}

var _ turnRecords = (*chat.Store)(nil)

// newTurnRegistry builds a registry whose lives are children of context.Background until lifeParent is set. It
// panics on a nil records: a registry that cannot write the turn fact would admit prompts the retention purge cannot
// see.
func newTurnRegistry(records turnRecords) *turnRegistry {
	if records == nil {
		panic("agent: newTurnRegistry needs the chat store's turn keep writes")
	}
	var epoch [8]byte
	_, _ = rand.Read(epoch[:])
	return &turnRegistry{
		chats: make(map[marotte.ChatID]*chatLifecycle), gates: newChatGates(), records: records, gate: newModelGate(),
		revEpoch: hex.EncodeToString(epoch[:]),
	}
}

// lifecycleAt returns chatID's live lifecycle, creating it, for a caller whose intent began at stamp. It waits while
// a close of the chat is held (bounded by ctx) and answers marotte.ErrChatClosedDuringCall once a close committed
// after stamp. It is the only creation of a chat's lifecycle besides lifecycleForRun.
func (r *turnRegistry) lifecycleAt(ctx context.Context, chatID marotte.ChatID, stamp uint64) (*chatLifecycle, error) {
	for {
		lc, wait, err := r.admitLife(chatID, stamp)
		if lc != nil || err != nil {
			return lc, err
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// admitLife is one gated look at chatID's lifecycle: the lifecycle, or the hold to wait on, or the refusal. An ended
// lifecycle is never handed out.
func (r *turnRegistry) admitLife(chatID marotte.ChatID, stamp uint64) (*chatLifecycle, <-chan struct{}, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch v, idle := r.gates.admit(chatID, stamp); v {
	case gateClosedSince:
		return nil, nil, marotte.ErrChatClosedDuringCall
	case gateWait:
		return nil, idle, nil
	case gateAdmitted:
	}
	lc, ok := r.chats[chatID]
	if !ok {
		if done, releasing := r.ending[chatID]; releasing {
			return nil, done, nil
		}
		lc = r.newLifecycle(chatID, stamp)
		r.chats[chatID] = lc
		return lc, nil, nil
	}
	if lc.endedNow() {
		return nil, nil, marotte.ErrChatClosedDuringCall
	}
	return lc, nil, nil
}

// lifecycleForRun returns or creates a run chat's lifecycle. A run chat is never held by a close, so it takes no
// stamp; a chat id reaching it is a wiring error.
func (r *turnRegistry) lifecycleForRun(chatID marotte.ChatID) *chatLifecycle {
	if !marotte.IsRunHostChat(chatID) {
		panic("lifecycleForRun: " + string(chatID) + " is not a run chat")
	}
	for {
		r.mu.Lock()
		lc, ok := r.chats[chatID]
		done, releasing := r.ending[chatID]
		if !ok && !releasing {
			lc = r.newLifecycle(chatID, 0)
			r.chats[chatID] = lc
		}
		r.mu.Unlock()
		if !releasing || ok {
			return lc
		}
		<-done
	}
}

// fenceHoldsLocked reports whether no turn opened on this lifecycle after the one
// the fence names. The zero fence is unfenced. Caller holds mu.
func (lc *chatLifecycle) fenceHoldsLocked(f command.TurnFence) bool {
	return f.Epoch == 0 || (lc.epoch == f.Epoch && lc.nextSeq <= f.Seq)
}

func fenceOf(t *activeTurn) command.TurnFence {
	t.lc.mu.Lock()
	defer t.lc.mu.Unlock()
	return command.TurnFence{Epoch: t.lc.epoch, Seq: t.Seq}
}

// refence re-mints the chat's lifecycle epoch, so every earlier fence stops holding, ending no life.
func (r *turnRegistry) refence(chatID marotte.ChatID) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return
	}
	lc.mu.Lock()
	lc.epoch = r.epochs.Add(1)
	lc.wakeLocked()
	lc.mu.Unlock()
}

// lookup returns the chat's lifecycle without creating one.
func (r *turnRegistry) lookup(chatID marotte.ChatID) (*chatLifecycle, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	lc, ok := r.chats[chatID]
	return lc, ok
}

// forget drops a chat's lifecycle, ending its life. An open turn keeps the dropped one through its own lc, so an
// in-flight finalize publishes where its waiters park.
func (r *turnRegistry) forget(chatID marotte.ChatID) {
	r.mu.Lock()
	lc, ok := r.chats[chatID]
	var end func()
	if ok {
		delete(r.chats, chatID)
		lc.mu.Lock()
		lc.endLifeLocked(r.mintEpoch)
		end = r.takeEndIdleLocked(lc)
		lc.mu.Unlock()
	}
	r.mu.Unlock()
	if ok {
		lc.writeFinalRun()
		end()
	}
}

// takeEndIdleLocked takes the idle statement an ended, dropped life owes, returning what releases its turn fact and
// then reports the edge, run with no lock held: the release, a header write, would stall every chat's lookup under
// r.mu. No new life at the id is created until the release is done (ending). Caller holds r.mu and lc.mu.
func (r *turnRegistry) takeEndIdleLocked(lc *chatLifecycle) func() {
	end := lc.endIdle
	lc.endIdle = nil
	if end == nil {
		return func() {}
	}
	done := make(chan struct{})
	if r.ending == nil {
		r.ending = make(map[marotte.ChatID]chan struct{})
	}
	r.ending[lc.chatID] = done
	return func() {
		announce := r.records.EndTurn(context.Background(), lc.chatID)
		r.mu.Lock()
		delete(r.ending, lc.chatID)
		r.mu.Unlock()
		close(done)
		r.idle(lc.chatID, announce, *end)
	}
}

// forgetIfIdle is forget for a lifecycle with no own, pending or reserved turn: a run chat's forward forgets its
// chat this way, so a closer still owed its turn close forgets it after.
func (r *turnRegistry) forgetIfIdle(chatID marotte.ChatID) {
	r.mu.Lock()
	lc, ok := r.chats[chatID]
	end := func() {}
	if ok {
		lc.mu.Lock()
		if lc.liveLockedState() || lc.run.liveLen() > 0 {
			ok = false
		} else {
			delete(r.chats, chatID)
			lc.endLifeLocked(r.mintEpoch)
			end = r.takeEndIdleLocked(lc)
		}
		lc.mu.Unlock()
	}
	r.mu.Unlock()
	if ok {
		lc.writeFinalRun()
		end()
	}
}

// wakeLocked wakes every waiter without moving the state. It decides the pending close first: every hold release
// changes state through here, so no release can skip the decision. Caller holds mu.
func (lc *chatLifecycle) wakeLocked() {
	lc.decideLocked()
	lc.advanceLocked()
	lc.feedRoleIdleLocked()
	close(lc.changed)
	lc.changed = make(chan struct{})
}

// setStateLocked moves the state and wakes every waiter. Caller holds mu.
func (lc *chatLifecycle) setStateLocked(s turnState) {
	lc.state = s
	lc.wakeLocked()
}

// awaitNotFinalizing blocks while the own turn finalizes and returns with mu held, or false (released) when ctx
// died. The next own turn is unobservable until the previous one's effects completed.
func (lc *chatLifecycle) awaitNotFinalizing(ctx context.Context) bool {
	lc.mu.Lock()
	for lc.state == turnFinalizing {
		changed := lc.changed
		lc.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
		lc.mu.Lock()
	}
	return true
}

// openLocked records a turn whose turn_open the caller just appended: prompt-class to pending (and own when own is
// nil), every other source to own. from is the opening prompt's caller, nil for none. Caller holds mu and checked the
// slot.
func (lc *chatLifecycle) openLocked(
	chatID marotte.ChatID, opened *marotte.Entry, source marotte.TurnOpenSource, model string, log *turnlog.Turn, from *marotte.Caller,
) *activeTurn {
	return lc.openTurnLocked(chatID, opened, source, model, log, false, from)
}

// openTurnLocked is openLocked for a wire turn whose bracket is known (bracketed): the run list places the open in
// the same section, before the wake runs its taker.
func (lc *chatLifecycle) openTurnLocked(
	chatID marotte.ChatID, opened *marotte.Entry, source marotte.TurnOpenSource, model string, log *turnlog.Turn, bracketed bool,
	from *marotte.Caller,
) *activeTurn {
	lc.nextSeq++
	t := &activeTurn{
		Opened: time.Now(),
		Model:  model,
		Chat:   chatID,
		opened: opened,
		ID:     opened.ID,
		Seq:    lc.nextSeq,
		Log:    log,
		Source: source,
		caller: from,
		done:   make(chan struct{}),
		lc:     lc,
	}
	if source.Acknowledgeable() {
		if lc.reserved {
			t.admission = lc.admission
			lc.admissionOpened = true
		}
		own := lc.own
		if own == nil {
			own = t
		}
		t.openRev, _ = lc.setLiveLocked(own, t, lc.reserved)
	} else {
		t.openRev, _ = lc.setLiveLocked(t, lc.pending, lc.reserved)
	}
	wake := false
	if source == marotte.TurnSourceWireTurnStart {
		t.bracketed = bracketed
		wake = lc.takeWakeLocked()
	}
	of := openFacts{at: t.Opened, turnID: t.ID, admission: t.admission, seq: t.Seq, bracketed: bracketed}
	of.wire = source == marotte.TurnSourceWireTurnStart
	if (of.wire || source.Acknowledgeable()) && !lc.run.turnOpened(of) {
		slog.Debug("run list: a turn opened that no entry was taken for", "chat_id", chatID, "turn", t.ID)
	}
	lc.setStateLocked(turnOpen)
	leaseDepth := 0
	if lc.reg != nil && lc.reg.rules != nil {
		leaseDepth = lc.reg.rules.TurnOpened(chatID, t.ID, source, from, wake)
	}
	t.automatic = startsUnattended(from, wake, leaseDepth)
	t.unattended = t.automatic
	switch {
	case leaseDepth >= rule.MaxDepth:
		t.openStop = chainStopReason
	case source == marotte.TurnSourceWireTurnStart && lc.run.botPaused && !lc.userCallLocked():
		t.openStop = pausedStopReason
	}
	return t
}

// userCallLocked reports the user's own session/prompt still unanswered. A wire turn opening then is kiro-cli's
// continuation of that prompt for steering it left unread, which is part of the user's send. Caller holds mu.
func (lc *chatLifecycle) userCallLocked() bool {
	return lc.call != nil && lc.call.caller == nil
}

// awaitsSend reports a prompt-class turn whose session/prompt has not gone out: KAS cannot be running it, so no
// wire frame binds, folds into or ends it, and KAS's frames open a wire turn of their own.
func (t *activeTurn) awaitsSend() bool { return t.Source.Acknowledgeable() && !t.sent }

// sendStep is the send gate's verdict on an admitted prompt's turn (markSentLocked).
type sendStep int

const (
	sendWait       sendStep = iota // KAS reports a run, a frame is mid-fold, a stop holds sends, or another turn holds own
	sendNow                        // t owns the chat and is marked sent
	sendCloseFold                  // own was a fold-opened wire turn, now claimed; the caller closes it, then asks again
	sendStopped                    // the reader's stop keeps t unsent, or keeps a later attempt of it unwritten
	sendRoleFailed                 // a Bot's session did not take its role back, so t is refused unsent (botRoleKeeper)
	sendRoleCut                    // a Bot's role keeper let its session go, so t is refused unsent to be sent again
)

// markSentLocked lets t's send through only once t owns the chat (caller holds mu, t live and unclaimed), since t's
// run may stream before its turn_start and those frames fold into own. By own's state, while KAS admits a
// session/prompt, no frame is being consumed (inFrame: it may be folding into own, or parked behind a close and due
// before the send) and no stop's session/cancel is still to go out (stops), a later stop being the write commit's:
//   - nil or t: t takes own and is let through, once a Bot's role keeper lets it (roleSendStepLocked).
//   - a fold-opened wire turn: no turn_end is owed for it, so it is claimed here, in the section that read the
//     verdict's state, and returned for the caller to close (sendCloseFold).
//   - anything else, or a turn another closer claimed: wait for its close.
func (lc *chatLifecycle) markSentLocked(t *activeTurn) (sendStep, *activeTurn) {
	o := lc.own
	switch {
	case t.stopped, t.sent && lc.stopCount.Load() != t.sendStops:
		return sendStopped, nil
	case !lc.kas.may().admit, lc.inFrame, len(lc.stops) > 0:
		return sendWait, nil
	case (o == nil || o == t) && lc.roleSendStepLocked() != sendNow:
		return lc.roleSendStepLocked(), nil
	case o == nil || o == t:
		t.sendStops = lc.stopCount.Load()
		t.sent = true
		lc.call = t
		lc.run.turnSent(t.ID)
		if o == nil {
			lc.setLiveLocked(t, lc.pending, lc.reserved)
			lc.setStateLocked(turnOpen)
		}
		return sendNow, nil
	// The source check is defensive: t's reservation keeps every other source from opening.
	case o.Source == marotte.TurnSourceWireTurnStart && !o.bracketed && lc.claimIfLocked(o, nil):
		return sendCloseFold, o
	default:
		return sendWait, nil
	}
}

// slotFreeLocked reports whether source may open now: an acknowledgeable source needs no pending turn owed its
// bracket, any other needs own free. Caller holds mu.
func (lc *chatLifecycle) slotFreeLocked(source marotte.TurnOpenSource) bool {
	if source.Acknowledgeable() {
		return lc.pending == nil
	}
	return lc.own == nil
}

// claimBound claims, for a turn_end, the chat's own open turn unless it is a prompt its turn_start has not bound
// (not acked); false then, when none is open, or when it is already claimed. First-wins. An end cannot be safely
// attributed to an unacknowledged prompt: claiming it could retire the prompt's words before KAS reads them, and
// the prompt's own session/prompt response stays its closer.
func (r *turnRegistry) claimBound(ctx context.Context, chatID marotte.ChatID) (*activeTurn, bool) {
	lc, ok := r.lookup(chatID)
	if !ok || !lc.awaitNotFinalizing(ctx) {
		return nil, false
	}
	defer lc.mu.Unlock()
	t := lc.own
	if t == nil || !t.acked || !lc.claimIfLocked(t, nil) {
		return nil, false
	}
	return t, true
}

// claimRule is what a named claim checks beyond liveness, and what it starts.
type claimRule struct {
	// valid is the closer's own predicate, evaluated in the claim's section (claimIfLocked); nil for none.
	valid func(lc *chatLifecycle, t *activeTurn) bool
	// graceClose marks the claimed turn's close as marotte's cancel grace (claimTurn).
	graceClose bool
}

// claimTurn claims one named turn for finalizing, false when not live or when cr's predicate no longer holds.
// Id-scoped: a closer armed for turn N is harmless after N+1 opened, and reaches a pending turn that is no longer
// own. When cr's graceClose marks the claimed turn's close as marotte's cancel grace, the KAS hold starts in the
// same section, whatever KAS last reported: the claim lifts bracketedWireLocked's refusal, and KAS's report of the
// cancelled run may still be in flight. kasTransitions owns what the hold then permits.
func (r *turnRegistry) claimTurn(ctx context.Context, chatID marotte.ChatID, turnID string, cr *claimRule) (*activeTurn, bool) {
	if r.claimHook != nil {
		r.claimHook()
	}
	// lookup: a timer closer outliving forget must not mint an empty lifecycle for the chat.
	lc, ok := r.lookup(chatID)
	if !ok || !lc.awaitNotFinalizing(ctx) {
		return nil, false
	}
	defer lc.mu.Unlock()
	if cr == nil {
		cr = &claimRule{}
	}
	t := lc.liveLocked(turnID)
	if t == nil || !lc.claimIfLocked(t, cr.valid) {
		return nil, false
	}
	if cr.graceClose {
		lc.kasStepLocked(kasGraceClaim, t.Seq)
	}
	return t, true
}

// claimIfLocked claims t when it is unclaimed and valid (nil for none) holds, in one section with the reads valid
// makes: every closer decides and claims here, so no frame between its decision and its claim can stale the
// decision. Caller holds mu, t live.
func (lc *chatLifecycle) claimIfLocked(t *activeTurn, valid func(*chatLifecycle, *activeTurn) bool) bool {
	if t.finalizing || (valid != nil && !valid(lc, t)) {
		return false
	}
	lc.stopReapLocked(t)
	t.finalizing = true
	if lc.own == t {
		lc.setStateLocked(turnFinalizing)
	} else {
		lc.wakeLocked()
	}
	return true
}

// liveLocked finds an OPEN record by id, own or pending, nil otherwise. Caller
// holds mu.
func (lc *chatLifecycle) liveLocked(turnID string) *activeTurn {
	if lc.own != nil && lc.own.ID == turnID {
		return lc.own
	}
	if lc.pending != nil && lc.pending.ID == turnID {
		return lc.pending
	}
	return nil
}

// closeWork is the chat's turns a close stops: each non-finalizing open turn, and a reservation whose turn has not
// opened unless it is a drain's (its row or steers are named on their own until the turn opens).
func (r *turnRegistry) closeWork(chatID marotte.ChatID) []command.CloseTurn {
	lc, ok := r.lookup(chatID)
	if !ok {
		return nil
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	var out []command.CloseTurn
	turns := []*activeTurn{lc.own}
	if lc.pending != lc.own {
		turns = append(turns, lc.pending)
	}
	for _, t := range turns {
		if t == nil || t.finalizing {
			continue
		}
		item := command.CloseTurn{ID: t.ID, MessageID: t.messageID, Resends: t.resends}
		if t.admission != 0 {
			item.Admission = command.AdmissionID(t.admission)
		}
		out = append(out, item)
	}
	if e := lc.run.byToken(lc.admission); lc.reserved && !lc.admissionOpened && e != nil && e.submitter {
		out = append(out, command.CloseTurn{MessageID: lc.admissionMessage, Admission: command.AdmissionID(lc.admission)})
	}
	return out
}

// finish publishes a claimed turn's result and returns the chat to idle: result stored and done closed before the
// state moves. It publishes on the turn's own lifecycle, which a forgotten chat would otherwise strand.
func (r *turnRegistry) finish(t *activeTurn, result *marotte.TurnResult) {
	lc := t.lc
	lc.mu.Lock()
	idle, rev := lc.finishLocked(t, result)
	announce := idle && r.records.EndTurn(context.Background(), t.Chat)
	lc.mu.Unlock()
	if idle {
		r.idle(t.Chat, announce, rev)
	}
}

// idle reports a chat that left its last open turn or admission, after its caller released the turn fact under the
// lifecycle mutex: released after the unlock, it could delete the fact the next turn's open just wrote.
func (r *turnRegistry) idle(chatID marotte.ChatID, announce bool, rev marotte.LiveRev) {
	if announce {
		r.records.AnnounceHeader(context.Background(), chatID)
	}
	if r.onIdle != nil {
		r.onIdle(chatID, rev)
	}
}

// recentCloses is how many finished turn ids a life keeps. Turns close one after another on one session, so a reply
// whose turn is older than that many closes has nothing left to order.
const recentCloses = 16

// closedRecentlyLocked reports whether turnID is one of the life's newest finished turns. Caller holds mu.
func (lc *chatLifecycle) closedRecentlyLocked(turnID string) bool {
	return turnID != "" && slices.Contains(lc.closedIDs[:], turnID)
}

// finishLocked is finish under mu, reporting whether the chat is now idle and the revision that says so. An ended
// life reports no idle edge: forget stated its end, and the chat id may name a new life by now.
func (lc *chatLifecycle) finishLocked(t *activeTurn, result *marotte.TurnResult) (bool, marotte.LiveRev) {
	t.result = *result
	t.result.Turn = t.ID
	close(t.done)
	lc.closeRunEntryLocked(t)
	lc.closedIDs[lc.closedAt%recentCloses] = t.ID
	lc.closedAt++
	own, pending := lc.own, lc.pending
	if own == t {
		own = nil
	}
	// Or the next prompt's turn_start binds to this dead turn.
	if pending == t {
		pending = nil
	}
	rev, minted := lc.setLiveLocked(own, pending, lc.reserved)
	if t.holds > 0 {
		if lc.retained == nil {
			lc.retained = make(map[string]*activeTurn)
		}
		lc.retained[t.ID] = t
	}
	// A sent prompt a wire turn took own from is still owed its bracket.
	if lc.own != nil || lc.pending != nil {
		lc.setStateLocked(turnOpen)
		return false, rev
	}
	lc.setStateLocked(turnIdle)
	return minted && !lc.liveLockedState(), rev
}

// turnLocked finds the record for one id, open or retained. Caller holds mu.
func (lc *chatLifecycle) turnLocked(turnID string) *activeTurn {
	if t := lc.liveLocked(turnID); t != nil {
		return t
	}
	return lc.retained[turnID]
}

// finish drops open ones.
func (r *turnRegistry) release(chatID marotte.ChatID, turnID string) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	t := lc.turnLocked(turnID)
	if t == nil {
		return
	}
	t.holds--
	if t.holds <= 0 {
		delete(lc.retained, turnID)
	}
}

// await blocks until the named turn finalized and returns its result, or ErrNoSuchTurn. done is read under mu
// and waited on with mu released, or the waiter blocks its own finalize.
func (r *turnRegistry) await(ctx context.Context, chatID marotte.ChatID, turnID string) (marotte.TurnResult, error) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return marotte.TurnResult{}, marotte.ErrNoSuchTurn
	}
	lc.mu.Lock()
	t := lc.turnLocked(turnID)
	lc.mu.Unlock()
	if t == nil {
		return marotte.TurnResult{}, marotte.ErrNoSuchTurn
	}
	select {
	case <-t.done:
		return t.result, nil
	case <-ctx.Done():
		return marotte.TurnResult{}, ctx.Err()
	}
}

// awaitBound blocks until the named turn's turn_bind is on disk (true) or the turn finalized without one (false),
// or ErrNoSuchTurn.
func (r *turnRegistry) awaitBound(ctx context.Context, chatID marotte.ChatID, turnID string) (bool, error) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return false, marotte.ErrNoSuchTurn
	}
	lc.mu.Lock()
	t := lc.turnLocked(turnID)
	lc.mu.Unlock()
	if t == nil {
		return false, marotte.ErrNoSuchTurn
	}
	var bound <-chan struct{}
	if t.Log != nil {
		bound = t.Log.Bound()
	}
	select {
	case <-bound:
		return true, nil
	case <-t.done:
		// The bind precedes the turn_end that finalizes, but both can be ready here.
		select {
		case <-bound:
			return true, nil
		default:
			return false, nil
		}
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// isOpen reports whether turnID is an open, non-finalizing turn of the chat's lifecycle and that life has not ended.
func (r *turnRegistry) isOpen(chatID marotte.ChatID, turnID string) bool {
	lc, ok := r.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	t := lc.liveLocked(turnID)
	return !lc.ended && t != nil && !t.finalizing
}

// stopCauseAfter is the recorded stop cause (requestStop) when a stop was requested after the named turn opened.
func (r *turnRegistry) stopCauseAfter(chatID marotte.ChatID, turnID string) marotte.TurnStopCause {
	lc, ok := r.lookup(chatID)
	if !ok {
		return marotte.TurnStopNone
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if !lc.stoppedAfterLocked(turnID) {
		return marotte.TurnStopNone
	}
	return lc.stopCause
}

// stoppedAfterLocked reports a stop requested after the named turn (open or retained) opened. Caller holds mu.
func (lc *chatLifecycle) stoppedAfterLocked(turnID string) bool {
	t := lc.turnLocked(turnID)
	return t != nil && t.Seq <= lc.stopSeq
}

// holdsTurn answers the chat whose own or pending slot holds the turn id, for the digest's live_turn lookup (the ref names no chat).
func (r *turnRegistry) holdsTurn(turnID string) (marotte.ChatID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for chatID, lc := range r.chats {
		lc.mu.Lock()
		held := (lc.own != nil && lc.own.ID == turnID) || (lc.pending != nil && lc.pending.ID == turnID)
		lc.mu.Unlock()
		if held {
			return chatID, true
		}
	}
	return "", false
}

// currentTurn reports which turn the chat's activity belongs to (own, open or finalizing): a finalizing turn
// still spawned its processes.
func (r *turnRegistry) currentTurn(chatID marotte.ChatID) (string, bool) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return "", false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.own == nil {
		return "", false
	}
	return lc.own.ID, true
}

// live reports whether the reader must treat the chat as running: own, pending, or a held admission slot.
// Finalizing counts. Through lookup: an HTTP read path.
func (r *turnRegistry) live(chatID marotte.ChatID) bool {
	lc, ok := r.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return lc.liveLockedState()
}

// kasAllowsSessionCall reports whether KAS's state lets a model switch reach the session now (kasPermits). Through
// lookup: a command's read path.
func (r *turnRegistry) kasAllowsSessionCall(chatID marotte.ChatID) bool {
	lc, ok := r.lookup(chatID)
	if !ok {
		return true
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return lc.kas.may().sessionCall
}

// kasStepLocked applies one input to the chat's KAS state, waking every waiter when it changed. Caller holds mu.
func (lc *chatLifecycle) kasStepLocked(in kasInput, seq uint64) {
	changed, _ := lc.kas.step(in, seq)
	if changed {
		lc.wakeLocked()
	}
}

// liveLockedState is live's predicate, spelled once. Caller holds mu.
func (lc *chatLifecycle) liveLockedState() bool {
	return lc.own != nil || lc.pending != nil || lc.reserved
}

// setLiveLocked is the one writer of own, pending and reserved. It mints the revision that states the result, false
// (and the zero revision) on an ended life, whose end already stated it idle. Caller holds mu.
func (lc *chatLifecycle) setLiveLocked(own, pending *activeTurn, reserved bool) (marotte.LiveRev, bool) {
	lc.own, lc.pending, lc.reserved = own, pending, reserved
	if lc.ended {
		return marotte.LiveRev{}, false
	}
	return lc.mintLocked(), true
}

// mintLocked advances the registry's revision counter for this chat. Caller holds mu.
func (lc *chatLifecycle) mintLocked() marotte.LiveRev {
	lc.rev = lc.reg.revs.Add(1)
	return marotte.LiveRev{Epoch: lc.reg.revEpoch, N: wirenum.CounterOf(lc.rev)}
}

// stateLocked is what this life states about the chat now: an ended life is idle at its end. Caller holds mu.
func (lc *chatLifecycle) stateLocked() (live bool, rev uint64) {
	return !lc.ended && lc.liveLockedState(), lc.rev
}

// chatRev is chatID's own liveness revision, which rises at each of its liveness decisions; 0 with no lifecycle.
func (r *turnRegistry) chatRev(chatID marotte.ChatID) uint64 {
	lc, ok := r.lookup(chatID)
	if !ok {
		return 0
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	_, rev := lc.stateLocked()
	return rev
}

// liveAt is the page's liveness: the statement and its revision. The counter is read before the lookup, so a chat
// with no lifecycle is idle at it, and an idle chat at the later of its last mint and that read.
func (r *turnRegistry) liveAt(chatID marotte.ChatID) (bool, marotte.LiveRev) {
	c := r.revs.Load()
	lc, ok := r.lookup(chatID)
	if !ok {
		return false, marotte.LiveRev{Epoch: r.revEpoch, N: wirenum.CounterOf(c)}
	}
	lc.mu.Lock()
	live, rev := lc.stateLocked()
	lc.mu.Unlock()
	if !live {
		rev = max(rev, c)
	}
	return live, marotte.LiveRev{Epoch: r.revEpoch, N: wirenum.CounterOf(rev)}
}

func (r *turnRegistry) openTurnIDs(chatID marotte.ChatID) []*activeTurn {
	lc, ok := r.lookup(chatID)
	if !ok {
		return nil
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	out := make([]*activeTurn, 0, 2)
	if lc.own != nil {
		out = append(out, lc.own)
	}
	if lc.pending != nil && lc.pending != lc.own {
		out = append(out, lc.pending)
	}
	return out
}

// sessionTurns are the chat's open turns its session hosts: every open turn but a prompt still awaiting its send,
// which no session has seen yet.
func (r *turnRegistry) sessionTurns(chatID marotte.ChatID) []*activeTurn {
	lc, ok := r.lookup(chatID)
	if !ok {
		return nil
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	var out []*activeTurn
	for _, t := range []*activeTurn{lc.own, lc.pending} {
		if t != nil && !t.awaitsSend() && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// ownTurns returns every chat's own open turn for a connect replay. Lock order registry.mu -> lifecycle.mu.
func (r *turnRegistry) ownTurns() map[marotte.ChatID]*activeTurn {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[marotte.ChatID]*activeTurn, len(r.chats))
	for id, lc := range r.chats {
		lc.mu.Lock()
		if lc.own != nil {
			out[id] = lc.own
		}
		lc.mu.Unlock()
	}
	return out
}

// chatIDs is every chat with a life.
func (r *turnRegistry) chatIDs() []marotte.ChatID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Collect(maps.Keys(r.chats))
}

// busyState is the handshake's statement: the floor it read first, and every chat that is busy or minted above it,
// at its revision. A chat it omits was idle from its last mint, at or below the floor, through the walk.
func (r *turnRegistry) busyState() ([]marotte.BusyChat, marotte.LiveRev) {
	r.mu.Lock()
	defer r.mu.Unlock()
	floor := r.revs.Load()
	if r.busyWalkHook != nil {
		r.busyWalkHook()
	}
	out := make([]marotte.BusyChat, 0, len(r.chats))
	for id, lc := range r.chats {
		lc.mu.Lock()
		busy, rev := lc.stateLocked()
		lc.mu.Unlock()
		if busy || rev > floor {
			out = append(out, marotte.BusyChat{Chat: id, Live: busy, LiveRev: marotte.LiveRev{Epoch: r.revEpoch, N: wirenum.CounterOf(rev)}})
		}
	}
	return out, marotte.LiveRev{Epoch: r.revEpoch, N: wirenum.CounterOf(floor)}
}

// interrupt records why the named turn was interrupted, first-wins and id-scoped.
func (r *turnRegistry) interrupt(chatID marotte.ChatID, turnID string, cause marotte.InterruptCause) bool {
	lc, ok := r.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	t := lc.liveLocked(turnID)
	if t == nil || t.Interrupt != "" {
		return false
	}
	t.Interrupt = cause
	return true
}

// interruptLocked claims cause on a turn the caller already validated, in the caller's section, false when it is
// finalizing or already interrupted: the cancel it returns is t's own, so calling it after t closed cannot reach the
// turn that replaced it. Caller holds mu.
func (*chatLifecycle) interruptLocked(t *activeTurn, cause marotte.InterruptCause) (context.CancelCauseFunc, bool) {
	if t.finalizing || t.Interrupt != "" {
		return nil, false
	}
	t.Interrupt = cause
	return t.cancel, true
}

// interruptCause reads a claimed turn's cause under the turn's own lifecycle, the writer's mutex.
func (*turnRegistry) interruptCause(t *activeTurn) marotte.InterruptCause {
	lc := t.lc
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return t.Interrupt
}

// stageStatusDescription records a declared description on the own turn via lookup (never minting a lifecycle).
// An empty one is dropped, so the discharge frame cannot wipe it.
func (r *turnRegistry) stageStatusDescription(chatID marotte.ChatID, desc string) {
	if desc == "" {
		return
	}
	lc, ok := r.lookup(chatID)
	if !ok {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.own != nil {
		lc.own.statusDesc = desc
	}
}

// statusDescription reads a claimed turn's staged description, under the turn's OWN
// lifecycle for interruptCause's reason.
func (*turnRegistry) statusDescription(t *activeTurn) string {
	lc := t.lc
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return t.statusDesc
}
