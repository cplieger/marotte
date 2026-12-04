package agent

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func hookFileIn(t *testing.T, doc string) (work, file string) {
	t.Helper()
	work = t.TempDir()
	dir := filepath.Join(work, ".kiro", "hooks")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, "h.json")
	if err := os.WriteFile(file, []byte(doc), 0o640); err != nil {
		t.Fatal(err)
	}
	return work, file
}

// A FIFO, a symlink or a folder link at the hooks folder, or a FIFO in its place, is refused without
// blocking or following.
func TestReadHookFile_RefusesWhatIsNoPlainHookFile(t *testing.T) {
	work, file := hookFileIn(t, hookDocOne)
	if data, err := readHookFile(work, file); err != nil || string(data) != hookDocOne {
		t.Fatalf("Setup: the plain hook file read as %q, %v", data, err)
	}
	fifo := filepath.Join(filepath.Dir(file), "fifo.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readHookFile(work, fifo); !errors.Is(err, errHookFileNotRegular) {
		t.Errorf("fifo: %v, want errHookFileNotRegular", err)
	}
	link := filepath.Join(filepath.Dir(file), "link.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readHookFile(work, link); err == nil {
		t.Error("a symlinked hook file was read through")
	}
	other := t.TempDir()
	outside := filepath.Join(other, ".kiro", "hooks")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "h.json"), []byte(hookDocOne), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := t.TempDir()
	if err := os.MkdirAll(filepath.Join(linked, ".kiro"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(linked, ".kiro", "hooks")); err != nil {
		t.Fatal(err)
	}
	if _, err := readHookFile(linked, filepath.Join(linked, ".kiro", "hooks", "h.json")); err == nil {
		t.Error("a hooks folder that is a link out was read through")
	}
	fifoFolder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fifoFolder, ".kiro"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(fifoFolder, ".kiro", "hooks"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readHookFile(fifoFolder, filepath.Join(fifoFolder, ".kiro", "hooks", "h.json"))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a FIFO at the hooks folder read as a folder")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readHookFile blocked on a FIFO at the hooks folder")
	}
}
