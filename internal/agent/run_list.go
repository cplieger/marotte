package agent

// runList is a chat's one ordered list of what runs next (chatLifecycle.run, guarded by lc.mu). It is a pure state
// machine: each operation takes the facts it needs, changes the entries and records effects for the glue
// (run_queue.go) to carry out once lc.mu is released. Only advance takes an entry.

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// launchWait is one entry's first outcome for the POST that waits on it: closed at the take's turn open, at a refusal
// before it, once kiro-cli holds the entry's steer (steered), when the entry waits on the list as neither a take nor a
// steer (queued) or at the life's end. Closed exactly once, under lc.mu.
type launchWait struct {
	ch     chan struct{}
	err    error
	turnID string
	closed bool
	// queued answers as: queued; composer says the waiter owes the composer settle.
	queued, composer bool
	steered          bool
}

func newLaunchWait() *launchWait { return &launchWait{ch: make(chan struct{})} }

func (w *launchWait) finish(turnID string, err error, queued, composer bool) {
	if w.closed {
		return
	}
	w.closed, w.turnID, w.err, w.queued, w.composer = true, turnID, err, queued, composer
	close(w.ch)
}

func (w *launchWait) finishSteered() {
	if w.closed {
		return
	}
	w.closed, w.steered = true, true
	close(w.ch)
}

// launchOpts are a submit-origin entry's launch options, in memory only; only the model is persisted (on its row).
type launchOpts struct {
	model string
	// composer is the composer settle a page's POST owes, claimed once (claimComposer or a queued answer).
	composer bool
	awaited  bool
}

type runEntry struct {
	row    *marotte.QueuedPrompt
	launch *launchWait
	// auto is a continue entry's attempt (autoContinue), its DueAt the queue's release.
	auto *marotte.AutoContinue
	// autoDue is when a continue's own backoff ends; the queue across chats may release it later.
	autoDue time.Time
	// listedAt is when a sender's entry was submitted, from which a waiting continue counts how long it holds it.
	listedAt time.Time
	opts     launchOpts
	id       string
	// account is a released resend's account, which a change of the signed-in account drops it on.
	account resendAccount
	kind    marotte.RunEntryKind
	state   marotte.RunEntryState
	origin  marotte.RunEntryOrigin
	prior   marotte.RunEntryState
	turnID  string
	// replaces is a retry's empty turn, passed as TurnOpen.Replaces so a stop during its refresh refuses the open.
	replaces string
	// compactValue is a compaction entry's instructions, its _kiro/session/compact value; never projected or stored.
	compactValue string
	want         marotte.RunWant
	// joined are the Unread rows of the lead's sender its prompt carries, taken off the list with it.
	joined   []*runEntry
	res      command.Reservation
	afterSeq uint64
	// offer is the token of the row's latest offer as a steer (orderFacts.newOffer), 0 before its first.
	offer  uint64
	stopBy uint64
	// pausedBy is the stop that paused the row; on a steer kiro-cli holds, the reader's stop that pauses it when it
	// comes back (holdReturns).
	pausedBy uint64
	next     bool
	retry    bool
	// submitter: submit's own entry, whose POST still waits on launch.
	submitter bool
	yields    bool
	steerable bool
	admits    bool
	tailDone  bool
	released  bool
	clean     bool
	unread    bool
	// started: kiro-cli's turn_start bound the turn (marotte.HeadFacts.Started).
	started bool
	// userNext: the turn is one the user's send-now or stop asked for (marotte.Delivery.UserNext).
	userNext bool
	// resent: an earlier offer of the row may have reached kiro-cli under its key.
	resent bool
	// pausedBefore: a broken close or failed launch had paused the row (pausedBy 0) when the reader's stop took it
	// over, so that stop's undo leaves it paused.
	pausedBefore bool
	// afterSend: the reader's send released this stamped steer kiro-cli holds (releaseHold), so it comes back paused
	// with pausedBy 0 and waits for the next clean close, never steered into that send's reply (returned).
	afterSend bool
	// gateHeld: the model gate holds this gated entry for the advance in progress (advance), which takes another.
	gateHeld bool
	// failedLaunch: a failed launch paused this door entry after its caller was answered, so the caller's next send
	// puts it back in order while no stop holds it (doorOnto). It is stored with the list (RunEntry.FailedLaunch) and
	// kept under a stop's hold, so it outlives a close and the stop's undo; a reader's send that lifts a hold, any
	// other pause or an unpause clears it.
	failedLaunch bool
	// handedBack: a released resend whose words the release took from the message box (owedResend.handedBack).
	handedBack bool
	// autoEnded: the user sent since this live continue was taken, so its throttled close schedules no next attempt.
	autoEnded bool
	// botHeld: an outside sender's row the chat's paused Bot holds (runList.botPaused); only holdInjected(false)
	// releases it, marking it botReleased (stored as RunEntry.BotHeld on a row not held) until its turn opens.
	botHeld     bool
	botReleased bool
}

func (e *runEntry) live() bool { return e.state.Live() }

// tailless reports a kind whose take opens no turn: it runs from its take until its reservation is given back.
func (e *runEntry) tailless() bool {
	return e.kind == marotte.RunKindRevert || e.kind == marotte.RunKindCompaction
}

// byUser reports an entry the user sent: one whose row names no caller.
func (e *runEntry) byUser() bool { return e.row == nil || e.row.Caller == nil }

// injected reports a row an outside sender put on the list: one with a caller that is not a rule, whose own pause
// handling is the rule engine's.
func (e *runEntry) injected() bool { return e.row != nil && injectedRow(e.row) }

func injectedRow(row *marotte.QueuedPrompt) bool {
	return row.Caller != nil && row.Caller.Kind != marotte.CallerKindRule
}

// attention reports a run-attention wake: a notify-door entry from marotte's own caller.
func (e *runEntry) attention() bool {
	return e.origin == marotte.RunFromNotify && e.row != nil && e.row.Caller != nil &&
		e.row.Caller.Kind == marotte.CallerKindMarotte
}

// inFlight reports a row handed to kiro-cli as a steer and not yet read or returned.
func (e *runEntry) inFlight() bool {
	return e.state == marotte.RunOffered || e.state == marotte.RunInKAS
}

func (e *runEntry) wire() bool {
	return e.kind == marotte.RunKindTurn && e.origin == marotte.RunFromWire
}

func (e *runEntry) runEntry() bool {
	return e.kind == marotte.RunKindTurn && e.origin == marotte.RunFromRun
}

// resend is a failed prompt's resend its remedy released (runList.releaseResend).
func (e *runEntry) resend() bool {
	return e.kind == marotte.RunKindRow && e.origin == marotte.RunFromRetry
}

// kiroCLI is a turn kiro-cli runs by itself: a wire turn or a run with no turn here.
func (e *runEntry) kiroCLI() bool { return e.wire() || e.runEntry() }

// takeAnswer is the admission slot's answer to a take.
type takeAnswer uint8

const (
	takeGranted takeAnswer = iota
	// takeWait: a held close or a reservation a replaced entry's launch still holds; a later wake retries.
	takeWait
	// takeClosed: a close committed since the stamp the take presented.
	takeClosed
	// takeGone: the chat is deleted.
	takeGone
)

// orderFacts are the lifecycle's facts an operation reads, gathered under the same lc.mu.
type orderFacts struct {
	// reserve takes the admission slot (turnRegistry.reserveLocked) for e at stamp.
	reserve func(e *runEntry, stamp uint64) (command.Reservation, takeAnswer)
	// newOffer mints a steer offer's token, unique in the process, so a fate the steer record reports for an earlier
	// offer, in this life or another, never matches a later one.
	newOffer func() uint64
	// gate is the model gate's answer for a gated entry's take (modelGate.check); nil admits every take.
	gate func(e *runEntry) (ok bool, openAt time.Time)
	// gateStart is the gate's answer at a gated entry's take, recording the start (modelGate.start); nil starts
	// every take.
	gateStart func(e *runEntry) (ok bool, openAt time.Time)
	// gateUnstart takes back a start whose take was then refused (modelGate.unstart).
	gateUnstart func(e *runEntry)
	// account is the account a prompt would run under now (signinLink.account); nil checks none.
	account func() resendAccount
	// queueContinue puts continue e in the queue across chats, due in this chat at due (modelGate.queueContinue),
	// and answers its release; nil releases it at due.
	queueContinue func(e *runEntry, due time.Time) time.Time
	// continueHeld keeps a continue that is due from starting (turnRegistry.continueHeld).
	continueHeld func() bool
	// now is the model gate's clock: a continue's attempt is due by it.
	now   time.Time
	stamp uint64
	// nextSeq and stopSeq are the lifecycle's open and stop sequences (chatLifecycle.nextSeq, stopSeq).
	nextSeq uint64
	stopSeq uint64
	// admit is kiro-cli's state (lc.kas.may()).
	admit bool
	// profileOwed keeps every turn from starting (lc.profileOwedLocked).
	profileOwed bool
}

// runEffects are what the glue owes once lc.mu is released.
type runEffects struct {
	// gateAt is when the model gate next opens for a gated entry it held; zero when it held none.
	gateAt time.Time
	// launch lists the entries advance took, in take order.
	launch []*runEntry
	// steer lists the rows advance offered as steers into the running turn, in offer order.
	steer []*runEntry
	// closed lists the attention entries that ended, each once (effAttentionClosed).
	closed []attentionClose
	// changed: the projection changed, so the version is bumped and the list written and announced.
	changed bool
	// attentionRead: the agent read an attention entry kiro-cli held as a steer (runAttention.read).
	attentionRead bool
}

// attentionClose is how one attention entry ended: its carrying turn's outcome, attnLost or attnDiscarded.
type attentionClose struct {
	entryID string
	outcome marotte.TurnOutcome
}

// runList's live prefix is one entry, or two: kiro-cli's fold-opened wire turn and a marotte turn or revert taken
// beside it, or kiro-cli's wire turn opened behind a running revert.
type runList struct {
	// intent is submit's own entry and stamp for the advance it runs; intentRefused its refusal.
	intent *runEntry
	// owed is the prompt a failed close owes one resend, until its remedy releases it or the chat's next take, submit
	// or wire open drops it.
	owed *owedResend
	// resent is the words the newest handed-back resend sent, from its turn's open (resentClaim).
	resent *resentClaim
	// attentionCarriers is, per turn id, the attention entries the agent read as steers in that turn, whose close
	// is theirs.
	attentionCarriers map[string][]string
	// lastClose is the newest turn close's turn and outcome: an attention steer whose read lands after its turn closed
	// ends with that turn.
	lastClose attentionClose
	// steerRefused are the door entries kiro-cli refused as a steer since kiro-cli started a turn or a turn
	// closed clean: they wait for a turn of their own rather than being offered into a full buffer again.
	steerRefused []string
	entries      []*runEntry
	stored       []marotte.RunEntry
	fx           runEffects
	// wireSeq is the open sequence of the newest wire turn: a retry overtaken by kiro-cli's own turn is dropped.
	wireSeq     uint64
	intentStamp uint64
	// pausing is the last stop that paused the queue (pauseRows): an outside caller's row sent while a turn it stopped
	// is live joins the queue paused (queuePaused).
	pausing       uint64
	endsSeq       uint64
	seq           uint64
	version       uint64
	intentRefused takeAnswer
	endsOwed      bool
	// pressed: a send-now press marked its lead (sendNow, leadSteer) for the reader's stop that follows it.
	pressed bool
	// stopped: the chat's last head close was a stopped turn's.
	stopped bool
	// botPaused: the chat is a paused Bot, so every injected row joins held (join) and kiro-cli's own turns are
	// stopped as they open (pausedStopReason).
	botPaused bool
	dirty     bool
	ended     bool
}

// owedResend is a user's prompt whose turn failed before it ran: no send until its remedy's success releases it
// (releaseResend), so it is never projected or stored.
type owedResend struct {
	// account is the account the prompt failed under: it is resent under no other (resendAccount.foreign).
	account resendAccount
	at      time.Time
	// handedBack is the words the client put back in the message box for a sign-in failure kiro-cli never received
	// (handlers/turn.ts giveBackUnsentPrompt), so the release must take them from the saved draft first.
	handedBack string
	row        marotte.QueuedPrompt
	seq        uint64
	remedy     resendRemedy
	retry      bool
	// restored: the client saved handedBack back as the draft, so an empty draft since is the user's.
	restored bool
	// met: the remedy succeeded while the draft was still empty, so the client's save of handedBack releases it.
	met bool
}

// resentClaim is the words a handed-back resend took from the message box and sent: a device that missed the take
// still holds them, so its send of them is the same message until resendWindow has passed, the user sends another
// message or saves other words (runList.takenDraft).
type resentClaim struct {
	at   time.Time
	text string
}

// draftFind is what a handed-back resend's taker found in the chat's saved draft.
type draftFind uint8

const (
	// draftMoved: the draft holds other words, so the user took the prompt over.
	draftMoved draftFind = iota
	// draftTaken: the draft held the words, and the taker cleared it.
	draftTaken
	// draftEmpty: the draft is empty, which before the client saves the words back is the send's own clear.
	draftEmpty
)

// resendWindow is how long after its failure a prompt's remedy may still resend it; later, its sender has moved on
// and the failed turn's notice stands.
const resendWindow = 15 * time.Minute

// resendRemedy is the remedy whose success releases an owed resend.
type resendRemedy uint8

const (
	resendNone resendRemedy = iota
	// resendGatewayKey: the gateway key was stored or removed.
	resendGatewayKey
	// resendCompact: kiro-cli compacted the chat.
	resendCompact
	// resendSignIn: the engine's sign-in can be answered again.
	resendSignIn
)

func (r resendRemedy) String() string {
	switch r {
	case resendGatewayKey:
		return "gateway_key"
	case resendCompact:
		return "compact"
	case resendSignIn:
		return "sign_in"
	case resendNone:
	}
	return "none"
}

// resendRemedyOf is the remedy a failed turn's prompt waits on: none once the turn emitted anything, since the prompt
// then ran.
func resendRemedyOf(kind marotte.FailureKind, emittedNothing bool) resendRemedy {
	if !emittedNothing {
		return resendNone
	}
	switch kind {
	case marotte.FailureKindGatewayKey:
		return resendGatewayKey
	case marotte.FailureKindContextLimit:
		return resendCompact
	case marotte.FailureKindSignIn, marotte.FailureKindSignInUnreachable:
		return resendSignIn
	case marotte.FailureKindModelCallLimit, marotte.FailureKindEmptyAnswer, marotte.FailureKindAPIKeyRefused,
		marotte.FailureKindPromptBlocked:
	}
	return resendNone
}

var (
	errRowNotQueued = errors.New("no queued message has that id")
	errRowSending   = errors.New("that message is already being sent")
	errCompactLive  = errors.New("that compaction already started")
	errRowInKAS     = errors.New("kiro-cli holds that message as a steer")
	errRowHeld      = errors.New("that message is held")
)

func (l *runList) touch() { l.fx.changed = true }

// owesEffects reports effects recorded since the last takeEffects.
func (l *runList) owesEffects() bool {
	return l.fx.changed || len(l.fx.launch) > 0 || len(l.fx.steer) > 0 || len(l.fx.closed) > 0 || !l.fx.gateAt.IsZero() ||
		l.fx.attentionRead
}

// attentionEnded records an attention entry's end for the glue.
func (l *runList) attentionEnded(id string, outcome marotte.TurnOutcome) {
	l.fx.closed = append(l.fx.closed, attentionClose{entryID: id, outcome: outcome})
}

// keep answers what takes back every change to the list since, its recorded effects included, before any was carried out.
// The entries stay the ones their waiters hold.
func (l *runList) keep() (undo func()) {
	was := *l
	was.entries, was.attentionCarriers = slices.Clone(l.entries), maps.Clone(l.attentionCarriers)
	entries, rows := make([]runEntry, len(was.entries)), make([]marotte.QueuedPrompt, len(was.entries))
	for i, e := range was.entries {
		if entries[i] = *e; e.row != nil {
			rows[i] = *e.row
		}
	}
	return func() {
		for i, e := range was.entries {
			if *e = entries[i]; e.row != nil {
				*e.row = rows[i]
			}
		}
		*l = was
	}
}

// takeEffects hands the recorded effects to the glue, bumping the version when the projection changed.
func (l *runList) takeEffects() runEffects {
	fx := l.fx
	l.fx = runEffects{}
	if fx.changed {
		l.version++
	}
	return fx
}

func (l *runList) liveLen() int {
	n := 0
	for n < len(l.entries) && l.entries[n].live() {
		n++
	}
	return n
}

// taking reports id as a row that a take joined and whose turn is not open yet.
func (l *runList) taking(id string) *runEntry {
	for _, e := range l.entries {
		if e.turnID == "" {
			if i := slices.IndexFunc(e.joined, func(j *runEntry) bool { return j.id == id }); i >= 0 {
				return e.joined[i]
			}
		}
	}
	return nil
}

func (l *runList) find(id string) (int, *runEntry) {
	for i, e := range l.entries {
		if e.id == id {
			return i, e
		}
	}
	return -1, nil
}

func (l *runList) byTurn(turnID string) (int, *runEntry) {
	if turnID == "" {
		return -1, nil
	}
	for i, e := range l.entries {
		if e.turnID == turnID {
			return i, e
		}
	}
	return -1, nil
}

func (l *runList) byToken(token uint64) *runEntry {
	if token == 0 {
		return nil
	}
	for _, e := range l.entries {
		if e.res.Token == token {
			return e
		}
	}
	return nil
}

func (l *runList) mint(prefix string) string {
	l.seq++
	return prefix + strconv.FormatUint(l.seq, 10)
}

func (l *runList) remove(e *runEntry) {
	if i := slices.Index(l.entries, e); i >= 0 {
		l.entries = slices.Delete(l.entries, i, i+1)
		l.touch()
	}
}

func (l *runList) insert(at int, e *runEntry) {
	l.entries = slices.Insert(l.entries, at, e)
	l.touch()
}

// insertPending puts e before the first paused row, so the list order is the send order.
func (l *runList) insertPending(e *runEntry) {
	at := len(l.entries)
	for i := l.liveLen(); i < len(l.entries); i++ {
		if l.entries[i].state == marotte.RunPaused {
			at = i
			break
		}
	}
	l.insert(at, e)
}

func (l *runList) project() []marotte.RunEntry {
	out := make([]marotte.RunEntry, len(l.entries))
	for i, e := range l.entries {
		out[i] = e.project()
	}
	return out
}

// kept is the list as the record and the page have it: the rows a take joined stand behind their lead until its turn is
// open, since until then nothing else holds their words. project, without them, is what decides the next delivery.
func (l *runList) kept() []marotte.RunEntry {
	out := make([]marotte.RunEntry, 0, len(l.entries))
	for _, e := range l.entries {
		out = append(out, e.withJoined()...)
	}
	return out
}

// withJoined is e and, while its turn is not open, the rows it joined, which start with it.
func (e *runEntry) withJoined() []marotte.RunEntry {
	out := []marotte.RunEntry{e.project()}
	if e.turnID == "" {
		for _, j := range e.joined {
			row := j.project()
			row.State, row.Joined = e.state, true
			out = append(out, row)
		}
	}
	return out
}

// putBack moves a taken entry back paused by pausedBy to the front of the pending entries with a clean head, the rows
// its prompt joined behind it: a waiting submitter is answered queued (with the composer settle it still owes).
func (l *runList) putBack(e *runEntry, pausedBy uint64) {
	if e.launch != nil && e.submitter {
		e.launch.finish("", nil, true, e.opts.composer)
	}
	e.res, e.turnID = command.Reservation{}, ""
	e.released, e.tailDone = false, false
	e.submitter, e.opts.awaited, e.opts.composer = false, false, false
	e.stopBy, e.prior, e.started, e.userNext = 0, "", false, false
	e.state, e.pausedBy, e.pausedBefore, e.afterSend, e.failedLaunch = marotte.RunPaused, pausedBy, false, false, false
	if e.launch != nil {
		e.launch = newLaunchWait()
	}
	l.remove(e)
	at := l.liveLen()
	l.insert(at, e)
	for i, j := range e.joined {
		j.state, j.pausedBy = e.state, e.pausedBy
		l.insert(at+1+i, j)
	}
	e.joined = nil
}

// requeue puts back a take that did not open, paused by the stop by, which waits for the user's send or Resume, or by
// 0 (a failed launch), which waits for the next clean close. An outside caller's goes behind the user's waiting rows;
// a wake whose caller has a row waiting is folded into that newer row (one waiting row per caller), which goes behind
// them in its place.
func (l *runList) requeue(e *runEntry, by uint64) {
	if e.origin == marotte.RunFromNotify && l.waitingWake(e) != nil {
		if e.launch != nil && e.submitter {
			e.launch.finish("", nil, true, false)
		}
		e.submitter = false
		l.remove(e)
		l.doorsBehindUsers()
		return
	}
	l.putBack(e, by)
	l.holdIfPaused(e)
	if !e.byUser() {
		l.doorsBehindUsers()
	}
}

// requeueUnsent puts an outside caller's row whose prompt the stop by kept unsent back on the queue paused, under a
// new message id since its opened turn keeps the old one: its words reached no one, and the caller's message may be
// its only copy. A wake whose caller has a row waiting adds nothing, and that row goes behind the user's.
func (l *runList) requeueUnsent(e *runEntry, by uint64) {
	if e.byUser() || e.kind != marotte.RunKindRow || e.attention() {
		return
	}
	if e.origin == marotte.RunFromNotify && l.waitingWake(e) != nil {
		l.doorsBehindUsers()
		return
	}
	row := promptOf(e)
	row.ID = "m-" + newMessageID()
	unsent := &runEntry{
		id: row.ID, kind: marotte.RunKindRow, origin: e.origin, row: &row, state: marotte.RunPaused, pausedBy: by,
		want: marotte.RunWantPrompt,
	}
	l.insert(l.liveLen(), unsent)
	l.holdIfPaused(unsent)
	l.doorsBehindUsers()
}

// waitingWake is of's caller's other notify row waiting on the list, pending, paused or held for a paused Bot, or nil.
func (l *runList) waitingWake(of *runEntry) *runEntry {
	for _, e := range l.entries[l.liveLen():] {
		if (e.state == marotte.RunPending || e.state == marotte.RunPaused || e.botHeld) && sameWakeCaller(e, of) {
			return e
		}
	}
	return nil
}

// sameWakeCaller reports e as a notify-door row other than of from of's sender (marotte.Caller.SameSender); of is a
// notify-door row, and every one carries its caller (command.Notify).
func sameWakeCaller(e, of *runEntry) bool {
	return e != of && e.origin == marotte.RunFromNotify && e.row.Caller.SameSender(of.row.Caller)
}

// pauseRows pauses every pending row but send-now's, stamped with the stop that paused it, and fixes it to a turn of
// its own: a paused row is never steered, even once unpaused. A stop pauses every sender's rows and a queued
// compaction; a broken close (by 0) leaves a wake waiting, which goes once nothing of the user's waits ahead
// (marotte.Deliver), and a continue, which the user's paused rows wait behind (scheduleContinue). A steer that came
// back from kiro-cli (unread or refused) is left to holdReturns, so a broken close does not hold it behind the rows
// it paused.
func (l *runList) pauseRows(by uint64) {
	if by != 0 {
		l.pausing = by
	}
	for _, e := range l.entries[l.liveLen():] {
		switch {
		case e.state != marotte.RunPending || e.offer != 0:
		case e.kind == marotte.RunKindCompaction && by != 0:
			e.state, e.pausedBy = marotte.RunPaused, by
			l.touch()
		case e.kind == marotte.RunKindRow && !e.next &&
			(by != 0 || (e.origin != marotte.RunFromNotify && !e.autoContinue())):
			l.pause(e, by)
		}
	}
}

func (l *runList) pause(e *runEntry, by uint64) {
	e.state, e.pausedBy, e.pausedBefore, e.afterSend, e.want = marotte.RunPaused, by, false, false, marotte.RunWantPrompt
	e.failedLaunch = false
	l.touch()
}

// holdReturns is the rest of the reader's stop by: the rows a broken close or failed launch paused are held with the
// rest, the rows still pending (a steer kiro-cli gave back, a lead an earlier press left waiting) are paused, and every
// steer kiro-cli holds is stamped to come back paused (returned). The user's are left out when the stop is a send-now
// press: the press asked for them, behind or joined to its lead (marotte.Deliver).
func (l *runList) holdReturns(by uint64, press bool) {
	for _, e := range l.entries[l.liveLen():] {
		switch {
		case e.state == marotte.RunPaused && e.pausedBy == 0 && e.kind == marotte.RunKindRow:
			e.pausedBy, e.pausedBefore = by, true
			l.touch()
		case press && e.byUser():
		case e.inFlight():
			e.pausedBy = by
		case e.state == marotte.RunPending && e.kind == marotte.RunKindRow && (!e.next || !press):
			l.pause(e, by)
		}
	}
}

// queuePaused reports a queue a stop paused, with the pausedBy a row joining it takes: the stop while a turn it stopped
// is live, so the stop's undo unpauses what joined meanwhile; once that turn is gone, loadedStop, which no undo
// reaches.
func (l *runList) queuePaused() (by uint64, paused bool) {
	for _, e := range l.entries[:l.liveLen()] {
		if l.pausing != 0 && e.stopBy == l.pausing {
			return l.pausing, true
		}
	}
	for _, e := range l.entries[l.liveLen():] {
		if (e.kind != marotte.RunKindRow && e.kind != marotte.RunKindCompaction) || e.state != marotte.RunPaused ||
			e.pausedBy == 0 {
			continue
		}
		if e.stopPaused() {
			return loadedStop, true
		}
		by, paused = e.pausedBy, true
	}
	return by, paused
}

// resumeQueue is the reader's Resume: the hold is lifted (releaseHold) and every paused row goes back to pending in its
// place.
func (l *runList) resumeQueue() {
	l.releaseHold(false)
	l.unpauseRows()
}

// held reports a queue the reader's stop holds: a row or compaction it paused waits (stopPaused). Only the reader's
// Resume or send lifts it (releaseHold); no close, wake, failed launch, kiro-cli turn or reopen does.
func (l *runList) held() bool { return slices.ContainsFunc(l.entries, (*runEntry).stopPaused) }

// mayLaunch is the one check a row or retry passes before it is taken or offered as a steer: none while held.
func (l *runList) mayLaunch(e *runEntry) bool {
	return (e.kind != marotte.RunKindRow && e.kind != marotte.RunKindRetry) || !l.held()
}

// releaseHold is the reader's send (send) or Resume: the rows a stop holds wait for the next clean close instead
// (pausedBy 0), and a row an outside caller sends while the stopped turn still closes joins the queue pending
// (queuePaused). A steer kiro-cli holds that a stop stamped comes back pending after a Resume, and after a send comes
// back paused like the released rows (afterSend), so it waits for the next clean close and is never steered into the
// send's reply. A send that lifts a hold also ends a failed launch's retry (failedLaunch) for the rows it releases.
func (l *runList) releaseHold(send bool) {
	for _, e := range l.entries {
		switch {
		case e.stopPaused():
			e.pausedBy, e.pausedBefore = 0, false
			e.failedLaunch = e.failedLaunch && !send
			l.touch()
		case e.inFlight() && e.pausedBy != 0:
			e.pausedBy, e.afterSend = 0, send
			l.touch()
		}
	}
	l.pausing = 0
}

// holdInjected is Pause Bot (on) and Resume Bot (off) on the chat's list. On: every injected row waiting (pending or
// paused) is held for the Bot, and every one that joins from now on is held too (join). Off: each held row moves to
// the end of the list in its order and joins it as a turn of its own, so the held rows go one per turn, in arrival
// order, after everything already waiting; nothing else releases one.
func (l *runList) holdInjected(on bool, f *orderFacts) {
	if on {
		l.botPaused = true
		for _, e := range l.entries[l.liveLen():] {
			if e.state == marotte.RunPending || e.state == marotte.RunPaused {
				l.holdIfPaused(e)
			}
		}
		return
	}
	l.releaseBotHeld()
	l.advance(f)
}

// releaseBotHeld clears the Bot's pause and joins every row it held at the end of the list, in order, each marked
// botReleased until its turn opens, so a restart before then still sends it (marotte.SanitizeRun).
func (l *runList) releaseBotHeld() {
	l.botPaused = false
	var held []*runEntry
	for _, e := range l.entries {
		if e.botHeld {
			held = append(held, e)
		}
	}
	for _, e := range held {
		l.remove(e)
		e.botHeld, e.botReleased, e.want = false, true, marotte.RunWantPrompt
		l.join(e)
		l.insert(len(l.entries), e)
	}
}

// holdIfPaused holds injected row e for the chat's paused Bot; any other row, or any row while the Bot runs, is left
// as it is.
func (l *runList) holdIfPaused(e *runEntry) {
	if !l.botPaused || !e.injected() || e.kind != marotte.RunKindRow {
		return
	}
	e.state, e.botHeld, e.botReleased, e.want, e.next = marotte.RunHeld, true, false, marotte.RunWantPrompt, false
	e.pausedBy, e.pausedBefore, e.afterSend, e.failedLaunch = 0, false, false, false
	l.touch()
}

func (l *runList) unpauseRows() {
	for _, e := range l.entries {
		if e.state == marotte.RunPaused {
			e.state, e.pausedBy, e.pausedBefore, e.afterSend, e.failedLaunch = marotte.RunPending, 0, false, false, false
			l.touch()
		}
	}
}

// endIfDone ends a closed entry once its close tail ended and its reservation was given back; a revert or a
// compaction, which has no tail, once it was given back.
func (l *runList) endIfDone(e *runEntry) {
	if !e.released || (!e.tailless() && !e.tailDone) {
		return
	}
	l.remove(e)
}

// normalize keeps kiro-cli's state on the list: a run entry stands for a run KAS reports with no turn here,
// and a lone yielding wire turn carries whether a take may go beside it.
func (l *runList) normalize(f *orderFacts) {
	n := l.liveLen()
	switch {
	case n == 0 && !f.admit:
		l.insert(0, &runEntry{
			id: l.mint("run-"), kind: marotte.RunKindTurn, origin: marotte.RunFromRun,
			state: marotte.RunRunning, released: true,
		})
	case n >= 1 && l.entries[0].runEntry() && f.admit:
		l.remove(l.entries[0])
	}
	if l.liveLen() == 1 && l.entries[0].wire() && l.entries[0].yields && l.entries[0].admits != f.admit {
		l.entries[0].admits = f.admit
		l.touch()
	}
}

// beside is the lone yielding wire head a take may go beside, or nil.
func (l *runList) beside() *runEntry {
	if l.liveLen() == 1 {
		if h := l.entries[0]; h.wire() && h.yields && h.state == marotte.RunRunning {
			return h
		}
	}
	return nil
}

// overtaken reports a retry whose empty turn a later wire turn or a stop has overtaken.
func overtaken(e *runEntry, f *orderFacts, wireSeq uint64) bool {
	return wireSeq > e.afterSeq || (f.stopSeq != 0 && e.afterSeq <= f.stopSeq)
}

// advance is the one taker: it takes the first pending entry when the head rule allows, or offers a row as a steer
// into the running turn, or nothing. marotte.Deliver picks among rows; every other entry keeps its own take rule. A
// gated entry's take passes the model gate, which marotte's own turn starts all meet here.
func (l *runList) advance(f *orderFacts) {
	if l.ended {
		return
	}
	defer l.answerSteerWaits()
	l.normalize(f)
	if l.endsOwed {
		return
	}
	n := l.liveLen()
	by := l.beside()
	if n > 0 && by == nil {
		l.offerSteer(f)
		return
	}
	e, dl, held := l.pickPastGate(f)
	defer func() {
		for _, h := range held {
			h.gateHeld = false
		}
	}()
	e, dl, ok := l.startPastGate(e, dl, f, by, &held)
	if !ok || !l.reserveStarted(e, f) {
		return
	}
	l.take(e, n)
	if dl.Kind == marotte.DeliverPrompt {
		l.carry(e, dl)
	}
}

// startPastGate reports whether e's take may start, recording a gated entry's start with the model gate. When
// another chat's start landed between pickPastGate's check and this one, e is held too and what waits behind it is
// picked once more, so a person's row is never held behind a wake, but nothing goes ahead of a held continue
// (pickPastGate); held gathers every entry held.
func (l *runList) startPastGate(
	e *runEntry, dl marotte.Delivery, f *orderFacts, by *runEntry, held *[]*runEntry,
) (*runEntry, marotte.Delivery, bool) {
	for retried := false; ; retried = true {
		if e == nil || !l.mayLaunch(e) || (e.tailless() && by != nil) || !f.admit || (f.profileOwed && !e.tailless()) {
			return nil, dl, false
		}
		if l.gateStarts(e, f) {
			return e, dl, true
		}
		if retried || e.autoContinue() {
			return nil, dl, false
		}
		e.gateHeld = true
		var more []*runEntry
		*held = append(*held, e)
		e, dl, more = l.pickPastGate(f)
		*held = append(*held, more...)
	}
}

// gateStarts reports whether e's take may go, recording a gated entry's start with the model gate; a refusal
// arms the taker's re-run for when the gate opens.
func (l *runList) gateStarts(e *runEntry, f *orderFacts) bool {
	if !e.gated() || f.gateStart == nil {
		return true
	}
	ok, openAt := f.gateStart(e)
	if !ok && (l.fx.gateAt.IsZero() || openAt.Before(l.fx.gateAt)) {
		l.fx.gateAt = openAt
	}
	return ok
}

// reserveStarted is reserveFor for an entry whose model gate start is recorded: a refused reservation takes the start
// back, so a take that did not happen spaces no other.
func (l *runList) reserveStarted(e *runEntry, f *orderFacts) bool {
	if l.reserveFor(e, f) {
		return true
	}
	if e.gated() && f.gateUnstart != nil {
		f.gateUnstart(e)
	}
	return false
}

// pickPastGate is pick with every gated entry the model gate holds left pending at its place, so a person's row
// behind it is taken instead; held lists them, for the caller to clear once its take is decided. A held continue
// holds everything behind it: what ran first would be the turn its words call interrupted.
func (l *runList) pickPastGate(f *orderFacts) (e *runEntry, dl marotte.Delivery, held []*runEntry) {
	e, dl = l.pick(f)
	for e != nil && e.gated() {
		ok, openAt := l.gateCheck(e, f)
		if ok {
			break
		}
		e.gateHeld = true
		held = append(held, e)
		if l.fx.gateAt.IsZero() || openAt.Before(l.fx.gateAt) {
			l.fx.gateAt = openAt
		}
		if e.autoContinue() {
			return nil, marotte.Delivery{Kind: marotte.DeliverNothing}, held
		}
		e, dl = l.pick(f)
	}
	return e, dl, held
}

// pick is the entry advance would take, or nil: the first pending entry, or the row marotte.Deliver takes when that is
// a row, with its delivery.
func (l *runList) pick(f *orderFacts) (*runEntry, marotte.Delivery) {
	e := l.nextPending(f)
	if e == nil || e.kind != marotte.RunKindRow {
		return e, marotte.Delivery{Kind: marotte.DeliverNothing}
	}
	entries := l.project()
	if held := slices.IndexFunc(l.entries, func(e *runEntry) bool { return e.gateHeld }); held >= 0 {
		entries = slices.DeleteFunc(entries, func(re marotte.RunEntry) bool {
			_, x := l.find(re.ID)
			return x != nil && x.gateHeld
		})
	}
	dl := marotte.Deliver(entries, l.headFacts())
	if dl.Kind != marotte.DeliverPrompt {
		return nil, dl
	}
	_, e = l.find(dl.IDs[0])
	return e, dl
}

// offerSteer hands the row marotte.Deliver steers into the running turn to the glue (fx.steer), marked offered.
func (l *runList) offerSteer(f *orderFacts) {
	dl := marotte.Deliver(l.project(), l.headFacts())
	if dl.Kind != marotte.DeliverSteer {
		return
	}
	if _, e := l.find(dl.IDs[0]); e != nil && l.mayLaunch(e) {
		e.state, e.resent, e.offer = marotte.RunOffered, e.offer != 0, f.newOffer()
		l.fx.steer = append(l.fx.steer, e)
		l.touch()
	}
}

// carry copies the delivery's UserNext onto the taken lead and takes the rows its prompt joins off the list.
func (l *runList) carry(lead *runEntry, dl marotte.Delivery) {
	lead.userNext = dl.UserNext
	for _, id := range dl.IDs[1:] {
		if _, e := l.find(id); e != nil {
			l.remove(e)
			lead.joined = append(lead.joined, e)
		}
	}
}

// headFacts are the facts marotte.Deliver reads beside the entries.
func (l *runList) headFacts() marotte.HeadFacts {
	h := marotte.HeadFacts{SteerRefused: l.steerRefused, Stopped: l.stopped, EndsOwed: l.endsOwed}
	if l.liveLen() == 1 {
		h.Started, h.UserNext = l.entries[0].started, l.entries[0].userNext
	}
	return h
}

// reserveFor takes the admission slot for e: at the life's stamp, or at the POST's intent stamp for submit's own
// entry, whose refusal submit answers.
func (l *runList) reserveFor(e *runEntry, f *orderFacts) bool {
	stamp := f.stamp
	if e == l.intent {
		stamp = l.intentStamp
	}
	res, a := f.reserve(e, stamp)
	if a != takeGranted {
		if e == l.intent {
			l.intentRefused = a
		}
		return false
	}
	e.res = res
	return true
}

// nextPending is the first pending entry, dropping on the way a retry a later turn or a stop overtook. A compaction
// is passed over beside a yielding wire head, where it may not go (startPastGate): what marotte.Deliver takes there
// goes first.
func (l *runList) nextPending(f *orderFacts) *runEntry {
	by := l.beside()
	for {
		var e *runEntry
		for _, c := range l.entries[l.liveLen():] {
			if c.state == marotte.RunPending && !c.gateHeld && (by == nil || c.kind != marotte.RunKindCompaction) {
				e = c
				break
			}
		}
		switch {
		case e == nil:
			return nil
		case e.origin == marotte.RunFromRetry && overtaken(e, f, l.wireSeq):
			l.remove(e)
		default:
			return e
		}
	}
}

func (l *runList) take(e *runEntry, at int) {
	// A compaction is the remedy a context limit's owed resend waits on (resendCompact).
	if e.kind != marotte.RunKindCompaction {
		l.dropWaitingResends(e)
	}
	l.remove(e)
	l.insert(at, e)
	e.state = marotte.RunStarting
	if e.tailless() {
		e.state = marotte.RunRunning
	}
	l.fx.launch = append(l.fx.launch, e)
}

// dropWaitingResends drops the owed resend and every released one not yet taken but keep: whatever the chat sends or
// takes first overtakes them.
func (l *runList) dropWaitingResends(keep *runEntry) {
	l.owed = nil
	n := len(l.entries)
	if l.entries = slices.DeleteFunc(l.entries, func(c *runEntry) bool { return c != keep && c.resend() && !c.live() }); len(l.entries) != n {
		l.touch()
	}
}

// answerSteerWaits answers each submitter whose row is not taken by its row's first outcome as a steer: steered once
// kiro-cli holds it, queued once it waits on the list as anything but a steer in flight (marotte.RunEntryView). A
// taken row's submitter waits on its launch.
func (l *runList) answerSteerWaits() {
	var view *marotte.RunView
	for _, e := range l.entries {
		if !e.submitter || e.launch == nil || e.launch.closed || e.live() || e.state == marotte.RunOffered {
			continue
		}
		if e.state == marotte.RunInKAS {
			answerSteered(e)
			continue
		}
		if view == nil {
			v := marotte.RunViewOf(l.project(), 0)
			view = &v
		}
		if !steerInFlight(view, e.id) && !l.doorSteerBound(e) {
			e.launch.finish("", nil, true, answerQueued(e))
		}
	}
}

// doorSteerBound reports a door entry the running turn takes as a steer (the user's twin is
// marotte.RunEntryView.SteerInFlight).
func (l *runList) doorSteerBound(e *runEntry) bool {
	return !e.byUser() && l.steersOnceSettled(l.project(), e.id)
}

// steersOnceSettled reports that marotte.Deliver steers id from entries now, or will once the two holds that settle by
// themselves have: the head's turn started and the one steer offered answered.
func (l *runList) steersOnceSettled(entries []marotte.RunEntry, id string) bool {
	for i := range entries {
		if entries[i].State == marotte.RunOffered {
			entries[i].State = marotte.RunInKAS
		}
	}
	h := l.headFacts()
	h.Started = true
	dl := marotte.Deliver(entries, h)
	return dl.Kind == marotte.DeliverSteer && dl.IDs[0] == id
}

// answerSteered answers e's submitter steered. A steer owes no composer settle, and e taken later as a turn of its own
// claims none, since the composer may hold the user's next words by then.
func answerSteered(e *runEntry) {
	e.submitter, e.opts.composer = false, false
	e.launch.finishSteered()
}

func steerInFlight(v *marotte.RunView, id string) bool {
	for i := range v.Entries {
		if v.Entries[i].ID == id {
			return v.Entries[i].SteerInFlight
		}
	}
	return false
}

// submitAnswer is submit's outcome: taken, refused, steering (the submitter waits on the entry's steer), or none of
// them (the entry waits on the list).
type submitAnswer struct {
	refused  takeAnswer
	taken    bool
	steering bool
}

// submit inserts a sent message as a pending row and runs advance at the POST's intent stamp for that entry only. The
// user's row ends the continue schedule, goes ahead of the paused rows and releases the reader's hold (releaseHold); a
// caller's row goes last, behind the user's paused rows, and paused while the queue is (queuePaused). The caller
// answers an id already on the list and never submits it.
func (l *runList) submit(e *runEntry, f *orderFacts, intentStamp uint64, waits bool) submitAnswer {
	l.dropWaitingResends(e)
	before := l.fx.changed
	e.state, e.submitter, e.launch = marotte.RunPending, waits, newLaunchWait()
	if !waits {
		e.opts.composer = false
	}
	if e.byUser() {
		l.endAutoContinue()
		l.releaseHold(true)
		l.insertPending(e)
	} else {
		e.listedAt = f.now
		l.join(e)
		l.insert(len(l.entries), e)
	}
	l.intent, l.intentStamp, l.intentRefused = e, intentStamp, takeGranted
	l.advance(f)
	l.intent = nil
	switch {
	case e.state == marotte.RunStarting || e.state == marotte.RunRunning:
		return submitAnswer{taken: true}
	case l.intentRefused == takeClosed || l.intentRefused == takeGone:
		l.remove(e)
		l.fx.changed = before
		return submitAnswer{refused: l.intentRefused}
	case e.submitter:
		return submitAnswer{steering: true}
	}
	answerQueued(e)
	return submitAnswer{}
}

// join gives an outside caller's entry e the state it takes on joining the queue: held while the chat's Bot is paused
// and e is injected (holdIfPaused), paused, with the pausedBy queuePaused names, while a stop pauses the queue, else
// pending.
func (l *runList) join(e *runEntry) {
	e.state = marotte.RunPending
	if by, paused := l.queuePaused(); paused {
		e.state, e.pausedBy, e.want = marotte.RunPaused, by, marotte.RunWantPrompt
	}
	l.holdIfPaused(e)
}

// answerQueued is the one section that answers e's submitter queued: it ends the wait and claims the composer
// settle, reporting whether the settle is owed.
func answerQueued(e *runEntry) bool {
	settle := e.submitter && e.opts.composer
	e.submitter, e.opts.composer = false, false
	return settle
}

// doorPlace is where a notify-door send went.
type doorPlace uint8

const (
	// doorPlaced: the send is a new entry (submit's answer says where).
	doorPlaced doorPlace = iota
	// doorReplaced: the caller's waiting entry took the send's text and keeps its id and place.
	doorReplaced
	// doorWithKAS: the caller's earlier entry is with kiro-cli as a steer, so the send adds nothing.
	doorWithKAS
	// doorTooBig: the send is past the draft cap and would wait behind a running turn; nothing changed.
	doorTooBig
)

// doorSend places a notify-door send: one waiting entry per caller, pending, paused or held for a paused Bot, since a caller's later wake
// supersedes its earlier one, and none beside one kiro-cli holds unread, which the agent reads anyway. A waiting entry
// is persisted with the list, so one paused or behind a running turn keeps the draft cap a user's queued row has. A
// send onto an entry a failed launch paused (failedLaunch) puts it back in order as a new send would join (join), so
// the caller's resend is the retry, paused while a stop pauses the queue. No submitter waits on a door entry. The
// string is the id of the entry that now holds the send's text, "" for doorTooBig.
func (l *runList) doorSend(e *runEntry, f *orderFacts, intentStamp uint64) (submitAnswer, doorPlace, string) {
	big := len(e.row.Text) > marotte.MaxDraftBytes
	for _, have := range l.entries[l.liveLen():] {
		if !sameWakeCaller(have, e) {
			continue
		}
		if place, ok := l.doorOnto(have, e, f, big); ok {
			if place == doorTooBig {
				return submitAnswer{}, place, ""
			}
			return submitAnswer{}, place, have.id
		}
	}
	if e.want == "" {
		e.want = marotte.RunWantEither
	}
	_, paused := l.queuePaused()
	if big && (paused || (l.botPaused && e.injected()) || l.waitsBehindTurn(e)) {
		return submitAnswer{}, doorTooBig, ""
	}
	return l.submit(e, f, intentStamp, false), doorPlaced, e.id
}

// doorOnto places the send e onto have, its caller's earlier entry, reporting false when have neither waits nor is
// with kiro-cli.
func (l *runList) doorOnto(have, e *runEntry, f *orderFacts, big bool) (doorPlace, bool) {
	waiting := have.state == marotte.RunPending || have.state == marotte.RunPaused || have.botHeld
	retake := have.failedLaunch && have.pausedBy == 0
	staysPaused := have.state == marotte.RunPaused || have.botHeld
	if retake {
		_, staysPaused = l.queuePaused()
	}
	switch {
	case waiting && big && (staysPaused || turnRuns(l.project())):
		return doorTooBig, true
	case waiting:
		have.row.Text, have.row.Parts = e.row.Text, nil
		l.touch()
		if retake {
			have.failedLaunch = false
			l.join(have)
			l.advance(f)
		}
		return doorReplaced, true
	case have.inFlight():
		return doorWithKAS, true
	}
	return doorPlaced, false
}

// waitsBehindTurn reports a door entry e that, appended now, would wait behind a running turn rather than be steered
// into it.
func (l *runList) waitsBehindTurn(e *runEntry) bool {
	entries := l.project()
	if !turnRuns(entries) {
		return false
	}
	probe := marotte.RunEntry{
		ID: e.id, Kind: marotte.RunKindRow, State: marotte.RunPending, Origin: e.origin, Row: e.row, Want: e.want,
	}
	return !l.steersOnceSettled(append(entries, probe), e.id)
}

// claimComposer is the open's claim on the composer settle: true for the one caller that settles.
func (l *runList) claimComposer(id string) bool {
	_, e := l.find(id)
	if e == nil || !e.opts.composer {
		return false
	}
	e.opts.composer = false
	return true
}

// idleAnswer is takeIdle's answer.
type idleAnswer uint8

const (
	idleGranted idleAnswer = iota
	// idleBusy refuses at once: a turn runs, or kiro-cli's state admits none.
	idleBusy
	// idleWait: the caller waits on lc.changed and asks again.
	idleWait
)

// takeIdle places a revert or a tangent summary, which run now or not at all. A revert ends the continue schedule:
// the continue would pick up the turn the rewind removes.
func (l *runList) takeIdle(e *runEntry, f *orderFacts, intentStamp uint64) idleAnswer {
	if _, have := l.find(e.id); have != nil {
		if have.live() {
			return idleGranted
		}
		return idleWait
	}
	n := l.liveLen()
	for _, h := range l.entries[:n] {
		if h.kind.TurnKind() && (h.state == marotte.RunRunning || h.state == marotte.RunStopping) &&
			(h != l.beside() || e.kind == marotte.RunKindRevert) {
			return idleBusy
		}
	}
	if !f.admit {
		return idleBusy
	}
	switch {
	case l.beside() != nil:
		l.insert(1, e)
	case n > 0:
		return idleWait
	default:
		l.insert(0, e)
	}
	if e.kind == marotte.RunKindRevert {
		l.endAutoContinue()
	}
	e.state = marotte.RunPending
	l.intent, l.intentStamp = e, intentStamp
	l.advance(f)
	l.intent = nil
	if e.live() {
		return idleGranted
	}
	return idleWait
}

// idleExpired is takeIdle's deadline, one section: a granted entry stays its caller's, an ungranted one goes.
func (l *runList) idleExpired(e *runEntry) bool {
	if e.live() {
		return true
	}
	l.remove(e)
	return false
}

// sendNow moves a row to the front of the pending entries and names the entry the press stops: stop's entry only
// while it is the lone live turn, starting or running (hasStop false names RunView.Cancel's target under the same
// rule). A named entry marks the press for the stop the caller then makes (readerStop). The press ends the continue
// schedule, as the user's send does.
func (l *runList) sendNow(id, stop string, hasStop bool) (*runEntry, error) {
	_, e := l.find(id)
	switch {
	case e == nil || e.kind != marotte.RunKindRow || !e.byUser():
		return nil, errRowNotQueued
	case e.state == marotte.RunHeld:
		return nil, errRowHeld
	case e.live(), e.inFlight():
		return nil, errRowSending
	}
	l.endAutoContinue()
	l.remove(e)
	e.state, e.pausedBy, e.pausedBefore, e.next = marotte.RunPending, 0, false, true
	l.insert(l.liveLen(), e)
	l.releaseHold(true)
	if !hasStop {
		stop = marotte.CancelTarget(l.project())
	}
	if l.liveLen() != 1 {
		return nil, nil
	}
	h := l.entries[0]
	if h.id != stop || !h.kind.TurnKind() || h.runEntry() ||
		(h.state != marotte.RunStarting && h.state != marotte.RunRunning) {
		return nil, nil
	}
	l.pressed = true
	return h, nil
}

// clearNext is the undo of a send-now whose stop was not delivered: the row keeps its place.
func (l *runList) clearNext(id string) {
	if _, e := l.find(id); e != nil && e.next {
		e.next = false
		l.touch()
	}
}

// leadSteer marks the user's steer handed to kiro-cli under id as send-now's, so the turn end that returns it unread
// makes it the next prompt's lead (marotte.Deliver), and marks the press for the stop that follows (readerStop); it
// reports whether one was marked.
func (l *runList) leadSteer(id string) bool {
	_, e := l.find(id)
	if e == nil || !e.inFlight() || !e.byUser() {
		return false
	}
	e.next, l.pressed = true, true
	l.touch()
	return true
}

// unqueue removes a pending, paused or held row or a compaction not taken, and a continue taken but not opened, whose
// reservation it answers for the caller to give back, as a stop's withdraw does: the continue's row stays drawn until
// its turn opens. A taken compaction answers errCompactLive; a steer kiro-cli holds errRowInKAS: only a clear of its
// buffer takes it back.
func (l *runList) unqueue(id string) (command.Reservation, error) {
	_, e := l.find(id)
	switch {
	case e != nil && e.kind == marotte.RunKindCompaction && !e.live():
		l.remove(e)
		return command.Reservation{}, nil
	case e != nil && e.kind == marotte.RunKindCompaction:
		return command.Reservation{}, errCompactLive
	case e == nil || e.row == nil:
		return command.Reservation{}, errRowNotQueued
	case e.autoContinue() && e.state == marotte.RunStarting && e.turnID == "":
		l.remove(e)
		return e.res, nil
	case e.live(), e.state == marotte.RunOffered:
		return command.Reservation{}, errRowSending
	case e.state == marotte.RunInKAS:
		return command.Reservation{}, errRowInKAS
	}
	l.remove(e)
	if e.attention() {
		l.attentionEnded(e.id, attnDiscarded)
	}
	return command.Reservation{}, nil
}

// openFacts name one turn open for turnOpened.
type openFacts struct {
	at     time.Time
	turnID string
	// admission is the reservation token a prompt-class open presents; zero for a wire open.
	admission uint64
	seq       uint64
	wire      bool
	bracketed bool
}

// turnOpened places a turn open by identity: a prompt-class open on the starting entry its token names, a wire open
// by replace-then-place. A prompt-class open no take names (a wiring error the caller logs) is listed as a live entry
// anyway, so nothing is taken beside a turn the list did not start.
func (l *runList) turnOpened(o openFacts) bool {
	if !o.wire {
		e := l.byToken(o.admission)
		if e == nil || e.state != marotte.RunStarting {
			l.insert(l.liveLen(), &runEntry{
				id: o.turnID, turnID: o.turnID, kind: marotte.RunKindTurn, origin: marotte.RunFromPrompt,
				state: marotte.RunStarting, released: true, steerable: true,
			})
			return false
		}
		e.turnID = o.turnID
		if e.handedBack {
			l.resent = &resentClaim{at: o.at, text: e.row.Text}
		}
		l.touch()
		return true
	}
	return l.wireOpened(o)
}

// wireOpened places a wire turn in two steps: it replaces a closing or run entry, then goes behind a running revert
// or compaction, else first.
func (l *runList) wireOpened(o openFacts) bool {
	l.owed = nil
	for _, h := range l.entries[:l.liveLen()] {
		if h.wire() && h.state != marotte.RunClosing {
			return false
		}
	}
	for _, h := range slices.Clone(l.entries[:l.liveLen()]) {
		if h.state == marotte.RunClosing || h.runEntry() {
			l.remove(h)
		}
	}
	l.wireSeq = o.seq
	l.insert(l.wireSlot(), &runEntry{
		id: o.turnID, turnID: o.turnID, kind: marotte.RunKindTurn, origin: marotte.RunFromWire,
		state: marotte.RunRunning, released: true, yields: !o.bracketed, steerable: o.bracketed,
	})
	return true
}

// wireSlot is where a wire open goes once step 1 replaced what it replaces: index 1 behind a running revert or
// compaction, else first.
func (l *runList) wireSlot() int {
	if slices.ContainsFunc(l.entries[:l.liveLen()], (*runEntry).tailless) {
		return 1
	}
	return 0
}

// turnSent marks the taken entry whose turn that is running and steerable before its session/prompt is written, so a
// send in that window waits to steer into it and the header already says running.
func (l *runList) turnSent(turnID string) {
	if _, e := l.byTurn(turnID); e != nil && e.state == marotte.RunStarting {
		e.state, e.steerable = marotte.RunRunning, true
		l.touch()
	}
}

// turnBound marks the entry whose turn kiro-cli's turn_start bound as started: a door entry it refused before may be
// offered into this one.
func (l *runList) turnBound(turnID string) {
	if _, e := l.byTurn(turnID); e != nil && e.live() {
		e.started = true
		l.steerRefused = nil
	}
}

// steerFate is how one offer of a row as a steer turned out, as the steer record learned it.
type steerFate uint8

const (
	fateNone steerFate = iota
	// fateInKAS: kiro-cli queued it, or its answer was lost while kiro-cli may hold it.
	fateInKAS
	// fateRead: the agent read it.
	fateRead
	// fateBack: kiro-cli refused it, or no turn could take it.
	fateBack
	// fateUnread: a turn end left it unread.
	fateUnread
	// fateGone: the reader removed it from the dock.
	fateGone
	// fateCleared: a clear of the user's took it out of kiro-cli's buffer, unread, and resent none of its words.
	fateCleared
	// fateBlocked: a UserPromptSubmit hook refused it and kiro-cli stored nothing; a resend meets the same hook.
	fateBlocked
)

// final reports a fate after which the steer record holds nothing of the offer.
func (f steerFate) final() bool { return f != fateNone && f != fateInKAS }

// entryFate is the fate of entry id's offer.
type entryFate struct {
	id    string
	offer uint64
	fate  steerFate
}

// steerFates applies the fates the steer record reported, each only to the offer it names: an entry put back and
// offered again since is not moved by its earlier offer's fate.
func (l *runList) steerFates(fs []entryFate) {
	for _, f := range fs {
		_, e := l.find(f.id)
		if e == nil || e.offer != f.offer {
			continue
		}
		switch f.fate {
		case fateInKAS:
			l.steerQueued(f.id)
		case fateRead, fateGone:
			l.steerRead(f.id, f.fate == fateGone)
		case fateBack:
			l.steerBack(f.id)
		case fateUnread:
			l.turnEnded([]string{f.id})
		case fateCleared:
			l.steerCleared(f.id)
		case fateBlocked:
			l.steerBlocked(f.id)
		case fateNone:
		}
	}
}

// steerQueued is kiro-cli's acceptance of an offered steer into its buffer.
func (l *runList) steerQueued(id string) {
	if _, e := l.find(id); e != nil && e.state == marotte.RunOffered {
		e.state = marotte.RunInKAS
		l.touch()
	}
}

// steerBack returns a steer kiro-cli refused or cleared to pending at its place. The user's waits for a turn of its
// own, as a send with no turn to steer into does; a door entry is not offered again until kiro-cli starts a turn
// or a turn closes clean, so a full buffer is not retried in a loop.
func (l *runList) steerBack(id string) {
	_, e := l.find(id)
	if e == nil || !e.inFlight() {
		return
	}
	l.returned(e)
	if e.byUser() {
		e.want = marotte.RunWantPrompt
	} else {
		l.steerRefused = append(l.steerRefused, e.id)
	}
}

// returned puts a steer kiro-cli gave back on the list at its place: held for a paused Bot when injected, paused when
// the reader's stop stamped it (holdReturns) or holds the queue, or when the reader's send released its stamp
// (afterSend), else pending. The
// user's ends the continue schedule as a send does: it goes as the user's own next prompt.
func (l *runList) returned(e *runEntry) {
	if e.byUser() {
		l.endAutoContinue()
	}
	e.state = marotte.RunPending
	if e.pausedBy == 0 && l.held() {
		e.pausedBy, _ = l.queuePaused()
	}
	if e.pausedBy != 0 || e.afterSend {
		e.state, e.want = marotte.RunPaused, marotte.RunWantPrompt
	}
	e.afterSend, e.failedLaunch = false, false
	l.touch()
	l.holdIfPaused(e)
}

// steerCleared returns a steer a clear took out of kiro-cli's buffer (the user's, or a reloaded session's post-load
// clear) to pending, still steerable, a door entry behind every waiting user entry: kiro-cli never read it, and its
// words are never resent inside the user's.
func (l *runList) steerCleared(id string) {
	_, e := l.find(id)
	if e == nil || !e.inFlight() {
		return
	}
	if e.attention() {
		l.endAttention(e)
		return
	}
	l.returned(e)
	l.doorsBehindUsers()
}

// steerBlocked takes a steer a UserPromptSubmit hook refused off the list, never to be sent again. Its submitter is
// answered steered, as a prompt's POST answers before its turn closes on the block; the log's note carries the block.
// An attention entry stays owed to the ledger, as a blocked attention prompt does.
func (l *runList) steerBlocked(id string) {
	_, e := l.find(id)
	if e == nil || !e.inFlight() {
		return
	}
	if e.attention() {
		l.endAttention(e)
		return
	}
	if e.submitter && e.launch != nil {
		answerSteered(e)
	}
	l.remove(e)
}

// steerRead takes a steer off the list once the agent read it or the reader removed it from the dock (gone). An
// attention entry the agent read is carried by the running turn, whose close is its end.
func (l *runList) steerRead(id string, gone bool) {
	_, e := l.find(id)
	if e == nil || !e.inFlight() {
		return
	}
	if e.submitter && e.launch != nil {
		answerSteered(e)
	}
	l.remove(e)
	if !e.attention() {
		return
	}
	switch head := l.headTurn(); {
	case gone:
		l.attentionEnded(e.id, attnDiscarded)
	case head == "" && l.lastClose.entryID != "":
		l.attentionEnded(e.id, l.lastClose.outcome)
	case head == "":
		l.attentionEnded(e.id, attnLost)
	default:
		if l.attentionCarriers == nil {
			l.attentionCarriers = map[string][]string{}
		}
		l.attentionCarriers[head] = append(l.attentionCarriers[head], e.id)
		l.fx.attentionRead = true
	}
}

// attentionEntry is where attention entry id stands: on the list, or carried by the turn that read it.
func (l *runList) attentionEntry(id string) attnEntry {
	if _, e := l.find(id); e != nil {
		switch {
		case e.state == marotte.RunPending || e.state == marotte.RunPaused || e.botHeld:
			return attnEntryWaiting
		case e.inFlight():
			return attnEntryUnread
		}
		return attnEntryCarried
	}
	for _, ids := range l.attentionCarriers {
		if slices.Contains(ids, id) {
			return attnEntryCarried
		}
	}
	return attnEntryGone
}

// headTurn is the running turn a steer is read in: the live steerable turn, else the first live turn not closing; ""
// with none, as when the turn the steer was read in has closed already.
func (l *runList) headTurn() string {
	live := l.entries[:l.liveLen()]
	for _, e := range live {
		if e.steerable && e.turnID != "" {
			return e.turnID
		}
	}
	for _, e := range live {
		if e.turnID != "" && e.state != marotte.RunClosing {
			return e.turnID
		}
	}
	return ""
}

// endAttention takes an attention entry kiro-cli handed back unread or a clear took out of its buffer off the list:
// its re-delivery is the ledger's, on its backoff and with its lines rebuilt.
func (l *runList) endAttention(e *runEntry) {
	l.remove(e)
	l.attentionEnded(e.id, attnLost)
}

// turnEnded returns the steers a turn end left unread to pending at their places, marked Unread (one sender's run of
// them is one prompt), the user's as turns of their own. Every waiting door entry then goes behind every waiting user
// entry: a wake was delivered once or not at all, and its caller sends again while it stays unread.
func (l *runList) turnEnded(unread []string) {
	for _, id := range unread {
		_, e := l.find(id)
		if e == nil || !e.inFlight() {
			continue
		}
		if e.attention() {
			l.endAttention(e)
			continue
		}
		e.unread = true
		l.returned(e)
		if e.byUser() {
			e.want = marotte.RunWantPrompt
		}
	}
	l.doorsBehindUsers()
}

// doorsBehindUsers moves the pending or paused door entries ahead of the last waiting user entry to just behind it,
// keeping both senders' own orders. A continue stays ahead: it continues the turn the user's rows were sent behind.
func (l *runList) doorsBehindUsers() {
	n := l.liveLen()
	last := -1
	for i := n; i < len(l.entries); i++ {
		if e := l.entries[i]; e.kind == marotte.RunKindRow && e.byUser() && (e.state == marotte.RunPending ||
			e.state == marotte.RunPaused || e.inFlight()) {
			last = i
		}
	}
	var doors []*runEntry
	rest := l.entries[:n:n]
	for i := n; i < len(l.entries); i++ {
		e := l.entries[i]
		if i < last && e.waitingDoor() {
			doors = append(doors, e)
			continue
		}
		rest = append(rest, e)
		if i == last {
			rest = append(rest, doors...)
		}
	}
	if len(doors) > 0 {
		l.entries = rest
		l.touch()
	}
}

// waitingDoor reports a pending or paused door entry: a row with a caller, a continue excepted.
func (e *runEntry) waitingDoor() bool {
	return !e.byUser() && !e.autoContinue() && e.kind == marotte.RunKindRow &&
		(e.state == marotte.RunPending || e.state == marotte.RunPaused)
}

// listClose are one turn close's facts for turnClosed.
type listClose struct {
	// account is the account signed in at the close, which a resend is bound to.
	account resendAccount
	// at is when the turn closed, which starts its resend's window.
	at     time.Time
	turnID string
	// retryID is the message id a retry would take.
	retryID string
	// outcome is the closed turn's outcome, the end of every attention entry it carried.
	outcome marotte.TurnOutcome
	seq     uint64
	clean   bool
	// handoff: marotte closed a fold-opened turn to send its next call (closerPromptHandoff).
	handoff bool
	// throttled: the turn failed on a model throttle, which holds the model gate's starts.
	throttled bool
	// autoContinue: the throttled turn is one marotte continues by itself (listCloseOf).
	autoContinue bool
	// emptyRetry: the closed turn ended clean on the wire with nothing emitted.
	emptyRetry bool
	// unbound: kiro-cli never received the closed turn's prompt (no turn_bind).
	unbound bool
	// resend is the remedy whose success re-sends the closed turn's prompt, which never ran.
	resend resendRemedy
}

// turnClosed acts on the entry whose turn closed, wherever it sits.
func (l *runList) turnClosed(c *listClose, f *orderFacts) {
	for _, id := range l.attentionCarriers[c.turnID] {
		l.attentionEnded(id, c.outcome)
	}
	delete(l.attentionCarriers, c.turnID)
	l.lastClose = attentionClose{entryID: c.turnID, outcome: c.outcome}
	i, e := l.byTurn(c.turnID)
	if e == nil || !e.live() {
		return
	}
	if e.attention() {
		l.attentionEnded(e.id, c.outcome)
	}
	n := l.liveLen()
	stopped := e.state == marotte.RunStopping
	e.state, e.steerable, e.clean = marotte.RunClosing, false, c.clean
	l.touch()
	if c.resend != resendNone && !stopped {
		l.oweResend(e, c)
	}
	if c.clean {
		l.steerRefused = nil
	}
	if n == 2 && l.closedBeside(i, e, c, stopped) {
		return
	}
	retry := retryOwed(e, c, f)
	l.stopped = stopped
	if !c.handoff {
		l.pauseRule(c.clean || retry, l.stopped)
	}
	l.afterHeadClose(e, c, retry)
	if !stopped && !c.handoff {
		l.scheduleContinue(e, c, f)
	}
}

// retryOwed reports an empty turn of a retry-marked prompt that no later turn or stop overtook: its re-send goes after
// every row queued before it, so its close unpauses them as a clean close does.
func retryOwed(e *runEntry, c *listClose, f *orderFacts) bool {
	return e.retry && c.emptyRetry && f.nextSeq <= c.seq && (f.stopSeq == 0 || f.stopSeq < c.seq) &&
		e.row != nil && c.retryID != ""
}

// afterHeadClose inserts what the chat's last close owes: the re-send of an empty turn (retry), after the rows already
// queued.
func (l *runList) afterHeadClose(e *runEntry, c *listClose, retry bool) {
	if retry {
		row := promptOf(e)
		l.insertPending(&runEntry{
			id: c.retryID, kind: marotte.RunKindRetry, origin: marotte.RunFromRetry, state: marotte.RunPending,
			row: &row, afterSeq: c.seq, replaces: c.turnID,
		})
	}
}

// oweResend parks the prompt e's turn sent as the chat's owed resend: a user's row only, since a door entry and an
// attention wake have their own redelivery, and never one with an attachment or a `#` reference, whose file may have
// changed by the remedy's success.
func (l *runList) oweResend(e *runEntry, c *listClose) {
	if !e.byUser() || e.kind != marotte.RunKindRow || e.row == nil {
		return
	}
	row := promptOf(e)
	if len(row.Attachments) > 0 || command.HasMention(row.Text) {
		return
	}
	// The failed turn's open already carried these steer keys.
	row.Resends = nil
	l.owed = &owedResend{account: c.account, at: c.at, row: row, seq: c.seq, remedy: c.resend, retry: e.retry}
	if c.resend == resendSignIn && c.unbound {
		l.owed.handedBack = row.Text
	}
}

// releaseResend puts the resend remedy releases at now on the list under id, at the head of the waiting entries,
// where the failed prompt stood, so the rows its broken close paused stay behind it. It reports false when the owed
// resend waits on another remedy, which it keeps, or when nothing is owed, a stop was asked for at or after the failed
// turn, the failure is older than resendWindow, or took finds the handed-back words no longer in the message box.
// A draft still empty before the client saved the words back keeps the debt for draftSaved.
func (l *runList) releaseResend(f *orderFacts, id string, remedy resendRemedy, now time.Time, took func(text string) draftFind) bool {
	if l.owed == nil || l.owed.remedy != remedy {
		return false
	}
	return l.release(f, id, now, took)
}

// draftSaved is the chat's draft saved as text: the words handed back mark the debt restored, or release it under
// id once its remedy has already succeeded (releaseResend's rules).
func (l *runList) draftSaved(f *orderFacts, id, text string, now time.Time, took func(text string) draftFind) bool {
	owed := l.owed
	switch {
	case owed == nil || owed.handedBack == "":
		return false
	case !owed.met:
		if text == owed.handedBack {
			owed.restored = true
		}
		return false
	}
	return l.release(f, id, now, took)
}

func (l *runList) release(f *orderFacts, id string, now time.Time, took func(text string) draftFind) bool {
	owed := l.owed
	l.owed = nil
	if (f.stopSeq != 0 && f.stopSeq >= owed.seq) || now.Sub(owed.at) > resendWindow ||
		(f.account != nil && owed.account.foreign(f.account())) {
		return false
	}
	if owed.handedBack != "" {
		found := draftMoved
		if took != nil {
			found = took(owed.handedBack)
		}
		if found == draftEmpty && !owed.restored {
			owed.met, l.owed = true, owed
			return false
		}
		if found != draftTaken {
			return false
		}
	}
	row := owed.row
	row.ID = id
	l.insert(l.liveLen(), &runEntry{
		id: id, kind: marotte.RunKindRow, origin: marotte.RunFromRetry, state: marotte.RunPending,
		want: marotte.RunWantPrompt, row: &row, afterSeq: owed.seq, retry: owed.retry, account: owed.account,
		handedBack: owed.handedBack != "",
	})
	return true
}

// takenDraft is the words a handed-back resend took from the message box, at now: its own while it is on the list,
// then the claim its turn's open left; "" when neither stands.
func (l *runList) takenDraft(now time.Time) string {
	for _, e := range l.entries {
		if e.handedBack {
			return e.row.Text
		}
	}
	if l.resent != nil && now.Sub(l.resent.at) <= resendWindow {
		return l.resent.text
	}
	return ""
}

// resending reports text as the words a handed-back resend took (takenDraft), so another device's send of them is
// the same message.
func (l *runList) resending(text string, now time.Time) bool {
	taken := l.takenDraft(now)
	return taken != "" && strings.TrimSpace(taken) == strings.TrimSpace(text)
}

// draftWritten drops the resend's claim once the user saves other words in the message box.
func (l *runList) draftWritten(text string) {
	if l.resent != nil && strings.TrimSpace(text) != "" && strings.TrimSpace(text) != strings.TrimSpace(l.resent.text) {
		l.resent = nil
	}
}

// dropForeignResends drops the owed resend and every released one not yet taken that another account than now owes,
// reporting whether it dropped any.
func (l *runList) dropForeignResends(now resendAccount) bool {
	dropped := l.owed != nil && l.owed.account.foreign(now)
	if dropped {
		l.owed = nil
	}
	n := len(l.entries)
	l.entries = slices.DeleteFunc(l.entries, func(e *runEntry) bool {
		return e.resend() && !e.live() && e.account.foreign(now)
	})
	if len(l.entries) != n {
		l.touch()
		dropped = true
	}
	return dropped
}

// promptOf is the prompt e's take sent: an Unread lead's composed with the rows it joined (composedRow), else its row.
func promptOf(e *runEntry) marotte.QueuedPrompt {
	if e.unread {
		return composedRow(e)
	}
	return *e.row
}

// closedBeside is turnClosed's arms for a two-entry prefix, reporting whether one applied: a wire turn closing while
// the turn taken beside it is live goes at once; the second entry's close happens in place and decides nothing, since
// the chat's next close does.
func (l *runList) closedBeside(i int, e *runEntry, c *listClose, stopped bool) bool {
	other := l.entries[1-i]
	switch {
	case i == 0 && e.wire() && !other.kiroCLI() && other.kind.TurnKind() &&
		(other.state == marotte.RunStarting || other.state == marotte.RunRunning):
		l.remove(e)
		l.stopped = stopped
		if !c.handoff {
			l.pauseRule(c.clean, stopped)
		}
		return true
	case i == 1:
		return true
	}
	return false
}

// pauseRule is a head close's effect on the rows waiting: a stopped turn's close leaves them as its stop paused them,
// even when it ended clean (a superseded wire turn, or a reply that finished before the cancel landed), so they go
// only after the next turn; a clean close unpauses them unless the reader's stop holds the queue (held).
func (l *runList) pauseRule(clean, stopped bool) {
	switch {
	case stopped:
	case clean:
		if !l.held() {
			l.unpauseRows()
		}
	default:
		l.pauseRows(0)
	}
}

// endsChanged applies the steer queue's pending-end count read at seq, dropping a read older than one applied: a held
// close's take waits while an end is owed.
func (l *runList) endsChanged(seq uint64, n int) {
	if seq < l.endsSeq {
		return
	}
	l.endsSeq = seq
	l.endsOwed = n > 0
}

// tailEnded is a close tail's end, naming the closing entry it ran for. A stand-down ends that entry outright.
func (l *runList) tailEnded(id string, standDown bool) {
	_, e := l.find(id)
	if e == nil || e.state != marotte.RunClosing {
		return
	}
	e.tailDone = true
	if standDown {
		l.remove(e)
		return
	}
	l.endIfDone(e)
}

// reservationReleased records a take's reservation given back. A starting entry whose turn never opened only
// records it: launched, which follows, puts it back or removes it.
func (l *runList) reservationReleased(token uint64) {
	e := l.byToken(token)
	if e == nil {
		return
	}
	e.released = true
	if e.state == marotte.RunStarting && e.turnID == "" {
		return
	}
	l.endIfDone(e)
}

// launchRefusal is why a take's launch did not open its turn.
type launchRefusal uint8

const (
	launchOpened launchRefusal = iota
	// launchFailed: any other error before the open: the chat closed or was deleted since the take's stamp, or
	// kiro-cli refused the launch.
	launchFailed
	// launchWithdrawn: a stop withdrew the take (command.ErrTakeWithdrawn).
	launchWithdrawn
	// launchRuleWithdrawn: a rule's row whose event is no longer due (command.ErrRuleEventWithdrawn).
	launchRuleWithdrawn
)

// launched is the launch result of the take token names. Only a refusal before the open changes the list, and only
// while that take is the entry's (a stop can withdraw a take and the entry be taken again). It reports whether the
// row went from the list because its submitter still waits (the POST answers the refusal; the client keeps the
// draft).
func (l *runList) launched(id string, token uint64, turnID string, refusal launchRefusal, err error) (removed bool) {
	_, e := l.find(id)
	if e == nil {
		return false
	}
	if refusal == launchOpened {
		if e.launch != nil {
			e.launch.finish(turnID, err, false, false)
		}
		return false
	}
	if e.state != marotte.RunStarting || e.turnID != "" || e.res.Token != token {
		return false
	}
	switch {
	case e.origin == marotte.RunFromSummary, e.origin == marotte.RunFromRetry, e.autoContinue(), refusal == launchRuleWithdrawn:
		l.remove(e)
	case e.attention() && refusal == launchFailed:
		l.endAttention(e)
	case e.submitter && refusal != launchWithdrawn:
		e.submitter, e.opts.composer = false, false
		l.remove(e)
		removed = true
	default:
		l.requeue(e, 0)
		e.failedLaunch = e.origin == marotte.RunFromNotify && refusal == launchFailed
	}
	if e.launch != nil {
		e.launch.finish("", err, false, false)
	}
	return removed
}

// stopArm is how the glue carries out a stop stopHead applied.
type stopArm uint8

const (
	// stopNothing: the target names no entry a stop may stop.
	stopNothing stopArm = iota
	// stopRunning: a running turn (or a wire turn and the sent prompt beside it): one session/cancel.
	stopRunning
	// stopRun: kiro-cli's run with no turn here: one session/cancel; the rows are paused as for a turn.
	stopRun
	// stopWithdraw: a take whose turn has not opened: give back res, write nothing.
	stopWithdraw
	// stopUnsent: an opened, unsent turn: mark it stopped so its send gate refuses it.
	stopUnsent
	// stopSession: a plain stop on an idle list: the session's open asks are answered and one session/cancel is
	// written, as kiro-cli may still be working on something no entry names; no entry changes.
	stopSession
)

// stopPlan is what stopHead changed and what the glue owes.
type stopPlan struct {
	entry *runEntry
	res   command.Reservation
	arm   stopArm
}

// stopHead stops the live entry target names, or with target "" the one RunView.Cancel names (the session itself
// on an idle list). It never stops a revert, a stopping or closing entry, or anything not live.
func (l *runList) stopHead(target string, token uint64) stopPlan {
	if target == "" && l.liveLen() == 0 {
		return stopPlan{arm: stopSession}
	}
	i, e := l.stopTarget(target)
	if e == nil {
		return stopPlan{}
	}
	mark := func(x *runEntry) {
		x.prior, x.stopBy, x.state = x.state, token, marotte.RunStopping
		l.touch()
	}
	switch {
	case e.runEntry():
		mark(e)
		l.pauseRows(token)
		return stopPlan{entry: e, arm: stopRun}
	case e.state == marotte.RunStarting && e.turnID == "":
		res := e.res
		l.pauseRows(token)
		// A stopped resend is the user's no to it: requeued, a later Resume would send it after all.
		if e.resend() {
			l.remove(e)
		} else {
			l.requeue(e, token)
		}
		return stopPlan{entry: e, res: res, arm: stopWithdraw}
	case e.state == marotte.RunStarting:
		mark(e)
		l.pauseRows(token)
		l.requeueUnsent(e, token)
		return stopPlan{entry: e, arm: stopUnsent}
	}
	l.stopRunningAt(i, token, mark)
	return stopPlan{entry: e, arm: stopRunning}
}

// readerStop is every stop the reader makes (Cancel, the composer's stop, a send-now press's stop): stopHead, the
// continue schedule's end, then, when the stop paused the queue, holdReturns. A press (sendNow or leadSteer marked its
// lead) is the reader's send, so what it paused waits only for the lead's clean close (releaseHold).
func (l *runList) readerStop(target string, token uint64) stopPlan {
	press := l.pressed
	l.pressed = false
	plan := l.stopHead(target, token)
	l.endAutoContinue()
	if l.pausing == token {
		l.holdReturns(token, press)
	}
	if press {
		l.releaseHold(true)
	}
	return plan
}

// stopTarget is the live starting or running turn stopHead's target names, with its index, or nil.
func (l *runList) stopTarget(target string) (int, *runEntry) {
	n := l.liveLen()
	if target == "" {
		target = marotte.CancelTarget(l.project())
	}
	i, e := l.find(target)
	if e == nil || i >= n || !e.kind.TurnKind() || (e.state != marotte.RunStarting && e.state != marotte.RunRunning) {
		return i, nil
	}
	return i, e
}

// stopRunningAt marks the running entry at i stopping. With kiro-cli's wire turn beside a sent, unbound prompt, one
// session/cancel stops both turns, so the other is marked too and the stop pauses the rows whichever was named; a stop
// of the head, or of kiro-cli's turn behind a revert or compaction head, pauses them too.
func (l *runList) stopRunningAt(i int, token uint64, mark func(*runEntry)) {
	mark(l.entries[i])
	both := l.liveLen() == 2 && l.entries[0].wire() && l.entries[1].kind.TurnKind() && !l.entries[1].kiroCLI()
	if both {
		if other := l.entries[1-i]; other.state == marotte.RunRunning {
			mark(other)
		}
	}
	if i == 0 || both || l.entries[0].tailless() {
		l.pauseRows(token)
	}
}

// stopUndone restores what the stop with that token marked, when its session/cancel was not delivered: entries
// still stopping whose turn is still open (open reports it) go back to their prior state, rows it paused that are
// still paused go back to pending, and steers it stamped (holdReturns) are unstamped.
func (l *runList) stopUndone(token uint64, open func(turnID string) bool) {
	if token == 0 {
		return
	}
	for _, e := range l.entries {
		switch {
		case e.stopBy == token && e.state == marotte.RunStopping && (e.runEntry() || open(e.turnID)):
			e.state, e.stopBy, e.prior = e.prior, 0, ""
			l.touch()
		case e.pausedBy == token && e.state == marotte.RunPaused:
			if !e.pausedBefore {
				e.state = marotte.RunPending
			}
			e.pausedBy, e.pausedBefore = 0, false
			l.touch()
		case e.pausedBy == token && e.inFlight():
			e.pausedBy = 0
		}
	}
	if l.pausing == token {
		l.pausing = 0
	}
}

// endLife is the section that ends the life: every waiter is answered with the chat's close, and the list the next
// life starts from (rows only, the waited-on takes left out, an unopened take's joined rows kept) is returned for the
// life's last write, with the steers kiro-cli was handed, which that list leaves out (marotte.SanitizeRun), and the
// attention entries the life's end lost, which no list keeps: the ledger re-delivers them.
func (l *runList) endLife() (next, steers []marotte.RunEntry, lost []string) {
	l.ended = true
	var keep []marotte.RunEntry
	for _, e := range l.entries {
		if e.attention() {
			lost = append(lost, e.id)
			continue
		}
		if e.launch != nil && e.submitter && e.turnID == "" {
			e.submitter, e.opts.composer = false, false
			e.launch.finish("", marotte.ErrChatClosedDuringCall, false, false)
			continue
		}
		keep = append(keep, e.withJoined()...)
	}
	for _, turn := range slices.Sorted(maps.Keys(l.attentionCarriers)) {
		lost = append(lost, l.attentionCarriers[turn]...)
	}
	l.attentionCarriers = nil
	return marotte.SanitizeRun(keep, false), handedSteers(keep), lost
}

// handedSteers is the entries kiro-cli was handed as steers: offered, or in its buffer.
func handedSteers(entries []marotte.RunEntry) []marotte.RunEntry {
	var out []marotte.RunEntry
	for _, e := range entries {
		if e.Row != nil && (e.State == marotte.RunOffered || e.State == marotte.RunInKAS) {
			out = append(out, e)
		}
	}
	return out
}

func (e *runEntry) project() marotte.RunEntry {
	return marotte.RunEntry{
		Row: e.row, ID: e.id, Kind: e.kind, State: e.state, Origin: e.origin, Turn: e.turnID, Next: e.next,
		Steerable: e.steerable, Yields: e.yields, Admits: e.admits, Want: e.want, Unread: e.unread,
		StopPaused: e.stopPaused(), FailedLaunch: e.failedLaunch, AutoContinue: e.auto, BotHeld: e.botHeld || e.botReleased,
	}
}

// stopPaused reports a row the reader's stop paused, which waits for the reader's send or Resume.
func (e *runEntry) stopPaused() bool {
	return e.state == marotte.RunPaused && e.pausedBy != 0
}

// loadedStop is the pausedBy of a stop-paused row no stop's undo may unpause: one the stored list marks stop-paused,
// in the life that loads it, or one that joined once its stop's turn was gone (queuePaused). No stop has this token.
const loadedStop = ^uint64(0)

// load seeds a new life's list from the stored one (SanitizeRun ran on it) and the stored version. A row a stop
// paused stays paused by it, so the queue stays paused for a row an outside caller sends (queuePaused). An attention
// entry, which only a crash between writes leaves stored, is dropped: the ledger re-derives its wake.
func (l *runList) load(entries, stored []marotte.RunEntry, version uint64) {
	l.entries = nil
	for i := range entries {
		re := entries[i]
		if re.Origin == marotte.RunFromNotify && re.Row != nil && re.Row.Caller != nil &&
			re.Row.Caller.Kind == marotte.CallerKindMarotte {
			continue
		}
		e := &runEntry{
			id: re.ID, kind: re.Kind, state: re.State, origin: re.Origin, row: re.Row, next: re.Next,
			want: re.Want, unread: re.Unread, failedLaunch: re.FailedLaunch,
			botHeld: re.BotHeld && re.State == marotte.RunHeld, botReleased: re.BotHeld && re.State != marotte.RunHeld,
		}
		if re.StopPaused && re.State == marotte.RunPaused {
			e.pausedBy = loadedStop
		}
		l.entries = append(l.entries, e)
	}
	l.stored, l.version = stored, version
}

// loadBotPause is the record's Pause Bot bit for a loaded list: a paused Bot holds what joins from now on and holds
// again a row an earlier Resume released, and a row held for a Bot resumed while the chat had no live list is
// released, as Resume Bot releases it on a live one.
func (l *runList) loadBotPause(paused bool) {
	l.botPaused = paused
	if paused {
		for _, e := range l.entries {
			if e.botReleased {
				l.holdIfPaused(e)
			}
		}
		return
	}
	if slices.ContainsFunc(l.entries, func(e *runEntry) bool { return e.botHeld }) {
		l.releaseBotHeld()
	}
}
