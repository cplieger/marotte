package forges

import (
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/systembin"
	"github.com/cplieger/marotte/internal/git"
)

// The push of the git panel signs in to an HTTP remote through marotte's helper, although git and the
// helper it starts get no credential-shaped variable.
func TestGitPanelPush_SignsInThroughTheHelper(t *testing.T) {
	isolateGit(t)
	t.Setenv("X_TOKEN", "test-value")
	gitBin, err := systembin.Path("git")
	if err != nil {
		t.Skip("no system git")
	}
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd, err := systembin.Command(t.Context(), "git", args...)
		if err != nil {
			t.Fatal(err)
		}
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("Setup: git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}

	remotes, work, seen := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "env")
	run(remotes, "init", "-q", "--bare", "r.git")
	run(filepath.Join(remotes, "r.git"), "config", "http.receivepack", "true")
	backend := &cgi.Handler{Path: gitBin, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + remotes, "GIT_HTTP_EXPORT_ALL=1"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "carol" || password != "test-key" {
			w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer srv.Close()

	configDir := t.TempDir()
	conn := helperOn(KindGitea, strings.TrimPrefix(srv.URL, "http://"), "test-key")
	conn.spec.WebBaseURL, conn.spec.PlaintextHTTP = srv.URL, true
	conn.cred.Account = "carol"
	seedHelperConnections(t, configDir, map[string]helperConnection{"r": conn})
	self, err := resolvedExecutable()
	if err != nil {
		t.Fatal(err)
	}
	if err := reconcileOne(t, srv.URL, mustHelperValue(t, self, configDir), configDir); err != nil {
		t.Fatal(err)
	}

	run(work, "init", "-q", "--initial-branch=main")
	run(work, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "--allow-empty", "-m", "first")
	run(work, "remote", "add", "origin", srv.URL+"/r.git")
	run(work, "config", "branch.main.remote", "origin")
	run(work, "config", "branch.main.merge", "refs/heads/main")
	hook := "#!/bin/sh\nenv > '" + seen + "'\n"
	if err := os.WriteFile(filepath.Join(work, ".git", "hooks", "pre-push"), []byte(hook), 0o700); err != nil {
		t.Fatal(err)
	}

	h := git.NewHandler(work)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/push", strings.NewReader("{}")))

	if got, want := run(filepath.Join(remotes, "r.git"), "for-each-ref", "--format=%(objectname)", "refs/heads/main"), run(work, "rev-parse", "HEAD"); got != want {
		t.Errorf("the remote's main = %q, want %q; the push answered %s", got, want, rec.Body.String())
	}
	if env, err := os.ReadFile(seen); err != nil || strings.Contains(string(env), "X_TOKEN=") {
		t.Errorf("the pre-push hook read X_TOKEN, or did not run (%v)", err)
	}
}
