package command

// A merge_tangent op's state is a marotte.TangentMerge on the tangent's chat record: admission
// writes it running before the summary turn opens, and it settles only once KAS holds the findings
// (a queued row, or the parent prompt's turn_bind) or the merge failed, so a restart forgets nothing.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
)

// The answers beyond the record's own states.
const (
	// mergeAdmitting: this process is admitting the op and has written no record yet.
	mergeAdmitting = "admitting"
	// mergeAbsent: no record, or a terminal one past mergeTerminalTTL.
	mergeAbsent = "absent"
)

// How long a terminal record answers: past the client's longest wait for a reply plus an SSE
// reconnect.
const mergeTerminalTTL = 10 * time.Minute

const mergeInterrupted = "The merge stopped before its findings reached the chat this tangent came from, so nothing was merged."

const mergeParentGone = "The chat this tangent came from no longer exists, so nothing was merged."

// mergeParentClosed is deliveryFailure's reason for an outside caller's merge into a parent the user closed.
const mergeParentClosed = "That chat was closed by the user."

type mergeKey struct {
	tangent marotte.ChatID
	op      string
}

type mergeStatus struct {
	State        string         `json:"state"`
	ParentChatID marotte.ChatID `json:"parent_chat_id,omitempty"`
	Message      string         `json:"message,omitempty"`
}

// claims are the ops whose admission or background half runs in this process: liveness, never
// state, so a running record no claim covers was left by a process that ended without settling it,
// and the reader that finds it resumes it.
type tangentMerges struct {
	roles  *promptRoles
	mem    *Membership
	loader sessionLoader
	claims map[mergeKey]bool
	now    func() time.Time
	mu     sync.Mutex
}

func newTangentMerges(roles *promptRoles, mem *Membership, loader sessionLoader) *tangentMerges {
	return &tangentMerges{roles: roles, mem: mem, loader: loader, claims: make(map[mergeKey]bool), now: time.Now}
}

func (m *tangentMerges) claim(k mergeKey) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.claims[k] {
		return false
	}
	m.claims[k] = true
	return true
}

func (m *tangentMerges) release(k mergeKey) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.claims, k)
}

func (m *tangentMerges) claimed(k mergeKey) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.claims[k]
}

// record's error is an unread tangent header, which says nothing about the merge: never answer it as absent.
func (m *tangentMerges) record(ctx context.Context, k mergeKey) (marotte.TangentMerge, bool, error) {
	c, found, err := m.roles.chats.Lookup(ctx, k.tangent)
	if err != nil {
		return marotte.TangentMerge{}, false, err
	}
	if !found {
		return marotte.TangentMerge{}, false, nil
	}
	i := slices.IndexFunc(c.TangentMerges, func(r marotte.TangentMerge) bool { return r.OpID == k.op })
	if i < 0 || m.expired(&c.TangentMerges[i]) {
		return marotte.TangentMerge{}, false, nil
	}
	return c.TangentMerges[i], true, nil
}

func (m *tangentMerges) expired(r *marotte.TangentMerge) bool {
	return r.SettledAt != 0 && !m.now().Before(time.UnixMilli(r.SettledAt).Add(mergeTerminalTTL))
}

// Every write drops the expired records, which is what bounds a tangent's list. fn answers whether
// it changed anything.
func (m *tangentMerges) write(ctx context.Context, k mergeKey, fn func(recs []marotte.TangentMerge) ([]marotte.TangentMerge, bool)) error {
	_, err := m.roles.chats.Mutate(durable.Context(ctx), k.tangent, func(c *marotte.Chat, exists bool) bool {
		if !exists {
			return false
		}
		before := len(c.TangentMerges)
		c.TangentMerges = slices.DeleteFunc(c.TangentMerges, func(r marotte.TangentMerge) bool { return m.expired(&r) })
		var changed bool
		c.TangentMerges, changed = fn(c.TangentMerges)
		return changed || len(c.TangentMerges) != before
	})
	return err
}

func (m *tangentMerges) admit(ctx context.Context, k mergeKey, parent marotte.ChatID, deliveryID string, from *marotte.Caller) error {
	return m.write(ctx, k, func(recs []marotte.TangentMerge) ([]marotte.TangentMerge, bool) {
		return append(recs, marotte.TangentMerge{
			OpID: k.op, Parent: parent, DeliveryID: deliveryID, State: marotte.TangentMergeRunning, From: from,
		}), true
	})
}

func (m *tangentMerges) abandon(ctx context.Context, k mergeKey) error {
	return m.write(ctx, k, func(recs []marotte.TangentMerge) ([]marotte.TangentMerge, bool) {
		n := len(recs)
		recs = slices.DeleteFunc(recs, func(r marotte.TangentMerge) bool { return r.OpID == k.op })
		return recs, len(recs) != n
	})
}

// settle never overwrites a terminal outcome; settled reports that this call committed one.
func (m *tangentMerges) settle(ctx context.Context, k mergeKey, state marotte.TangentMergeState, message string) (settled bool, err error) {
	err = m.write(ctx, k, func(recs []marotte.TangentMerge) ([]marotte.TangentMerge, bool) {
		i := slices.IndexFunc(recs, func(r marotte.TangentMerge) bool { return r.OpID == k.op })
		settled = i >= 0 && recs[i].State == marotte.TangentMergeRunning
		if settled {
			recs[i].State, recs[i].Message, recs[i].SettledAt = state, message, m.now().UnixMilli()
		}
		return recs, settled
	})
	return settled && err == nil, err
}

func (m *tangentMerges) status(ctx context.Context, k mergeKey) (mergeStatus, error) {
	rec, ok, err := m.record(ctx, k)
	switch {
	case err != nil:
		return mergeStatus{}, err
	case !ok && m.claimed(k):
		return mergeStatus{State: mergeAdmitting}, nil
	case !ok:
		return mergeStatus{State: mergeAbsent}, nil
	case rec.State == marotte.TangentMergeRunning && m.claim(k):
		m.resume(ctx, k, &rec)
	}
	return mergeStatusOf(&rec), nil
}

// resume settles a running record an ended process left, holding k's claim (the caller's) until it
// has; its terminal frame reports the outcome.
func (m *tangentMerges) resume(ctx context.Context, k mergeKey, rec *marotte.TangentMerge) {
	parent, deliveryID, from := rec.Parent, rec.DeliveryID, rec.From
	m.roles.lifecycle.InflightAdd(1)
	rctx, cancel := m.roles.lifecycle.TurnContext(ctx)
	go func() {
		defer m.roles.lifecycle.InflightDone()
		defer cancel()
		defer m.release(k)
		if failure, settled := m.reconcile(rctx, parent, deliveryID, from); settled {
			m.conclude(durable.Context(rctx), k, parent, from, failure)
		}
	}()
}

// reconcile decides only once the parent's log holds KAS's account of an interrupted turn, and
// leaves the record running while that is retryable; a deleted parent fails it. A queued row or a
// bound prompt was accepted; an unbound prompt is sent again under the same id; nothing under the id
// means the merge ended before delivering.
func (m *tangentMerges) reconcile(ctx context.Context, parent marotte.ChatID, deliveryID string, from *marotte.Caller) (failure string, settled bool) {
	if err := m.loader.LoadSession(ctx, parent); err != nil {
		switch {
		case parentGone(err):
			return mergeParentGone, true
		case errors.Is(err, marotte.ErrChatClosedDuringCall):
			slog.Debug("tangent merge: the parent closed during its reconcile; the merge stays running", "parent", parent)
			return "", false
		}
		if ctx.Err() == nil {
			slog.Warn("tangent merge: the parent's session could not be reconciled, so an interrupted merge stays running", "parent", parent, keyError, err)
		}
		return "", false
	}
	c, found, err := m.roles.chats.Lookup(ctx, parent)
	switch {
	case err != nil:
		// A row still queued in the header has no log receipt yet, so an unread header cannot settle anything.
		if ctx.Err() == nil {
			slog.Warn("tangent merge: the parent's record could not be read to settle an interrupted merge", "parent", parent, keyError, err)
		}
		return "", false
	case found && slices.ContainsFunc(marotte.RunRows(c.Run), func(q *marotte.QueuedPrompt) bool { return q.ID == deliveryID }):
		return "", true
	}
	receipt, err := m.roles.chats.PromptReceipt(ctx, parent, deliveryID)
	switch {
	case errors.Is(err, chat.ErrTombstoned) || errors.Is(err, chat.ErrChatNotFound):
		// Deleted after its session was ready: the delete is the same terminal answer.
		return mergeParentGone, true
	case err != nil:
		slog.Warn("tangent merge: the parent's log could not be read to settle an interrupted merge", "parent", parent, keyError, err)
		return "", false
	case receipt.Bound:
		return "", true
	case receipt.Opened:
		return m.deliver(ctx, parent, from, &marotte.PromptCommand{Text: receipt.Text, MessageID: deliveryID, DisplayText: receipt.Label})
	}
	return mergeInterrupted, true
}

// deliver sends the findings under p.MessageID and answers "" once KAS holds them or the parent's run order lists
// them, or the failure the user reads; settled is false when ctx ended before either was known. The findings are the
// parent record's across its lives, so a close of the parent is waited out and the delivery lands in its next life;
// a try that waited out no close counts. An outside caller's findings, from, go through the parent's message door, so a
// parent the user closed fails the merge with mergeParentClosed.
func (m *tangentMerges) deliver(ctx context.Context, parent marotte.ChatID, from *marotte.Caller, p *marotte.PromptCommand) (failure string, settled bool) {
	for tries := 0; tries < 2; {
		if _, err := m.roles.admission.AwaitNoClose(ctx, parent); err != nil {
			return "", false
		}
		stamp, err := m.deliveryStamp(ctx, parent, from)
		if err != nil {
			slog.Info("tangent merge: an outside caller's findings were refused by the parent", "parent", parent, keyError, err)
			return deliveryFailure(mergeParentClosed), true
		}
		ans, err := m.roles.runq.Submit(ctx, parent, stamp, &Submission{
			Row:    marotte.QueuedPrompt{ID: p.MessageID, Text: p.Text, Label: p.DisplayText, Caller: from},
			Origin: marotte.RunFromTangent, Kind: marotte.SendLabelled, NoSteer: true, Wait: true, Awaited: true,
		})
		switch {
		case parentGone(err):
			return mergeParentGone, true
		case errors.Is(err, marotte.ErrChatClosedDuringCall), errors.Is(err, ErrSubmitStarting):
			if !m.closeMet(ctx, parent) {
				tries++
			}
			continue
		case err != nil:
			slog.Warn("tangent merge: the findings could not be sent or queued", "parent", parent, keyError, err)
			return deliveryFailure(""), true
		case ans.As == SubmitStarted:
			return m.awaitReceipt(ctx, parent, ans.TurnID)
		}
		return "", true
	}
	return deliveryFailure(""), true
}

// deliveryStamp is the findings' life stamp on parent: the message door's for an outside caller's merge, from.
func (m *tangentMerges) deliveryStamp(ctx context.Context, parent marotte.ChatID, from *marotte.Caller) (uint64, error) {
	if from == nil {
		return m.roles.admission.LifeStamp(), nil
	}
	return m.roles.door.BeginMessage(ctx, parent, from, m.roles.admission.LifeStamp)
}

// closeMet reports whether a try met a close of the parent, which it then waits out; such a try does not count.
func (m *tangentMerges) closeMet(ctx context.Context, parent marotte.ChatID) bool {
	waited, err := m.roles.admission.AwaitNoClose(ctx, parent)
	return waited || err != nil
}

// parentGone reports an error that means the parent chat was deleted.
func parentGone(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrChatGone) || errors.Is(err, chat.ErrTombstoned) || errors.Is(err, chat.ErrChatNotFound) {
		return true
	}
	_, reason, ok := StatusOf(err)
	return ok && reason == reasonChatGone
}

// The caller's turn_bind is KAS's receipt: it lands after KAS accepts the message and before the
// model runs, so a bridge or prompt failure before it leaves the turn unbound.
func (m *tangentMerges) awaitReceipt(ctx context.Context, parent marotte.ChatID, turnID string) (failure string, settled bool) {
	defer m.roles.turnOutcome.ReleaseTurn(parent, turnID)
	bound, err := m.roles.turnOutcome.AwaitTurnBound(ctx, parent, turnID)
	switch {
	case ctx.Err() != nil:
		return "", false
	case err != nil:
		slog.Warn("tangent merge: the findings prompt's turn could not be awaited", "parent", parent, keyError, err)
		return deliveryFailure(""), true
	case bound:
		return "", true
	}
	result, err := m.roles.turnOutcome.AwaitTurn(ctx, parent, turnID)
	if err != nil {
		return deliveryFailure(""), true
	}
	return deliveryFailure(result.Reason), true
}

func deliveryFailure(reason string) string {
	const failed = "The summary could not be sent to the chat this tangent came from, so it is still in this tangent."
	if reason == "" {
		return failed
	}
	return failed + " " + reason
}

// conclude publishes only an outcome this call committed, so a device never retires a merge whose
// record still answers running; a failed write leaves it running for the next reader to resume. The
// parent's tab reopens only for the page's merge (from nil) that landed: an outside caller reopens no chat.
func (m *tangentMerges) conclude(ctx context.Context, k mergeKey, parent marotte.ChatID, from *marotte.Caller, failure string) {
	state := marotte.TangentMergeSucceeded
	if failure != "" {
		state = marotte.TangentMergeFailed
	}
	settled, err := m.settle(ctx, k, state, failure)
	if err != nil {
		slog.Error("tangent merge: the outcome could not be recorded, so the merge stays running", "chat_id", k.tangent, "op_id", k.op, keyError, err)
	}
	if !settled {
		return
	}
	if failure == "" && from == nil {
		if _, err := m.mem.OpenTab(ctx, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: string(parent)}, ""); err != nil {
			slog.Warn("tangent merge: the parent's tab could not be reopened", "parent", parent, keyError, err)
		}
	}
	if failure != "" {
		m.roles.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventError, k.tangent,
			marotte.ErrorPayload{Code: marotte.ErrCodeTangentMergeFailed, Message: failure, OpID: k.op}))
		return
	}
	slog.Info("tangent merged", "chat_id", k.tangent, "parent", parent)
	m.roles.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventTangentMerged, k.tangent,
		marotte.TangentMergedPayload{ParentChatID: string(parent), OpID: k.op}))
}

func mergeStatusOf(r *marotte.TangentMerge) mergeStatus {
	return mergeStatus{State: string(r.State), ParentChatID: r.Parent, Message: r.Message}
}

// ServeMergeStatus answers GET /api/chats/{id}/merges/{op}: where the merge_tangent attempt with
// that op_id on that tangent stands, "absent" when none was admitted or its outcome expired.
func (d *Dispatcher) ServeMergeStatus(w http.ResponseWriter, r *http.Request) {
	id, op := r.PathValue("id"), r.PathValue("op")
	if !ids.ValidChatID(id) {
		httpreply.BadRequest(w, ids.ErrMsgInvalidChatID)
		return
	}
	if !validIdent(op) || op == "" {
		httpreply.BadRequest(w, "invalid op_id")
		return
	}
	s, err := d.merges.status(r.Context(), mergeKey{tangent: marotte.ChatID(id), op: op})
	if err != nil {
		// The page keeps a merge whose status read failed and asks again on its next connection.
		httpreply.ServerError(w, errChatUnread.Error(), err)
		return
	}
	httpserver.WriteJSON(w, s)
}
