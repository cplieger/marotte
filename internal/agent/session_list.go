package agent

// Previous-session picker: GET /api/sessions serves the workspace's KAS sessions over ACP `session/list`.
// The shell-out picker's `source` is a format tag ("v3"); ACP's `_meta.kiro.source` is a locality tag.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

// sessionListTimeout bounds the round-trip, which may wait for the engine to be ready (configTemplateTimeout's value).
const sessionListTimeout = 45 * time.Second

// maxSessionDescBytes bounds the agent's self-declared description for the History row: 512, as translate's
// maxDisplayTextBytes, since it is the same upstream field read back from session.json.
const maxSessionDescBytes = 512

type kasSessionList struct {
	Sessions []kasSessionRow `json:"sessions"`
}

type kasSessionRow struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
	Meta      struct {
		Kiro struct {
			CreatedAt string `json:"createdAt"`
			AgentMode string `json:"agentMode"`
			Status    string `json:"status"`
			// Description is the agent's self-declared "what I'm working on".
			Description string `json:"description"`
			// ParentSessionID is the session this one was forked or spawned from.
			ParentSessionID string `json:"parentSessionId"`
			// ServerSession is set on a session KAS opened itself; role "subagent" is a chat's sub-agent.
			ServerSession struct {
				Role string `json:"role"`
			} `json:"serverSession"`
			// SessionRelationships is KAS's link record; Parent is the session that created this one with
			// create_session.
			SessionRelationships struct {
				Parent string `json:"parent"`
			} `json:"sessionRelationships"`
			// Workflow is present only on a workflow-step session: the discriminator.
			Workflow json.RawMessage `json:"workflow"`
		} `json:"kiro"`
	} `json:"_meta"`
}

// isChildRow is a row no chat may take: a workflow step's session, or a sub-agent session a chat's log holds.
func (r *kasSessionRow) isChildRow() bool {
	return len(r.Meta.Kiro.Workflow) > 0 || r.Meta.Kiro.ServerSession.Role == jobKindSubagent
}

// handleSessionList serves GET /api/sessions, newest first. A failure still answers 200 with an empty list,
// but says which list failed. An unread chat list fails both: every row's owner comes from it.
func (rt *Runtime) handleSessionList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	out := marotte.SessionListResponse{
		Sessions: []marotte.ResumableSession{}, SessionsState: marotte.ReadUnavailable,
		Runs: []marotte.WorkflowRun{}, RunsState: marotte.ReadUnavailable,
	}
	headers, err := rt.chatStore.List(r.Context())
	if err != nil {
		slog.Warn("session list: chat list unread", "error", err)
		httpserver.WriteJSON(w, out)
		return
	}
	// Chats and runs are separate verbs, so each list gets its own verdict.
	claimed := claimedSessions(headers)
	rows, err := rt.resumableSessions(r.Context(), claimed, headers)
	if err != nil {
		slog.Warn("session list failed", "error", err)
		rows = []marotte.ResumableSession{}
	} else {
		out.SessionsState = marotte.ReadReady
	}
	out.Sessions = withSessionlessBots(rows, headers)
	if runs, err := rt.runs.list(r.Context(), claimed); err != nil {
		slog.Warn("workflow run list failed", "error", err)
	} else {
		withParentNames(runs, headers)
		out.Runs, out.RunsState = runs, marotte.ReadReady
	}
	httpserver.WriteJSON(w, out)
}

func (rt *Runtime) resumableSessions(ctx context.Context, claimed map[string]marotte.ChatID, headers []marotte.ChatHeader) ([]marotte.ResumableSession, error) {
	rows, err := rt.workspaceSessionRows(ctx)
	if err != nil {
		return nil, err
	}
	out := toResumable(claimed, rows)
	withChatFacts(out, headers)
	return out, nil
}

// withChatFacts copies each owning chat's header facts onto its row. The History line reads them from here
// rather than from a client's open chats, which hold only the chats with a tab.
func withChatFacts(rows []marotte.ResumableSession, headers []marotte.ChatHeader) {
	byID := make(map[string]int, len(headers))
	for i := range headers {
		byID[headers[i].ID] = i
	}
	for i := range rows {
		at, ok := byID[rows[i].ChatID]
		if !ok {
			continue
		}
		h := &headers[at]
		rows[i].Model = h.Model
		rows[i].CurrentModeID = h.CurrentModeID
		rows[i].TurnCount = h.TurnCount
		rows[i].Credits = h.Usage.Credits
		rows[i].Bot = h.Bot != nil
		if h.Bot != nil {
			rows[i].Record = h.Record
		}
	}
}

// withSessionlessBots adds a row built from its header for each Bot no row lists, so a Bot whose kickoff was refused,
// or whose sessions KAS no longer lists, stays reachable in History; it answers the rows newest first.
func withSessionlessBots(rows []marotte.ResumableSession, headers []marotte.ChatHeader) []marotte.ResumableSession {
	listed := make(map[string]bool, len(rows))
	for i := range rows {
		listed[rows[i].ChatID] = true
	}
	added := false
	for i := range headers {
		h := &headers[i]
		if h.Bot == nil || listed[h.ID] {
			continue
		}
		rows = append(rows, marotte.ResumableSession{
			ChatID: h.ID, Title: h.Name, UpdatedAt: h.UpdatedAt, CreatedAt: h.CreatedAt, Model: h.Model, Bot: true,
			Record: h.Record,
		})
		added = true
	}
	if added {
		slices.SortStableFunc(rows, func(a, b marotte.ResumableSession) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	}
	return rows
}

// withParentNames copies each launching chat's name from its stored header onto the run row.
func withParentNames(runs []marotte.WorkflowRun, headers []marotte.ChatHeader) {
	names := make(map[string]string, len(headers))
	for i := range headers {
		names[headers[i].ID] = headers[i].Name
	}
	for i := range runs {
		runs[i].ParentChatName = names[runs[i].ParentChatID]
	}
}

// sessionListOversizeError is a session list the engine failed because a kiro-cli message over its frame cap was
// dropped: the list's own answer, or a sessionless frame, which fails every pending call.
type sessionListOversizeError struct{ cause error }

func (sessionListOversizeError) Error() string {
	return "session list: a message from kiro-cli was over the engine's frame cap and was dropped, so the list was not read"
}

func (e sessionListOversizeError) Unwrap() error { return e.cause }

// workspaceSessionRows is KAS's session/list for this workspace's sessions that are not a workflow step's, an
// engine call.
func (rt *Runtime) workspaceSessionRows(ctx context.Context) ([]kasSessionRow, error) {
	cctx, cancel := context.WithTimeout(ctx, sessionListTimeout)
	defer cancel()

	// cwd scopes the answer to this workspace; unscoped it returned 399 rows across 55 directories. The step filter
	// is the only narrowing kiro-cli 3.3.0 reads (it ignores cursor and limit): a workspace with 16,900 step sessions
	// answered 16.36 MiB unfiltered, over the frame cap, and 1.26 MiB filtered.
	raw, err := rt.engine.rawCall(cctx, "session list call", marotte.MethodSessionList, map[string]any{
		"cwd":           rt.lifecycle.workDir,
		marotte.KeyMeta: map[string]any{marotte.KeyKiro: map[string]any{"filter": map[string]any{"workflowSessions": "exclude"}}},
	})
	if errors.Is(err, marotte.ErrFrameTooLarge) {
		return nil, sessionListOversizeError{cause: err}
	}
	if err != nil {
		return nil, err
	}
	var list kasSessionList
	if uErr := json.Unmarshal(raw, &list); uErr != nil {
		return nil, uErr
	}
	return list.Sessions, nil
}

// claimedSessions maps every KAS session a chat owns to that chat, keyed on the whole session chain so retired sessions stay owned.
func claimedSessions(headers []marotte.ChatHeader) map[string]marotte.ChatID {
	claimed := map[string]marotte.ChatID{}
	// Indexed: marotte.ChatHeader is 304 bytes (gocritic rangeValCopy).
	for i := range headers {
		for _, sid := range headers[i].SessionChain() {
			claimed[sid] = marotte.ChatID(headers[i].ID)
		}
	}
	return claimed
}

// toResumable keeps only rows a marotte chat claims, dropping step, host, observer and subagent sessions. The chat
// store decides what is offered; session/list whether KAS can resume it.
func toResumable(claimed map[string]marotte.ChatID, rows []kasSessionRow) []marotte.ResumableSession {
	out := make([]marotte.ResumableSession, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		if row.SessionID == "" {
			continue
		}
		// KAS's filter schema ends in .catch(void 0), so a filter it cannot parse is dropped without an error and
		// step rows come back; this keeps them out of History.
		if row.isChildRow() {
			continue
		}
		chatID := claimed[row.SessionID]
		if chatID == "" {
			continue
		}
		out = append(out, marotte.ResumableSession{
			SessionID:   row.SessionID,
			Title:       row.Title,
			UpdatedAt:   wirenum.Int64(parseKASTime(row.UpdatedAt)),
			CreatedAt:   wirenum.Int64(parseKASTime(row.Meta.Kiro.CreatedAt)),
			AgentMode:   row.Meta.Kiro.AgentMode,
			Status:      row.Meta.Kiro.Status,
			Description: textsafe.SanitizeSingleLineBounded(row.Meta.Kiro.Description, maxSessionDescBytes),
			ChatID:      string(chatID),
		})
	}
	out = collapseClaimedByChat(out)
	// Stable, or the list reshuffles between polls.
	slices.SortStableFunc(out, func(a, b marotte.ResumableSession) int {
		return cmp.Compare(b.UpdatedAt, a.UpdatedAt)
	})
	return out
}

func collapseClaimedByChat(rows []marotte.ResumableSession) []marotte.ResumableSession {
	newestFor := map[string]int{}
	drop := map[int]bool{}
	for i := range rows {
		chatID := rows[i].ChatID
		if chatID == "" {
			continue
		}
		best, seen := newestFor[chatID]
		if !seen {
			newestFor[chatID] = i
			continue
		}
		if livelierThan(&rows[i], &rows[best]) {
			newestFor[chatID] = i
			drop[best] = true
			continue
		}
		drop[i] = true
	}
	if len(drop) == 0 {
		return rows
	}
	kept := make([]marotte.ResumableSession, 0, len(rows)-len(drop))
	for i := range rows {
		if !drop[i] {
			kept = append(kept, rows[i])
		}
	}
	return kept
}

// An UpdatedAt tie is reachable since parseKASTime sinks bad values to 0.
func livelierThan(a, b *marotte.ResumableSession) bool {
	return cmp.Or(
		cmp.Compare(a.UpdatedAt, b.UpdatedAt),
		cmp.Compare(a.CreatedAt, b.CreatedAt),
		cmp.Compare(a.SessionID, b.SessionID),
	) > 0
}

// parseKASTime converts KAS's RFC3339 timestamps to epoch millis; zero on absence or failure, so a bad value sinks.
func parseKASTime(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// Runs come from _kiro/workflow/list, not session/list, whose workflow rows are step sessions always reading idle.

// kasWorkflowRuns is a workflow/list reply; a nil Runs is a reply with no runs array, which lists nothing.
type kasWorkflowRuns struct {
	Runs *[]kasWorkflowRun `json:"runs"`
}

type kasWorkflowRun struct {
	WorkflowID string `json:"workflowId"`
	// Name is KAS's `runLabel ?? workflowName`, read only through displayName; never key a recipe on it.
	Name string `json:"name"`
	// WorkflowName is the recipe, the only field a per-recipe decision may read.
	WorkflowName string `json:"workflowName"`
	// Status is run-level, unlike a step session's.
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	StartedAt string `json:"startedAt"`
	// ParentSessionID is the launching session, how the run is attributed.
	ParentSessionID string `json:"parentSessionId"`
	// PauseKind is "maxIterations" for a repeat at its cap, and PauseNodeID names it; only paused runs carry them.
	// standingOf reads them; the run verbs read the same facts off an inspect (headOf).
	PauseKind   string `json:"pauseKind"`
	PauseNodeID string `json:"pauseNodeId"`
	// CurrentNodeID and WaitingOnWatch ride only a running or paused row. The stepsCompleted and
	// stepsTotal beside them count every pass and leave skipped steps out, so they are not read.
	CurrentNodeID string `json:"currentNodeId"`
	// PausePending is a pause asked for and not yet landed.
	PausePending   bool `json:"pausePending"`
	WaitingOnWatch bool `json:"waitingOnWatch"`
}

// displayName is the run's marotte.RunDisplayName. KAS's Name is the workflowName when the run
// carries no runLabel, so a Name equal to it names no label.
func (r *kasWorkflowRun) displayName() string {
	label := r.Name
	if label == r.WorkflowName {
		label = ""
	}
	return marotte.RunDisplayName(label, r.WorkflowName)
}

func (rs *Runs) list(ctx context.Context, claimed map[string]marotte.ChatID) ([]marotte.WorkflowRun, error) {
	runs, err := rs.listRaw(ctx)
	if err != nil {
		return nil, err
	}
	return rs.toWire(claimed, runs), nil
}

// toWire maps the run inventory to wire rows, dropping what does not belong in history.
func (rs *Runs) toWire(claimed map[string]marotte.ChatID, runs []kasWorkflowRun) []marotte.WorkflowRun {
	out := make([]marotte.WorkflowRun, 0, len(runs))
	for i := range runs {
		r := &runs[i]
		if r.WorkflowID == "" {
			continue
		}
		// Attributed through the chain.
		parentChatID := string(claimed[r.ParentSessionID])
		out = append(out, marotte.WorkflowRun{
			WorkflowID:   r.WorkflowID,
			Name:         r.displayName(),
			WorkflowName: marotte.RunDisplayName("", r.WorkflowName),
			Status:       marotte.RunStatus(r.Status),
			CreatedAt:    wirenum.Int64(parseKASTime(r.CreatedAt)),
			UpdatedAt:    wirenum.Int64(parseKASTime(r.UpdatedAt)),
			StartedAt:    wirenum.Int64(parseKASTime(r.StartedAt)),
			// Empty for a manual or scheduled run; the client reads it for nesting, the outcome glyph and Retry.
			ParentChatID: parentChatID,
			// KAS has no end-reason field, and bounds cancel like a person, so the deciding host supplies it.
			EndReason: rs.endReason(r.WorkflowID),
			Standing:  standingOf(r),
		})
	}
	// Stable, or the list reshuffles between polls.
	slices.SortStableFunc(out, func(a, b marotte.WorkflowRun) int {
		return cmp.Compare(b.UpdatedAt, a.UpdatedAt)
	})
	return out
}

// standingOf is where a live run stands, nil for a finished run or a row naming no node. The cap
// arm comes first: KAS's currentNodeId skips a capped repeat and names the first pending leaf
// after the loop.
func standingOf(r *kasWorkflowRun) *marotte.RunStanding {
	switch {
	case marotte.RunStatus(r.Status).Terminal():
		return nil
	case r.PauseKind == pauseKindMaxIterations && r.PauseNodeID != "":
		return &marotte.RunStanding{Node: r.PauseNodeID, Kind: marotte.RunStandingPassLimit}
	case r.CurrentNodeID == "":
		return nil
	case r.WaitingOnWatch:
		return &marotte.RunStanding{Node: r.CurrentNodeID, Kind: marotte.RunStandingWatch}
	default:
		return &marotte.RunStanding{Node: r.CurrentNodeID, Kind: marotte.RunStandingStep}
	}
}
