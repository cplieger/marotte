package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cplieger/go/systembin"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/web-terminal-engine/v6/terminal"
)

const testSSMToken = "tok-ssm-0001"

const testStreamURL = "wss://ssmmessages.us-east-1.amazonaws.com/v1/data-channel/sess-1"

// stubSSMPlugin makes bin the plugin the route resolves; a non-nil err stands for an image without it.
func stubSSMPlugin(t *testing.T, bin string, err error) {
	t.Helper()
	prev := resolveSSMPlugin
	resolveSSMPlugin = func() (string, error) { return bin, err }
	t.Cleanup(func() { resolveSSMPlugin = prev })
}

// longPlugin is a plugin that keeps its session open until it is killed.
func longPlugin(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "session-manager-plugin")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func readySSH() json.RawMessage {
	return json.RawMessage(`{"outcome":"ready","ssmSessionId":"sess-1","streamUrl":"` + testStreamURL + `","tokenValue":"` + testSSMToken + `"}`)
}

// newShellHub is a hub whose engine mints SSM sessions and lists env-1; account is the signed-in gen it reports.
func newShellHub(t *testing.T, plugin string) (h *Runtime, br *fakeBridge, account *atomic.Uint64) {
	t.Helper()
	stubSSMPlugin(t, plugin, nil)
	h, _, br = newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroEnvironmentStartSSH, readySSH())
	account = &atomic.Uint64{}
	account.Store(1)
	h.shellMgr.account = func() (uint64, bool) { g := account.Load(); return g, g != 0 }
	pushEnvironments(h, oneSandboxPush)
	return h, br, account
}

// shellMux serves the environment routes and the shell's socket and restart routes.
func shellMux(h *Runtime) *http.ServeMux {
	mux := http.NewServeMux()
	h.registerEnvironmentRoutes(mux)
	mux.HandleFunc("/api/shell/ws", h.shellMgr.handleWS)
	mux.HandleFunc("POST /api/shell/restart", h.handleShellRestart)
	return mux
}

// shellRequest serves method target on shellMux.
func shellRequest(t *testing.T, h *Runtime, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	shellMux(h).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, http.NoBody))
	return rec
}

// socketClose opens target's shell socket as a browser does and answers the close code the server ends it with; a
// refused upgrade, which browser JS sees only as a transient 1006, fails the test.
func socketClose(t *testing.T, h *Runtime, target string) websocket.StatusCode {
	t.Helper()
	srv := httptest.NewServer(shellMux(h))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	//nolint:bodyclose // coder/websocket Dial nils resp.Body on success
	ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/shell/ws?target="+target, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {srv.URL}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Errorf("socket on %s refused before the upgrade (%d): %v", target, status, err)
		return -1
	}
	defer func() { _ = ws.CloseNow() }()
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			return websocket.CloseStatus(err)
		}
	}
}

// attachSocket opens target's shell socket as a browser does and holds it, sending nothing, until the test ends.
func attachSocket(t *testing.T, h *Runtime, target string) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(shellMux(h))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	//nolint:bodyclose // coder/websocket Dial nils resp.Body on success
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/shell/ws?target="+target, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {srv.URL}},
	})
	if err != nil {
		t.Fatalf("socket on %s: %v", target, err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return ws
}

// socketEnded closes once ws's server end has closed it.
func socketEnded(ws *websocket.Conn) <-chan struct{} {
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for {
			if _, _, err := ws.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	return ended
}

func remoteOf(h *Runtime, id string) *remoteShell {
	h.shellMgr.mu.Lock()
	defer h.shellMgr.mu.Unlock()
	return h.shellMgr.remotes[id]
}

func localOf(h *Runtime) *terminal.Handler {
	h.shellMgr.mu.Lock()
	defer h.shellMgr.mu.Unlock()
	return h.shellMgr.handler
}

func openShell(t *testing.T, h *Runtime, id string) *remoteShell {
	t.Helper()
	rec := shellRequest(t, h, http.MethodPost, "/api/environments/"+id+"/shell")
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("open shell %s = %d %q, want 204 with no body", id, rec.Code, rec.Body.String())
	}
	rs := remoteOf(h, id)
	if rs == nil {
		t.Fatalf("no remote target %s after a ready session", id)
	}
	return rs
}

// spend starts rs's child, a plugin that exits at once, and waits for the exit callback.
func spend(t *testing.T, h *Runtime, rs *remoteShell) {
	t.Helper()
	if err := rs.handler.StartEager(); err != nil {
		t.Fatalf("StartEager: %v", err)
	}
	waitFor(t, func() bool {
		h.shellMgr.mu.Lock()
		defer h.shellMgr.mu.Unlock()
		return rs.spent
	})
}

// The plugin gets the AWS CLI's argument order, the region from the data channel's host, the credential only in the
// variable its first argument names, and none of marotte's own environment.
func TestStartShell_ReadyBuildsPluginArgv(t *testing.T) {
	t.Setenv("MAROTTE_TEST_SECRET", "hunter2")
	stream := "wss://ssmmessages.eu-west-1.amazonaws.com/v1/data-channel/sess-1?role=publish_subscribe"
	argv, env, err := ssmPluginCommand("/usr/bin/env", "/usr/bin/session-manager-plugin", "env-1",
		&ssmSession{SessionID: "sess-1", StreamURL: stream, TokenValue: testSSMToken})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/usr/bin/session-manager-plugin", "AWS_SSM_START_SESSION_RESPONSE", "eu-west-1", "StartSession", "", `{"Target":"env-1"}`, "https://ssm.eu-west-1.amazonaws.com"}
	if len(argv) < len(want) || !slices.Equal(argv[len(argv)-len(want):], want) {
		t.Errorf("argv = %q, want it to end %q", argv, want)
	}
	unset := strings.Join(argv, " ")
	if argv[0] != "/usr/bin/env" || !strings.Contains(unset, "-u MAROTTE_TEST_SECRET ") || strings.Contains(unset, "-u HOME ") ||
		strings.Contains(unset, "hunter2") || strings.Contains(unset, testSSMToken) {
		t.Errorf("argv = %q, want env(1) unsetting marotte's variables but HOME, with no value or token", argv)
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
}

// Only a well-formed session for its own data channel reaches the plugin: the stream URL's authority is the SSM host
// alone, its path names the session, and the id and token keep to bounds.
func TestSSMPluginCommand_RefusesMalformedSession(t *testing.T) {
	t.Parallel()
	const channel = "wss://ssmmessages.eu-west-1.amazonaws.com/v1/data-channel/"
	const email = "alice+dev=1,ops@example.com-0dc5b7af96EXAMPLE"
	ok := []struct{ name, id, url string }{
		{"query kept", "sess-1", channel + "sess-1?role=publish_subscribe"},
		{"china endpoint", "sess-1", "wss://ssmmessages.cn-north-1.amazonaws.com.cn/v1/data-channel/sess-1"},
		{"email-shaped id", email, channel + email},
		{"escaped email-shaped id", email, channel + "alice%2Bdev%3D1%2Cops%40example.com-0dc5b7af96EXAMPLE"},
	}
	for _, c := range ok {
		t.Run(c.name, func(t *testing.T) {
			if _, _, err := ssmPluginCommand("/usr/bin/env", "/usr/bin/session-manager-plugin", "env-1", &ssmSession{SessionID: c.id, StreamURL: c.url, TokenValue: "t"}); err != nil {
				t.Errorf("ssmPluginCommand(%q, %q) = %v, want accepted", c.id, c.url, err)
			}
		})
	}
	bad := []struct {
		name, id, url, token string
	}{
		{"other host", "sess-1", "wss://evil.example/v1/data-channel/sess-1", "t"},
		{"not wss", "sess-1", "https://ssmmessages.eu-west-1.amazonaws.com/v1/data-channel/sess-1", "t"},
		{"host suffix", "sess-1", "wss://ssmmessages.eu-west-1.amazonaws.com.evil.example/v1/data-channel/sess-1", "t"},
		{"userinfo", "sess-1", "wss://user:pw@ssmmessages.eu-west-1.amazonaws.com/v1/data-channel/sess-1", "t"},
		{"port", "sess-1", "wss://ssmmessages.eu-west-1.amazonaws.com:8443/v1/data-channel/sess-1", "t"},
		{"other session", "sess-1", channel + "sess-2", "t"},
		{"other path", "sess-1", "wss://ssmmessages.eu-west-1.amazonaws.com/v1/other/sess-1", "t"},
		{"empty id", "", channel, "t"},
		{"id past 96", strings.Repeat("a", 97), channel + strings.Repeat("a", 97), "t"},
		{"id with a slash", "a/b", channel + "a/b", "t"},
		{"id with a space", "a b", channel + "a%20b", "t"},
		{"empty token", "sess-1", channel + "sess-1", ""},
		{"runaway token", "sess-1", channel + "sess-1", strings.Repeat("t", 4097)},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			if _, _, err := ssmPluginCommand("/usr/bin/env", "/usr/bin/session-manager-plugin", "env-1", &ssmSession{SessionID: c.id, StreamURL: c.url, TokenValue: c.token}); err == nil {
				t.Errorf("ssmPluginCommand(%q, %q) took a malformed session", c.id, c.url)
			}
		})
	}
}

// The plugin runs with the credential in its environment and never its argv, and with none of marotte's variables
// or the terminal engine's TERM_PROGRAM pair.
func TestStartShell_PluginProcessEnvironment(t *testing.T) {
	t.Setenv("MAROTTE_TEST_SECRET", "hunter2")
	dir := t.TempDir()
	bin := filepath.Join(dir, "session-manager-plugin")
	script := "#!/bin/sh\nenv > " + dir + "/env\nprintf '%s\\n' \"$@\" > " + dir + "/args\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	h, _, _ := newShellHub(t, bin)
	spend(t, h, openShell(t, h, "env-1"))
	env, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(env), ssmResponseEnv+"=") || !strings.Contains(string(env), testSSMToken) {
		t.Errorf("plugin environment lacks the session response:\n%s", env)
	}
	for _, k := range []string{"MAROTTE_TEST_SECRET=", "TERM_PROGRAM=", "TERM_PROGRAM_VERSION="} {
		if strings.Contains("\n"+string(env), "\n"+k) {
			t.Errorf("plugin environment carries %s:\n%s", k, env)
		}
	}
	if strings.Contains(string(args), testSSMToken) {
		t.Errorf("plugin argv carries the session token:\n%s", args)
	}
}

// The session credential reaches no log line, no frame and no response, the shell's own start included.
func TestStartShell_TokenNeverLogged(t *testing.T) {
	logs := captureLogs(t)
	h, _, _ := newShellHub(t, "true")
	rs := openShell(t, h, "env-1")
	spend(t, h, rs)
	if strings.Contains(logs.String(), testSSMToken) {
		t.Errorf("a log line carries the session token:\n%s", logs.String())
	}
	for _, e := range bufferedEvents(h) {
		if strings.Contains(string(e.Payload), testSSMToken) {
			t.Errorf("event %s carries the session token", e.Type)
		}
	}
}

// A second Open, from any device, attaches to the live shell: no new session and nothing shut down. Two concurrent
// Opens mint one session, and an ended shell's Open mints a fresh one.
func TestEnvironmentShell_SecondOpenAttaches(t *testing.T) {
	h, br, _ := newShellHub(t, longPlugin(t))
	first := openShell(t, h, "env-1")
	attachSocket(t, h, "env-1")
	if second := openShell(t, h, "env-1"); second != first {
		t.Error("a second Open replaced the live shell")
	}
	if n := br.callCount(methodKiroEnvironmentStartSSH); n != 1 {
		t.Errorf("start_ssh_session calls = %d, want 1", n)
	}

	if err := first.handler.StartEager(); err != nil {
		t.Fatalf("StartEager: %v", err)
	}
	first.handler.Close()
	waitFor(t, func() bool {
		h.shellMgr.mu.Lock()
		defer h.shellMgr.mu.Unlock()
		return first.spent
	})
	gate := make(chan struct{})
	br.setBlockOn(methodKiroEnvironmentStartSSH, gate)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Go(func() { codes[i] = shellRequest(t, h, http.MethodPost, "/api/environments/env-1/shell").Code })
	}
	waitFor(t, func() bool { return br.callCount(methodKiroEnvironmentStartSSH) == 2 })
	// The other request must be waiting on the mint before it ends: one arriving after would find an unattached
	// shell and mint afresh.
	waitFor(t, func() bool {
		return slices.ContainsFunc(testsupport.Goroutines(), func(g string) bool {
			return strings.Contains(g, " [select") && strings.Contains(g, ".awaitMint(")
		})
	})
	close(gate)
	wg.Wait()
	if n := br.callCount(methodKiroEnvironmentStartSSH); n != 2 || codes[0] != http.StatusNoContent || codes[1] != http.StatusNoContent {
		t.Errorf("concurrent Opens on an ended shell = %v with %d calls, want two 204 and one new session", codes, n)
	}
	if rs := remoteOf(h, "env-1"); rs == nil || rs == first || rs.spent {
		t.Error("the ended shell was not replaced by a live one")
	}
}

// An Open nobody attached to holds a credential that expires within moments, so the next Open mints afresh.
func TestEnvironmentShell_AbandonedOpenMintsAfresh(t *testing.T) {
	h, br, _ := newShellHub(t, "true")
	first := openShell(t, h, "env-1")
	second := openShell(t, h, "env-1")
	if second == first || br.callCount(methodKiroEnvironmentStartSSH) != 2 {
		t.Errorf("an Open after an abandoned one reused its session (%d calls), want a fresh mint", br.callCount(methodKiroEnvironmentStartSSH))
	}
}

// A socket on a sandbox shell marotte does not hold closes 4004. Restart replaces only the target it names: a sandbox
// in the list gets a fresh session even after a socket dropped its ended entry, an id the list lacks is 404 and
// touches nothing, and Local restarts Local alone.
func TestShellRestart_ByTarget(t *testing.T) {
	h, br, _ := newShellHub(t, "true")
	if code := socketClose(t, h, "env-1"); code != remoteShellGone {
		t.Errorf("socket on a shell this process never opened, as after a restart, closed %d, want %d", code, remoteShellGone)
	}
	local := localOf(h)
	first := openShell(t, h, "env-1")
	if rec := shellRequest(t, h, http.MethodPost, "/api/shell/restart?target=env-1"); rec.Code != http.StatusNoContent {
		t.Fatalf("restart env-1 = %d %q, want 204", rec.Code, rec.Body.String())
	}
	second := remoteOf(h, "env-1")
	if second == nil || second == first || localOf(h) != local || br.callCount(methodKiroEnvironmentStartSSH) != 2 {
		t.Error("a sandbox restart did not mint one new session for env-1 alone")
	}

	spend(t, h, second)
	if code := socketClose(t, h, "env-1"); code != remoteShellGone || remoteOf(h, "env-1") != nil {
		t.Fatalf("socket on an ended shell closed %d, want %d and the entry dropped", code, remoteShellGone)
	}
	if rec := shellRequest(t, h, http.MethodPost, "/api/shell/restart?target=env-1"); rec.Code != http.StatusNoContent || remoteOf(h, "env-1") == nil {
		t.Errorf("restart of an ended shell = %d %q, want 204 and a live entry", rec.Code, rec.Body.String())
	}

	rec := shellRequest(t, h, http.MethodPost, "/api/shell/restart?target=env-9")
	if _, code := refusalOf(t, rec); rec.Code != http.StatusNotFound || code != codeEnvironmentNotFound || localOf(h) != local {
		t.Errorf("restart of an unlisted id = %d %s, want 404 environment_not_found with Local untouched", rec.Code, code)
	}
	if n := br.callCount(methodKiroEnvironmentStartSSH); n != 3 {
		t.Errorf("start_ssh_session calls = %d, want 3", n)
	}
	sandbox := remoteOf(h, "env-1")
	if rec := shellRequest(t, h, http.MethodPost, "/api/shell/restart"); rec.Code != http.StatusOK || localOf(h) == local || remoteOf(h, "env-1") != sandbox {
		t.Errorf("local restart = %d, want 200, a new local handler and the sandbox shell kept", rec.Code)
	}
}

// An account change ends every sandbox shell, a mint whose account moved mid-call is discarded, and a shell minted
// for another account never attaches.
func TestEnvironmentShell_AccountChangeRetires(t *testing.T) {
	h, br, account := newShellHub(t, "true")
	openShell(t, h, "env-1")
	h.onShellAccountChange(signin.Change{})
	if remoteOf(h, "env-1") != nil {
		t.Error("a sandbox shell survived the account change")
	}
	if code := socketClose(t, h, "env-1"); code != remoteShellGone {
		t.Errorf("socket after the account change closed %d, want %d", code, remoteShellGone)
	}

	gate := make(chan struct{})
	br.setBlockOn(methodKiroEnvironmentStartSSH, gate)
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- shellRequest(t, h, http.MethodPost, "/api/environments/env-1/shell") }()
	waitFor(t, func() bool { return br.callCount(methodKiroEnvironmentStartSSH) == 2 })
	account.Store(2)
	close(gate)
	rec := <-done
	if _, code := refusalOf(t, rec); rec.Code != http.StatusConflict || code != codeSignedOut || remoteOf(h, "env-1") != nil {
		t.Errorf("mint across an account change = %d %s, want 409 signed_out and no shell", rec.Code, code)
	}
	br.setBlockOn(methodKiroEnvironmentStartSSH, nil)

	openShell(t, h, "env-1")
	account.Store(3)
	if code := socketClose(t, h, "env-1"); code != remoteShellGone || remoteOf(h, "env-1") != nil {
		t.Errorf("socket on another account's shell closed %d, want %d and the entry dropped", code, remoteShellGone)
	}

	account.Store(0)
	rec = shellRequest(t, h, http.MethodPost, "/api/environments/env-1/shell")
	if _, code := refusalOf(t, rec); rec.Code != http.StatusConflict || code != codeSignedOut || br.callCount(methodKiroEnvironmentStartSSH) != 3 {
		t.Errorf("open while signed out = %d %s, want 409 signed_out and no call", rec.Code, code)
	}
}

// An account change closes every sandbox shell's socket before it waits on any teardown: a live socket on each of two
// shells whose teardown hangs, and a socket that never sent its first resize, so the child never started.
func TestEnvironmentShell_AccountChangeClosesEverySocket(t *testing.T) {
	h, _, _ := newShellHub(t, longPlugin(t))
	pushEnvironments(h, `{"kind":"sandbox","availability":"available","sandboxes":[`+
		`{"executionEnvironmentId":"env-1","displayName":"a","status":"RUNNING","createdAt":"2026-12-01T10:00:00.000Z"},`+
		`{"executionEnvironmentId":"env-2","displayName":"b","status":"RUNNING","createdAt":"2026-12-01T10:00:00.000Z"},`+
		`{"executionEnvironmentId":"env-3","displayName":"c","status":"RUNNING","createdAt":"2026-12-01T10:00:00.000Z"}]}`)
	gate := make(chan struct{})
	var released sync.Once
	release := func() { released.Do(func() { close(gate) }) }
	t.Cleanup(release)
	var ended []<-chan struct{}
	for _, id := range []string{"env-1", "env-2"} {
		rs := openShell(t, h, id)
		hung := terminal.NewHandler([]string{"sleep", "30"}, terminal.WithOnProcessExit(func(error) { <-gate }))
		h.shellMgr.mu.Lock()
		rs.handler = hung
		h.shellMgr.mu.Unlock()
		if err := hung.StartEager(); err != nil {
			t.Fatalf("StartEager: %v", err)
		}
		ended = append(ended, socketEnded(attachSocket(t, h, id)))
	}
	openShell(t, h, "env-3")
	ended = append(ended, socketEnded(attachSocket(t, h, "env-3")))

	retired := make(chan struct{})
	go func() {
		defer close(retired)
		h.onShellAccountChange(signin.Change{})
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for i, e := range ended {
		select {
		case <-e:
		case <-ctx.Done():
			t.Errorf("socket %d stayed open while another shell's teardown hung", i)
		}
	}
	release()
	<-retired
}

// A pushed list ends the shells it no longer grants, a mint in flight included; a loading push, which a reload
// sends, ends none.
func TestEnvironmentList_DropRetires(t *testing.T) {
	h, br, _ := newShellHub(t, "true")
	openShell(t, h, "env-1")
	pushEnvironments(h, `{"kind":"sandbox","availability":"unavailable","reason":"loading"}`)
	if remoteOf(h, "env-1") == nil {
		t.Error("a loading push retired the shell")
	}
	pushEnvironments(h, `{"kind":"sandbox","availability":"available","sandboxes":[]}`)
	if remoteOf(h, "env-1") != nil {
		t.Error("the shell survived a list without its sandbox")
	}
	pushEnvironments(h, oneSandboxPush)
	openShell(t, h, "env-1")
	pushEnvironments(h, `{"kind":"sandbox","availability":"unavailable","reason":"signedOut"}`)
	if remoteOf(h, "env-1") != nil {
		t.Error("the shell survived a signedOut push")
	}

	pushEnvironments(h, oneSandboxPush)
	gate := make(chan struct{})
	br.setBlockOn(methodKiroEnvironmentStartSSH, gate)
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- shellRequest(t, h, http.MethodPost, "/api/environments/env-1/shell") }()
	waitFor(t, func() bool { return br.callCount(methodKiroEnvironmentStartSSH) == 3 })
	pushEnvironments(h, `{"kind":"sandbox","availability":"available","sandboxes":[]}`)
	close(gate)
	if rec := <-done; rec.Code != http.StatusConflict || remoteOf(h, "env-1") != nil {
		t.Errorf("mint across the sandbox's removal = %d, want 409 and no shell", rec.Code)
	}
}

// The replaced shell's exit, which its retirement causes, leaves the replacement live and ends a socket on the old
// shell 4001, so the device holding it shows the session ended rather than reconnecting into the successor.
func TestShellRemote_ExitKeepsReplacement(t *testing.T) {
	h, _, _ := newShellHub(t, longPlugin(t))
	first := openShell(t, h, "env-1")
	if err := first.handler.StartEager(); err != nil {
		t.Fatalf("StartEager: %v", err)
	}
	other := attachSocket(t, h, "env-1")
	closed := make(chan websocket.StatusCode, 1)
	go func() {
		for {
			if _, _, err := other.Read(context.Background()); err != nil {
				closed <- websocket.CloseStatus(err)
				return
			}
		}
	}()
	if rec := shellRequest(t, h, http.MethodPost, "/api/shell/restart?target=env-1"); rec.Code != http.StatusNoContent {
		t.Fatalf("restart = %d %q, want 204", rec.Code, rec.Body.String())
	}
	waitFor(t, first.handler.Exited)
	if rs := remoteOf(h, "env-1"); rs == nil || rs == first || rs.spent {
		t.Error("the old shell's exit marked or dropped its replacement")
	}
	if code := <-closed; code != 4001 {
		t.Errorf("a socket on the restarted shell closed %d, want 4001", code)
	}
}

// An image without the plugin answers 502 before asking KAS for a session, on Open and on Restart, and a copy only on
// PATH is never used.
func TestEnvironmentShell_PluginMissing502(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "session-manager-plugin"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if bin, err := resolveSSMPlugin(); err == nil && filepath.Dir(bin) == dir {
		t.Errorf("resolveSSMPlugin() = %q, a PATH-only copy", bin)
	}

	h, br, _ := newShellHub(t, "")
	stubSSMPlugin(t, "", systembin.ErrNotFound)
	for _, target := range []string{"/api/environments/env-1/shell", "/api/shell/restart?target=env-1"} {
		rec := shellRequest(t, h, http.MethodPost, target)
		if msg, code := refusalOf(t, rec); rec.Code != http.StatusBadGateway || code != codePluginMissing || msg != "The Session Manager plugin is not installed." {
			t.Errorf("%s = %d %s %q, want 502 plugin_missing", target, rec.Code, code, msg)
		}
	}
	if n := br.callCount(methodKiroEnvironmentStartSSH); n != 0 || remoteOf(h, "env-1") != nil {
		t.Errorf("start_ssh_session calls = %d, want 0 and no shell", n)
	}
}

// A sandbox that is not running yet answers 409 environment_not_ready with KAS's text and opens no target.
func TestStartShell_NotReadyIs409(t *testing.T) {
	h, br, _ := newShellHub(t, "true")
	br.setCallResult(methodKiroEnvironmentStartSSH, json.RawMessage(`{"outcome":"environmentNotReady","message":"The sandbox is starting."}`))
	rec := shellRequest(t, h, http.MethodPost, "/api/environments/env-1/shell")
	if msg, code := refusalOf(t, rec); rec.Code != http.StatusConflict || code != codeEnvironmentNotReady || msg != "The sandbox is starting." {
		t.Errorf("open shell = %d %s %q, want 409 environment_not_ready with KAS's message", rec.Code, code, msg)
	}
	if remoteOf(h, "env-1") != nil {
		t.Error("a not-ready sandbox opened a target")
	}
}

// The agent's terminal reference reads the container's shell, never an open sandbox shell (-race: the remote child
// writes while it reads).
func TestShellReadShell_ReadsLocalTargetOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sm := &shellManager{workDir: dir, account: func() (uint64, bool) { return 0, true }}
	sm.handler = terminal.NewHandler([]string{"sh", "-c", "echo local-text; sleep 5"}, terminal.WithWorkDir(dir))
	t.Cleanup(func() { sm.kill(context.Background()) })
	if !sm.store("env-1", &shellMint{}, []string{"sh", "-c", "echo remote-text; sleep 5"}, nil) {
		t.Fatal("store refused the remote")
	}
	remote := sm.remotes["env-1"].handler
	if err := remote.StartEager(); err != nil {
		t.Fatalf("remote StartEager: %v", err)
	}
	if err := sm.handler.StartEager(); err != nil {
		t.Fatalf("local StartEager: %v", err)
	}
	ws := command.Workspace{Terminal: sm, Dir: dir}
	waitFor(t, func() bool { return strings.Contains(terminalReference(t, ws, "#[[terminal:]]"), "local-text") })
	waitFor(t, func() bool {
		snap, ok := remote.Text(10)
		return ok && strings.Contains(snap.Text, "remote-text")
	})
	if got := terminalReference(t, ws, "#[[terminal:]]"); strings.Contains(got, "remote-text") {
		t.Errorf("terminal reference = %q, want the local shell only", got)
	}
}
