package sshhosts

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// crashFixture is a crashFS over a fresh tree holding the directory d, with d opened.
func crashFixture(t *testing.T) (c *crashFS, root string, dfd int) {
	t.Helper()
	root = t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	c = newCrashFS(t, root)
	dfd, err := unix.Open(filepath.Join(root, "d"), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(dfd) })
	return c, root, dfd
}

// createWrite makes d/f holding data through c and returns its descriptor.
func createWrite(t *testing.T, c *crashFS, dfd int, data string) int {
	t.Helper()
	fd, err := c.Openat(dfd, "f", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	if _, err := c.Write(fd, []byte(data)); err != nil {
		t.Fatal(err)
	}
	return fd
}

func none(int) bool { return false }

func all(int) bool { return true }

// The cases follow design.md "Durability", the crash model: an entry change is pending until its parent's fsync,
// a data or mode change until the file's own, and a process death keeps every pending change.
func TestCrashFS(t *testing.T) {
	t.Run("an unsynced create is lost and kept whole", func(t *testing.T) {
		c, _, dfd := crashFixture(t)
		createWrite(t, c, dfd, "x")
		if got := relTree(t, c.PowerLoss(none)); got["d/f"] != "" {
			t.Errorf("power loss dropping everything kept d/f: %q", got["d/f"])
		}
		if got := relTree(t, c.PowerLoss(all)); got["d/f"] != "f 600 x" {
			t.Errorf("power loss keeping everything: d/f = %q, want %q", got["d/f"], "f 600 x")
		}
	})
	t.Run("a file sync without the parent sync leaves no name", func(t *testing.T) {
		c, _, dfd := crashFixture(t)
		fd := createWrite(t, c, dfd, "x")
		if err := c.Fsync(fd); err != nil {
			t.Fatal(err)
		}
		if got := relTree(t, c.PowerLoss(none)); got["d/f"] != "" {
			t.Errorf("d/f survived without its parent sync: %q", got["d/f"])
		}
	})
	t.Run("a parent sync without the file sync leaves an empty file", func(t *testing.T) {
		c, _, dfd := crashFixture(t)
		createWrite(t, c, dfd, "x")
		if err := c.Fsync(dfd); err != nil {
			t.Fatal(err)
		}
		if got := relTree(t, c.PowerLoss(none)); got["d/f"] != "f 600 " {
			t.Errorf("d/f = %q, want an empty 0600 file", got["d/f"])
		}
	})
	t.Run("both syncs make the file durable", func(t *testing.T) {
		c, _, dfd := crashFixture(t)
		fd := createWrite(t, c, dfd, "x")
		for _, f := range []int{fd, dfd} {
			if err := c.Fsync(f); err != nil {
				t.Fatal(err)
			}
		}
		if p := c.Pending(); len(p) != 0 {
			t.Errorf("pending after both syncs: %v", p)
		}
		if got := relTree(t, c.PowerLoss(none)); got["d/f"] != "f 600 x" {
			t.Errorf("d/f = %q, want %q", got["d/f"], "f 600 x")
		}
	})
	t.Run("a mode change is durable with the file sync", func(t *testing.T) {
		c, _, dfd := crashFixture(t)
		fd := createWrite(t, c, dfd, "x")
		if err := c.Fsync(dfd); err != nil {
			t.Fatal(err)
		}
		if err := c.Fchmod(fd, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := relTree(t, c.PowerLoss(none)); got["d/f"] != "f 600 " {
			t.Errorf("unsynced chmod: d/f = %q, want the 0600 empty file", got["d/f"])
		}
		if err := c.Fsync(fd); err != nil {
			t.Fatal(err)
		}
		if got := relTree(t, c.PowerLoss(none)); got["d/f"] != "f 644 x" {
			t.Errorf("synced chmod: d/f = %q, want %q", got["d/f"], "f 644 x")
		}
	})
	t.Run("a rename is durable only after the destination's sync", func(t *testing.T) {
		root := t.TempDir()
		fds := map[string]int{}
		for _, n := range []string{"d", "e"} {
			if err := os.Mkdir(filepath.Join(root, n), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		c := newCrashFS(t, root)
		for _, n := range []string{"d", "e"} {
			fd, err := unix.Open(filepath.Join(root, n), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = unix.Close(fd) })
			fds[n] = fd
		}
		dfd, efd := fds["d"], fds["e"]
		fd := createWrite(t, c, dfd, "x")
		for _, f := range []int{fd, dfd} {
			if err := c.Fsync(f); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Renameat2(dfd, "f", efd, "g", unix.RENAME_NOREPLACE); err != nil {
			t.Fatal(err)
		}
		if err := c.Fsync(dfd); err != nil {
			t.Fatal(err)
		}
		got := relTree(t, c.PowerLoss(none))
		if got["d/f"] != "f 600 x" || got["e/g"] != "" {
			t.Errorf("rename with only the source synced: d/f = %q, e/g = %q; want d/f kept, e/g absent", got["d/f"], got["e/g"])
		}
		if err := c.Fsync(efd); err != nil {
			t.Fatal(err)
		}
		got = relTree(t, c.PowerLoss(none))
		if got["d/f"] != "" || got["e/g"] != "f 600 x" {
			t.Errorf("rename with the destination synced: d/f = %q, e/g = %q; want only e/g", got["d/f"], got["e/g"])
		}
	})
	t.Run("an unlink is undone by a power loss before the parent sync", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "f"), "keep", 0o600)
		c := newCrashFS(t, root)
		rfd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Close(rfd) })
		if err := c.Unlinkat(rfd, "f", 0); err != nil {
			t.Fatal(err)
		}
		if got := relTree(t, c.PowerLoss(none)); got["f"] != "f 600 keep" {
			t.Errorf("f = %q after an unsynced unlink, want it kept", got["f"])
		}
		if got := relTree(t, c.PowerLoss(all)); got["f"] != "" {
			t.Errorf("f = %q with the unlink kept, want it gone", got["f"])
		}
	})
	t.Run("process death fails the named call and every later one and keeps the page cache", func(t *testing.T) {
		c, root, dfd := crashFixture(t)
		c.CrashAt(2)
		fd, err := c.Openat(dfd, "f", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Close(fd) })
		if _, err := c.Write(fd, []byte("x")); !errors.Is(err, errCrash) {
			t.Errorf("call 2 = %v, want errCrash", err)
		}
		if err := c.Fsync(fd); !errors.Is(err, errCrash) {
			t.Errorf("call 3 = %v, want errCrash", err)
		}
		if got := relTree(t, root); got["d/f"] != "f 600 " {
			t.Errorf("live tree d/f = %q, want the created empty file", got["d/f"])
		}
		if c.Calls() != 3 {
			t.Errorf("Calls = %d, want 3", c.Calls())
		}
	})
	t.Run("every subset of the pending changes is walked once", func(t *testing.T) {
		c, _, dfd := crashFixture(t)
		createWrite(t, c, dfd, "x")
		seen := map[string]int{}
		forEachSubset(t, c.Pending(), func(keep func(int) bool) {
			seen[relTree(t, c.PowerLoss(keep))["d/f"]]++
		})
		want := map[string]int{"": 2, "f 600 ": 1, "f 600 x": 1}
		if !maps.Equal(seen, want) {
			t.Errorf("outcomes = %v, want %v", seen, want)
		}
	})
}
