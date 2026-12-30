package composition

import (
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/ownersock"
)

// socketPath is a socket's path in a folder of its own, short enough for one, which a test's own folder need not be.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "admin", "admin.sock")
}

func post(ctx context.Context, client *http.Client, url, body string) (code int, answer string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	return res.StatusCode, string(raw), err
}

// Git's question is answered to marotte's own user on the socket, and to nobody on any other listener.
func TestServeAdmin_AnswersItsOwnUserAlone(t *testing.T) {
	isolateForgeGit(t)
	mux := http.NewServeMux()
	wireForges(t).m.RegisterGit(mux)
	mux.HandleFunc("POST /who", func(w http.ResponseWriter, r *http.Request) {
		if uid, ok := ownersock.Peer(r.Context()); !ok || uid != os.Geteuid() {
			t.Errorf("Peer = %d, %v; want this process's user %d", uid, ok, os.Geteuid())
		}
		w.WriteHeader(http.StatusNoContent)
	})
	path := socketPath(t)
	stop := serveAdmin(t.Context(), path, mux)
	t.Cleanup(func() { _ = stop(context.Background()) })
	const question = "protocol=https\nhost=forge.test\n\n"

	if code, _, err := post(t.Context(), ownersock.Client(path), "http://marotte/who", ""); code != http.StatusNoContent || err != nil {
		t.Errorf("a request on the socket = %d, %v; want it served", code, err)
	}
	if code, answer, err := post(t.Context(), ownersock.Client(path), "http://marotte/git-credential/get", question); code != http.StatusOK || err != nil {
		t.Errorf("git's question on the socket = %d %s, %v; want 200", code, answer, err)
	}
	tcp := httptest.NewServer(mux)
	defer tcp.Close()
	if code, answer, err := post(t.Context(), tcp.Client(), tcp.URL+"/git-credential/get", question); code != http.StatusForbidden || answer != "" || err != nil {
		t.Errorf("git's question on another listener = %d %q, %v; want 403 and nothing", code, answer, err)
	}
	for file, want := range map[string]fs.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if got := permOf(t, file); got != want {
			t.Errorf("%s has mode %04o, want %04o", file, got, want)
		}
	}
}

func TestServeAdmin_WithoutASocketSaysSoOnceAndStops(t *testing.T) {
	path := socketPath(t)
	writeSentinel(t, path)
	logs := captureDefaultLogger(t)

	stop := serveAdmin(t.Context(), path, http.NewServeMux())

	recs := loggedAs(t, logs, "")
	if len(recs) != 1 || recs[0]["setting"] != adminSocketSetting || recs[0]["path"] != path {
		t.Errorf("ERROR records = %v, want one naming %s and the path", recs, adminSocketSetting)
	}
	if err := stop(t.Context()); err != nil {
		t.Errorf("the stop = %v, want nil", err)
	}
	assertBytes(t, path, sshSentinel+"\n", "after the start")
}

func TestServeAdmin_TheStopWaitsForAnAnswerUnderWay(t *testing.T) {
	asked, released := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	defer release()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /slow", func(w http.ResponseWriter, _ *http.Request) {
		close(asked)
		<-released
		_, _ = io.WriteString(w, "done")
	})
	path := socketPath(t)
	stop := serveAdmin(t.Context(), path, mux)
	type reply struct {
		err    error
		answer string
	}
	answered := make(chan reply, 1)
	go func() {
		_, answer, err := post(t.Context(), ownersock.Client(path), "http://marotte/slow", "")
		answered <- reply{err, answer}
	}()
	select {
	case <-asked:
	case got := <-answered:
		t.Fatalf("Setup: the question was not taken: %q, %v", got.answer, got.err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- stop(context.Background()) }()
	for deadline := time.Now().Add(5 * time.Second); !absent(path); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the socket is still there five seconds after the stop began")
		}
	}

	select {
	case err := <-stopped:
		t.Fatalf("the stop returned (%v) while an answer was under way", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	if got := <-answered; got.err != nil || got.answer != "done" {
		t.Errorf("the answer under way = %q, %v; want it whole", got.answer, got.err)
	}
	if err := <-stopped; err != nil {
		t.Errorf("the stop = %v, want nil", err)
	}
}

func TestAdminSocket_LiesInTheConfigFolderUnlessASettingMovesIt(t *testing.T) {
	t.Setenv(adminSocketSetting, "")
	if got, want := adminSocket("/config"), "/config/admin/admin.sock"; got != want {
		t.Errorf("adminSocket = %q, want %q", got, want)
	}
	t.Setenv(adminSocketSetting, "/run/marotte/admin.sock")
	if got, want := adminSocket("/config"), "/run/marotte/admin.sock"; got != want {
		t.Errorf("adminSocket with %s = %q, want %q", adminSocketSetting, got, want)
	}
}
