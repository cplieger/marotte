package sshhosts

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// errCrash is the process death crashFS injects: the failing call and every later one answer it.
var errCrash = errors.New("crashfs: process death")

// crashOp is one change the page cache holds until the fsync of ino makes it durable: the file itself for data
// and mode changes, the parent directory (the destination's for a rename) for an entry change.
type crashOp struct {
	external    func(root string)
	kind        string
	path, path2 string
	data        []byte
	off         int64
	ino         uint64
	flags       uint
	mode        uint32
	durable     bool
}

// crashFS is fsx over a real tree under root that records each change as pending until its fsync. The real tree
// is what survives a process death; PowerLoss rebuilds what survives a power loss from the tree as it was at
// construction plus the durable changes and the chosen pending ones, replayed in order.
type crashFS struct {
	t       *testing.T
	root    string
	base    string
	ops     []*crashOp
	calls   int
	crashAt int
	dead    bool
}

var _ fsx = (*crashFS)(nil)

func newCrashFS(t *testing.T, root string) *crashFS {
	t.Helper()
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	c := &crashFS{t: t, root: real, base: t.TempDir()}
	copyTree(t, real, c.base)
	return c
}

// CrashAt makes the n-th fsx call (counting from 1) and every later one fail with errCrash; 0 never crashes.
func (c *crashFS) CrashAt(n int) { c.crashAt = n }

// Calls is how many fsx calls ran, the seam count a crash-point loop walks.
func (c *crashFS) Calls() int { return c.calls }

func (c *crashFS) step() error {
	c.calls++
	if c.dead || c.calls == c.crashAt {
		c.dead = true
		return errCrash
	}
	return nil
}

func (c *crashFS) rel(fd int) string {
	c.t.Helper()
	target, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if err != nil {
		c.t.Fatalf("crashfs: descriptor %d: %v", fd, err)
	}
	rel, err := filepath.Rel(c.root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		c.t.Fatalf("crashfs: descriptor %d names %s, outside %s", fd, target, c.root)
	}
	return rel
}

func (c *crashFS) ino(fd int) uint64 {
	c.t.Helper()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		c.t.Fatalf("crashfs: fstat %d: %v", fd, err)
	}
	return st.Ino
}

func (c *crashFS) modeAt(dirfd int, name string) uint32 {
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		c.t.Fatalf("crashfs: stat %s: %v", name, err)
	}
	return st.Mode & 0o7777
}

func (c *crashFS) record(op *crashOp) { c.ops = append(c.ops, op) }

func (c *crashFS) Mkdirat(dirfd int, name string, mode uint32) error {
	if err := c.step(); err != nil {
		return err
	}
	if err := (osFS{}).Mkdirat(dirfd, name, mode); err != nil {
		return err
	}
	c.record(&crashOp{kind: "mkdir", path: filepath.Join(c.rel(dirfd), name), mode: c.modeAt(dirfd, name), ino: c.ino(dirfd)})
	return nil
}

func (c *crashFS) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	if err := c.step(); err != nil {
		return -1, err
	}
	var st unix.Stat_t
	existed := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil
	fd, err := (osFS{}).Openat(dirfd, name, flags, mode)
	if err != nil {
		return fd, err
	}
	path := filepath.Join(c.rel(dirfd), name)
	switch {
	case flags&unix.O_CREAT != 0 && !existed:
		c.record(&crashOp{kind: "create", path: path, mode: c.modeAt(dirfd, name), ino: c.ino(dirfd)})
	case flags&unix.O_TRUNC != 0 && existed:
		c.record(&crashOp{kind: "truncate", path: path, ino: c.ino(fd)})
	}
	return fd, nil
}

func (c *crashFS) Write(fd int, data []byte) (int, error) {
	if err := c.step(); err != nil {
		return 0, err
	}
	fl, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		c.t.Fatalf("crashfs: fcntl %d: %v", fd, err)
	}
	var off int64
	if fl&unix.O_APPEND != 0 {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			c.t.Fatalf("crashfs: fstat %d: %v", fd, err)
		}
		off = st.Size
	} else if off, err = unix.Seek(fd, 0, 1); err != nil {
		c.t.Fatalf("crashfs: seek %d: %v", fd, err)
	}
	n, err := (osFS{}).Write(fd, data)
	if n > 0 {
		c.record(&crashOp{kind: "write", path: c.rel(fd), off: off, data: append([]byte(nil), data[:n]...), ino: c.ino(fd)})
	}
	return n, err
}

func (c *crashFS) Fchmod(fd int, mode uint32) error {
	if err := c.step(); err != nil {
		return err
	}
	if err := (osFS{}).Fchmod(fd, mode); err != nil {
		return err
	}
	c.record(&crashOp{kind: "chmod", path: c.rel(fd), mode: mode, ino: c.ino(fd)})
	return nil
}

func (c *crashFS) Fsync(fd int) error {
	if err := c.step(); err != nil {
		return err
	}
	if err := (osFS{}).Fsync(fd); err != nil {
		return err
	}
	ino := c.ino(fd)
	for _, op := range c.ops {
		if op.ino == ino {
			op.durable = true
		}
	}
	return nil
}

func (c *crashFS) Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
	if err := c.step(); err != nil {
		return err
	}
	from, to := filepath.Join(c.rel(olddirfd), oldname), filepath.Join(c.rel(newdirfd), newname)
	if err := (osFS{}).Renameat2(olddirfd, oldname, newdirfd, newname, flags); err != nil {
		return err
	}
	c.record(&crashOp{kind: "rename", path: from, path2: to, flags: flags, ino: c.ino(newdirfd)})
	return nil
}

func (c *crashFS) Unlinkat(dirfd int, name string, flags int) error {
	if err := c.step(); err != nil {
		return err
	}
	path := filepath.Join(c.rel(dirfd), name)
	if err := (osFS{}).Unlinkat(dirfd, name, flags); err != nil {
		return err
	}
	c.record(&crashOp{kind: "unlink", path: path, flags: uint(flags), ino: c.ino(dirfd)})
	return nil
}

func (c *crashFS) Close(fd int) error { return (osFS{}).Close(fd) }

// External runs another program's durable change (an editor's synced save) on the real tree now, and replays it
// in its place in every PowerLoss tree.
func (c *crashFS) External(change func(root string)) {
	change(c.root)
	c.record(&crashOp{kind: "external", external: change, durable: true})
}

// Pending is the indexes of the changes a power loss could drop, in the order they happened.
func (c *crashFS) Pending() []int {
	var out []int
	for i, op := range c.ops {
		if !op.durable {
			out = append(out, i)
		}
	}
	return out
}

// PowerLoss is a new tree holding the construction-time tree plus every durable change and each pending change
// keep selects. A change whose name a dropped change never made is skipped, as the kernel never had it on disk.
func (c *crashFS) PowerLoss(keep func(op int) bool) string {
	c.t.Helper()
	dst := c.t.TempDir()
	copyTree(c.t, c.base, dst)
	for i, op := range c.ops {
		if op.durable || keep(i) {
			op.apply(dst)
		}
	}
	return dst
}

func (op *crashOp) apply(root string) {
	p, p2 := filepath.Join(root, op.path), filepath.Join(root, op.path2)
	switch op.kind {
	case "mkdir":
		if os.Mkdir(p, 0o700) == nil {
			_ = os.Chmod(p, fs.FileMode(op.mode))
		}
	case "create":
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
			_ = f.Close()
			_ = os.Chmod(p, fs.FileMode(op.mode))
		}
	case "truncate":
		_ = os.Truncate(p, 0)
	case "write":
		if f, err := os.OpenFile(p, os.O_WRONLY, 0); err == nil {
			_, _ = f.WriteAt(op.data, op.off)
			_ = f.Close()
		}
	case "chmod":
		_ = os.Chmod(p, fs.FileMode(op.mode))
	case "rename":
		_ = unix.Renameat2(unix.AT_FDCWD, p, unix.AT_FDCWD, p2, op.flags)
	case "unlink":
		_ = unix.Unlinkat(unix.AT_FDCWD, p, int(op.flags))
	case "external":
		op.external(root)
	}
}

// forEachSubset calls fn once per subset of pending, so a test asserts its invariant on every power-loss outcome.
func forEachSubset(t *testing.T, pending []int, fn func(keep func(op int) bool)) {
	t.Helper()
	if len(pending) > 12 {
		t.Fatalf("crashfs: %d pending changes is too many subsets to walk", len(pending))
	}
	for mask := range 1 << len(pending) {
		kept := map[int]bool{}
		for bit, op := range pending {
			if mask&(1<<bit) != 0 {
				kept[op] = true
			}
		}
		fn(func(op int) bool { return kept[op] })
	}
}

// copyTree copies src into the existing dst, keeping modes and symlinks.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		to := filepath.Join(dst, rel)
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case fi.IsDir():
			if rel != "." {
				if err := os.Mkdir(to, 0o700); err != nil {
					return err
				}
			}
			return os.Chmod(to, fi.Mode().Perm())
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := os.WriteFile(to, data, 0o600); err != nil {
				return err
			}
			return os.Chmod(to, fi.Mode().Perm())
		}
	})
	if err != nil {
		t.Fatalf("crashfs: copy %s: %v", src, err)
	}
}

// relTree describes every entry under root by kind, mode and content, for whole-tree comparisons.
func relTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if rel == "." {
			return nil
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(path)
			out[rel] = "l " + target
		case fi.IsDir():
			out[rel] = "d " + strconv.FormatUint(uint64(fi.Mode().Perm()), 8)
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[rel] = "f " + strconv.FormatUint(uint64(fi.Mode().Perm()), 8) + " " + string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("crashfs: walk %s: %v", root, err)
	}
	return out
}
