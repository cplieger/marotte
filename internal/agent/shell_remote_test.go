package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/web-terminal-engine/v6/terminal"
)

const testSSMToken = "tok-ssm-0001"

// stubSSMPlugin makes bin the plugin the route resolves; ok false stands for an image without it.
func stubSSMPlugin(t *testing.T, bin string, ok bool) {
	t.Helper()
	prev := resolveSSMPlugin
	resolveSSMPlugin = func() (string, bool) { return bin, ok }
	t.Cleanup(func() { resolveSSMPlugin = prev })
}

func readySSH(stream string) json.RawMessage {
	return json.RawMessage(`{"outcome":"ready","ssmSessionId":"sess-1","streamUrl":"` + stream + `","tokenValue":"` + testSSMToken + `"}`)
}

// The plugin gets the AWS CLI's argument order, the region from the data channel's host, and the credential only in
// the variable its first argument names.
func TestStartShell_ReadyBuildsPluginArgv(t *testing.T) {
	t.Parallel()
	stream := "wss://ssmmessages.eu-west-1.amazonaws.com/v1/data-channel/sess-1?role=publish_subscribe"
	argv, env, err := ssmPluginCommand("/usr/bin/session-manager-plugin", "env-1", &ssmSession{SessionID: "sess-1", StreamURL: stream, TokenValue: testSSMToken})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/usr/bin/session-manager-plugin", "AWS_SSM_START_SESSION_RESPONSE", "eu-west-1", "StartSession", "", `{"Target":"env-1"}`, "https://ssm.eu-west-1.amazonaws.com"}
	if !slices.Equal(argv, want) {
		t.Errorf("argv = %q, want %q", argv, want)
	}
	if len(env) != 1 || !strings.HasPrefix(env[0], "AWS_SSM_START_SESSION_RESPONSE=") {
		t.Fatalf("env = %q, want the one response variable", env)
	}
	var resp map[string]string
	if err := json.Unmarshal([]byte(strings.TrimPrefix(env[0], "AWS_SSM_START_SESSION_RESPONSE=")), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["SessionId"] != "sess-1" || resp["StreamUrl"] != stream || resp["TokenValue"] != testSSMToken {
		t.Errorf("response = %v, want the session id, stream URL and token", resp)
	}
	for _, bad := range []string{"wss://evil.example/v1", "https://ssmmessages.eu-west-1.amazonaws.com/v1", "wss://ssmmessages.eu-west-1.amazonaws.com.evil.example/v1"} {
		if _, _, err := ssmPluginCommand("/usr/bin/session-manager-plugin", "env-1", &ssmSession{SessionID: "s", StreamURL: bad, TokenValue: "t"}); err == nil {
			t.Errorf("ssmPluginCommand(%q) took a stream URL that is not an SSM data channel", bad)
		}
	}
}

// The session credential reaches no log line and no frame, the shell's own start included.
func TestStartShell_TokenNeverLogged(t *testing.T) {
	logs := captureLogs(t)
	stubSSMPlugin(t, "true", true)
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroEnvironmentStartSSH, readySSH("wss://ssmmessages.us-east-1.amazonaws.com/v1/data-channel/sess-1"))

	rec := environmentRequest(t, h, http.MethodPost, "/api/environments/env-1/shell", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), testSSMToken) {
		t.Fatalf("open shell = %d %q, want 200 without the token", rec.Code, rec.Body.String())
	}
	h.shellMgr.mu.Lock()
	rs := h.shellMgr.remotes["env-1"]
	h.shellMgr.mu.Unlock()
	if rs == nil {
		t.Fatal("no remote target env-1 after a ready session")
	}
	if err := rs.handler.StartEager(); err != nil {
		t.Fatalf("StartEager: %v", err)
	}
	waitFor(t, rs.handler.Exited)
	if strings.Contains(logs.String(), testSSMToken) {
		t.Errorf("a log line carries the session token:\n%s", logs.String())
	}
	for _, e := range bufferedEvents(h) {
		if strings.Contains(string(e.Payload), testSSMToken) {
			t.Errorf("event %s carries the session token", e.Type)
		}
	}
}

// A sandbox that is not running yet answers 409 with KAS's text and opens no target.
func TestStartShell_NotReadyIs409(t *testing.T) {
	stubSSMPlugin(t, "true", true)
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroEnvironmentStartSSH, json.RawMessage(`{"outcome":"environmentNotReady","message":"The sandbox is starting."}`))

	rec := environmentRequest(t, h, http.MethodPost, "/api/environments/env-1/shell", "")
	if rec.Code != http.StatusConflict || errorOf(t, rec) != "The sandbox is starting." {
		t.Errorf("open shell = %d %s, want 409 with KAS's message", rec.Code, rec.Body.String())
	}
	h.shellMgr.mu.Lock()
	defer h.shellMgr.mu.Unlock()
	if len(h.shellMgr.remotes) != 0 {
		t.Errorf("remotes = %v, want none", h.shellMgr.remotes)
	}
}

// An image without the plugin answers 502 before asking KAS for a session, and never falls back to PATH.
func TestStartShell_MissingPluginIs502(t *testing.T) {
	stubSSMPlugin(t, "", false)
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroEnvironmentStartSSH, readySSH("wss://ssmmessages.us-east-1.amazonaws.com/v1/data-channel/sess-1"))

	rec := environmentRequest(t, h, http.MethodPost, "/api/environments/env-1/shell", "")
	if rec.Code != http.StatusBadGateway || errorOf(t, rec) != "The Session Manager plugin is not installed." {
		t.Errorf("open shell = %d %s, want 502 naming the missing plugin", rec.Code, rec.Body.String())
	}
	if n := br.callCount(methodKiroEnvironmentStartSSH); n != 0 {
		t.Errorf("start_ssh_session calls = %d, want 0", n)
	}
	h.shellMgr.mu.Lock()
	defer h.shellMgr.mu.Unlock()
	if len(h.shellMgr.remotes) != 0 {
		t.Errorf("remotes = %v, want none", h.shellMgr.remotes)
	}
}

// The agent's terminal reference reads the container's shell, never an open sandbox shell (-race: the remote child
// writes while it reads).
func TestShellReadShell_ReadsLocalTargetOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sm := &shellManager{workDir: dir}
	sm.handler = terminal.NewHandler([]string{"sh", "-c", "echo local-text; sleep 5"}, terminal.WithWorkDir(dir))
	t.Cleanup(func() { sm.kill(context.Background()) })
	sm.openRemote("env-1", []string{"sh", "-c", "echo remote-text; sleep 5"}, nil)
	if err := sm.remotes["env-1"].handler.StartEager(); err != nil {
		t.Fatalf("remote StartEager: %v", err)
	}
	if err := sm.handler.StartEager(); err != nil {
		t.Fatalf("local StartEager: %v", err)
	}
	ws := command.Workspace{Terminal: sm, Dir: dir}
	waitFor(t, func() bool { return strings.Contains(terminalReference(t, ws, "#[[terminal:]]"), "local-text") })
	waitFor(t, func() bool {
		snap, ok := sm.remotes["env-1"].handler.Text(10)
		return ok && strings.Contains(snap.Text, "remote-text")
	})
	if got := terminalReference(t, ws, "#[[terminal:]]"); strings.Contains(got, "remote-text") {
		t.Errorf("terminal reference = %q, want the local shell only", got)
	}
}
