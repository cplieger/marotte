package marotte

import (
	"slices"

	"github.com/cplieger/marotte/internal/wirenum"
)

// RunEntryKind is what a run-order entry runs.
type RunEntryKind string

const (
	// RunKindTurn is a turn no row started: kiro-cli's own (origin wire or run), or a tangent's summary.
	RunKindTurn RunEntryKind = "turn"
	// RunKindRow is a queued message.
	RunKindRow RunEntryKind = "row"
	// RunKindRetry is the one re-send of a prompt whose turn produced nothing.
	RunKindRetry RunEntryKind = "retry"
	// RunKindRevert is a rewind's checkpoint revert.
	RunKindRevert RunEntryKind = "revert"
	// RunKindCompaction is the reader's compaction press: it runs once nothing is live, and nothing is delivered while
	// it runs, since kiro-cli drops a summary when a prompt or steer reaches the session under it
	// (kirodotdev/Kiro#12483).
	RunKindCompaction RunEntryKind = "compaction"
)

// Values lists RunEntryKind's wire members in declaration order.
func (RunEntryKind) Values() []string {
	return []string{
		string(RunKindTurn),
		string(RunKindRow),
		string(RunKindRetry),
		string(RunKindRevert),
		string(RunKindCompaction),
	}
}

// TurnKind reports a kind whose take opens a turn.
func (k RunEntryKind) TurnKind() bool {
	return k == RunKindTurn || k == RunKindRow || k == RunKindRetry
}

// RunEntryState is where an entry stands in the run order.
type RunEntryState string

const (
	// RunPending waits its turn.
	RunPending RunEntryState = "pending"
	// RunPaused is a row a stop or a broken close left, or a compaction a stop left: a broken close's waits for the
	// next clean turn end or a send-now, a reader's stop's (StopPaused) for the reader's next send, a send-now or
	// Resume.
	RunPaused RunEntryState = "paused"
	// RunHeld is a row from before a restart, a carried row, or one an outside sender sent a paused Bot (BotHeld):
	// shown, never taken.
	RunHeld RunEntryState = "held"
	// RunOffered is a row handed to kiro-cli as a steer, its answer not in yet.
	RunOffered RunEntryState = "offered"
	// RunInKAS is a row kiro-cli queued as a steer and has not read yet.
	RunInKAS RunEntryState = "in_kas"
	// RunStarting is taken and granted, its call not written yet.
	RunStarting RunEntryState = "starting"
	// RunRunning is live and written.
	RunRunning RunEntryState = "running"
	// RunStopping is a turn the reader stopped, still open.
	RunStopping RunEntryState = "stopping"
	// RunClosing is a closed turn whose close tail still runs.
	RunClosing RunEntryState = "closing"
)

// Values lists RunEntryState's wire members in declaration order.
func (RunEntryState) Values() []string {
	return []string{
		string(RunPending),
		string(RunPaused),
		string(RunHeld),
		string(RunOffered),
		string(RunInKAS),
		string(RunStarting),
		string(RunRunning),
		string(RunStopping),
		string(RunClosing),
	}
}

// Live reports a state that holds the chat: live entries form the list's prefix.
func (s RunEntryState) Live() bool {
	return s == RunStarting || s == RunRunning || s == RunStopping || s == RunClosing
}

// RunEntryOrigin is the path that put an entry on the list.
type RunEntryOrigin string

// The paths that put an entry on the list: a message's (prompt to carried), kiro-cli's (wire, run), a rewind's, the
// notify door's, marotte's continue after a turn that failed on a model throttle, and the reader's compaction press.
const (
	RunFromPrompt  RunEntryOrigin = "prompt"
	RunFromQueue   RunEntryOrigin = "queue"
	RunFromTangent RunEntryOrigin = "tangent"
	RunFromSummary RunEntryOrigin = "summary"
	// RunFromRetry is marotte's re-send of a prompt whose turn already closed: the empty retry (kind retry) or an
	// owed resend its remedy released (kind row). Neither outlives the life that owes it.
	RunFromRetry    RunEntryOrigin = "retry"
	RunFromWire     RunEntryOrigin = "wire"
	RunFromRun      RunEntryOrigin = "run"
	RunFromCarried  RunEntryOrigin = "carried"
	RunFromRewind   RunEntryOrigin = "rewind"
	RunFromNotify   RunEntryOrigin = "notify"
	RunFromThrottle RunEntryOrigin = "throttle"
	RunFromCompact  RunEntryOrigin = "compact"
)

// Values lists RunEntryOrigin's wire members in declaration order.
func (RunEntryOrigin) Values() []string {
	return []string{
		string(RunFromPrompt),
		string(RunFromQueue),
		string(RunFromTangent),
		string(RunFromSummary),
		string(RunFromRetry),
		string(RunFromWire),
		string(RunFromRun),
		string(RunFromCarried),
		string(RunFromRewind),
		string(RunFromNotify),
		string(RunFromThrottle),
		string(RunFromCompact),
	}
}

// endsWithLife reports an origin whose entries no new life keeps: a re-send and a continue, whose turn or schedule
// belongs to the life that owed it.
func (o RunEntryOrigin) endsWithLife() bool { return o == RunFromRetry || o == RunFromThrottle }

// RunWant is how a waiting row may be delivered, fixed when it is placed.
type RunWant string

const (
	// RunWantEither may be steered into a running turn or taken as its own turn.
	RunWantEither RunWant = "either"
	// RunWantPrompt is only ever taken as its own turn.
	RunWantPrompt RunWant = "prompt"
)

// Values lists RunWant's wire members in declaration order.
func (RunWant) Values() []string {
	return []string{string(RunWantEither), string(RunWantPrompt)}
}

// AutoContinue is one attempt of the continue marotte queues by itself after a turn that failed on a model throttle.
type AutoContinue struct {
	// DueAt is when the queue of continues across chats releases the attempt, in Unix milliseconds; the model gate
	// can hold it longer.
	DueAt    wirenum.Int64 `json:"due_at"`
	Attempt  wirenum.Int   `json:"attempt"`
	Attempts wirenum.Int   `json:"attempts"`
}

// RunEntry is one entry of Chat.Run, in run order: the live entries first, then what runs after them.
type RunEntry struct {
	// Row is a row or retry entry's message.
	Row *QueuedPrompt `json:"row,omitempty"`
	// AutoContinue is set on a continue entry (origin throttle).
	AutoContinue *AutoContinue  `json:"auto_continue,omitempty"`
	ID           string         `json:"id"`
	Kind         RunEntryKind   `json:"kind"`
	State        RunEntryState  `json:"state"`
	Origin       RunEntryOrigin `json:"origin"`
	// Turn is the turn id once the entry's turn opened: the transcript then shows its message.
	Turn string  `json:"turn,omitempty"`
	Want RunWant `json:"want,omitempty"`
	// Next marks the row send_queued_now moved to the front.
	Next bool `json:"next,omitempty"`
	// Unread marks a row a turn end left unread in kiro-cli's steer buffer: one sender's run of them is one prompt.
	Unread    bool `json:"unread,omitempty"`
	Steerable bool `json:"steerable,omitempty"`
	// Yields marks a fold-opened wire turn, which owes no close: a turn-kind take goes beside it.
	Yields bool `json:"yields,omitempty"`
	// Admits, with Yields, is whether kiro-cli's state admits a take beside it now.
	Admits bool `json:"admits,omitempty"`
	// StopPaused marks a paused row the reader's stop paused: the queue is paused until the reader sends, sends a row
	// now or resumes it.
	StopPaused bool `json:"stop_paused,omitempty"`
	// FailedLaunch marks a paused wake whose turn failed to open after its caller was answered: the caller's next
	// send puts it back in order.
	FailedLaunch bool `json:"failed_launch,omitempty"`
	// BotHeld marks a row an outside sender sent a paused Bot: held, only the Bot's Resume releases it; pending or
	// paused, Resume released it and its turn has not opened, so it still goes in every life.
	BotHeld bool `json:"bot_held,omitempty"`
}

func (e *RunEntry) kiroCLI() bool {
	return e.Kind == RunKindTurn && (e.Origin == RunFromWire || e.Origin == RunFromRun)
}

// SendVerb is what a plain send does on the list as it stands.
type SendVerb string

// The verbs: taken now, steered into the running turn, or queued behind what runs.
const (
	SendPrompt SendVerb = "prompt"
	SendSteer  SendVerb = "steer"
	SendQueue  SendVerb = "queue"
)

// Values lists SendVerb's wire members in declaration order.
func (SendVerb) Values() []string {
	return []string{string(SendPrompt), string(SendSteer), string(SendQueue)}
}

// SendKind is the shape of a send VerbFor places.
type SendKind uint8

const (
	// SendPlain is a composer send with no label.
	SendPlain SendKind = iota
	// SendLabelled carries display text, which _session/steer cannot.
	SendLabelled
	// SendQueuePrompt is queue_prompt.
	SendQueuePrompt
)

// LivePrefix returns the list's live entries, which form its prefix.
func LivePrefix(entries []RunEntry) []RunEntry {
	n := 0
	for n < len(entries) && entries[n].State.Live() {
		n++
	}
	return entries[:n]
}

// sendProbeID names VerbFor's hypothetical send, an id no entry carries.
const sendProbeID = "\x00send"

// VerbFor is what a user's send of kind does on the list as it stands, by Deliver: prompt (taken now), steer (into
// the running turn, once kiro-cli started it and the steer offered ahead is answered) or queue. It reads no
// HeadFacts but the mode, so the header projected from a stored list answers it too; a held close answers as if
// resolved, since the send is taken when it is, and a waiting continue as gone, since the send ends it. A queue_prompt
// answered prompt is a send with nothing to queue behind, which the caller refuses no_turn.
func VerbFor(entries []RunEntry, mode InterruptMode, kind SendKind) SendVerb {
	entries = withoutWaitingContinue(entries)
	send := RunEntry{ID: sendProbeID, Kind: RunKindRow, State: RunPending, Want: WantFor(entries, mode, kind)}
	at := insertAt(entries)
	with := slices.Insert(slices.Clone(entries), at, send)
	if steerBound(with, at) {
		return SendSteer
	}
	dl := Deliver(with, HeadFacts{Mode: mode})
	if dl.Kind != DeliverPrompt || dl.IDs[0] != sendProbeID ||
		(kind == SendQueuePrompt && len(LivePrefix(entries)) > 0) {
		return SendQueue
	}
	return SendPrompt
}

// WantFor is the delivery a user's send of kind placed on entries now is fixed to: either only for a plain send
// meeting a running turn that takes steers, so a send queued behind anything else stays a turn of its own.
func WantFor(entries []RunEntry, mode InterruptMode, kind SendKind) RunWant {
	live := LivePrefix(entries)
	if kind == SendPlain && len(live) == 1 && steerHead(&live[0], HeadFacts{Mode: mode, Started: true}) {
		return RunWantEither
	}
	return RunWantPrompt
}

// RunWaitAfter names what an entry waits for.
type RunWaitAfter string

// What an entry waits for: it runs or starts, it goes next, after Turns turn ends, never by itself (held), for the
// reader's send or Resume (paused by the reader's stop), or for Resume Bot (held for a paused Bot).
const (
	waitRunning   RunWaitAfter = "running"
	waitStarting  RunWaitAfter = "starting"
	waitNext      RunWaitAfter = "next"
	waitTurns     RunWaitAfter = "turns"
	waitHeld      RunWaitAfter = "held"
	waitPaused    RunWaitAfter = "paused"
	waitBotPaused RunWaitAfter = "bot_paused"
)

// Values lists RunWaitAfter's wire members in declaration order.
func (RunWaitAfter) Values() []string {
	return []string{
		string(waitRunning),
		string(waitStarting),
		string(waitNext),
		string(waitTurns),
		string(waitHeld),
		string(waitPaused),
		string(waitBotPaused),
	}
}

// RunWait is when an entry runs, counted from the entries ahead of it.
type RunWait struct {
	After RunWaitAfter `json:"after"`
	// Turns is the turn ends ahead, for "turns".
	Turns wirenum.Int `json:"turns,omitempty"`
	// This marks one turn that is the running head's.
	This bool `json:"this,omitempty"`
}

// SendNowKind is what a row's send-now arrow does when pressed.
type SendNowKind string

const (
	// sendNowStop stops the running turn and sends the row next.
	sendNowStop SendNowKind = "stop"
	// sendNowNow stops nothing: the row goes next once what is live ends.
	sendNowNow SendNowKind = "now"
)

// Values lists SendNowKind's wire members in declaration order.
func (SendNowKind) Values() []string {
	return []string{string(sendNowStop), string(sendNowNow)}
}

// RunEntryView is one entry as the header draws it.
type RunEntryView struct {
	// SendNow is the row's arrow; absent: no arrow.
	SendNow SendNowKind `json:"send_now,omitempty"`
	RunEntry
	Wait RunWait `json:"wait"`
	// CarriesUnread marks the entry whose turn the awaits-prompt steers ride.
	CarriesUnread bool `json:"carries_unread,omitempty"`
	// SteerInFlight marks a user row the running turn takes as a steer once kiro-cli started the turn and the one
	// steer offered is answered: drawn as a steer being sent, never as a queue row.
	SteerInFlight bool `json:"steer_in_flight,omitempty"`
}

// WaitingToSend reports a queue row: a row waiting to be sent as its own turn, never a steer offered, in kiro-cli or
// in flight.
func (v *RunEntryView) WaitingToSend() bool {
	return v.Kind == RunKindRow && (v.State == RunPending || v.State == RunPaused || v.State == RunHeld) &&
		!v.SteerInFlight
}

// RunView is the header's run order: each entry with its wait, and the composer's facts.
type RunView struct {
	// Send is VerbFor for a plain send.
	Send SendVerb `json:"send"`
	// Cancel is the entry id a Cancel with no target stops; empty: nothing to stop.
	Cancel  string         `json:"cancel,omitempty"`
	Entries []RunEntryView `json:"entries"`
	// NextWait is the wait a message queued now gets.
	NextWait RunWait `json:"next_wait"`
	// UnreadWait is where the chat's unsent steers go.
	UnreadWait RunWait         `json:"unread_wait"`
	Version    wirenum.Counter `json:"version"`
}

// CancelTarget is the first live turn-kind entry starting or running: what a Cancel naming no target stops. It
// never names a revert.
func CancelTarget(entries []RunEntry) string {
	for _, e := range LivePrefix(entries) {
		if e.Kind.TurnKind() && (e.State == RunStarting || e.State == RunRunning) {
			return e.ID
		}
	}
	return ""
}

// ridesOf marks the entries that ride the running turn as steers: offered, in kiro-cli, or bound to it (steerBound).
func ridesOf(entries []RunEntry) []bool {
	rides := make([]bool, len(entries))
	for i := range entries {
		s := entries[i].State
		rides[i] = s == RunOffered || s == RunInKAS || steerBound(entries, i)
	}
	return rides
}

func waitAt(entries []RunEntry, at int, rides []bool) RunWait {
	e := &entries[at]
	if w, ok := ownWait(e, rides[at]); ok {
		return w
	}
	paused := e.State == RunPaused
	n, liveCounted := turnsAhead(entries[:at], rides, paused || !e.ByUser())
	if paused && n == 0 {
		n = 1
	}
	if n == 0 {
		return RunWait{After: waitNext}
	}
	w := RunWait{After: waitTurns, Turns: wirenum.Int(n)}
	if n == 1 && liveCounted {
		w.This = true
	}
	return w
}

// ownWait is the wait e's own state fixes, whatever stands ahead of it: taken, live, held for a paused Bot or
// otherwise, riding the running turn, or paused by the reader's stop.
func ownWait(e *RunEntry, rides bool) (RunWait, bool) {
	switch {
	case e.State == RunStarting:
		return RunWait{After: waitStarting}, true
	case e.State.Live():
		return RunWait{After: waitRunning}, true
	case e.State == RunHeld && e.BotHeld:
		return RunWait{After: waitBotPaused}, true
	case e.State == RunHeld:
		return RunWait{After: waitHeld}, true
	case rides:
		return RunWait{After: waitTurns, Turns: 1, This: true}, true
	case e.State == RunPaused && e.StopPaused:
		return RunWait{After: waitPaused}, true
	}
	return RunWait{}, false
}

// turnsAhead counts the turn ends ahead, a compaction counting as one: a starting or running turn one each
// (liveCounted reports one), a pending one each, a paused one only when behindPaused (a paused entry, or a wake,
// which waits for the user's paused rows), a stopping or closing one none, since it runs nothing more, and a steer
// riding the running turn none.
func turnsAhead(ahead []RunEntry, rides []bool, behindPaused bool) (n int, liveCounted bool) {
	for j := range ahead {
		a := &ahead[j]
		if (!a.Kind.TurnKind() && a.Kind != RunKindCompaction) || rides[j] {
			continue
		}
		switch a.State {
		case RunStarting, RunRunning:
			n++
			liveCounted = true
		case RunPending:
			n++
		case RunPaused:
			if behindPaused {
				n++
			}
		case RunHeld, RunStopping, RunClosing, RunOffered, RunInKAS:
		}
	}
	return n, liveCounted
}

func sendNowKind(entries []RunEntry) SendNowKind {
	live := LivePrefix(entries)
	if len(live) == 1 {
		h := &live[0]
		if h.Kind.TurnKind() && h.Origin != RunFromRun && (h.State == RunStarting || h.State == RunRunning) {
			return sendNowStop
		}
	}
	return sendNowNow
}

// insertAt is where a new row goes: before the first paused row, so the list order is the send order.
func insertAt(entries []RunEntry) int {
	for i := len(LivePrefix(entries)); i < len(entries); i++ {
		if entries[i].State == RunPaused {
			return i
		}
	}
	return len(entries)
}

func waitIfInserted(entries []RunEntry, at int, e *RunEntry) RunWait {
	with := slices.Insert(slices.Clone(entries), at, *e)
	return waitAt(with, at, ridesOf(with))
}

// RunViewOf is the header's run order for a chat's list and its version. Its Send is what a plain send naming steer
// does, so steer means both halves are open to the composer.
func RunViewOf(entries []RunEntry, version uint64) RunView {
	v := RunView{
		Entries: make([]RunEntryView, len(entries)),
		Version: wirenum.CounterOf(version),
		Send:    VerbFor(entries, InterruptSteer, SendPlain),
		Cancel:  CancelTarget(entries),
	}
	rides := ridesOf(entries)
	arrow := sendNowKind(entries)
	carried := false
	for i, e := range entries {
		ev := RunEntryView{RunEntry: e, Wait: waitAt(entries, i, rides)}
		ev.SteerInFlight = rides[i] && e.State == RunPending
		if ev.WaitingToSend() && e.State != RunHeld && e.ByUser() && ev.Wait.After != waitNext {
			ev.SendNow = arrow
		}
		if !carried && e.Kind.TurnKind() && !e.kiroCLI() && (e.State == RunStarting || e.State == RunPending) {
			ev.CarriesUnread, carried = true, true
		}
		v.Entries[i] = ev
	}
	sent := withoutWaitingContinue(entries)
	v.NextWait = waitIfInserted(sent, insertAt(sent), &RunEntry{Kind: RunKindRow, State: RunPending})
	// A steer kiro-cli still holds unsent goes as a turn of its own at the front of the pending entries.
	v.UnreadWait = waitIfInserted(sent, len(LivePrefix(sent)), &RunEntry{Kind: RunKindRow, State: RunPending})
	return v
}

// withoutWaitingContinue is entries less a continue not taken yet, which the user's next send ends.
func withoutWaitingContinue(entries []RunEntry) []RunEntry {
	return slices.DeleteFunc(slices.Clone(entries), func(e RunEntry) bool {
		return e.Origin == RunFromThrottle && !e.State.Live()
	})
}

// SanitizeRun is the list a new life starts from: only rows whose turn never opened and that re-send no turn, no
// steer handed to kiro-cli (offered or in its buffer), whose words the life's end or the shutdown recorded, and no
// continue, whose schedule ends with the life. A process's first life drops the
// notify door's entries (their callers send again while unread) but a rule's, whose engine settles it at boot, and
// holds the rest, so a restart sends nothing unasked; a later life keeps a door entry as it was, pending or paused (a close never undoes a stop), keeps held rows
// held and pauses the rest, so they wait for that life's next clean turn end; a row paused there keeps its StopPaused.
// A row held for a paused Bot (BotHeld) stays held in every life, until Resume Bot releases it, and a row Resume Bot
// released (BotHeld, pending or paused) goes on in every life, pending, or paused by the reader's stop.
func SanitizeRun(entries []RunEntry, firstLifeInProcess bool) []RunEntry {
	var out []RunEntry
	for _, e := range entries {
		if !keptAcrossLife(&e, firstLifeInProcess) {
			continue
		}
		e.Next, e.State = false, sanitizedState(&e, firstLifeInProcess)
		e.StopPaused = e.StopPaused && e.State == RunPaused
		e.FailedLaunch = e.FailedLaunch && e.State == RunPaused
		out = append(out, e)
	}
	return out
}

// keptAcrossLife reports whether SanitizeRun keeps e: a row whose turn never opened, not handed to kiro-cli, and, on
// a process's first life, no door entry but a rule's or one held for or released by a paused Bot.
func keptAcrossLife(e *RunEntry, firstLifeInProcess bool) bool {
	switch {
	case e.Kind != RunKindRow || e.Row == nil || e.Turn != "" || e.Origin.endsWithLife():
		return false
	case (e.State.Live() && e.State != RunStarting) || e.State == RunOffered || e.State == RunInKAS:
		return false
	case e.Origin == RunFromNotify && firstLifeInProcess && !e.Row.FromRule() && !e.BotHeld:
		return false
	}
	return true
}

// sanitizedState is the state SanitizeRun gives a row it keeps.
func sanitizedState(e *RunEntry, firstLifeInProcess bool) RunEntryState {
	switch {
	case e.BotHeld && e.State == RunPaused && e.StopPaused:
		return RunPaused
	case e.BotHeld && e.State != RunHeld:
		return RunPending
	case e.BotHeld, e.Origin == RunFromNotify && firstLifeInProcess:
		return RunHeld
	case e.Origin == RunFromNotify && e.State == RunPaused:
		return RunPaused
	case e.Origin == RunFromNotify:
		return RunPending
	case firstLifeInProcess || e.State == RunHeld || e.Row.Carried():
		return RunHeld
	}
	return RunPaused
}

// RunRows returns the messages of the row and retry entries on a list.
func RunRows(entries []RunEntry) []*QueuedPrompt {
	var out []*QueuedPrompt
	for i := range entries {
		k := entries[i].Kind
		if (k == RunKindRow || k == RunKindRetry) && entries[i].Row != nil {
			out = append(out, entries[i].Row)
		}
	}
	return out
}
