package git

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/testsupport"
)

// routed is h behind its routes, as the server mounts it.
func routed(h *Handler) *http.ServeMux {
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return mux
}

// post sends body to path on ctx and returns the answer's recorder and a channel that closes when the
// handler has returned, the recorder's to read from then on.
func post(t *testing.T, ctx context.Context, mux http.Handler, path string, body map[string]any) (*httptest.ResponseRecorder, <-chan struct{}) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw))).WithContext(ctx)
	rec, done := httptest.NewRecorder(), make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rec, req)
	}()
	return rec, done
}

func awaitFile(t *testing.T, path string) {
	t.Helper()
	if !testsupport.Await(func() bool { _, err := os.Stat(path); return err == nil }) {
		t.Fatalf("Setup: %s never appeared", path)
	}
}

func writeHook(t *testing.T, dir, name, script string) {
	t.Helper()
	// Under ForkLock: a parallel test's fork could inherit the write fd and fail the exec with
	// ETXTBSY (https://go.dev/issue/22315).
	syscall.ForkLock.RLock()
	err := os.WriteFile(filepath.Join(dir, ".git", "hooks", name), []byte("#!/bin/sh\n"+script+"\n"), 0o755) // #nosec G306 -- a hook must be executable
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
}

// slowSwitch is a repository on main whose branch "other" adds a file through a smudge filter that
// creates began and then runs rest. git holds index.lock while the filter runs.
func slowSwitch(t *testing.T, rest string) (dir, began string) {
	t.Helper()
	dir, began = t.TempDir(), filepath.Join(t.TempDir(), "began")
	initFixtureRepo(t, dir)
	runGit(t, dir, "switch", "-q", "-c", "other")
	writeCommit(t, dir, ".gitattributes", "*.slow filter=slow\n", "attributes")
	writeCommit(t, dir, "a.slow", "whole\n", "slow file")
	runGit(t, dir, "switch", "-q", "main")
	runGit(t, dir, "config", "filter.slow.smudge", ": > '"+began+"'; "+rest)
	return dir, began
}

func assertNoIndexLock(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git", "index.lock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("index.lock: %v, want it gone", err)
	}
}

func TestCheckout_EndsWholeWhenTheRequestIsGone(t *testing.T) {
	dir, began := slowSwitch(t, "sleep 1; cat")
	ctx, leave := context.WithCancel(t.Context())
	_, done := post(t, ctx, routed(newTestHandler(t, dir)), "/api/git/checkout", map[string]any{"branch": "refs/heads/other"})
	awaitFile(t, began)
	leave()
	<-done

	if got := strings.TrimSpace(runGitOut(t, dir, "branch", "--show-current")); got != "other" {
		t.Errorf("branch = %q, want other", got)
	}
	if got := runGitOut(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("status after the switch = %q, want clean", got)
	}
	assertNoIndexLock(t, dir)
}

func TestCommit_EndsWholeWhenTheRequestIsGone(t *testing.T) {
	dir, began := t.TempDir(), filepath.Join(t.TempDir(), "began")
	initFixtureRepo(t, dir)
	commitIdentity(t, dir)
	writeFileT(t, dir, "new.txt", "new\n")
	runGit(t, dir, "add", "new.txt")
	writeHook(t, dir, "pre-commit", ": > '"+began+"'; sleep 1")
	h := newTestHandler(t, dir)
	shown := h.collectStatus(t.Context(), dir, false)
	ctx, leave := context.WithCancel(t.Context())
	_, done := post(t, ctx, routed(h), "/api/git/commit", map[string]any{"message": "whole", "snapshot": shown.Snapshot})
	awaitFile(t, began)
	leave()
	<-done

	if got := strings.TrimSpace(runGitOut(t, dir, "log", "-1", "--format=%s")); got != "whole" {
		t.Errorf("last commit = %q, want whole", got)
	}
	assertNoIndexLock(t, dir)
}

// An adoption is several git commands with a read between them: it ends with the files checked out.
func TestClone_AnAdoptionEndsWholeWhenTheRequestIsGone(t *testing.T) {
	work, marks := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "loki", "settings"), 0o750); err != nil {
		t.Fatal(err)
	}
	stageFakeGitExiting(t, `for a; do case $a in
fetch) : > '`+marks+`/began'; sleep 1;;
symbolic-ref) echo origin/main;;
checkout) : > '`+marks+`/checkedout';;
esac; done`, 0)
	ctx, leave := context.WithCancel(t.Context())
	_, done := post(t, ctx, routed(newTestHandler(t, work)), "/api/git/clone", map[string]any{"url": "https://github.com/cplieger/loki.git"})
	awaitFile(t, filepath.Join(marks, "began"))
	leave()
	<-done

	if _, err := os.Stat(filepath.Join(marks, "checkedout")); err != nil {
		t.Errorf("the adoption ended before its checkout: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "loki", ".git")); err != nil {
		t.Errorf("the adopted repository is gone: %v", err)
	}
}

// A status read that fetches takes no lock, and its fetch writes refs all the same.
func TestStatus_ItsFetchEndsWholeWhenTheRequestIsGone(t *testing.T) {
	dir, marks := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	stageFakeGitExiting(t, `for a; do case $a in
fetch) : > '`+marks+`/began'; sleep 1; : > '`+marks+`/ended';;
esac; done`, 0)
	ctx, leave := context.WithCancel(t.Context())
	mux, done := routed(newTestHandler(t, dir)), make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/git/status", nil).WithContext(ctx))
	}()
	awaitFile(t, filepath.Join(marks, "began"))
	leave()
	<-done

	if _, err := os.Stat(filepath.Join(marks, "ended")); err != nil {
		t.Errorf("the fetch was cut: %v", err)
	}
}

// The limits of a pull's and of Pull all's fetches are the network's. What git, a hook or a filter does
// in the repository has actionLimit.
func TestLocalWork_OutlastsTheNetworkLimits(t *testing.T) {
	t.Run("a commit whose hook takes longer than a fetch may", func(t *testing.T) {
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		commitIdentity(t, dir)
		writeFileT(t, dir, "new.txt", "new\n")
		runGit(t, dir, "add", "new.txt")
		writeHook(t, dir, "pre-commit", "sleep 1")
		h := newTestHandler(t, dir)
		h.timeouts.Pull = 100 * time.Millisecond
		shown := h.collectStatus(t.Context(), dir, false)

		got := postClaim(t, routed(h).ServeHTTP, "/api/git/commit", map[string]any{"message": "slow", "snapshot": shown.Snapshot})

		if last := strings.TrimSpace(runGitOut(t, dir, "log", "-1", "--format=%s")); last != "slow" {
			t.Errorf("last commit = %q, want slow; the answer: %s", last, got)
		}
	})
	t.Run("a merge that goes on past the pass's time", func(t *testing.T) {
		workDir, repoDir := behindClone(t)
		marks := t.TempDir()
		began, release := filepath.Join(marks, "began"), filepath.Join(marks, "release")
		writeFileT(t, repoDir, ".git/info/attributes", "upstream.txt filter=slow\n")
		runGit(t, repoDir, "config", "filter.slow.smudge", ": > '"+began+"'; while [ ! -e '"+release+"' ]; do sleep 0.05; done; cat")
		h := newTestHandler(t, workDir)
		snapshot := snapshotOf(t, repoDir)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		go func() {
			<-ctx.Done()
			_ = os.WriteFile(release, nil, 0o600)
		}()

		got := h.pullOne(ctx, repoEntry{Name: "work", Dir: repoDir}, snapshot)

		if _, err := os.Stat(began); err != nil {
			t.Fatalf("Setup: the merge never reached its filter: %+v", got)
		}
		if got.Verdict != verdictPulled {
			t.Errorf("verdict = %+v, want pulled", got)
		}
		if out := runGitOut(t, repoDir, "status", "--porcelain"); out != "" {
			t.Errorf("status after the pull = %q, want clean", out)
		}
	})
}

// git removes index.lock on SIGTERM and cannot on SIGKILL.
func TestCheckout_AtTheActionsLimitGitCleansUp(t *testing.T) {
	saved := actionLimit
	actionLimit = 2 * time.Second
	t.Cleanup(func() { actionLimit = saved })
	dir, began := slowSwitch(t, "exec sleep 300")

	got := postCheckout(t, newTestHandler(t, dir), "refs/heads/other")

	if !strings.Contains(got, `"error"`) {
		t.Errorf("a switch cut at its limit answered %s, want an error", got)
	}
	if _, err := os.Stat(began); err != nil {
		t.Fatalf("Setup: the limit passed before the filter ran: %v", err)
	}
	assertNoIndexLock(t, dir)
}

func TestHandlerShutdown_EndsAnActionAndRefusesTheNext(t *testing.T) {
	dir, began := slowSwitch(t, "exec sleep 300")
	h := newTestHandler(t, dir)
	_, done := post(t, t.Context(), routed(h), "/api/git/checkout", map[string]any{"branch": "refs/heads/other"})
	awaitFile(t, began)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := h.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown with a switch in flight: %v", err)
	}
	assertNoIndexLock(t, dir)
	<-done
	if got := postCheckout(t, h, "refs/heads/other"); !strings.Contains(got, `"error"`) {
		t.Errorf("a switch after Shutdown answered %s, want an error", got)
	}
}

// An adoption that Shutdown ends answers an error, and when Shutdown returns the .git it made is gone:
// what is left of it would refuse the next clone.
func TestHandlerShutdown_WaitsUntilAnAdoptionIsTakenBack(t *testing.T) {
	for _, step := range []string{"fetch", "set-head"} {
		t.Run(step, func(t *testing.T) {
			work, began := t.TempDir(), filepath.Join(t.TempDir(), "began")
			dest := filepath.Join(work, "loki")
			if err := os.MkdirAll(filepath.Join(dest, "settings"), 0o750); err != nil {
				t.Fatal(err)
			}
			// The many files give the removal a length Shutdown can be seen to wait for.
			stageFakeGitExiting(t, `for a; do case $a in
init) mkdir .git/objects; cd .git/objects; seq 3000 | xargs touch;;
`+step+`) : > '`+began+`'; exec sleep 300;;
esac; done`, 0)
			h := newTestHandler(t, work)
			rec, done := post(t, t.Context(), routed(h), "/api/git/clone", map[string]any{"url": "https://github.com/cplieger/loki.git"})
			awaitFile(t, began)

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			if err := h.Shutdown(ctx); err != nil {
				t.Fatalf("Shutdown with an adoption in flight: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dest, ".git")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf(".git when Shutdown returned: %v, want it gone", err)
			}
			<-done
			if got := rec.Body.String(); !strings.Contains(got, `"error"`) {
				t.Errorf("the clone answered %s, want an error", got)
			}
		})
	}
}
