package sshhosts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// hookFS is osFS with an optional rename answer and a failing fsync of directories whose path ends in syncFail.
type hookFS struct {
	osFS
	t        *testing.T
	rename   func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error
	syncFail string
}

func (h *hookFS) Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
	if h.rename != nil {
		return h.rename(olddirfd, oldname, newdirfd, newname, flags)
	}
	return h.osFS.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
}

func (h *hookFS) Fsync(fd int) error {
	if h.syncFail != "" && strings.HasSuffix(fdPath(h.t, fd), h.syncFail) {
		return unix.EIO
	}
	return h.osFS.Fsync(fd)
}

func publishFixture(t *testing.T) (dir string, d *Dir, p *privDir, runner *fakeRunner) {
	t.Helper()
	dir, d, p = recoveryFixture(t, privSeams{})
	return dir, d, p, newFakeRunner(t, dir)
}

func txEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, privDirName, privTx))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func wantPublishCode(t *testing.T, err error, code Reason, visible string) {
	t.Helper()
	var pe *keyPublishError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v, want a *keyPublishError %s", err, code)
	}
	if pe.Code != code || pe.Visible != visible {
		t.Fatalf("code, visible = %s, %q; want %s, %q", pe.Code, pe.Visible, code, visible)
	}
}

func TestKeyPublishGenerates(t *testing.T) {
	t.Parallel()
	dir, d, p, runner := publishFixture(t)
	k, err := p.publishKey(t.Context(), d, osFS{}, runner, "deploy", generateStage(runner, "deploy"))
	if err != nil {
		t.Fatalf("publishKey: %v", err)
	}
	keyDir := filepath.Join(dir, keysDirName, "deploy")
	if got := mode(t, keyDir); got != 0o700 {
		t.Errorf("key directory mode %04o, want 0700", got)
	}
	if got := mode(t, filepath.Join(keyDir, "id")); got != 0o600 {
		t.Errorf("id mode %04o, want 0600", got)
	}
	if got := mode(t, filepath.Join(keyDir, "id.pub")); got != 0o644 {
		t.Errorf("id.pub mode %04o, want 0644", got)
	}
	if want := keygenFingerprint(t, filepath.Join(keyDir, "id.pub")); k.Fingerprint != want {
		t.Errorf("fingerprint %s, want ssh-keygen's %s", k.Fingerprint, want)
	}
	if left := txEntries(t, dir); len(left) != 0 {
		t.Errorf("tx/ holds %q after a publish", left)
	}
}

func TestKeyPublishErrors(t *testing.T) {
	t.Parallel()
	for _, errno := range []unix.Errno{unix.ENOSYS, unix.EINVAL, unix.EXDEV} {
		t.Run("unsupported "+unix.ErrnoName(errno), func(t *testing.T) {
			t.Parallel()
			dir, d, p, runner := publishFixture(t)
			fs := &hookFS{t: t, rename: func(int, string, int, string, uint) error { return errno }}
			_, err := p.publishKey(t.Context(), d, fs, runner, "deploy", generateStage(runner, "deploy"))
			wantPublishCode(t, err, ReasonKeyStorageUnsupported, "")
			if exists(filepath.Join(dir, keysDirName, "deploy")) {
				t.Error("marotte-keys/deploy exists after an unsupported publish")
			}
			if left := txEntries(t, dir); len(left) != 0 {
				t.Errorf("tx/ holds %q, want the staging removed", left)
			}
		})
	}
	t.Run("existing empty directory", func(t *testing.T) {
		t.Parallel()
		dir, d, p, runner := publishFixture(t)
		mustMkdir(t, filepath.Join(dir, keysDirName), 0o700)
		mustMkdir(t, filepath.Join(dir, keysDirName, "deploy"), 0o700)
		_, err := p.publishKey(t.Context(), d, osFS{}, runner, "deploy", generateStage(runner, "deploy"))
		wantPublishCode(t, err, ReasonKeyExists, "")
		if entries, _ := os.ReadDir(filepath.Join(dir, keysDirName, "deploy")); len(entries) != 0 {
			t.Errorf("the occupying directory gained %d entries", len(entries))
		}
		if left := txEntries(t, dir); len(left) != 0 {
			t.Errorf("tx/ holds %q, want the staging removed", left)
		}
	})
	t.Run("EIO with the rename done", func(t *testing.T) {
		t.Parallel()
		dir, d, p, runner := publishFixture(t)
		fs := &hookFS{t: t}
		fs.rename = func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
			if err := unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags); err != nil {
				return err
			}
			return unix.EIO
		}
		_, err := p.publishKey(t.Context(), d, fs, runner, "deploy", generateStage(runner, "deploy"))
		wantPublishCode(t, err, ReasonKeyWriteUncertain, visiblePublished)
		for _, half := range []string{"id", "id.pub"} {
			if !exists(filepath.Join(dir, keysDirName, "deploy", half)) {
				t.Errorf("published %s was removed", half)
			}
		}
	})
	t.Run("EIO with nothing renamed", func(t *testing.T) {
		t.Parallel()
		dir, d, p, runner := publishFixture(t)
		fs := &hookFS{t: t, rename: func(int, string, int, string, uint) error { return unix.EIO }}
		_, err := p.publishKey(t.Context(), d, fs, runner, "deploy", generateStage(runner, "deploy"))
		wantPublishCode(t, err, ReasonKeyWriteFailed, "")
		if exists(filepath.Join(dir, keysDirName, "deploy")) {
			t.Error("marotte-keys/deploy exists after a failed publish")
		}
		if left := txEntries(t, dir); len(left) != 0 {
			t.Errorf("tx/ holds %q, want the staging removed", left)
		}
	})
	t.Run("parent sync fails after the rename", func(t *testing.T) {
		t.Parallel()
		dir, d, p, runner := publishFixture(t)
		fs := &hookFS{t: t, syncFail: "/" + keysDirName}
		_, err := p.publishKey(t.Context(), d, fs, runner, "deploy", generateStage(runner, "deploy"))
		wantPublishCode(t, err, ReasonKeyWriteUncertain, visiblePublished)
		if !exists(filepath.Join(dir, keysDirName, "deploy", "id")) {
			t.Error("the published key was removed")
		}
	})
}

func TestKeyPublishRefusesMismatchedStaging(t *testing.T) {
	t.Parallel()
	dir, d, p, runner := publishFixture(t)
	other := fixtureKey(t, "")
	stage := func(ctx context.Context, k *os.File) error {
		if err := generateStage(runner, "deploy")(ctx, k); err != nil {
			return err
		}
		pub := filepath.Join(fdPath(t, int(k.Fd())), "id.pub")
		return os.WriteFile(pub, []byte(readFile(t, other+".pub")), 0o644)
	}
	if _, err := p.publishKey(t.Context(), d, osFS{}, runner, "deploy", stage); err == nil {
		t.Fatal("publishKey accepted an id.pub that id does not derive")
	}
	if exists(filepath.Join(dir, keysDirName, "deploy")) {
		t.Error("a mismatched pair was published")
	}
	if left := txEntries(t, dir); len(left) != 0 {
		t.Errorf("tx/ holds %q, want the staging removed", left)
	}
}
