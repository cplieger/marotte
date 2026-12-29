package chat

// The log of a chat, of one of its sub-agents or of a workflow: rows of internal/store, each a marotte.Entry as JSON,
// and the picture of its turns, which is built from the rows when the log is opened and never saved. Header rules go
// through the log's LogHeader; a workflow's log has NoHeader. A save is whole or not there, so the picture and the rows
// never disagree.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// maxEntryLineBytes bounds one entry's line, even when the whole-log cap is unlimited. The tool bounds already cap
// output and diffs, so a longer line is a bug.
const maxEntryLineBytes = 16 << 20

var errEntryLineTooLong = errors.New("chat: entry line exceeds the per-entry cap")

// entryCall is one tool_call in the index: its entry id and its result's lane, fixed at create.
type entryCall struct {
	id   string
	lane string
}

// messageFact is a workflow-message line at its row's number, the order the fold is fed in.
type messageFact struct {
	fact marotte.WorkflowMessageFact
	at   int64
}

// revertWindow is one turn_revert record: its carrier and the from..through window it takes. Resolved once the index
// is complete, because a record can sit below the turns it names (markRevertedLocked).
type revertWindow struct {
	carrier string
	from    string
	through string
}

// turnState is the picture of one turn: the facts window reads, rail rows, the reconcile predicate and a synthesized
// closer need without reading a row again.
type turnState struct {
	// issuer is where a late sub-agent invocation is filed, turnlog.Turn's issuer rule: the lane of the turn's newest
	// text or thinking entry among the chat lane and calledLanes.
	issuer string
	// calledLanes are the delegate lanes that filed a tool_call of their own, a hook card or steering box aside.
	calledLanes map[string]bool
	// wake is the turn's turn_wake, whose rail line RailRows names from the surviving turns' runNamed.
	wake *marotte.EntryTurnWake
	// runNamed are the turn's run_named entries in file order, so a rewind of the turn takes its names back.
	runNamed  []marotte.EntryRunNamed
	firstLine string
	nodePath  string
	source    marotte.TurnOpenSourceName
	outcome   marotte.TurnOutcome
	calls     []entryCall
	// messages are the turn's workflow-message rows and take-ups, so a rewind of the turn takes them out of the fold.
	messages []messageFact
	// steers are the lane-"" steer ids among drawing, each counted once per entry, and claims the workflow messages
	// this turn's turn_wake draws as its trigger: a claimed steer draws nothing where it was filed.
	steers []string
	claims []string
	// resends are the steer keys the turn's prompt resent, and sessions the sessions its turn_binds name, so a rewind
	// of the turn takes both out of the steer hand-off's and the context-reset check's reads.
	resends   []string
	sessions  []string
	elapsedMs float64
	openTs    int64
	lastTs    int64
	closeTs   int64
	// at is the number of the turn_open's row, and bytes the size of the turn's lines, which bounds what a page serves of
	// it from above.
	at      int64
	bytes   int64
	n       uint64
	nextSeq uint64
	plans   int
	// drawing counts what draws the turn: its source and every entry drawnBy accepts.
	drawing int
	closed  bool
	carrier bool
	// reverted means a turn_revert took this turn, so every read surface skips it. The rows stay.
	reverted bool
	// hasRevert is whether the turn holds its own turn_revert record, which tells a complete carrier from the crash state
	// a minted carrier can leave.
	hasRevert bool
	// unterminated is this turn's turn_close carrying the synthesized closer's stop reason, the crash's reconcile signal,
	// precomputed so the predicate is a map read.
	unterminated bool
	// emptySteer is a steer of this turn with no text: words KAS persisted that this process never received.
	emptySteer bool
	// lost is how many entries of this turn the store did not take, its close not counted.
	lost int
}

// laneOf is call id's lane in the turn, where its result belongs; false when the turn holds no create for it.
func (st *turnState) laneOf(id string) (string, bool) {
	for _, c := range st.calls {
		if c.id == id {
			return c.lane, true
		}
	}
	return "", false
}

func laneOrRoot(st *turnState, id string) string {
	lane, _ := st.laneOf(id)
	return lane
}

// LogHeader is the header policy of a log: a chat's own record for a chat, noHeader for a run, so the log needs no nil
// checks.
type LogHeader interface {
	// Counters caches the log's turn counters; the log's values correct a header left behind by a crash.
	Counters(ctx context.Context, c TurnCounters) error
	// CloserModel is the model a synthesized closer stamps: turn_open carries none, so the header is the only honest
	// source for a later process.
	CloserModel() string
	// Reconcilable reports whether this root's header can name lost history. A run root has no session, so its
	// NeedsReconcile() is false.
	Reconcilable() bool
	// SessionID is the ACP session this root's header binds, "" for none: the half of reconcile condition (i) the log
	// cannot hold. A run root answers "".
	SessionID() string
}

// noHeader is the policy of a log with no header: nothing to cache, stamp or reconcile against.
type noHeader struct{}

// NoHeader is the header policy of a workflow's and a sub-agent's log.
func NoHeader() LogHeader { return noHeader{} }

func (noHeader) Counters(context.Context, TurnCounters) error { return nil }
func (noHeader) CloserModel() string                          { return "" }
func (noHeader) Reconcilable() bool                           { return false }
func (noHeader) SessionID() string                            { return "" }

// EntryLog is one log and the picture of its turns. Every exported operation takes the log's mutex, so seq is
// contiguous per turn. A caller sequencing a lifecycle decision takes its own mutex first and never holds one across a
// call here.
type EntryLog struct {
	rows  *store.Log
	turns map[string]*turnState
	// header is this log's header policy, never nil: a run's is noHeader.
	header LogHeader
	// reconciledTurns and reconciledSessions are what reconciled records name: the clearers of the reconcile conditions.
	reconciledTurns    map[string]struct{}
	reconciledSessions map[string]struct{}
	// boundSessions are the sessions this log's turn_bind entries name, telling a self-minted session from a resumed one.
	boundSessions map[string]struct{}
	// newestRevert is the id of the last turn_revert met in file order: the provenance the merge's discard gate reads.
	newestRevert string
	// words is what each message id went out as (heldWords).
	words heldWords
	// unappliedReverts are windows met but not resolved, drained once their order is complete: after the scan, and after
	// an append to a built index.
	unappliedReverts []revertWindow
	// settle is how far each tool call of the log settled, folded from every line in file order (marotte.Settlement).
	settle *marotte.Settlement
	order  []string
	size   int64
	// last is the number of the newest row, and rewrite how often the log was rewritten: a read chosen under the lock and
	// made after it names both.
	last    int64
	rewrite int64
	cap     chatLogCap
	mu      sync.Mutex
	removed bool
}

// EntryLogOption configures an EntryLog at open. The header policy is positional on OpenEntryLog instead, so it
// cannot be forgotten.
type EntryLogOption func(*EntryLog)

// withLogCap sets the whole-log byte cap; n <= 0 is unlimited. The chat store derives it from the memory limit once per
// process.
func withLogCap(n chatLogCap) EntryLogOption {
	return func(l *EntryLog) { l.cap = n }
}

// OpenEntryLog opens the log rows names: it builds the picture in one walk over the rows and closes every turn left open
// before serving anything. A log nothing was saved to is empty and gets its first row with the first entry. h is
// positional; a workflow's log passes NoHeader().
func OpenEntryLog(ctx context.Context, rows *store.Log, h LogHeader, opts ...EntryLogOption) (*EntryLog, error) {
	l := &EntryLog{rows: rows, header: h}
	for _, opt := range opts {
		opt(l)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.rescanLocked(ctx); err != nil {
		return nil, err
	}
	if open := l.openTurnsLocked(); len(open) > 0 {
		if err := l.closeUnterminatedLocked(ctx, open); err != nil {
			return nil, err
		}
	}
	if len(l.order) > 0 {
		if err := l.writeCountersLocked(ctx); err != nil {
			return nil, err
		}
	}
	return l, nil
}

func (l *EntryLog) name() string { return logsafe.Field(l.rows.Name()) }

// Remove refuses later appends with ErrTombstoned, so a turn folding into a removed chat gets a clear answer. Taking the
// rows away is the caller's.
func (l *EntryLog) Remove() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.removed = true
}

// TurnSpec is what opening a turn needs beyond the log's own bookkeeping: n is assigned and the id minted here, so
// the registry never holds a turn the log lacks.
type TurnSpec struct {
	Prompt    *marotte.EntryPrompt
	Source    marotte.TurnOpenSourceName
	Run       string
	NodePath  string
	SessionID string
	KASTurnID string
}

// OpenTurn appends a turn_open and returns it; its ID is the turn id every later entry and closer carries. n is the
// newest turn's plus one, fixed at open.
func (l *EntryLog) OpenTurn(ctx context.Context, spec *TurnSpec) (*marotte.Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.openTurnLocked(ctx, spec)
}

func (l *EntryLog) openTurnLocked(ctx context.Context, spec *TurnSpec) (*marotte.Entry, error) {
	return l.openTurnWithOrdinalLocked(ctx, spec, l.turnCountLocked()+1)
}

// openTurnWithOrdinalLocked opens a turn at a stated ordinal, for the revert carrier, whose ordinal is the high-water
// after the window it hides.
func (l *EntryLog) openTurnWithOrdinalLocked(ctx context.Context, spec *TurnSpec, ordinal uint64) (*marotte.Entry, error) {
	raw, err := json.Marshal(marotte.EntryTurnOpen{
		Prompt:    spec.Prompt,
		Source:    spec.Source,
		Run:       spec.Run,
		NodePath:  spec.NodePath,
		SessionID: spec.SessionID,
		KASTurnID: spec.KASTurnID,
		N:         ordinal,
	})
	if err != nil {
		return nil, fmt.Errorf("entry log: marshal turn_open: %w", err)
	}
	id := "t-" + ids.New(16, ids.StdLower)
	e := &marotte.Entry{ID: id, Turn: id, Kind: marotte.EntryKindTurnOpen, Payload: raw}
	if err := l.appendLocked(ctx, e); err != nil {
		return nil, err
	}
	return e, nil
}

// Append persists one sealed entry: it assigns seq (contiguous per turn, turn_open is 0), stamps ts and saves. It is
// turnlog's Sink.
func (l *EntryLog) Append(ctx context.Context, e *marotte.Entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.appendLocked(ctx, e)
}

// NoteRan files that a frame showed call callID of turn reach terminalID as a tool_ran entry, so a rescan rebuilds
// Ran; nil with no error when the settlement holds it already.
func (l *EntryLog) NoteRan(ctx context.Context, turn, callID, terminalID string) (*marotte.Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	payload, err := json.Marshal(marotte.EntryToolRan{TerminalID: terminalID})
	if err != nil {
		return nil, fmt.Errorf("entry log: marshal tool_ran: %w", err)
	}
	e := &marotte.Entry{ID: marotte.ToolRanID(callID), Turn: turn, Kind: marotte.EntryKindToolRan, Payload: payload}
	if st := l.turns[turn]; st != nil {
		e.Lane = laneOrRoot(st, callID)
	}
	if err := l.appendLocked(ctx, e); err != nil {
		if errors.Is(err, marotte.ErrSettled) {
			return nil, nil
		}
		return nil, err
	}
	return e, nil
}

// Ran reports whether any frame showed call callID of turn reached a terminal (marotte.Settlement.Ran).
func (l *EntryLog) Ran(turn, callID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.settle.Ran(turn, callID)
}

// Owner is the surviving turn a frame for callID belongs to (marotte.Settlement.Owner).
func (l *EntryLog) Owner(callID string) (turn string, final, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.settle.Owner(callID, l.survivingLocked(nil))
}

// PathOwner is Owner over the surviving turns opened for nodePath: a run step's frame belongs to its own step.
func (l *EntryLog) PathOwner(nodePath, callID string) (turn string, final, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	turns := slices.DeleteFunc(l.survivingLocked(nil), func(id string) bool { return l.turns[id].nodePath != nodePath })
	return l.settle.Owner(callID, turns)
}

// survivingLocked is turns, or every turn of the log for nil, without the reverted ones, in file order.
func (l *EntryLog) survivingLocked(turns []string) []string {
	if turns == nil {
		turns = l.order
	}
	out := make([]string, 0, len(turns))
	for _, id := range turns {
		if st := l.turns[id]; st != nil && !st.reverted {
			out = append(out, id)
		}
	}
	return out
}

// LateResult is a call's tool_result, or its tool_ran, that arrived after its turn, with Call for a hook-refused call
// kiro-cli never announced (nil for any other). InIssuerLane files that call in the turn's issuer lane, as a live
// sub-agent invocation is filed. Turn is the turn that read the frame, which a call no turn knows files in.
type LateResult struct {
	Call         *marotte.Entry
	Result       *marotte.Entry
	Turn         string
	InIssuerLane bool
}

// lateCallID is the call a late tool_result or tool_ran settles.
func lateCallID(e *marotte.Entry) string {
	if e.Kind == marotte.EntryKindToolRan {
		return marotte.ToolCallIDOfRan(e.ID)
	}
	return marotte.ToolCallIDOfResult(e.ID)
}

// AppendLate files late's result, with its call when the turn holds no create for it. The turn is the one of turns
// (nil for every turn of the log) the call belongs to (marotte.Settlement.Owner), filing nothing when its call is
// final, else, for a call none of them knows, fallback ("" for the newest surviving turn); a result for a call none
// of them holds a create for files nothing, and so does a call that turn saw run with no create.
// The result goes in its call's lane. It answers what it filed, in order; the settlement files each half at most
// once.
func (l *EntryLog) AppendLate(ctx context.Context, turns []string, fallback string, late *LateResult) ([]*marotte.Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	res := late.Result
	id := lateCallID(res)
	turn, ok := l.lateTurnLocked(id, turns, fallback, late.Call != nil)
	if !ok || late.Call == nil && !l.settle.Holds(turn, id) {
		slog.Debug("entry log: late tool_result for no unsettled call dropped", "turn", turn, "tool_call", id)
		return nil, nil
	}
	var filed []*marotte.Entry
	if late.Call != nil && !l.settle.Holds(turn, id) {
		if l.settle.Ran(turn, id) {
			return nil, nil
		}
		if err := l.appendLateCallLocked(ctx, turn, late); err != nil {
			return filed, err
		}
		filed = append(filed, late.Call)
	}
	res.Turn = turn
	if lane, ok := l.turns[turn].laneOf(id); ok {
		res.Lane = lane
	}
	if err := l.appendLocked(ctx, res); err != nil {
		if errors.Is(err, marotte.ErrSettled) {
			return filed, nil
		}
		return filed, err
	}
	return append(filed, res), nil
}

// lateTurnLocked is the turn a late frame for call id files in (AppendLate); withCall reports the frame brings its
// own call, so a fallback turn may take it.
func (l *EntryLog) lateTurnLocked(id string, turns []string, fallback string, withCall bool) (string, bool) {
	if id == "" {
		return "", false
	}
	if turn, final, known := l.settle.Owner(id, l.survivingLocked(turns)); known {
		return turn, !final
	}
	if fallback == "" {
		fallback, _ = l.newestSurvivingLocked(nil)
	}
	if st := l.turns[fallback]; withCall && st != nil && !st.reverted {
		return fallback, true
	}
	return "", false
}

// appendLateCallLocked files late's call in turn, in the turn's issuer lane when late asks for it; a create the
// settlement already holds is no failure.
func (l *EntryLog) appendLateCallLocked(ctx context.Context, turn string, late *LateResult) error {
	late.Call.Turn = turn
	if late.InIssuerLane {
		late.Call.Lane, late.Result.Lane = l.turns[turn].issuer, l.turns[turn].issuer
	}
	if err := l.appendLocked(ctx, late.Call); err != nil && !errors.Is(err, marotte.ErrSettled) {
		return err
	}
	return nil
}

// appendBetweenTurns files a lane-less entry belonging to no open turn after the newest surviving turn's turn_close,
// with its next seq. With no survivor it mints a closed turn_open{source: event} carrier and returns its turn_open and
// turn_close for the caller to announce before e; nil otherwise. Surviving, not newest in file order: after a revert
// the newest is inside the reverted window, where no read surface looks.
func (l *EntryLog) appendBetweenTurns(ctx context.Context, e *marotte.Entry) (minted []*marotte.Entry, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	turn, ok := l.newestSurvivingLocked(nil)
	if !ok {
		minted, err = l.mintCarrierLocked(ctx, marotte.TurnOpenNameEvent, l.turnCountLocked()+1)
		if err != nil {
			return minted, err
		}
		turn = minted[0].Turn
	}
	e.Turn = turn
	return minted, l.appendLocked(ctx, e)
}

// newestTurn is the newest turn no revert took, the turn appendBetweenTurns files into; false for a log with none.
func (l *EntryLog) newestTurn() (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.newestSurvivingLocked(nil)
}

// appendAfterTurn files a lane-less entry into turn at its next seq, after whatever the turn holds. A turn a revert
// took, or one the log does not hold, is refused rather than redirected.
func (l *EntryLog) appendAfterTurn(ctx context.Context, turn string, e *marotte.Entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if st := l.turns[turn]; st == nil || st.reverted {
		return fmt.Errorf("entry log: %s after turn %q, which no surviving turn of this log is", e.Kind, turn)
	}
	e.Turn = turn
	return l.appendLocked(ctx, e)
}

// AppendReconciled records that a merge examined one signal and had nothing to add, the only honest way to clear it,
// and returns the record plus any carrier it minted (turn_open, turn_close). Exactly one of rec's fields is set: Turn
// (unterminated closer, empty steer) or Session. The turn form files into the named turn. The session form uses the
// newest surviving turn, or mints a closed event carrier, never a revert one.
func (l *EntryLog) AppendReconciled(ctx context.Context, rec marotte.EntryReconciled) (record *marotte.Entry, minted []*marotte.Entry, err error) {
	if (rec.Turn == "") == (rec.Session == "") {
		return nil, nil, fmt.Errorf("entry log: reconciled{turn: %q, session: %q}, want exactly one of them set",
			rec.Turn, rec.Session)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	turn := rec.Turn
	if turn == "" {
		var held bool
		if turn, held = l.newestSurvivingLocked(nil); !held {
			minted, err = l.mintCarrierLocked(ctx, marotte.TurnOpenNameEvent, l.turnCountLocked()+1)
			if err != nil {
				return nil, minted, err
			}
			turn = minted[0].Turn
		}
	}
	payload, merr := json.Marshal(rec)
	if merr != nil {
		return nil, minted, fmt.Errorf("entry log: marshal reconciled: %w", merr)
	}
	record = &marotte.Entry{
		ID: ReconciledEntryID(rec), Turn: turn,
		Kind: marotte.EntryKindReconciled, Payload: payload,
	}
	if aerr := l.appendLocked(ctx, record); aerr != nil {
		return nil, minted, aerr
	}
	return record, minted, nil
}

// ReconciledEntryID derives the record's id from the signal it clears, so a repeat merge mints the existing id
// rather than an insertion. Turn ids are this log's, session ids KAS's, so they cannot collide. Exported because the
// merge's rewrite files its own records.
func ReconciledEntryID(rec marotte.EntryReconciled) string {
	if rec.Turn != "" {
		return rec.Turn + ":reconciled"
	}
	return rec.Session + ":reconciled"
}

// Revert appends this log's record of a rewind and returns it, plus a minted carrier's turn_open and turn_close for
// the caller to announce first. from is the reverted turn, resolved from the surviving view. Nothing is cut or
// re-closed: the rows stay, reads skip them, and a failed append changes nothing.
func (l *EntryLog) Revert(ctx context.Context, from string, cause marotte.TurnRevertCause, kasMessageID string) (record *marotte.Entry, minted []*marotte.Entry, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.appendRevertLocked(ctx, from, cause, kasMessageID)
}

// appendRevertLocked runs the revert's ordered steps: compute the window; pick a carrier outside it and outside
// earlier reverts; with none, mint a closed carrier; append the record with its Through; and mark the index after the
// write returns. Not AppendBetweenTurns, whose newest survivor is inside this window.
func (l *EntryLog) appendRevertLocked(ctx context.Context, from string, cause marotte.TurnRevertCause, kasMessageID string) (record *marotte.Entry, minted []*marotte.Entry, err error) {
	st := l.turns[from]
	if st == nil || st.reverted {
		return nil, nil, fmt.Errorf("%w: %q", errTurnNotInLog, from)
	}
	window, through := l.revertWindowLocked(from)
	carrier, held := l.newestSurvivingLocked(window)
	if !held {
		// The ordinal the window leaves behind, so the carrier shares no n with a surviving turn.
		minted, err = l.mintCarrierLocked(ctx, marotte.TurnOpenNameRevert, l.survivingHighWaterLocked(window)+1)
		// A carrier without its own record is what the scan marks reverted, so a failed revert leaves the same view in
		// memory as the next open would.
		if len(minted) > 0 {
			defer func() {
				if err != nil {
					l.turns[minted[0].Turn].reverted = true
				}
			}()
		}
		if err != nil {
			return nil, minted, err
		}
		carrier = minted[0].Turn
	}
	payload, merr := json.Marshal(marotte.EntryTurnRevert{
		From: from, FromN: st.n, Through: through,
		KASMessageID: kasMessageID, Cause: cause,
	})
	if merr != nil {
		return nil, minted, fmt.Errorf("entry log: marshal turn_revert: %w", merr)
	}
	record = &marotte.Entry{
		ID: from + ":revert", Turn: carrier,
		Kind: marotte.EntryKindTurnRevert, Payload: payload,
	}
	if aerr := l.appendLocked(ctx, record); aerr != nil {
		return nil, minted, aerr
	}
	return record, minted, nil
}

// revertWindowLocked is the window a revert to from takes: every turn from it to the newest in file order, with the
// newest turn's id as the Through the record states.
func (l *EntryLog) revertWindowLocked(from string) (window map[string]struct{}, through string) {
	first := slices.Index(l.order, from)
	window = make(map[string]struct{}, len(l.order)-first)
	for _, id := range l.order[first:] {
		window[id] = struct{}{}
	}
	return window, l.order[len(l.order)-1]
}

// Zero when none survive.
func (l *EntryLog) survivingHighWaterLocked(excluding map[string]struct{}) uint64 {
	var high uint64
	for _, id := range l.order {
		if _, in := excluding[id]; in || l.turns[id].reverted {
			continue
		}
		if n := l.turns[id].n; n > high {
			high = n
		}
	}
	return high
}

// newestSurvivingLocked is the newest turn in file order no revert took, also skipping excluding (a window not yet
// marked). False when none survives. The one rule for where a lane-less entry belongs.
func (l *EntryLog) newestSurvivingLocked(excluding map[string]struct{}) (string, bool) {
	for _, id := range slices.Backward(l.order) {
		if _, in := excluding[id]; in || l.turns[id].reverted {
			continue
		}
		return id, true
	}
	return "", false
}

// mintCarrierLocked opens a turn to hold entries no surviving turn can, and closes it before anything lands in it:
// left open, the store-open closer would synthesize it unterminated (a reconcile no session can answer), and a client
// would read it as a running turn. It returns what it wrote: [turn_open, turn_close], or [turn_open] when the close
// failed.
func (l *EntryLog) mintCarrierLocked(ctx context.Context, source marotte.TurnOpenSourceName, ordinal uint64) ([]*marotte.Entry, error) {
	opened, err := l.openTurnWithOrdinalLocked(ctx, &TurnSpec{Source: source}, ordinal)
	if err != nil {
		return nil, err
	}
	closed, err := l.closeCarrierLocked(ctx, opened.Turn)
	if err != nil {
		return []*marotte.Entry{opened}, err
	}
	return []*marotte.Entry{opened, closed}, nil
}

// closeCarrierLocked closes a carrier this log opened: completed and marked carrier, no stop reason, model or
// elapsed. Never synthesizeCloseLocked, whose closer is the reconcile signal.
func (l *EntryLog) closeCarrierLocked(ctx context.Context, turn string) (*marotte.Entry, error) {
	payload, err := json.Marshal(marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, Carrier: true})
	if err != nil {
		return nil, fmt.Errorf("entry log: marshal carrier turn_close: %w", err)
	}
	e := &marotte.Entry{
		ID: turn + ":close", Turn: turn,
		Kind: marotte.EntryKindTurnClose, Payload: payload,
	}
	if err := l.appendLocked(ctx, e); err != nil {
		return nil, err
	}
	return e, nil
}

// appendLocked is the one write path. A refused save changes nothing, so the same entry can be tried again. A tool
// payload is bounded on the caller's entry before encoding, so the broadcast carries the bytes that were saved.
func (l *EntryLog) appendLocked(ctx context.Context, e *marotte.Entry) error {
	switch {
	case l.removed:
		return ErrTombstoned
	case ctx.Err() != nil:
		return ctx.Err()
	}
	st := l.turns[e.Turn]
	if st == nil && e.Kind != marotte.EntryKindTurnOpen {
		return fmt.Errorf("entry log: %s names turn %q, which this log does not hold", e.Kind, e.Turn)
	}
	commit, files := l.settle.Settle(e)
	if !files {
		return marotte.ErrSettled
	}
	if st != nil {
		e.Seq = st.nextSeq
	}
	// An id-less entry was filed between turns; its position is unique within the turn and stable.
	if e.ID == "" {
		e.ID = e.Turn + ":s" + strconv.FormatUint(e.Seq, 10)
	}
	e.Ts = time.Now().UnixMilli()
	if err := st.tellLost(e); err != nil {
		return err
	}
	persistBoundEntry(e)
	line, err := lineOf(e)
	if err != nil {
		return err
	}
	size := int64(len(line.JSON))
	if boundsErr := l.checkBoundsLocked(size); boundsErr != nil {
		return boundsErr
	}
	at, err := l.rows.Append(ctx, line)
	if err != nil {
		if st != nil && e.Kind != marotte.EntryKindTurnClose {
			st.lost++
		}
		slog.Error("entry log: an entry was not saved", "log", l.name(), "turn", e.Turn, "entry", e.ID, "kind", e.Kind, "error", err)
		return fmt.Errorf("entry log: save %s: %w", e.Kind, err)
	}
	if err := l.observeLocked(e, at, size); err != nil {
		return err
	}
	commit()
	// The index is complete here, so the window resolves at once through the one drain.
	l.applyRevertsLocked()
	return nil
}

// lineOf is e as its row.
func lineOf(e *marotte.Entry) (*store.Line, error) {
	data, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("entry log: marshal %s: %w", e.Kind, err)
	}
	return &store.Line{Turn: e.Turn, Seq: e.Seq, Kind: string(e.Kind), Entry: e.ID, JSON: data}, nil
}

// checkBoundsLocked refuses a line over the per-entry cap, or one taking the log past the whole-log cap, before
// anything is written.
func (l *EntryLog) checkBoundsLocked(lineBytes int64) error {
	if lineBytes > maxEntryLineBytes {
		return fmt.Errorf("%w: %d bytes (max %d)", errEntryLineTooLong, lineBytes, int64(maxEntryLineBytes))
	}
	if l.cap.unlimited() {
		return nil
	}
	capBytes := int64(l.cap)
	if l.size+lineBytes > capBytes {
		return fmt.Errorf("%w: %s would hold %d bytes (max %d)", errLogTooLarge, l.name(), l.size+lineBytes, capBytes)
	}
	if headroom := capBytes - l.size - lineBytes; headroom < capBytes/writeHeadroomFraction {
		slog.Warn("entry log: this log is near its cap",
			"log", l.name(), "size_bytes", l.size+lineBytes, "cap_bytes", capBytes,
			"headroom_bytes", headroom)
	}
	return nil
}

// observeLocked folds the entry of row at into the picture, for both the open walk and appends, so they build the same
// one.
func (l *EntryLog) observeLocked(e *marotte.Entry, at, size int64) error {
	l.last = at
	l.size += size
	l.words.note(e)
	if e.Kind == marotte.EntryKindTurnOpen {
		st, err := newTurnState(e, at, size)
		if err != nil {
			return err
		}
		l.turns[e.Turn] = st
		l.order = append(l.order, e.Turn)
		return nil
	}
	st := l.turns[e.Turn]
	if st == nil {
		return fmt.Errorf("entry log: %s names turn %q, which this log does not hold", e.Kind, e.Turn)
	}
	st.extend(e, size)
	return l.foldKindLocked(st, e, at)
}

func (l *EntryLog) foldKindLocked(st *turnState, e *marotte.Entry, at int64) error {
	switch e.Kind {
	case marotte.EntryKindToolCall:
		foldToolCall(st, e)
	case marotte.EntryKindPlan:
		st.plans++
	case marotte.EntryKindText, marotte.EntryKindThinking:
		if e.Lane == "" || st.calledLanes[e.Lane] {
			st.issuer = e.Lane
		}
	case marotte.EntryKindTurnClose:
		return foldTurnClose(st, e)
	case marotte.EntryKindSteer:
		if err := foldSteer(st, e); err != nil {
			return err
		}
		return st.observeMessage(e, at)
	case marotte.EntryKindSteerDelivered, marotte.EntryKindSteerCleared:
		return st.observeMessage(e, at)
	case marotte.EntryKindTurnBind:
		return l.foldTurnBindLocked(st, e)
	case marotte.EntryKindTurnWake:
		return foldTurnWake(st, e)
	case marotte.EntryKindRunNamed:
		return foldRunNamed(st, e)
	case marotte.EntryKindReconciled:
		return l.foldReconciledLocked(e)
	case marotte.EntryKindTurnRevert:
		return l.foldTurnRevertLocked(st, e)
	default:
	}
	return nil
}

// extend folds e's envelope into st: size, timestamp, next seq and whether it draws the turn. Before the kind's fold,
// because drawnBy reads the plans counted so far.
func (st *turnState) extend(e *marotte.Entry, size int64) {
	st.bytes += size
	st.lastTs = e.Ts
	if e.Seq >= st.nextSeq {
		st.nextSeq = e.Seq + 1
	}
	if drawnBy(e, st.plans) {
		st.drawing++
		if e.Kind == marotte.EntryKindSteer {
			st.steers = append(st.steers, e.ID)
		}
	}
}

// drawn reports whether anything still draws the turn once the steers a wake claimed are taken out.
func (st *turnState) drawn(claimed map[string]struct{}) bool {
	n := st.drawing
	for _, id := range st.steers {
		if _, ok := claimed[id]; ok {
			n--
		}
	}
	return n > 0
}

func decodeEntry[T any](e *marotte.Entry) (T, error) {
	var payload T
	if err := json.Unmarshal(e.Payload, &payload); err != nil {
		return payload, fmt.Errorf("entry log: parse %s of %q: %w", e.Kind, e.Turn, err)
	}
	return payload, nil
}

func foldTurnClose(st *turnState, e *marotte.Entry) error {
	payload, err := decodeEntry[marotte.EntryTurnClose](e)
	if err != nil {
		return err
	}
	st.closed = true
	st.closeTs = e.Ts
	st.outcome = payload.Outcome
	st.elapsedMs = payload.ElapsedMs
	st.carrier = payload.Carrier
	st.unterminated = payload.StopReasonRaw == string(marotte.StopReasonUnterminated)
	st.lost = payload.Lost
	return nil
}

// tellLost says on the turn's close how many of its entries the log lacks: a reader sees it, and the next load of the
// session fetches them from Kiro's own history (lacksWords). A nil st is a turn that begins.
func (st *turnState) tellLost(e *marotte.Entry) error {
	if st == nil || st.lost == 0 || e.Kind != marotte.EntryKindTurnClose {
		return nil
	}
	payload, err := decodeEntry[marotte.EntryTurnClose](e)
	if err != nil {
		return err
	}
	payload.Lost = st.lost
	e.Payload, err = json.Marshal(payload)
	return err
}

func (st *turnState) observeMessage(e *marotte.Entry, at int64) error {
	fact, ok, err := marotte.WorkflowMessageFactOf(e)
	if ok {
		st.messages = append(st.messages, messageFact{fact: fact, at: at})
	}
	return err
}

func foldTurnWake(st *turnState, e *marotte.Entry) error {
	payload, err := decodeEntry[marotte.EntryTurnWake](e)
	if err != nil {
		return err
	}
	st.claims = marotte.WakeDrawnSteers(&payload)
	st.wake = &payload
	return nil
}

func foldRunNamed(st *turnState, e *marotte.Entry) error {
	payload, err := decodeEntry[marotte.EntryRunNamed](e)
	if err != nil {
		return err
	}
	if payload.Run != "" && payload.Name != "" {
		st.runNamed = append(st.runNamed, payload)
	}
	return nil
}

// runNamesOf is each run's newest name among order's turns, the names export and search read off All().
func (l *EntryLog) runNamesOf(order []string) map[string]string {
	names := map[string]string{}
	for _, id := range order {
		for _, n := range l.turns[id].runNamed {
			names[n.Run] = n.Name
		}
	}
	return names
}

// railLineOf is a turn's rail line: its prompt's first line, or its wake's line where a prompt turn has its
// prompt's; a wake that names nothing leaves the line empty, as a turn with no wake has.
func railLineOf(st *turnState, names map[string]string) string {
	if st.wake == nil {
		return st.firstLine
	}
	w := marotte.NamedWake(st.wake, names)
	label, body := marotte.WakeLine(&w)
	if label == marotte.WakeFallbackLine {
		return ""
	}
	if body != "" {
		label += ": " + body
	}
	return firstLineOf(label)
}

func foldToolCall(st *turnState, e *marotte.Entry) {
	st.calls = append(st.calls, entryCall{id: e.ID, lane: e.Lane})
	if e.Lane == "" || st.calledLanes[e.Lane] {
		return
	}
	var call struct {
		Kind marotte.ToolKind `json:"kind"`
	}
	if json.Unmarshal(e.Payload, &call) == nil && (call.Kind == marotte.ToolKindHook || call.Kind == marotte.ToolKindSteering) {
		return
	}
	if st.calledLanes == nil {
		st.calledLanes = map[string]bool{}
	}
	st.calledLanes[e.Lane] = true
}

func foldSteer(st *turnState, e *marotte.Entry) error {
	payload, err := decodeEntry[marotte.EntrySteer](e)
	if err != nil {
		return err
	}
	if payload.Text == "" {
		st.emptySteer = true
	}
	return nil
}

func (l *EntryLog) foldTurnBindLocked(st *turnState, e *marotte.Entry) error {
	payload, err := decodeEntry[marotte.EntryTurnBind](e)
	if err != nil {
		return err
	}
	if payload.SessionID != "" {
		l.boundSessions[payload.SessionID] = struct{}{}
		if !slices.Contains(st.sessions, payload.SessionID) {
			st.sessions = append(st.sessions, payload.SessionID)
		}
	}
	return nil
}

func (l *EntryLog) foldReconciledLocked(e *marotte.Entry) error {
	payload, err := decodeEntry[marotte.EntryReconciled](e)
	if err != nil {
		return err
	}
	if payload.Turn != "" {
		l.reconciledTurns[payload.Turn] = struct{}{}
	}
	if payload.Session != "" {
		l.reconciledSessions[payload.Session] = struct{}{}
	}
	return nil
}

func (l *EntryLog) foldTurnRevertLocked(st *turnState, e *marotte.Entry) error {
	payload, err := decodeEntry[marotte.EntryTurnRevert](e)
	if err != nil {
		return err
	}
	st.hasRevert = true
	l.newestRevert = e.ID
	l.unappliedReverts = append(l.unappliedReverts,
		revertWindow{carrier: e.Turn, from: payload.From, through: payload.Through})
	return nil
}

// applyRevertsLocked resolves every window met since the last drain, in file order. Called only where the order is
// complete: after the scan and after the append that added a record.
func (l *EntryLog) applyRevertsLocked() {
	windows := l.unappliedReverts
	l.unappliedReverts = nil
	for _, w := range windows {
		l.markRevertedLocked(w)
	}
}

// markRevertedLocked applies the skip rule for one record: every turn whose turn_open lies from from through through
// in file order, except the carrier its envelope names. Bounded by the named turns, not this row's place, and
// resolved against the completed order: a rewrite files the record in its carrier's group, below the window. A window
// naming a turn this log lacks marks nothing.
func (l *EntryLog) markRevertedLocked(w revertWindow) {
	first := slices.Index(l.order, w.from)
	last := slices.Index(l.order, w.through)
	if first < 0 || last < 0 || last < first {
		slog.Warn("entry log: turn_revert names a window this log cannot resolve",
			"log", l.name(), "carrier", w.carrier, "from", w.from, "through", w.through)
		return
	}
	for _, id := range l.order[first : last+1] {
		if id == w.carrier {
			continue
		}
		l.turns[id].reverted = true
	}
}

// survivingOrderLocked is l.order without reverted turns, the order every read surface uses; the whole file needs
// AllWithReverted.
func (l *EntryLog) survivingOrderLocked() []string {
	order := make([]string, 0, len(l.order))
	for _, id := range l.order {
		if !l.turns[id].reverted {
			order = append(order, id)
		}
	}
	return order
}

// The scan decodes only the payload kinds observeLocked switches on; every other payload stays
// a json.RawMessage, which keeps opening a long log cheap.
func newTurnState(e *marotte.Entry, at, size int64) (*turnState, error) {
	var payload marotte.EntryTurnOpen
	if err := json.Unmarshal(e.Payload, &payload); err != nil {
		return nil, fmt.Errorf("entry log: parse turn_open of %q: %w", e.Turn, err)
	}
	st := &turnState{
		source:   payload.Source,
		nodePath: payload.NodePath,
		at:       at,
		bytes:    size,
		openTs:   e.Ts,
		lastTs:   e.Ts,
		n:        payload.N,
		nextSeq:  e.Seq + 1,
	}
	if drawnSource(payload.Source) {
		st.drawing = 1
	}
	if payload.Prompt != nil {
		st.firstLine = firstLineOf(payload.Prompt.Text)
		st.resends = payload.Prompt.Resends
	}
	return st, nil
}

// drawnSource reports whether a turn's source draws its own header, giving it a rail row before its body holds
// anything. Its negation is the rail's agent_initiated.
func drawnSource(s marotte.TurnOpenSourceName) bool {
	switch s {
	case marotte.TurnOpenNamePrompt, marotte.TurnOpenNameEmptyRetry:
		return true
	case marotte.TurnOpenNameWireTurnStart, marotte.TurnOpenNameEvent, marotte.TurnOpenNameRevert,
		marotte.TurnOpenNameWorkflowStep:
	}
	return false
}

// drawnBy reports whether e draws its turn: an entry rendering at its own position in lane "". The sealed half of
// the drawn predicate; open entries never reach the log. The excluded kinds are those the client's entryRenders
// refuses, plus reconciled, which says nothing to a reader. steer_ack and turn_revert draw. plans counts the turn's
// plans so only the first draws.
func drawnBy(e *marotte.Entry, plans int) bool {
	if e.Lane != "" {
		return false
	}
	switch e.Kind {
	case marotte.EntryKindTurnOpen, marotte.EntryKindTurnBind, marotte.EntryKindTurnWake, marotte.EntryKindRunNamed,
		marotte.EntryKindToolResult, marotte.EntryKindToolRan, marotte.EntryKindTurnClose,
		marotte.EntryKindReconciled, marotte.EntryKindSteerCleared, marotte.EntryKindSteerDelivered,
		marotte.EntryKindStepGraded, marotte.EntryKindAppCall:
		return false
	case marotte.EntryKindPlan:
		return plans == 0
	case marotte.EntryKindModelFallback:
		return !subagentFallback(e)
	case marotte.EntryKindText, marotte.EntryKindThinking, marotte.EntryKindToolCall, marotte.EntryKindSteer,
		marotte.EntryKindSteerAck, marotte.EntryKindCompaction, marotte.EntryKindCompactionFailed,
		marotte.EntryKindCompactAsked,
		marotte.EntryKindSafetyBlocked, marotte.EntryKindModelSwitched, marotte.EntryKindModelRouted,
		marotte.EntryKindModeSwitched, marotte.EntryKindProfileSwitched, marotte.EntryKindTurnRevert,
		marotte.EntryKindContextReset, marotte.EntryKindJobEnded, marotte.EntryKindCodeReviewNotice:
	}
	return true
}

// subagentFallback is a sub-agent's model_fallback an earlier build recorded, which no reader draws.
func subagentFallback(e *marotte.Entry) bool {
	var p marotte.EntryModelFallback
	return e.Kind == marotte.EntryKindModelFallback && json.Unmarshal(e.Payload, &p) == nil && p.Subagent
}

// firstLineMax caps first_line so the session index stays small on a long chat.
const firstLineMax = 120

// firstLineOf is a prompt's first line, whitespace-collapsed and capped on a rune boundary, for
// the turn-map preview. static-src/rail-merge.ts firstLine is its twin for a resident turn.
func firstLineOf(text string) string {
	line := collapseLine(previewLine(text))
	if utf8.RuneCountInString(line) <= firstLineMax {
		return line
	}
	return string([]rune(line)[:firstLineMax]) + "\u2026"
}

// previewLine is the line a prompt previews as: its first, or for one opening on a quote block, the first line of
// the reader's words holding any, else the opening quote as `source: line`, its passage's first line holding words,
// so the preview is never `>` marks.
func previewLine(text string) string {
	parts := splitQuotes(text)
	if len(parts) == 0 || !parts[0].quote {
		line, _, _ := strings.Cut(text, "\n")
		return line
	}
	for _, p := range parts {
		if p.quote {
			continue
		}
		for line := range strings.SplitSeq(p.text, "\n") {
			if collapseLine(line) != "" {
				return line
			}
		}
	}
	q := parts[0]
	line := ""
	for l := range strings.SplitSeq(q.text, "\n") {
		if collapseLine(l) != "" {
			line = l
			break
		}
	}
	if q.source != nil {
		return *q.source + ": " + line
	}
	return line
}

// collapseLine splits on Unicode White_Space (strings.Fields) and rejoins with one space.
func collapseLine(line string) string {
	return strings.Join(strings.Fields(line), " ")
}

// rescanLocked rebuilds the picture in one walk over the rows, then applies what the walk cannot decide row by row:
// every turn_revert window, and reverting incomplete carriers. A row that does not decode is an error: no save writes
// one, so somebody else changed the file.
func (l *EntryLog) rescanLocked(ctx context.Context) error {
	l.turns = make(map[string]*turnState)
	l.reconciledTurns = make(map[string]struct{})
	l.reconciledSessions = make(map[string]struct{})
	l.boundSessions = make(map[string]struct{})
	l.words = heldWords{}
	l.order = nil
	l.newestRevert = ""
	l.unappliedReverts = nil
	l.settle = marotte.NewSettlement()
	l.size, l.last = 0, 0
	rewrite, err := l.rows.Scan(ctx, func(row store.Row) error {
		var e marotte.Entry
		if err := json.Unmarshal(row.JSON, &e); err != nil {
			return fmt.Errorf("entry log: row %d of %s: %w", row.ID, l.name(), err)
		}
		if err := l.observeLocked(&e, row.ID, int64(len(row.JSON))); err != nil {
			return err
		}
		if commit, ok := l.settle.Settle(&e); ok {
			commit()
		}
		return nil
	})
	if err != nil {
		return err
	}
	l.rewrite = rewrite
	l.applyRevertsLocked()
	l.markIncompleteCarriersLocked()
	return nil
}

// markIncompleteCarriersLocked marks every `source: revert` turn without its own turn_revert: a carrier's crash state.
// Marking it restores the pre-revert view: readers skip it, openTurnsLocked synthesizes no closer for it, and its
// ordinal is never read.
func (l *EntryLog) markIncompleteCarriersLocked() {
	for _, id := range l.order {
		st := l.turns[id]
		if st.source == marotte.TurnOpenNameRevert && !st.hasRevert {
			st.reverted = true
		}
	}
}

// hasOpenTurn reports whether a surviving turn has no turn_close yet.
func (l *EntryLog) hasOpenTurn() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.openTurnsLocked()) > 0
}

// openTurnsLocked are the surviving turns with no turn_close, oldest first, left by a crash or a save that failed.
// Reverted turns are never re-closed.
func (l *EntryLog) openTurnsLocked() []string {
	var open []string
	for _, id := range l.survivingOrderLocked() {
		if !l.turns[id].closed {
			open = append(open, id)
		}
	}
	return open
}

// closeUnterminatedLocked appends the synthesized closer to each named turn: an aborted tool_result per unsettled
// call in its lane, then turn_close{outcome: interrupted, stop_reason_raw: unterminated}.
func (l *EntryLog) closeUnterminatedLocked(ctx context.Context, turns []string) error {
	model := l.header.CloserModel()
	for _, id := range turns {
		if err := l.synthesizeCloseLocked(ctx, id, model); err != nil {
			return err
		}
	}
	slog.Warn("entry log: closed turns no live process holds",
		"log", l.name(), "turns", len(turns))
	return nil
}

// Credits are absent, since nothing metered them; elapsed_ms spans turn_open's ts to the newest
// entry's.
func (l *EntryLog) synthesizeCloseLocked(ctx context.Context, turn, model string) error {
	st := l.turns[turn]
	for _, id := range l.settle.Open(turn) {
		res, err := json.Marshal(marotte.ClosedResult(&marotte.ToolCall{}))
		if err != nil {
			return fmt.Errorf("entry log: marshal aborted result: %w", err)
		}
		e := &marotte.Entry{
			ID: marotte.ToolResultID(id), Turn: turn, Lane: laneOrRoot(st, id),
			Kind: marotte.EntryKindToolResult, Payload: res,
		}
		if err := l.appendLocked(ctx, e); err != nil {
			return err
		}
	}
	payload, err := json.Marshal(marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeInterrupted,
		StopReasonRaw: string(marotte.StopReasonUnterminated),
		Model:         model,
		ElapsedMs:     float64(st.lastTs - st.openTs),
	})
	if err != nil {
		return fmt.Errorf("entry log: marshal synthesized turn_close: %w", err)
	}
	e := &marotte.Entry{
		ID: turn + ":unterminated", Turn: turn,
		Kind: marotte.EntryKindTurnClose, Payload: payload,
	}
	return l.appendLocked(ctx, e)
}

// errHalfRead is a rewrite that was saved and not read back: this EntryLog no longer knows its rows and must go.
var errHalfRead = errors.New("entry log: the rewritten log was not read again")

// Rewrite replaces the log with entries, the merge swap's store half, in one save: from the first turn that differs on,
// every turn is saved whole and in its order, seq numbered from 0; the turns before it keep their rows. Turns not each
// led by their own turn_open are refused with the log untouched (groupByTurn). Nothing on the header is stamped.
func (l *EntryLog) Rewrite(ctx context.Context, entries []marotte.Entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.removed {
		return ErrTombstoned
	}
	groups, err := groupByTurn(entries)
	if err != nil {
		return err
	}
	same, gone, err := l.sameTurnsLocked(ctx, groups)
	if err != nil {
		return err
	}
	if same == len(groups) && len(gone) == 0 {
		return l.writeCountersLocked(ctx)
	}
	var lines []store.Line
	for _, group := range groups[same:] {
		for i := range group {
			line, lineErr := lineOf(&group[i])
			if lineErr != nil {
				return lineErr
			}
			lines = append(lines, *line)
		}
	}
	if err := l.rows.Replace(ctx, gone, lines); err != nil {
		return fmt.Errorf("entry log: rewrite %s: %w", l.name(), err)
	}
	if err := l.rescanLocked(ctx); err != nil {
		return fmt.Errorf("%w: %w", errHalfRead, err)
	}
	return l.writeCountersLocked(ctx)
}

// sameTurnsLocked is how many of groups, from the first on, the log holds as they are and in this order, and which of its
// turns come after them. A turn's rows count together wherever they lie: a late result stands behind later turns.
func (l *EntryLog) sameTurnsLocked(ctx context.Context, groups [][]marotte.Entry) (same int, gone []string, err error) {
	type savedTurn struct {
		rows    int
		differs bool
	}
	want := make(map[string][]marotte.Entry, len(groups))
	for _, group := range groups {
		want[group[0].Turn] = group
	}
	var order []string // the log's turns, in its order
	saved := map[string]*savedTurn{}
	if _, err = l.rows.Scan(ctx, func(row store.Row) error {
		t := saved[row.Turn]
		if t == nil {
			t = &savedTurn{}
			saved[row.Turn], order = t, append(order, row.Turn)
		}
		equal, lineErr := isLineOf(&row, want[row.Turn], t.rows)
		t.rows++
		t.differs = t.differs || !equal
		return lineErr
	}); err != nil {
		return 0, nil, err
	}
	for ; same < min(len(groups), len(order)); same++ {
		turn := order[same]
		if t := saved[turn]; groups[same][0].Turn != turn || t.differs || t.rows != len(groups[same]) {
			break
		}
	}
	return same, order[same:], nil
}

// isLineOf reports whether row is the i-th entry of group as it would be saved.
func isLineOf(row *store.Row, group []marotte.Entry, i int) (bool, error) {
	if i >= len(group) {
		return false, nil
	}
	line, err := lineOf(&group[i])
	return err == nil && bytes.Equal(line.JSON, row.JSON), err
}

// groupByTurn partitions entries into one contiguous group per turn, in the input's first-appearance order, seq order
// within, each entry bounded and numbered from 0 in its group. Not by turn_open.n: a revert reuses ordinals, so n is
// ambiguous. A group its own turn_open does not lead is refused, because the log could not be opened again.
func groupByTurn(entries []marotte.Entry) ([][]marotte.Entry, error) {
	byTurn := make(map[string][]marotte.Entry)
	var order []string
	for _, e := range entries {
		if _, seen := byTurn[e.Turn]; !seen {
			order = append(order, e.Turn)
		}
		byTurn[e.Turn] = append(byTurn[e.Turn], e)
	}
	groups := make([][]marotte.Entry, 0, len(order))
	for _, turn := range order {
		group := byTurn[turn]
		slices.SortStableFunc(group, func(a, b marotte.Entry) int {
			return cmpUint(a.Seq, b.Seq)
		})
		if err := checkTurnOpenLeads(group); err != nil {
			return nil, err
		}
		for seq := range group {
			group[seq].Seq = uint64(seq)
			persistBoundEntry(&group[seq])
		}
		groups = append(groups, group)
	}
	return groups, nil
}

// checkTurnOpenLeads refuses a group that a parseable turn_open does not lead.
func checkTurnOpenLeads(group []marotte.Entry) error {
	lead := group[0]
	if lead.Kind != marotte.EntryKindTurnOpen {
		return fmt.Errorf("entry log: the rewrite of turn %q leads with %s, not with its turn_open",
			lead.Turn, lead.Kind)
	}
	var payload marotte.EntryTurnOpen
	if err := json.Unmarshal(lead.Payload, &payload); err != nil {
		return fmt.Errorf("entry log: parse turn_open of %q for a rewrite: %w", lead.Turn, err)
	}
	return nil
}

// The clamp is unreachable (a log has no more turns than lines) and states the bound.
func ordinalAsInt(n uint64) int {
	if n > math.MaxInt {
		return math.MaxInt
	}
	return int(n)
}

// cmpUint orders two uint64 without the int overflow a subtraction would carry.
func cmpUint(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// writeCountersLocked hands the header the log's counters, which win on a disagreement.
func (l *EntryLog) writeCountersLocked(ctx context.Context) error {
	if err := l.header.Counters(ctx, l.countersLocked()); err != nil {
		return fmt.Errorf("entry log: cache counters for %s: %w", l.name(), err)
	}
	return nil
}

// writeCounters caches the turn counters on the header. Separate because a turn open holds the
// lifecycle mutex and this must not: the caller releases it first, and this takes only the log's lock.
func (l *EntryLog) writeCounters(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.writeCountersLocked(ctx)
}

// TurnCounters are the header's turn caches as the log states them, written in one header write.
type TurnCounters struct {
	// Last is how the newest finished non-carrier turn ended.
	Last marotte.TurnOutcome
	// N is the newest turn's n.
	N uint64
	// EndedAt is the latest turn_close ts of a finished non-carrier turn, 0 before one.
	EndedAt int64
}

// countersLocked are the header's turn caches as the log states them.
func (l *EntryLog) countersLocked() TurnCounters {
	c := TurnCounters{N: l.turnCountLocked()}
	for _, id := range l.survivingOrderLocked() {
		// A carrier's outcome would paint a chat that has run nothing as done.
		if st := l.turns[id]; st.closed && !st.carrier {
			c.Last = st.outcome
			c.EndedAt = max(c.EndedAt, st.closeTs)
		}
	}
	return c
}

// turnCountLocked is the newest surviving turn's n, so the count covers undrawn turns and a rewind shrinks it.
func (l *EntryLog) turnCountLocked() uint64 {
	order := l.survivingOrderLocked()
	if len(order) == 0 {
		return 0
	}
	return l.turns[order[len(order)-1]].n
}

// newestSeq returns a turn's newest sealed seq, false for a turn not in the log: the live_turn stamp's version half.
// A turn with only its turn_open returns 0.
func (l *EntryLog) newestSeq(turn string) (uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.turns[turn]
	if !ok {
		return 0, false
	}
	return st.nextSeq - 1, true
}

// RailRows is the rail index: one marotte.TurnSummary per drawn turn, oldest first. A turn's row appears at the first
// drawing append and never moves, except that a turn whose only drawing rows a later wake draws loses it.
func (l *EntryLog) RailRows() []marotte.TurnSummary {
	l.mu.Lock()
	defer l.mu.Unlock()
	order := l.survivingOrderLocked()
	names := l.runNamesOf(order)
	claimed := l.claimedSteersLocked(order)
	rows := make([]marotte.TurnSummary, 0, len(order))
	for _, id := range order {
		st := l.turns[id]
		if !st.drawn(claimed) {
			continue
		}
		outcome := marotte.TurnOutcomeRunning
		if st.closed {
			outcome = st.outcome
		}
		rows = append(rows, marotte.TurnSummary{
			ID:             id,
			FirstLine:      railLineOf(st, names),
			Outcome:        outcome,
			N:              ordinalAsInt(st.n),
			Ts:             st.openTs,
			AgentInitiated: !drawnSource(st.source),
			ElapsedMs:      st.elapsedMs,
		})
	}
	return rows
}

// window is a page of the log: a read of a set of turns, made with Entries.
type window struct {
	*TurnRead
	// HasMore reports that an older turn exists outside this page.
	HasMore bool
}

// window snapshots the newest surviving turns, or those below before when it names a surviving turn here: at most
// `turns` of them, contiguous, and no more than maxBytes of log lines, except that the newest one is always served
// whole however large. A turn is never split.
func (l *EntryLog) window(turns int, before string, maxBytes int64) (window, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// One slice for resolution, selection and HasMore: resolving `before` against l.order would accept a reverted id
	// and mix in reverted turns. A reverted cursor gets errTurnNotInLog too, so the route's 400 answers a stale one.
	order := l.survivingOrderLocked()
	upper := len(order)
	if before != "" {
		i := slices.Index(order, before)
		if i < 0 {
			return window{}, fmt.Errorf("entry log: window before %w: %q", errTurnNotInLog, before)
		}
		upper = i
	}
	lower := upper
	var taken int64
	for lower > 0 && upper-lower < turns {
		size := l.turns[order[lower-1]].bytes
		if lower < upper && taken+size > maxBytes {
			break
		}
		taken += size
		lower--
	}
	read := l.snapshotLocked(order[lower:upper], 0)
	if read != nil {
		read.whole = true
	}
	return window{TurnRead: read, HasMore: lower > 0}, nil
}

// All is every surviving entry in file order, the whole-transcript read. The whole log needs AllWithReverted by name.
func (l *EntryLog) All(ctx context.Context) ([]marotte.Entry, error) {
	return l.snapshotAll().Entries(ctx)
}

// snapshotAll is All's read, for a caller that makes it after releasing its own lock.
func (l *EntryLog) snapshotAll() *TurnRead {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.snapshotLocked(l.survivingOrderLocked(), 0)
}

// AllWithReverted is the merge's read: every entry in file order, reverted included, with the set of reverted turn
// ids. The one reader past the surviving view. The set is returned so the skip rule has one implementation. Lines
// come as written, with no take-up settled onto a row: the merge rewrites them, and a settlement written into a row
// would outlive a later rewind of its take-up.
func (l *EntryLog) AllWithReverted(ctx context.Context) ([]marotte.Entry, map[string]struct{}, error) {
	l.mu.Lock()
	reverted := make(map[string]struct{})
	for _, id := range l.order {
		if l.turns[id].reverted {
			reverted[id] = struct{}{}
		}
	}
	read := l.snapshotLocked(slices.Clone(l.order), 0)
	l.mu.Unlock()
	if read != nil {
		read.asWritten = true
	}
	entries, err := read.Entries(ctx)
	return entries, reverted, err
}

// NewestRevert is the id of the last turn_revert in file order, false when none: the provenance a projection
// snapshots and its swap re-reads. Not the highest from_n: a rewrite can reorder reverts. One projection per chat,
// consumed by its swap (load_projection.go), so only a tail append can change it.
func (l *EntryLog) NewestRevert() (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.newestRevert, l.newestRevert != ""
}

// claimedSteersLocked is the set of steer ids the wakes among order draw, which their own turns then do not.
func (l *EntryLog) claimedSteersLocked(order []string) map[string]struct{} {
	claimed := map[string]struct{}{}
	for _, id := range order {
		for _, c := range l.turns[id].claims {
			claimed[c] = struct{}{}
		}
	}
	return claimed
}

// readPosition is the chat's read position: the 1-based file-order index, among every turn the log holds, of its
// newest closed, surviving, non-carrier turn that has a rail row; 0 for none. A turn the transcript does not draw
// never counts, so it lights no unread cue. A later turn has a larger index, and a rewind or a merge never lowers a
// turn's index, because neither removes a turn from the order.
func (l *EntryLog) readPosition() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	claimed := l.claimedSteersLocked(l.survivingOrderLocked())
	for n := uint64(len(l.order)); n > 0; n-- {
		if st := l.turns[l.order[n-1]]; st.closed && !st.carrier && !st.reverted && st.drawn(claimed) {
			return n
		}
	}
	return 0
}

// TurnHighWater is the number of turns the log holds, reverted ones and carriers included; it never shrinks while
// the process holds the log.
func (l *EntryLog) TurnHighWater() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return uint64(len(l.order))
}

// UnsettledWorkflowMessages answers the surviving workflow messages no surviving fact has settled, oldest first.
func (l *EntryLog) UnsettledWorkflowMessages() []marotte.WorkflowMessage {
	l.mu.Lock()
	defer l.mu.Unlock()
	fold := l.messagesLocked()
	return fold.Unsettled()
}

// messagesLocked folds the surviving turns' workflow-message lines in file order, so a rewind is the one owner of
// which rows wait and which take-ups settle.
func (l *EntryLog) messagesLocked() marotte.WorkflowMessageFold {
	return marotte.FoldWorkflowMessages(factsOf(l.messageFactsLocked()))
}

// messageFactsLocked is the surviving turns' workflow-message lines in file order, with their rows' numbers. It walks
// l.order in place rather than survivingOrderLocked's copy: every TurnRead takes this fold, and a copy of every turn
// id would make a one-step read of a run cost the run's size.
func (l *EntryLog) messageFactsLocked() []messageFact {
	var facts []messageFact
	for _, id := range l.order {
		if st := l.turns[id]; !st.reverted {
			facts = append(facts, st.messages...)
		}
	}
	slices.SortFunc(facts, func(a, b messageFact) int { return cmp.Compare(a.at, b.at) })
	return facts
}

func factsOf(facts []messageFact) []marotte.WorkflowMessageFact {
	out := make([]marotte.WorkflowMessageFact, len(facts))
	for i := range facts {
		out[i] = facts[i].fact
	}
	return out
}

// awaitsRunName reports whether a surviving turn's wake leaves run unnamed and no surviving run_named names it.
func (l *EntryLog) awaitsRunName(run string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	order := l.survivingOrderLocked()
	if _, named := l.runNamesOf(order)[run]; named {
		return false
	}
	for _, id := range order {
		if w := l.turns[id].wake; w != nil && slices.Contains(marotte.WakeRunsUnnamed(w), run) {
			return true
		}
	}
	return false
}

// resentKeys are the steer keys the surviving turns' prompts resent.
func (l *EntryLog) resentKeys() map[string]bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	keys := make(map[string]bool)
	for _, id := range l.order {
		if st := l.turns[id]; !st.reverted {
			for _, k := range st.resends {
				keys[k] = true
			}
		}
	}
	return keys
}

// holdsTurnsOf reports whether a surviving turn was sent on session: a prompt the session was sent and the chat still
// shows. Replayed turns carry no bind, so a session only resumed from kiro-cli is not counted until its first prompt
// here.
func (l *EntryLog) holdsTurnsOf(session string) bool {
	if session == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range l.order {
		if st := l.turns[id]; !st.reverted && slices.Contains(st.sessions, session) {
			return true
		}
	}
	return false
}

// wakeCauses answers marotte.WakeCausesOf for session over the surviving history: nothing when the newest surviving
// turn is closed.
func (l *EntryLog) wakeCauses(session string) marotte.WakeCauses {
	l.mu.Lock()
	defer l.mu.Unlock()
	order := l.survivingOrderLocked()
	if len(order) == 0 {
		return marotte.WakeCauses{}
	}
	cur := l.turns[order[len(order)-1]]
	if cur.closed {
		return marotte.WakeCauses{}
	}
	var prevOpened int64 = -1
	if len(order) > 1 {
		prevOpened = l.turns[order[len(order)-2]].at
	}
	facts := l.messageFactsLocked()
	positioned := make([]marotte.PositionedFact, len(facts))
	for i := range facts {
		positioned[i] = marotte.PositionedFact{Fact: facts[i].fact, At: facts[i].at}
	}
	return marotte.WakeCausesOf(positioned, session, cur.at, prevOpened)
}

// NeedsReconcile reports whether this record shows the session's own log has something it lacks, which is what runs
// the replay merge. Read from the log's records, not a header flag. Any of: (i) the header's session has no turn_bind
// or reconciled record here; (ii) a surviving turn closed unterminated with no reconciled record; (iii) a surviving
// empty steer with no reconciled record for its turn. A run's log answers false through noHeader.
func (l *EntryLog) NeedsReconcile() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	turns, session := l.reconcileTargetsLocked()
	return len(turns) > 0 || session != ""
}

// ReconcileTargets is what NeedsReconcile is true of: the surviving turns whose signal no reconciled record clears,
// in file order, and the unadopted session. One predicate with two readers, so a merge cannot clear what it does not
// hold.
func (l *EntryLog) ReconcileTargets() (turns []string, session string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reconcileTargetsLocked()
}

// lacksWords reports a turn Kiro's history may hold more of than the log. One that still runs tells at its close.
func (st *turnState) lacksWords() bool {
	return st.unterminated || st.emptySteer || (st.lost > 0 && st.closed)
}

func (l *EntryLog) reconcileTargetsLocked() (turns []string, session string) {
	if !l.header.Reconcilable() {
		return nil, ""
	}
	for _, id := range l.order {
		st := l.turns[id]
		if st == nil || st.reverted {
			continue
		}
		if !st.lacksWords() {
			continue
		}
		if _, done := l.reconciledTurns[id]; !done {
			turns = append(turns, id)
		}
	}
	return turns, l.unadoptedSessionLocked()
}

func (l *EntryLog) unadoptedSessionLocked() string {
	s := l.header.SessionID()
	if s == "" {
		return ""
	}
	if _, bound := l.boundSessions[s]; bound {
		return ""
	}
	if _, done := l.reconciledSessions[s]; done {
		return ""
	}
	return s
}

// errTurnNotInLog is the one TurnPage or window failure a caller can cause: an id with no turn here. Other errors
// mean the log is unreadable, a 500.
var errTurnNotInLog = errors.New("chat: turn is not in this log")

// TurnRead is a read of whole turns chosen under the log's lock and made outside it, so a long one holds no append up. It
// answers the rows as they were when it was taken, except that a Rewrite in between gives the turns as it left them.
type TurnRead struct {
	log *EntryLog
	// fold settles each workflow-message row with the take-up it had, unless asWritten.
	fold marotte.WorkflowMessageFold
	rng  store.Range
	// asWritten leaves the rows as they were saved.
	asWritten bool
	// whole makes a rewrite the caller's to answer (store.ErrRewritten): which turns it wants may have changed too.
	whole bool
}

// SnapshotTurns takes a read of turns' surviving lines from seq from inclusive (0 the whole turn), the turns this log
// does not hold or a rewind took left out. It answers nil with no such turn.
func (l *EntryLog) SnapshotTurns(turns []string, from uint64) *TurnRead {
	l.mu.Lock()
	defer l.mu.Unlock()
	held := slices.DeleteFunc(slices.Clone(turns), func(id string) bool {
		st := l.turns[id]
		return st == nil || st.reverted
	})
	return l.snapshotLocked(held, from)
}

// snapshotTurn is one turn's read from seq from, errTurnNotInLog when the log does not hold it or a rewind took it.
func (l *EntryLog) snapshotTurn(turn string, from uint64) (*TurnRead, error) {
	read := l.SnapshotTurns([]string{turn}, from)
	if read == nil {
		return nil, fmt.Errorf("%w: %q", errTurnNotInLog, turn)
	}
	return read, nil
}

// snapshotLocked is a read of set's lines, turns this log holds; nil for an empty set.
func (l *EntryLog) snapshotLocked(set []string, from uint64) *TurnRead {
	if len(set) == 0 {
		return nil
	}
	return &TurnRead{
		log: l, fold: l.messagesLocked(),
		rng: store.Range{Turns: set, FromSeq: from, UpTo: l.last, Rewrite: l.rewrite},
	}
}

// retake takes r again after a rewrite: the turns the log still holds, as they are now.
func (l *EntryLog) retake(r *TurnRead) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r.rng.Turns = slices.DeleteFunc(r.rng.Turns, func(id string) bool { return l.turns[id] == nil })
	r.rng.UpTo, r.rng.Rewrite = l.last, l.rewrite
	r.fold = l.messagesLocked()
}

// Entries makes the read: its lines in file order, each workflow-message row carrying the take-up it had at the
// snapshot. A nil read answers no entries.
func (r *TurnRead) Entries(ctx context.Context) ([]marotte.Entry, error) {
	entries, _, err := r.make(ctx, false)
	return entries, err
}

// Range is Entries with, beside them, the tool_calls below its first seq that a returned tool_result joins
// (marotte.ServeToolEntries' context).
func (r *TurnRead) Range(ctx context.Context) (entries, calls []marotte.Entry, err error) {
	return r.make(ctx, true)
}

// retakes is how often a read is taken again when a rewrite overtakes it; one comes at most once for each session that
// is loaded.
const retakes = 3

func (r *TurnRead) make(ctx context.Context, withCalls bool) (entries, calls []marotte.Entry, err error) {
	if r == nil {
		return nil, nil, nil
	}
	for try := 0; ; try++ {
		entries, calls, err = r.once(ctx, withCalls)
		if !errors.Is(err, store.ErrRewritten) || r.whole || try == retakes {
			break
		}
		r.log.retake(r)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("entry log: read %s: %w", r.log.name(), err)
	}
	if !r.asWritten {
		for i := range entries {
			r.fold.Settle(&entries[i])
		}
	}
	return entries, calls, nil
}

// readRows is a var so that a test can hold a read or fail it.
var readRows = (*store.Log).Read

func (r *TurnRead) once(ctx context.Context, withCalls bool) (entries, calls []marotte.Entry, err error) {
	rows, err := readRows(r.log.rows, ctx, &r.rng)
	if err != nil {
		return nil, nil, err
	}
	if entries, err = decodeRows(rows); err != nil || !withCalls {
		return entries, nil, err
	}
	if rows, err = r.log.rows.Below(ctx, &r.rng, string(marotte.EntryKindToolCall), callsMissing(entries)); err != nil {
		return nil, nil, err
	}
	calls, err = decodeRows(rows)
	return entries, calls, err
}

// callsMissing is the ids of the tool_calls entries' results name and entries does not hold.
func callsMissing(entries []marotte.Entry) []string {
	type key struct{ turn, id string }
	held := make(map[key]struct{})
	for i := range entries {
		if entries[i].Kind == marotte.EntryKindToolCall {
			held[key{entries[i].Turn, entries[i].ID}] = struct{}{}
		}
	}
	var missing []string
	for i := range entries {
		if entries[i].Kind != marotte.EntryKindToolResult {
			continue
		}
		id := marotte.ToolCallIDOfResult(entries[i].ID)
		if _, ok := held[key{entries[i].Turn, id}]; !ok {
			missing = append(missing, id)
		}
	}
	return missing
}

func decodeRows(rows []store.Row) ([]marotte.Entry, error) {
	entries := make([]marotte.Entry, len(rows))
	for i := range rows {
		if err := json.Unmarshal(rows[i].JSON, &entries[i]); err != nil {
			return nil, fmt.Errorf("row %d: %w", rows[i].ID, err)
		}
	}
	return entries, nil
}

// holds reports whether turn is one of the read's turns.
func (r *TurnRead) holds(turn string) bool { return r != nil && slices.Contains(r.rng.Turns, turn) }
