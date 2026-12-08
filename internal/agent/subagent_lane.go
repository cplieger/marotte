package agent

// A sub-agent session's frames ride its chat's lane (engineRouter.children). A chat with no lane (not attached yet
// after an engine start, or closed while KAS still sends) leaves them to the engine lane, which holds them under the
// chat's session while the chat is made resident and then replays them there in arrival order, as a peer message's
// hold does. The child's routes read its log and redirect it.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/translate"
)

// The hold's bounds: a chat comes up within childHoldFor or its held frames are filed without it; a frame past the
// caps takes the engine lane's own answer.
const (
	childHoldFor     = 2 * time.Second
	childHoldCap     = 256
	childHoldParents = 16
)

// childHold is one chat session's held child frames, oldest first. chat is set once the chat is resident and the
// frames are replayed: a frame the engine lane still had queued then goes straight to the chat's lane. replaying is
// set by the first replay, after which the expiry leaves the hold alone, so no frame is filed beside the chat.
type childHold struct {
	chat      marotte.ChatID
	frames    []heldFrame
	id        uint64
	replaying bool
}

// childHolds is the held frames by the chat session their child's frames route to.
type childHolds struct {
	by   map[marotte.SessionID]*childHold
	next uint64
	mu   sync.Mutex
}

// take holds f under parent. opened is the id of the hold f opened (0 when it joined one); chatID is the resident chat
// a replayed hold forwards to; held is false past the caps.
func (c *childHolds) take(parent marotte.SessionID, f heldFrame) (opened uint64, chatID marotte.ChatID, held bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.by[parent]
	switch {
	case h == nil:
		if c.waitingLocked() >= childHoldParents {
			return 0, "", false
		}
		if c.by == nil {
			c.by = make(map[marotte.SessionID]*childHold)
		}
		c.next++
		c.by[parent] = &childHold{frames: []heldFrame{f}, id: c.next}
		return c.next, "", true
	case h.chat != "":
		return 0, h.chat, true
	case len(h.frames) >= childHoldCap:
		return 0, "", false
	}
	h.frames = append(h.frames, f)
	return 0, "", true
}

func (c *childHolds) waitingLocked() int {
	n := 0
	for _, h := range c.by {
		if h.chat == "" {
			n++
		}
	}
	return n
}

// drain hands back the frames held so far; once none are left the hold forwards to chatID. nil once the hold is gone.
func (c *childHolds) drain(parent marotte.SessionID, chatID marotte.ChatID) []heldFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.by[parent]
	if h == nil || h.chat != "" {
		return nil
	}
	h.replaying = true
	frames := h.frames
	h.frames = nil
	if len(frames) == 0 {
		h.chat = chatID
	}
	return frames
}

// drop closes parent's hold and hands back what it still kept; id, when not 0, drops only that hold and only while
// no replay has begun.
func (c *childHolds) drop(parent marotte.SessionID, id uint64) []heldFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.by[parent]
	if h == nil || id != 0 && (h.id != id || h.replaying) {
		return nil
	}
	delete(c.by, parent)
	return h.frames
}

// dropAll closes every hold and hands back what each still kept.
func (c *childHolds) dropAll() map[marotte.SessionID][]heldFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[marotte.SessionID][]heldFrame, len(c.by))
	for parent, h := range c.by {
		if len(h.frames) > 0 {
			out[parent] = h.frames
		}
	}
	c.by = nil
	return out
}

// childHeld takes an engine-lane frame of a chat's sub-agent, or a sub-agent job update of a chat session with no
// lane: held while the chat is made resident, then handed to the chat's lane. False leaves the frame to the engine
// lane.
func (rt *Runtime) childHeld(h engineHandle, msg *marotte.RPCResponse) bool {
	parent, ok := rt.childFrameParent(msg)
	if !ok {
		return false
	}
	f := heldFrame{from: h, msg: msg}
	opened, chatID, held := rt.childHolds.take(parent, f)
	switch {
	case !held:
		slog.Warn("engine: a sub-agent's frame came past its chat's hold; it takes the engine lane's own answer",
			"session_id", logsafe.Field(string(sessionIDOfParams(msg.Params))), "method", logsafe.Field(msg.Method))
		return false
	case chatID != "":
		if sb := rt.bridge.mgr.get(chatID); sb != nil && sb.SessionID() == parent {
			rt.deliverHeld(chatID, sb.responder(), f)
			return true
		}
		// The chat left that session since the replay: the next frame opens a new hold.
		rt.childHolds.drop(parent, 0)
		return rt.childHeld(h, msg)
	case opened != 0:
		rt.startChildHold(parent, opened)
	}
	return true
}

// childFrameParent is the chat session a child's frame routes to, or the parent session of a sub-agent job update.
// A replayed frame is history, never held.
func (rt *Runtime) childFrameParent(msg *marotte.RPCResponse) (marotte.SessionID, bool) {
	session := sessionIDOfParams(msg.Params)
	if session == "" {
		return "", false
	}
	if msg.Method == marotte.MethodSessionUpdate {
		if _, base, ok := translate.DecodeSessionUpdate(msg.Params); ok && base.Meta.Kiro.Replay {
			return "", false
		}
	}
	if parent, ok := rt.router.childParent(session); ok {
		return parent, true
	}
	if msg.Method != methodKiroJobUpdate {
		return "", false
	}
	var p struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || p.Kind != jobKindSubagent {
		return "", false
	}
	return session, true
}

// startChildHold makes the hold's chat resident and bounds the wait; once Shutdown has begun the frames are filed at
// once.
func (rt *Runtime) startChildHold(parent marotte.SessionID, id uint64) {
	if !rt.lifecycle.goUnlessDraining(func() { rt.resideChildParent(parent) }) {
		rt.fileUnhosted(parent, rt.childHolds.drop(parent, id))
		return
	}
	rt.lifecycle.afterUnlessDraining(childHoldFor, func() { rt.fileUnhosted(parent, rt.childHolds.drop(parent, id)) })
}

// resideChildParent opens the chat whose record names parent and replays the held frames on its lane, in order. A
// chat that cannot be opened on that session files them without it (fileUnhosted).
func (rt *Runtime) resideChildParent(parent marotte.SessionID) {
	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	chatID, sb, release, err := rt.peerTargetChat(ctx, parent)
	defer release()
	if err != nil {
		slog.Warn("engine: the chat a sub-agent's frames belong to could not be opened; they are filed in its log without it",
			"session_id", logsafe.Field(string(parent)), "error", err)
		rt.fileUnhosted(parent, rt.childHolds.drop(parent, 0))
		return
	}
	origin := sb.responder()
	for frames := rt.childHolds.drain(parent, chatID); len(frames) > 0; frames = rt.childHolds.drain(parent, chatID) {
		for _, f := range frames {
			rt.deliverHeld(chatID, origin, f)
		}
	}
}

// fileUnhosted files held frames whose chat did not come up: each request is answered as an unknown session's (a
// permission cancelled), and each notification goes to the translator for the chat, which needs no lane to file a
// child's frames in its log.
func (rt *Runtime) fileUnhosted(parent marotte.SessionID, frames []heldFrame) {
	if len(frames) == 0 {
		return
	}
	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	chatID, _ := rt.runs.chatForSession(ctx, string(parent))
	for _, f := range frames {
		switch {
		case f.msg.ID != nil && f.msg.Method != "":
			rt.answerUnknownSession(f.from, f.msg)
		case chatID != "":
			rt.translateACPEvent(chatID, nil, f.msg)
		}
	}
}

// drainChildHolds answers every held request at Shutdown, once the lanes and handlers are joined; the notifications
// are dropped, since the store's writes are cancelled by then.
func (rt *Runtime) drainChildHolds() {
	for parent, frames := range rt.childHolds.dropAll() {
		dropped := 0
		for _, f := range frames {
			if f.msg.ID != nil && f.msg.Method != "" {
				rt.answerUnknownSession(f.from, f.msg)
				continue
			}
			dropped++
		}
		if dropped > 0 {
			slog.Warn("shutdown: a sub-agent's held frames were not filed", "session_id", logsafe.Field(string(parent)), "frames", dropped)
		}
	}
}

// forgetChildHolds drops a deleted chat's holds, answering what they held.
func (rt *Runtime) forgetChildHolds(chain []string) {
	for _, id := range chain {
		for _, f := range rt.childHolds.drop(marotte.SessionID(id), 0) {
			if f.msg.ID != nil && f.msg.Method != "" {
				rt.answerUnknownSession(f.from, f.msg)
			}
		}
	}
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
}

// subagentTarget validates the path's chat and child ids; false once it answered.
func subagentTarget(w http.ResponseWriter, r *http.Request) (marotte.ChatID, string, bool) {
	id, session := r.PathValue("id"), r.PathValue("session")
	if !ids.ValidChatID(id) || !ids.ValidSessionID(session) {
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
	out := marotte.SubagentTranscript{Session: session, Entries: entries, OpenEntries: open}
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
// being taken, or kiro-cli's refusal in its words; 503 with the chat's session closed. Nothing reaches the child's
// log before kiro-cli takes the words (subagentLogs.SubagentAccepted).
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
		err := rt.writeSubagentPrompt(sb, session, text)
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
// redirected turn's end.
func (rt *Runtime) writeSubagentPrompt(sb *sharedBridge, session, text string) error {
	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	ctx = withSubagentRedirect(ctx, marotte.SessionID(session))
	return sb.use(ctx, func(ctx context.Context, s engineSession) error {
		// The child's words commit nothing of the chat's own turn.
		_, _, err := s.PromptAt(ctx, map[string]any{
			marotte.KeySessionID: session,
			marotte.KeyPrompt:    []map[string]string{{"type": marotte.ContentTypeText, "text": text}},
		}, nil)
		return err
	})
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
