package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/translate"
)

// attachEngineLane starts generation gen's engine-lane consumer before Start writes initialize: KAS asks for the
// sign-in around initialize, and an unanswered ask holds the next session door. It lives as long as the engine, which
// Shutdown stops before it joins the lanes.
func (rt *Runtime) attachEngineLane(h engineHandle, gen uint64) {
	// Before the engine can ask: its sign-in state in memory dies with the previous engine, as KAS's own does.
	rt.inbound.secrets.Load().BeginGeneration(gen)
	rt.signin.engineAttached(gen)
	rt.hookTriggers.newGeneration()
	rt.subagents.endGeneration(rt.lifecycle.shutdownCtx)
	rt.lifecycle.goLaneUnlessDraining(func() {
		lane := laneRef{gen: gen}
		for n := range h.EngineNotifCh() {
			rt.engineFrame(h, n.Msg)
			rt.runs.mutations.observeFrame(lane, n.Seq, frameWorkflow(n.Msg, rt.router.StepRun))
			rt.runs.stepReplays.settleConsumed(drainPoint{gen: gen, seq: n.Seq}, false)
		}
		rt.runs.stepReplays.settleConsumed(drainPoint{gen: gen}, true)
	})
}

// unownedSessionFrame counts a session frame nothing owns and names its session once per run of them: at Debug for a
// session marotte closed itself, whose last frames kiro-cli can send after the close.
func (rt *Runtime) unownedSessionFrame(h engineHandle, msg *marotte.RPCResponse) {
	obs.UnownedSessionFrame()
	sid := sessionIDOfParams(msg.Params)
	if rt.unowned.swap(sid) == sid {
		return
	}
	level := slog.LevelWarn
	if h.Closed(sid) {
		level = slog.LevelDebug
	}
	slog.Log(rt.lifecycle.shutdownCtx, level, "engine: dropped a frame for a session no chat, step or sub-agent owns",
		"method", logsafe.Field(msg.Method), "session_id", logsafe.Field(string(sid)))
}

type lastUnowned struct {
	sid marotte.SessionID
	mu  sync.Mutex
}

// swap records sid and returns the session recorded before it.
func (l *lastUnowned) swap(sid marotte.SessionID) marotte.SessionID {
	l.mu.Lock()
	defer l.mu.Unlock()
	prev := l.sid
	l.sid = sid
	return prev
}

// engineFrame handles one engine-lane frame. Every request is answered exactly once. A row that does I/O or waits runs
// on a tracked goroutine, so none blocks the consumer, but for two: a sign-in ask once Shutdown has begun, answered in
// place after a vault lookup drainAnswerBound bounds, and a closed chat's sub-agent frame, whose store write
// fileClosedChild makes in place so the child's log keeps arrival order. A connection-level request is answered on h
// before any peer hold: its answer belongs to h's generation, and a chat lane routes neither the host callback nor
// openExternalUrl.
func (rt *Runtime) engineFrame(h engineHandle, msg *marotte.RPCResponse) {
	if msg == nil {
		return
	}
	isRequest := msg.ID != nil && msg.Method != ""
	if isRequest && rt.answerConnectionRequest(h, msg) {
		return
	}
	if rt.peerHeld(h, msg) || !isRequest && rt.fileClosedChild(msg) {
		return
	}
	if msg.Method == methodKiroSessionNotify && rt.hostPeerTarget(h, msg) {
		return
	}
	if isRequest {
		rt.engineRequest(h, msg)
		return
	}
	rt.engineNotification(h, msg)
}

// A peer message (KAS's send_message between two chats, `sender: "peer"`) to a chat marotte holds no session for
// is delivered all the same: KAS loads the target on demand and runs the turn it wakes inside the engine, so the
// notify and that turn's frames reach the engine lane. hostPeerTarget makes the target's chat resident and replays
// on its lane what the hold kept meanwhile. A local child's task arrives the same way, before any chat records the
// child (local_child.go).
type peerHolds struct {
	by map[marotte.SessionID]*peerHold
	mu sync.Mutex
}

// peerHold is one target session's frames, oldest first. chat is set once the chat is resident, after which a frame
// still queued on the engine lane goes to the chat's attachment of that session current at delivery: a reattachment
// on a later engine reuses the session id.
type peerHold struct {
	chat   marotte.ChatID
	frames []heldFrame
}

// heldFrame is a held frame with the engine it arrived on, the only one that can answer it.
type heldFrame struct {
	from engineHandle
	msg  *marotte.RPCResponse
}

// peerHoldCap bounds one hold; a frame past it takes the engine lane's own answer, as with no hold.
const peerHoldCap = 1024

// begin opens session's hold with the notify, false when one is already open (the notify then joins it).
func (p *peerHolds) begin(session marotte.SessionID, f heldFrame) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if h, ok := p.by[session]; ok {
		if h.chat == "" && len(h.frames) < peerHoldCap {
			h.frames = append(h.frames, f)
		}
		return false
	}
	if p.by == nil {
		p.by = make(map[marotte.SessionID]*peerHold)
	}
	p.by[session] = &peerHold{frames: []heldFrame{f}}
	return true
}

// take holds f when session's hold is still waiting, or answers the chat a settled hold forwards it to.
func (p *peerHolds) take(session marotte.SessionID, f heldFrame) (chat marotte.ChatID, held bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cur, ok := p.by[session]
	switch {
	case !ok:
		return "", false
	case cur.chat != "":
		return cur.chat, true
	case len(cur.frames) >= peerHoldCap:
		return "", false
	}
	cur.frames = append(cur.frames, f)
	return "", true
}

// drain hands back the frames held so far; once none are left the hold forwards to chat.
func (p *peerHolds) drain(session marotte.SessionID, chat marotte.ChatID) []heldFrame {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.by[session]
	if h == nil {
		return nil
	}
	frames := h.frames
	h.frames = nil
	if len(frames) == 0 {
		h.chat = chat
	}
	return frames
}

// drop closes session's hold and hands back what it kept.
func (p *peerHolds) drop(session marotte.SessionID) []heldFrame {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.by[session]
	delete(p.by, session)
	if h == nil {
		return nil
	}
	return h.frames
}

func (p *peerHolds) empty() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.by) == 0
}

// peerHeld takes a frame for a session a peer hold covers: kept while its chat is made resident, then handed to the
// chat's lane until the chat closes that session.
func (rt *Runtime) peerHeld(h engineHandle, msg *marotte.RPCResponse) bool {
	if rt.peerHolds.empty() {
		return false
	}
	session := sessionIDOfParams(msg.Params)
	if session == "" {
		return false
	}
	f := heldFrame{from: h, msg: msg}
	chat, held := rt.peerHolds.take(session, f)
	if !held || chat == "" {
		return held
	}
	sb := rt.bridge.mgr.get(chat)
	if sb == nil || sb.SessionID() != session {
		rt.peerHolds.drop(session)
		return false
	}
	rt.deliverHeld(chat, sb.responder(), f)
	return true
}

// deliverHeld hands f to chatID's attachment origin when origin's engine generation sent it. Another
// generation's request is answered on its own engine as an unknown session's, since origin's answer would settle a
// request of origin's numbering; its notification is dropped, since a turn_end would close the turn origin's
// generation opened, and that generation's session/load replays the history the chat keeps.
func (rt *Runtime) deliverHeld(chatID marotte.ChatID, origin acpResponder, f heldFrame) {
	if g, ok := origin.(generationOrigin); !ok || g.Generation() != f.from.Generation() {
		if f.msg.ID != nil && f.msg.Method != "" {
			rt.answerUnknownSession(f.from, f.msg)
		}
		return
	}
	rt.translateACPEvent(chatID, origin, f.msg)
}

// hostPeerTarget opens a hold for a peer notify whose target no resident chat holds and makes that chat resident on
// a tracked goroutine, reporting whether the frame was taken.
func (rt *Runtime) hostPeerTarget(h engineHandle, msg *marotte.RPCResponse) bool {
	var p struct {
		SessionID marotte.SessionID `json:"sessionId"`
		Sender    string            `json:"sender"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || p.Sender != "peer" || p.SessionID == "" {
		return false
	}
	if _, resident := rt.coord.ChatForACPSession(string(p.SessionID)); resident {
		return false
	}
	if rt.peerHolds.begin(p.SessionID, heldFrame{from: h, msg: msg}) {
		rt.lifecycle.inflight.spawn(func() { rt.residePeerTarget(p.SessionID) })
	}
	return true
}

// residePeerTarget opens the chat that records session and replays the held frames on its lane, in order. A chat
// that cannot be opened on that session drops them: each held request is answered on its engine as an unknown
// session's.
func (rt *Runtime) residePeerTarget(session marotte.SessionID) {
	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	chatID, sb, release, err := rt.peerTargetChat(ctx, session)
	if errors.Is(err, errPeerTargetUnknown) {
		release()
		chatID, sb, release, err = rt.awaitLocalChild(ctx, session)
	}
	defer release()
	if err != nil {
		slog.Warn("engine: a chat another chat messaged could not be opened, so the turn the message woke is not shown",
			"session_id", logsafe.Field(string(session)), "error", err)
		for _, f := range rt.peerHolds.drop(session) {
			if f.msg.ID != nil && f.msg.Method != "" {
				rt.answerUnknownSession(f.from, f.msg)
			}
		}
		return
	}
	origin := sb.responder()
	for frames := rt.peerHolds.drain(session, chatID); len(frames) > 0; frames = rt.peerHolds.drain(session, chatID) {
		for _, f := range frames {
			rt.deliverHeld(chatID, origin, f)
		}
	}
}

// peerTargetChat opens the chat whose record names session, which must come up on that session: openBridge can
// fall back to a new one, and a chat that moved past it no longer owns the woken turn.
func (rt *Runtime) peerTargetChat(
	ctx context.Context, session marotte.SessionID,
) (chatID marotte.ChatID, sb *sharedBridge, release func(), err error) {
	chatID, _ = rt.runs.chatForSession(ctx, string(session))
	if chatID == "" {
		return "", nil, func() {}, errPeerTargetUnknown
	}
	sb, release, err = rt.coord.openBridge(ctx, chatID, "")
	if err != nil {
		return "", nil, release, err
	}
	if got := sb.SessionID(); got != session {
		release()
		return "", nil, func() {}, fmt.Errorf("%w: chat %s opened on session %s", errPeerTargetMoved, chatID, got)
	}
	return chatID, sb, release, nil
}

var (
	errPeerTargetUnknown = errors.New("no chat records the session")
	errPeerTargetMoved   = errors.New("the chat is no longer on the session the message reached")
)

// engineRequest answers a request no session lane or peer hold took and engineFrame did not answer as a
// connection-level one: a resumed run's step request, or one naming a session marotte does not hold.
func (rt *Runtime) engineRequest(h engineHandle, msg *marotte.RPCResponse) {
	if wf, ok := rt.router.StepRun(sessionIDOfParams(msg.Params)); ok {
		if _, leased := rt.runs.lease(wf); leased {
			rt.lifecycle.inflight.spawn(func() { rt.heldStepRequest(h, wf, msg) })
			return
		}
	} else if _, child := rt.router.childParent(sessionIDOfParams(msg.Params)); !child {
		obs.UnownedSessionFrame()
	}
	rt.answerUnknownSession(h, msg)
}

// connectionOrigin is a lane a connection-level request arrives on: an engine or one of its sessions.
type connectionOrigin interface {
	acpResponder
	generationOrigin
}

// answerConnectionRequest answers the rows any session's lane shares with the engine lane (the declared host
// callback, secrets, the shell type, an external URL), reporting whether msg was one.
func (rt *Runtime) answerConnectionRequest(origin connectionOrigin, msg *marotte.RPCResponse) bool {
	if answer, ok := rt.signin.hostCallback(origin.Generation(), msg.Method); ok {
		id := *msg.ID
		if !rt.lifecycle.goUnlessDraining(func() { rt.answerHostCallback(origin, id, answer) }) {
			rt.answerDrainingHostCallback(origin, id, answer)
		}
		return true
	}
	switch msg.Method {
	case methodKiroSecretGet, methodKiroSecretStore, methodKiroSecretDelete:
		rt.answerUnlessDraining(origin, msg, func() {
			ctx, cancel := rt.lifecycle.derivedContext()
			defer cancel()
			rt.inbound.handleKiroSecretRequest(ctx, "", origin, msg)
		})
		return true
	case methodKiroOpenExternalURL:
		rt.answerUnlessDraining(origin, msg, func() {
			ctx, cancel := rt.lifecycle.derivedContext()
			defer cancel()
			rt.inbound.respondKiroOpenExternalURL(ctx, origin, msg)
		})
		return true
	case methodKiroShellType:
		_ = origin.Respond(rt.lifecycle.shutdownCtx, *msg.ID, kiroShellTypeResult(), nil)
		return true
	}
	return false
}

// answerUnlessDraining runs answer, which answers msg, on inflight; once Shutdown has begun msg is answered at once
// as an unknown session's. A session's frame pump calls it unjoined by Shutdown, so an ungated inflight.spawn could
// race Shutdown's Wait.
func (rt *Runtime) answerUnlessDraining(origin acpResponder, msg *marotte.RPCResponse, answer func()) {
	if !rt.lifecycle.goUnlessDraining(answer) {
		rt.answerUnknownSession(origin, msg)
	}
}

// answerHostCallback answers one host callback; the vault bounds its own answer (signin.Vault.Answer). A refusal
// waits in Runs.pauseBeforeRefusal and, when the gate is open, is asked once more: a refusal while the gate stays
// open has no run pause to wait for. A replaced engine's refusal pauses nothing, since no run waits on its answer.
func (rt *Runtime) answerHostCallback(origin acpResponder, id int64, answer hostAnswer) {
	ctx := rt.lifecycle.shutdownCtx
	rep := answer(ctx)
	for rep.Err != nil && !rep.Replaced && rt.runs.pauseBeforeRefusal(ctx) {
		if rep = answer(ctx); rep.Err != nil && rt.runs.gateOpen() {
			break
		}
	}
	respondHostCallback(ctx, origin, id, rep)
}

// drainAnswerBound bounds the vault lookup of a host callback answered once Shutdown has begun, on the frame pump's
// own goroutine: a served credential is immediate, and a renewal is cut short, answered as the vault's unreachable
// refusal, rather than holding the pump through the engine's stop. The answer's write has the engine's own bound.
const drainAnswerBound = 2 * time.Second

// answerDrainingHostCallback answers a host callback once Shutdown has begun with the vault's own answer, waiting for
// no pause: an unknown session's refusal would fail the asking step for good (run_gate.go's var block), where a served
// credential lets the engine's stop leave the step to the next boot's heal.
func (rt *Runtime) answerDrainingHostCallback(origin acpResponder, id int64, answer hostAnswer) {
	ctx, cancel := context.WithTimeout(rt.lifecycle.shutdownCtx, drainAnswerBound)
	rep := answer(ctx)
	cancel()
	respondHostCallback(rt.lifecycle.shutdownCtx, origin, id, rep)
}

func respondHostCallback(ctx context.Context, origin acpResponder, id int64, rep signin.Reply) {
	var err error
	if rep.Err != nil {
		err = rep.Err
	}
	if wErr := origin.Respond(ctx, id, rep.Result, err); wErr != nil {
		slog.Warn("engine: the sign-in answer could not be written", "error", wErr)
	}
}

// heldStepRequest makes a resumed run's owner resident, then hands it the request its step sent before the owner
// was (deliverHeld: an owner resident on another engine generation does not answer it); a failed residency answers
// it as an unknown session's.
func (rt *Runtime) heldStepRequest(h engineHandle, workflowID string, msg *marotte.RPCResponse) {
	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	host, release, err := rt.runs.ensureResident(asAutomaticVerb(ctx), workflowID)
	defer release()
	if err != nil {
		slog.Warn("engine: a resumed run's launching session could not be made resident to answer its step",
			"workflow_id", workflowID, "method", msg.Method, "error", err)
		rt.answerUnknownSession(h, msg)
		return
	}
	rt.deliverHeld(host.chatID, host.sb.responder(), heldFrame{from: h, msg: msg})
}

// answerUnknownSession is the one answer for a request whose session marotte does not hold. A permission is answered
// cancelled, never an error: KAS fails open on a thrown permission.
func (rt *Runtime) answerUnknownSession(origin acpResponder, msg *marotte.RPCResponse) {
	ctx := rt.lifecycle.shutdownCtx
	id := *msg.ID
	if msg.Method == marotte.MethodRequestPermission {
		slog.Warn("engine: refusing a permission request for a session marotte does not hold",
			"session_id", logsafe.Field(string(sessionIDOfParams(msg.Params))))
		_ = origin.Respond(ctx, id, marotte.PermissionOutcomeCancelled(), nil)
		return
	}
	slog.Warn("engine: refusing a request for a session marotte does not hold", "method", logsafe.Field(msg.Method),
		"session_id", logsafe.Field(string(sessionIDOfParams(msg.Params))))
	_ = origin.Respond(ctx, id, nil, &marotte.RPCError{
		Code: marotte.RPCCodeMethodNotFound, Message: "no marotte session takes this request: " + msg.Method,
	})
}

// engineNotification dispatches a notification no session lane took: workspace state, agent load errors, knowledge
// indexing, a step replay's frames, and the lifecycle and step frames of a run whose owner is not resident. h is the
// engine that sent it.
func (rt *Runtime) engineNotification(h engineHandle, msg *marotte.RPCResponse) {
	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	if rt.dispatchWorkspace(ctx, "", h, msg) {
		return
	}
	switch msg.Method {
	case methodV3CustomAgentConfigErr, methodV3CustomAgentNotFound:
		rt.standing.noteAgentFrame(msg)
		return
	case methodKiroMCPOAuthCompleted:
		var p struct {
			Server  string `json:"serverName"`
			FlowID  string `json:"oauthFlowId"`
			Success bool   `json:"success"`
		}
		if json.Unmarshal(msg.Params, &p) == nil {
			rt.mcpRegistry.endLazySignIn(ctx, p.FlowID, p.Server, p.Success)
		}
		return
	case methodKiroKnowledgeIndexingStarted, methodKiroKnowledgeIndexingCompleted, methodKiroSessionNotify:
		if fn, ok := rt.chatHandlers[msg.Method]; ok {
			fn(ctx, "", msg)
		}
		return
	case marotte.MethodSessionUpdate:
		rt.engineSessionUpdate(ctx, h, msg)
		return
	}
	if strings.HasPrefix(msg.Method, workflowMethodPrefix) {
		if fn, ok := rt.chatHandlers[msg.Method]; ok {
			fn(ctx, "", msg)
		}
		return
	}
	if _, ok := rt.noopMethods[msg.Method]; ok {
		return
	}
	if strings.HasPrefix(msg.Method, "_kiro/") {
		slog.Debug("engine lane: unhandled kiro extension", "method", msg.Method)
	}
}

// engineSessionUpdate takes a step's session/update: a replay frame to its transcript read, a live one to its run's
// record when the run's owner is not resident.
func (rt *Runtime) engineSessionUpdate(ctx context.Context, h engineHandle, msg *marotte.RPCResponse) {
	env, base, ok := translate.DecodeSessionUpdate(msg.Params)
	if !ok {
		return
	}
	if base.Meta.Kiro.Replay {
		if !rt.runs.stepReplays.ingest(env.SessionID, base.Kind, env.Update) {
			slog.Debug("engine lane: dropping a replayed frame no read is open for", "session_id", logsafe.Field(env.SessionID))
		}
		return
	}
	sid := marotte.SessionID(env.SessionID)
	if wf, ok := rt.router.StepRun(sid); ok {
		rt.handleRunStepFrame(ctx, wf, msg)
		return
	}
	if _, child := rt.router.childParent(sid); !child {
		rt.unownedSessionFrame(h, msg)
	}
}

// answerDetached answers each request a session lane held when it overflowed, exactly once, as a request for a
// session marotte no longer holds would be answered.
func (rt *Runtime) answerDetached(h engineHandle, d bridge.DetachedSession) {
	for _, req := range d.Requests {
		if req.Method == marotte.MethodRequestPermission {
			_ = h.Respond(rt.lifecycle.shutdownCtx, *req.ID, marotte.PermissionOutcomeCancelled(), nil)
			continue
		}
		_ = h.Respond(rt.lifecycle.shutdownCtx, *req.ID, nil, &marotte.RPCError{
			Code:    marotte.RPCCodeInternal,
			Message: "marotte dropped this chat's session because it stopped reading; send the message again",
		})
	}
	slog.Error("a chat stopped reading its frames; its session was closed",
		"session_id", d.SessionID, "requests_answered", len(d.Requests), "notifications_dropped", d.DroppedNotifications)
}

// observerForward consumes an observer pass's frames: its requests as the engine lane answers an unknown session's
// (it runs no tools), its workspace notifications through the one table, its MCP status's organization sign-in
// (never a view: the pass's session is no chat's), and its own command list as the slash menu's seed. The loop is on inflight until the pass's stream ends, past the pass's return, so a drain of inflight
// covers every frame the pass's session delivered; once Shutdown has begun the pass is refused.
func (rt *Runtime) observerForward(s engineSession) error {
	started := rt.lifecycle.goUnlessDraining(func() {
		ctx, cancel := rt.lifecycle.derivedContext()
		defer cancel()
		for n := range s.NotifCh() {
			msg := n.Msg
			switch {
			case msg == nil:
			case msg.ID != nil && msg.Method != "":
				if !rt.answerConnectionRequest(s, msg) {
					rt.answerUnknownSession(s, msg)
				}
			case rt.dispatchWorkspace(ctx, "", s, msg):
			case msg.Method == methodV3MCPStatus:
				rt.mcpRegistry.observeIdentityProvider(msg)
			case msg.Method == marotte.MethodSessionUpdate:
				rt.observerUpdate(msg)
			}
		}
	})
	if !started {
		return errRuntimeDraining
	}
	return nil
}

func (rt *Runtime) observerUpdate(msg *marotte.RPCResponse) {
	env, base, ok := translate.DecodeSessionUpdate(msg.Params)
	if ok && base.Kind == marotte.ACPUpdateAvailableCommands {
		rt.applySlashCommands(env.Update)
	}
}

// observe runs fn on an observer pass carrying the profile's current presets and additional directories
// (engineOwner.observe).
func (rt *Runtime) observe(ctx context.Context, fn func(ctx context.Context, s engineSession) error) error {
	return rt.observeFoldersAttached(ctx, nil, rt.observerForward, fn)
}

// observeFoldersAttached is observe whose pass also opens on each of extra that is neither the work dir nor already
// among the additional directories, and whose frames attach consumes instead of observerForward.
func (rt *Runtime) observeFoldersAttached(
	ctx context.Context, extra []string, attach func(engineSession) error, fn func(ctx context.Context, s engineSession) error,
) error {
	s := rt.readSessionSettings()
	dirs := slices.Clone(s.AdditionalDirectories)
	work := filepath.Clean(rt.lifecycle.workDir)
	for _, d := range extra {
		if d != work && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	door := &marotte.SessionOpts{Presets: s.Presets, AdditionalDirectories: dirs}
	return rt.engine.observe(ctx, door, attach, fn)
}

// sessionIDOfParams is a frame's params.sessionId, "" when absent.
func sessionIDOfParams(params json.RawMessage) marotte.SessionID {
	var p struct {
		SessionID marotte.SessionID `json:"sessionId"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil {
		return ""
	}
	return p.SessionID
}
