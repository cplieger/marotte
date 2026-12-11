package agent

import (
	"encoding/json"
	"slices"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// hookCarrierSuffix derives a carrier's turn id from its first card, so a second merge of the same replay is a no-op.
const hookCarrierSuffix = ":hooks"

// hookPlan is where planReplayedHooks files the lost cards it moves: into a record turn, in a carrier ahead of or
// after a projected turn, or in a carrier after a record turn. moved names each, so its projected turn skips it;
// runs is each record owner's replayed card ids in KAS order, held ones included.
type hookPlan struct {
	into        map[int][]marotte.Entry
	before      map[int][]marotte.Entry
	after       map[int][]marotte.Entry
	afterRecord map[int][]marotte.Entry
	moved       map[string]struct{}
	runs        map[int][]string
}

// hookWindow is planReplayedHooks' input: the pairing and each unpaired projected turn's anchor (mergeScoped).
type hookWindow struct {
	recPartner, projPartner map[int]int
	recorded                map[string]int
	claimed, dropped        map[int]bool
	record                  []recordTurn
	projected               []translate.ProjectedTurn
	anchors                 []int
}

// selfOwner stands for an unpaired projected turn as an owner: its cards stay in it.
const selfOwner = -2

// planReplayedHooks files each window's lost hook cards. KAS replays a blocked attempt's UserPromptSubmit run (it has
// no KAS turn) ahead of the next accepted prompt, or after the last turn. The recorded blocked attempts there, plus the
// accepted turn for a pre-prompt run, own the cards when they form one run per owner, a repeated hook ID starting the
// next, that agrees with every card the record holds. The accepted turn owns only a run with no failed card, which
// every attempt's run holds, so it may own a window alone; a lone attempt never does, as a lost attempt blocked by
// another hook reads as the same run. Any other lost card goes into its own closed carrier, never under a neighbouring
// turn.
func planReplayedHooks(w *hookWindow) hookPlan {
	plan := hookPlan{
		into: map[int][]marotte.Entry{}, before: map[int][]marotte.Entry{}, after: map[int][]marotte.Entry{},
		afterRecord: map[int][]marotte.Entry{}, moved: map[string]struct{}{}, runs: map[int][]string{},
	}
	w.claimed = map[int]bool{}
	for j := range w.projected {
		if w.dropped[j] {
			continue
		}
		p := &w.projected[j]
		self, beforeEnd, afterStart := selfOwner, w.anchors[j], w.anchors[j]+1
		if rec, paired := w.projPartner[j]; paired {
			self, beforeEnd, afterStart = rec, rec-1, rec+1
		}
		if len(p.HooksBefore) > 0 {
			owners := append(w.blockedRun(beforeEnd, -1), self)
			cards := w.place(p, p.HooksBefore, owners, self, &plan)
			plan.before[j] = append(plan.before[j], cards...)
		}
		if len(p.HooksAfter) == 0 {
			continue
		}
		owners := w.blockedRun(afterStart, 1)
		cards := w.place(p, p.HooksAfter, owners, self, &plan)
		switch {
		case len(owners) > 0:
			last := owners[len(owners)-1]
			plan.afterRecord[last] = append(plan.afterRecord[last], cards...)
		case self == selfOwner:
			plan.after[j] = append(plan.after[j], cards...)
		default:
			plan.afterRecord[self] = append(plan.afterRecord[self], cards...)
		}
	}
	return plan
}

// blockedRun is the unclaimed, unpaired blocked attempts adjacent to from, walking by step, oldest first; it claims them.
func (w *hookWindow) blockedRun(from, step int) []int {
	var run []int
	for i := from; i >= 0 && i < len(w.record); i += step {
		if w.claimed[i] || w.record[i].Reverted || !blockedAttempt(w.record[i].Entries) {
			break
		}
		if _, paired := w.recPartner[i]; paired {
			break
		}
		run = append(run, i)
	}
	for _, i := range run {
		w.claimed[i] = true
	}
	if step < 0 {
		slices.Reverse(run)
	}
	return run
}

// place files p's lost cards among owners and answers those no split can own, which the caller puts in a carrier.
func (w *hookWindow) place(p *translate.ProjectedTurn, hooks []translate.ReplayedHook, owners []int, self int, plan *hookPlan) []marotte.Entry {
	runs, ownable := w.ownership(p, hooks, owners, self)
	if ownable != nil {
		plan.noteRuns(hooks, runs, owners, ownable, self)
	}
	var unowned []marotte.Entry
	for k := range hooks {
		if _, held := w.recorded[hooks[k].CardID]; held {
			continue
		}
		owner := -1
		if len(ownable) > 0 && ownable[runs[k]] {
			owner = owners[runs[k]]
		}
		if owner == self {
			continue
		}
		card, found := cardIn(p.Entries, hooks[k].CardID)
		if !found {
			continue
		}
		plan.moved[card.ID] = struct{}{}
		if owner < 0 {
			unowned = append(unowned, card)
			continue
		}
		plan.into[owner] = append(plan.into[owner], card)
	}
	return unowned
}

// ownership answers each card's run and, per run, whether its owner can take it; ownable is nil when the window
// proves no owner, as for a lone owner other than the turn itself (planReplayedHooks).
func (w *hookWindow) ownership(p *translate.ProjectedTurn, hooks []translate.ReplayedHook, owners []int, self int) (runs []int, ownable []bool) {
	runs, ok := hookRuns(hooks, len(owners))
	if !ok || (len(owners) == 1 && owners[0] != self) || !w.agrees(hooks, runs, owners) {
		return nil, nil
	}
	return runs, acceptedRunClean(p, hooks, runs, owners, self)
}

// agrees reports whether every card the record holds outside a reverted turn sits in the owner its run names.
func (w *hookWindow) agrees(hooks []translate.ReplayedHook, runs, owners []int) bool {
	for k := range hooks {
		if at, held := w.recorded[hooks[k].CardID]; held && !w.record[at].Reverted && owners[runs[k]] != at {
			return false
		}
	}
	return true
}

// acceptedRunClean reports, per run, whether its owner can have run it. The pinned kiro-cli sends a failed hook status
// only for a UserPromptSubmit hook that blocked its prompt, since its in-process path reports every other hook as
// succeeded (kirodotdev/Kiro#11369), so a failed card is not the accepted turn's while #11369 stands.
func acceptedRunClean(p *translate.ProjectedTurn, hooks []translate.ReplayedHook, runs, owners []int, self int) []bool {
	clean := make([]bool, len(owners))
	for r := range owners {
		clean[r] = true
	}
	for k := range hooks {
		if owners[runs[k]] == self && failedCard(p.Entries, hooks[k].CardID) {
			clean[runs[k]] = false
		}
	}
	return clean
}

func (plan *hookPlan) noteRuns(hooks []translate.ReplayedHook, runs, owners []int, ownable []bool, self int) {
	for k := range hooks {
		if owner := owners[runs[k]]; ownable[runs[k]] && owner != self {
			plan.runs[owner] = append(plan.runs[owner], hooks[k].CardID)
		}
	}
}

// hookRuns answers each card's run when hooks form exactly n runs of one identical hook-ID sequence, a run ending
// where a hook ID repeats.
func hookRuns(hooks []translate.ReplayedHook, n int) ([]int, bool) {
	size := len(hooks)
	for k := 1; k < len(hooks); k++ {
		if slices.ContainsFunc(hooks[:k], func(h translate.ReplayedHook) bool { return h.HookID == hooks[k].HookID }) {
			size = k
			break
		}
	}
	if n < 1 || size == 0 || len(hooks) != n*size {
		return nil, false
	}
	runs := make([]int, len(hooks))
	for k := range hooks {
		if hooks[k].HookID == "" || hooks[k].HookID != hooks[k%size].HookID {
			return nil, false
		}
		runs[k] = k / size
	}
	return runs, true
}

// blockedAttempt is a record turn a UserPromptSubmit hook refused: KAS opened no turn for it.
func blockedAttempt(entries []marotte.Entry) bool {
	return slices.ContainsFunc(entries, func(e marotte.Entry) bool {
		if e.Kind != marotte.EntryKindTurnClose {
			return false
		}
		var closer marotte.EntryTurnClose
		return json.Unmarshal(e.Payload, &closer) == nil && closer.FailureKind == marotte.FailureKindPromptBlocked
	})
}

// recordedHookTurns maps each hook card the record holds to its turn. A reverted owner is kept: its card stays out of
// every surviving turn.
func recordedHookTurns(record []recordTurn) map[string]int {
	at := make(map[string]int)
	for i := range record {
		for j := range record[i].Entries {
			if hookCard(&record[i].Entries[j]) {
				at[record[i].Entries[j].ID] = i
			}
		}
	}
	return at
}

// hookAnchor is the newest surviving record turn holding one of hooks' cards, or -1. A reverted owner is skipped: a
// turn placed after it lands inside its revert window, which the rewrite reapplies and hides.
func hookAnchor(hooks []translate.ReplayedHook, recorded map[string]int, record []recordTurn) int {
	anchor := -1
	for _, h := range hooks {
		if at, held := recorded[h.CardID]; held && !record[at].Reverted {
			anchor = max(anchor, at)
		}
	}
	return anchor
}

func failedCard(entries []marotte.Entry, id string) bool {
	card, found := cardIn(entries, id)
	var call marotte.EntryToolCall
	return found && json.Unmarshal(card.Payload, &call) == nil && call.Status == marotte.ToolFailed
}

func cardIn(entries []marotte.Entry, id string) (marotte.Entry, bool) {
	for i := range entries {
		if entries[i].ID == id && hookCard(&entries[i]) {
			return entries[i], true
		}
	}
	return marotte.Entry{}, false
}

// fileHooks puts each card in turn ahead of the first surviving card that follows it in run (KAS order), else
// ahead of its turn_close, where the live path files an attempt's hook card, and reports whether it filed any.
func fileHooks(turn *mergedTurn, cards []marotte.Entry, run []string) bool {
	if len(cards) == 0 {
		return false
	}
	id := turn.Entries[0].Turn
	for i := range cards {
		at := hookSlot(turn.Entries, cards[i].ID, run)
		turn.Entries = slices.Insert(turn.Entries, at, insertedEntry(&cards[i], id))
	}
	return true
}

// hookSlot never answers past the closer: a surviving card filed after it is outside the attempt KAS ran the run in.
func hookSlot(entries []marotte.Entry, card string, run []string) int {
	closer := slices.IndexFunc(entries, func(e marotte.Entry) bool { return e.Kind == marotte.EntryKindTurnClose })
	if closer < 0 {
		closer = len(entries)
	}
	if k := slices.Index(run, card); k >= 0 {
		for _, next := range run[k+1:] {
			if at := slices.IndexFunc(entries[:closer], func(e marotte.Entry) bool { return e.ID == next && hookCard(&e) }); at >= 0 {
				return at
			}
		}
	}
	return closer
}

// hookCarrier is a closed event turn holding cards, shaped as the log's own carrier (chat.EntryLog mintCarrierLocked).
func hookCarrier(cards []marotte.Entry) mergedTurn {
	turn := cards[0].ID + hookCarrierSuffix
	open := marotte.Entry{ID: turn, Turn: turn, Kind: marotte.EntryKindTurnOpen}
	setPayload(&open, marotte.EntryTurnOpen{Source: marotte.TurnOpenNameEvent})
	entries := []marotte.Entry{open}
	for i := range cards {
		entries = append(entries, insertedEntry(&cards[i], turn))
	}
	closer := marotte.Entry{ID: turn + synthesizedCloserSuffix, Turn: turn, Kind: marotte.EntryKindTurnClose}
	setPayload(&closer, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, Carrier: true})
	return mergedTurn{Entries: append(entries, closer)}
}
