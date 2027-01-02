// Package turnlog is the in-memory accumulator for one open turn: per lane, the text or
// thinking entry still coalescing deltas and the text carry withheld beside it, frozen
// into a marotte.Entry when an append ends it.
//
// It never touches disk or assigns a position: a seal hands the entry to the injected
// Sink, which fills Seq and Ts. An append seals what it ends: a laned entry its own lane, a
// boundary lane-less entry every lane, so within one lane plus those, seq order is arrival
// order. A message entry (Steer, SteerDelivered, SteerCleared) arrives on its own clock and
// seals nothing: it takes the next seq, so it sits before the segment that was streaming when it
// arrived.
package turnlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cplieger/marotte/internal/marotte"
)

// SteerAckPrefix is the shortest span a seal can drop as an unclosed steering acknowledgement
// marker (SealDropsCarry owns the rule); a shorter carry is shown, since `[STEERING ` alone
// can open real prose.
const SteerAckPrefix = "[STEERING steer-"

// AlternationEchoOpener opens the assistant placeholder KAS inserts to keep user and assistant
// messages alternating, in both its long form and the short form a model repeats.
const AlternationEchoOpener = "(No assistant response was recorded"

// MaxAlternationEcho bounds where a placeholder's closing `)` may sit, so a long unclosed opener is
// cut or kept the same however the stream chunked it.
const MaxAlternationEcho = 400

var alternationEchoRe = regexp.MustCompile(`^\s*` + regexp.QuoteMeta(AlternationEchoOpener) + `[^()]*\)`)

// AlternationEchoLen is the length of the placeholders (each with the whitespace before it) text opens
// with, 0 when it opens with none. One that ends past MaxAlternationEcho bytes is none.
func AlternationEchoLen(text string) int {
	n := 0
	for {
		rest := text[n:]
		m := alternationEchoRe.FindStringIndex(rest[:min(len(rest), MaxAlternationEcho)])
		if m == nil {
			return n
		}
		n += m[1]
	}
}

// IsAlternationEcho reports whether text is placeholders and only whitespace after them.
func IsAlternationEcho(text string) bool {
	n := AlternationEchoLen(text)
	return n > 0 && strings.TrimLeft(text[n:], "\t\n\f\r ") == ""
}

// SealDropsCarry reports whether a seal drops carry: an unclosed steer marker (it starts with
// SteerAckPrefix and holds no `]`), or a whole placeholder held at a say's head. Carry holding a
// `]` is shown even while still a marker prefix (`[STEERING steer-0: ]`), because a reply can end
// on such a span (`see [STEERING steer-x].`) and hiding prose is worse.
func SealDropsCarry(carry string) bool {
	return (strings.HasPrefix(carry, SteerAckPrefix) && !strings.Contains(carry, "]")) || IsAlternationEcho(carry)
}

// ErrClosed reports an append to a turn whose turn_close is already on disk. The
// between-turns rule sends such an entry to the store, not here.
var ErrClosed = errors.New("turnlog: turn is closed")

// Sink persists a sealed entry: it assigns Seq and Ts, writes the line and
// reports a write failure.
type Sink interface {
	// Append files e, or answers marotte.ErrSettled when the log's settlement refused it.
	Append(ctx context.Context, e *marotte.Entry) error
	// NoteRan files that a frame showed call callID of turn reach terminalID as a tool_ran entry, nil when the
	// settlement holds it already.
	NoteRan(ctx context.Context, turn, callID, terminalID string) (*marotte.Entry, error)
	// Ran reports whether any frame showed call callID of turn reached a terminal (marotte.Settlement.Ran).
	Ran(turn, callID string) bool
	// Owner is the log's turn a frame for callID belongs to, final when that turn's call holds its engine result
	// (marotte.Settlement.Owner).
	Owner(callID string) (turn string, final, ok bool)
}

// Sealed is one entry a step froze, with the carry that seal released into it (Delta,
// broadcast as entry_delta before entry_sealed). N is the delta count at the seal; 0 marks
// an entry born sealed, which travels as one entry_appended frame. Call is the call a tool_result
// settles as its tool_call entry stored it, the pair its card is titled from (marotte.ToolCard);
// nil for any other entry.
type Sealed struct {
	Entry *marotte.Entry
	Call  *marotte.EntryToolCall
	Delta string
	N     uint64
}

// OpenCall is a tool call between its tool_call entry and its tool_result: the
// value the progress frames fold into and the result seals. StartedTs is the
// tool_call entry's own stamp, so a duration needs no clock in here.
type OpenCall struct {
	Lane string
	// Created is the call as its tool_call entry stored it: a result persists Input only when an update revised
	// the created one, and its seal carries Created as the call it settles (Sealed.Call).
	Created   marotte.EntryToolCall
	Call      marotte.ToolCall
	StartedTs int64
	// Streamed marks output that arrived as _kiro/tools/content_chunk deltas (FoldStreamed): the terminal
	// update's content restates all of it.
	Streamed bool
}

// lane is one agent's state inside a turn: at most one open entry, and the bytes
// withheld from it because they might still grow into text the filter drops.
type lane struct {
	open *marotte.OpenEntry
	// seg counts the entries each say opened in this lane, so a split say's later segments are
	// `<say>#2`, `<say>#3`.
	seg map[string]int
	// carry is the withheld text (a possible steer marker, or a say's head that may still be KAS's
	// placeholder) and carrySay the say it came from, so a released carry with no open entry opens
	// an entry under its own say.
	carry string
	// say is the text say the lane is accumulating, which an id-less text delta continues. A steer
	// ack and the read it evidences keep it in the ack's lane, as the replay projection never
	// seals at an ack; every other seal ends it.
	say      sayRef
	carrySay sayRef
	// called is that the lane filed a tool_call of its own, a hook card aside, which lets a delegate lane issue
	// (Turn.issuer).
	called bool
}

// sayRef names a say. minted marks an id marotte made up for id-less deltas: it says nothing
// about which message the stream is in, so it never ends one.
type sayRef struct {
	id     string
	minted bool
}

type aggregate struct {
	changed map[string]marotte.FileChange
	refusal *marotte.RefusalInfo
	engine  *marotte.EngineError
	model   string
	refs    []marotte.CodeReference
	facts   Facts
	credits float64
	elapsed float64
}

// Turn accumulates one open turn. Safe for concurrent use: the dispatch loop writes, the
// registries read from other goroutines, and mu is held across the Sink append so a
// reader never sees a lane between its seal and the record.
type Turn struct {
	sink  Sink
	lanes map[string]*lane
	// bound closes at the first turn_bind that reaches the sink.
	bound chan struct{}
	// calls holds every unsettled tool call by id with its lane fixed at the create, and
	// callOrder keeps arrival order for a close's aborted results.
	calls     map[string]*OpenCall
	callOrder []string
	// plan is the newest plan entry's payload bytes, for the byte-equal dedupe.
	plan []byte
	id   string
	// order is the lane keys in first-seen order, so a boundary append seals
	// every lane deterministically.
	order []string
	// issuer is where a subagent invocation is filed, since the frame's own stamp names only the delegate: the lane
	// of the newest text or thinking delta among lanes that can issue, the chat lane or a delegate that has filed a
	// call of its own, so a batched delegate's first delta leaves it with the lane still streaming the batch. A
	// delegate whose first call is a nested invocation, made while its parent still streams a batch, files in the
	// parent's lane: no frame names the issuer.
	issuer string
	agg    aggregate
	mu     sync.Mutex
	minted int
	// emitted is whether any content reached a lane. Read after Close, so a carry released
	// by the closing seal counts.
	emitted bool
	closed  bool
	// woken is whether the turn's turn_wake reached the sink.
	woken bool
}

// Open starts the accumulator for a turn. The turn_open entry (source, n) is the store's,
// appended before this call.
func Open(id string, sink Sink) *Turn {
	return &Turn{
		sink:  sink,
		lanes: make(map[string]*lane),
		calls: make(map[string]*OpenCall),
		bound: make(chan struct{}),
		id:    id,
	}
}

// Bound closes once a turn_bind is on disk: KAS accepted the prompt that opened the turn.
func (t *Turn) Bound() <-chan struct{} { return t.bound }

// ID is the turn id every entry of this turn carries.
func (t *Turn) ID() string { return t.id }

// Emitted reports whether the turn produced content: a text or thinking entry, or a laned
// entry. Lane-less entries are not content; read it after Close.
func (t *Turn) Emitted() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.emitted
}

// Planned reports whether the turn wrote a plan entry, which the reader saw though it is no content.
func (t *Turn) Planned() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.plan != nil
}

// Open is lane key's still-coalescing entry, a copy, so a delta's caller can tell
// the delta that opened the entry (N is 1) from one that extended it.
func (t *Turn) Open(key string) (marotte.OpenEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if l := t.lanes[key]; l != nil && l.open != nil {
		return *l.open, true
	}
	return marotte.OpenEntry{}, false
}

// CodeReferences is the turn's deduped attribution list so far, a copy.
func (t *Turn) CodeReferences() []marotte.CodeReference {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.agg.refs)
}

// OpenCallFor is the accumulated in-flight value of an unsettled tool call, a
// copy the progress fold writes back through SetOpenCall.
func (t *Turn) OpenCallFor(callID string) (OpenCall, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.calls[callID]
	if !ok {
		return OpenCall{}, false
	}
	return *c, true
}

// NoteRan files that a frame showed call callID reach terminalID: this turn's own call, else its owner's unsettled
// call (Sink.Owner), else a call this turn has not announced yet; a call final in its owner takes none. It answers
// the tool_ran it filed, if any.
func (t *Turn) NoteRan(ctx context.Context, callID, terminalID string) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.id
	if _, open := t.calls[callID]; !open {
		owner, final, known := t.sink.Owner(callID)
		switch {
		case known && final:
			// Filed here, the evidence would make this turn the call's owner and its next result file on it.
			return nil, nil
		case known:
			turn = owner
		}
	}
	e, err := t.sink.NoteRan(ctx, turn, callID, terminalID)
	if e == nil {
		return nil, err
	}
	return []Sealed{{Entry: e}}, err
}

// Ran reports whether any frame showed call callID of this turn reached a terminal, so no hook refused it.
func (t *Turn) Ran(callID string) bool {
	return t.sink.Ran(t.id, callID)
}

// CallOwner is the log's turn a frame for callID belongs to (Sink.Owner).
func (t *Turn) CallOwner(callID string) (turn string, final, ok bool) {
	return t.sink.Owner(callID)
}

// HasCallSince reports an unsettled tool call whose tool_call entry was stamped at
// or after since (unix milliseconds), the compaction reap's extension test.
func (t *Turn) HasCallSince(since int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.calls {
		if c.StartedTs >= since && !c.Call.Status.Terminal() {
			return true
		}
	}
	return false
}

// SetOpenCall replaces an unsettled call's accumulated value. Lane and start
// stamp are the record's own and never move; a settled or unknown id is ignored.
func (t *Turn) SetOpenCall(callID string, call *marotte.ToolCall) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if c, ok := t.calls[callID]; ok {
		c.Call = *call
	}
}

// FoldStreamed applies fold to an unsettled call's value and marks it Streamed, answering the value before and
// after; false for a settled or unknown id.
func (t *Turn) FoldStreamed(callID string, fold func(*marotte.ToolCall)) (before, after marotte.ToolCall, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.calls[callID]
	if !ok {
		return before, after, false
	}
	before = c.Call
	fold(&c.Call)
	c.Streamed = true
	return before, c.Call, true
}

// OpenEntries are copies of the turn's still-coalescing entries, one per lane holding one,
// in lane first-seen order.
func (t *Turn) OpenEntries() []marotte.OpenEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]marotte.OpenEntry, 0, len(t.order))
	for _, key := range t.order {
		if l := t.lanes[key]; l != nil && l.open != nil {
			out = append(out, *l.open)
		}
	}
	return out
}

// IssuerLane is the lane a live subagent invocation is filed in ("" before any delta), by Turn.issuer's rule.
func (t *Turn) IssuerLane() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.issuer
}

// TakeCarry hands the text lane key withholds to the text filter for a text delta of say
// sayID ("" when the delta carries none) and clears it. A delta of another message ends the
// carry's say instead: the carry settles into it, as at any seal, and nothing is handed over.
// Only two message ids differ; an id-less delta, or a carry under a minted say or none, joins.
// head reports whether the delta's say (sayID, else the say the lane is accumulating) has opened
// no text entry in this lane yet, read after any seal TakeCarry made.
func (t *Turn) TakeCarry(ctx context.Context, key, sayID string) (carry string, head bool, sealed []Sealed, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l := t.lanes[key]
	if l == nil {
		return "", true, nil, nil
	}
	if from := l.carrySay; l.carry != "" && sayID != "" && from.id != "" && !from.minted && from.id != sayID {
		if t.closed {
			return "", false, nil, ErrClosed
		}
		sealed, err = t.sealLane(ctx, key)
		return "", l.opensSay(sayID), sealed, err
	}
	carry = l.carry
	l.carry, l.carrySay = "", sayRef{}
	return carry, l.opensSay(sayID), nil, nil
}

// opensSay reports whether a text delta of sayID would open its say's first entry in l.
func (l *lane) opensSay(sayID string) bool {
	say := sayID
	if say == "" {
		say = l.say.id
	}
	return say == "" || l.seg[say] == 0
}

// SetCarry replaces what lane key withholds. sayID attributes it, so a carry released
// with nothing open opens an entry under its own say. An absent sayID takes the say the lane
// is accumulating, which an id-less delta continues; with none it stays absent.
func (t *Turn) SetCarry(key, sayID, carry string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l := t.laneOf(key)
	l.carry = carry
	switch {
	case carry == "":
		l.carrySay = sayRef{}
	case sayID == "":
		l.carrySay = l.say
	default:
		l.carrySay = sayRef{id: sayID}
	}
}

// Meter accumulates the turn's metered footer. Credits and elapsed SUM, because a
// turn can receive several metering frames and each reports its own share.
func (t *Turn) Meter(credits, elapsedMs float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.agg.credits += credits
	t.agg.elapsed += elapsedMs
}

// SetModel latches which model answered the turn; first non-empty write wins, so
// a mid-turn switch does not relabel work already done.
func (t *Turn) SetModel(model string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if model != "" && t.agg.model == "" {
		t.agg.model = model
	}
}

// SetRefusal latches the turn's refusal metadata; first write wins.
func (t *Turn) SetRefusal(r *marotte.RefusalInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r != nil && t.agg.refusal == nil {
		t.agg.refusal = r
	}
}

// SetEngineError latches the engine's account of a failed execution; last write
// wins, because a retried attempt and a sub-agent fault write earlier copies.
func (t *Turn) SetEngineError(e marotte.EngineError) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.agg.engine = &e
}

// EngineError is the latched engine account, nil when none arrived.
func (t *Turn) EngineError() *marotte.EngineError {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.agg.engine
}

// SealLane freezes lane key's open entry and settles its carry, for a caller that
// must END a lane's prose with nothing to append (a refusal explanation is metadata, not
// assistant text). A no-op on a lane with nothing open or withheld.
func (t *Turn) SealLane(ctx context.Context, key string) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	return t.sealLane(ctx, key)
}

// SealOpen freezes every lane's open entry and settles its carry, as Close does first, for a caller that
// reads the sealed entries before choosing the turn's conclusion.
func (t *Turn) SealOpen(ctx context.Context) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	return t.sealAll(ctx)
}

// ChangedFile accumulates one path's line delta. Two edits to one file in one
// turn sum, which is the turn's own churn.
func (t *Turn) ChangedFile(path string, added, removed int, isNew bool) {
	if path == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.agg.changed == nil {
		t.agg.changed = make(map[string]marotte.FileChange)
	}
	fc, ok := t.agg.changed[path]
	if !ok {
		fc.IsNewFile = isNew
	}
	fc.LinesAdded += added
	fc.LinesRemoved += removed
	t.agg.changed[path] = fc
}

// AddCodeReferences merges licensed-code attributions, deduped whole, because the
// client replaces its own list rather than appending.
func (t *Turn) AddCodeReferences(refs ...marotte.CodeReference) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range refs {
		if !slices.Contains(t.agg.refs, r) {
			t.agg.refs = append(t.agg.refs, r)
		}
	}
}

// TextDelta folds a text delta into lane key: it extends an open text entry under the same
// say, otherwise seals the lane and opens a new one, so a new say id starts a new entry
// (the replay projection's rule).
func (t *Turn) TextDelta(ctx context.Context, key, sayID, delta string) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.delta(ctx, key, sayID, delta, marotte.EntryKindText)
}

// ThinkingDelta is TextDelta for a reasoning stream. A text entry open in the
// same lane seals: a same-lane entry of the wrong kind is a barrier.
func (t *Turn) ThinkingDelta(ctx context.Context, key, sayID, delta string) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.delta(ctx, key, sayID, delta, marotte.EntryKindThinking)
}

func (t *Turn) delta(ctx context.Context, key, sayID, delta string, kind marotte.EntryKind) ([]Sealed, error) {
	if t.closed {
		return nil, ErrClosed
	}
	l := t.laneOf(key)
	if key == "" || l.called {
		t.issuer = key
	}
	// An absent say id extends: sealing on every id-less delta would fragment one prose run.
	if l.open != nil && l.open.Kind == kind && (sayID == "" || marotte.SayIDOf(l.open.ID) == sayID) {
		l.open.Text += delta
		l.open.N++
		return nil, nil
	}
	say := sayRef{id: sayID}
	if sayID == "" && kind == marotte.EntryKindText {
		say = l.say
	}
	sealed, err := t.sealLane(ctx, key)
	if err != nil {
		return sealed, err
	}
	t.openEntry(l, key, kind, say, delta)
	return sealed, nil
}

// ToolCall appends a tool_call in lane key, the lane fixed for the call's whole
// life, and records the call as unsettled so a close can abort it.
func (t *Turn) ToolCall(ctx context.Context, key string, call *marotte.EntryToolCall) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.toolCall(ctx, key, call)
}

func (t *Turn) toolCall(ctx context.Context, key string, call *marotte.EntryToolCall) ([]Sealed, error) {
	var appended *marotte.Entry
	sealed, err := t.laned(ctx, key, marotte.EntryKindToolCall, call.ID, call, func(e *marotte.Entry) {
		appended = e
	})
	if appended != nil {
		if call.Kind != marotte.ToolKindHook {
			t.laneOf(key).called = true
		}
		t.trackCall(call.ID, key, call, appended.Ts)
	}
	return sealed, settledIsFiled(err)
}

// settledIsFiled is a log's refusal of a create or result the settlement already holds, which files nothing and
// fails nothing.
func settledIsFiled(err error) error {
	if errors.Is(err, marotte.ErrSettled) {
		return nil
	}
	return err
}

// SteeringLoaded appends a steering box in lane key under a minted steering id. It is neither
// content nor a call in flight: Emitted stays false, so a turn that only loaded steering still
// reads as empty, and it is never tracked, so the reap and the close's abort skip it.
func (t *Turn) SteeringLoaded(ctx context.Context, key string, call *marotte.EntryToolCall) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	sealed, err := t.sealLane(ctx, key)
	if err != nil {
		return sealed, err
	}
	box := *call
	box.ID = marotte.SteeringCallIDPrefix + t.mintID()
	s, err := t.append(ctx, key, marotte.EntryKindToolCall, box.ID, box, "")
	if err != nil {
		return sealed, err
	}
	return append(sealed, s), nil
}

// Invocation appends a subagent invocation's tool_call in the ISSUER's lane, sealing the
// issuer's open text like an ordinary card; delegateID, the lane it OPENS, goes into the
// payload as the merge's pairing key. issuerLane is the caller's: the frame names the delegate.
func (t *Turn) Invocation(ctx context.Context, issuerLane, delegateID string, call *marotte.EntryToolCall) ([]Sealed, error) {
	stamped := *call
	stamped.AgentSubtaskID = delegateID
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.toolCall(ctx, issuerLane, &stamped)
}

// ToolResult appends a call's settled value in the CALL's lane, whatever lane the
// update carried, and settles the call. A disagreement is logged with both values
// and folds where the call is; there is no late adoption.
func (t *Turn) ToolResult(ctx context.Context, updateLane, callID string, res *marotte.EntryToolResult) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.toolResult(ctx, updateLane, callID, res)
}

// RefusedCall appends a call a hook refused before any create announced it, then its result, under one lock so a
// close cannot abort the call between them. The log's settlement files each half at most once.
func (t *Turn) RefusedCall(ctx context.Context, key string, call *marotte.EntryToolCall, res *marotte.EntryToolResult) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sealed, err := t.toolCall(ctx, key, call)
	if err != nil {
		return sealed, err
	}
	more, err := t.toolResult(ctx, key, call.ID, res)
	return append(sealed, more...), err
}

func (t *Turn) toolResult(ctx context.Context, updateLane, callID string, res *marotte.EntryToolResult) ([]Sealed, error) {
	key := updateLane
	var call *marotte.EntryToolCall
	if c, known := t.calls[callID]; known {
		if updateLane != c.Lane {
			slog.Warn("turnlog: tool_call_update lane disagrees with its call's lane",
				"turn", t.id, "tool_call", callID, "call_lane", c.Lane, "update_lane", updateLane)
		}
		key = c.Lane
		call = &c.Created
	}
	filed := false
	sealed, err := t.laned(ctx, key, marotte.EntryKindToolResult, marotte.ToolResultID(callID), t.agg.facts.WithInteraction(callID, res), func(*marotte.Entry) {
		filed = true
	})
	if filed || errors.Is(err, marotte.ErrSettled) {
		t.settleCall(callID)
	}
	if filed {
		// laned's own entry is its last seal.
		sealed[len(sealed)-1].Call = call
	}
	return sealed, settledIsFiled(err)
}

// SteerAck appends the acknowledgement the marker filter stripped out of a chunk,
// in that chunk's own lane.
func (t *Turn) SteerAck(ctx context.Context, key, steerID, text string) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	payload := marotte.EntrySteerAck{SteerID: steerID, Text: text}
	return t.keepSay(key, func() ([]Sealed, error) {
		return t.laned(ctx, key, marotte.EntryKindSteerAck, marotte.SteerAckID(steerID), payload, nil)
	})
}

// keepSay runs op and gives lane key back the say op's seals ended: the ack marker sat inside
// the say's prose, so the say goes on after it.
func (t *Turn) keepSay(key string, op func() ([]Sealed, error)) ([]Sealed, error) {
	l := t.laneOf(key)
	say := l.say
	sealed, err := op()
	l.say = say
	return sealed, err
}

// SteerDelivered appends a workflow message's take-up, an interjection like the steer it settles.
func (t *Turn) SteerDelivered(ctx context.Context, d *marotte.EntrySteerDelivered) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.interject(ctx, marotte.EntryKindSteerDelivered, marotte.SteerDeliveredID(d.SteerID), *d)
}

// SteerCleared appends a steering clear under id, an interjection like a take-up.
func (t *Turn) SteerCleared(ctx context.Context, id string, c *marotte.EntrySteerCleared) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.interject(ctx, marotte.EntryKindSteerCleared, id, *c)
}

// TurnBind appends the id KAS holds the prompt under. Lane-less with no
// exception, so it seals every lane; on the ordinary path nothing is open.
func (t *Turn) TurnBind(ctx context.Context, bind marotte.EntryTurnBind) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sealed, err := t.laneless(ctx, marotte.EntryKindTurnBind, t.mintID(), bind)
	if err == nil {
		select {
		case <-t.bound:
		default:
			close(t.bound)
		}
	}
	return sealed, err
}

// Woken reports whether the turn's turn_wake is on disk; a caller skips building a second one.
func (t *Turn) Woken() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.woken
}

// TurnWake appends what started this agent-initiated turn, once: a later call writes nothing. An
// interjection, so a wake recorded beside streaming prose never splits it.
func (t *Turn) TurnWake(ctx context.Context, w *marotte.EntryTurnWake) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.woken {
		return nil, nil
	}
	sealed, err := t.interject(ctx, marotte.EntryKindTurnWake, t.mintID(), *w)
	if err == nil {
		t.woken = true
	}
	return sealed, err
}

// RunNamed appends a run's display name for the wakes that named it before it was known, an
// interjection like the wake.
func (t *Turn) RunNamed(ctx context.Context, n *marotte.EntryRunNamed) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.interject(ctx, marotte.EntryKindRunNamed, t.mintID(), *n)
}

// JobEnded appends a background job's end as an interjection, like a steer: the job is not this turn's.
func (t *Turn) JobEnded(ctx context.Context, e *marotte.EntryJobEnded) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.interject(ctx, marotte.EntryKindJobEnded, marotte.JobEndedID(e.JobID), *e)
}

// CodeReviewNotice appends a code review notice as an interjection, sealing no lane.
func (t *Turn) CodeReviewNotice(ctx context.Context, id string, n *marotte.EntryCodeReviewNotice) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.interject(ctx, marotte.EntryKindCodeReviewNotice, id, *n)
}

// Steer appends a steer in any state as an interjection: it seals no lane, whatever is streaming.
func (t *Turn) Steer(ctx context.Context, steerID string, steer *marotte.EntrySteer) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.interject(ctx, marotte.EntryKindSteer, steerID, steer)
}

// SteerHook appends a lane-less hook card that ran on a steer, sealing nothing, so it sits where that steer's entry
// does (Steer).
func (t *Turn) SteerHook(ctx context.Context, call *marotte.EntryToolCall) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sealed, err := t.interject(ctx, marotte.EntryKindToolCall, call.ID, call)
	if err != nil {
		return sealed, settledIsFiled(err)
	}
	t.emitted = true
	t.trackCall(call.ID, "", call, sealed[0].Entry.Ts)
	return sealed, nil
}

// SteerRead appends a steer whose read lane key's ack marker evidences, ahead of that ack. A
// delegate's goes in its lane, sealing only it, so the lane records WHICH agent read the steer;
// the agent's own (key "") is a lane-less boundary, since the marker sits in its stream. Either
// way lane key keeps its say.
func (t *Turn) SteerRead(ctx context.Context, key, steerID string, steer *marotte.EntrySteer) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.keepSay(key, func() ([]Sealed, error) {
		if key == "" {
			return t.laneless(ctx, marotte.EntryKindSteer, steerID, steer)
		}
		return t.laned(ctx, key, marotte.EntryKindSteer, steerID, steer, nil)
	})
}

// Plan appends a plan state, sealing nothing when its entries are byte-equal to the newest
// plan entry (the wire resends the whole array on every update).
func (t *Turn) Plan(ctx context.Context, plan marotte.EntryPlan) ([]Sealed, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return nil, fmt.Errorf("turnlog: marshal plan: %w", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.plan != nil && bytes.Equal(t.plan, raw) {
		return nil, nil
	}
	sealed, err := t.laneless(ctx, marotte.EntryKindPlan, t.mintID(), plan)
	if err != nil {
		return sealed, err
	}
	t.plan = raw
	return sealed, nil
}

// Compaction appends a completed compaction. The id is derived from the summary
// bytes, so the live entry and its replayed twin carry one id; emptyOrdinal counts
// the log's empty-summary compactions from 1.
func (t *Turn) Compaction(ctx context.Context, summary string, emptyOrdinal int) ([]Sealed, error) {
	id := marotte.CompactionEntryID([]byte(summary), emptyOrdinal)
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.laneless(ctx, marotte.EntryKindCompaction, id, marotte.EntryCompaction{Summary: summary})
}

// CompactionFailed appends a compaction that did not complete.
func (t *Turn) CompactionFailed(ctx context.Context, reason string) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	payload := marotte.EntryCompactionFailed{Reason: reason}
	return t.laneless(ctx, marotte.EntryKindCompactionFailed, t.mintID(), payload)
}

// CompactAsked appends the words of a compaction the reader asked for as an interjection, like a steer.
func (t *Turn) CompactAsked(ctx context.Context, p marotte.EntryCompactAsked) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.interject(ctx, marotte.EntryKindCompactAsked, t.mintID(), p)
}

// SafetyBlocked appends the safety properties an enforce-mode block violated.
func (t *Turn) SafetyBlocked(ctx context.Context, properties []string) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	payload := marotte.EntrySafetyBlocked{Properties: properties}
	return t.laneless(ctx, marotte.EntryKindSafetyBlocked, t.mintID(), payload)
}

// ModelSwitched appends an applied model switch. The switch applies while idle, so it lands
// by the between-turns rule or on a turn with nothing open. Takes the payload so the adjacent
// strings cannot be transposed.
func (t *Turn) ModelSwitched(ctx context.Context, p *marotte.EntryModelSwitched) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.laneless(ctx, marotte.EntryKindModelSwitched, t.mintID(), *p)
}

// ModelSwitchedAs is ModelSwitched under the caller's entry id, for a row whose write must be recognisable when
// repeated (marotte.ParkedSwitchEntryID).
func (t *Turn) ModelSwitchedAs(ctx context.Context, id string, p *marotte.EntryModelSwitched) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.laneless(ctx, marotte.EntryKindModelSwitched, id, *p)
}

// ModelRouted appends KAS's in-turn Auto routing notice at its position in the turn.
func (t *Turn) ModelRouted(ctx context.Context, p marotte.EntryModelRouted) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.laneless(ctx, marotte.EntryKindModelRouted, t.mintID(), p)
}

// ModelFallback appends KAS's in-turn model fallback notice at its position in the turn: a sub-agent's in its lane,
// which it alone seals, the turn's own ("") in none.
func (t *Turn) ModelFallback(ctx context.Context, lane string, p *marotte.EntryModelFallback) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if lane != "" {
		return t.laned(ctx, lane, marotte.EntryKindModelFallback, t.mintID(), *p, nil)
	}
	return t.laneless(ctx, marotte.EntryKindModelFallback, t.mintID(), *p)
}

// ModeSwitched appends an applied mode switch, with ModelSwitched's position rule. Takes the
// payload so From and To cannot be transposed.
func (t *Turn) ModeSwitched(ctx context.Context, p marotte.EntryModeSwitched) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.laneless(ctx, marotte.EntryKindModeSwitched, t.mintID(), p)
}

// Close ends the turn: every lane's open entry seals, every tool_call still in
// flight gets a tool_result{status: aborted} in its own lane (a call kiro-cli moved
// into a background job is sealed as it stands, since the job outlives the turn),
// then the turn_close carries the aggregate. Idempotent by refusal — a second closer answers
// ErrClosed and writes nothing.
func (t *Turn) Close(ctx context.Context, c marotte.TurnConclusion) ([]Sealed, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	sealed, err := t.sealAll(ctx)
	if err != nil {
		return sealed, err
	}
	for _, id := range slices.Clone(t.callOrder) {
		open := t.calls[id]
		res := t.agg.facts.WithInteraction(id, closedResult(open))
		s, aerr := t.append(ctx, open.Lane, marotte.EntryKindToolResult, marotte.ToolResultID(id), res, "")
		if errors.Is(aerr, marotte.ErrSettled) {
			t.settleCall(id)
			continue
		}
		if aerr != nil {
			// The call stays held, so a retried close still aborts it.
			return sealed, aerr
		}
		t.settleCall(id)
		s.Call = &open.Created
		sealed = append(sealed, s)
	}
	c = c.WithContent(t.emitted)
	footer := marotte.EntryTurnClose{
		ChangedFiles:   t.agg.changed,
		Refusal:        t.agg.refusal,
		Outcome:        c.Outcome,
		StopReasonRaw:  string(c.RawStop),
		FailureReason:  c.Reason,
		FailureKind:    c.FailureKind,
		Model:          t.agg.model,
		CodeReferences: t.agg.refs,
		Credits:        t.agg.credits,
		ElapsedMs:      t.agg.elapsed,
		Truncated:      c.Truncated,
		Unanswered:     c.Unanswered,
		EndedOffTurn:   c.EndedOffTurn,
	}
	t.agg.facts.Stamp(&footer)
	if e := t.agg.engine; e != nil {
		footer.EngineErrorClass = EngineClass(e.ErrorType, c.Outcome)
		footer.EngineErrorSource = EngineSource(e.Source, c.Outcome)
	}
	s, err := t.append(ctx, "", marotte.EntryKindTurnClose, t.mintID(), footer, "")
	if err != nil {
		return sealed, err
	}
	t.closed = true
	return append(sealed, s), nil
}

// laned appends an entry that belongs to one lane, sealing that lane's open entry
// first. after runs with the appended entry once the write landed, so a failed
// write records nothing.
func (t *Turn) laned(ctx context.Context, key string, kind marotte.EntryKind, id string, payload any, after func(*marotte.Entry)) ([]Sealed, error) {
	if t.closed {
		return nil, ErrClosed
	}
	sealed, err := t.sealLane(ctx, key)
	if err != nil {
		return sealed, err
	}
	s, err := t.append(ctx, key, kind, id, payload, "")
	if err != nil {
		return sealed, err
	}
	t.emitted = true
	if after != nil {
		after(s.Entry)
	}
	return append(sealed, s), nil
}

// laneless appends a boundary entry belonging to no lane, sealing EVERY lane first: at the
// moment it takes a seq, no open entry at all is still open.
func (t *Turn) laneless(ctx context.Context, kind marotte.EntryKind, id string, payload any) ([]Sealed, error) {
	if t.closed {
		return nil, ErrClosed
	}
	sealed, err := t.sealAll(ctx)
	if err != nil {
		return sealed, err
	}
	s, err := t.append(ctx, "", kind, id, payload, "")
	if err != nil {
		return sealed, err
	}
	return append(sealed, s), nil
}

// interject appends a lane-less entry that seals nothing: every open entry keeps its id and
// text, and seals later at a seq above this one.
func (t *Turn) interject(ctx context.Context, kind marotte.EntryKind, id string, payload any) ([]Sealed, error) {
	if t.closed {
		return nil, ErrClosed
	}
	s, err := t.append(ctx, "", kind, id, payload, "")
	if err != nil {
		return nil, err
	}
	return []Sealed{s}, nil
}

func (t *Turn) sealAll(ctx context.Context) ([]Sealed, error) {
	var sealed []Sealed
	for _, key := range slices.Clone(t.order) {
		s, err := t.sealLane(ctx, key)
		sealed = append(sealed, s...)
		if err != nil {
			return sealed, err
		}
	}
	return sealed, nil
}

// A carry released with nothing open opens a text entry and seals it in the same step; settleCarry
// decides what is released. The lane's say ends.
func (t *Turn) sealLane(ctx context.Context, key string) ([]Sealed, error) {
	l := t.lanes[key]
	if l == nil {
		return nil, nil
	}
	defer func() { l.say = sayRef{} }()
	released, releasedSay := l.settleCarry()
	var n uint64
	switch {
	case l.open != nil:
		l.open.Text += released
		if released != "" {
			l.open.N++
		}
		n = l.open.N
	case released != "":
		// Opened and sealed in one step, never announced: N == 0 makes it one entry_appended.
		t.openEntry(l, key, marotte.EntryKindText, releasedSay, released)
		released = ""
	default:
		return nil, nil
	}
	open := l.open
	l.open = nil
	var payload any = marotte.EntryText{Text: open.Text}
	if open.Kind == marotte.EntryKindThinking {
		payload = marotte.EntryThinking{Text: open.Text}
	}
	s, err := t.append(ctx, key, open.Kind, open.ID, payload, released)
	if err != nil {
		return nil, err
	}
	s.N = n
	return []Sealed{s}, nil
}

func (l *lane) settleCarry() (released string, say sayRef) {
	carry, carrySay := l.carry, l.carrySay
	l.carry, l.carrySay = "", sayRef{}
	if carry == "" || SealDropsCarry(carry) {
		return "", sayRef{}
	}
	return carry, carrySay
}

// A say this lane already opened an entry for is one a seal split, so its later segments take
// `<say>#k`; an absent id takes a server-minted one, as the projection's own fallback does.
func (t *Turn) openEntry(l *lane, key string, kind marotte.EntryKind, say sayRef, delta string) {
	if say.id == "" {
		say = sayRef{id: t.mintID(), minted: true}
	}
	if l.seg == nil {
		l.seg = make(map[string]int)
	}
	l.seg[say.id]++
	id := say.id
	if k := l.seg[say.id]; k > 1 {
		id = marotte.SaySegmentID(say.id, k)
	}
	l.say = sayRef{}
	if kind == marotte.EntryKindText {
		l.say = say
	}
	l.open = &marotte.OpenEntry{Turn: t.id, ID: id, Lane: key, Kind: kind, Text: delta, N: 1}
	t.emitted = true
}

// append freezes one entry and hands it to the sink, which assigns Seq and Ts.
func (t *Turn) append(ctx context.Context, key string, kind marotte.EntryKind, id string, payload any, delta string) (Sealed, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Sealed{}, fmt.Errorf("turnlog: marshal %s: %w", kind, err)
	}
	e := &marotte.Entry{ID: id, Turn: t.id, Lane: key, Kind: kind, Payload: raw}
	if err := t.sink.Append(ctx, e); err != nil {
		return Sealed{}, err
	}
	return Sealed{Entry: e, Delta: delta}, nil
}

// laneOf returns lane key, recording its first-seen position so a lane-less seal
// has a deterministic order.
func (t *Turn) laneOf(key string) *lane {
	l, ok := t.lanes[key]
	if ok {
		return l
	}
	l = &lane{}
	t.lanes[key] = l
	t.order = append(t.order, key)
	return l
}

func (t *Turn) trackCall(id, key string, call *marotte.EntryToolCall, ts int64) {
	if _, dup := t.calls[id]; dup {
		return
	}
	t.calls[id] = &OpenCall{Call: marotte.ToolCallOfEntry(call), Created: *call, Lane: key, StartedTs: ts}
	t.callOrder = append(t.callOrder, id)
}

// closedResult is a close's result for a call still in flight (marotte.ClosedResult) with the input an update
// revised, so a reload titles the card as the live one was (marotte.SettledToolCall).
func closedResult(open *OpenCall) *marotte.EntryToolResult {
	res := marotte.ClosedResult(&open.Call)
	if !bytes.Equal(open.Call.Input, open.Created.Input) {
		res.Input = open.Call.Input
	}
	return &res
}

func (t *Turn) settleCall(id string) {
	delete(t.calls, id)
	t.callOrder = slices.DeleteFunc(t.callOrder, func(s string) bool { return s == id })
}

// Derived from the turn id and a counter, so it is unique per log and stable for a fixture.
func (t *Turn) mintID() string {
	t.minted++
	return t.id + ":e" + strconv.Itoa(t.minted)
}
