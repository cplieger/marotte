package agent

// A shell inside a persistent sandbox: KAS mints an SSM session (start_ssh_session) and AWS's session-manager-plugin,
// installed in the image, speaks it as the PTY child, so marotte implements no SSM protocol. Each sandbox has one
// shared shell, as the local one is: a second Open attaches to it, and only an Open of an ended shell or a Restart
// mints a successor.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/coder/websocket"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/systembin"
	"github.com/cplieger/web-terminal-engine/v6/terminal"
)

// resolveSSMPlugin is the image's /usr/bin plugin, never a tools-engine copy an agent can replace; a test swaps it.
var resolveSSMPlugin = func() (string, bool) { return systembin.Resolve("session-manager-plugin") }

// ssmResponseEnv carries the session credential to the plugin, which reads the variable its first argument names
// (session-manager-plugin session.go, ValidateInputAndStartSession). The token is then in the plugin's environment,
// readable only by processes of marotte's own user, never in argv, which /proc/<pid>/cmdline shows every process.
const ssmResponseEnv = "AWS_SSM_START_SESSION_RESPONSE"

// ssmStreamHost is the SSM data channel's host; its region is the plugin's region argument.
var ssmStreamHost = regexp.MustCompile(`^ssmmessages\.([a-z]{2}(-[a-z]+)+-[0-9]+)\.amazonaws\.com(\.cn)?$`)

// pluginEnvKeep is the inherited environment the plugin keeps: the terminal engine adds marotte's whole environment to
// every child, and the plugin needs none of marotte's own settings. WT_SESSION_REAP is the engine's reap marker.
var pluginEnvKeep = map[string]bool{
	"HOME": true, "PATH": true, "LANG": true, "TZ": true, "TERM": true, "COLORTERM": true, "WT_SESSION_REAP": true,
}

// remoteShellGone closes the socket of a sandbox shell marotte does not hold: the engine's unknown-session code, which
// the browser library ends the session on. A pre-upgrade 404 reaches browser JS only as a 1006, which it retries
// forever.
const remoteShellGone websocket.StatusCode = 4004

// The terminal engine adds this pair to every child after marotte's environment, so os.Environ cannot list it.
const (
	engineTermProgram        = "TERM_PROGRAM"
	engineTermProgramVersion = "TERM_PROGRAM_VERSION"
)

type ssmSession struct {
	SessionID  string `json:"ssmSessionId"`
	StreamURL  string `json:"streamUrl"`
	TokenValue string `json:"tokenValue"`
}

// remoteShell is one sandbox's shell, bound to the account it was minted for.
type remoteShell struct {
	handler *terminal.Handler
	account uint64
	// spent means the child exited; its single-use credential cannot start another.
	spent bool
}

// ssmPluginCommand is the plugin's argv and env for one session, in the AWS CLI's order: response, region,
// operation, profile, the StartSession parameters (the plugin requires their Target) and the SSM endpoint. env(1)
// runs it with every variable of marotte's environment outside pluginEnvKeep unset, and the TERM_PROGRAM pair the
// terminal engine adds to every child; argv carries only their names.
func ssmPluginCommand(envBin, bin, target string, s *ssmSession) (argv, env []string, err error) {
	u, err := url.Parse(s.StreamURL)
	if err != nil || u.Scheme != "wss" {
		return nil, nil, errors.New("the stream URL is not an SSM data channel")
	}
	m := ssmStreamHost.FindStringSubmatch(u.Hostname())
	if m == nil || s.SessionID == "" || s.TokenValue == "" {
		return nil, nil, errors.New("the SSM session is incomplete")
	}
	region := m[1]
	response, err := json.Marshal(map[string]string{"SessionId": s.SessionID, "StreamUrl": s.StreamURL, "TokenValue": s.TokenValue})
	if err != nil {
		return nil, nil, err
	}
	params, err := json.Marshal(map[string]string{"Target": target})
	if err != nil {
		return nil, nil, err
	}
	argv = []string{envBin, "-u", engineTermProgram, "-u", engineTermProgramVersion}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !pluginEnvKeep[k] && k != ssmResponseEnv && k != engineTermProgram && k != engineTermProgramVersion {
			argv = append(argv, "-u", k)
		}
	}
	endpoint := "https://ssm." + region + ".amazonaws.com" + m[3]
	argv = append(argv, bin, ssmResponseEnv, region, "StartSession", "", string(params), endpoint)
	return argv, []string{ssmResponseEnv + "=" + string(response)}, nil
}

// handleEnvironmentShell opens the sandbox's shell as a Shell panel target named by its id, attaching to one already
// open for this account. environmentNotReady is 409 code environment_not_ready: KAS has asked the sandbox to resume.
func (rt *Runtime) handleEnvironmentShell(w http.ResponseWriter, r *http.Request) {
	id, ok := environmentID(w, r)
	if !ok {
		return
	}
	rt.openRemoteShell(w, r, id, true)
}

// openRemoteShell answers 204 once id has a live shell for the signed-in account: an attach when attach is set and
// one is held, else a fresh session that replaces only id's.
func (rt *Runtime) openRemoteShell(w http.ResponseWriter, r *http.Request, id string, attach bool) {
	bin, ok := resolveSSMPlugin()
	envBin, envOK := systembin.Resolve("env")
	if !ok || !envOK {
		refuseEnvironment(w, http.StatusBadGateway, "The Session Manager plugin is not installed.", codePluginMissing)
		return
	}
	mint, answered := rt.awaitMint(w, r, id, attach)
	if answered {
		return
	}
	defer rt.shellMgr.doneOpening(id)
	session, ok := rt.startSSHSession(w, r, id)
	if !ok {
		return
	}
	argv, env, err := ssmPluginCommand(envBin, bin, id, session)
	if err != nil {
		slog.Warn("sandbox shell: unusable SSM session", "error", err)
		refuseEnvironment(w, http.StatusBadGateway, "Kiro sent a shell session marotte cannot open.", codeEngineFailed)
		return
	}
	if !rt.shellMgr.store(id, mint, argv, env) {
		refuseEnvironment(w, http.StatusConflict, "The Kiro account or sandbox list changed while the shell was opening.", codeSignedOut)
		return
	}
	slog.Info("sandbox shell: session opened", "environment", id)
	w.WriteHeader(http.StatusNoContent)
}

// awaitMint returns a mint the caller owns, or answered once it has answered: 204 on an attach, 409 signed out. One
// mint per id is in flight; a request that finds one waits and attaches to its result.
func (rt *Runtime) awaitMint(w http.ResponseWriter, r *http.Request, id string, attach bool) (mint *shellMint, answered bool) {
	for {
		gen, signedIn := rt.shellMgr.account()
		if !signedIn {
			refuseEnvironment(w, http.StatusConflict, "Sign in to Kiro to open a sandbox shell.", codeSignedOut)
			return nil, true
		}
		mint, wait := rt.shellMgr.claim(id, gen, attach)
		switch {
		case mint != nil:
			return mint, false
		case wait == nil:
			w.WriteHeader(http.StatusNoContent)
			return nil, true
		}
		select {
		case <-wait:
			attach = true
		case <-r.Context().Done():
			return nil, true
		}
	}
}

// startSSHSession asks KAS for id's SSM session, answering a refusal itself (ok false).
func (rt *Runtime) startSSHSession(w http.ResponseWriter, r *http.Request, id string) (*ssmSession, bool) {
	raw, err := rt.environmentCall(r.Context(), methodKiroEnvironmentStartSSH, map[string]any{keyExecutionEnvironmentID: id})
	if err != nil {
		writeEnvironmentErr(w, r, err)
		return nil, false
	}
	var res struct {
		Outcome string `json:"outcome"`
		Message string `json:"message"`
		ssmSession
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeEnvironmentErr(w, r, err)
		return nil, false
	}
	if res.Outcome != "ready" {
		status, code := environmentOutcome(res.Outcome)
		if code == "" {
			status, code = http.StatusBadGateway, codeEngineFailed
		}
		refuseEnvironment(w, status, refusalText(code, res.Message), code)
		return nil, false
	}
	return &res.ssmSession, true
}

// shellMint is one session being minted for a sandbox id.
type shellMint struct {
	// done closes when the mint ends, waking every request that waits on it.
	done    chan struct{}
	account uint64
	// discarded means a retire covered the id mid-mint, so its session must not be stored.
	discarded bool
}

// claim answers nil, nil for a live same-account shell when attach is set, else an in-flight mint's done to wait on,
// else a new mint the caller owns. A spent or other-account entry is dropped.
func (sm *shellManager) claim(id string, gen uint64, attach bool) (mint *shellMint, wait chan struct{}) {
	sm.mu.Lock()
	rs := sm.remotes[id]
	if rs != nil && (rs.spent || rs.account != gen) {
		delete(sm.remotes, id)
	} else if rs != nil && attach {
		sm.mu.Unlock()
		return nil, nil
	}
	dropped := rs != nil && sm.remotes[id] == nil
	if m := sm.opening[id]; m != nil {
		wait = m.done
	} else {
		if sm.opening == nil {
			sm.opening = map[string]*shellMint{}
		}
		mint = &shellMint{done: make(chan struct{}), account: gen}
		sm.opening[id] = mint
	}
	sm.mu.Unlock()
	if dropped {
		retireHandler(context.Background(), rs.handler, "stale")
	}
	return mint, wait
}

func (sm *shellManager) doneOpening(id string) {
	sm.mu.Lock()
	close(sm.opening[id].done)
	delete(sm.opening, id)
	sm.mu.Unlock()
}

// store makes argv id's shell, retiring the one it replaces, unless a retire discarded the mint or the account moved
// since it began; then the session is dropped and store reports false. The child starts on the first socket.
func (sm *shellManager) store(id string, mint *shellMint, argv, env []string) bool {
	rs := &remoteShell{account: mint.account}
	rs.handler = terminal.NewHandler(argv,
		terminal.WithEnv(env),
		terminal.WithOnProcessExit(func(err error) {
			sm.mu.Lock()
			rs.spent = true
			sm.mu.Unlock()
			slog.Info("sandbox shell: child exited", "environment", id, "error", err)
		}),
	)
	now, ok := sm.account()
	sm.mu.Lock()
	if mint.discarded || !ok || now != mint.account {
		sm.mu.Unlock()
		retireHandler(context.Background(), rs.handler, "account change")
		return false
	}
	if sm.remotes == nil {
		sm.remotes = map[string]*remoteShell{}
	}
	old := sm.remotes[id]
	sm.remotes[id] = rs
	sm.mu.Unlock()
	if old != nil {
		retireHandler(context.Background(), old.handler, "restart")
	}
	return true
}

// serveRemote attaches the socket to target's shell. An ended one, or one minted for another account, is dropped, and
// a socket on a shell marotte does not hold is closed remoteShellGone: its credential is single-use, so only Open or
// Restart mints a successor.
func (sm *shellManager) serveRemote(w http.ResponseWriter, r *http.Request, target string) {
	gen, ok := sm.account()
	sm.mu.Lock()
	rs := sm.remotes[target]
	stale := rs != nil && (rs.spent || !ok || rs.account != gen)
	if stale {
		delete(sm.remotes, target)
	}
	sm.mu.Unlock()
	if rs != nil && !stale {
		rs.handler.ServeHTTP(w, r)
		return
	}
	if stale {
		retireHandler(context.Background(), rs.handler, "spent")
	}
	// The default options check the Origin against the Host, as the engine's handler does with no origin policy.
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept wrote the refusal
	}
	_ = ws.Close(remoteShellGone, "this sandbox's shell is not open")
}

// retireRemotes ends every sandbox shell and discards every mint in flight.
func (sm *shellManager) retireRemotes(ctx context.Context, why string) {
	sm.retireExcept(ctx, why, nil)
}

// retireExcept ends every sandbox shell, and discards every mint in flight, whose id keep lacks (all for a nil keep).
func (sm *shellManager) retireExcept(ctx context.Context, why string, keep map[string]bool) {
	var gone []*terminal.Handler
	sm.mu.Lock()
	for id, rs := range sm.remotes {
		if !keep[id] {
			gone = append(gone, rs.handler)
			delete(sm.remotes, id)
		}
	}
	for id, m := range sm.opening {
		if !keep[id] {
			m.discarded = true
		}
	}
	sm.mu.Unlock()
	for _, h := range gone {
		retireHandler(ctx, h, why)
	}
}

// onShellAccountChange ends every sandbox shell on a committed sign-in edge: sign-out, an account switch or a lapse.
func (rt *Runtime) onShellAccountChange(signin.Change) {
	rt.shellMgr.retireRemotes(context.Background(), "account change")
}

// retainListedShells ends the shells a pushed list no longer grants: an id absent from an available list, or every
// shell once KAS reports sandboxes unavailable for a reason other than loading (a reload or an identity change,
// which onShellAccountChange covers).
func (rt *Runtime) retainListedShells(v *marotte.EnvironmentsView) {
	if v.Availability != marotte.EnvironmentsAvailable {
		if v.Reason != "loading" {
			rt.shellMgr.retireRemotes(context.Background(), "sandboxes unavailable")
		}
		return
	}
	listed := make(map[string]bool, len(v.Sandboxes))
	for i := range v.Sandboxes {
		listed[v.Sandboxes[i].ID] = true
	}
	rt.shellMgr.retireExcept(context.Background(), "sandbox gone", listed)
}
