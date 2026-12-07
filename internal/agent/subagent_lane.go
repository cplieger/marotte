package agent

// Sub-agent sessions (kiro-cli's subagentSessions): a child session marotte never opened sends its frames and asks on
// the engine lane, and the parent chat takes them. The child's job/update rides the parent's lane, so a child frame
// can beat it there; such a frame is held briefly (subagentHolds) and handed over once the child is known.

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
	"github.com/cplieger/marotte/internal/turnlog"
)

var _ translate.SubagentAppender = (*subagentLogs)(nil)

// subagentStore is the chat store's sub-agent logs (chatRecords).
type subagentStore interface {
	SubagentLog(ctx context.Context, chatID marotte.ChatID, session string) (*chat.EntryLog, error)
}

type subagentKey struct {
	chat    marotte.ChatID
	session string
}

// subagentLogs holds each child's open turn and the words its next turn runs on. Its mutex serializes a child's
// turn opens and closes with the log writes they make.
type subagentLogs struct {
	store  subagentStore
	bus    translate.Broadcaster
	open   map[subagentKey]*turnlog.Turn
	staged map[subagentKey]*marotte.EntryPrompt
	mu     sync.Mutex
}

func newSubagentLogs(store subagentStore, bus translate.Broadcaster) *subagentLogs {
	return &subagentLogs{
		store: store, bus: bus,
		open: make(map[subagentKey]*turnlog.Turn), staged: make(map[subagentKey]*marotte.EntryPrompt),
	}
}

func (l *subagentLogs) moved(ctx context.Context, chatID marotte.ChatID, session string) {
	l.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventSubagentLog, chatID, marotte.SubagentLogPayload{Session: session}))
}

func (l *subagentLogs) SubagentFoldTarget(ctx context.Context, chatID marotte.ChatID, session string) (*turnlog.Turn, bool) {
	k := subagentKey{chatID, session}
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.open[k]; t != nil {
		return t, true
	}
	log, err := l.store.SubagentLog(ctx, chatID, session)
	if err == nil {
		var e *marotte.Entry
		e, err = log.OpenTurn(ctx, &chat.TurnSpec{Prompt: l.staged[k], Source: marotte.TurnOpenNameWireTurnStart, SessionID: session})
		if err == nil {
			delete(l.staged, k)
			t := turnlog.Open(e.ID, log)
			l.open[k] = t
			l.moved(ctx, chatID, session)
			return t, true
		}
	}
	slog.Warn("sub-agent log: a turn could not be opened; the frame is dropped",
		"chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
	return nil, false
}

func (l *subagentLogs) SubagentOpenTurn(chatID marotte.ChatID, session string) (*turnlog.Turn, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.open[subagentKey{chatID, session}]
	return t, t != nil
}

func (l *subagentLogs) SubagentTurnEnd(ctx context.Context, chatID marotte.ChatID, session string, c marotte.TurnConclusion) {
	k := subagentKey{chatID, session}
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.open[k]
	if t == nil {
		return
	}
	delete(l.open, k)
	if _, err := t.Close(ctx, c); err != nil {
		slog.Warn("sub-agent log: closing a turn", "chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
	}
	l.moved(ctx, chatID, session)
}

func (l *subagentLogs) SubagentStage(chatID marotte.ChatID, session string, p *marotte.EntryPrompt) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.staged[subagentKey{chatID, session}] = p
}

// openEntries is the child's open turn's open entries, nil with none.
func (l *subagentLogs) openEntries(chatID marotte.ChatID, session string) []marotte.OpenEntry {
	if t, ok := l.SubagentOpenTurn(chatID, session); ok {
		return t.OpenEntries()
	}
	return nil
}

// forgetChat drops a deleted chat's open child turns; their logs went with the chat.
func (l *subagentLogs) forgetChat(chatID marotte.ChatID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range l.open {
		if k.chat == chatID {
			delete(l.open, k)
		}
	}
	for k := range l.staged {
		if k.chat == chatID {
			delete(l.staged, k)
		}
	}
}

// jobEndConclusion closes a child's turn its turn_end never closed, from its job's end.
func jobEndConclusion(state marotte.BackgroundJobState) marotte.TurnConclusion {
	switch state {
	case marotte.BackgroundJobCompleted:
		return marotte.ConcludeStopReason(marotte.StopReasonEndTurn)
	case marotte.BackgroundJobCancelled:
		return marotte.ConcludeStopReason(marotte.StopReasonCancelled)
	}
	return marotte.ConcludeStopReason(marotte.StopReasonInterrupted)
}

// Bounds of the hold: KAS sends the job update before it opens the child (moveToJob, then open), so the gap is two
// lanes' scheduling; a frame still unclaimed at the bound takes the engine lane's own path.
const (
	subagentHoldFor      = 2 * time.Second
	subagentHoldCap      = 256
	subagentHoldSessions = 16
)

type subagentHold struct {
	timer    *time.Timer
	frames   []heldFrame
	draining bool
}

// subagentHolds is each unknown session's held frames, oldest first.
type subagentHolds struct {
	by map[marotte.SessionID]*subagentHold
	mu sync.Mutex
}

// join appends f to session's open hold, false when none is open or it is full.
func (p *subagentHolds) join(session marotte.SessionID, f heldFrame) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.by[session]
	if h == nil || len(h.frames) >= subagentHoldCap {
		return false
	}
	h.frames = append(h.frames, f)
	return true
}

// begin opens session's hold with f, false at the session bound; expire runs at the time bound.
func (p *subagentHolds) begin(session marotte.SessionID, f heldFrame, expire func()) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.by == nil {
		p.by = make(map[marotte.SessionID]*subagentHold)
	}
	if _, ok := p.by[session]; ok || len(p.by) >= subagentHoldSessions {
		return false
	}
	p.by[session] = &subagentHold{frames: []heldFrame{f}, timer: time.AfterFunc(subagentHoldFor, expire)}
	return true
}

// next hands the first drainer the frames held so far, closing the hold once none are left; a second drainer gets
// nothing while the first runs, so the frames keep their order.
func (p *subagentHolds) next(session marotte.SessionID, first bool) []heldFrame {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.by[session]
	if h == nil || (first && h.draining) {
		return nil
	}
	h.draining = true
	h.timer.Stop()
	frames := h.frames
	h.frames = nil
	if len(frames) == 0 {
		delete(p.by, session)
	}
	return frames
}

// subagentFrame takes an engine-lane frame of a child session: handed to its parent chat when the child is known,
// held while it may be one. False leaves the frame to the engine lane.
func (rt *Runtime) subagentFrame(h engineHandle, msg *marotte.RPCResponse) bool {
	session := sessionIDOfParams(msg.Params)
	if session == "" {
		return false
	}
	f := heldFrame{from: h, msg: msg}
	if rt.subagentHolds.join(session, f) {
		return true
	}
	if rt.toParent(session, f) {
		return true
	}
	if !subagentHoldable(msg) {
		return false
	}
	if _, step := rt.router.StepRun(session); step {
		return false
	}
	return rt.subagentHolds.begin(session, f, func() { rt.releaseSubagentHold(session) })
}

// subagentHoldable is a frame a child sends before its job update can register it: its live content and its asks.
func subagentHoldable(msg *marotte.RPCResponse) bool {
	switch msg.Method {
	case marotte.MethodRequestPermission, marotte.MethodElicitationCreate, marotte.MethodKiroUserInput:
		return msg.ID != nil
	case marotte.MethodSessionUpdate:
		_, base, ok := translate.DecodeSessionUpdate(msg.Params)
		return ok && !base.Meta.Kiro.Replay
	}
	return false
}

// toParent delivers f on the parent chat's lane when session is a known child whose parent chat is resident.
func (rt *Runtime) toParent(session marotte.SessionID, f heldFrame) bool {
	child, ok := rt.translator.SubagentChildOf(session)
	if !ok {
		return false
	}
	sb := rt.bridge.mgr.get(child.Chat)
	if sb == nil {
		return false
	}
	rt.deliverHeld(child.Chat, sb.responder(), f)
	return true
}

// releaseSubagentHold hands session's held frames to its parent chat, or, while the child is still unknown, back to
// the engine lane's own answer.
func (rt *Runtime) releaseSubagentHold(session marotte.SessionID) {
	dropped := 0
	for frames := rt.subagentHolds.next(session, true); len(frames) > 0; frames = rt.subagentHolds.next(session, false) {
		for _, f := range frames {
			if rt.toParent(session, f) {
				continue
			}
			dropped++
			if f.msg.ID != nil && f.msg.Method != "" {
				rt.engineRequest(f.from, f.msg)
			}
		}
	}
	if dropped > 0 {
		slog.Warn("engine lane: frames of a session no chat owns were held for a sub-agent job and dropped",
			"session_id", logsafe.Field(string(session)), "frames", dropped)
	}
}

// subagentJobUpdate is the job/update handler: the translator registers or retires the child, then its held frames
// go to the chat, and an ended child's turn its turn_end never closed is closed.
func (rt *Runtime) subagentJobUpdate(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse) {
	rt.translator.HandleJobUpdate(ctx, chatID, msg)
	var p struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Status string `json:"status"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || p.Kind != "subagent" || p.ID == "" {
		return
	}
	state := translate.JobState(p.Status)
	if state == marotte.BackgroundJobRunning {
		rt.releaseSubagentHold(marotte.SessionID(p.ID))
		return
	}
	rt.subagentLogs.SubagentTurnEnd(ctx, chatID, p.ID, jobEndConclusion(state))
}

type subagentRedirectKey struct{}

// subagentRedirect is ctx carrying the child session a redirect prompts: a child is no run's step, so guardRunWork
// lets that one prompt through.
func subagentRedirect(ctx context.Context, session marotte.SessionID) context.Context {
	return context.WithValue(ctx, subagentRedirectKey{}, session)
}

func redirectsSubagent(ctx context.Context, target marotte.SessionID) bool {
	s, _ := ctx.Value(subagentRedirectKey{}).(marotte.SessionID)
	return s != "" && s == target
}

// subagentPromptWait is how long a redirect waits for kiro-cli to refuse it; past it the turn runs on.
const subagentPromptWait = 3 * time.Second

// maxSubagentPromptBytes bounds a redirect's text.
const maxSubagentPromptBytes = 64 << 10

func (rt *Runtime) registerSubagentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/chats/{id}/subagents/{session}", rt.handleSubagentLog)
	mux.HandleFunc("POST /api/chats/{id}/subagents/{session}/prompt", rt.handleSubagentPrompt)
}

// subagentTarget validates the path and answers the chat and child it names; false once it answered.
func (rt *Runtime) subagentTarget(w http.ResponseWriter, r *http.Request) (marotte.ChatID, string, bool) {
	id, session := r.PathValue("id"), r.PathValue("session")
	if !ids.ValidChatID(id) || !ids.ValidChatID(session) {
		httpreply.BadRequest(w, "The chat or sub-agent id is not valid.")
		return "", "", false
	}
	return marotte.ChatID(id), session, true
}

// handleSubagentLog answers a child's log under its chat: every entry, with its open turn's open entries.
func (rt *Runtime) handleSubagentLog(w http.ResponseWriter, r *http.Request) {
	chatID, session, ok := rt.subagentTarget(w, r)
	if !ok {
		return
	}
	entries, _, err := rt.chatStore.SubagentEntries(r.Context(), chatID, session)
	switch {
	case errors.Is(err, chat.ErrChatNotFound), errors.Is(err, chat.ErrTombstoned):
		httpreply.NotFound(w, "No such chat.")
		return
	case err != nil:
		slog.Warn("sub-agent log: read", "chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError, httpreply.ErrorJSON("The sub-agent's transcript could not be read."))
		return
	}
	out := marotte.SubagentTranscript{Session: session, Entries: entries, OpenEntries: rt.subagentLogs.openEntries(chatID, session)}
	if out.Entries == nil {
		out.Entries = []marotte.Entry{}
	}
	if out.OpenEntries == nil {
		out.OpenEntries = []marotte.OpenEntry{}
	}
	marotte.ServeToolEntries(out.Entries, nil)
	httpserver.WriteJSON(w, out)
}

// handleSubagentPrompt redirects a running child of the chat with the reader's words: kiro-cli stops the child's
// running turn and runs one on them. 202 once kiro-cli took it; 404 for a session that is not this chat's running
// child; 409 with kiro-cli's sentence when it refused; 503 with the chat's session closed.
func (rt *Runtime) handleSubagentPrompt(w http.ResponseWriter, r *http.Request) {
	chatID, session, ok := rt.subagentTarget(w, r)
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
	if child, known := rt.translator.SubagentChildOf(marotte.SessionID(session)); !known || child.Chat != chatID {
		httpreply.NotFound(w, "This sub-agent is not running in this chat.")
		return
	}
	sb := rt.coord.bridgeFor(chatID)
	if sb == nil || !sb.hasSession() {
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable,
			httpreply.ErrorJSON("The chat's session is not open, so its sub-agent cannot be reached."))
		return
	}
	rt.subagentLogs.SubagentStage(chatID, session, &marotte.EntryPrompt{ID: ids.New(16, ids.StdLower), Text: text})
	done := make(chan error, 1)
	started := rt.lifecycle.goUnlessDraining(func() {
		ctx, cancel := rt.lifecycle.derivedContext()
		defer cancel()
		ctx = subagentRedirect(ctx, marotte.SessionID(session))
		done <- sb.use(ctx, func(ctx context.Context, s engineSession) error {
			// The child's words commit nothing of the parent's turn, as a step's do (run_hosts.go).
			_, _, err := s.PromptAt(ctx, map[string]any{
				marotte.KeySessionID: session,
				"prompt":             []map[string]string{{"type": marotte.ContentTypeText, "text": text}},
			}, nil)
			return err
		})
	})
	if !started {
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSON("marotte is shutting down."))
		return
	}
	timer := time.NewTimer(subagentPromptWait)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			rt.answerSubagentPromptError(w, chatID, session, err)
			return
		}
	case <-timer.C:
	}
	w.WriteHeader(http.StatusAccepted)
}

func (rt *Runtime) answerSubagentPromptError(w http.ResponseWriter, chatID marotte.ChatID, session string, err error) {
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok {
		httpreply.Conflict(w, rpcerr.Text(rpc))
		return
	}
	if errors.Is(err, marotte.ErrSessionClosed) {
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable,
			httpreply.ErrorJSON("The chat's session is not open, so its sub-agent cannot be reached."))
		return
	}
	slog.Warn("sub-agent redirect failed", "chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("kiro-cli did not take the message."))
}
