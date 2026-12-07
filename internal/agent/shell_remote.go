package agent

// A shell inside a persistent sandbox: KAS mints an SSM session (start_ssh_session) and AWS's session-manager-plugin,
// installed in the image, speaks it as the PTY child, so marotte implements no SSM protocol.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/systembin"
	"github.com/cplieger/web-terminal-engine/v6/terminal"
)

// resolveSSMPlugin is the image's /usr/bin plugin, never a tools-engine copy an agent can replace; a test swaps it.
var resolveSSMPlugin = func() (string, bool) { return systembin.Resolve("session-manager-plugin") }

// ssmResponseEnv carries the session credential to the plugin, which reads the variable its first argument names
// when that name starts with this prefix and then unsets it (session-manager-plugin session.go,
// ValidateInputAndStartSession). An argv would put the token in /proc/<pid>/cmdline, readable by every process.
const ssmResponseEnv = "AWS_SSM_START_SESSION_RESPONSE"

// ssmStreamHost is the SSM data channel's host; its region is the plugin's region argument.
var ssmStreamHost = regexp.MustCompile(`^ssmmessages\.([a-z]{2}(-[a-z]+)+-[0-9]+)\.amazonaws\.com(\.cn)?$`)

type ssmSession struct {
	SessionID  string `json:"ssmSessionId"`
	StreamURL  string `json:"streamUrl"`
	TokenValue string `json:"tokenValue"`
}

// ssmPluginCommand is the plugin's argv and env for one session, in the AWS CLI's order: response, region,
// operation, profile, the StartSession parameters (the plugin requires their Target) and the SSM endpoint.
func ssmPluginCommand(bin, target string, s *ssmSession) (argv, env []string, err error) {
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
	endpoint := "https://ssm." + region + ".amazonaws.com" + m[3]
	return []string{bin, ssmResponseEnv, region, "StartSession", "", string(params), endpoint},
		[]string{ssmResponseEnv + "=" + string(response)}, nil
}

// handleEnvironmentShell opens the sandbox's shell as a Shell panel target named by its id, replacing one already
// open. environmentNotReady is 409 with KAS's text: KAS has asked the sandbox to resume, and the client tries
// again once the list shows it running.
func (rt *Runtime) handleEnvironmentShell(w http.ResponseWriter, r *http.Request) {
	id, ok := environmentID(w, r)
	if !ok {
		return
	}
	bin, ok := resolveSSMPlugin()
	if !ok {
		httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("The Session Manager plugin is not installed."))
		return
	}
	raw, err := rt.environmentCall(r.Context(), methodKiroEnvironmentStartSSH, map[string]any{keyExecutionEnvironmentID: id})
	if err != nil {
		writeEnvironmentErr(w, r, err)
		return
	}
	var res struct {
		Outcome string `json:"outcome"`
		Message string `json:"message"`
		ssmSession
	}
	if decodeErr := json.Unmarshal(raw, &res); decodeErr != nil {
		writeEnvironmentErr(w, r, decodeErr)
		return
	}
	if res.Outcome != "ready" {
		httpserver.WriteJSONStatus(w, environmentOutcomeStatus(res.Outcome), httpreply.ErrorJSON(res.Message))
		return
	}
	argv, env, err := ssmPluginCommand(bin, id, &res.ssmSession)
	if err != nil {
		slog.Warn("sandbox shell: unusable SSM session", "error", err)
		httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("Kiro sent a shell session marotte cannot open."))
		return
	}
	rt.shellMgr.openRemote(id, argv, env)
	httpserver.WriteJSON(w, map[string]string{"target": id})
}

// openRemote starts target's handler on argv and env; the child starts on the first socket.
func (sm *shellManager) openRemote(target string, argv, env []string) {
	rs := &remoteShell{}
	rs.handler = terminal.NewHandler(argv,
		terminal.WithEnv(env),
		terminal.WithOnProcessExit(func(err error) {
			sm.mu.Lock()
			rs.spent = true
			sm.mu.Unlock()
			slog.Info("sandbox shell: child exited", "error", err)
		}),
	)
	sm.mu.Lock()
	if sm.remotes == nil {
		sm.remotes = map[string]*remoteShell{}
	}
	old := sm.remotes[target]
	sm.remotes[target] = rs
	sm.mu.Unlock()
	if old != nil {
		retireHandler(context.Background(), old.handler, "reopen")
	}
}

// serveRemote attaches the socket to target's shell; an ended one is dropped and answers 404, since only a new
// session from Remote environments can reopen it.
func (sm *shellManager) serveRemote(w http.ResponseWriter, r *http.Request, target string) {
	sm.mu.Lock()
	rs := sm.remotes[target]
	spent := rs != nil && rs.spent
	if spent {
		delete(sm.remotes, target)
	}
	sm.mu.Unlock()
	switch {
	case rs == nil:
		httpreply.NotFound(w, "This sandbox's shell is not open.")
	case spent:
		retireHandler(context.Background(), rs.handler, "spent")
		httpreply.NotFound(w, "This sandbox's shell has ended. Open it again from Remote environments.")
	default:
		rs.handler.ServeHTTP(w, r)
	}
}
