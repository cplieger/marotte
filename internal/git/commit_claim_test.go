package git

import (
	"errors"
	"os"
	"os/exec"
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

// A Pop whose apply conflicts keeps git's record of the conflict and the stash.
func TestPopClaimed_AConflictKeepsItsUnmergedEntriesAndTheStash(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "stashed\n")
	runGit(t, dir, "stash", "push", "-q")
	claim := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "refs/stash"))
	writeCommit(t, dir, "README.md", "other\n", "conflicting")
	out, refused, err := popClaimed(t.Context(), dir, claim)
	if refused || err == nil || !strings.Contains(out, "CONFLICT") {
		t.Errorf("pop = %q, refused %v, %v; want the conflict reported", out, refused, err)
	}
	if u := runGitOut(t, dir, "ls-files", "-u", "--", "README.md"); u == "" {
		t.Error("the index holds no unmerged entry for README.md after the conflicting pop")
	}
	if tip := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "refs/stash")); tip != claim {
		t.Errorf("stash tip = %s, want the conflicting stash %s kept", tip, claim)
	}
}

// A stash stored by another writer between Pop's check and its drop is kept, and so is the one
// Pop applied.
func TestPopClaimed_KeepsAStashStoredBeforeTheDrop(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "stashed\n")
	runGit(t, dir, "stash", "push", "-q")
	claim := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "refs/stash"))
	writeFileT(t, dir, "other.txt", "o\n")
	runGit(t, dir, "add", "other.txt")
	other := strings.TrimSpace(runGitOut(t, dir, "stash", "create"))
	runGit(t, dir, "reset", "-q", "--hard")
	prev := stashDropping
	stashDropping = func(dir string) { runGit(t, dir, "stash", "store", "-m", "outside", other) }
	t.Cleanup(func() { stashDropping = prev })
	if _, refused, err := popClaimed(t.Context(), dir, claim); refused || err != nil {
		t.Fatalf("pop: refused %v, %v", refused, err)
	}
	list := runGitOut(t, dir, "stash", "list", "--format=%H")
	if !strings.Contains(list, other) || !strings.Contains(list, claim) {
		t.Errorf("stash list = %q, want both the outside stash %s and the applied %s kept", list, other, claim)
	}
}

// An action in a repository with no index file yet succeeds, and installs none.
func TestUnderIndexLock_ARepositoryWithNoIndexYet(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	writeFileT(t, dir, "u.txt", "u\n")
	if _, err := os.Stat(filepath.Join(dir, ".git", "index")); err == nil {
		t.Skip("this git wrote an index on init")
	}
	got := postClaim(t, newTestHandler(t, dir).handleDiscard, "/api/git/discard", map[string]any{"files": []string{"u.txt"}, "snapshot": snapshotOf(t, dir)})
	if strings.Contains(got, `"error"`) {
		t.Errorf("discard in a repository with no index: %s", got)
	}
}

// The installed index keeps the real one's mode and mtime: other readers keep their access, and
// git's racy-entry check keeps its timestamp.
func TestUnderIndexLock_KeepsTheIndexModeAndTime(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	index := filepath.Join(dir, ".git", "index")
	if err := os.Chmod(index, 0o664); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(index, past, past); err != nil {
		t.Fatal(err)
	}
	if _, _, err := underIndexLock(t.Context(), dir, func([]string) (string, error) { return "", nil }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o664 || !fi.ModTime().Equal(past) {
		t.Errorf("index mode %v, mtime %v after the action; want 0664 and %v", fi.Mode().Perm(), fi.ModTime(), past)
	}
}

// A HEAD another writer moved after git commit made its commit is left alone, and the answer is
// an error naming the move.
func TestCommitOnClaim_LeavesAHEADMovedAfterTheCommit(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeCommit(t, dir, "x.txt", "x\n", "x")
	writeCommit(t, dir, "y.txt", "y\n", "y")
	outside := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "reset", "-q", "--hard", "HEAD~2")
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	prev := commitFinished
	commitFinished = func(dir string) { runGit(t, dir, "update-ref", "HEAD", outside) }
	t.Cleanup(func() { commitFinished = prev })
	if _, _, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m"); err == nil {
		t.Error("a commit whose HEAD moved after it answered no error")
	}
	if now := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD")); now != outside {
		t.Errorf("HEAD = %s, want the outside writer's %s", now, outside)
	}
}

// An index lock left by a crash is named with git's recovery step, and the private copy's own
// lock is cleaned up with the copy.
func TestUnderIndexLock_NamesAStaleLocksRecovery(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ".git", "index.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := underIndexLock(t.Context(), dir, func([]string) (string, error) { return "", nil })
	if err == nil || !strings.Contains(err.Error(), "remove .git/index.lock") {
		t.Errorf("err = %v, want git's recovery step", err)
	}
	if err := os.Remove(filepath.Join(dir, ".git", "index.lock")); err != nil {
		t.Fatal(err)
	}
	_, _, _ = underIndexLock(t.Context(), dir, func(env []string) (string, error) {
		p := strings.TrimPrefix(env[0], "GIT_INDEX_FILE=")
		if err := os.WriteFile(p+".lock", nil, 0o644); err != nil {
			t.Error(err)
		}
		return "", errors.New("git failed")
	})
	ents, _ := filepath.Glob(filepath.Join(dir, ".git", "index.marotte-*"))
	if len(ents) != 0 {
		t.Errorf("left behind: %v", ents)
	}
}

// A listed path whose stat fails for any reason but its absence fails the status read, so the
// page never reads it as deleted.
func TestReadStatus_FailsOnAListedPathItCannotStat(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "edited\n")
	prev := worktreeLstat
	worktreeLstat = func(string) (os.FileInfo, error) { return nil, syscall.EIO }
	t.Cleanup(func() { worktreeLstat = prev })
	if _, err := readStatus(t.Context(), dir); err == nil {
		t.Error("readStatus answered no error for a path it could not stat")
	}
}

// A file written within the clock's granularity of the read is named by its content, so a
// same-size rewrite that keeps every stat fact still moves the snapshot; an older one is not read.
func TestContentFact_NamesARecentFilesBytes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	writeFileT(t, dir, "f", "aaaa\n")
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	now := fi.ModTime().Add(time.Second)
	a := contentFact(p, fi, now, new([]byte))
	writeFileT(t, dir, "f", "bbbb\n")
	if b := contentFact(p, fi, now, new([]byte)); a == "" || b == "" || a == b {
		t.Errorf("content facts %q and %q, want two different hashes", a, b)
	}
	if old := contentFact(p, fi, fi.ModTime().Add(time.Minute), new([]byte)); old != "" {
		t.Errorf("a file older than the window was read: %q", old)
	}
}

// A post-commit hook that points HEAD at another commit with the same parent and tree leaves that
// HEAD, and the answer is an error, not a commit reported as made.
func TestCommitOnClaim_LeavesAHEADAHookMovedToASibling(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	tree := strings.TrimSpace(runGitOut(t, dir, "write-tree"))
	sibling := strings.TrimSpace(runGitOut(t, dir, "-c", "user.email=t@x", "-c", "user.name=t", "commit-tree", tree, "-p", "HEAD", "-m", "sibling"))
	writeHook(t, dir, "post-commit", "git update-ref HEAD "+sibling)
	if out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m"); err == nil || refused {
		t.Errorf("commit = %q, refused %v, %v; want an error", out, refused, err)
	}
	if now := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "HEAD")); now != sibling {
		t.Errorf("HEAD = %s, want the hook's %s left in place", now, sibling)
	}
}

// git commit's summary names its commit whatever the branch looks like.
func TestCommittedOID(t *testing.T) {
	for out, want := range map[string]string{
		"[main 1a2b3c4] fix things":                    "1a2b3c4",
		"[main (root-commit) 1a2b3c4] first":           "1a2b3c4",
		"[detached HEAD 1a2b3c4] work":                 "1a2b3c4",
		"hook said [x\n[feat/x] 1a2b3c4] subject abc]": "1a2b3c4",
		"[a] 9f] sub": "",
	} {
		got, ok := committedOID(out)
		if got != want || ok != (want != "") {
			t.Errorf("committedOID(%q) = %q %v, want %q", out, got, ok, want)
		}
	}
}

// When the last install step fails, the lock file keeps the new index for git's recovery step.
func TestUnderIndexLock_LeavesTheNewIndexInTheLockWhenTheLastStepFails(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	prev := lockToIndex
	lockToIndex = func(string, string) error { return syscall.EIO }
	t.Cleanup(func() { lockToIndex = prev })
	_, _, err := underIndexLock(t.Context(), dir, func(env []string) (string, error) {
		return gitCmdEnv(t.Context(), dir, env, "add", "a.txt")
	})
	if err == nil {
		t.Fatal("a failed install answered no error")
	}
	lock := filepath.Join(dir, ".git", "index.lock")
	cmd := exec.Command("git", "ls-files")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+lock)
	listed, lerr := cmd.Output()
	if lerr != nil || !strings.Contains(string(listed), "a.txt") {
		t.Errorf("index.lock lists %q (%v), want the new index with a.txt", listed, lerr)
	}
}
