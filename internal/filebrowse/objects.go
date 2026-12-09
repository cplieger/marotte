package filebrowse

// The deny list by object: a protected directory moved under a browse root, with an empty
// directory left at its name, escapes every path spelling. Its (st_dev, st_ino), recorded when the
// protection is built, does not move with the name.

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"golang.org/x/sys/unix"
)

// errProtectedObject is a target that is, or lies under, a protected directory by object. It reads
// as the lexical refusal, so the answer does not tell a moved directory from a listed one.
var errProtectedObject = errors.New("access denied: protected path")

// objectDirFlags opens a directory for the walk up; ".." is never a symlink. O_PATH needs no read
// permission, so a 0711 ancestor does not end the walk.
const objectDirFlags = unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC

// protectsObject reports whether id is a protected directory.
func (s Sensitive) protectsObject(id dirID) bool {
	return slices.Contains(s.objects, id)
}

// withObject records the directory at path; a path that cannot be stated has no object to protect.
func withObject(objects []dirID, path string) []dirID {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return objects
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return objects
	}
	id := dirID{dev: st.Dev, ino: st.Ino}
	if slices.Contains(objects, id) {
		return objects
	}
	return append(objects, id)
}

// underProtectedObject walks from dir up through ".." to / and reports whether dir or a directory
// above it is a protected directory.
func (s Sensitive) underProtectedObject(dir *os.File) (bool, error) {
	if len(s.objects) == 0 {
		return false, nil
	}
	conn, err := dir.SyscallConn()
	if err != nil {
		return false, err
	}
	var protected bool
	var walkErr error
	if ctlErr := conn.Control(func(fd uintptr) {
		protected, walkErr = s.UnderProtectedObject(int(fd))
	}); ctlErr != nil {
		return false, ctlErr
	}
	return protected, walkErr
}

// UnderProtectedObject reports whether the open directory fd, or a directory above it, is a
// protected directory by object, walking ".." to /. fd stays open and its offset untouched.
func (s Sensitive) UnderProtectedObject(fd int) (bool, error) {
	if len(s.objects) == 0 {
		return false, nil
	}
	cur, err := unix.Openat(fd, ".", objectDirFlags, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = unix.Close(cur) }()
	var st unix.Stat_t
	if err := unix.Fstat(cur, &st); err != nil {
		return false, err
	}
	for {
		if s.protectsObject(dirID{dev: st.Dev, ino: st.Ino}) {
			return true, nil
		}
		parent, err := unix.Openat(cur, "..", objectDirFlags, 0)
		if err != nil {
			return false, err
		}
		var pst unix.Stat_t
		if err := unix.Fstat(parent, &pst); err != nil {
			_ = unix.Close(parent)
			return false, err
		}
		if pst.Dev == st.Dev && pst.Ino == st.Ino {
			_ = unix.Close(parent)
			return false, nil
		}
		_ = unix.Close(cur)
		cur, st = parent, pst
	}
}

// refuseProtectedObject refuses l when its nearest existing directory (l itself, else the first
// ancestor inside the mount that exists) lies under a protected directory; a walk that fails
// refuses too. A directory that cannot be opened is left to the route's own open, which fails the
// same way.
func (h *Handler) refuseProtectedObject(l loc) error {
	deny := h.deny()
	if len(deny.objects) == 0 {
		return nil
	}
	f := nearestDir(l)
	if f == nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	if protected, err := deny.underProtectedObject(f); err != nil || protected {
		return errProtectedObject
	}
	return nil
}

// nearestDir opens l's nearest existing directory through the pinned descent, or nil when none
// can be opened.
func nearestDir(l loc) *os.File {
	for abs := l.abs; ; abs = filepath.Dir(abs) {
		f, err := openPinnedRoot(loc{m: l.m, abs: abs})
		if err == nil {
			if info, statErr := f.Stat(); statErr == nil && info.IsDir() {
				return f
			}
			_ = f.Close()
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if abs == l.m.dir {
			return nil
		}
	}
}

// skipsObject reports whether the open directory f is a protected directory, for the recursive
// walks: their roots passed refuseProtectedObject, so only the directory itself is compared.
func (s Sensitive) skipsObject(f *os.File) bool {
	if len(s.objects) == 0 {
		return false
	}
	id, err := dirIdentity(f)
	return err == nil && s.protectsObject(id)
}
