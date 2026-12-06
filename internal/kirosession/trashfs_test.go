//go:build linux

package kirosession

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// crashEnv names the op a crash test's child process dies after; TestMain hands it to crashAt.
const crashEnv = "MAROTTE_TEST_CRASH_AT"

func TestMain(m *testing.M) {
	crashAt = os.Getenv(crashEnv)
	os.Exit(m.Run())
}

func openTestRoot(t *testing.T, path string, kind dirKind) *dirHandle {
	t.Helper()
	d, err := openRoot(path, kind)
	if err != nil {
		t.Fatalf("openRoot(%s): %v", path, err)
	}
	t.Cleanup(d.close)
	return d
}

func openTestDir(t *testing.T, parent *dirHandle, name string) *dirHandle {
	t.Helper()
	d, err := openDirAt(parent, name)
	if err != nil {
		t.Fatalf("openDirAt(%s): %v", name, err)
	}
	t.Cleanup(d.close)
	return d
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func treeOf(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.Type()&fs.ModeSymlink != 0 {
			target, _ := os.Readlink(p)
			out = append(out, rel+" -> "+target)
			return nil
		}
		if !d.IsDir() {
			b, _ := os.ReadFile(p)
			out = append(out, rel+"="+string(b))
			return nil
		}
		out = append(out, rel+"/")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// onOtherMount makes path's folder answer another mount id, the unprivileged witness of a bind mount there.
func onOtherMount(t *testing.T, path string) {
	t.Helper()
	var want unix.Stat_t
	if err := unix.Stat(path, &want); err != nil {
		t.Fatal(err)
	}
	prev := mountOf
	mountOf = func(fd int) (uint64, error) {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err == nil && st.Dev == want.Dev && st.Ino == want.Ino {
			return 1<<63 + 1, nil
		}
		return prev(fd)
	}
	t.Cleanup(func() { mountOf = prev })
}

// treeOnOtherMount makes root and every folder under it answer one other mount id, the unprivileged witness of
// root being a bind mount of its own.
func treeOnOtherMount(t *testing.T, root string) {
	t.Helper()
	prev := mountOf
	mountOf = func(fd int) (uint64, error) {
		p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
		if err == nil && (p == root || strings.HasPrefix(p, root+"/")) {
			return 1<<63 + 2, nil
		}
		return prev(fd)
	}
	t.Cleanup(func() { mountOf = prev })
}

// tryBindMount bind-mounts src on dst, or skips: CI and this container refuse mount(2).
func tryBindMount(t *testing.T, src, dst string) {
	t.Helper()
	if err := unix.Mount(src, dst, "", unix.MS_BIND, ""); err != nil {
		t.Skipf("bind mount refused here (%v)", err)
	}
	t.Cleanup(func() { _ = unix.Unmount(dst, unix.MNT_DETACH) })
}

func TestTrashfs_PrivateHelpersRefuseOtherNames(t *testing.T) {
	cfgPath, homePath := t.TempDir(), t.TempDir()
	cfg := openTestRoot(t, cfgPath, kindConfig)
	home := openTestRoot(t, homePath, kindHome)
	mustWrite(t, filepath.Join(homePath, "sessions", "b1", "workflows", "wf_X", "workflow-state.json"), "kas")
	bucket := openTestDir(t, openTestDir(t, home, "sessions"), "b1")
	mustWrite(t, filepath.Join(cfgPath, "wf_X"), "kas")
	before := treeOf(t, cfgPath)
	beforeHome := treeOf(t, homePath)

	refused := []struct {
		name string
		call func() error
	}{
		{"replace wf_X", func() error { return replacePrivate(cfg, "wf_X", []byte("x")) }},
		{"replace ../x", func() error { return replacePrivate(cfg, "../x", []byte("x")) }},
		{"replace in a bucket", func() error { return replacePrivate(bucket, ledgerName, []byte("x")) }},
		{"replace the ledger in KIRO_HOME", func() error { return replacePrivate(home, ledgerName, []byte("x")) }},
		{"set aside wf_X", func() error { _, err := setAside(cfg, "wf_X"); return err }},
		{"set aside in a bucket", func() error { _, err := setAside(bucket, ledgerName); return err }},
		{"unlink wf_X", func() error { return unlinkPrivate(cfg, "wf_X") }},
		{"unlink ../x", func() error { return unlinkPrivate(cfg, "../x") }},
		{"unlink in a bucket", func() error { return unlinkPrivate(bucket, "workflows") }},
		{"unlink a beat name outside marotte-beats", func() error { return unlinkPrivate(cfg, "a.beat") }},
		{"append wf_X", func() error { _, err := openAppendPrivate(cfg, "wf_X", true); return err }},
		{"append the ledger", func() error { _, err := openAppendPrivate(cfg, ledgerName, true); return err }},
		{"append a beat", func() error { _, err := openAppendPrivate(cfg, "a.beat", true); return err }},
		{"append in a bucket", func() error { _, err := openAppendPrivate(bucket, journalName, true); return err }},
		{"append in KIRO_HOME", func() error { _, err := openAppendPrivate(home, journalName, true); return err }},
	}
	for _, c := range refused {
		if err := c.call(); !errors.Is(err, errNotPrivate) {
			t.Errorf("%s: err = %v, want errNotPrivate", c.name, err)
		}
	}
	if got := treeOf(t, cfgPath); !slices.Equal(got, before) {
		t.Errorf("config root changed: %v, want %v", got, before)
	}
	if got := treeOf(t, homePath); !slices.Equal(got, beforeHome) {
		t.Errorf("KIRO_HOME changed: %v, want %v", got, beforeHome)
	}

	t.Run("a symlinked journal is refused", func(t *testing.T) {
		dir := t.TempDir()
		mustWrite(t, filepath.Join(dir, "elsewhere"), "")
		if err := os.Symlink(filepath.Join(dir, "elsewhere"), filepath.Join(dir, journalName)); err != nil {
			t.Fatal(err)
		}
		if _, err := openAppendPrivate(openTestRoot(t, dir, kindConfig), journalName, true); !errors.Is(err, errNotPrivate) {
			t.Errorf("err = %v, want errNotPrivate", err)
		}
	})
	t.Run("a group-readable journal is refused", func(t *testing.T) {
		dir := t.TempDir()
		mustWrite(t, filepath.Join(dir, journalName), "")
		if err := os.Chmod(filepath.Join(dir, journalName), 0o640); err != nil {
			t.Fatal(err)
		}
		if _, err := openAppendPrivate(openTestRoot(t, dir, kindConfig), journalName, false); !errors.Is(err, errNotPrivate) {
			t.Errorf("err = %v, want errNotPrivate", err)
		}
	})
	t.Run("create false on a missing journal answers ENOENT and creates nothing", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := openAppendPrivate(openTestRoot(t, dir, kindConfig), journalName, false); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("err = %v, want ENOENT", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, journalName)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("journal created: %v", err)
		}
	})
	t.Run("create true makes the file and syncs the config root", func(t *testing.T) {
		dir := t.TempDir()
		root := openTestRoot(t, dir, kindConfig)
		synced := recordSyncs(t)
		a, err := openAppendPrivate(root, journalName, true)
		if err != nil {
			t.Fatal(err)
		}
		defer a.close()
		if !slices.Contains(*synced, root.fd) {
			t.Errorf("config root not synced after the create")
		}
		if err := appendSync(a, []byte("{}\n")); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, journalName)); string(b) != "{}\n" {
			t.Errorf("journal = %q", b)
		}
		fi, _ := os.Stat(filepath.Join(dir, journalName))
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("journal mode = %v, want 0600", fi.Mode().Perm())
		}
	})
	t.Run("the private names are accepted where they belong", func(t *testing.T) {
		dir := t.TempDir()
		root := openTestRoot(t, dir, kindConfig)
		mustWrite(t, filepath.Join(dir, ledgerName+".next"), "stale")
		if err := replacePrivate(root, ledgerName, []byte("one")); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, ledgerName)); string(b) != "one" {
			t.Errorf("ledger = %q", b)
		}
		aside, err := setAside(root, ledgerName)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, aside)); string(b) != "one" {
			t.Errorf("set-aside ledger = %q", b)
		}
		if err := mkdirDurable(root, beatsDirName); err != nil {
			t.Fatal(err)
		}
		beats := openTestDir(t, root, beatsDirName)
		if err := writeStaged(beats, "i-h-8-1.beat", nil); err != nil {
			t.Fatal(err)
		}
		if err := unlinkPrivate(beats, "i-h-8-1.beat"); err != nil {
			t.Fatal(err)
		}
		if err := unlinkPrivate(beats, "wf_X"); !errors.Is(err, errNotPrivate) {
			t.Errorf("unlink wf_X in marotte-beats: err = %v, want errNotPrivate", err)
		}
	})
}

func TestTrashfs_TrashRootMustBePrivateAndOnTheSourceMount(t *testing.T) {
	setup := func(t *testing.T) (string, *dirHandle) {
		home := t.TempDir()
		mustWrite(t, filepath.Join(home, "sessions", "keep"), "kas")
		return home, openTestRoot(t, home, kindHome)
	}
	t.Run("a fresh root is made private", func(t *testing.T) {
		_, home := setup(t)
		trash, err := openTrash(home, home)
		if err != nil {
			t.Fatal(err)
		}
		trash.close()
	})
	redirected := []struct {
		name  string
		plant func(t *testing.T, home string)
	}{
		{"a symlink to another folder", func(t *testing.T, home string) {
			if err := os.Symlink(t.TempDir(), filepath.Join(home, trashRootName)); err != nil {
				t.Fatal(err)
			}
		}},
		{"a symlink into KAS's store", func(t *testing.T, home string) {
			if err := os.Symlink(filepath.Join(home, "sessions"), filepath.Join(home, trashRootName)); err != nil {
				t.Fatal(err)
			}
		}},
		{"a group-writable folder", func(t *testing.T, home string) {
			if err := os.Mkdir(filepath.Join(home, trashRootName), 0o770); err != nil {
				t.Fatal(err)
			}
			_ = os.Chmod(filepath.Join(home, trashRootName), 0o770)
		}},
		{"a folder another uid owns", func(t *testing.T, home string) {
			p := filepath.Join(home, trashRootName)
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chown(p, os.Getuid()+1, -1); err != nil {
				t.Skipf("chown refused (%v)", err)
			}
		}},
		{"a regular file", func(t *testing.T, home string) {
			mustWrite(t, filepath.Join(home, trashRootName), "x")
		}},
		{"a folder on another mount", func(t *testing.T, home string) {
			p := filepath.Join(home, trashRootName)
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
			onOtherMount(t, p)
		}},
		{"a bind mount of another folder", func(t *testing.T, home string) {
			p := filepath.Join(home, trashRootName)
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
			tryBindMount(t, t.TempDir(), p)
		}},
	}
	for _, c := range redirected {
		t.Run(c.name, func(t *testing.T) {
			homePath, home := setup(t)
			c.plant(t, homePath)
			before := treeOf(t, filepath.Join(homePath, "sessions"))
			if d, err := openTrash(home, home); !errors.Is(err, ErrTrashRedirected) {
				if d != nil {
					d.close()
				}
				t.Fatalf("err = %v, want ErrTrashRedirected", err)
			}
			if got := treeOf(t, filepath.Join(homePath, "sessions")); !slices.Equal(got, before) {
				t.Errorf("store changed: %v", got)
			}
		})
	}
}

func TestTrashfs_MoveNeverReplacesAndStaysOnOneMount(t *testing.T) {
	homePath := t.TempDir()
	home := openTestRoot(t, homePath, kindHome)
	mustWrite(t, filepath.Join(homePath, "a", "x"), "a")
	mustWrite(t, filepath.Join(homePath, "b", "x"), "b")
	if err := moveNoReplace(home, "a", home, "b"); !errors.Is(err, errExists) {
		t.Errorf("onto an existing name: err = %v, want errExists", err)
	}
	if b, _ := os.ReadFile(filepath.Join(homePath, "b", "x")); string(b) != "b" {
		t.Errorf("destination replaced: %q", b)
	}
	if err := moveNoReplace(home, "a", home, "c"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(homePath, "c", "x")); string(b) != "a" {
		t.Errorf("moved content = %q", b)
	}
	if err := publishLink(home, "c/x", home, "y"); !errors.Is(err, errBadName) {
		t.Errorf("a path as a name: err = %v, want errBadName", err)
	}
	t.Run("a folder on another mount answers ErrCrossMount", func(t *testing.T) {
		if err := os.Mkdir(filepath.Join(homePath, "other"), 0o700); err != nil {
			t.Fatal(err)
		}
		onOtherMount(t, filepath.Join(homePath, "other"))
		if _, err := openDirAt(home, "other"); !errors.Is(err, ErrCrossMount) {
			t.Errorf("openDirAt: err = %v, want ErrCrossMount", err)
		}
	})
	t.Run("a bind-mounted destination answers ErrCrossMount", func(t *testing.T) {
		other := filepath.Join(homePath, "mnt")
		if err := os.Mkdir(other, 0o700); err != nil {
			t.Fatal(err)
		}
		tryBindMount(t, t.TempDir(), other)
		if _, err := openDirAt(home, "mnt"); !errors.Is(err, ErrCrossMount) {
			t.Errorf("openDirAt across a bind: err = %v, want ErrCrossMount", err)
		}
	})
}

func TestTrashfs_ContainmentHoldsAcrossLinksAndMounts(t *testing.T) {
	t.Run("a symlinked folder is never entered", func(t *testing.T) {
		homePath := t.TempDir()
		outside := t.TempDir()
		mustWrite(t, filepath.Join(outside, "sentinel"), "keep")
		if err := os.Symlink(outside, filepath.Join(homePath, "runs")); err != nil {
			t.Fatal(err)
		}
		home := openTestRoot(t, homePath, kindConfig)
		if _, err := openDirAt(home, "runs"); !errors.Is(err, errSymlink) {
			t.Errorf("err = %v, want errSymlink", err)
		}
	})
	t.Run("freeTree unlinks a symlink inside a moved tree and never follows it", func(t *testing.T) {
		homePath := t.TempDir()
		outside := t.TempDir()
		mustWrite(t, filepath.Join(outside, "sentinel"), "keep")
		home := openTestRoot(t, homePath, kindHome)
		trash, err := openTrash(home, home)
		if err != nil {
			t.Fatal(err)
		}
		defer trash.close()
		obj := filepath.Join(homePath, trashRootName, "e.0")
		mustWrite(t, filepath.Join(obj, "deep", "f"), "x")
		if err := os.Symlink(outside, filepath.Join(obj, "deep", "link")); err != nil {
			t.Fatal(err)
		}
		if err := freeTree(trash, "e.0"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(obj); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("object left: %v", err)
		}
		if b, _ := os.ReadFile(filepath.Join(outside, "sentinel")); string(b) != "keep" {
			t.Errorf("sentinel = %q", b)
		}
	})
	t.Run("freeTree frees only in a trash root", func(t *testing.T) {
		homePath := t.TempDir()
		mustWrite(t, filepath.Join(homePath, "sessions", "x"), "kas")
		home := openTestRoot(t, homePath, kindHome)
		if err := freeTree(home, "sessions"); !errors.Is(err, errNotPrivate) {
			t.Errorf("err = %v, want errNotPrivate", err)
		}
		if b, _ := os.ReadFile(filepath.Join(homePath, "sessions", "x")); string(b) != "kas" {
			t.Errorf("store freed")
		}
	})
	t.Run("a folder on another mount inside a moved tree stops the free", func(t *testing.T) {
		homePath := t.TempDir()
		home := openTestRoot(t, homePath, kindHome)
		trash, err := openTrash(home, home)
		if err != nil {
			t.Fatal(err)
		}
		defer trash.close()
		obj := filepath.Join(homePath, trashRootName, "e.0")
		mustWrite(t, filepath.Join(obj, "nested", "sentinel"), "keep")
		onOtherMount(t, filepath.Join(obj, "nested"))
		if err := freeTree(trash, "e.0"); !errors.Is(err, errMountInside) {
			t.Errorf("err = %v, want errMountInside", err)
		}
		if b, _ := os.ReadFile(filepath.Join(obj, "nested", "sentinel")); string(b) != "keep" {
			t.Errorf("sentinel = %q", b)
		}
	})
	t.Run("a mount nested inside a moved tree stops the free and keeps the mount", func(t *testing.T) {
		homePath := t.TempDir()
		home := openTestRoot(t, homePath, kindHome)
		trash, err := openTrash(home, home)
		if err != nil {
			t.Fatal(err)
		}
		defer trash.close()
		obj := filepath.Join(homePath, trashRootName, "e.0")
		if err := os.MkdirAll(filepath.Join(obj, "nested"), 0o700); err != nil {
			t.Fatal(err)
		}
		outside := t.TempDir()
		mustWrite(t, filepath.Join(outside, "sentinel"), "keep")
		tryBindMount(t, outside, filepath.Join(obj, "nested"))
		if err := freeTree(trash, "e.0"); !errors.Is(err, errMountInside) {
			t.Errorf("err = %v, want errMountInside", err)
		}
		if b, _ := os.ReadFile(filepath.Join(outside, "sentinel")); string(b) != "keep" {
			t.Errorf("sentinel = %q", b)
		}
	})
	t.Run("a missing object answers ENOENT", func(t *testing.T) {
		homePath := t.TempDir()
		home := openTestRoot(t, homePath, kindHome)
		trash, err := openTrash(home, home)
		if err != nil {
			t.Fatal(err)
		}
		defer trash.close()
		if err := freeTree(trash, "e.0"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("err = %v, want ENOENT", err)
		}
	})
}

// recordSyncs replaces the fsync seam with one that records each descriptor and succeeds.
func recordSyncs(t *testing.T) *[]int {
	t.Helper()
	var got []int
	prev := fsync
	fsync = func(fd int) error {
		got = append(got, fd)
		return prev(fd)
	}
	t.Cleanup(func() { fsync = prev })
	return &got
}

func TestTrashfs_PowerLossModel(t *testing.T) {
	// Every helper syncs what its change touched before it answers, and a failed sync is that operation's error.
	type env struct {
		home, cfg, trash *dirHandle
		homePath         string
	}
	setup := func(t *testing.T) env {
		homePath, cfgPath := t.TempDir(), t.TempDir()
		home := openTestRoot(t, homePath, kindHome)
		cfg := openTestRoot(t, cfgPath, kindConfig)
		trash, err := openTrash(home, home)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(trash.close)
		mustWrite(t, filepath.Join(homePath, "src", "f"), "x")
		mustWrite(t, filepath.Join(homePath, trashRootName, "e.0", "f"), "x")
		mustWrite(t, filepath.Join(homePath, trashRootName, "e.claim-0"), "stamp")
		return env{home: home, cfg: cfg, trash: trash, homePath: homePath}
	}
	cases := []struct {
		name string
		want func(e env) []int
		run  func(e env) error
	}{
		{
			"moveNoReplace syncs both parents", func(e env) []int { return []int{e.home.fd, e.trash.fd} },
			func(e env) error { return moveNoReplace(e.home, "src", e.trash, "e.1") },
		},
		{
			"publishLink syncs the destination", func(e env) []int { return []int{e.home.fd} },
			func(e env) error { return publishLink(e.trash, "e.claim-0", e.home, "link") },
		},
		{
			"mkdirDurable syncs the parent", func(e env) []int { return []int{e.home.fd} },
			func(e env) error { return mkdirDurable(e.home, "made") },
		},
		{
			"writeStaged syncs its directory", func(e env) []int { return []int{e.home.fd} },
			func(e env) error { return writeStaged(e.home, "staged", []byte("s")) },
		},
		{
			"replacePrivate syncs its directory", func(e env) []int { return []int{e.cfg.fd} },
			func(e env) error { return replacePrivate(e.cfg, ledgerName, []byte("l")) },
		},
		{
			"freeTree syncs the trash root", func(e env) []int { return []int{e.trash.fd} },
			func(e env) error { return freeTree(e.trash, "e.0") },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			synced := recordSyncs(t)
			if err := c.run(e); err != nil {
				t.Fatal(err)
			}
			for _, fd := range c.want(e) {
				if !slices.Contains(*synced, fd) {
					t.Errorf("fd %d not synced; synced %v", fd, *synced)
				}
			}
		})
		t.Run(c.name+", a failed sync is fatal", func(t *testing.T) {
			e := setup(t)
			prev := fsync
			fsync = func(int) error { return unix.EIO }
			t.Cleanup(func() { fsync = prev })
			if err := c.run(e); !errors.Is(err, errNotDurable) {
				t.Errorf("err = %v, want errNotDurable", err)
			}
		})
	}
	t.Run("appendSync syncs the journal and a failed sync is fatal", func(t *testing.T) {
		e := setup(t)
		a, err := openAppendPrivate(e.cfg, journalName, true)
		if err != nil {
			t.Fatal(err)
		}
		defer a.close()
		synced := recordSyncs(t)
		if err := appendSync(a, []byte("{}\n")); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(*synced, int(a.f.Fd())) {
			t.Errorf("journal not synced")
		}
		fsync = func(int) error { return unix.EIO }
		if err := appendSync(a, []byte("{}\n")); !errors.Is(err, errNotDurable) {
			t.Errorf("err = %v, want errNotDurable", err)
		}
	})
}

func TestTrashfs_StagedFileRenewsOnlyUnderItsName(t *testing.T) {
	dirPath := t.TempDir()
	d := openTestRoot(t, dirPath, kindHome)
	h, err := stage(d, "s", []byte("stamp"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	if err := publishLink(d, "s", d, "run.claim"); err != nil {
		t.Fatal(err)
	}
	if err := h.renew(d, "run.claim"); err != nil {
		t.Fatalf("renew under its name: %v", err)
	}
	if err := os.Remove(filepath.Join(dirPath, "run.claim")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dirPath, "run.claim"), "kas")
	if err := h.renew(d, "run.claim"); !errors.Is(err, errLost) {
		t.Errorf("renew after another file took the name: err = %v, want errLost", err)
	}
}

func TestTrashfs_CrashSeamKillsTheChild(t *testing.T) {
	if dir := os.Getenv("MAROTTE_TEST_CRASH_DIR"); dir != "" {
		home, err := openRoot(dir, kindHome)
		if err != nil {
			t.Fatal(err)
		}
		_ = moveNoReplace(home, "src", home, "dst")
		t.Fatal("crashAfter did not end the process")
	}
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "src", "f"), "x")
	cmd := exec.Command(os.Args[0], "-test.run=^TestTrashfs_CrashSeamKillsTheChild$")
	cmd.Env = append(os.Environ(), "MAROTTE_TEST_CRASH_DIR="+dir, crashEnv+"=moveNoReplace")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("child: %v\n%s", err, out.String())
	}
	if ws, ok := exit.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("child did not die by SIGKILL: %v\n%s", err, out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "dst", "f")); string(b) != "x" {
		t.Errorf("the move before the crash is missing: %q", b)
	}
}

// fakeMount makes localType see fd's mount as typ with statfs magic magic.
func fakeMount(t *testing.T, fd int, typ string, magic int64) {
	t.Helper()
	mnt, err := mountID(fd)
	if err != nil {
		t.Fatal(err)
	}
	info := filepath.Join(t.TempDir(), "mountinfo")
	line := "1 0 0:1 / / rw - ext4 /dev/other rw\n" +
		strconv.FormatUint(mnt, 10) + " 1 0:2 / /data rw,relatime shared:1 - " + typ + " /dev/x rw\n"
	mustWrite(t, info, line)
	prevInfo, prevStatfs := mountinfoPath, fstatfs
	mountinfoPath = info
	fstatfs = func(fd int, st *unix.Statfs_t) error {
		if err := prevStatfs(fd, st); err != nil {
			return err
		}
		st.Type = magic
		return nil
	}
	t.Cleanup(func() { mountinfoPath, fstatfs = prevInfo, prevStatfs })
}

func dropMountIDBit(t *testing.T) {
	t.Helper()
	prev := statx
	statx = func(fd int, path string, flags, mask int, st *unix.Statx_t) error {
		err := prev(fd, path, flags, mask, st)
		st.Mask &^= unix.STATX_MNT_ID
		st.Mnt_id = 0
		return err
	}
	t.Cleanup(func() { statx = prev })
}

func TestTrashfs_MountEvidenceNeedsMagicAndType(t *testing.T) {
	cases := []struct {
		name  string
		typ   string
		magic int64
		local bool
	}{
		{"ext4 magic and ext4 type", "ext4", unix.EXT4_SUPER_MAGIC, true},
		{"tmpfs magic and tmpfs type", "tmpfs", unix.TMPFS_MAGIC, true},
		{"ext4 magic passed through a 9p mount", "9p", unix.EXT4_SUPER_MAGIC, false},
		{"ext4 magic on a fuse mount", "fuse.sshfs", unix.EXT4_SUPER_MAGIC, false},
		{"tmpfs magic on an ext4 mount", "ext4", unix.TMPFS_MAGIC, false},
		{"nfs magic and nfs type", "nfs", unix.NFS_SUPER_MAGIC, false},
		{"ext4 magic on ext3", "ext3", unix.EXT4_SUPER_MAGIC, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := openTestRoot(t, t.TempDir(), kindHome)
			fakeMount(t, d.fd, c.typ, c.magic)
			_, err := localType(d)
			if c.local && err != nil {
				t.Errorf("localType = %v, want local", err)
			}
			if !c.local && !errors.Is(err, errUnproven) {
				t.Errorf("localType = %v, want errUnproven", err)
			}
		})
	}
	t.Run("mount id absent from mountinfo", func(t *testing.T) {
		d := openTestRoot(t, t.TempDir(), kindHome)
		info := filepath.Join(t.TempDir(), "mountinfo")
		mustWrite(t, info, "1 0 0:1 / / rw - ext4 /dev/other rw\n")
		prev := mountinfoPath
		mountinfoPath = info
		t.Cleanup(func() { mountinfoPath = prev })
		if _, err := localType(d); !errors.Is(err, errUnproven) {
			t.Errorf("localType = %v, want errUnproven", err)
		}
	})
	t.Run("mountinfo unreadable", func(t *testing.T) {
		d := openTestRoot(t, t.TempDir(), kindHome)
		prev := mountinfoPath
		mountinfoPath = filepath.Join(t.TempDir(), "absent")
		t.Cleanup(func() { mountinfoPath = prev })
		if _, err := localType(d); !errors.Is(err, errUnproven) {
			t.Errorf("localType = %v, want errUnproven", err)
		}
	})
	t.Run("fstatfs fails", func(t *testing.T) {
		d := openTestRoot(t, t.TempDir(), kindHome)
		prev := fstatfs
		fstatfs = func(int, *unix.Statfs_t) error { return unix.EIO }
		t.Cleanup(func() { fstatfs = prev })
		if _, err := localType(d); !errors.Is(err, errUnproven) {
			t.Errorf("localType = %v, want errUnproven", err)
		}
	})
	t.Run("the real mount of a temp folder", func(t *testing.T) {
		d := openTestRoot(t, t.TempDir(), kindHome)
		mnt, err := mountID(d.fd)
		if err != nil {
			t.Fatal(err)
		}
		typ, err := mountType(mnt)
		if err != nil {
			t.Fatalf("mountType of a real mount: %v", err)
		}
		_, allowed := localTypes[typ]
		if _, err := localType(d); allowed != (err == nil) {
			t.Errorf("localType on %s = %v, allow-listed %v", typ, err, allowed)
		}
	})
}

func TestTrashfs_MissingMountIDRefusesOnBothDescriptors(t *testing.T) {
	base := t.TempDir()
	mustWrite(t, filepath.Join(base, "sessions", "f"), "x")
	root := openTestRoot(t, base, kindHome)
	dropMountIDBit(t)
	if d, err := openRoot(base, kindHome); !errors.Is(err, errUnproven) {
		if err == nil {
			d.close()
		}
		t.Errorf("openRoot without a mount id: err = %v, want errUnproven", err)
	}
	if d, err := openDirAt(root, "sessions"); !errors.Is(err, errUnproven) {
		if err == nil {
			d.close()
		}
		t.Errorf("openDirAt without a mount id: err = %v, want errUnproven", err)
	}
	if _, err := localType(root); !errors.Is(err, errUnproven) {
		t.Errorf("localType without a mount id: err = %v, want errUnproven", err)
	}
}

func TestTrashfs_AWorkDirOnItsOwnMountIsItsOwnRoot(t *testing.T) {
	check := func(t *testing.T, base string) {
		t.Helper()
		parent := openTestRoot(t, base, kindConfig)
		if d, err := openDirAt(parent, "work"); !errors.Is(err, ErrCrossMount) {
			if err == nil {
				d.close()
			}
			t.Fatalf("descent into the work dir from another root: err = %v, want ErrCrossMount", err)
		}
		work := openTestRoot(t, filepath.Join(base, "work"), kindWork)
		kiro := openTestDir(t, work, ".kiro")
		workflows := openTestDir(t, kiro, "workflows")
		trash, err := openTrash(kiro, workflows)
		if err != nil {
			t.Fatalf("openTrash under the work dir's own root: %v", err)
		}
		t.Cleanup(trash.close)
		if trash.mnt != work.mnt {
			t.Errorf("trash mount %d, want the work dir's %d", trash.mnt, work.mnt)
		}
		if err := moveNoReplace(workflows, "wf_1", trash, "wf_1-1-aa.0"); err != nil {
			t.Fatalf("move inside the work dir's mount: %v", err)
		}
		if b, _ := os.ReadFile(filepath.Join(base, "work", ".kiro", "marotte-trash", "wf_1-1-aa.0", "f")); string(b) != "x" {
			t.Errorf("moved run dir content = %q", b)
		}
	}
	t.Run("mount id witness", func(t *testing.T) {
		base := t.TempDir()
		mustWrite(t, filepath.Join(base, "work", ".kiro", "workflows", "wf_1", "f"), "x")
		treeOnOtherMount(t, filepath.Join(base, "work"))
		check(t, base)
	})
	t.Run("real bind mount", func(t *testing.T) {
		base, src := t.TempDir(), t.TempDir()
		mustWrite(t, filepath.Join(src, ".kiro", "workflows", "wf_1", "f"), "x")
		if err := os.Mkdir(filepath.Join(base, "work"), 0o700); err != nil {
			t.Fatal(err)
		}
		tryBindMount(t, src, filepath.Join(base, "work"))
		check(t, base)
	})
}

func TestTrashfs_ReplacedVerifiesTheReopen(t *testing.T) {
	cfgPath := t.TempDir()
	cfg := openTestRoot(t, cfgPath, kindConfig)
	r, err := replaceJournal(cfg, []byte("a\n"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := openAppendPrivate(cfg, journalName, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	if err := r.verify(a); err != nil {
		t.Errorf("reopen onto the replaced file: %v", err)
	}
	r, err = replaceJournal(cfg, []byte("b\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := replacePrivate(cfg, journalName, []byte("c\n")); err != nil {
		t.Fatal(err)
	}
	b, err := openAppendPrivate(cfg, journalName, false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	if err := r.verify(b); !errors.Is(err, errLost) {
		t.Errorf("reopen onto another inode: err = %v, want errLost", err)
	}
	if _, err := replaceJournal(openTestRoot(t, t.TempDir(), kindHome), nil); !errors.Is(err, errNotPrivate) {
		t.Errorf("replaceJournal outside the config root: err = %v, want errNotPrivate", err)
	}
}

func TestTrashfs_BeatRenewalDetectsAReplacedName(t *testing.T) {
	homePath := t.TempDir()
	home := openTestRoot(t, homePath, kindHome)
	if err := mkdirDurable(home, beatsDirName); err != nil {
		t.Fatal(err)
	}
	beats := openTestDir(t, home, beatsDirName)
	const name = "i-h-8-1.beat"
	h, err := stage(beats, name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	if err := h.renew(beats, name); err != nil {
		t.Fatalf("renew under its name: %v", err)
	}
	mustWrite(t, filepath.Join(homePath, beatsDirName, "other"), "")
	if err := os.Rename(filepath.Join(homePath, beatsDirName, "other"), filepath.Join(homePath, beatsDirName, name)); err != nil {
		t.Fatal(err)
	}
	if err := h.renew(beats, name); !errors.Is(err, errLost) {
		t.Errorf("renew after a rename replaced the beat: err = %v, want errLost", err)
	}
}
