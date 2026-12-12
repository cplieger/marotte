package agent

// Live MCP control over KAS's _kiro/mcp/*: a reconnect resets the server in the session its row represents
// (resolveServers), on the user's press or for each failed server before a scheduled or triggered run's host session
// opens; a sign-in resets it in the session waiting for one. KAS restarts no server itself, so marotte also resets one
// in its own session when a call finds its transport gone or a new session's first status inherits it failed.
// _kiro/mcp/toggle is not wired: it is a global notification with no serverName.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/translate"
)

const (
	// mcpReconnectTimeout bounds an engine that never answers resetServer (an engine call has no timeout). KAS itself
	// answers within 60 s whether or not the reset finished (kiro-cli 2.31.0 awaitBoundedReset), so the reply is
	// never the verdict: the server's state arrives on _kiro/mcp/status.
	mcpReconnectTimeout = 90 * time.Second
	// maxLaunchResets bounds the automatic resets of one server between connects, so a server that can never start
	// is not respawned at every scheduled fire.
	maxLaunchResets = 3
	// maxSessionAutoResets bounds one session's automatic resets of one server over the session's life, Kiro Crew's
	// MAX_ATTEMPTS: a server that crashes on a call goes connected, dead, reset, connected, so a count cleared at each
	// connect never ends that loop.
	maxSessionAutoResets = 3
)

// launchResetBound is how long a scheduled or triggered launch waits for its resets' answers, KAS's own answer
// ceiling. A var for tests.
var launchResetBound = 60 * time.Second

// keyServerName is the _kiro/mcp/* params key naming the server.
const keyServerName = "serverName"

const keyExitCode = "exitCode"

// keyStartOAuth asks resetServer for KAS's explicit sign-in: it discards the server's stored credentials, then
// waits on its redirect listener for the callback, the one attempt a pasted callback can complete.
const keyStartOAuth = "startOAuth"

// serverReachable reports whether live control may name this server: enabled in marotte's store,
// or reported running by KAS. A nil mcpConfig accepts any non-empty name.
func (reg *mcpRegistry) serverReachable(ctx context.Context, name string) bool {
	if name == "" {
		return false
	}
	if reg.config == nil {
		return true
	}
	if _, ok := reg.config.EnabledNames(ctx)[name]; ok {
		return true
	}
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	s, ok := reg.servers[name]
	return ok && s.State != mcpStateDisabled
}

var (
	// errMCPResetNoEngine is a reconnect asked while no engine is ready to take it.
	errMCPResetNoEngine = errors.New("the agent engine is not running")
	// errMCPResetNoSession is a reconnect of a server no live session binds: nothing holds an instance to reset,
	// and the next session that binds it connects it afresh.
	errMCPResetNoSession = errors.New("no live session binds the MCP server")
)

// reconnectServer resets name in the session its row represents (resetIn); errMCPResetNoSession when no view lists it.
func (reg *mcpRegistry) reconnectServer(ctx context.Context, name string) error {
	sid, ok := reg.actionSession(name)
	if !ok {
		return errMCPResetNoSession
	}
	return reg.resetIn(ctx, sid, name)
}

// resetIn sends _kiro/mcp/resetServer for name in sid: errMCPResetNoEngine while the engine is down,
// errMCPResetNoSession when KAS says sid does not declare it (McpServerNotDeclaredError), else the call's failure or
// refusal (logged).
func (reg *mcpRegistry) resetIn(ctx context.Context, sid marotte.SessionID, name string) error {
	h, release, ok := reg.engine.tryDoor()
	if !ok {
		return errMCPResetNoEngine
	}
	defer release()
	cctx, cancel := context.WithTimeout(ctx, mcpReconnectTimeout)
	defer cancel()
	_, err := h.Call(cctx, methodV3MCPResetServer, map[string]any{marotte.KeySessionID: sid, keyServerName: name})
	if m, ok := rpcerr.MappedOf(err); ok && m.ErrorType == rpcerr.McpServerNotDeclaredError {
		return fmt.Errorf("%w: %w", errMCPResetNoSession, err)
	}
	if err != nil {
		slog.Warn("mcp reconnect: the engine refused or did not answer the reset", rpcFailureAttrs(err, "server", name)...)
	}
	return err
}

type mcpReconnectReq struct {
	Server string `json:"server"`
}

// handleReconnect serves POST /api/mcp/reconnect {server}: 204 once the engine took the reset, 409 when no live
// session binds the server, 503 while no engine is running, 502 when it refused or did not answer.
func (reg *mcpRegistry) handleReconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	var body mcpReconnectReq
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if !reg.serverReachable(r.Context(), body.Server) {
		httpreply.NotFound(w, "unknown or disabled MCP server")
		return
	}
	reg.mu.Lock()
	delete(reg.launchResets, body.Server)
	for i := range reg.views {
		delete(reg.views[i].autoResets, body.Server)
	}
	reg.mu.Unlock()
	switch err := reg.reconnectServer(r.Context(), body.Server); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errMCPResetNoSession):
		httpserver.WriteJSONStatus(w, http.StatusConflict,
			httpreply.ErrorJSON("No open chat uses this server yet; it connects when a chat that uses it starts."))
	case errors.Is(err, errMCPResetNoEngine):
		httpreply.EngineDown(w)
	default:
		httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("kiro-cli did not reset the server."))
	}
}

// signInRefusedReason is a failed row's reason when the engine refused its Sign in; the engine's own text can echo a
// credential it was sent, so it is only logged by size.
const signInRefusedReason = "kiro-cli refused the sign-in; try Sign in again"

// Sign-in refusals: the server answers 409 with the text.
var (
	errSignInConnected  = errors.New("this server is already connected, so signing in again would only discard its credentials")
	errSignInInProgress = errors.New("a sign-in for this server is already in progress")
	errSignInNotNeeded  = errors.New("this server is not waiting for a sign-in")
	errSignInNeedsOrg   = errors.New("this server signs in through your organization: use Sign in on the organization sign-in card")
)

// claimSignIn starts name's sign-in on the oldest view waiting for it. A server no view waits on is refused, connected
// or not: KAS's startOAuth discards every credential the server holds. A session connected through another
// declaration of the name keeps its live connection and needs a sign-in at its next reset. At most one unexpired
// sign-in stands per server name across the views, because the consent URL KAS opens names its server but not its
// session. A timer ends the sign-in at its deadline if nothing else has. The attempt it returns is what the claimant's own
// release names (releaseAttempt, failSignIn).
func (reg *mcpRegistry) claimSignIn(ctx context.Context, name string) (signInClaim, error) {
	configured := reg.configuredNames(ctx)
	reg.mu.Lock()
	d := reg.expireSignInsLocked(configured)
	c, err := reg.fileSignInLocked(name)
	if err == nil && c.clearedFailure {
		d.then(reg.deriveLocked(configured))
	}
	reg.mu.Unlock()
	reg.publish(ctx, d)
	return c, err
}

// signInClaim is a filed sign-in: the session its reset goes to and the attempt that filed it.
type signInClaim struct {
	session marotte.SessionID
	attempt uint64
	// clearedFailure is whether the claim cleared an earlier refusal the row still shows.
	clearedFailure bool
}

func (reg *mcpRegistry) fileSignInLocked(name string) (signInClaim, error) {
	if slices.ContainsFunc(reg.views, func(v mcpView) bool {
		return slices.ContainsFunc(v.signIns, func(s viewSignIn) bool { return s.server == name })
	}) {
		return signInClaim{}, errSignInInProgress
	}
	r, ok := reg.resolveLocked(name)
	if rec := reg.servers[name]; rec != nil && rec.State == mcpStateNeedsOrgSignIn {
		return signInClaim{}, errSignInNeedsOrg
	}
	if rec := reg.servers[name]; !ok || rec == nil || rec.State != mcpStateOAuth || r.report.State != translate.MCPReportNeedsAuth {
		if r.connected {
			return signInClaim{}, errSignInConnected
		}
		return signInClaim{}, errSignInNotNeeded
	}
	v := &reg.views[r.view]
	cleared := v.failedSignIn.server != ""
	v.failedSignIn = viewSignInFailure{}
	reg.signIns++
	v.signIns = append(v.signIns, viewSignIn{server: name, deadline: reg.now().Add(signInTTL), attempt: reg.signIns})
	reg.lifetime.afterUnlessDraining(signInTTL, func() { reg.expireSignIns(reg.lifetime.shutdownCtx) })
	return signInClaim{session: v.session, attempt: reg.signIns, clearedFailure: cleared}, nil
}

// expireSignIns ends every sign-in past its deadline, so its server leaves signing_in with no frame from its session.
func (reg *mcpRegistry) expireSignIns(ctx context.Context) {
	configured := reg.configuredNames(ctx)
	reg.mu.Lock()
	d := reg.expireSignInsLocked(configured)
	reg.mu.Unlock()
	reg.publish(ctx, d)
}

// expireSignInsLocked drops the sign-ins past their deadline and re-derives when one was dropped; the zero
// mcpDerived publishes nothing.
func (reg *mcpRegistry) expireSignInsLocked(configured map[string]struct{}) mcpDerived {
	now := reg.now()
	expired := false
	for i := range reg.views {
		n := len(reg.views[i].signIns)
		reg.views[i].signIns = slices.DeleteFunc(reg.views[i].signIns, func(s viewSignIn) bool { return !now.Before(s.deadline) })
		expired = expired || len(reg.views[i].signIns) < n
	}
	if !expired {
		return mcpDerived{}
	}
	return reg.deriveLocked(configured)
}

// endAttemptLocked ends the sign-in attempt filed and answers the index of its view, -1 once it had ended.
func (reg *mcpRegistry) endAttemptLocked(attempt uint64) int {
	for i := range reg.views {
		n := len(reg.views[i].signIns)
		reg.views[i].signIns = slices.DeleteFunc(reg.views[i].signIns, func(s viewSignIn) bool { return s.attempt == attempt })
		if len(reg.views[i].signIns) < n {
			return i
		}
	}
	return -1
}

// releaseAttempt ends the sign-in only while attempt still holds it.
func (reg *mcpRegistry) releaseAttempt(attempt uint64) {
	reg.mu.Lock()
	reg.endAttemptLocked(attempt)
	reg.mu.Unlock()
}

// startSignIn claims the sign-in and sends resetServer {startOAuth} for its session in the background: KAS answers
// within 60 s whatever the connect does, so the answer is no verdict, and the sign-in ends with the server's next
// status in that session.
func (reg *mcpRegistry) startSignIn(ctx context.Context, name string) error {
	c, err := reg.claimSignIn(ctx, name)
	if err != nil {
		return err
	}
	started := reg.lifetime.goClaimed(func() func() {
		h, release, ok := reg.engine.tryDoor()
		if !ok {
			return nil
		}
		return func() {
			defer release()
			reg.sendSignIn(h, c, name)
		}
	})
	if !started {
		reg.releaseAttempt(c.attempt)
		return errMCPResetNoEngine
	}
	return nil
}

func (reg *mcpRegistry) sendSignIn(h engineHandle, c signInClaim, name string) {
	ctx, cancel := context.WithTimeout(reg.lifetime.shutdownCtx, mcpReconnectTimeout)
	defer cancel()
	_, err := h.Call(ctx, methodV3MCPResetServer, map[string]any{marotte.KeySessionID: c.session, keyServerName: name, keyStartOAuth: true})
	if err == nil {
		return
	}
	slog.Warn("mcp sign-in: the engine refused or did not answer the reset", rpcFailureAttrs(err, "server", name)...)
	reg.failSignIn(reg.lifetime.shutdownCtx, c.attempt, name, signInRefusedReason)
}

// failSignIn ends attempt's sign-in, which the engine never took, and records why on its session's view: the server
// still waits there, so its row stays needs_auth with the reason and Sign in files again. A sign-in no longer
// attempt's (the session or engine ended, the server reported, it expired, or a later Sign in filed another) has its
// status, so nothing is recorded.
func (reg *mcpRegistry) failSignIn(ctx context.Context, attempt uint64, name, reason string) {
	configured := reg.configuredNames(ctx)
	reg.mu.Lock()
	i := reg.endAttemptLocked(attempt)
	if i < 0 {
		reg.mu.Unlock()
		return
	}
	v := &reg.views[i]
	v.failedSignIn = viewSignInFailure{server: name, reason: reason}
	d := reg.deriveLocked(configured)
	reg.mu.Unlock()
	reg.publish(ctx, d)
}

// handleSignIn serves POST /api/mcp/sign-in {server}: 202 once the sign-in is queued, 404 for an unknown or disabled
// server, 409 when no session is waiting for sign-in on this server or its sign-in already stands, 503 while no
// engine runs.
func (reg *mcpRegistry) handleSignIn(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	var body mcpReconnectReq
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if !reg.serverReachable(r.Context(), body.Server) {
		httpreply.NotFound(w, "unknown or disabled MCP server")
		return
	}
	switch err := reg.startSignIn(r.Context(), body.Server); {
	case err == nil:
		w.WriteHeader(http.StatusAccepted)
	case errors.Is(err, errMCPResetNoEngine):
		httpreply.EngineDown(w)
	default:
		httpreply.Conflict(w, err.Error())
	}
}

// resetFailedForLaunch resets, in parallel and for at most launchResetBound, every failed server live control may
// name that is under maxLaunchResets since it last connected and has no automatic reset unanswered. A server awaiting
// sign-in is left alone: a reset re-mints its authorization URL under a paste in progress. Failures are logged, never
// returned, because a down integration must not cost the run.
func (reg *mcpRegistry) resetFailedForLaunch(ctx context.Context) {
	names := reg.claimLaunchResets(ctx)
	if len(names) == 0 {
		return
	}
	slog.Info("mcp: reset failed servers before an unattended run", "servers", names)
	bctx, cancel := context.WithTimeout(ctx, launchResetBound)
	defer cancel()
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Go(func() {
			err := reg.reconnectServer(bctx, name)
			reg.mu.Lock()
			defer reg.mu.Unlock()
			delete(reg.autoResetting, name)
			if nothingReset(err) && reg.launchResets[name] > 0 {
				reg.launchResets[name]--
			}
		})
	}
	wg.Wait()
}

// claimLaunchResets is the failed, reachable servers under the cap and not being reset, each with one attempt counted
// and its automatic reset claimed.
func (reg *mcpRegistry) claimLaunchResets(ctx context.Context) []string {
	reg.mu.RLock()
	var failed []string
	for name, s := range reg.servers {
		if s.State == mcpStateFailed {
			failed = append(failed, name)
		}
	}
	reg.mu.RUnlock()
	failed = slices.DeleteFunc(failed, func(name string) bool { return !reg.serverReachable(ctx, name) })
	slices.Sort(failed)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	return slices.DeleteFunc(failed, func(name string) bool {
		if reg.launchResets[name] >= maxLaunchResets || reg.autoResetting[name] {
			return true
		}
		reg.launchResets[name]++
		reg.autoResetting[name] = true
		return false
	})
}

// nothingReset reports whether a reset's error says no instance was reset, so its attempt is not spent.
func nothingReset(err error) bool {
	return errors.Is(err, errMCPResetNoSession) || errors.Is(err, errMCPResetNoEngine)
}

// autoResetClaim is one claimed automatic reset: its server and its attempt in the session's count.
type autoResetClaim struct {
	server  string
	attempt int
}

// NoteMCPCallDisconnected resets server, whose call KAS failed as not connected, in the frame's session when that
// session's view lists it, else in chatID's bridge session when that view does, only while that view reports it
// connected: a failed or signing-in server has its own remedy. The reset starts at once, so the same turn can call
// the server again once KAS reports it connected.
func (reg *mcpRegistry) NoteMCPCallDisconnected(_ context.Context, chatID marotte.ChatID, sessionID marotte.SessionID, server string) {
	var bridge marotte.SessionID
	if chatID != "" {
		bridge, _ = reg.sessionOf(chatID)
	}
	reg.mu.Lock()
	var claim autoResetClaim
	v, ok := reg.disconnectedViewLocked(server, sessionID, bridge)
	if ok {
		claim, ok = reg.claimAutoResetLocked(v, server)
	}
	var sid marotte.SessionID
	if ok {
		sid = v.session
	}
	reg.mu.Unlock()
	if ok {
		reg.startAutoReset(sid, claim, "its calls fail as not connected")
	}
}

// disconnectedViewLocked is the first of sessions whose view lists server, and whether that view reports it
// connected.
func (reg *mcpRegistry) disconnectedViewLocked(server string, sessions ...marotte.SessionID) (*mcpView, bool) {
	for _, sid := range sessions {
		i := reg.viewIndexLocked(sid)
		if i < 0 {
			continue
		}
		v := &reg.views[i]
		if j := slices.IndexFunc(v.servers, func(s translate.MCPServerReport) bool { return s.Name == server }); j >= 0 {
			return v, v.servers[j].State == translate.MCPReportConnected
		}
	}
	return nil, false
}

// autoResetFirstFailedLocked claims a reset of each server a new session's first status lists failed: KAS hands a
// session the binding another live session holds for an identical declaration, and never restarts a failed one. A
// server waiting on a sign-in is not failed.
func (reg *mcpRegistry) autoResetFirstFailedLocked(v *mcpView) []autoResetClaim {
	var out []autoResetClaim
	for i := range v.servers {
		if s := &v.servers[i]; s.State == translate.MCPReportFailed {
			if c, ok := reg.claimAutoResetLocked(v, s.Name); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

// claimAutoResetLocked spends one of v's automatic resets of server and claims its one reset in flight; false when
// a reset of server is unanswered or v spent maxSessionAutoResets.
func (reg *mcpRegistry) claimAutoResetLocked(v *mcpView, server string) (autoResetClaim, bool) {
	if reg.autoResetting[server] || v.autoResets[server] >= maxSessionAutoResets {
		return autoResetClaim{}, false
	}
	if v.autoResets == nil {
		v.autoResets = map[string]int{}
	}
	v.autoResets[server]++
	reg.autoResetting[server] = true
	return autoResetClaim{server: server, attempt: v.autoResets[server]}, true
}

// startAutoReset sends c's reset in sid on the registry's lifetime, bounded by mcpReconnectTimeout (resetIn), and
// releases its claim once answered; an attempt that reset nothing is given back.
func (reg *mcpRegistry) startAutoReset(sid marotte.SessionID, c autoResetClaim, why string) {
	started := reg.lifetime.goUnlessDraining(func() {
		slog.Info("mcp: resetting a server automatically", "server", c.server, "session_id", sid, "reason", why,
			"attempt", c.attempt, "max_attempts", maxSessionAutoResets)
		reg.endAutoReset(sid, c.server, nothingReset(reg.resetIn(reg.lifetime.shutdownCtx, sid, c.server)))
	})
	if !started {
		reg.endAutoReset(sid, c.server, true)
	}
}

func (reg *mcpRegistry) endAutoReset(sid marotte.SessionID, server string, giveBack bool) {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	delete(reg.autoResetting, server)
	if i := reg.viewIndexLocked(sid); giveBack && i >= 0 && reg.views[i].autoResets[server] > 0 {
		reg.views[i].autoResets[server]--
	}
}
