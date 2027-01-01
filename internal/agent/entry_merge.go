package agent

// The replay merge: KAS's account of a chat folded into the record. The record's order is
// the spine; nothing is sorted and no timestamp read. A projected entry the record lacks
// lands after the record twins of what KAS replayed before it, so a mid-turn steer stays put.
// swapMerged owns the two gates.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// recordTurn is one turn as the log holds it: entries in seq order, turn_open at index 0
// (recordTurnsOf builds it). A Reverted turn is emitted unchanged and never paired, so no
// replay can resurrect it.
type recordTurn struct {
	Entries  []marotte.Entry
	Reverted bool
}

// mergedTurn is one merged turn: entries in write order, seq renumbered from 0, turn_open's
// n the turn's ordinal among surviving turns. Reverted keeps a hidden turn out of that numbering.
type mergedTurn struct {
	Entries  []marotte.Entry
	Reverted bool
}

// Derived from the turn id, not random, so a second merge of the same replay is a no-op.
const synthesizedCloserSuffix = ":close"

// recordTurnsOf groups one log read into the merge spine, turns in the read's first-appearance
// order, entries by seq, each stamped from reverted. A turn without turn_open is skipped with
// a Warn. Never sorted by turn_open.n: a revert can reuse an ordinal.
func recordTurnsOf(entries []marotte.Entry, reverted map[string]struct{}) []recordTurn {
	byTurn := make(map[string][]marotte.Entry)
	var order []string
	for _, e := range entries {
		if _, seen := byTurn[e.Turn]; !seen {
			order = append(order, e.Turn)
		}
		byTurn[e.Turn] = append(byTurn[e.Turn], e)
	}
	turns := make([]recordTurn, 0, len(order))
	for _, id := range order {
		group := byTurn[id]
		slices.SortStableFunc(group, func(a, b marotte.Entry) int {
			return cmp.Compare(a.Seq, b.Seq)
		})
		if _, ok := turnOpenOf(group); !ok {
			slog.Warn("entry merge: a log read holds a turn with no turn_open, skipped",
				"turn", id, "entries", len(group))
			continue
		}
		_, hidden := reverted[id]
		turns = append(turns, recordTurn{Entries: group, Reverted: hidden})
	}
	return turns
}

// turnOpenOf reads a turn's turn_open payload, false when absent or undecodable.
func turnOpenOf(entries []marotte.Entry) (marotte.EntryTurnOpen, bool) {
	for i := range entries {
		if entries[i].Kind != marotte.EntryKindTurnOpen {
			continue
		}
		var open marotte.EntryTurnOpen
		if json.Unmarshal(entries[i].Payload, &open) != nil {
			return marotte.EntryTurnOpen{}, false
		}
		return open, true
	}
	return marotte.EntryTurnOpen{}, false
}

// mergeScoped folds a replay's turns into the record's and reports whether anything moved. Pure. sid scopes pairing
// rule one: a turn_bind naming another session falls to rule two. A nil facts merges every projected turn. A non-nil
// facts is a record with no evidence of loss of its own, so only the wake facts and job end fills are written: a
// corrected turn merges its turn_wake alone (no hook cards), an inserted one is placed as any unpaired turn, and every
// other replayed row (a surviving turn's say a reverted turn holds, a turn whose ids were all minted) is the record's
// to keep out.
func mergeScoped(record []recordTurn, projected []translate.ProjectedTurn, sid string, facts *wakeFacts) (merged []mergedTurn, changed bool) {
	recPartner, projPartner := pairTurns(record, projected, sid)
	dropped := ownedElsewhere(record, projected, projPartner, sid)
	skipped := facts.unproven(dropped, projPartner, len(projected))
	carried := carriedSteerKeys(record)
	recorded := recordedHookTurns(record)
	// An unpaired projected turn goes right after the nearest paired record turn before it in KAS
	// order, else at the head. Only a paired turn has a KAS position, which puts a resumed
	// session's history ahead of the prompt that opened it. A record turn holding one of the
	// turn's pre-prompt hook cards ran before it too: a blocked attempt has no KAS turn.
	buckets, anchors := projectedAnchors(record, projected, projPartner, skipped, recorded)
	hooks := planReplayedHooks(&hookWindow{
		record: record, projected: projected, recPartner: recPartner,
		projPartner: projPartner, anchors: anchors, recorded: recorded, dropped: facts.unplanned(skipped),
	})
	for id := range hooks.moved {
		carried[id] = struct{}{}
	}
	out := make([]mergedTurn, 0, len(record)+len(projected))
	carrier := func(cards []marotte.Entry) {
		if len(cards) > 0 {
			out = append(out, hookCarrier(cards))
			changed = true
		}
	}
	insert := func(j int) {
		carrier(hooks.before[j])
		if turn, ok := insertedTurn(&projected[j], carried); ok {
			out = append(out, turn)
			changed = true
		}
		carrier(hooks.after[j])
	}
	for _, j := range buckets[headAnchor] {
		insert(j)
	}
	for i := range record {
		turn := keptTurn(&record[i])
		if j, paired := recPartner[i]; paired && !skipped[j] {
			carrier(hooks.before[j])
			var moved bool
			turn, moved = mergeTurn(&record[i], facts.proven(&projected[j]), carried)
			changed = changed || moved
		}
		changed = fileHooks(&turn, hooks.into[i], hooks.runs[i]) || changed
		out = append(out, turn)
		carrier(hooks.afterRecord[i])
		for _, j := range buckets[i] {
			insert(j)
		}
	}
	ends := fillJobEnds(out, projectedJobEnds(projected, dropped))
	moved := renumber(out)
	filled := fillTimestamps(out)
	return out, moved || filled || ends || changed
}

// projectedJobEnds is each replayed job_ended row of the projected turns not dropped, by entry id.
func projectedJobEnds(projected []translate.ProjectedTurn, dropped map[int]bool) map[string]*marotte.EntryJobEnded {
	ends := make(map[string]*marotte.EntryJobEnded)
	for j := range projected {
		if dropped[j] {
			continue
		}
		for k := range projected[j].Entries {
			e := &projected[j].Entries[k]
			var end marotte.EntryJobEnded
			if e.Kind == marotte.EntryKindJobEnded && json.Unmarshal(e.Payload, &end) == nil {
				ends[e.ID] = &end
			}
		}
	}
	return ends
}

// fillJobEnds fills each surviving job_ended from the replay's row for the same job, whichever turns the two were filed
// in: the live end lands in the turn it arrived in, KAS's where it persisted the notice. Reports whether one changed.
func fillJobEnds(turns []mergedTurn, ends map[string]*marotte.EntryJobEnded) bool {
	changed := false
	for i := range turns {
		if turns[i].Reverted {
			continue
		}
		for k := range turns[i].Entries {
			e := &turns[i].Entries[k]
			src := ends[e.ID]
			var end marotte.EntryJobEnded
			if e.Kind != marotte.EntryKindJobEnded || src == nil || json.Unmarshal(e.Payload, &end) != nil {
				continue
			}
			before := end
			end.FillFrom(src)
			if end != before {
				setPayload(e, end)
				changed = true
			}
		}
	}
	return changed
}

// replayFillsJobEnd reports whether the replay knows a fact a surviving recorded job_ended lacks, which no record
// signal raises: a live end filed from the notice alone has no output or card.
func replayFillsJobEnd(record []recordTurn, projected []translate.ProjectedTurn, sid string) bool {
	_, projPartner := pairTurns(record, projected, sid)
	ends := projectedJobEnds(projected, ownedElsewhere(record, projected, projPartner, sid))
	if len(ends) == 0 {
		return false
	}
	turns := make([]mergedTurn, 0, len(record))
	for i := range record {
		turns = append(turns, keptTurn(&record[i]))
	}
	return fillJobEnds(turns, ends)
}

// headAnchor is projectedAnchors' bucket for the turns that go ahead of every record turn.
const headAnchor = -1

// projectedAnchors buckets each unpaired projected turn not dropped under the record turn it follows, and answers each
// one's anchor.
func projectedAnchors(record []recordTurn, projected []translate.ProjectedTurn, projPartner map[int]int, dropped map[int]bool, recorded map[string]int) (buckets map[int][]int, anchors []int) {
	buckets = make(map[int][]int, len(projected))
	anchors = make([]int, len(projected))
	anchor := headAnchor
	for j := range projected {
		if rec, paired := projPartner[j]; paired {
			anchor = rec
			continue
		}
		if dropped[j] {
			continue
		}
		anchor = max(anchor, hookAnchor(projected[j].HooksBefore, recorded, record))
		anchors[j] = anchor
		buckets[anchor] = append(buckets[anchor], j)
	}
	return buckets, anchors
}

// fillTimestamps gives each turn row with no timestamp one from its place in the merged log: a turn_open its own
// turn's first, else every such row its predecessor's, else (at the head) the first after it. KAS replays settled
// calls with no timestamp, and a turn it closed on a recovered end gets its closer from the merge. A reconciled
// record is the merge's own bookkeeping, not a turn row, and is left as written.
func fillTimestamps(turns []mergedTurn) bool {
	var f tsFill
	for i := range turns {
		entries := turns[i].Entries
		for j := range entries {
			if e := &entries[j]; e.Kind != marotte.EntryKindReconciled {
				f.entry(e, entries)
			}
		}
	}
	return f.changed
}

// tsFill is fillTimestamps' walk: the newest timestamp seen, and the head rows waiting for the first one.
type tsFill struct {
	head    []*marotte.Entry
	last    int64
	changed bool
}

func (f *tsFill) entry(e *marotte.Entry, turn []marotte.Entry) {
	if e.Ts == 0 && e.Kind == marotte.EntryKindTurnOpen {
		if k := slices.IndexFunc(turn, func(x marotte.Entry) bool { return x.Ts != 0 }); k >= 0 {
			e.Ts, f.changed = turn[k].Ts, true
		}
	}
	switch {
	case e.Ts != 0:
		f.last = e.Ts
		for _, h := range f.head {
			h.Ts, f.changed = f.last, true
		}
		f.head = f.head[:0]
	case f.last != 0:
		e.Ts, f.changed = f.last, true
	default:
		f.head = append(f.head, e)
	}
}

// carriedSteerKeys is every steer row key a record prompt or steer names in Resends, in any turn:
// that carrier holds the row's words under no entry of the key's own, while KAS replays the row
// at its send position. A recorded job_ended's or code_review_notice's id is one too: the live row is filed where it
// arrived, while KAS replays its notice where it persisted the row, often another turn. So is a
// recorded hook card's: KAS replays a blocked prompt's UserPromptSubmit hook in the next turn.
func carriedSteerKeys(record []recordTurn) map[string]struct{} {
	keys := make(map[string]struct{})
	for i := range record {
		for j := range record[i].Entries {
			for _, k := range carriedSteerIDs(&record[i].Entries[j]) {
				keys[k] = struct{}{}
			}
		}
	}
	return keys
}

// carriedSteerIDs is the steer row keys one record entry carries; nil for any other kind or an
// undecodable payload.
func carriedSteerIDs(e *marotte.Entry) []string {
	switch e.Kind {
	case marotte.EntryKindJobEnded, marotte.EntryKindCodeReviewNotice:
		return []string{e.ID}
	case marotte.EntryKindToolCall:
		if hookCard(e) {
			return []string{e.ID}
		}
	case marotte.EntryKindSteer:
		var steer marotte.EntrySteer
		if json.Unmarshal(e.Payload, &steer) != nil {
			return nil
		}
		return steer.Resends
	case marotte.EntryKindTurnOpen:
		if open, ok := turnOpenOf([]marotte.Entry{*e}); ok && open.Prompt != nil {
			return open.Prompt.Resends
		}
	default:
	}
	return nil
}

func carriedSteer(e *marotte.Entry, carried map[string]struct{}) bool {
	if e.Kind != marotte.EntryKindSteer && e.Kind != marotte.EntryKindJobEnded && e.Kind != marotte.EntryKindCodeReviewNotice &&
		!hookCard(e) {
		return false
	}
	_, ok := carried[e.ID]
	return ok
}

func hookCard(e *marotte.Entry) bool {
	if e.Kind != marotte.EntryKindToolCall {
		return false
	}
	var call marotte.EntryToolCall
	return json.Unmarshal(e.Payload, &call) == nil && call.Kind == marotte.ToolKindHook
}

// swapRequest is one merge swap's inputs, as a struct so the call site names every value.
type swapRequest struct {
	// Log is the chat's entry log; its atomic rewrite is the swap's one write.
	Log *chat.EntryLog
	// Header is the record beside the log: the gates read it and a moved watermark writes it.
	Header chat.EntryHeader
	// SessionID is the session the replay came from, turn pairing's rule-one scope.
	SessionID string
	// Record is the log's own account of the transcript, grouped by recordTurnsOf.
	Record []recordTurn
	// Snapshot is the newest turn_revert's entry id when the projection opened, or empty.
	Snapshot string
	// Projected is the replay's account, from EntryProjection.Turns.
	Projected []translate.ProjectedTurn
}

// swapMerged runs the merge's two gates and, on passing both, makes the merged transcript the
// log. Gate 1 is the log's own reconcile predicate (synthesized closer, empty-text steer,
// unbound session), a wake fact only the replay holds, or a job end fact the replay holds and the record lacks; opened
// by the replay's facts alone, it merges only those (mergeScoped). Gate 2 is the newest turn_revert's id, so a
// replay predating a rewind cannot hand reverted turns back. A failed gate changes nothing; a revert under it Warns.
func swapMerged(ctx context.Context, s *swapRequest) (bool, error) {
	header, err := s.Header.Read(ctx)
	if err != nil {
		return false, err
	}
	var facts *wakeFacts
	if !s.Log.NeedsReconcile() {
		_, projPartner := pairTurns(s.Record, s.Projected, s.SessionID)
		replayed := replayWakeFacts(s.Record, s.Projected, projPartner)
		if !replayed.any() && !replayFillsJobEnd(s.Record, s.Projected, s.SessionID) {
			slog.Debug("entry merge: projection discarded, the record holds no evidence of loss",
				"projected_turns", len(s.Projected))
			return false, nil
		}
		facts = &replayed
	}
	if newest, _ := s.Log.NewestRevert(); newest != s.Snapshot {
		slog.Warn("entry merge: projection discarded, a revert landed while the replay was in flight",
			"snapshot_revert", s.Snapshot, "newest_revert", newest)
		return false, nil
	}
	// Read off the predicate that decided gate 1, so the records clear exactly what it answered.
	turns, session := s.Log.ReconcileTargets()
	merged, changed := mergeScoped(s.Record, s.Projected, s.SessionID, facts)
	if !changed {
		// Nothing to add: the clearing records are the whole write, or every resume re-runs the merge.
		// Nothing is broadcast; no client's transcript moved.
		return false, clearReconcileSignals(ctx, s.Log, turns, session)
	}
	// Signals this merge could not settle ride the same atomic rewrite.
	insertReconciled(merged, header.ACPSessionID)
	var entries []marotte.Entry
	for i := range merged {
		entries = append(entries, merged[i].Entries...)
	}
	// Rewrite re-caches turn_count and last_turn_outcome and stamps nothing else.
	if err := s.Log.Rewrite(ctx, entries); err != nil {
		return false, err
	}
	if err := recordWatermark(ctx, s.Header, header.CompactionWatermark, entries); err != nil {
		return true, err
	}
	return true, nil
}

// wakeFacts is the replay's own evidence of loss, which no record signal raises, by projected turn index: an
// agent-initiated turn KAS ran with no marotte attached, or the check-in a live wake recorded as a job end.
type wakeFacts struct {
	// corrected is each paired wake turn whose record turn holds no turn_wake, or holds the job end it names a check-in.
	corrected map[int]bool
	// inserted is each unpaired wake turn with a KAS turn id or stable content id, none of which the record (reverted
	// turns included) holds; one sharing an id is a pairing miss, and inserting it would duplicate the turn. A minted
	// say id proves nothing: each load mints another.
	inserted map[int]bool
}

func (w wakeFacts) any() bool { return len(w.corrected) > 0 || len(w.inserted) > 0 }

// unproven is dropped plus, on a non-nil w, each of n projected turns w proves no fact of.
func (w *wakeFacts) unproven(dropped map[int]bool, projPartner map[int]int, n int) map[int]bool {
	if w == nil {
		return dropped
	}
	out := maps.Clone(dropped)
	for j := range n {
		if _, paired := projPartner[j]; paired && !w.corrected[j] || !paired && !w.inserted[j] {
			out[j] = true
		}
	}
	return out
}

// unplanned is skipped plus, on a non-nil w, each corrected turn, whose hook cards w proves nothing of.
func (w *wakeFacts) unplanned(skipped map[int]bool) map[int]bool {
	if w == nil {
		return skipped
	}
	out := maps.Clone(skipped)
	for j := range w.corrected {
		out[j] = true
	}
	return out
}

func replayWakeFacts(record []recordTurn, projected []translate.ProjectedTurn, projPartner map[int]int) wakeFacts {
	facts := wakeFacts{corrected: map[int]bool{}, inserted: map[int]bool{}}
	var held map[string]struct{}
	for j := range projected {
		if !holdsKind(projected[j].Entries, marotte.EntryKindTurnWake) {
			continue
		}
		if i, paired := projPartner[j]; paired {
			rec, recorded := turnWakeOf(record[i].Entries)
			replayed, main := turnWakeOf(projected[j].Entries)
			if main && (!recorded || rec.Reason == marotte.WakeReasonJobEnded && replayed.Reason == marotte.WakeReasonJobCheckIn) {
				facts.corrected[j] = true
			}
			continue
		}
		if held == nil {
			held = recordedIDs(record, func(*recordTurn) bool { return true })
		}
		if unrecordedTurn(&projected[j], held) {
			facts.inserted[j] = true
		}
	}
	return facts
}

// proven is a paired turn's rows the merge may write: all of them on a nil w, else its main-lane turn_wake alone, the
// one row a corrected wake proves.
func (w *wakeFacts) proven(proj *translate.ProjectedTurn) *translate.ProjectedTurn {
	if w == nil {
		return proj
	}
	i := slices.IndexFunc(proj.Entries, func(e marotte.Entry) bool {
		return e.Kind == marotte.EntryKindTurnWake && e.Lane == ""
	})
	return &translate.ProjectedTurn{Entries: proj.Entries[i : i+1], Tag: proj.Tag}
}

// recordedIDs is every id the record turns include admits hold that a replay can name: entry ids, say ids and KAS
// turn ids.
func recordedIDs(record []recordTurn, include func(*recordTurn) bool) map[string]struct{} {
	held := make(map[string]struct{})
	for i := range record {
		if !include(&record[i]) {
			continue
		}
		for k := range record[i].Entries {
			e := &record[i].Entries[k]
			held[e.ID] = struct{}{}
			held[marotte.SayIDOf(e.ID)] = struct{}{}
		}
		if open, ok := turnOpenOf(record[i].Entries); ok && open.KASTurnID != "" {
			held[open.KASTurnID] = struct{}{}
		}
	}
	return held
}

// turnWakeOf is a turn's main-lane turn_wake, the one mergeTurn pairs.
func turnWakeOf(entries []marotte.Entry) (marotte.EntryTurnWake, bool) {
	for i := range entries {
		if entries[i].Kind != marotte.EntryKindTurnWake || entries[i].Lane != "" {
			continue
		}
		var w marotte.EntryTurnWake
		return w, json.Unmarshal(entries[i].Payload, &w) == nil
	}
	return marotte.EntryTurnWake{}, false
}

// unrecordedTurn reports whether a projected turn carries a KAS id and the record holds none of its ids.
func unrecordedTurn(proj *translate.ProjectedTurn, held map[string]struct{}) bool {
	shares, evidence := heldContent(proj, held)
	return evidence && !shares
}

// ownedElsewhere is each unpaired projected turn the record already holds under another turn, never inserted: one
// sharing a stable id with a surviving record turn pairOnOwner could not pair is a duplicate, and one a reverted turn owns (by tag, KAS turn
// id, prompt id or a stable id) was rewound, which a replay taken after the rewind still holds.
func ownedElsewhere(record []recordTurn, projected []translate.ProjectedTurn, projPartner map[int]int, sid string) map[int]bool {
	surviving := recordedIDs(record, func(r *recordTurn) bool { return !r.Reverted })
	reverted := recordedIDs(record, func(r *recordTurn) bool { return r.Reverted })
	for i := range record {
		if record[i].Reverted {
			reverted[record[i].Entries[0].Turn] = struct{}{}
			reverted[boundPromptID(record[i].Entries, sid)] = struct{}{}
		}
	}
	delete(reverted, "")
	keys := projectedTurnKeys(projected)
	dropped := make(map[int]bool)
	for j := range projected {
		if _, paired := projPartner[j]; paired {
			continue
		}
		_, byTag := reverted[keys[j].tag]
		_, byPrompt := reverted[keys[j].prompt]
		inSurviving, _ := heldContent(&projected[j], surviving)
		inReverted, _ := heldContent(&projected[j], reverted)
		if byTag || byPrompt || inSurviving || inReverted {
			dropped[j] = true
		}
	}
	return dropped
}

// heldContent reports whether held names a projected turn's KAS turn id or one of its issued content ids, and whether
// the turn carries an id KAS issued at all.
func heldContent(proj *translate.ProjectedTurn, held map[string]struct{}) (shares, evidence bool) {
	if open, ok := turnOpenOf(proj.Entries); ok && open.KASTurnID != "" {
		if _, found := held[open.KASTurnID]; found {
			return true, true
		}
		evidence = true
	}
	for _, id := range issuedContentIDs(proj) {
		if _, found := held[id]; found {
			return true, true
		}
		evidence = true
	}
	return false, evidence
}

// issuedContentIDs is a projected turn's text, thinking and tool_call ids the projection did not mint, a say's by
// SayIDOf. Steering boxes and hook cards are skipped as in firstContentKey.
func issuedContentIDs(proj *translate.ProjectedTurn) []string {
	var ids []string
	for i := range proj.Entries {
		e := &proj.Entries[i]
		var id string
		switch e.Kind {
		case marotte.EntryKindText, marotte.EntryKindThinking:
			id = marotte.SayIDOf(e.ID)
		case marotte.EntryKindToolCall:
			if marotte.IsSteeringCallID(e.ID) || hookCard(e) {
				continue
			}
			id = e.ID
		default:
			continue
		}
		if !proj.Minted[id] {
			ids = append(ids, id)
		}
	}
	return ids
}

// A failure is returned: swallowing it recreates the loop.
func clearReconcileSignals(ctx context.Context, log *chat.EntryLog, turns []string, session string) error {
	for _, turn := range turns {
		if _, _, err := log.AppendReconciled(ctx, marotte.EntryReconciled{Turn: turn}); err != nil {
			return fmt.Errorf("entry merge: record that turn %s was reconciled: %w", turn, err)
		}
	}
	if session == "" {
		return nil
	}
	if _, _, err := log.AppendReconciled(ctx, marotte.EntryReconciled{Session: session}); err != nil {
		return fmt.Errorf("entry merge: record that session %s was adopted: %w", session, err)
	}
	return nil
}

// insertReconciled files the signal-stopping records into the merged turns, in the one Rewrite
// (an extra append could fail with the signal still armed). Clearers are computed over the
// MERGED entries, since the merge can settle a signal itself. Reverted turns are skipped.
func insertReconciled(turns []mergedTurn, session string) {
	if len(turns) == 0 {
		return
	}
	recorded, sessionKnown := mergedClearers(turns, session)
	for i := range turns {
		if turns[i].Reverted {
			continue
		}
		id := turns[i].Entries[0].Turn
		if _, done := recorded[id]; done {
			continue
		}
		if !holdsEvidenceOfLoss(turns[i].Entries) {
			continue
		}
		appendReconciled(&turns[i], marotte.EntryReconciled{Turn: id})
	}
	// The session form's envelope is the newest surviving turn; a change always leaves one, so a missing envelope is a no-op.
	if session != "" && !sessionKnown {
		if last, ok := lastSurviving(turns); ok {
			appendReconciled(last, marotte.EntryReconciled{Session: session})
		}
	}
}

func lastSurviving(turns []mergedTurn) (*mergedTurn, bool) {
	for i := len(turns) - 1; i >= 0; i-- {
		if !turns[i].Reverted {
			return &turns[i], true
		}
	}
	return nil, false
}

// mergedClearers reads the merged list's reconcile answers: turns a reconciled record names, and
// whether the header's session is adopted.
func mergedClearers(turns []mergedTurn, session string) (recorded map[string]struct{}, sessionKnown bool) {
	recorded = make(map[string]struct{})
	for i := range turns {
		for j := range turns[i].Entries {
			if clearerAdopts(&turns[i].Entries[j], session, recorded) {
				sessionKnown = true
			}
		}
	}
	return recorded, sessionKnown
}

// An undecodable payload answers nothing.
func clearerAdopts(e *marotte.Entry, session string, recorded map[string]struct{}) bool {
	switch e.Kind {
	case marotte.EntryKindReconciled:
		var rec marotte.EntryReconciled
		if json.Unmarshal(e.Payload, &rec) != nil {
			return false
		}
		if rec.Turn != "" {
			recorded[rec.Turn] = struct{}{}
		}
		return rec.Session != "" && rec.Session == session
	case marotte.EntryKindTurnBind:
		var bind marotte.EntryTurnBind
		if json.Unmarshal(e.Payload, &bind) != nil {
			return false
		}
		return bind.SessionID == session
	default:
	}
	return false
}

// holdsEvidenceOfLoss asks conditions (ii) and (iii) of one merged turn: an unterminated closer or one of a turn that lost
// a line, or a steer missing its words.
func holdsEvidenceOfLoss(entries []marotte.Entry) bool {
	for i := range entries {
		switch entries[i].Kind {
		case marotte.EntryKindTurnClose:
			var closer marotte.EntryTurnClose
			if json.Unmarshal(entries[i].Payload, &closer) == nil &&
				(closer.StopReasonRaw == string(marotte.StopReasonUnterminated) || closer.Lost > 0) {
				return true
			}
		case marotte.EntryKindSteer:
			var steer marotte.EntrySteer
			if json.Unmarshal(entries[i].Payload, &steer) == nil && steer.Text == "" {
				return true
			}
		default:
		}
	}
	return false
}

// The seq matters despite renumbering: groupByTurn sorts by seq.
func appendReconciled(turn *mergedTurn, rec marotte.EntryReconciled) {
	last := turn.Entries[len(turn.Entries)-1]
	e := marotte.Entry{
		ID:   chat.ReconciledEntryID(rec),
		Turn: last.Turn,
		Seq:  last.Seq + 1,
		Kind: marotte.EntryKindReconciled,
	}
	setPayload(&e, rec)
	turn.Entries = append(turn.Entries, e)
}

// recordWatermark moves the header's compaction watermark to the merged log's newest
// compaction (rule 3), never backwards.
func recordWatermark(ctx context.Context, h chat.EntryHeader, held string, entries []marotte.Entry) error {
	newest := ""
	for i := range entries {
		if entries[i].Kind == marotte.EntryKindCompaction {
			newest = entries[i].ID
		}
	}
	if newest == "" || newest == held {
		return nil
	}
	_, err := h.Update(ctx, func(c *marotte.Chat) bool {
		c.CompactionWatermark = newest
		return true
	})
	return err
}

type turnKeys struct {
	// tag pairs a record turn's id with the turn id its replayed turn_start echoed (ProjectedTurn.Tag). Unscoped: a
	// marotte turn id names one turn.
	tag string
	// kasTurn is turn_open.kas_turn_id on both sides, KAS's own id for the turn.
	kasTurn string
	// prompt is rule one's key: the in-scope turn_bind's kas_message_id on the record side, the
	// turn_open's prompt id on the projected side. Exact: KAS mints one id per prompt.
	prompt string
	// content is rule two's key: the first text, thinking or tool_call id. Unscoped: a KAS uuid
	// belongs to one session.
	content string
}

func pairTurns(record []recordTurn, projected []translate.ProjectedTurn, sid string) (recPartner, projPartner map[int]int) {
	recKeys := recordTurnKeys(record, sid)
	projKeys := projectedTurnKeys(projected)
	recPartner, projPartner = make(map[int]int), make(map[int]int)
	pairOnKey(recKeys, projKeys, recPartner, projPartner, func(k turnKeys) string { return k.tag })
	pairOnKey(recKeys, projKeys, recPartner, projPartner, func(k turnKeys) string { return k.kasTurn })
	pairOnKey(recKeys, projKeys, recPartner, projPartner, func(k turnKeys) string { return k.prompt })
	pairOnKey(recKeys, projKeys, recPartner, projPartner, func(k turnKeys) string { return k.content })
	pairOnOwner(record, projected, recPartner, projPartner)
	return recPartner, projPartner
}

// pairOnOwner pairs each turn still unpaired whose KAS-issued content ids the record holds under one surviving
// unpaired turn and no other: KAS's first content can be a say the record lost, which rule two misses. A turn naming
// a reverted, an already paired or a second record turn stays unpaired for ownedElsewhere.
func pairOnOwner(record []recordTurn, projected []translate.ProjectedTurn, recPartner, projPartner map[int]int) {
	owners := make(map[string][]int)
	for i := range record {
		for id := range recordedIDs(record[i:i+1], func(*recordTurn) bool { return true }) {
			owners[id] = append(owners[id], i)
		}
	}
	for j := range projected {
		if _, paired := projPartner[j]; paired {
			continue
		}
		owner, ok := soleOwner(&projected[j], owners)
		if !ok || record[owner].Reverted {
			continue
		}
		if _, taken := recPartner[owner]; !taken {
			recPartner[owner], projPartner[j] = j, owner
		}
	}
}

// soleOwner is the one record turn owners names for any of a projected turn's issued content ids, false when none or
// two do.
func soleOwner(proj *translate.ProjectedTurn, owners map[string][]int) (int, bool) {
	owner := -1
	for _, id := range issuedContentIDs(proj) {
		for _, i := range owners[id] {
			if owner >= 0 && owner != i {
				return 0, false
			}
			owner = i
		}
	}
	return owner, owner >= 0
}

func recordTurnKeys(record []recordTurn, sid string) []turnKeys {
	keys := make([]turnKeys, len(record))
	for i := range record {
		// A reverted turn gets zero keys, which excludes it from pairing.
		if record[i].Reverted {
			continue
		}
		open, _ := turnOpenOf(record[i].Entries)
		keys[i] = turnKeys{
			tag:     record[i].Entries[0].Turn,
			kasTurn: open.KASTurnID,
			prompt:  boundPromptID(record[i].Entries, sid),
			content: firstContentKey(record[i].Entries),
		}
	}
	return keys
}

// Rule one's is its turn_open prompt id.
func projectedTurnKeys(projected []translate.ProjectedTurn) []turnKeys {
	keys := make([]turnKeys, len(projected))
	for j := range projected {
		open, _ := turnOpenOf(projected[j].Entries)
		if open.Prompt != nil {
			keys[j].prompt = open.Prompt.ID
		}
		keys[j].tag = projected[j].Tag
		keys[j].kasTurn = open.KASTurnID
		keys[j].content = firstContentKey(projected[j].Entries)
	}
	return keys
}

// A duplicate projected key pairs only the first; ownedElsewhere decides whether the repeat is inserted.
func pairOnKey(recKeys, projKeys []turnKeys, recPartner, projPartner map[int]int, key func(turnKeys) string) {
	byKey := firstByKey(projKeys, key)
	for i := range recKeys {
		k := key(recKeys[i])
		if k == "" {
			continue
		}
		if _, taken := recPartner[i]; taken {
			continue
		}
		j, ok := byKey[k]
		if !ok {
			continue
		}
		if _, taken := projPartner[j]; taken {
			continue
		}
		recPartner[i], projPartner[j] = j, i
	}
}

// firstByKey indexes the FIRST projected turn per non-empty key, and drops a repeat.
func firstByKey(projKeys []turnKeys, key func(turnKeys) string) map[string]int {
	byKey := make(map[string]int, len(projKeys))
	for j := range projKeys {
		k := key(projKeys[j])
		if k == "" {
			continue
		}
		if _, dup := byKey[k]; dup {
			continue
		}
		byKey[k] = j
	}
	return byKey
}

// boundPromptID is the id a turn's turn_bind names, only when minted in the replayed session,
// so an empty turn and its retry pair correctly.
func boundPromptID(entries []marotte.Entry, sid string) string {
	for i := range entries {
		if entries[i].Kind != marotte.EntryKindTurnBind {
			continue
		}
		var bind marotte.EntryTurnBind
		if json.Unmarshal(entries[i].Payload, &bind) != nil {
			continue
		}
		if bind.SessionID != sid {
			continue
		}
		return bind.KASMessageID
	}
	return ""
}

// firstContentKey is rule two's key: the first content id with a say's `#k` suffix removed. A
// steering box is skipped: each side mints its id. So is a hook card: KAS replays a blocked
// attempt's UserPromptSubmit hook inside the next accepted turn, so its id names no one turn.
func firstContentKey(entries []marotte.Entry) string {
	for i := range entries {
		switch entries[i].Kind {
		case marotte.EntryKindText, marotte.EntryKindThinking:
			return marotte.SayIDOf(entries[i].ID)
		case marotte.EntryKindToolCall:
			if marotte.IsSteeringCallID(entries[i].ID) || hookCard(&entries[i]) {
				continue
			}
			return entries[i].ID
		default:
		}
	}
	return ""
}

// keptTurn is an unpaired record turn, emitted as a copy: renumber writes into its slice.
func keptTurn(rec *recordTurn) mergedTurn {
	return mergedTurn{Entries: slices.Clone(rec.Entries), Reverted: rec.Reverted}
}

// The projected turn is inserted with its generator-minted id, less the steers a record carrier
// holds. Rule 3's stamps apply to every entry; the synthesized closer lands when the replay had no
// turn_end. False when skipping those steers leaves a prompt-less bracket pair, which would render
// as a blank turn.
func insertedTurn(proj *translate.ProjectedTurn, carried map[string]struct{}) (mergedTurn, bool) {
	turn := proj.Entries[0].Turn
	entries := make([]marotte.Entry, 0, len(proj.Entries)+1)
	skipped, content := false, false
	for i := range proj.Entries {
		e := &proj.Entries[i]
		if carriedSteer(e, carried) {
			skipped = true
			continue
		}
		content = content || rendersContent(e)
		entries = append(entries, insertedEntry(e, turn))
	}
	if skipped && !content {
		return mergedTurn{}, false
	}
	if !holdsKind(entries, marotte.EntryKindTurnClose) {
		entries = append(entries, synthesizedCloser(turn))
	}
	return mergedTurn{Entries: entries}, true
}

// rendersContent reports whether an entry shows anything beyond a turn's brackets: a
// turn_open does when it carries the user's prompt.
func rendersContent(e *marotte.Entry) bool {
	switch e.Kind {
	case marotte.EntryKindTurnClose:
		return false
	case marotte.EntryKindTurnOpen:
		open, ok := turnOpenOf([]marotte.Entry{*e})
		return ok && open.Prompt != nil
	default:
		return true
	}
}

// A projected-only steer is stamped `dropped, restart`: marotte persists a steer at injection and
// names a carried one in its carrier's Resends, so an id the record lacks was never read as a
// steer. A workflow message is recorded at its send instead, so its absence proves nothing.
func insertedEntry(proj *marotte.Entry, turn string) marotte.Entry {
	out := *proj
	out.Turn = turn
	if out.Kind != marotte.EntryKindSteer {
		return out
	}
	var steer marotte.EntrySteer
	if json.Unmarshal(out.Payload, &steer) != nil {
		return out
	}
	if steer.Origin.WorkflowMessage() {
		return out
	}
	steer.State = marotte.SteerStateDropped
	steer.Reason = marotte.SteerReasonRestart
	setPayload(&out, steer)
	return out
}

// Its placeholder stop reason lets a later merge replace it.
func synthesizedCloser(turn string) marotte.Entry {
	e := marotte.Entry{
		ID:   turn + synthesizedCloserSuffix,
		Turn: turn,
		Kind: marotte.EntryKindTurnClose,
	}
	setPayload(&e, marotte.EntryTurnClose{
		Outcome:       marotte.TurnOutcomeInterrupted,
		StopReasonRaw: string(marotte.StopReasonUnterminated),
	})
	return e
}

func holdsKind(entries []marotte.Entry, kind marotte.EntryKind) bool {
	return slices.ContainsFunc(entries, func(e marotte.Entry) bool { return e.Kind == kind })
}

// A failure leaves the entry and logs.
func setPayload(e *marotte.Entry, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("entry merge: could not marshal a merged payload",
			"turn", e.Turn, "entry", e.ID, "kind", e.Kind, "error", err)
		return
	}
	e.Payload = raw
}

type recordEntryIndex struct {
	byID map[string]int
	// ran is every call the record saw reach a terminal: a tool_ran, or a create carrying the terminal id.
	ran map[string]bool
	// bySay holds every segment of a say in seq order: projected S pairs with every S and S#k,
	// and the record's segment boundaries are never merged.
	bySay    map[string][]int
	messages *workflowMessageIndex
	// notices is every model_routed and model_fallback in seq order, per kind and lane: neither side's
	// frame carries an id, so the n-th notice of a kind in a lane is the n-th on the other side.
	notices map[noticeKey][]int
	// steering is every steering box in seq order, paired by ordinal for the same reason.
	steering []int
	// turnOpen, turnClose and turnWake pair by kind: their ids are minted differently on each side.
	turnOpen  int
	turnClose int
	turnWake  int
}

type noticeKey struct {
	kind marotte.EntryKind
	lane string
}

// workflowMessageIndex is the record's workflow messages, whose KAS id never reached this process
// at the send: by their direction and words, and by the id a take-up named.
type workflowMessageIndex struct {
	byWords map[workflowMessageKey][]int
	// deliveredAs maps the id KAS persisted a message under to the record row's id.
	deliveredAs map[string]string
}

func indexRecordEntries(entries []marotte.Entry) recordEntryIndex {
	idx := recordEntryIndex{
		byID:      make(map[string]int, len(entries)),
		ran:       make(map[string]bool),
		bySay:     make(map[string][]int),
		notices:   make(map[noticeKey][]int, 2),
		messages:  &workflowMessageIndex{byWords: map[workflowMessageKey][]int{}, deliveredAs: map[string]string{}},
		turnOpen:  -1,
		turnClose: -1,
		turnWake:  -1,
	}
	for i := range entries {
		idx.add(&entries[i], i)
	}
	return idx
}

// First wins, keeping record order.
func (idx *recordEntryIndex) add(e *marotte.Entry, i int) {
	if _, dup := idx.byID[e.ID]; !dup {
		idx.byID[e.ID] = i
	}
	switch e.Kind {
	case marotte.EntryKindTurnOpen:
		if idx.turnOpen < 0 {
			idx.turnOpen = i
		}
	case marotte.EntryKindTurnClose:
		if idx.turnClose < 0 {
			idx.turnClose = i
		}
	case marotte.EntryKindTurnWake:
		if idx.turnWake < 0 && e.Lane == "" {
			idx.turnWake = i
		}
	case marotte.EntryKindModelRouted, marotte.EntryKindModelFallback:
		k := noticeKey{e.Kind, e.Lane}
		idx.notices[k] = append(idx.notices[k], i)
	case marotte.EntryKindToolCall:
		idx.addCall(e, i)
	case marotte.EntryKindToolRan:
		idx.ran[marotte.ToolCallIDOfRan(e.ID)] = true
	case marotte.EntryKindSteer, marotte.EntryKindSteerDelivered:
		idx.messages.add(e, i)
	case marotte.EntryKindText, marotte.EntryKindThinking:
		say := marotte.SayIDOf(e.ID)
		idx.bySay[say] = append(idx.bySay[say], i)
	default:
	}
}

// addCall indexes a steering box by ordinal and a create carrying a terminal id as its call's ran evidence.
func (idx *recordEntryIndex) addCall(e *marotte.Entry, i int) {
	if marotte.IsSteeringCallID(e.ID) {
		idx.steering = append(idx.steering, i)
	}
	var c struct {
		TerminalID string `json:"terminal_id"`
	}
	if json.Unmarshal(e.Payload, &c) == nil && c.TerminalID != "" {
		idx.ran[e.ID] = true
	}
}

// callRan reports the record saw the call result e settles reach a terminal.
func (idx *recordEntryIndex) callRan(e *marotte.Entry) bool {
	return e.Kind == marotte.EntryKindToolResult && idx.ran[marotte.ToolCallIDOfResult(e.ID)]
}

func (w *workflowMessageIndex) add(e *marotte.Entry, i int) {
	if e.Kind == marotte.EntryKindSteerDelivered {
		var d marotte.EntrySteerDelivered
		if json.Unmarshal(e.Payload, &d) == nil && d.KASID != "" {
			w.deliveredAs[d.KASID] = d.SteerID
		}
		return
	}
	if !strings.HasPrefix(e.ID, marotte.WorkflowMessageIDPrefix) {
		return
	}
	var steer marotte.EntrySteer
	if json.Unmarshal(e.Payload, &steer) == nil {
		key := workflowMessageKey{origin: steer.Origin, text: steer.Text}
		w.byWords[key] = append(w.byWords[key], i)
	}
}

// workflowMessageKey keeps a message's direction in the words match: a step's report and the main
// agent's message to it may share their text, and must never pair with each other.
type workflowMessageKey struct {
	origin marotte.SteerOrigin
	text   string
}

// steerTwins answers the record rows a projected steer may pair with, in preference order: its own
// id, the row a take-up named by KAS's id, else a workflow message's rows with the same origin and
// words that no take-up named.
func (idx *recordEntryIndex) steerTwins(e *marotte.Entry) []int {
	if i := indexOr(idx.byID, e.ID); i >= 0 {
		return []int{i}
	}
	if row, ok := idx.messages.deliveredAs[e.ID]; ok {
		return []int{indexOr(idx.byID, row)}
	}
	var steer marotte.EntrySteer
	if json.Unmarshal(e.Payload, &steer) != nil || !steer.Origin.WorkflowMessage() {
		return nil
	}
	named := make(map[int]bool, len(idx.messages.deliveredAs))
	for _, row := range idx.messages.deliveredAs {
		named[indexOr(idx.byID, row)] = true
	}
	var out []int
	for _, i := range idx.messages.byWords[workflowMessageKey{origin: steer.Origin, text: steer.Text}] {
		if !named[i] {
			out = append(out, i)
		}
	}
	return out
}

type entryPairing struct {
	// group is every record index this entry claims, in seq order; several only for a say.
	group []int
}

// An unpaired projected steer a record carrier holds is left out.
func mergeTurn(rec *recordTurn, proj *translate.ProjectedTurn, carried map[string]struct{}) (mergedTurn, bool) {
	turn := rec.Entries[0].Turn
	idx := indexRecordEntries(rec.Entries)
	pairing := pairEntries(rec.Entries, proj.Entries, &idx)

	unioned := make(map[int]int, len(rec.Entries))
	for j := range pairing {
		for _, i := range pairing[j].group {
			unioned[i] = j
		}
	}
	queued := queueUnpaired(rec.Entries, proj.Entries, &idx, pairing, unioned, carried)
	warnUnpairedCompactions(turn, rec.Entries, proj.Entries, unioned, pairing)

	changed, inserted := false, 0
	watched := watchedEnd(rec.Entries, idx.turnClose)
	out := make([]marotte.Entry, 0, len(rec.Entries)+len(proj.Entries)+1)
	for i := range rec.Entries {
		emitted := rec.Entries[i]
		if j, paired := unioned[i]; paired {
			emitted = unionEntry(&rec.Entries[i], &proj.Entries[j], sayExcess(rec.Entries, &idx, i, &proj.Entries[j]), watched, idx.callRan(&rec.Entries[i]))
			changed = changed || !sameEntry(&rec.Entries[i], &emitted)
		}
		out = append(out, emitted)
		for _, j := range queued[i] {
			out = append(out, insertedEntry(&proj.Entries[j], turn))
			changed = true
			inserted++
		}
	}
	foundAgain(out, inserted)
	if !holdsKind(out, marotte.EntryKindTurnClose) {
		out = append(out, synthesizedCloser(turn))
		changed = true
	}
	return mergedTurn{Entries: out, Reverted: rec.Reverted}, changed
}

// foundAgain takes n entries the replay gave back off those the turn's close says are lost.
func foundAgain(turn []marotte.Entry, n int) {
	for i := range turn {
		var closer marotte.EntryTurnClose
		if turn[i].Kind != marotte.EntryKindTurnClose || json.Unmarshal(turn[i].Payload, &closer) != nil || closer.Lost == 0 {
			continue
		}
		closer.Lost = max(0, closer.Lost-n)
		setPayload(&turn[i], closer)
	}
}

// queueUnpaired answers, per record slot, the unpaired projected entries emitted after it, in KAS order.
func queueUnpaired(rec, proj []marotte.Entry, idx *recordEntryIndex, pairing []entryPairing, unioned map[int]int,
	carried map[string]struct{},
) map[int][]int {
	queued := make(map[int][]int, len(proj))
	following := followingTwins(pairing)
	head := turnHead(rec, idx.turnOpen, unioned)
	after := head
	workEnd := inTurnWorkEnd(rec, idx.turnClose, unioned)
	var preceding []int // the record indexes of the twins KAS replayed so far, ascending
	closed := false
	for j := range proj {
		closed = closed || proj[j].Kind == marotte.EntryKindTurnClose
		if g := pairing[j].group; len(g) > 0 {
			// A say's position is its last segment, so a following entry lands after all of it.
			last := g[len(g)-1]
			at, _ := slices.BinarySearch(preceding, last)
			preceding = slices.Insert(preceding, at, last)
			// The latest twin, not the nearest: the record can hold two of KAS's entries in the other order. A twin
			// the record filed after its closer (a job end that outlived the turn) is outside the slots of what KAS
			// held inside it.
			if closed || idx.turnClose < 0 || last < idx.turnClose {
				after = max(after, last)
			}
			continue
		}
		if carriedSteer(&proj[j], carried) {
			continue
		}
		slot := boundedSlot(preceding, following[j], after, head)
		// The live close seals a moved job's result after the turn's work, its text included, whatever KAS's order.
		if movedJobResult(&proj[j]) {
			slot = max(after, workEnd)
		}
		queued[slot] = append(queued[slot], j)
	}
	return queued
}

// boundedSlot answers the slot of an unpaired entry: after the latest twin KAS replayed before it that the record holds
// ahead of every twin KAS replayed after it, so a twin the record sealed after the turn's text (a moved job's result)
// never pushes it past that text. A twin past every in-turn one (a job end that outlived the turn) gives after. The
// opening metadata the live path wrote after turn_open still comes first.
func boundedSlot(preceding []int, following, after, head int) int {
	if following < 0 {
		return after
	}
	at, _ := slices.BinarySearch(preceding, following)
	if at == 0 {
		return head
	}
	return max(min(preceding[at-1], after), head)
}

// followingTwins answers, per projected entry, the earliest record index among the later projected entries' twins, or
// -1 when none follows.
func followingTwins(pairing []entryPairing) []int {
	following := make([]int, len(pairing))
	next := -1
	for j := len(pairing) - 1; j >= 0; j-- {
		following[j] = next
		if g := pairing[j].group; len(g) > 0 && (next < 0 || g[0] < next) {
			next = g[0]
		}
	}
	return following
}

// movedJobResult reports whether e is a tool_result the close sealed while the call's job ran on. A result whose job
// had ended (Job.End set) was filed where its terminal update arrived, which can be before the turn's text.
func movedJobResult(e *marotte.Entry) bool {
	if e.Kind != marotte.EntryKindToolResult {
		return false
	}
	var r marotte.EntryToolResult
	return json.Unmarshal(e.Payload, &r) == nil && r.Job != nil && r.Job.End == nil
}

// inTurnWorkEnd answers the largest record index of a shared entry, moved-job results aside, ahead of the closer at
// closeAt (anywhere when closeAt < 0), or -1 when there is none.
func inTurnWorkEnd(rec []marotte.Entry, closeAt int, unioned map[int]int) int {
	end := -1
	for i := range unioned {
		if i > end && (closeAt < 0 || i < closeAt) && !movedJobResult(&rec[i]) {
			end = i
		}
	}
	return end
}

// turnHead is the slot for what KAS replayed ahead of every entry the record shares with it: after turn_open and
// the unshared opening metadata the live path writes as the turn opens, never past a row the turn's work wrote (a
// wake's settlement follows its wake).
func turnHead(entries []marotte.Entry, open int, unioned map[int]int) int {
	head := max(open, 0)
	for head+1 < len(entries) && openingMetadata(entries[head+1].Kind) {
		if _, shared := unioned[head+1]; shared {
			break
		}
		head++
	}
	return head
}

func openingMetadata(kind marotte.EntryKind) bool {
	switch kind {
	case marotte.EntryKindTurnBind, marotte.EntryKindTurnWake, marotte.EntryKindModelSwitched,
		marotte.EntryKindModeSwitched, marotte.EntryKindProfileSwitched:
		return true
	default:
	}
	return false
}

// watchedEnd reports whether the record's closer is the live process's own, not the store's
// placeholder for a turn no process saw end.
func watchedEnd(entries []marotte.Entry, at int) bool {
	if at < 0 {
		return false
	}
	var closer marotte.EntryTurnClose
	return json.Unmarshal(entries[at].Payload, &closer) == nil &&
		closer.StopReasonRaw != string(marotte.StopReasonUnterminated)
}

// pairEntries answers each projected entry's record twin, claiming each record entry once.
func pairEntries(rec, proj []marotte.Entry, idx *recordEntryIndex) []entryPairing {
	c := entryClaims{
		claimed: make(map[int]bool, len(rec)),
		pairing: make([]entryPairing, len(proj)),
	}
	notices := make(map[noticeKey]int, 2)
	steering := 0
	for j := range proj {
		e := &proj[j]
		switch e.Kind {
		case marotte.EntryKindModelRouted, marotte.EntryKindModelFallback:
			k := noticeKey{e.Kind, e.Lane}
			if n := notices[k]; n < len(idx.notices[k]) {
				c.claim(j, idx.notices[k][n])
			}
			notices[k]++
		case marotte.EntryKindTurnOpen:
			c.claim(j, idx.turnOpen)
		case marotte.EntryKindTurnClose:
			c.claim(j, idx.turnClose)
		case marotte.EntryKindTurnWake:
			c.claim(j, idx.turnWake)
		case marotte.EntryKindText, marotte.EntryKindThinking:
			c.claim(j, idx.bySay[marotte.SayIDOf(e.ID)]...)
		case marotte.EntryKindSteer:
			c.claimFirst(j, idx.steerTwins(e))
		case marotte.EntryKindToolCall:
			if !marotte.IsSteeringCallID(e.ID) {
				c.claim(j, indexOr(idx.byID, e.ID))
				continue
			}
			if steering < len(idx.steering) {
				c.claim(j, idx.steering[steering])
			}
			steering++
		default:
			c.claim(j, indexOr(idx.byID, e.ID))
		}
	}
	return c.pairing
}

type entryClaims struct {
	claimed map[int]bool
	pairing []entryPairing
}

// claimFirst pairs projected j with the first unclaimed of the candidates, in record order.
func (c *entryClaims) claimFirst(j int, candidates []int) {
	for _, i := range candidates {
		if !c.claimed[i] {
			c.claim(j, i)
			return
		}
	}
}

// claim pairs projected j with every index in group, or nothing if any is missing or taken:
// a partial group would duplicate a say's segments.
func (c *entryClaims) claim(j int, group ...int) {
	if len(group) == 0 {
		return
	}
	for _, i := range group {
		if i < 0 || c.claimed[i] {
			return
		}
	}
	for _, i := range group {
		c.claimed[i] = true
	}
	c.pairing[j].group = group
}

func indexOr(m map[string]int, key string) int {
	if i, ok := m[key]; ok {
		return i
	}
	return -1
}

// warnUnpairedCompactions warns when both sides hold an unpaired compaction: their summary
// bytes differ (the open auto-compaction corner), and the reader sees two rows.
func warnUnpairedCompactions(turn string, rec, proj []marotte.Entry, unioned map[int]int, pairing []entryPairing) {
	recID := ""
	for i := range rec {
		if _, paired := unioned[i]; paired || rec[i].Kind != marotte.EntryKindCompaction {
			continue
		}
		recID = rec[i].ID
		break
	}
	if recID == "" {
		return
	}
	for j := range proj {
		if proj[j].Kind != marotte.EntryKindCompaction || len(pairing[j].group) > 0 {
			continue
		}
		slog.Warn("entry merge: the record and the replay hold different summary bytes for one compaction",
			"turn", turn, "record_compaction", recID, "replayed_compaction", proj[j].ID)
		return
	}
}

// sayExcess is the tail a paired say's last segment gains when the projection is longer; ""
// otherwise. Segments are never merged.
func sayExcess(rec []marotte.Entry, idx *recordEntryIndex, at int, proj *marotte.Entry) string {
	if proj.Kind != marotte.EntryKindText && proj.Kind != marotte.EntryKindThinking {
		return ""
	}
	group := idx.bySay[marotte.SayIDOf(proj.ID)]
	if len(group) == 0 || group[len(group)-1] != at {
		return ""
	}
	var concat strings.Builder
	for _, i := range group {
		concat.WriteString(sayTextOf(&rec[i]))
	}
	whole := sayTextOf(proj)
	held := concat.String()
	if len(whole) <= len(held) {
		return ""
	}
	// Not a prefix: splicing by byte offset would graft unrelated text, so the record stands.
	if !strings.HasPrefix(whole, held) {
		slog.Debug("entry merge: a replayed say diverges from the record's segments, record kept",
			"turn", proj.Turn, "say", proj.ID, "record_bytes", len(held), "replayed_bytes", len(whole))
		return ""
	}
	return whole[len(held):]
}

// Both payloads share the field.
func sayTextOf(e *marotte.Entry) string {
	var say marotte.EntryText
	if json.Unmarshal(e.Payload, &say) != nil {
		return ""
	}
	return say.Text
}

// The record is the base, so new payload fields survive by default; a KAS-observed fact fills an
// empty record field, and a process-only fact stays the record's.
func unionEntry(rec, proj *marotte.Entry, excess string, watched, ran bool) marotte.Entry {
	out := *rec
	// The record's lane is the live observation and wins; a disagreement logs.
	if out.Lane == "" {
		out.Lane = proj.Lane
	} else if proj.Lane != "" && proj.Lane != out.Lane {
		slog.Warn("entry merge: the replay files an entry in another lane than the record",
			"turn", out.Turn, "entry", out.ID, "record_lane", out.Lane, "replayed_lane", proj.Lane)
	}
	out.Ts = cmp.Or(out.Ts, proj.Ts)
	switch out.Kind {
	case marotte.EntryKindText, marotte.EntryKindThinking:
		unionSay(&out, excess)
	case marotte.EntryKindToolResult:
		unionToolResult(&out, proj, watched, ran)
	case marotte.EntryKindSteer:
		unionSteer(&out, proj)
	case marotte.EntryKindCompaction:
		unionCompaction(&out, proj)
	case marotte.EntryKindTurnClose:
		unionTurnClose(&out, proj)
	case marotte.EntryKindTurnWake:
		unionTurnWake(&out, proj)
	default:
		// The projection adds nothing.
	}
	return out
}

// unionTurnWake takes the replay's check-in over a live job end: the live path names a check-in only when this
// process saw its row before the wake.
func unionTurnWake(out, proj *marotte.Entry) {
	var rec, replayed marotte.EntryTurnWake
	if json.Unmarshal(out.Payload, &rec) != nil || json.Unmarshal(proj.Payload, &replayed) != nil {
		return
	}
	if rec.Reason == marotte.WakeReasonJobEnded && replayed.Reason == marotte.WakeReasonJobCheckIn {
		rec.Reason = marotte.WakeReasonJobCheckIn
		setPayload(out, rec)
	}
}

func unionSay(out *marotte.Entry, excess string) {
	if excess == "" {
		return
	}
	text := sayTextOf(out) + excess
	if out.Kind == marotte.EntryKindThinking {
		setPayload(out, marotte.EntryThinking{Text: text})
		return
	}
	setPayload(out, marotte.EntryText{Text: text})
}

// unionToolResult folds the replay's result proj into the record's out; ran reports the record holds the call's
// tool_ran.
func unionToolResult(out, proj *marotte.Entry, watched, ran bool) {
	var r, p marotte.EntryToolResult
	if json.Unmarshal(out.Payload, &r) != nil || json.Unmarshal(proj.Payload, &p) != nil {
		return
	}
	// The record's `aborted` is the process seeing the call stopped or left unsettled. KAS's
	// `completed` replaces it; its `failed` (Canceled maps there too) only where no process
	// watched the turn end.
	// A projected provisional abort is the replay's own close, no engine result.
	if r.Status == marotte.ToolAborted && !p.Provisional && (p.Status == marotte.ToolCompleted || (!watched && p.Status.Terminal())) {
		marotte.SupersedeResult(&r, &p, ran)
	}
	// Filled only where the record states nothing.
	r.Output = cmp.Or(r.Output, p.Output)
	r.WorkflowID = cmp.Or(r.WorkflowID, p.WorkflowID)
	if len(r.Diffs) == 0 {
		r.Diffs = p.Diffs
	}
	if r.Checkpoint == nil {
		r.Checkpoint = p.Checkpoint
	}
	if r.Disclosed == nil {
		r.Disclosed = p.Disclosed
	}
	if r.Offload == nil {
		r.Offload = p.Offload
	}
	if r.CodeIndex == nil {
		r.CodeIndex = p.CodeIndex
	}
	if r.McpApp == nil {
		r.McpApp = p.McpApp
	}
	if r.Interaction == nil {
		r.Interaction = p.Interaction
	}
	// duration_ms, terminal_id and output_spans stay the record's: KAS stamps call and result
	// identically, and the others are live-only.
	setPayload(out, r)
}

// unionSteer fills a steer the record wrote from a cleared id alone. state, origin and reason
// stay the record's: only the live frame knows whether the model read it.
func unionSteer(out, proj *marotte.Entry) {
	var r, p marotte.EntrySteer
	if json.Unmarshal(out.Payload, &r) != nil || json.Unmarshal(proj.Payload, &p) != nil {
		return
	}
	// KAS persisted the text at send time; the clear this process saw carried none.
	r.Text = cmp.Or(r.Text, p.Text)
	r.Severity = cmp.Or(r.Severity, p.Severity)
	setPayload(out, r)
}

// Both ids paired on the same bytes.
func unionCompaction(out, proj *marotte.Entry) {
	var r, p marotte.EntryCompaction
	if json.Unmarshal(out.Payload, &r) != nil || json.Unmarshal(proj.Payload, &p) != nil {
		return
	}
	r.Summary = cmp.Or(r.Summary, p.Summary)
	setPayload(out, r)
}

// unionTurnClose replaces the store's placeholder closer with KAS's account and leaves a
// process-written closer alone. Conclusion fields travel as a unit, with the completion facts
// and refusal. model, changed_files and code_references stay the record's.
func unionTurnClose(out, proj *marotte.Entry) {
	var r, p marotte.EntryTurnClose
	if json.Unmarshal(out.Payload, &r) != nil || json.Unmarshal(proj.Payload, &p) != nil {
		return
	}
	if r.StopReasonRaw != string(marotte.StopReasonUnterminated) {
		return
	}
	r.Outcome = p.Outcome
	r.StopReasonRaw = p.StopReasonRaw
	r.FailureReason = p.FailureReason
	r.FailureKind = p.FailureKind
	r.Truncated = p.Truncated
	r.Credits = p.Credits
	r.ElapsedMs = p.ElapsedMs
	r.EngineErrorClass = p.EngineErrorClass
	r.EngineErrorSource = p.EngineErrorSource
	if r.Refusal == nil {
		r.Refusal = p.Refusal
	}
	// The placeholder saw no completion frames.
	r.RequestIDs, r.RequestIDsLeftOut = p.RequestIDs, p.RequestIDsLeftOut
	r.Recoveries = p.Recoveries
	r.Steering = p.Steering
	r.ContextBreakdown = p.ContextBreakdown
	r.FirstOutput = p.FirstOutput
	setPayload(out, r)
}

// seq excluded, payloads compared through the encoder.
func sameEntry(rec, out *marotte.Entry) bool {
	return rec.ID == out.ID && rec.Turn == out.Turn && rec.Lane == out.Lane &&
		rec.Kind == out.Kind && rec.Ts == out.Ts && sameRawJSON(rec.Payload, out.Payload)
}

// A hidden turn keeps its n but gets seq like every turn.
func renumber(turns []mergedTurn) bool {
	moved := false
	surviving := uint64(0)
	for i := range turns {
		entries := turns[i].Entries
		if !turns[i].Reverted {
			surviving++
		}
		for seq := range entries {
			if entries[seq].Seq != uint64(seq) {
				entries[seq].Seq = uint64(seq)
				moved = true
			}
			if !turns[i].Reverted && renumberOpen(&entries[seq], surviving) {
				moved = true
			}
		}
	}
	return moved
}

// Anything else is left alone.
func renumberOpen(e *marotte.Entry, n uint64) bool {
	if e.Kind != marotte.EntryKindTurnOpen {
		return false
	}
	var open marotte.EntryTurnOpen
	if json.Unmarshal(e.Payload, &open) != nil || open.N == n {
		return false
	}
	open.N = n
	setPayload(e, open)
	return true
}

// sameRawJSON compares two raw JSON values as the encoder writes them (json.Marshal compacts and
// escapes). A marshal error falls back to bytes, erring toward writing.
func sameRawJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	na, err := json.Marshal(a)
	if err != nil {
		return bytes.Equal(a, b)
	}
	nb, err := json.Marshal(b)
	if err != nil {
		return bytes.Equal(a, b)
	}
	return bytes.Equal(na, nb)
}
