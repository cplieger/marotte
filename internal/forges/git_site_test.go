package forges

// git itself against a server that asks for a sign-in: the registration in git's configuration, the helper git starts,
// the socket, and the account of the address.

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/core/systembin"
	"github.com/cplieger/marotte/internal/git"
	"github.com/cplieger/marotte/internal/testsupport/testchild"
)

const gitPassword = "made-up-git-token"

// gitSite is a git server over HTTP that takes carol with gitPassword alone, with the bare repository r.git, and a
// manager that holds her account there and answers git.
type gitSite struct {
	m      *Manager
	url    string
	origin string // the bare repository's folder
	stop   func() // ends marotte's answers to git
	asked  *[]string
}

func newGitSite(t *testing.T) *gitSite {
	t.Helper()
	isolateGit(t)
	gitBin, err := systembin.Path("git")
	if err != nil {
		t.Skip("no system git")
	}
	remotes := t.TempDir()
	runGit(t, remotes, "init", "-q", "--bare", "--initial-branch=main", "r.git")
	runGit(t, filepath.Join(remotes, "r.git"), "config", "http.receivepack", "true")
	backend := &cgi.Handler{Path: gitBin, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + remotes, "GIT_HTTP_EXPORT_ALL=1"}}
	asked := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if user != "" {
			*asked = append(*asked, user+":"+password)
		}
		if user != "carol" || password != gitPassword {
			w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	r := newRig(t, t.TempDir(), always(&fakeSite{}))
	r.m.executable = resolvedExecutable // the test's own binary, which TestMain makes the helper
	s := specFor(KindGitea, strings.TrimPrefix(srv.URL, "http://"))
	s.WebBaseURL, s.PlaintextHTTP, s.PrivateAddresses = srv.URL, true, true
	saveRow(t, r.m, s, staticCredential(&s, "carol", gitPassword))
	loadConnected(t, r.m)
	return &gitSite{m: r.m, url: srv.URL + "/r.git", origin: filepath.Join(remotes, "r.git"), stop: answerGit(t, r.m), asked: asked}
}

// tryGit runs git in dir as somebody at a shell does, who cannot be asked for a password.
func tryGit(t *testing.T, dir string, args ...string) (out, stderr string, err error) {
	t.Helper()
	cmd, err := systembin.Command(t.Context(), "git", args...)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Dir = dir
	cmd.Env = testchild.Env("GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=")
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	return strings.TrimSpace(o.String()), e.String(), err
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, stderr, err := tryGit(t, dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, stderr)
	}
	return out
}

func TestGit_ClonesFetchesAndPushesWithTheAccount(t *testing.T) {
	s := newGitSite(t)
	work, second := filepath.Join(t.TempDir(), "work"), filepath.Join(t.TempDir(), "second")
	runGit(t, "", "clone", "-q", s.url, work)
	runGit(t, work, "commit", "-q", "--allow-empty", "-m", "first")
	runGit(t, work, "push", "-q", "origin", "HEAD:main")
	head := runGit(t, work, "rev-parse", "HEAD")
	if got := runGit(t, s.origin, "rev-parse", "main"); got != head {
		t.Errorf("the site's main = %s after the push, want %s", got, head)
	}
	runGit(t, "", "clone", "-q", s.url, second)
	runGit(t, work, "commit", "-q", "--allow-empty", "-m", "second")
	runGit(t, work, "push", "-q", "origin", "HEAD:main")
	runGit(t, second, "fetch", "-q")
	if got, want := runGit(t, second, "rev-parse", "origin/main"), runGit(t, work, "rev-parse", "HEAD"); got != want {
		t.Errorf("a fetch brought %s, want %s", got, want)
	}
	for _, file := range []string{filepath.Join(work, ".git", "config"), os.Getenv("GIT_CONFIG_GLOBAL")} {
		if strings.Contains(fileBytes(t, file), gitPassword) {
			t.Errorf("%s holds the token", file)
		}
	}
}

// Without marotte, git says why in one line and does what it does without a sign-in.
func TestGit_WhileMarotteIsNotRunning(t *testing.T) {
	s := newGitSite(t)
	s.stop()
	_, stderr, err := tryGit(t, "", "clone", "-q", s.url, filepath.Join(t.TempDir(), "work"))
	if err == nil {
		t.Fatal("a clone without a sign-in worked")
	}
	if n := strings.Count(stderr, "it is not running"); n == 0 || strings.Contains(stderr, gitPassword) {
		t.Errorf("git says %q, want that marotte is not running", stderr)
	}
	if len(*s.asked) != 0 {
		t.Errorf("the site was sent %q", *s.asked)
	}
}

// An account the site has refused gives git nothing, and the helper the person set up before marotte's is asked.
func TestGit_GoesOnToThePersonsNextHelper(t *testing.T) {
	s := newGitSite(t)
	host := strings.TrimSuffix(s.url, "/r.git")
	runGit(t, "", "config", "--global", "credential.helper", `!f() { test "$1" = get && printf 'username=carol\npassword=`+gitPassword+`\n'; }; f`)
	id := s.m.List()[0].ID
	cur, err := s.m.current(id)
	if err != nil {
		t.Fatal(err)
	}
	next := *cur
	next.status = statusOf(errUnauthorized, fillBase)
	s.m.install(&next)

	// Git keeps marotte's entry until the next pass takes it out, so the helper is still asked and has to stand aside.
	if got := helperValuesFor(t, host); len(got) != 2 {
		t.Fatalf("Setup: credential.%s.helper = %q", host, got)
	}
	runGit(t, "", "config", "--global", "--add", "credential."+host+".helper", `!f() { test "$1" = get && printf 'username=carol\npassword=`+gitPassword+`\n'; }; f`)
	runGit(t, "", "clone", "-q", s.url, filepath.Join(t.TempDir(), "work"))
}

// The git panel's push signs in through the helper too, although git and what it starts get no variable that looks like
// a secret.
func TestGitPanelPush_SignsInThroughTheHelper(t *testing.T) {
	s := newGitSite(t)
	t.Setenv("X_TOKEN", "made-up-value")
	logs := capture.Default(t)
	work, seen := t.TempDir(), filepath.Join(t.TempDir(), "env")
	runGit(t, work, "init", "-q", "--initial-branch=main")
	runGit(t, work, "commit", "-q", "--allow-empty", "-m", "first")
	runGit(t, work, "remote", "add", "origin", s.url)
	runGit(t, work, "config", "branch.main.remote", "origin")
	runGit(t, work, "config", "branch.main.merge", "refs/heads/main")
	if err := os.WriteFile(filepath.Join(work, ".git", "hooks", "pre-push"), []byte("#!/bin/sh\nenv > '"+seen+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	git.NewHandler(work).RegisterRoutes(mux)
	rec := sendRoute(t, mux, http.MethodPost, "/api/git/push", "{}")

	if got, want := runGit(t, s.origin, "for-each-ref", "--format=%(objectname)", "refs/heads/main"), runGit(t, work, "rev-parse", "HEAD"); got != want {
		t.Errorf("the remote's main = %q, want %q; the push answered %s", got, want, rec.Body)
	}
	if env, err := os.ReadFile(seen); err != nil || strings.Contains(string(env), "X_TOKEN=") {
		t.Errorf("the pre-push hook read X_TOKEN, or did not run (%v)", err)
	}
	for _, r := range logs.Records() {
		r.Attrs(func(a slog.Attr) bool {
			if strings.Contains(a.Value.String(), gitPassword) {
				t.Errorf("the log line %q holds the token", r.Message)
			}
			return true
		})
	}
	if strings.Contains(rec.Body.String(), gitPassword) {
		t.Errorf("the push answered the token: %s", rec.Body)
	}
}
