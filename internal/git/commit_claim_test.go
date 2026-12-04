package git

import (
	"context"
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
	if refused || err == nil {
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
	if _, err := os.Stat(filepath.Join(dir, ".git", "index.lock")); !os.IsNotExist(err) {
		t.Errorf("index.lock left after the action: %v", err)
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

// A recent file is named by its content, so a same-size rewrite that keeps every stat fact still
// moves the snapshot; a file swapped for a FIFO since its stat is read as gone without waiting.
func TestContentFact_NamesARecentFilesBytes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	writeFileT(t, dir, "f", "aaaa\n")
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	a := mustFact(t, p, fi)
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteAt([]byte("bbbb\n"), 0)
	_ = f.Close()
	if b := mustFact(t, p, fi); a == "-" || b == "-" || a == b {
		t.Errorf("content facts %q and %q, want two different hashes", a, b)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- mustFact(t, p, fi) }()
	select {
	case got := <-done:
		if got != "-" {
			t.Errorf("a FIFO in the file's place read as %q, want gone", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("contentFact blocked on a FIFO")
	}
}

// A claim holds with nothing changed however long after the page's read it is checked, and a
// same-size rewrite of a file the page's read hashed still refuses it then.
func TestClaimedStatus_RehashesThePagesSetWhateverTheClock(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "edited\n")
	shown := snapshotOf(t, dir)
	if !strings.Contains(shown, ".") {
		t.Fatalf("Setup: the fresh edit was not hashed: %q", shown)
	}
	prev := racyWindow
	racyWindow = 0
	t.Cleanup(func() { racyWindow = prev })
	if _, ok := claimedStatus(t.Context(), dir, shown); !ok {
		t.Error("the claim failed once the file aged out of the window, with nothing changed")
	}
	p := filepath.Join(dir, "README.md")
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	// Every stat fact held still, as on a coarse clock, so only the content can refuse.
	prevLstat := worktreeLstat
	worktreeLstat = func(q string) (os.FileInfo, error) {
		if q == p {
			return fi, nil
		}
		return prevLstat(q)
	}
	t.Cleanup(func() { worktreeLstat = prevLstat })
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteAt([]byte("EDITED\n"), 0)
	_ = f.Close()
	if _, ok := claimedStatus(t.Context(), dir, shown); ok {
		t.Error("a same-size rewrite of a hashed file passed the claim")
	}
}

// A post-commit hook that commits again leaves its commit on the branch: marotte's commit is the
// one git names last, the moved HEAD is an error, and the index git left is kept.
func TestCommitOnClaim_KeepsAPostCommitHooksCommit(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	writeHook(t, dir, "post-commit", `[ -e "$(git rev-parse --git-dir)/hooked" ] && exit 0
touch "$(git rev-parse --git-dir)/hooked"
echo v >> a.txt && git add a.txt && git -c user.email=t@x -c user.name=t commit -m bump`)
	out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m")
	if err == nil || refused {
		t.Errorf("commit = %q, refused %v, %v; want an error naming the moved HEAD", out, refused, err)
	}
	if subj := runGitOut(t, dir, "log", "-1", "--format=%s"); subj != "bump\n" {
		t.Errorf("HEAD's subject = %q, want the hook's bump kept", subj)
	}
	if st := runGitOut(t, dir, "status", "--porcelain"); st != "" {
		t.Errorf("status after = %q, want clean: the index git left is installed", st)
	}
}

// What a post-commit hook stages stays staged, and the commit answers success.
func TestCommitOnClaim_KeepsWhatAPostCommitHookStages(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	writeHook(t, dir, "post-commit", "echo z > z.txt && git add z.txt")
	if out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m"); err != nil || refused {
		t.Fatalf("commit = %q, refused %v, %v", out, refused, err)
	}
	if st := runGitOut(t, dir, "status", "--porcelain"); st != "A  z.txt\n" {
		t.Errorf("status = %q, want z.txt staged", st)
	}
}

// A Pop whose claimed stash another writer dropped before marotte's drop says so, and keeps the
// older stash marotte's drop took.
func TestPopClaimed_SaysWhenAnotherWriterDroppedIt(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "older.txt", "o\n")
	runGit(t, dir, "add", "older.txt")
	runGit(t, dir, "stash", "push", "-q")
	older := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "refs/stash"))
	writeFileT(t, dir, "README.md", "stashed\n")
	runGit(t, dir, "stash", "push", "-q")
	claim := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "refs/stash"))
	prev := stashDropping
	stashDropping = func(dir string) { runGit(t, dir, "stash", "drop", "-q") }
	t.Cleanup(func() { stashDropping = prev })
	out, refused, err := popClaimed(t.Context(), dir, claim)
	if refused || err != nil || !strings.Contains(out, "another writer dropped it") {
		t.Errorf("pop = %q, refused %v, %v; want it to say another writer dropped the stash", out, refused, err)
	}
	if list := runGitOut(t, dir, "stash", "list", "--format=%H"); !strings.Contains(list, older) {
		t.Errorf("stash list = %q, want the older stash %s kept", list, older)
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
		"[hook 1a2b3c4] x\n[main 5d6e7f8] m":           "5d6e7f8",
		"[a] 9f] sub":                                  "",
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

// A pre-commit hook printing a line shaped like git's summary does not hide git's own, so the
// commit and the hook's staging are taken as made.
func TestCommitOnClaim_ReadsGitsSummaryPastAHooksBracketLine(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	writeHook(t, dir, "pre-commit", "echo '[notice abcd1234] lint' && echo f > fmt.txt && git add fmt.txt")
	if out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m"); err != nil || refused {
		t.Fatalf("commit = %q, refused %v, %v", out, refused, err)
	}
	if st := runGitOut(t, dir, "status", "--porcelain"); st != "" {
		t.Errorf("status after = %q, want clean", st)
	}
}

// A commit whose HEAD a hook moved off answers that sentence, not git's success summary.
func TestHandleCommit_NamesAHEADMovedOffTheCommit(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", "a.txt")
	tree := strings.TrimSpace(runGitOut(t, dir, "write-tree"))
	sibling := strings.TrimSpace(runGitOut(t, dir, "-c", "user.email=t@x", "-c", "user.name=t", "commit-tree", tree, "-p", "HEAD", "-m", "sibling"))
	writeHook(t, dir, "post-commit", "git update-ref HEAD "+sibling)
	got := postClaim(t, newTestHandler(t, dir).handleCommit, "/api/git/commit", map[string]any{"message": "m", "snapshot": snapshotOf(t, dir)})
	if !strings.Contains(got, "HEAD moved off the new commit") {
		t.Errorf("commit = %s, want the moved HEAD named", got)
	}
}

// A file's whole content is hashed, so a change past any prefix still moves the fact.
func TestContentFact_HashesTheWholeFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big")
	data := make([]byte, (16<<20)+1)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	a := mustFact(t, p, fi)
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteAt([]byte{1}, int64(len(data)-1))
	_ = f.Close()
	if b := mustFact(t, p, fi); a == b {
		t.Error("a change in the last byte kept the content fact")
	}
}

func mustFact(t *testing.T, p string, fi os.FileInfo) string {
	t.Helper()
	fact, err := contentFact(t.Context(), p, fi, new([]byte))
	if err != nil {
		t.Fatal(err)
	}
	return fact
}

// A hook printing with no trailing newline does not hide git's summary: the commit is taken as
// made, and a post-commit hook's own commit stays on the branch.
func TestCommitOnClaim_ReadsTheSummaryPastAHookWithNoNewline(t *testing.T) {
	t.Run("pre-commit", func(t *testing.T) {
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		writeFileT(t, dir, "a.txt", "a\n")
		runGit(t, dir, "add", "a.txt")
		writeHook(t, dir, "pre-commit", "printf 'checking...'")
		if out, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m"); err != nil || refused {
			t.Errorf("commit = %q, refused %v, %v", out, refused, err)
		}
	})
	t.Run("post-commit commits", func(t *testing.T) {
		dir := t.TempDir()
		initFixtureRepo(t, dir)
		writeFileT(t, dir, "a.txt", "a\n")
		runGit(t, dir, "add", "a.txt")
		writeHook(t, dir, "post-commit", `[ -e "$(git rev-parse --git-dir)/hooked" ] && exit 0
touch "$(git rev-parse --git-dir)/hooked"
echo v >> a.txt && git add a.txt && git -c user.email=t@x -c user.name=t commit -m bump && printf 'bumped'`)
		_, refused, err := commitOnClaim(t.Context(), dir, snapshotOf(t, dir), "m")
		if refused || err == nil {
			t.Errorf("refused %v, %v; want an error naming the moved HEAD", refused, err)
		}
		if subj := runGitOut(t, dir, "log", "-1", "--format=%s"); subj != "bump\n" {
			t.Errorf("HEAD's subject = %q, want the hook's bump kept", subj)
		}
	})
}

// The remove token holds from the confirm to the remove however long the reader takes.
func TestReadLocalWork_TheTokenHoldsOverTime(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "edited\n")
	now, err := readLocalWork(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	prev := racyWindow
	racyWindow = 0
	t.Cleanup(func() { racyWindow = prev })
	later, err := readLocalWork(t.Context(), dir)
	if err != nil || later.Token != now.Token {
		t.Errorf("token %q then %q (%v), want it unchanged", now.Token, later.Token, err)
	}
}

// A content read stops once its context ends, and the status read fails rather than claiming.
func TestContentFact_StopsWhenTheContextEnds(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	writeFileT(t, dir, "f", "x\n")
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := contentFact(ctx, p, fi, new([]byte)); err == nil {
		t.Error("a cancelled read answered no error")
	}
}

// A status read whose context ends while it hashes a recent file fails, rather than answering a
// snapshot no claim matches.
func TestReadStatus_FailsWhenItsContextEndsDuringTheHash(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "new.txt", "n\n")
	prevWindow := racyWindow
	racyWindow = time.Duration(1 << 62)
	t.Cleanup(func() { racyWindow = prevWindow })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	prevLstat := worktreeLstat
	worktreeLstat = func(p string) (os.FileInfo, error) {
		cancel()
		return prevLstat(p)
	}
	t.Cleanup(func() { worktreeLstat = prevLstat })
	logs := captureLogs(t)
	if _, err := readStatus(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("readStatus = %v, want the cancellation", err)
	}
	if got := logs.String(); !strings.Contains(got, "git status canceled") || strings.Contains(got, "level=WARN") {
		t.Errorf("logs = %q, want the cancellation at debug and no warning", got)
	}
}

// The dropped stash is read off git's own line only: a translated or unexpected one names nothing,
// so the put-back never takes it for the applied stash.
func TestDroppedStash(t *testing.T) {
	for out, want := range map[string]string{
		"Dropped stash@{0} (d21da384f4826540f88763c44398ccb4821b6173)":  "d21da384f4826540f88763c44398ccb4821b6173",
		"Dropped refs/stash@{0} (4078fbd0aa)":                           "4078fbd0aa",
		"丢弃了 stash@{0}（d21da384f4826540f88763c44398ccb4821b6173）":       "",
		"stash@{0} (d21da384f4826540f88763c44398ccb4821b6173) gelöscht": "",
		"": "",
	} {
		if got := droppedStash(out); got != want {
			t.Errorf("droppedStash(%q) = %q, want %q", out, got, want)
		}
	}
}

// Pop's drop runs in git's untranslated words: under a translation that moves the commit out of
// "Dropped <ref> (<oid>)", a stash another writer stored before the drop is still put back.
func TestPopClaimed_ReadsTheDropInGitsUntranslatedWords(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	real, ok := resolveGitBinary()
	if !ok {
		t.Skip("no git")
	}
	// A git whose stash drop answers as git's German catalog does unless LC_ALL=C is set.
	fake := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\ncase \" $* \" in *' stash drop '*) if [ \"$LC_ALL\" != C ]; then " + real +
		" \"$@\" | sed 's/^Dropped \\(.*\\) (\\(.*\\))$/\\1 (\\2) gelöscht/'; exit $?; fi;; esac\nexec " + real + " \"$@\"\n"
	syscall.ForkLock.RLock()
	err := os.WriteFile(fake, []byte(script), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	prev := resolveGitBinary
	resolveGitBinary = func() (string, bool) { return fake, true }
	t.Cleanup(func() { resolveGitBinary = prev })
	writeFileT(t, dir, "README.md", "stashed\n")
	runGit(t, dir, "stash", "push", "-q")
	claim := strings.TrimSpace(runGitOut(t, dir, "rev-parse", "refs/stash"))
	writeFileT(t, dir, "other.txt", "o\n")
	runGit(t, dir, "add", "other.txt")
	other := strings.TrimSpace(runGitOut(t, dir, "stash", "create"))
	runGit(t, dir, "reset", "-q", "--hard")
	prevDrop := stashDropping
	stashDropping = func(dir string) { runGit(t, dir, "stash", "store", "-m", "outside", other) }
	t.Cleanup(func() { stashDropping = prevDrop })
	if _, refused, err := popClaimed(t.Context(), dir, claim); refused || err != nil {
		t.Fatalf("pop: refused %v, %v", refused, err)
	}
	if list := runGitOut(t, dir, "stash", "list", "--format=%H"); !strings.Contains(list, other) {
		t.Errorf("stash list = %q, want the outside stash %s put back", list, other)
	}
}
