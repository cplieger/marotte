package spec

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// selfLoop makes path a symlink to itself: the open fails with ELOOP for any uid, so
// the test needs no permission bits root would bypass.
func selfLoop(t *testing.T, path string) {
	t.Helper()
	if err := os.Symlink(filepath.Base(path), path); err != nil {
		t.Fatalf("Setup: symlink %s: %v", path, err)
	}
}

func TestLoad_AnUnreadableDocumentLeavesTheSpecUnread(t *testing.T) {
	cases := map[string]map[string]string{
		"sole tasks.md":            {},
		"beside a readable design": {"design.md": "# D\n"},
	}
	for name, siblings := range cases {
		t.Run(name, func(t *testing.T) {
			root, dir := specFixture(t, "feat")
			for file, body := range siblings {
				writeFile(t, filepath.Join(dir, file), body)
			}
			selfLoop(t, filepath.Join(dir, "tasks.md"))

			sp, err := Load(t.Context(), root, "feat", testMaxBytes)
			if err == nil {
				t.Fatalf("Load = %v docs and no error, want the unread tasks.md to fail the load", fileNames(sp.Docs))
			}
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNoDocs) {
				t.Errorf("Load error = %v, an absence; want a read fault", err)
			}
		})
	}
}

func TestNotADocument_APermissionOrIOFaultIsNotAbsence(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EACCES, syscall.EIO, syscall.ELOOP} {
		err := &fs.PathError{Op: "openat", Path: "specs/feat/tasks.md", Err: errno}
		if notADocument(err) {
			t.Errorf("notADocument(%v) = true, want a fault that leaves the spec unread", errno)
		}
	}
	if !notADocument(&fs.PathError{Op: "openat", Path: "specs/feat/x.md", Err: syscall.ENOENT}) {
		t.Errorf("notADocument(ENOENT) = false, want a vanished entry to be no document")
	}
}

func TestRoots_AnUnreadableKiroTreeIsAnError(t *testing.T) {
	t.Run("workspace tree", func(t *testing.T) {
		work := t.TempDir()
		selfLoop(t, filepath.Join(work, ".kiro"))
		if roots, err := Roots(work); err == nil {
			t.Errorf("Roots = %+v and no error, want the unread .kiro to fail", roots)
		}
	})
	t.Run("repository tree beside a readable one", func(t *testing.T) {
		work := t.TempDir()
		mkdirAll(t, filepath.Join(work, "alpha", ".kiro"))
		mkdirAll(t, filepath.Join(work, "beta"))
		selfLoop(t, filepath.Join(work, "beta", ".kiro"))
		roots, err := Roots(work)
		if err == nil {
			t.Fatalf("Roots = %+v and no error, want beta's unread .kiro to fail", roots)
		}
		if len(roots) != 1 || roots[0].Rel != "alpha/.kiro" {
			t.Errorf("Roots read alongside the error = %+v, want alpha's", roots)
		}
	})
}

func TestUnread_NamesOnlyTheTreesRootsCouldNotInspect(t *testing.T) {
	t.Run("one repository tree", func(t *testing.T) {
		work := t.TempDir()
		mkdirAll(t, filepath.Join(work, ".kiro"))
		mkdirAll(t, filepath.Join(work, "beta"))
		selfLoop(t, filepath.Join(work, "beta", ".kiro"))
		_, err := Roots(work)
		for dir, want := range map[string]bool{
			"beta/.kiro/specs/feat":  true,
			".kiro/specs/feat":       false,
			"gamma/.kiro/specs/feat": false,
			"beta/specs/feat":        false,
		} {
			if got := Unread(err, dir); got != want {
				t.Errorf("Unread(%q) = %v, want %v (err %v)", dir, got, want, err)
			}
		}
	})
	t.Run("the workspace listing", func(t *testing.T) {
		work := filepath.Join(t.TempDir(), "work")
		selfLoop(t, work)
		_, err := Roots(work)
		for _, dir := range []string{".kiro/specs/feat", "gamma/.kiro/specs/feat"} {
			if !Unread(err, dir) {
				t.Errorf("Unread(%q) = false with the workspace unlisted (err %v), want true", dir, err)
			}
		}
	})
	if Unread(nil, ".kiro/specs/feat") {
		t.Errorf("Unread(nil) = true, want false")
	}
}
