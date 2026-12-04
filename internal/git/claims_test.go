package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
