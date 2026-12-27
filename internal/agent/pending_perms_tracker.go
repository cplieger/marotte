package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/wirenum"
)

// pendingPermsTracker tracks unresolved asks, replayed on every SSE connection, each under an ask id
// it mints: the wire's request_id. Never the ACP request id, which every engine generation mints from zero, so
// a successor's ask would replace an old generation's still on screen. Answers key on (origin, JSON-RPC id),
// withdrawals on KAS's askId. Deliberately no TTL: the ACP request stays open until answered, cancelled or
// its session ends.
type pendingPermsTracker struct {
	asks map[int64]*askEntry
	// versions holds the shared `pending` counter every change to what List answers bumps under mu (mintPending).
	versions *subject.Versions
	lastID   int64
	mu       sync.Mutex
}

type pendingAsk struct {
	origin acpResponder
	evt    marotte.ServerEvent
	// kasAskID is KAS's askId, "" for an ask KAS sends unstamped (an elicitation).
	kasAskID string
	acpID    int64
}

// askEntry is one ask: pending until a take claims it, then settled once by Complete. A terminal
// selector that finds it claimed records end, which outranks the reply's write.
type askEntry struct {
	ask     pendingAsk
	end     askEnd
	claimed bool
}

type askEnd uint8

const (
	endNone askEnd = iota
	// endCleared settles silently: the run finished.
	endCleared
	endEnded
	endMoot
)

type settledAsk struct {
	evt marotte.ServerEvent
	id  int64
}

// claimOutcome is how a claim settled: delivered, lost to its session's end, withdrawn by KAS,
// cleared silently, or failed on a session still running, which returns the ask to pending.
type claimOutcome int

const (
	claimDelivered claimOutcome = iota
	claimEnded
	claimMoot
	claimCleared
	claimReopened
)

func newPendingPermsTracker() *pendingPermsTracker {
	return &pendingPermsTracker{asks: make(map[int64]*askEntry)}
}

// add registers the ask KAS sent as acpID and named kasAskID on origin and returns evt carrying the
// minted ask id.
func (t *pendingPermsTracker) add(acpID int64, kasAskID string, evt marotte.ServerEvent, origin acpResponder) marotte.ServerEvent {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastID++
	evt = withAskID(evt, t.lastID)
	t.asks[t.lastID] = &askEntry{ask: pendingAsk{origin: origin, evt: evt, kasAskID: kasAskID, acpID: acpID}}
	mintPending(&t.versions)
	return evt
}

func withAskID(evt marotte.ServerEvent, id int64) marotte.ServerEvent {
	switch p := evt.Payload.(type) {
	case marotte.PermissionNeededPayload:
		p.RequestID = wirenum.Int64(id)
		evt.Payload = p
	case marotte.ElicitationNeededPayload:
		p.RequestID = wirenum.Int64(id)
		evt.Payload = p
	case marotte.UserInputNeededPayload:
		p.RequestID = wirenum.Int64(id)
		evt.Payload = p
	}
	return evt
}

func (t *pendingPermsTracker) pendingLocked(id int64) *askEntry {
	if e, ok := t.asks[id]; ok && !e.claimed {
		return e
	}
	return nil
}

// takeIfPresent claims one chat's ask of kind, false when someone else answered or the ask is of
// another kind: an answer shaped for one kind is no valid result for another. One lock spans lookup
// and claim, so two tabs or a human racing the unattended floor cannot both answer.
func (t *pendingPermsTracker) takeIfPresent(chatID marotte.ChatID, id int64, kind marotte.DecisionKind) (pendingAsk, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.pendingLocked(id)
	if e == nil || e.ask.evt.ChatID != chatID {
		return pendingAsk{}, false
	}
	if k, _ := marotte.DecisionKindForEvent(e.ask.evt.Type); k != kind {
		return pendingAsk{}, false
	}
	t.claimLocked(e)
	return e.ask, true
}

// takeOnOrigin claims the ask origin sent as acpID, the one identity KAS itself knows it by.
func (t *pendingPermsTracker) takeOnOrigin(origin acpResponder, acpID int64) (int64, pendingAsk, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, e := range t.asks {
		if !e.claimed && e.ask.origin == origin && e.ask.acpID == acpID {
			t.claimLocked(e)
			return id, e.ask, true
		}
	}
	return 0, pendingAsk{}, false
}

// takePermissionOption validates one advertised option and claims the request
// in the same critical section. An off-list answer leaves the request pending.
func (t *pendingPermsTracker) takePermissionOption(chatID marotte.ChatID, id int64, optionID string) (ask pendingAsk, pending, offered bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.pendingLocked(id)
	if e == nil || e.ask.evt.ChatID != chatID {
		return pendingAsk{}, false, false
	}
	payload, ok := e.ask.evt.Payload.(marotte.PermissionNeededPayload)
	if !ok || !slices.ContainsFunc(payload.Options, func(option marotte.PermissionOption) bool {
		return option.OptionID == optionID
	}) {
		return e.ask, true, false
	}
	t.claimLocked(e)
	return e.ask, true, true
}

func (t *pendingPermsTracker) claimLocked(e *askEntry) {
	e.claimed = true
	mintPending(&t.versions)
}

// complete settles claim id once its reply's write returned wErr. A recorded end wins over the
// write; a refusal because origin ended (marotte.ErrBridgeExited) is that end; any other failure
// left the session running and returns the ask to pending.
func (t *pendingPermsTracker) complete(id int64, wErr error) (pendingAsk, claimOutcome, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.asks[id]
	if !ok || !e.claimed {
		return pendingAsk{}, 0, false
	}
	outcome := claimDelivered
	switch {
	case e.end == endEnded, e.end == endNone && errors.Is(wErr, marotte.ErrBridgeExited):
		outcome = claimEnded
	case e.end == endMoot:
		outcome = claimMoot
	case e.end == endCleared:
		outcome = claimCleared
	case wErr != nil:
		e.claimed = false
		mintPending(&t.versions)
		return e.ask, claimReopened, true
	}
	delete(t.asks, id)
	return e.ask, outcome, true
}

// settleLocked is the one terminal transition: a pending ask leaves now (true, for the caller to
// announce or drop), a claimed one records end for Complete. A recorded end is never replaced.
func (t *pendingPermsTracker) settleLocked(id int64, e *askEntry, end askEnd) bool {
	if e.claimed {
		if e.end == endNone {
			e.end = end
		}
		return false
	}
	delete(t.asks, id)
	return true
}

// endOrigin retires every ask that arrived on origin, now ended: nothing can receive their
// answers. It answers the pending ones; a claimed one settles through Complete. A nil origin
// matches nothing.
func (t *pendingPermsTracker) endOrigin(origin acpResponder) []settledAsk {
	if origin == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var ended []settledAsk
	for id, e := range t.asks {
		if e.ask.origin == origin && t.settleLocked(id, e, endEnded) {
			ended = append(ended, settledAsk{evt: e.ask.evt, id: id})
		}
	}
	if len(ended) > 0 {
		mintPending(&t.versions)
	}
	return ended
}

// peekPayload returns one chat's unanswered ask without claiming it, false unless its payload is a P.
func peekPayload[P any](t *pendingPermsTracker, chatID marotte.ChatID, id int64) (P, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var zero P
	e := t.pendingLocked(id)
	if e == nil || e.ask.evt.ChatID != chatID {
		return zero, false
	}
	payload, ok := e.ask.evt.Payload.(P)
	return payload, ok
}

// takeForAsk retires the chat's ask KAS filed as askID, false when none is open or askID is empty.
// settled is false for a claimed ask, which Complete announces.
func (t *pendingPermsTracker) takeForAsk(chatID marotte.ChatID, askID string) (a settledAsk, settled, ok bool) {
	if askID == "" {
		return settledAsk{}, false, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, e := range t.asks {
		if e.end != endNone || e.ask.evt.ChatID != chatID || e.ask.kasAskID != askID {
			continue
		}
		settled = t.settleLocked(id, e, endMoot)
		if settled {
			mintPending(&t.versions)
		}
		return settledAsk{evt: e.ask.evt, id: id}, settled, true
	}
	return settledAsk{}, false, false
}

// inScope reports whether evt is one of chatID's asks in scope; ScopeChatSession leaves out a run's step asks and an
// app card's view asks, which the card's calls own.
func inScope(evt *marotte.ServerEvent, chatID marotte.ChatID, scope command.CancelScope) bool {
	if chatID == "" || evt.ChatID != chatID {
		return false
	}
	if scope == command.ScopeChatAndRuns {
		return true
	}
	p, elicit := evt.Payload.(marotte.ElicitationNeededPayload)
	return marotte.DecisionRunID(evt.Payload) == "" && (!elicit || !p.FromAppView)
}

type askRef struct {
	kind marotte.DecisionKind
	id   int64
}

// askRefs lists chatID's unclaimed asks in scope, every kind, in ask order.
func (t *pendingPermsTracker) askRefs(chatID marotte.ChatID, scope command.CancelScope) []askRef {
	t.mu.Lock()
	defer t.mu.Unlock()
	var refs []askRef
	for id, e := range t.asks {
		kind, known := marotte.DecisionKindForEvent(e.ask.evt.Type)
		if known && !e.claimed && inScope(&e.ask.evt, chatID, scope) {
			refs = append(refs, askRef{kind: kind, id: id})
		}
	}
	slices.SortFunc(refs, func(a, b askRef) int { return cmp.Compare(a.id, b.id) })
	return refs
}

// stepAskRefs lists the unclaimed asks the step execution of workflowID's node nodeID on session raised, filed under
// chatID, in ask order. Two executions can share a node id, so an ask naming no session is no execution's. A watch
// ask is raised on the launching session, so it is not the step's.
func (t *pendingPermsTracker) stepAskRefs(chatID marotte.ChatID, workflowID, nodeID, session string) []askRef {
	if workflowID == "" || nodeID == "" || session == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var refs []askRef
	for id, e := range t.asks {
		kind, known := marotte.DecisionKindForEvent(e.ask.evt.Type)
		if !known || e.claimed || e.ask.evt.ChatID != chatID || marotte.DecisionRunID(e.ask.evt.Payload) != workflowID ||
			marotte.DecisionNodeID(e.ask.evt.Payload) != nodeID || marotte.DecisionSessionID(e.ask.evt.Payload) != session {
			continue
		}
		if p, ok := e.ask.evt.Payload.(marotte.PermissionNeededPayload); ok && p.Watch != nil {
			continue
		}
		refs = append(refs, askRef{kind: kind, id: id})
	}
	slices.SortFunc(refs, func(a, b askRef) int { return cmp.Compare(a.id, b.id) })
	return refs
}

// appViewAskRefs lists chatID's unclaimed asks the view calls of the app card for tool call toolCallID raised on
// session, in ask order.
func (t *pendingPermsTracker) appViewAskRefs(chatID marotte.ChatID, session, toolCallID string) []askRef {
	t.mu.Lock()
	defer t.mu.Unlock()
	var refs []askRef
	for id, e := range t.asks {
		p, ok := e.ask.evt.Payload.(marotte.ElicitationNeededPayload)
		if ok && p.FromAppView && !e.claimed && e.ask.evt.ChatID == chatID && p.SessionID == session && p.ToolCallID == toolCallID {
			refs = append(refs, askRef{kind: marotte.DecisionKindElicitation, id: id})
		}
	}
	slices.SortFunc(refs, func(a, b askRef) int { return cmp.Compare(a.id, b.id) })
	return refs
}

// sessionAskRefs lists the unclaimed asks a sub-agent session raised, filed under chatID, in ask order.
func (t *pendingPermsTracker) sessionAskRefs(chatID marotte.ChatID, session string) []askRef {
	t.mu.Lock()
	defer t.mu.Unlock()
	var refs []askRef
	for id, e := range t.asks {
		kind, known := marotte.DecisionKindForEvent(e.ask.evt.Type)
		if known && !e.claimed && e.ask.evt.ChatID == chatID && marotte.DecisionRunID(e.ask.evt.Payload) == "" &&
			marotte.DecisionSessionID(e.ask.evt.Payload) == session {
			refs = append(refs, askRef{kind: kind, id: id})
		}
	}
	slices.SortFunc(refs, func(a, b askRef) int { return cmp.Compare(a.id, b.id) })
	return refs
}

// cancelAnswer is kind's answer for an ask nobody will answer: the result KAS reads as a refusal,
// and for a question the unanswered text, since KAS hands the model a dismissed question as a yes.
func cancelAnswer(kind marotte.DecisionKind) any {
	switch kind {
	case marotte.DecisionKindElicitation:
		return marotte.ElicitationResult{Action: marotte.ElicitationActionCancel}
	case marotte.DecisionKindUserInput:
		return marotte.UserInputUnanswered()
	case marotte.DecisionKindPermission:
	}
	return marotte.PermissionOutcomeCancelled()
}

// steerAnswer is the answer a person's steer gives an ask that was open when it was sent: a permission refused with
// steerRejectionReason (refusalOutcome), a form cancelled, a question skipped. False for a turn approval, whose
// reject restores every staged write; its kind, not its file list, says so, since an empty list is still one.
func steerAnswer(payload any) (any, bool) {
	switch p := payload.(type) {
	case marotte.PermissionNeededPayload:
		if p.TurnApproval || len(p.Files) > 0 {
			return nil, false
		}
		var rejectOnce string
		if i := slices.IndexFunc(p.Options, func(o marotte.PermissionOption) bool { return o.Kind == optionKindRejectOnce }); i >= 0 {
			rejectOnce = p.Options[i].OptionID
		}
		return refusalOutcome(rejectOnce, p.RejectionNote == marotte.RejectionNotePlanEdits, steerRejectionReason), true
	case marotte.ElicitationNeededPayload:
		return marotte.ElicitationResult{Action: marotte.ElicitationActionCancel}, true
	case marotte.UserInputNeededPayload:
		return marotte.UserInputSkipped(), true
	}
	return nil, false
}

// clearForRun drops every unresolved decision a run raised, wherever filed, so the connect replay
// stops offering a dead step's card, and returns the pending ones in ask order for their cancel answers; a
// claimed one is left to its own answer. The run comes off the payload; an empty id is refused.
func (t *pendingPermsTracker) clearForRun(workflowID string) []pendingAsk {
	if workflowID == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var ids []int64
	for id, e := range t.asks {
		if marotte.DecisionRunID(e.ask.evt.Payload) == workflowID {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var cleared []pendingAsk
	for _, id := range ids {
		if e := t.asks[id]; t.settleLocked(id, e, endCleared) {
			cleared = append(cleared, e.ask)
		}
	}
	if len(cleared) > 0 {
		mintPending(&t.versions)
	}
	return cleared
}

// idsForChat is the ask ids of chatID's unresolved asks, in ask order: the ids its cards carry.
func (t *pendingPermsTracker) idsForChat(chatID marotte.ChatID) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]int64, 0, len(t.asks))
	for id, e := range t.asks {
		if !e.claimed && e.ask.evt.ChatID == chatID {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return out
}

// list snapshots the unresolved decisions, optionally for one chat: exactly what TakeIfPresent
// still accepts. Order is the contract: ascending ask id, which is ask order.
func (t *pendingPermsTracker) list(chatFilter marotte.ChatID) []marotte.ServerEvent {
	t.mu.Lock()
	ids := make([]int64, 0, len(t.asks))
	for id, e := range t.asks {
		if e.claimed || chatFilter != "" && e.ask.evt.ChatID != "" && e.ask.evt.ChatID != chatFilter {
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	result := make([]marotte.ServerEvent, 0, len(ids))
	for _, id := range ids {
		result = append(result, t.asks[id].ask.evt)
	}
	t.mu.Unlock()
	return result
}

// HasPendingAsk reports an unclaimed ask of chatID in scope: the chat's turn waits on its answer.
func (b *bus) HasPendingAsk(chatID marotte.ChatID, scope command.CancelScope) bool {
	return len(b.pendingPerms.askRefs(chatID, scope)) > 0
}

// cancelAttempts bounds the answers one ask gets when its write fails on a session that stays live.
const cancelAttempts = 3

// CancelPendingAsks answers every pending ask of chatID in scope with its kind's cancel answer, in ask order, and
// settles each moot; the take decides each race with a card answer.
func (b *bus) CancelPendingAsks(ctx context.Context, chatID marotte.ChatID, scope command.CancelScope) error {
	// Every turn cancel and teardown passes here before its session/cancel.
	b.searches.cancelChat(chatID, scope)
	for _, ref := range b.pendingPerms.askRefs(chatID, scope) {
		if err := b.cancelAsk(ctx, chatID, ref); err != nil {
			return err
		}
	}
	return nil
}

// cancelAppViewAsks answers cancel, settled moot, each pending ask the view calls of chatID's app card for tool call
// toolCallID raised on session. The card's last call has ended, so nobody will answer them.
func (b *bus) cancelAppViewAsks(ctx context.Context, chatID marotte.ChatID, session, toolCallID string) {
	for _, ref := range b.pendingPerms.appViewAskRefs(chatID, session, toolCallID) {
		_ = b.cancelAsk(ctx, chatID, ref)
	}
}

func (b *bus) cancelAsk(ctx context.Context, chatID marotte.ChatID, ref askRef) error {
	err := b.answerAsk(ctx, chatID, ref, cancelAnswer(ref.kind), marotte.SettledByMoot)
	if errors.Is(err, command.ErrCancelNotDelivered) {
		slog.Error("cancel: a card's cancel answer could not be written",
			"chat_id", chatID, "request_id", ref.id, "kind", ref.kind, "error", err)
	}
	return err
}

// SupersedeAsks answers each of chatID's asks in refs, the ones open when a person's accepted steer was sent, with
// its steerAnswer, settled by the steer, in ask order. An ask a card answer claimed first keeps that answer, and a
// turn approval stays open. A write that keeps failing leaves the card for the person.
func (b *bus) SupersedeAsks(ctx context.Context, chatID marotte.ChatID, refs []askRef) {
	for _, ref := range refs {
		payload, open := peekPayload[any](b.pendingPerms, chatID, ref.id)
		if !open {
			continue
		}
		answer, ok := steerAnswer(payload)
		if !ok {
			continue
		}
		if err := b.answerAsk(ctx, chatID, ref, answer, marotte.SettledBySteer); err != nil {
			slog.Warn("steer: a card open when the message was sent could not be declined",
				"chat_id", chatID, "request_id", ref.id, "kind", ref.kind, "error", err)
		}
	}
}

// stepAskRefs is pendingPermsTracker.stepAskRefs.
func (b *bus) stepAskRefs(chatID marotte.ChatID, workflowID, nodeID, session string) []askRef {
	return b.pendingPerms.stepAskRefs(chatID, workflowID, nodeID, session)
}

// answerAsk claims ref and writes answer for it, settled by settledBy, retrying a write that fails on a session that
// stays live up to cancelAttempts times (then command.ErrCancelNotDelivered). An ask already claimed or settled keeps
// that answer.
func (b *bus) answerAsk(ctx context.Context, chatID marotte.ChatID, ref askRef, answer any, settledBy marotte.SettledBy) error {
	var wErr error
	for range cancelAttempts {
		ask, ok := b.pendingPerms.takeIfPresent(chatID, ref.id, ref.kind)
		if !ok {
			return nil
		}
		r := &askReply{bus: b, ask: ask, id: ref.id, settledBy: settledBy}
		outcome, err := r.respondClaimed(ctx, answer)
		switch outcome {
		case claimEnded:
			return fmt.Errorf("%w: the session ended while its card was answered", marotte.ErrBridgeExited)
		case claimReopened:
			wErr = err
		default:
			return nil
		}
	}
	return fmt.Errorf("%w: %w", command.ErrCancelNotDelivered, wErr)
}

// PendingPermsAdd files an unanswered decision with the bridge its answer goes back on, for the connect replay. It
// answers an ask of a chat whose turn a stop is ending with its kind's cancel instead, and reports false: KAS sent
// it before reading the session/cancel, and the Stop's own answers have gone (kiro-cli's TUI does the same).
func (b *bus) PendingPermsAdd(ctx context.Context, acpID int64, kasAskID string, evt marotte.ServerEvent, origin translate.AskOrigin) (marotte.ServerEvent, bool) {
	evt = b.pendingPerms.add(acpID, kasAskID, evt, origin)
	// Before the stop check, whose cancel settles the ask.
	if run := marotte.DecisionRunID(evt.Payload); run != "" && b.runAsk != nil {
		b.runAsk.askOpened(run, marotte.DecisionNodeID(evt.Payload), marotte.DecisionRequestID(evt.Payload))
	}
	// Filed before the stop check, so a racing Stop either answers it among its own asks or is seen here.
	if !inScope(&evt, evt.ChatID, command.ScopeChatSession) || !b.ownStopped(evt.ChatID) {
		return evt, true
	}
	kind, _ := marotte.DecisionKindForEvent(evt.Type)
	err := b.cancelAsk(ctx, evt.ChatID, askRef{kind: kind, id: marotte.DecisionRequestID(evt.Payload)})
	if errors.Is(err, command.ErrCancelNotDelivered) {
		// Reopened: the card stays, for the person to answer.
		return evt, true
	}
	return evt, false
}

// ClearPendingPermsForRun drops a run's unresolved decisions at its terminal transition with no announcement, and
// answers each pending one its kind's cancel: KAS withdraws none of them, and JSON-RPC 2.0 owes each a response.
func (b *bus) ClearPendingPermsForRun(ctx context.Context, workflowID string) {
	b.searches.cancelRun(workflowID)
	for _, ask := range b.pendingPerms.clearForRun(workflowID) {
		if ask.origin == nil {
			continue
		}
		kind, _ := marotte.DecisionKindForEvent(ask.evt.Type)
		if err := ask.origin.Respond(ctx, ask.acpID, cancelAnswer(kind), nil); err != nil && !errors.Is(err, marotte.ErrBridgeExited) {
			slog.Warn("run end: a card's cancel answer could not be written",
				"workflow_id", workflowID, "kind", kind, "error", err)
		}
	}
}

// TakePendingPerm claims an unanswered decision for exactly one surface, false when beaten. Take
// first, then answer kiro-cli through the reply: a loser must send nothing, and the reply's write
// decides the decision_settled the other surfaces get.
func (b *bus) TakePendingPerm(chatID marotte.ChatID, askID int64, kind marotte.DecisionKind, settledBy marotte.SettledBy) (command.AskReply, bool) {
	ask, ok := b.pendingPerms.takeIfPresent(chatID, askID, kind)
	if !ok {
		return nil, false
	}
	return &askReply{bus: b, ask: ask, id: askID, settledBy: settledBy}, true
}

// TakePendingPermOn claims the ask origin sent as acpID, for an answer marotte makes itself.
func (b *bus) TakePendingPermOn(origin acpResponder, acpID int64, settledBy marotte.SettledBy) (command.AskReply, bool) {
	id, ask, ok := b.pendingPerms.takeOnOrigin(origin, acpID)
	if !ok {
		return nil, false
	}
	return &askReply{bus: b, ask: ask, id: id, settledBy: settledBy}, true
}

// PendingPermission reads an unanswered permission ask without claiming it.
func (b *bus) PendingPermission(chatID marotte.ChatID, requestID int64) (marotte.PermissionNeededPayload, bool) {
	return peekPayload[marotte.PermissionNeededPayload](b.pendingPerms, chatID, requestID)
}

// PendingElicitation reads an unanswered elicitation ask without claiming it.
func (b *bus) PendingElicitation(chatID marotte.ChatID, requestID int64) (marotte.ElicitationNeededPayload, bool) {
	return peekPayload[marotte.ElicitationNeededPayload](b.pendingPerms, chatID, requestID)
}

// TakePendingPermissionOption validates and claims a permission response.
func (b *bus) TakePendingPermissionOption(chatID marotte.ChatID, askID int64, optionID string, settledBy marotte.SettledBy) (reply command.AskReply, pending, offered bool) {
	ask, pending, offered := b.pendingPerms.takePermissionOption(chatID, askID, optionID)
	if !offered {
		return nil, pending, false
	}
	return &askReply{bus: b, ask: ask, id: askID, settledBy: settledBy}, true, true
}

// endSessionOf ends what an ended session carried: its running searches and its unanswered asks.
func (b *bus) endSessionOf(origin acpResponder) {
	b.searches.cancelOrigin(origin)
	b.endAsksOf(origin)
}

// endAsksOf retires every ask that arrived on origin once that session ended, announcing each as
// ended so a card on screen says why it went.
func (b *bus) endAsksOf(origin acpResponder) {
	for _, a := range b.pendingPerms.endOrigin(origin) {
		b.announceDecisionSettled(a.evt, a.id, marotte.SettledByEnded)
	}
}

type askReply struct {
	bus       *bus
	settledBy marotte.SettledBy
	ask       pendingAsk
	id        int64
}

func (r *askReply) Respond(ctx context.Context, result any) (command.AnswerOutcome, error) {
	switch outcome, err := r.respondClaimed(ctx, result); outcome {
	case claimDelivered:
		return command.AnswerDelivered, nil
	case claimReopened:
		return command.AnswerReopened, err
	case claimEnded, claimMoot, claimCleared:
	}
	return command.AnswerWithdrawn, nil
}

// respondClaimed writes the answer and settles the claim, announcing how it settled; a cancel reads the outcome
// itself because it treats an end apart from a withdrawal.
func (r *askReply) respondClaimed(ctx context.Context, result any) (claimOutcome, error) {
	var wErr error
	if r.ask.origin != nil {
		wErr = r.ask.origin.Respond(ctx, r.ask.acpID, result, nil)
	}
	ask, outcome, ok := r.bus.pendingPerms.complete(r.id, wErr)
	if !ok {
		// Only Complete removes a claimed ask, so this is a second Respond on one reply.
		slog.Error("decision answer settled twice", "request_id", r.id, "error", wErr)
		return claimCleared, nil
	}
	switch outcome {
	case claimDelivered:
		r.bus.announceDecisionSettled(ask.evt, r.id, r.settledBy)
	case claimEnded:
		slog.Debug("answer dropped: the session it arrived on has ended",
			"chat_id", ask.evt.ChatID, "type", ask.evt.Type, "error", wErr)
		r.bus.announceDecisionSettled(ask.evt, r.id, marotte.SettledByEnded)
	case claimMoot:
		r.bus.announceDecisionSettled(ask.evt, r.id, marotte.SettledByMoot)
	case claimCleared:
	case claimReopened:
		// A surface that connected during the write was snapshotted without the claimed ask.
		r.bus.emit(ask.evt)
		return claimReopened, wErr
	}
	return outcome, nil
}

// PendingPermsWithdraw retires the ask KAS withdrew as askID and announces it moot.
func (b *bus) PendingPermsWithdraw(chatID marotte.ChatID, askID string) bool {
	a, settled, ok := b.pendingPerms.takeForAsk(chatID, askID)
	if settled {
		b.announceDecisionSettled(a.evt, a.id, marotte.SettledByMoot)
	}
	return ok
}

func (b *bus) announceDecisionSettled(evt marotte.ServerEvent, askID int64, settledBy marotte.SettledBy) {
	kind, known := marotte.DecisionKindForEvent(evt.Type)
	if !known {
		// Only the three *_needed events are tracked, so this is misuse; the claim stands.
		slog.Error("sse: tracked decision has no kind, cannot announce it",
			"type", evt.Type, "request_id", askID)
		return
	}
	b.emit(marotte.NewEvent(marotte.EventDecisionSettled, evt.ChatID, marotte.DecisionSettledPayload{
		RequestID: wirenum.Int64(askID),
		Kind:      kind,
		SettledBy: settledBy,
	}))
	run := marotte.DecisionRunID(evt.Payload)
	b.settleNotice(notice.AskSubject(evt.ChatID, run), notice.AskKey(askID))
	if run != "" && b.runAsk != nil {
		b.runAsk.askSettled(run, marotte.DecisionNodeID(evt.Payload), askID)
	}
	if inScope(&evt, evt.ChatID, command.ScopeChatSession) {
		b.askSettled(evt.ChatID)
	}
}
