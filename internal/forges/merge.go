package forges

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	ghmerge "github.com/cplieger/forgeapi/v3/github/merge"
	glmerge "github.com/cplieger/forgeapi/v3/gitlab/merge"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
)

// codeMergeInvalid answers a merge body that is not JSON of the merge's shape,
// names an intent outside the library's spellings, or lacks a fact the person
// confirmed.
const codeMergeInvalid = "merge_invalid"

type mergeBody struct {
	Intent   string `json:"intent"`
	Strategy string `json:"strategy"`
	HeadSHA  string `json:"head_sha"`
	BaseRef  string `json:"base_ref"`
	// RepoForgeID is the repository id the row showed.
	RepoForgeID   int64 `json:"repo_forge_id"`
	Auto          bool  `json:"auto"`
	ArmLatestHead bool  `json:"arm_latest_head"`
	DeleteBranch  bool  `json:"delete_branch"`
}

// mergeIntents are the intents a merge body may name, in the library's spellings.
var mergeIntents = []forgeapi.MergeIntent{forgeapi.IntentDefault, forgeapi.IntentSquash, forgeapi.IntentNoSquash}

// handleMerge serves one pull request's merge: POST merges it and answers the
// outcome, GET reads its merge state back, the read that follows an accepted,
// routed or unknown merge. Neither is cached.
func (h *HTTPHandler) handleMerge(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, numStr string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	number, err := strconv.Atoi(numStr)
	if err != nil {
		httpreply.BadRequest(w, "invalid PR number")
		return
	}
	key := ticketKey{conn: rh.id, account: rh.account, repo: ref.ID, pr: number}
	if r.Method == http.MethodGet {
		h.readMerge(w, r, rh, ref, key)
		return
	}
	body, ok := mergeBodyOf(w, r)
	if !ok {
		return
	}
	outcome, err := h.manager.merge(personAction(r.Context()), rh, ref, key, &body)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	// A refused merge changed nothing, so no cycle needs to read it.
	cycle := "0"
	if outcome.State != forgeapi.MergeRefused.String() {
		cycle = h.mutated(rh, ref)
	}
	httpserver.WriteJSON(w, MergeResult{Outcome: outcome, CycleID: cycle})
}

// readMerge answers the merge state of key's pull request: a held ticket's
// background merge while one is held, else the pull request's own state read
// against `?repo_forge_id=`.
func (h *HTTPHandler) readMerge(w http.ResponseWriter, r *http.Request, rh *readHandle, ref forgeapi.RepoRef, key ticketKey) {
	forgeID, err := strconv.ParseInt(r.URL.Query().Get("repo_forge_id"), 10, 64)
	if err != nil || forgeID < 1 {
		writeMergeRefusal(w, "repo_forge_id must name the repository id the row showed")
		return
	}
	status, err := h.manager.mergeStatus(personAction(r.Context()), rh, ref, key, forgeID)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, status)
}

// mergeBodyOf reads the merge body, answering the refusal itself and false when
// it does not say what to merge. The strategy's spelling, the head pin and
// whether an arm must confirm the latest head are the library's to check.
func mergeBodyOf(w http.ResponseWriter, r *http.Request) (mergeBody, bool) {
	var body mergeBody
	if err := httpserver.DecodeJSONInto(w, r, &body, httpserver.MaxJSONBody); err != nil {
		writeMergeRefusal(w,
			"the body must be {intent, strategy?, head_sha, base_ref, repo_forge_id, auto?, arm_latest_head?, delete_branch?}")
		return mergeBody{}, false
	}
	switch {
	case !slices.ContainsFunc(mergeIntents, func(in forgeapi.MergeIntent) bool { return in.String() == body.Intent }):
		writeMergeRefusal(w, "intent must be default, squash or no_squash")
	case body.HeadSHA == "" || body.BaseRef == "" || body.RepoForgeID < 1:
		writeMergeRefusal(w, "head_sha, base_ref and repo_forge_id must be the ones the row showed")
	default:
		return body, true
	}
	return mergeBody{}, false
}

func (b *mergeBody) intent() forgeapi.MergeIntent {
	i := slices.IndexFunc(mergeIntents, func(in forgeapi.MergeIntent) bool { return in.String() == b.Intent })
	return mergeIntents[max(i, 0)]
}

func writeMergeRefusal(w http.ResponseWriter, msg string) {
	httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(msg, codeMergeInvalid))
}

// merge sends body's merge through the base, and through the family's merge
// queue or train extension where the base refuses it with queue_required. A
// stack's merge is the forge's own page's: marotte answers its refusal.
func (m *Manager) merge(ctx context.Context, rh *readHandle, ref forgeapi.RepoRef, key ticketKey, body *mergeBody) (MergeOutcome, error) {
	got, err := rh.core.MergePR(ctx, ref, forgeapi.PRRef{Number: key.pr}, forgeapi.MergeRequest{
		RepoForgeID: body.RepoForgeID, HeadSHA: body.HeadSHA, BaseRef: body.BaseRef,
		Intent: body.intent(), Strategy: body.Strategy, DeleteBranch: body.DeleteBranch,
		AutoMerge: body.Auto, ArmLatestHead: body.ArmLatestHead,
	})
	if err != nil {
		return MergeOutcome{}, err
	}
	if got.State != forgeapi.MergeRefused || codeOf(got.Refusal) != forgeapi.CodeQueueRequired {
		if got.State == forgeapi.MergeAccepted && got.Ticket != "" {
			m.tickets.hold(key, heldTicket{ticket: got.Ticket})
		}
		return MergeOutcome{State: got.State.String(), Code: codeOf(got.Refusal)}, nil
	}
	switch rh.family {
	case forgeapi.FamilyGitHub:
		return m.mergeOnQueue(ctx, rh, ref, key, body)
	case forgeapi.FamilyGitLab:
		return mergeOnTrain(ctx, rh, ref, key.pr, body)
	default:
		return MergeOutcome{State: got.State.String(), Code: codeOf(got.Refusal)}, nil
	}
}

// mergeOnQueue adds the pull request to its base's merge queue, whose rules
// set the merge method: the extension refuses a strategy, and an intent except
// as the method an arm falls back to if the queue is gone when it fires.
func (m *Manager) mergeOnQueue(ctx context.Context, rh *readHandle, ref forgeapi.RepoRef, key ticketKey, body *mergeBody) (MergeOutcome, error) {
	req := ghmerge.Request{
		HeadSHA: body.HeadSHA, BaseRef: body.BaseRef, RepoForgeID: body.RepoForgeID,
		Queue: true, AutoMerge: body.Auto, ArmLatestHead: body.ArmLatestHead,
	}
	if body.Auto {
		req.Intent = body.intent()
	}
	got, err := ghmerge.Merge(ctx, rh.core, ref, key.pr, req)
	if err != nil {
		return MergeOutcome{}, err
	}
	if got.State == ghmerge.OutcomeAccepted && got.Ticket != "" {
		m.tickets.hold(key, heldTicket{ticket: got.Ticket, queue: true})
	}
	return MergeOutcome{State: queueOutcomeWord(got.State), Code: codeOf(got.Refusal)}, nil
}

func mergeOnTrain(ctx context.Context, rh *readHandle, ref forgeapi.RepoRef, mr int, body *mergeBody) (MergeOutcome, error) {
	got, err := glmerge.Merge(ctx, rh.core, ref, mr, glmerge.Request{
		HeadSHA: body.HeadSHA, BaseRef: body.BaseRef, RepoForgeID: body.RepoForgeID,
		Intent: body.intent(), AutoMerge: body.Auto,
	})
	if err != nil {
		return MergeOutcome{}, err
	}
	return MergeOutcome{State: trainOutcomeWord(got.State), Code: codeOf(got.Refusal)}, nil
}

// queueOutcomeWord spells a merge queue outcome as the base's MergeOutcomeState.
func queueOutcomeWord(s ghmerge.OutcomeState) string {
	switch s {
	case ghmerge.OutcomeMerged:
		return forgeapi.MergeMerged.String()
	case ghmerge.OutcomeEnqueued:
		return forgeapi.MergeRouted.String()
	case ghmerge.OutcomeAccepted:
		return forgeapi.MergeAccepted.String()
	case ghmerge.OutcomeArmed:
		return forgeapi.MergeArmed.String()
	case ghmerge.OutcomeRefused:
		return forgeapi.MergeRefused.String()
	case ghmerge.OutcomeUnknown, ghmerge.OutcomeNotQueued:
	}
	return forgeapi.MergeOutcomeUnknown.String()
}

// trainOutcomeWord spells a merge train outcome as the base's MergeOutcomeState.
func trainOutcomeWord(s glmerge.OutcomeState) string {
	switch s {
	case glmerge.OutcomeMerged:
		return forgeapi.MergeMerged.String()
	case glmerge.OutcomeEnqueued:
		return forgeapi.MergeRouted.String()
	case glmerge.OutcomeArmed:
		return forgeapi.MergeArmed.String()
	case glmerge.OutcomeRefused:
		return forgeapi.MergeRefused.String()
	case glmerge.OutcomeUnknown, glmerge.OutcomeNotQueued:
	}
	return forgeapi.MergeOutcomeUnknown.String()
}

func codeOf(e *forgeapi.Error) string {
	if e == nil {
		return ""
	}
	return e.Code
}

// mergeStatus reads key's merge back: through its held ticket while one is
// held, ending it at a terminal answer and replacing it with a pending
// answer's re-minted one; otherwise the pull request's own state.
func (m *Manager) mergeStatus(ctx context.Context, rh *readHandle, ref forgeapi.RepoRef, key ticketKey, forgeID int64) (MergeStatus, error) {
	pr := forgeapi.PRRef{Number: key.pr}
	held, ok := m.tickets.get(key)
	if !ok {
		s, err := rh.core.MergeStatus(ctx, ref, pr, forgeID)
		if err != nil {
			return MergeStatus{}, err
		}
		return mergeStatusWire(&s), nil
	}
	var res ticketRead
	if held.queue {
		got, err := ghmerge.Status(ctx, rh.core, ref, key.pr, forgeID, held.ticket)
		if err != nil {
			return MergeStatus{}, err
		}
		res = ticketRead{
			pending: got.State == ghmerge.OutcomeAccepted, merged: got.State == ghmerge.OutcomeMerged,
			ticket: got.Ticket, refusal: got.Refusal, observed: got.Observed,
		}
	} else {
		got, err := rh.core.MergeResult(ctx, ref, pr, held.ticket)
		if err != nil {
			return MergeStatus{}, err
		}
		res = ticketRead{
			pending: got.State == forgeapi.MergeAccepted, merged: got.State == forgeapi.MergeMerged,
			ticket: got.Ticket, refusal: got.Refusal, observed: got.Observed,
		}
	}
	if res.pending && res.ticket != "" {
		m.tickets.hold(key, heldTicket{ticket: res.ticket, queue: held.queue})
	} else if !res.pending {
		m.tickets.end(key)
	}
	return res.status(), nil
}

// ticketRead is one read of a held ticket, in the terms both readers share.
type ticketRead struct {
	refusal  *forgeapi.Error
	ticket   forgeapi.MergeTicket
	observed forgeapi.PRState
	pending  bool
	merged   bool
}

func (t *ticketRead) status() MergeStatus {
	state := t.observed
	switch {
	case t.merged:
		state = forgeapi.PRStateMerged
	case state == forgeapi.PRStateUnknown:
		state = forgeapi.PRStateOpen
	}
	return MergeStatus{State: state.String(), Code: codeOf(t.refusal)}
}

// The held tickets' bounds: a ticket lives past GitHub's 24 hours after its
// last pending answer, and a burst of merges holds at most maxTickets.
const (
	ticketLife = 25 * time.Hour
	maxTickets = 256
)

// ticketKey is one pull request as one sign-in merged it, so a ticket is
// never read through another account.
type ticketKey struct {
	conn, account, repo string
	pr                  int
}

// heldTicket is a background merge's handle; queue marks one the merge queue
// extension minted, which its own Status reads.
type heldTicket struct {
	at     time.Time
	ticket forgeapi.MergeTicket
	queue  bool
}

// mergeTickets holds each accepted merge's ticket in memory, the store the
// library trusts a ticket from: the client never sends one.
type mergeTickets struct {
	held map[ticketKey]heldTicket
	mu   sync.Mutex
}

func newMergeTickets() *mergeTickets { return &mergeTickets{held: map[ticketKey]heldTicket{}} }

func (t *mergeTickets) hold(k ticketKey, h heldTicket) {
	t.mu.Lock()
	defer t.mu.Unlock()
	h.at = time.Now()
	t.held[k] = h
	t.pruneLocked(h.at)
}

func (t *mergeTickets) get(k ticketKey) (heldTicket, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	h, ok := t.held[k]
	if ok && time.Since(h.at) > ticketLife {
		delete(t.held, k)
		return heldTicket{}, false
	}
	return h, ok
}

func (t *mergeTickets) end(k ticketKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.held, k)
}

// pruneLocked drops expired tickets, then the oldest past maxTickets.
func (t *mergeTickets) pruneLocked(now time.Time) {
	for k, h := range t.held {
		if now.Sub(h.at) > ticketLife {
			delete(t.held, k)
		}
	}
	for len(t.held) > maxTickets {
		var oldest ticketKey
		first := true
		for k, h := range t.held {
			if first || h.at.Before(t.held[oldest].at) {
				oldest, first = k, false
			}
		}
		delete(t.held, oldest)
	}
}
