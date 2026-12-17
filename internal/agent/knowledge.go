package agent

// Knowledge-base management over KAS's _kiro/knowledge. The store lives at
// $KIRO_HOME/.kiro/knowledge_bases/default, shared by every kiro-cli on that KIRO_HOME, so calls
// are engine calls WITHOUT a sessionId, which targets the global store. `add` is
// async (kiro-cli 2.12.0): progress appears in `show` as indexing:true, which the client polls.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
)

const keySubcommand = "subcommand"

// knowledgeCallTimeout bounds one _kiro/knowledge round-trip, the wait for the engine included, extended through an
// engine stall (engineOwner.stallAware).
const knowledgeCallTimeout = 45 * time.Second

// kasKnowledgeResult is the _kiro/knowledge reply: `show` fills Entries, mutations fill Message.
// Success is false for a usage error, a missing remove target or an unknown subcommand.
type kasKnowledgeResult struct {
	Message string              `json:"message"`
	Entries []kasKnowledgeEntry `json:"entries"`
	Success bool                `json:"success"`
}

// kasKnowledgeEntry is one `show` entry: an indexed context, or an in-flight operation (indexing + items_display).
type kasKnowledgeEntry struct {
	Name         string `json:"name"`
	ID           string `json:"id"`
	Description  string `json:"description"`
	Path         string `json:"path"`
	ItemsDisplay string `json:"items_display"`
	ItemCount    int    `json:"item_count"`
	Indexing     bool   `json:"indexing"`
}

// The client keys rows by ID and draws progress from Indexing and ItemsDisplay.
type knowledgeContext struct {
	Name         string `json:"name"`
	ID           string `json:"id"`
	Description  string `json:"description,omitempty"`
	Path         string `json:"path,omitempty"`
	ItemsDisplay string `json:"items_display,omitempty"`
	ItemCount    int    `json:"item_count"`
	Indexing     bool   `json:"indexing,omitempty"`
}

type knowledgeListResponse struct {
	Contexts []knowledgeContext `json:"contexts"`
}

// knowledgeMessageResponse is the POST /api/knowledge success body: KAS's confirmation, verbatim.
type knowledgeMessageResponse struct {
	Message string `json:"message"`
}

// knowledgeCall issues one bounded _kiro/knowledge engine call, never with a sessionId.
func (st *Settings) knowledgeCall(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	cctx, cancel := st.engine.stallAware(ctx, knowledgeCallTimeout)
	defer cancel()
	return st.engine.knowledgeRaw(cctx, params)
}

func parseKnowledgeResult(raw json.RawMessage) (*kasKnowledgeResult, error) {
	if len(raw) == 0 {
		return nil, errors.New("knowledge: empty result")
	}
	var r kasKnowledgeResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (st *Settings) knowledgeShow(ctx context.Context) ([]knowledgeContext, error) {
	raw, err := st.knowledgeCall(ctx, map[string]any{keySubcommand: "show"})
	if err != nil {
		return nil, err
	}
	res, err := parseKnowledgeResult(raw)
	if err != nil {
		return nil, err
	}
	if !res.Success {
		return nil, errors.New(cleanKnowledgeMsg(res.Message))
	}
	// Identical field layout, so a direct conversion suffices.
	out := make([]knowledgeContext, 0, len(res.Entries))
	for _, e := range res.Entries {
		out = append(out, knowledgeContext(e))
	}
	return out, nil
}

// knowledgeNameUnaddressable reports why the per-base routes could never address a name, or "".
// "." and ".." are unroutable; a "/" or "\" in a segment is httpserver CanonicalPaths' 400, so either
// is refused.
func knowledgeNameUnaddressable(name string) string {
	switch {
	case name == "." || name == "..":
		return `a knowledge base cannot be named "." or "..": the request path would not be canonical, so no route can address it`
	case strings.ContainsAny(name, `/\`):
		return `a knowledge base name cannot contain "/" or "\": the routes that address one take a single path segment`
	case strings.TrimSpace(name) != name:
		return "a knowledge base name cannot begin or end with whitespace: the routes that address one trim it, so the trimmed name would match nothing"
	}
	return ""
}

// cleanKnowledgeMsg trims a KAS message for an HTTP error, with a sentinel when empty.
func cleanKnowledgeMsg(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "knowledge operation failed"
	}
	return s
}

// Anything else answers 405 with Allow, which a per-method pattern cannot (the /api/ fallback would
// 404).
func (st *Settings) handleKnowledge(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st.handleKnowledgeList(w, r)
	case http.MethodPost:
		st.handleKnowledgeAdd(w, r)
	case http.MethodDelete:
		st.handleKnowledgeClear(w, r)
	default:
		httpreply.MethodNotAllowed(w, http.MethodGet, http.MethodPost, http.MethodDelete)
	}
}

func (st *Settings) handleKnowledgeClear(w http.ResponseWriter, r *http.Request) {
	st.knowledgeWrite(w, r, "knowledge clear", func(ctx context.Context) engineReply {
		res, err := st.knowledgeMutate(ctx, map[string]any{keySubcommand: "clear"})
		if err != nil {
			return knowledgeFailure(err)
		}
		if !res.Success {
			refusal := errors.New(cleanKnowledgeMsg(res.Message))
			return engineReply{err: refusal, write: func(w http.ResponseWriter) { httpreply.ServerError(w, "clear failed", refusal) }}
		}
		return engineReply{write: httpserver.OK, applied: true}
	})
}

// handleKnowledgeCancel resolves the name to the operation's short id, which only `show` reports.
func (st *Settings) handleKnowledgeCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		httpreply.BadRequest(w, "name required")
		return
	}
	st.knowledgeWrite(w, r, "knowledge cancel", func(ctx context.Context) engineReply {
		opID, err := st.knowledgeOperationID(ctx, name)
		if err != nil {
			return knowledgeFailure(err)
		}
		if opID == "" {
			return knowledgeNotFound("no indexing in progress under that name")
		}
		return knowledgeMessage(st.knowledgeMutate(ctx, map[string]any{
			keySubcommand: "cancel",
			"operationId": opID,
		}))
	})
}

func (st *Settings) knowledgeOperationID(ctx context.Context, name string) (string, error) {
	ctxs, err := st.knowledgeShow(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range ctxs {
		if c.Name == name && c.Indexing && c.ID != "" {
			return c.ID, nil
		}
	}
	return "", nil
}

// handleKnowledgeOne dispatches one base by name: DELETE removes it.
func (st *Settings) handleKnowledgeOne(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		httpreply.MethodNotAllowed(w, http.MethodDelete)
		return
	}
	st.handleKnowledgeRemove(w, r)
}

// The client polls it while anything indexes.
func (st *Settings) handleKnowledgeList(w http.ResponseWriter, r *http.Request) {
	ctxs, err := st.knowledgeShow(r.Context())
	if err != nil {
		writeKnowledgeErr(w, err)
		return
	}
	httpserver.WriteJSON(w, knowledgeListResponse{Contexts: ctxs})
}

type knowledgeAddReq struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// handleKnowledgeAdd serves POST /api/knowledge {path, name?}: a background index, name defaulting
// to the base name. 200 with KAS's message, or 400 with it.
func (st *Settings) handleKnowledgeAdd(w http.ResponseWriter, r *http.Request) {
	var body knowledgeAddReq
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	path := strings.TrimSpace(body.Path)
	if path == "" {
		httpreply.BadRequest(w, "path required")
		return
	}
	abs := workspacePath(st.lifecycle.workDir, path)
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = filepath.Base(abs)
	}
	// After the default: a stored row nothing can remove is worse than a refusal.
	if reason := knowledgeNameUnaddressable(name); reason != "" {
		httpreply.BadRequest(w, reason)
		return
	}
	st.knowledgeWrite(w, r, "knowledge add", func(ctx context.Context) engineReply {
		res, err := st.knowledgeMutate(ctx, map[string]any{
			keySubcommand: "add",
			"name":        name,
			"path":        abs,
		})
		if err != nil {
			return knowledgeFailure(err)
		}
		if !res.Success {
			msg := cleanKnowledgeMsg(res.Message)
			return engineReply{err: errors.New(msg), write: func(w http.ResponseWriter) { httpreply.BadRequest(w, msg) }}
		}
		return knowledgeConfirmed(res)
	})
}

// KAS matches path, then name. Missing is 404.
func (st *Settings) handleKnowledgeRemove(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		httpreply.BadRequest(w, "name required")
		return
	}
	st.knowledgeWrite(w, r, "knowledge remove", func(ctx context.Context) engineReply {
		res, err := st.knowledgeMutate(ctx, map[string]any{
			keySubcommand: "remove",
			"target":      name,
		})
		if err != nil {
			return knowledgeFailure(err)
		}
		if !res.Success {
			return knowledgeNotFound(cleanKnowledgeMsg(res.Message))
		}
		return engineReply{write: httpserver.OK, applied: true}
	})
}

// The name is resolved here because KAS's `update` matches `path` against sourcePath exactly.
func (st *Settings) handleKnowledgeReindex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		httpreply.BadRequest(w, "name required")
		return
	}
	st.knowledgeWrite(w, r, "knowledge reindex", func(ctx context.Context) engineReply {
		base, found, err := st.settledKnowledgeBase(ctx, name)
		switch {
		case errors.Is(err, errKnowledgeIndexing):
			return knowledgeConflict(err.Error() + "; re-index it once that finishes")
		case err != nil:
			return knowledgeFailure(err)
		case !found:
			return knowledgeNotFound("no indexed knowledge base under that name")
		case base.Path == "":
			return knowledgeNotFound("a text entry has no folder to re-index")
		}
		return knowledgeMessage(st.knowledgeMutate(ctx, map[string]any{
			keySubcommand: "update",
			"path":        base.Path,
		}))
	})
}

// errKnowledgeIndexing is settledKnowledgeBase's answer for a name with an entry still indexing.
var errKnowledgeIndexing = errors.New("a knowledge base of that name is still indexing")

// settledKnowledgeBase answers the settled base named name and whether one exists. A name with an
// indexing entry, in any position of show's list, answers errKnowledgeIndexing: an update would race
// that operation. KAS lets a folder and a text entry share a name; the folder is answered.
func (st *Settings) settledKnowledgeBase(ctx context.Context, name string) (knowledgeContext, bool, error) {
	ctxs, err := st.knowledgeShow(ctx)
	if err != nil {
		return knowledgeContext{}, false, err
	}
	var base knowledgeContext
	found := false
	for _, c := range ctxs {
		switch {
		case c.Name != name:
		case c.Indexing:
			return knowledgeContext{}, false, errKnowledgeIndexing
		case !found || (base.Path == "" && c.Path != ""):
			base, found = c, true
		}
	}
	return base, found, nil
}

func (st *Settings) knowledgeMutate(ctx context.Context, params map[string]any) (*kasKnowledgeResult, error) {
	raw, err := st.knowledgeCall(ctx, params)
	if err != nil {
		return nil, err
	}
	return parseKnowledgeResult(raw)
}

// knowledgeWrite runs a knowledge change as an engine mutation, so the list refetches on knowledge_changed once it
// lands. The lookup a change resolves its target with runs inside call, under the same answer budget.
func (st *Settings) knowledgeWrite(w http.ResponseWriter, r *http.Request, verb string, call func(context.Context) engineReply) {
	st.lifecycle.answerEngineMutation(w, r, engineMutation{verb: verb, changed: st.broadcastKnowledgeChanged, call: call})
}

func (st *Settings) broadcastKnowledgeChanged() {
	st.broadcast(context.Background(), marotte.NewEvent(marotte.EventKnowledgeChanged, "", marotte.KnowledgeChangedPayload{}))
}

// knowledgeMessage answers a change whose refusal means its target is missing (404) with KAS's confirmation.
func knowledgeMessage(res *kasKnowledgeResult, err error) engineReply {
	if err != nil {
		return knowledgeFailure(err)
	}
	if !res.Success {
		return knowledgeNotFound(cleanKnowledgeMsg(res.Message))
	}
	return knowledgeConfirmed(res)
}

func knowledgeConfirmed(res *kasKnowledgeResult) engineReply {
	body := knowledgeMessageResponse{Message: res.Message}
	return engineReply{write: func(w http.ResponseWriter) { httpserver.WriteJSON(w, body) }, applied: true}
}

func knowledgeNotFound(msg string) engineReply {
	return engineReply{err: errors.New(msg), write: func(w http.ResponseWriter) { httpreply.NotFound(w, msg) }}
}

func knowledgeConflict(msg string) engineReply {
	return engineReply{err: errors.New(msg), write: func(w http.ResponseWriter) { httpreply.Conflict(w, msg) }}
}

func knowledgeFailure(err error) engineReply {
	return engineReply{err: err, write: func(w http.ResponseWriter) { writeKnowledgeErr(w, err) }}
}

func writeKnowledgeErr(w http.ResponseWriter, err error) {
	slog.Warn("knowledge op failed", "error", err)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("knowledge request failed"))
}

// Patterns carry no method, so each handler answers a refused method with 405 + Allow.
func (st *Settings) registerKnowledgeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/knowledge", st.handleKnowledge)
	mux.HandleFunc("/api/knowledge/{name}", st.handleKnowledgeOne)
	mux.HandleFunc("/api/knowledge/{name}/reindex", st.handleKnowledgeReindex)
	mux.HandleFunc("/api/knowledge/{name}/cancel", st.handleKnowledgeCancel)
}
