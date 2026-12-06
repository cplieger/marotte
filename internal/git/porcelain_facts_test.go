package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
