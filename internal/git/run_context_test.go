package git

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// routed is h behind its routes, as the server mounts it.
func routed(h *Handler) *http.ServeMux {
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return mux
}

// post sends body to path on ctx and returns a channel that closes when the handler has returned.
func post(t *testing.T, ctx context.Context, mux http.Handler, path string, body map[string]any) <-chan struct{} {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw))).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(httptest.NewRecorder(), req)
	}()
	return done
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
	done := post(t, ctx, routed(newTestHandler(t, dir)), "/api/git/checkout", map[string]any{"branch": "refs/heads/other"})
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
	shown := collectStatus(t.Context(), dir, h.timeouts, &h.fetchFlight, false)
	ctx, leave := context.WithCancel(t.Context())
	done := post(t, ctx, routed(h), "/api/git/commit", map[string]any{"message": "whole", "snapshot": shown.Snapshot})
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
	done := post(t, ctx, routed(newTestHandler(t, work)), "/api/git/clone", map[string]any{"url": "https://github.com/cplieger/loki.git"})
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

// git removes index.lock on SIGTERM and cannot on SIGKILL.
func TestGitCmd_AtItsLimitGitCleansUp(t *testing.T) {
	saved := changeLimit
	changeLimit = 2 * time.Second
	t.Cleanup(func() { changeLimit = saved })
	dir, began := slowSwitch(t, "exec sleep 300")

	_, err := gitCmd(t.Context(), dir, subSwitch, "other")

	if err == nil {
		t.Error("gitCmd at its limit = nil, want an error")
	}
	if _, err := os.Stat(began); err != nil {
		t.Fatalf("Setup: the limit passed before the filter ran: %v", err)
	}
	assertNoIndexLock(t, dir)
}

func TestHandlerShutdown_EndsAChangingCommandAndWaits(t *testing.T) {
	dir, began := slowSwitch(t, "exec sleep 300")
	h := newTestHandler(t, dir)
	done := post(t, t.Context(), routed(h), "/api/git/checkout", map[string]any{"branch": "refs/heads/other"})
	awaitFile(t, began)

	// Under changeLimit, which would end git too.
	ctx, cancel := context.WithTimeout(t.Context(), changeLimit/4)
	defer cancel()
	if err := h.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown with a switch in flight: %v", err)
	}
	assertNoIndexLock(t, dir)
	<-done
	if out, err := gitCmd(h.own(t.Context()), dir, "branch", "late"); !errors.Is(err, context.Canceled) {
		t.Errorf("a change after Shutdown = %q, %v; want %v", out, err, context.Canceled)
	}
}

func TestRunContext_OnlyAReadEndsWithTheRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		args  string
		reads bool
	}{
		{"status --porcelain=v2", true},
		{"diff --raw", true},
		{"log HEAD", true},
		{"show HEAD:a", true},
		{"branch -a", true},
		{"remote get-url origin", true},
		{"add -- a", false},
		{"branch new", false},
		{"checkout -- a", false},
		{"clean -fd", false},
		{"clone -- url", false},
		{"commit -m x", false},
		{"fetch --quiet", false},
		{"merge --ff-only x", false},
		{"push", false},
		{"remote add origin url", false},
		{"reset HEAD", false},
		{"stash pop", false},
		{"switch main", false},
		// A form nobody listed.
		{"worktree list", false},
	} {
		t.Run(tc.args, func(t *testing.T) {
			own, done := runContext(ctx, strings.Fields(tc.args))
			defer done()
			if ended := own.Err() != nil; ended != tc.reads {
				t.Errorf("ended with the request = %v, want %v", ended, tc.reads)
			}
			if _, limited := own.Deadline(); !tc.reads && !limited {
				t.Error("a changing command has no limit")
			}
		})
	}
}

func TestGitExec_RefusesAChangingCommand(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	if err := gitExec(t.Context(), dir, "branch", "new").Run(); err == nil {
		t.Error("gitExec ran a changing command outside runContext")
	}
	if got := runGitOut(t, dir, "branch", "--list", "new"); got != "" {
		t.Errorf("the refused command made the branch %q", got)
	}
}

// Every git process of this package is built by gitCommand, and gitCommand is called only by gitExec,
// which refuses a change, and by the two that take their context from runContext.
func TestEveryGitCommandPassesRunContext(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	builders := map[string][]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				callee := ""
				switch f := call.Fun.(type) {
				case *ast.Ident:
					callee = f.Name
				case *ast.SelectorExpr:
					if pkg, ok := f.X.(*ast.Ident); ok && (pkg.Name == "exec" || pkg.Name == "systembin") {
						callee = f.Sel.Name
					}
				}
				if slices.Contains([]string{"gitCommand", "runContext", "Command", "CommandContext"}, callee) {
					builders[callee] = append(builders[callee], fn.Name.Name)
				}
				return true
			})
		}
	}
	for callee, want := range map[string][]string{
		"gitCommand":     {"gitCmd", "gitExec", "runTransfer"},
		"runContext":     {"gitCmd", "runTransfer"},
		"Command":        nil,
		"CommandContext": {"gitCommand", "refuseExec"},
	} {
		got := builders[callee]
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s is called by %q, want %q", callee, got, want)
		}
	}
}

// setCredentials puts one credential of each kind marotte withholds into the environment, and one
// KEPT_TOKEN the allow list names.
func setCredentials(t *testing.T) (allow map[string]struct{}) {
	t.Helper()
	for _, name := range []string{"X_TOKEN", "X_SECRET", kirorelease.KiroAPIKeyVar, "KEPT_TOKEN"} {
		t.Setenv(name, "test-value")
	}
	return kirorelease.ParseEnvAllowlist("KEPT_TOKEN")
}

// assertScreened checks an `env` listing written by a program git started.
func assertScreened(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("Setup: the program recorded nothing: %v", err)
	}
	var names []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		name, _, _ := strings.Cut(line, "=")
		names = append(names, name)
	}
	for _, name := range []string{"X_TOKEN", "X_SECRET", kirorelease.KiroAPIKeyVar} {
		if slices.Contains(names, name) {
			t.Errorf("git's child reads %s", name)
		}
	}
	for _, name := range []string{"KEPT_TOKEN", "HOME"} {
		if !slices.Contains(names, name) {
			t.Errorf("git's child does not get %s", name)
		}
	}
}

func TestCommit_HooksGetNoCredentials(t *testing.T) {
	allow := setCredentials(t)
	dir, seen := t.TempDir(), filepath.Join(t.TempDir(), "env")
	initFixtureRepo(t, dir)
	commitIdentity(t, dir)
	writeFileT(t, dir, "new.txt", "new\n")
	runGit(t, dir, "add", "new.txt")
	writeHook(t, dir, "pre-commit", "env > '"+seen+"'")
	h := newTestHandler(t, dir, WithEnvAllow(allow))
	shown := collectStatus(t.Context(), dir, h.timeouts, &h.fetchFlight, false)

	<-post(t, t.Context(), routed(h), "/api/git/commit", map[string]any{"message": "m", "snapshot": shown.Snapshot})

	assertScreened(t, seen)
}

func TestWorkingDiff_FiltersGetNoCredentials(t *testing.T) {
	allow := setCredentials(t)
	ws, seen := t.TempDir(), filepath.Join(t.TempDir(), "env")
	dir := filepath.Join(ws, "repo")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	initFixtureRepo(t, dir)
	writeCommit(t, dir, ".gitattributes", "*.md filter=spy\n", "attributes")
	runGit(t, dir, "config", "filter.spy.clean", "env > '"+seen+"'; cat")
	// A new time on the same bytes has git compare the content, through the filter.
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "README.md"), at, at); err != nil {
		t.Fatal(err)
	}

	if _, _, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", allow, 1<<20, hidesNothing, refusesNothing); err != nil {
		t.Fatal(err)
	}

	assertScreened(t, seen)
}
