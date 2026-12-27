package agent

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/wirenum"
	"github.com/cplieger/marotte/internal/workflow"
)

const errMsgHealthSelector = "pass session, chat or all=1"

// healthSelector is the health read's one selector: a chat by id, the chat holding a session, or every run.
type healthSelector struct {
	chat    marotte.ChatID
	session string
	all     bool
}

// healthSelectorOf parses exactly one selector, answering the 400 text when q holds none, two or a bad id.
func healthSelectorOf(q url.Values) (sel healthSelector, bad string) {
	n := 0
	for _, k := range []string{"chat", "session", "all"} {
		if q.Has(k) {
			n++
		}
	}
	switch {
	case n != 1 || (q.Has("all") && q.Get("all") != "1"):
		return healthSelector{}, errMsgHealthSelector
	case q.Has("chat"):
		if v := q.Get("chat"); ids.ValidChatID(v) {
			return healthSelector{chat: marotte.ChatID(v)}, ""
		}
		return healthSelector{}, ids.ErrMsgInvalidChatID
	case q.Has("session"):
		v := q.Get("session")
		if _, err := kirocli.ParseSessionID(v); err == nil {
			return healthSelector{session: v}, ""
		}
		return healthSelector{}, "invalid session"
	}
	return healthSelector{all: true}, ""
}

// healthChatError is a selector naming no chat the store can answer for: status and the reply's text.
type healthChatError struct {
	msg    string
	status int
}

var errHealthChatsUnread = &healthChatError{status: http.StatusServiceUnavailable, msg: "the chat list could not be read"}

// healthChat is the chat sel names and its name. session= answers the chat whose current session it is, else the one
// chat whose earlier sessions hold it, as the notify door's chatForSession does.
func (rs *Runs) healthChat(ctx context.Context, sel healthSelector) (marotte.ChatID, string, *healthChatError) {
	switch {
	case sel.all:
		return "", "", nil
	case sel.chat != "":
		c, found, err := rs.chats.Lookup(ctx, sel.chat)
		if err != nil {
			slog.Warn("runs health: the chat could not be read", "chat_id", sel.chat, "error", err)
			return "", "", errHealthChatsUnread
		}
		if !found {
			return "", "", &healthChatError{status: http.StatusNotFound, msg: "no such chat"}
		}
		return sel.chat, c.Name, nil
	}
	scan := rs.chats.SessionOwners(ctx)
	owners := scan.Owners.Of(sel.session)
	for _, id := range owners {
		c, found, err := rs.chats.Lookup(ctx, id)
		if err != nil {
			slog.Warn("runs health: the chat could not be read", "chat_id", id, "error", err)
			return "", "", errHealthChatsUnread
		}
		if found && c.ACPSessionID == sel.session {
			return id, c.Name, nil
		}
	}
	switch {
	case !scan.Complete:
		// A chat the scan could not read may hold the session.
		slog.Warn("runs health: the chat list could not be read whole", "skipped", len(scan.Skipped), "listed", scan.Listed)
		return "", "", errHealthChatsUnread
	case len(owners) == 0:
		return "", "", &healthChatError{status: http.StatusNotFound, msg: "no chat holds this session"}
	case len(owners) > 1:
		return "", "", &healthChatError{status: http.StatusNotFound, msg: "no single chat holds this session"}
	}
	c, ok, err := rs.chats.Lookup(ctx, owners[0])
	if err != nil {
		slog.Warn("runs health: the chat could not be read", "chat_id", owners[0], "error", err)
		return "", "", errHealthChatsUnread
	}
	if !ok {
		return "", "", &healthChatError{status: http.StatusNotFound, msg: "no chat holds this session"}
	}
	return owners[0], c.Name, nil
}

// handleRunsHealth serves GET /api/runs/health: how each leased run of one chat, or of every chat, stands. It has the
// run-attention ledger reclassify each run from its held run read and the run log as they are now, so it makes no
// engine call and mints no revision.
func (rr *runRoutes) handleRunsHealth(w http.ResponseWriter, r *http.Request) {
	sel, bad := healthSelectorOf(r.URL.Query())
	if bad != "" {
		httpreply.BadRequest(w, bad)
		return
	}
	rs := rr.runs
	chat, name, cerr := rs.healthChat(r.Context(), sel)
	if cerr != nil {
		httpserver.WriteJSONStatus(w, cerr.status, httpreply.ErrorJSON(cerr.msg))
		return
	}
	held, version := rs.leaseStore().ListStamped()
	stamp := marotte.NewSubjectStamp(string(subject.KindRuns), "", version)
	stamp.Epoch = rr.epoch()
	out := marotte.RunsHealthResponse{
		Subject: stamp, ChatID: string(chat), ChatName: name, Lines: []string{}, Runs: []marotte.RunHealthRow{},
	}
	held = slices.DeleteFunc(held, func(l runlease.Lease) bool { return !sel.all && marotte.ChatID(l.ChatID) != chat })
	slices.SortFunc(held, func(a, b runlease.Lease) int {
		return cmp.Or(b.StartedAt.Compare(a.StartedAt), cmp.Compare(a.WorkflowID, b.WorkflowID))
	})
	runIDs := make([]string, len(held))
	for i := range held {
		runIDs[i] = held[i].WorkflowID
	}
	rs.attention.refresh(runIDs)
	attention, recovering := 0, 0
	for i := range held {
		row, line := rs.healthRowOf(&held[i])
		out.Runs = append(out.Runs, row)
		switch {
		case row.Health == string(workflow.HealthThrottled):
			recovering++
		case line != "":
			out.Lines = append(out.Lines, line)
			attention++
		}
	}
	frozen := rs.attention.frozenLines(chat)
	out.Lines = append(out.Lines, frozen...)
	out.Summary = healthSummary(attention, recovering, len(out.Runs), len(frozen))
	httpserver.WriteJSON(w, out)
}

// healthSummary counts the leased runs needing attention among runs, then the throttled ones marotte still resumes
// (recovering), then the ended runs' unfinished steps (frozen), which no leased run holds.
func healthSummary(attention, recovering, runs, frozen int) string {
	var s string
	switch {
	case runs == 0 && frozen > 0:
		s = "no live workflow runs"
	case runs == 0:
		s = "no workflow runs"
	case attention == 0 && recovering == 0:
		s = strconv.Itoa(runs) + " " + plural(runs, "run is", "runs are") + " healthy"
	case attention == 0:
		s = "no run needs attention"
	default:
		s = strconv.Itoa(attention) + " of " + strconv.Itoa(runs) + " " + plural(runs, "run", "runs") + " " +
			plural(attention, "needs", "need") + " attention"
	}
	if recovering > 0 {
		s += "; " + strconv.Itoa(recovering) + " " + plural(recovering, "run recovers", "runs recover") + " from a rate limit"
	}
	if frozen > 0 {
		s += "; " + strconv.Itoa(frozen) + " " + plural(frozen, "step of an ended run needs", "steps of ended runs need") +
			" attention"
	}
	return s
}

// healthRowOf is a leased run's row and its line, "" for a healthy run; a throttled run's line is the caller's to drop.
func (rs *Runs) healthRowOf(l *runlease.Lease) (row marotte.RunHealthRow, line string) {
	name := rs.leasedRunName(l)
	f := rs.attention.facts(l.WorkflowID, name)
	h := &f.health
	row = marotte.RunHealthRow{
		WorkflowID: l.WorkflowID, Name: name, Status: h.Status, Health: string(h.State), Since: utcPtr(h.Since),
		Why: f.why, Next: f.next[""], Rev: wirenum.CounterOf(rs.heldRev(l.WorkflowID)), AsksReachable: f.reachable,
		Steps: make([]marotte.StepHealthRow, 0, len(h.Steps)),
	}
	if c := marotte.ChatID(l.ChatID); c != "" && !marotte.IsRunHostChat(c) {
		row.ChatID = l.ChatID
	}
	if h.Lead >= 0 {
		row.Next = f.next[h.Steps[h.Lead].PathKey]
	}
	for i := range h.Steps {
		row.Steps = append(row.Steps, stepHealthRow(&h.Steps[i], f.next[h.Steps[i].PathKey]))
	}
	switch {
	case f.head == "":
		return row, ""
	case f.why == "":
		return row, f.head
	}
	return row, f.head + ": " + f.why
}

func stepHealthRow(st *workflow.StepHealth, next string) marotte.StepHealthRow {
	out := marotte.StepHealthRow{
		Path: st.PathKey, NodeID: st.NodeID, Agent: st.Agent, Health: string(st.State), Since: utcPtr(st.Since),
		Why: attnClean(st.Why, attentionLineBytes), Next: next, AskID: st.AskID, ToldAt: utcPtr(st.ToldAt),
		LastActivityAt: utcPtr(st.LastAt),
	}
	if oc := st.OpenCall; oc != nil {
		out.OpenTool = &marotte.OpenToolCall{Title: attnClean(oc.Title, attentionLineBytes), Kind: oc.Kind, StartedAt: oc.StartedAt.UTC()}
	}
	return out
}

// heldRev is the run read's revision the run's cell holds, 0 before its first read.
func (rs *Runs) heldRev(workflowID string) uint64 {
	c := rs.asks.get(workflowID)
	if c == nil || c.transient {
		return 0
	}
	c.revision.mu.Lock()
	defer c.revision.mu.Unlock()
	return c.revision.rev
}

func utcPtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}
