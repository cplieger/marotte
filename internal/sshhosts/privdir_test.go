package sshhosts

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// openTestDir opens dir as the locked SSH directory object would be, without the ssh probe.
func openTestDir(t *testing.T, dir string) *Dir {
	t.Helper()
	f, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return &Dir{f: f, Path: dir}
}

// treeOf records every path under root with its mode and bytes (a symlink's target for a link).
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		v := fi.Mode().String()
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			v += " -> " + target
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += " " + string(b)
		}
		out[p] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wantForeign(t *testing.T, err error) {
	t.Helper()
	var de *DirError
	if !errors.As(err, &de) || de.Reason != ReasonTxDirForeign {
		t.Fatalf("err = %v, want %s", err, ReasonTxDirForeign)
	}
}

func TestTxDirRefusesForeign(t *testing.T) {
	uid := os.Getuid()
	cases := map[string]func(t *testing.T, dir, outside string){
		"symlink": func(t *testing.T, dir, outside string) {
			if err := os.Symlink(outside, filepath.Join(dir, privDirName)); err != nil {
				t.Fatal(err)
			}
		},
		"mode 0755": func(t *testing.T, dir, _ string) {
			mustMkdir(t, filepath.Join(dir, privDirName), 0o755)
		},
		"files without owner": func(t *testing.T, dir, _ string) {
			p := filepath.Join(dir, privDirName)
			mustMkdir(t, p, 0o700)
			mustWrite(t, filepath.Join(p, "stray"), "x")
		},
		"other owner text": func(t *testing.T, dir, _ string) {
			p := filepath.Join(dir, privDirName)
			mustMkdir(t, p, 0o700)
			mustWrite(t, filepath.Join(p, privOwnerName), "someone else's\n")
		},
		"other uid": func(t *testing.T, dir, _ string) {
			if uid != 0 {
				t.Skip("chown to another uid needs root")
			}
			p := filepath.Join(dir, privDirName)
			mustMkdir(t, p, 0o700)
			if err := os.Chown(p, 4242, 4242); err != nil {
				t.Fatal(err)
			}
		},
		"tx symlink outside": func(t *testing.T, dir, outside string) {
			p := filepath.Join(dir, privDirName)
			mustMkdir(t, p, 0o700)
			mustWrite(t, filepath.Join(p, privOwnerName), string(ownerText(uid)))
			if err := os.Chmod(filepath.Join(p, privOwnerName), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(p, privTx)); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			dir := newTestDir(t)
			outside := filepath.Join(t.TempDir(), "outside")
			mustMkdir(t, outside, 0o700)
			mustWrite(t, filepath.Join(outside, "keep"), "outside bytes")
			setup(t, dir, outside)
			before, beforeOut := treeOf(t, dir), treeOf(t, outside)
			p, err := openPrivate(openTestDir(t, dir), uid, PrivSeams{})
			if err == nil {
				_ = p.Close()
			}
			wantForeign(t, err)
			if after := treeOf(t, dir); !maps.Equal(before, after) {
				t.Errorf("~/.ssh changed:\nbefore %v\nafter  %v", before, after)
			}
			if after := treeOf(t, outside); !maps.Equal(beforeOut, after) {
				t.Errorf("outside changed:\nbefore %v\nafter  %v", beforeOut, after)
			}
		})
	}
}

func TestEmptyMarotteDirAdopted(t *testing.T) {
	uid := os.Getuid()
	for name, pre := range map[string]bool{"fresh": false, "empty 0700": true} {
		t.Run(name, func(t *testing.T) {
			dir := newTestDir(t)
			if pre {
				mustMkdir(t, filepath.Join(dir, privDirName), 0o700)
			}
			p, err := openPrivate(openTestDir(t, dir), uid, PrivSeams{})
			if err != nil {
				t.Fatalf("openPrivate: %v", err)
			}
			_ = p.Close()
			got, err := os.ReadFile(filepath.Join(dir, privDirName, privOwnerName))
			if err != nil || string(got) != string(ownerText(uid)) {
				t.Errorf("owner = %q, %v", got, err)
			}
			for _, sub := range []string{privTx, privRun, privDisplaced, privRecovered} {
				fi, err := os.Lstat(filepath.Join(dir, privDirName, sub))
				if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
					t.Errorf("%s: %v %v", sub, fi, err)
				}
			}
			again, err := openPrivate(openTestDir(t, dir), uid, PrivSeams{})
			if err != nil {
				t.Fatalf("second openPrivate: %v", err)
			}
			_ = again.Close()
		})
	}
}

// TestPrivateDirRefusesOtherMount: a .marotte bind-mounted from another deployment is refused before its owner
// is read or written, so the other deployment's private tree sees zero mutations.
func TestPrivateDirRefusesOtherMount(t *testing.T) {
	uid := os.Getuid()
	t.Run("mount id differs", func(t *testing.T) {
		dir := newTestDir(t)
		mustMkdir(t, filepath.Join(dir, privDirName), 0o700)
		d := openTestDir(t, dir)
		dirfd := int(d.f.Fd())
		seams := PrivSeams{MountID: func(fd int) (uint64, error) {
			if fd == dirfd {
				return 1, nil
			}
			return 2, nil
		}}
		before := treeOf(t, dir)
		p, err := openPrivate(d, uid, seams)
		if err == nil {
			_ = p.Close()
		}
		wantForeign(t, err)
		if after := treeOf(t, dir); !maps.Equal(before, after) {
			t.Errorf("tree changed:\nbefore %v\nafter  %v", before, after)
		}
	})
	t.Run("openat2 EXDEV", func(t *testing.T) {
		dir := newTestDir(t)
		mustMkdir(t, filepath.Join(dir, privDirName), 0o700)
		seams := PrivSeams{Openat2: func(int, string, *unix.OpenHow) (int, error) { return -1, unix.EXDEV }}
		before := treeOf(t, dir)
		p, err := openPrivate(openTestDir(t, dir), uid, seams)
		if err == nil {
			_ = p.Close()
		}
		wantForeign(t, err)
		if after := treeOf(t, dir); !maps.Equal(before, after) {
			t.Errorf("tree changed:\nbefore %v\nafter  %v", before, after)
		}
	})
	t.Run("no mount id leaves the tree unchecked", func(t *testing.T) {
		dir := newTestDir(t)
		seams := PrivSeams{MountID: func(int) (uint64, error) { return 0, errNoMountID }}
		p, err := openPrivate(openTestDir(t, dir), uid, seams)
		if err != nil {
			t.Fatalf("openPrivate: %v", err)
		}
		defer func() { _ = p.Close() }()
		if p.mountChecked {
			t.Error("mountChecked = true without a mount ID")
		}
	})
}

func mustMkdir(t *testing.T, p string, perm os.FileMode) {
	t.Helper()
	if err := os.Mkdir(p, perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, perm); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p, data string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}
