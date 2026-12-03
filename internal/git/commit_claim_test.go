package git

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeHook(t *testing.T, dir, name, script string) {
	t.Helper()
	syscall.ForkLock.RLock()
	err := os.WriteFile(filepath.Join(dir, ".git", "hooks", name), []byte("#!/bin/sh\n"+script+"\n"), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
}

// A commit runs with git's index lock held: a shell command that writes the index meanwhile fails
// with git's own message, and the commit lands with what was staged.
func TestCommitOnClaim_HoldsTheIndexLock(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	writeFileT(t, dir, "b.txt", "b\n")
	// The hook runs inside the commit, so it is the outside writer that meets the lock.
	writeHook(t, dir, "pre-commit", `env -u GIT_INDEX_FILE git add b.txt 2> "$(git rev-parse --git-dir)/outside.err"; true`)
	out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m")
	if err != nil || refused {
		t.Fatalf("commit = %q, refused %v, %v", out, refused, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".git", "outside.err")); !strings.Contains(string(b), "index.lock") {
		t.Errorf("the outside git add said %q, want git's index.lock refusal", b)
	}
	if files := runGitOut(t, dir, "show", "--name-only", "--format=", "HEAD"); files != "a.txt\n" {
		t.Errorf("the commit holds %q, want a.txt only", files)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "index.lock")); !os.IsNotExist(err) {
		t.Errorf("index.lock left behind: %v", err)
	}
}

// What a pre-commit hook stages is part of the commit, and the index afterwards holds it.
func TestCommitOnClaim_KeepsWhatAHookStages(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	writeHook(t, dir, "pre-commit", `echo formatted > fmt.txt && git add fmt.txt`)
	if out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m"); err != nil || refused {
		t.Fatalf("commit = %q, refused %v, %v", out, refused, err)
	}
	if files := runGitOut(t, dir, "show", "--name-only", "--format=", "HEAD"); files != "a.txt\nfmt.txt\n" {
		t.Errorf("the commit holds %q, want a.txt and the hook's fmt.txt", files)
	}
	if st := runGitOut(t, dir, "status", "--porcelain"); st != "" {
		t.Errorf("status after the commit = %q, want clean: the index holds the hook's staging", st)
	}
}

// A commit whose hook fails publishes nothing and leaves the index as it was.
func TestCommitOnClaim_AFailedHookChangesNothing(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	head := runGitOut(t, dir, "rev-parse", "HEAD")
	index := runGitOut(t, dir, "ls-files", "-s")
	writeHook(t, dir, "pre-commit", `echo x > x.txt && git add x.txt && echo "lint failed" >&2 && exit 1`)
	out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m")
	if err == nil || refused || !strings.Contains(out, "lint failed") {
		t.Errorf("commit = %q, refused %v, %v; want the hook's failure", out, refused, err)
	}
	if now := runGitOut(t, dir, "rev-parse", "HEAD"); now != head {
		t.Errorf("HEAD moved to %s", now)
	}
	if now := runGitOut(t, dir, "ls-files", "-s"); now != index {
		t.Errorf("index after the failed commit:\n%s\nwant\n%s", now, index)
	}
}

// A HEAD moved by another writer after the claim was checked refuses the commit and keeps that
// writer's HEAD; one moved before is a changed status.
func TestCommitOnClaim_RefusesAHEADMovedOutside(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeCommit(t, dir, "other.txt", "o\n", "other")
	other := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "reset", "-q", "--soft", "HEAD~1")
	runGit(t, dir, "reset", "-q", "other.txt")
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	shown := snapshotOf(t, dir)
	prev := commitStarting
	commitStarting = func(dir string) { runGit(t, dir, "update-ref", "HEAD", other) }
	t.Cleanup(func() { commitStarting = prev })
	_, refused, err := commitOnClaim(t.Context(), dir, shown, "m")
	if err != nil || !refused {
		t.Errorf("commit after an outside HEAD move: refused %v, %v; want refused", refused, err)
	}
	if now := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD")); now != other {
		t.Errorf("HEAD = %s, want the outside writer's %s", now, other)
	}
	commitStarting = prev
	if _, refused, _ := commitOnClaim(t.Context(), dir, shown, "m"); !refused {
		t.Error("a claim made before HEAD moved was not refused")
	}
}

// A merge commit carries MERGE_HEAD as its second parent.
func TestCommitOnClaim_CommitsAMerge(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	runGit(t, dir, "switch", "-q", "-c", "side")
	writeCommit(t, dir, "s.txt", "s\n", "side")
	side := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "switch", "-q", "main")
	writeCommit(t, dir, "m.txt", "m\n", "main")
	runGit(t, dir, "merge", "-q", "--no-commit", "side")
	if out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "merge"); err != nil || refused {
		t.Fatalf("commit = %q, refused %v, %v", out, refused, err)
	}
	if parents := strings.Fields(runGitOut(t, dir, "rev-parse", "HEAD^@")); len(parents) != 2 || parents[1] != side {
		t.Errorf("parents = %q, want main's head and %s", parents, side)
	}
}

// Two spellings of one worktree, its path and a symlink to it, share one lock.
func TestRepoLocks_KeyByTheWorktreeNotItsSpelling(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "repo")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	var l repoLocks
	unlock := l.lock(dir)
	got := make(chan struct{})
	go func() {
		l.lock(link)()
		close(got)
	}()
	select {
	case <-got:
		t.Error("the symlinked spelling took the lock while the path held it")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	<-got
}
