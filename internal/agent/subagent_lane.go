package agent

// A sub-agent session's frames ride its chat's lane (engineRouter.children). Once the chat's session is closed they
// reach the engine lane: KAS stops the child at the close, and its last frames are filed in its log from there
// without reopening the chat. The child's routes read its log and redirect it.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/translate"
)

// fileClosedChild files a notification of a chat's sub-agent, or a sub-agent job update, that reached the engine lane
// because the chat's session has no lane, translating it for the chat on this consumer. False leaves the frame to the
// engine lane. A replayed frame is history and is never filed.
func (rt *Runtime) fileClosedChild(msg *marotte.RPCResponse) bool {
	child := string(sessionIDOfParams(msg.Params))
	if child == "" {
		return false
	}
	switch msg.Method {
	case marotte.MethodSessionUpdate:
		if _, base, ok := translate.DecodeSessionUpdate(msg.Params); ok && base.Meta.Kiro.Replay {
			return false
		}
	case methodKiroJobUpdate:
		var p struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && p.Kind == jobKindSubagent {
			child = p.ID
		}
	}
	chatID, ok := rt.translator.SubagentChat(child)
	if !ok {
		return false
	}
	rt.translateACPEvent(chatID, nil, msg)
	return true
}

type subagentRedirectKey struct{}

// withSubagentRedirect is ctx carrying the child session a redirect prompts: a child is no run's step, so guardRunWork
// lets a prompt to that one session through.
func withSubagentRedirect(ctx context.Context, session marotte.SessionID) context.Context {
	return context.WithValue(ctx, subagentRedirectKey{}, session)
}

func redirectsSubagent(ctx context.Context, target marotte.SessionID) bool {
	s, _ := ctx.Value(subagentRedirectKey{}).(marotte.SessionID)
	return s != "" && s == target
}

// subagentPromptWait is how long a redirect waits for kiro-cli to take or refuse it; past it the reader is told it
// was sent, and a later failure lands in the child's log.
const subagentPromptWait = 3 * time.Second

// maxSubagentPromptBytes bounds a redirect's text.
const maxSubagentPromptBytes = 64 << 10

func (rt *Runtime) registerSubagentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/chats/{id}/subagents/{session}", rt.handleSubagentLog)
	mux.HandleFunc("POST /api/chats/{id}/subagents/{session}/prompt", rt.handleSubagentPrompt)
	mux.HandleFunc("POST /api/chats/{id}/subagents/{session}/cancel", rt.handleSubagentCancel)
}

// subagentTarget validates the path's chat and child ids; false once it answered.
func subagentTarget(w http.ResponseWriter, r *http.Request) (marotte.ChatID, string, bool) {
	id, session := r.PathValue("id"), r.PathValue("session")
	if _, err := kirocli.ParseSessionID(session); err != nil || !ids.ValidChatID(id) {
		httpreply.BadRequest(w, "The chat or sub-agent id is not valid.")
		return "", "", false
	}
	return marotte.ChatID(id), session, true
}

const subagentNotFound = "This chat has no such sub-agent."

// handleSubagentLog answers a child's log under its chat. The store reads it under the chat's record lock, refusing
// a chat that is gone or deleted and a child it does not record; the open turn's tails are taken before that read,
// so a log the store refuses shows none of them.
func (rt *Runtime) handleSubagentLog(w http.ResponseWriter, r *http.Request) {
	chatID, session, ok := subagentTarget(w, r)
	if !ok {
		return
	}
	open := rt.subagents.openEntries(chatID, session)
	working := rt.subagents.working(chatID, session)
	entries, err := rt.chatStore.SubagentEntries(r.Context(), chatID, session)
	switch {
	case errors.Is(err, chat.ErrChatNotFound), errors.Is(err, chat.ErrTombstoned), errors.Is(err, chat.ErrInTeardown),
		errors.Is(err, chat.ErrSubagentNotFound):
		httpreply.NotFound(w, subagentNotFound)
		return
	case errors.Is(err, chat.ErrInvalidSubagentSession):
		httpreply.BadRequest(w, "The chat or sub-agent id is not valid.")
		return
	case err != nil:
		slog.Warn("sub-agent log: read", "chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError, httpreply.ErrorJSON("The sub-agent's log could not be read."))
		return
	}
	out := marotte.SubagentTranscript{Session: session, Entries: entries, OpenEntries: open, Working: working}
	if out.Entries == nil {
		out.Entries = []marotte.Entry{}
	}
	if out.OpenEntries == nil {
		out.OpenEntries = []marotte.OpenEntry{}
	}
	marotte.ServeToolEntries(out.Entries, nil)
	httpserver.WriteJSON(w, out)
}

// handleSubagentPrompt redirects a working child of the chat with the reader's words, written on the chat's session:
// kiro-cli stops the child's running turn and runs one on them. 202 once kiro-cli took them or subagentPromptWait
// passed; 404 for a child the chat does not record; 409 for a child that is no longer working, a redirect still
// being taken, or kiro-cli's refusal in its words; 503 with the chat's session closed. Its words reach the child's log
// once kiro-cli takes them (subagentLogs.SubagentAccepted), or, after a 202, as the failed turn reporting kiro-cli's
// refusal.
func (rt *Runtime) handleSubagentPrompt(w http.ResponseWriter, r *http.Request) {
	chatID, session, ok := subagentTarget(w, r)
	if !ok {
		return
	}
	var body marotte.SubagentPromptRequest
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" || len(text) > maxSubagentPromptBytes {
		httpreply.BadRequest(w, "The message is empty or too long.")
		return
	}
	if !rt.translator.IsSubagent(chatID, session) {
		httpreply.NotFound(w, subagentNotFound)
		return
	}
	if !rt.subagents.working(chatID, session) {
		httpreply.Conflict(w, "This sub-agent has finished, so it takes no more messages.")
		return
	}
	sb := rt.coord.bridgeFor(chatID)
	if sb == nil || !sb.hasSession() {
		writeSubagentSessionClosed(w)
		return
	}
	redirect, ok := rt.subagents.beginRedirect(chatID, session, text)
	if !ok {
		httpreply.Conflict(w, "A message to this sub-agent is still being sent.")
		return
	}
	done := make(chan error, 1)
	shown := make(chan bool, 1)
	started := rt.lifecycle.goUnlessDraining(func() {
		err := rt.writeSubagentPrompt(chatID, sb, session, text)
		pending := rt.subagents.takeRedirect(chatID, session, redirect)
		done <- err
		rt.subagents.endRedirect(rt.lifecycle.shutdownCtx, chatID, session, redirect, err, pending, <-shown)
	})
	if !started {
		rt.subagents.takeRedirect(chatID, session, redirect)
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSON("marotte is shutting down."))
		return
	}
	timer := time.NewTimer(subagentPromptWait)
	defer timer.Stop()
	select {
	case err := <-done:
		shown <- false
		if err != nil {
			writeSubagentPromptError(w, chatID, session, err)
			return
		}
	case <-redirect.accepted:
		shown <- true
	case <-timer.C:
		shown <- true
	}
	w.WriteHeader(http.StatusAccepted)
}

// writeSubagentPrompt writes the redirect on the chat's session and waits for its answer, which kiro-cli sends at the
// redirected turn's end, then for the chat's lane to fold every frame before it: the child's acceptance rides the lane
// and the answer does not, and the caller decides from that acceptance.
func (rt *Runtime) writeSubagentPrompt(chatID marotte.ChatID, sb *sharedBridge, session, text string) error {
	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	var seq uint64
	err := sb.use(withSubagentRedirect(ctx, marotte.SessionID(session)), func(ctx context.Context, s engineSession) error {
		// The child's words commit nothing of the chat's own turn.
		var perr error
		_, seq, perr = s.PromptAt(ctx, map[string]any{
			marotte.KeySessionID: session,
			marotte.KeyPrompt:    []map[string]string{{"type": marotte.ContentTypeText, "text": text}},
		}, nil)
		return perr
	})
	rt.coord.turns.awaitPosition(ctx, chatID, seq)
	return err
}

// handleSubagentCancel stops a working child's turn: its open asks are answered cancelled, then session/cancel names
// the child on the chat's session. kiro-cli ends a child's job at a redirect while the child runs on, so the job's
// cancel cannot stop that turn. 202 once written; the turn's end arrives in the child's log. 404 for a child the chat
// does not record, 409 for one no longer working, 503 with the chat's session closed.
func (rt *Runtime) handleSubagentCancel(w http.ResponseWriter, r *http.Request) {
	chatID, session, ok := subagentTarget(w, r)
	if !ok {
		return
	}
	if !rt.translator.IsSubagent(chatID, session) {
		httpreply.NotFound(w, subagentNotFound)
		return
	}
	if !rt.subagents.working(chatID, session) {
		httpreply.Conflict(w, "This sub-agent has finished.")
		return
	}
	sb := rt.coord.bridgeFor(chatID)
	if sb == nil || !sb.hasSession() {
		writeSubagentSessionClosed(w)
		return
	}
	ctx := durable.Context(r.Context())
	for _, ref := range rt.bus.pendingPerms.sessionAskRefs(chatID, session) {
		if err := rt.bus.cancelAsk(ctx, chatID, ref); err != nil {
			writeSubagentCancelError(w, chatID, session, err)
			return
		}
	}
	if err := sb.Notify(ctx, marotte.MethodCancel, map[string]any{marotte.KeySessionID: session}); err != nil {
		writeSubagentCancelError(w, chatID, session, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func writeSubagentCancelError(w http.ResponseWriter, chatID marotte.ChatID, session string, err error) {
	if errors.Is(err, marotte.ErrSessionClosed) || errors.Is(err, marotte.ErrBridgeExited) {
		writeSubagentSessionClosed(w)
		return
	}
	slog.Warn("sub-agent stop failed", "chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("kiro-cli did not take the stop."))
}

func writeSubagentSessionClosed(w http.ResponseWriter) {
	httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable,
		httpreply.ErrorJSON("The chat's session is not open, so its sub-agent cannot be reached."))
}

func writeSubagentPromptError(w http.ResponseWriter, chatID marotte.ChatID, session string, err error) {
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok {
		httpreply.Conflict(w, rpcerr.Text(rpc))
		return
	}
	if errors.Is(err, marotte.ErrSessionClosed) || errors.Is(err, marotte.ErrBridgeExited) {
		writeSubagentSessionClosed(w)
		return
	}
	slog.Warn("sub-agent redirect failed", "chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("kiro-cli did not take the message."))
}
