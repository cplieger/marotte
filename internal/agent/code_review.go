package agent

// The Kiro reviewer reviews list and a review's findings, over KAS's connection-wide _kiro/codeReview/* engine calls.
// KAS owns the reviews; marotte keeps no copy and refetches on code_review_changed.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

// codeReviewMaxPages bounds the list walk should KAS keep handing out a cursor.
const codeReviewMaxPages = 10

// codeReviewCallTimeout bounds one round trip, extended through an engine stall; each one reaches the review service.
const codeReviewCallTimeout = 45 * time.Second

// The data.reason values of KAS's CodeReviewMethodError that marotte answers apart from the rest.
const (
	codeReviewNotEnabledReason = "CODE_REVIEW_NOT_ENABLED"
	codeReviewNotFoundReason   = "NOT_FOUND"
)

// maxReviewRepoBytes bounds the repository name a review change records on its chat.
const maxReviewRepoBytes = 256

// codeReviewOffCode marks the answer the client shows as the switch's off state.
const codeReviewOffCode = "code_review_off"

// kasCodeReviewSummary is one list row as KAS projects it; counts passes through as sent.
type kasCodeReviewSummary struct {
	ReviewID        string          `json:"reviewId"`
	Status          string          `json:"status"`
	Level           string          `json:"level"`
	Repo            string          `json:"repo"`
	HeadRef         string          `json:"headRef"`
	CreatedAt       json.RawMessage `json:"createdAt"`
	UpdatedAt       json.RawMessage `json:"updatedAt"`
	Counts          json.RawMessage `json:"counts"`
	LatestIteration int             `json:"latestIteration"`
}

// codeReviewRow is one review on the wire.
type codeReviewRow struct {
	ReviewID        string          `json:"review_id"`
	Status          string          `json:"status"`
	Level           string          `json:"level,omitempty"`
	Repo            string          `json:"repo,omitempty"`
	HeadRef         string          `json:"head_ref,omitempty"`
	CreatedAt       json.RawMessage `json:"created_at,omitempty"`
	UpdatedAt       json.RawMessage `json:"updated_at,omitempty"`
	Counts          json.RawMessage `json:"counts,omitempty"`
	LatestIteration int             `json:"latest_iteration"`
	// IterationBudget is set on a review read, never on a list row, which KAS gives none.
	IterationBudget int `json:"iteration_budget,omitempty"`
}

// codeReviewListResponse is the list; Partial says Kiro had more past the page bound or repeated its cursor.
type codeReviewListResponse struct {
	Reviews []codeReviewRow `json:"reviews"`
	Partial bool            `json:"partial,omitempty"`
}

// kasCodeReviewFinding is one finding as KAS projects it.
type kasCodeReviewFinding struct {
	FindingID   string `json:"findingId"`
	File        string `json:"file"`
	Title       string `json:"title"`
	Explanation string `json:"explanation"`
	Suggestion  string `json:"suggestion"`
	Severity    string `json:"severity"`
	Category    string `json:"category"`
	State       string `json:"state"`
	StartLine   int    `json:"startLine"`
	EndLine     int    `json:"endLine"`
	Blocking    bool   `json:"blocking"`
	Suppressed  bool   `json:"suppressed"`
}

// codeReviewFinding is one finding on the wire: a comment on file at start_line to end_line.
type codeReviewFinding struct {
	FindingID   string `json:"finding_id"`
	File        string `json:"file"`
	Title       string `json:"title"`
	Explanation string `json:"explanation"`
	Suggestion  string `json:"suggestion,omitempty"`
	Severity    string `json:"severity"`
	Category    string `json:"category"`
	State       string `json:"state"`
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line"`
	Blocking    bool   `json:"blocking"`
	Suppressed  bool   `json:"suppressed"`
}

// kasCodeReviewIteration is the iteration a review read answers, as KAS projects it.
type kasCodeReviewIteration struct {
	Completeness *struct {
		ReviewersPlanned   int `json:"reviewersPlanned"`
		ReviewersSucceeded int `json:"reviewersSucceeded"`
	} `json:"completeness"`
	Status      string          `json:"status"`
	Outcome     string          `json:"outcome"`
	Counts      json.RawMessage `json:"counts"`
	Error       json.RawMessage `json:"error"`
	StartedAt   json.RawMessage `json:"startedAt"`
	CompletedAt json.RawMessage `json:"completedAt"`
	Number      int             `json:"number"`
}

// codeReviewIteration is the review's latest iteration; counts, error and times pass through as sent.
type codeReviewIteration struct {
	Status             string          `json:"status"`
	Outcome            string          `json:"outcome,omitempty"`
	Counts             json.RawMessage `json:"counts,omitempty"`
	Error              json.RawMessage `json:"error,omitempty"`
	StartedAt          json.RawMessage `json:"started_at,omitempty"`
	CompletedAt        json.RawMessage `json:"completed_at,omitempty"`
	Number             int             `json:"number"`
	ReviewersPlanned   int             `json:"reviewers_planned,omitempty"`
	ReviewersSucceeded int             `json:"reviewers_succeeded,omitempty"`
}

type codeReviewOneResponse struct {
	Findings  []codeReviewFinding `json:"findings"`
	Review    codeReviewRow       `json:"review"`
	Iteration codeReviewIteration `json:"iteration"`
}

func codeReviewRowOf(s *kasCodeReviewSummary) codeReviewRow {
	return codeReviewRow{
		ReviewID: s.ReviewID, Status: s.Status, Level: s.Level, Repo: s.Repo, HeadRef: s.HeadRef,
		CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt, Counts: s.Counts, LatestIteration: s.LatestIteration,
	}
}

func (st *Settings) codeReviewCall(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	cctx, cancel := st.engine.stallAware(ctx, codeReviewCallTimeout)
	defer cancel()
	return st.engine.rawCall(cctx, "code review call "+method, method, params)
}

// codeReviewList walks the list's pages; a review a later page repeats is listed once, at its first place. The list
// is partial when the walk stops at codeReviewMaxPages or on a cursor it already followed.
func (st *Settings) codeReviewList(ctx context.Context) (codeReviewListResponse, error) {
	out := []codeReviewRow{}
	seen := map[string]struct{}{}
	followed := map[string]struct{}{}
	params := map[string]any{}
	for range codeReviewMaxPages {
		raw, err := st.codeReviewCall(ctx, methodKiroCodeReviewList, params)
		if err != nil {
			return codeReviewListResponse{}, err
		}
		var page struct {
			NextToken string                 `json:"nextToken"`
			Reviews   []kasCodeReviewSummary `json:"reviews"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return codeReviewListResponse{}, err
		}
		for i := range page.Reviews {
			if _, dup := seen[page.Reviews[i].ReviewID]; dup {
				continue
			}
			seen[page.Reviews[i].ReviewID] = struct{}{}
			out = append(out, codeReviewRowOf(&page.Reviews[i]))
		}
		if page.NextToken == "" {
			return codeReviewListResponse{Reviews: out}, nil
		}
		if _, again := followed[page.NextToken]; again {
			break
		}
		followed[page.NextToken] = struct{}{}
		params = map[string]any{"nextToken": page.NextToken}
	}
	return codeReviewListResponse{Reviews: out, Partial: true}, nil
}

func decodeCodeReview(raw json.RawMessage) (codeReviewOneResponse, error) {
	var res struct {
		Review *struct {
			Iterations []struct {
				Status string `json:"status"`
			} `json:"iterations"`
			kasCodeReviewSummary
			IterationBudget int `json:"iterationBudget"`
		} `json:"review"`
		Findings  []kasCodeReviewFinding `json:"findings"`
		Iteration kasCodeReviewIteration `json:"iteration"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return codeReviewOneResponse{}, err
	}
	if res.Review == nil {
		return codeReviewOneResponse{}, errors.New("code review: reply carried no review")
	}
	row := codeReviewRowOf(&res.Review.kasCodeReviewSummary)
	row.Status = res.Iteration.Status
	row.IterationBudget = res.Review.IterationBudget
	it := &res.Iteration
	iteration := codeReviewIteration{
		Status: it.Status, Outcome: it.Outcome, Counts: it.Counts, Error: it.Error,
		StartedAt: it.StartedAt, CompletedAt: it.CompletedAt, Number: it.Number,
	}
	if it.Completeness != nil {
		iteration.ReviewersPlanned = it.Completeness.ReviewersPlanned
		iteration.ReviewersSucceeded = it.Completeness.ReviewersSucceeded
	}
	out := codeReviewOneResponse{Review: row, Iteration: iteration, Findings: []codeReviewFinding{}}
	for i := range res.Findings {
		out.Findings = append(out.Findings, codeReviewFinding(res.Findings[i]))
	}
	return out, nil
}

// codeReviewRefusal is the data.reason and message of KAS's CodeReviewMethodError; reason is "" for any other answer.
func codeReviewRefusal(err error) (reason, message string) {
	rpc, ok := errors.AsType[*marotte.RPCError](err)
	if !ok {
		return "", ""
	}
	var data struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(rpc.Data, &data) != nil {
		return "", ""
	}
	return data.Reason, rpc.Message
}

// writeCodeReviewErr answers the switch being off with 409 code_review_off, a review KAS cannot find with 404, any
// other KAS refusal with KAS's text as 400, and anything else, an answer marotte could not read included, with 502.
func writeCodeReviewErr(w http.ResponseWriter, err error) {
	if _, ok := errors.AsType[*marotte.RPCError](err); ok && !marotte.ReplyUnread(err) {
		reason, message := codeReviewRefusal(err)
		if reason == "" {
			message = rpcerr.Text(err)
		}
		switch reason {
		case codeReviewNotEnabledReason:
			httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSONWithCode(
				"Kiro reviewer is off. Turn it on in Settings, Agent capabilities.", codeReviewOffCode,
			))
		case codeReviewNotFoundReason:
			httpreply.NotFound(w, message)
		default:
			httpreply.BadRequest(w, message)
		}
		return
	}
	slog.Warn("code review request failed", "error", err)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("code review request failed"))
}

func (st *Settings) handleCodeReviewCollection(w http.ResponseWriter, r *http.Request) {
	list, err := st.codeReviewList(r.Context())
	if err != nil {
		writeCodeReviewErr(w, err)
		return
	}
	httpserver.WriteJSON(w, list)
}

func (st *Settings) handleCodeReviewOne(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !marotte.ValidReviewID(id) {
		httpreply.BadRequest(w, "not a review id")
		return
	}
	raw, err := st.codeReviewCall(r.Context(), methodKiroCodeReviewGet, map[string]any{"reviewId": id})
	if err != nil {
		writeCodeReviewErr(w, err)
		return
	}
	review, err := decodeCodeReview(raw)
	if err != nil {
		writeCodeReviewErr(w, err)
		return
	}
	httpserver.WriteJSON(w, review)
}

func (st *Settings) registerCodeReviewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/code-reviews", st.handleCodeReviewCollection)
	mux.HandleFunc("GET /api/code-reviews/{id}", st.handleCodeReviewOne)
}

// onCodeReviewChanged records KAS's _kiro/codeReview/changed on the chat holding its session (Chat.TrackCodeReview),
// the one place a review names its session, and broadcasts it mapped to that chat.
func (rt *Runtime) onCodeReviewChanged(ctx context.Context, _ marotte.ChatID, msg *marotte.RPCResponse) {
	var p struct {
		SessionID string `json:"sessionId"`
		ReviewID  string `json:"reviewId"`
		Status    string `json:"status"`
		Repo      string `json:"repo"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || !marotte.ValidReviewID(p.ReviewID) {
		slog.Debug("code review change without a review id dropped")
		return
	}
	chatID, _ := rt.runs.chatForSession(ctx, p.SessionID)
	if chatID != "" {
		repo := textsafe.SanitizeSingleLineBounded(p.Repo, maxReviewRepoBytes)
		_, err := rt.chatStore.Mutate(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
			return exists && c.TrackCodeReview(p.ReviewID, repo)
		})
		if err != nil && !errors.Is(err, chat.ErrTombstoned) {
			slog.Warn("record the chat's code review", "chat_id", chatID, "review_id", p.ReviewID, "error", err)
		}
	}
	rt.Broadcast(ctx, marotte.NewEvent(marotte.EventCodeReviewChanged, "", marotte.CodeReviewChangedPayload{
		ChatID: chatID, ReviewID: p.ReviewID, Status: p.Status,
	}))
}
