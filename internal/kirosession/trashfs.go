package kirosession

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// trashfs owns every move, link, write and free the removal makes. Each one is relative to a descriptor opened
// from a locked root one component at a time, so no symlink, bind mount or renamed parent redirects it, and each
// syncs what it changed before it answers (fsync(2): a change not yet synced may be lost on power loss).

const (
	trashRootName = "marotte-trash"
	beatsDirName  = "marotte-beats"
	ledgerName    = "run-ends.json"
	journalName   = "run-removals.jsonl"
	nextSuffix    = ".next"
	beatSuffix    = ".beat"
	installName   = "marotte-install"
	typeTmpfs     = "tmpfs"
	ownerName     = "marotte-owner"
	privateMode   = 0o600
	// stageReadLimit bounds a claim stage read; a stamp is under 200 bytes.
	stageReadLimit = 4 << 10

	opOpenat   = "openat"
	opFstat    = "fstat"
	opUnlinkat = "unlinkat"
	opFstatat  = "fstatat"
	opStatx    = "statx"
)

// Errors the trashfs helpers answer; each leaves the objects it was asked to change where they were.
var (
	errNotPrivate           = errors.New("not one of marotte's private files")
	errBadName              = errors.New("not a single path component")
	errSymlink              = errors.New("a symlink where a folder was expected")
	ErrCrossMount           = errors.New("crosses a mount")
	ErrTrashRedirected      = errors.New("the trash folder is not a private folder of marotte's on the source's filesystem")
	errExists               = errors.New("the destination exists")
	ErrNoReplaceUnsupported = errors.New("this filesystem cannot rename without replacing")
	errMountInside          = errors.New("another filesystem is mounted inside the folder")
	errNotDurable           = errors.New("the disk did not confirm a change")
	errMovedUnsynced        = errors.New("the rename landed but the disk did not confirm it")
	errNotMoved             = errors.New("the rename did not happen")
	errLost                 = errors.New("the name no longer holds this file")
	errUnproven             = errors.New("the folder is not proven to be on a local filesystem")
)

// fsync and linkat are seams so a test can fail a sync or a link; mountOf is one so a test can place a folder on another
// mount where mount(2) is refused; bootNow is one so a test can advance CLOCK_BOOTTIME; listNames is one so a test
// can count a directory's listings.
var (
	fsync     = unix.Fsync
	linkat    = unix.Linkat
	mountOf   = mountID
	bootNow   = bootTime
	listNames = listNamesAt
)

// crashAt names the operation after which a crash test's child process ends by SIGKILL; empty outside those tests.
var crashAt string

func crashAfter(op string) {
	if crashAt != op {
		return
	}
	_ = unix.Kill(unix.Getpid(), unix.SIGKILL)
	// The signal may land after Kill returns; the op must not answer first.
	time.Sleep(time.Minute)
}

func syncFd(fd int) error {
	if err := fsync(fd); err != nil {
		return fmt.Errorf("%w: %w", errNotDurable, err)
	}
	return nil
}

type dirKind int

const (
	kindOther dirKind = iota
	kindConfig
	kindHome
	kindBeats
	kindTrash
	kindWork
)

// dirHandle is an open directory and the mount it lies on. Its kind says which private names the helpers accept in it.
type dirHandle struct {
	path string
	fd   int
	mnt  uint64
	kind dirKind
}

func (d *dirHandle) close() { _ = unix.Close(d.fd) }

// String answers the path d was opened at, for messages; no helper reopens it.
func (d *dirHandle) String() string { return d.path }

func (d *dirHandle) join(name string) string { return d.path + "/" + name }

// work reports whether d is a configured legacy work dir, whose trash root sits in its .kiro.
func (d *dirHandle) work() bool { return d.kind == kindWork }

// dirID answers the identity of the directory d holds open.
func dirID(d *dirHandle) (fileID, error) {
	var st unix.Stat_t
	if err := unix.Fstat(d.fd, &st); err != nil {
		return fileID{}, &fs.PathError{Op: opFstat, Path: d.path, Err: err}
	}
	return fileID{Dev: uint64(st.Dev), Ino: st.Ino}, nil //nolint:unconvert // Stat_t.Dev's width differs between architectures.
}

// syncDirs syncs each non-nil directory: recovery calls it before it trusts a rename it did not see synced.
func syncDirs(dirs ...*dirHandle) error {
	for _, d := range dirs {
		if d == nil {
			continue
		}
		if err := syncFd(d.fd); err != nil {
			return err
		}
	}
	return nil
}

// statAt answers dir/name's own status, never a symlink's target.
func statAt(dir *dirHandle, name string) (unix.Stat_t, error) {
	var st unix.Stat_t
	err := unix.Fstatat(dir.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	return st, err
}

// openRoot opens an authorized root by path: the config folder, KIRO_HOME (both locked) or a configured legacy
// work dir, which may be its own bind mount, so every descent into its .kiro starts at its own handle.
func openRoot(path string, kind dirKind) (*dirHandle, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	mnt, err := mountOf(fd)
	if err != nil {
		_ = unix.Close(fd)
		return nil, &fs.PathError{Op: opStatx, Path: path, Err: err}
	}
	return &dirHandle{path: path, fd: fd, mnt: mnt, kind: kind}, nil
}

func validName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return fmt.Errorf("%w: %q", errBadName, name)
	}
	return nil
}

// openDirAt opens parent/name as a directory on parent's mount, following no symlink.
func openDirAt(parent *dirHandle, name string) (*dirHandle, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	path := parent.path + "/" + name
	fd, err := openDirFd(parent.fd, name)
	switch {
	case errors.Is(err, unix.ELOOP):
		return nil, fmt.Errorf("%w: %s", errSymlink, path)
	case errors.Is(err, unix.EXDEV):
		return nil, fmt.Errorf("%w: %s", ErrCrossMount, path)
	case err != nil:
		return nil, &fs.PathError{Op: opOpenat, Path: path, Err: err}
	}
	mnt, err := mountOf(fd)
	if err != nil {
		_ = unix.Close(fd)
		return nil, &fs.PathError{Op: opStatx, Path: path, Err: err}
	}
	if mnt != parent.mnt {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("%w: %s", ErrCrossMount, path)
	}
	kind := kindOther
	if name == beatsDirName && (parent.kind == kindConfig || parent.kind == kindHome) {
		kind = kindBeats
	}
	return &dirHandle{path: path, fd: fd, mnt: mnt, kind: kind}, nil
}

// openTrash makes and opens parent's marotte-trash, answering ErrTrashRedirected unless it is a directory of
// marotte's uid with no group or other bit, on source's mount.
func openTrash(parent, source *dirHandle) (*dirHandle, error) {
	if err := mkdirDurable(parent, trashRootName); err != nil {
		return nil, err
	}
	d, err := openDirAt(parent, trashRootName)
	if err != nil {
		if errors.Is(err, errNotDurable) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s: %w", ErrTrashRedirected, parent.path+"/"+trashRootName, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(d.fd, &st); err != nil {
		d.close()
		return nil, &fs.PathError{Op: opFstat, Path: d.path, Err: err}
	}
	if !ownedPrivately(&st) || d.mnt != source.mnt {
		d.close()
		return nil, fmt.Errorf("%w: %s", ErrTrashRedirected, d.path)
	}
	d.kind = kindTrash
	return d, nil
}

// ownedPrivately reports whether marotte's uid owns the file and no group or other bit is set.
func ownedPrivately(st *unix.Stat_t) bool {
	return int64(st.Uid) == int64(os.Getuid()) && st.Mode&0o077 == 0
}

// mkdirDurable makes a folder only marotte's uid can enter (EEXIST is fine) and syncs its parent.
func mkdirDurable(parent *dirHandle, name string) error {
	if err := validName(name); err != nil {
		return err
	}
	if err := unix.Mkdirat(parent.fd, name, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
		return &fs.PathError{Op: "mkdirat", Path: parent.path + "/" + name, Err: err}
	}
	return syncFd(parent.fd)
}

// moveNoReplace renames within one mount and never over an existing name. There is no fallback where the kernel
// or filesystem lacks RENAME_NOREPLACE: a plain rename could replace what KAS just wrote. It has three outcomes:
// nil (landed, both parents synced), errNotMoved (nothing moved; it wraps the cause) and errMovedUnsynced (the
// rename landed and a parent sync failed). Only errNotMoved lets a caller treat the object as where it was.
func moveNoReplace(fromDir *dirHandle, fromName string, toDir *dirHandle, toName string) error {
	if err := renameChecked(fromDir, fromName, toDir, toName); err != nil {
		return fmt.Errorf("%w: %w", errNotMoved, err)
	}
	if err := syncFd(fromDir.fd); err != nil {
		return fmt.Errorf("%w: %w", errMovedUnsynced, err)
	}
	if toDir.fd != fromDir.fd {
		if err := syncFd(toDir.fd); err != nil {
			return fmt.Errorf("%w: %w", errMovedUnsynced, err)
		}
	}
	crashAfter("moveNoReplace")
	return nil
}

func renameChecked(fromDir *dirHandle, fromName string, toDir *dirHandle, toName string) error {
	if err := errors.Join(validName(fromName), validName(toName)); err != nil {
		return err
	}
	if fromDir.mnt != toDir.mnt {
		return fmt.Errorf("%w: %s to %s", ErrCrossMount, fromDir.path, toDir.path)
	}
	err := renameNoReplace(fromDir.fd, fromName, toDir.fd, toName)
	switch {
	case errors.Is(err, unix.EEXIST):
		return fmt.Errorf("%w: %s/%s", errExists, toDir.path, toName)
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS):
		return fmt.Errorf("%w: %s", ErrNoReplaceUnsupported, fromDir.path)
	case errors.Is(err, unix.EXDEV):
		return fmt.Errorf("%w: %s to %s", ErrCrossMount, fromDir.path, toDir.path)
	case err != nil:
		return &fs.PathError{Op: "renameat2", Path: fromDir.path + "/" + fromName, Err: err}
	}
	return nil
}

// publishLink links fromDir/fromName at toDir/toName; a link never replaces a name.
func publishLink(fromDir *dirHandle, fromName string, toDir *dirHandle, toName string) error {
	if err := errors.Join(validName(fromName), validName(toName)); err != nil {
		return err
	}
	err := linkat(fromDir.fd, fromName, toDir.fd, toName, 0)
	switch {
	case errors.Is(err, unix.EEXIST):
		return fmt.Errorf("%w: %s/%s", errExists, toDir.path, toName)
	case errors.Is(err, unix.EXDEV):
		return fmt.Errorf("%w: %s to %s", ErrCrossMount, fromDir.path, toDir.path)
	case err != nil:
		return &fs.PathError{Op: "linkat", Path: toDir.path + "/" + toName, Err: err}
	}
	if err := syncFd(toDir.fd); err != nil {
		return err
	}
	crashAfter("publishLink")
	return nil
}

// Staged is a file stage created, written and synced whole, whose descriptor is kept to renew its mtime.
type Staged struct {
	f *os.File
}

func (s *Staged) close() { _ = s.f.Close() }

// id answers the stage's inode, which a published link shares.
func (s *Staged) id() (fileID, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(s.f.Fd()), &st); err != nil {
		return fileID{}, &fs.PathError{Op: opFstat, Path: s.f.Name(), Err: err}
	}
	return statID(&st), nil
}

// statOpened opens dir/name O_RDONLY|O_NOFOLLOW and fstats that one descriptor, so the mode, identity and mtime
// it answers belong to one inode. A symlink answers errSymlink.
func statOpened(dir *dirHandle, name string) (unix.Stat_t, error) {
	var st unix.Stat_t
	if err := validName(name); err != nil {
		return st, err
	}
	fd, err := unix.Openat(dir.fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return st, fmt.Errorf("%w: %s", errSymlink, dir.join(name))
	}
	if err != nil {
		return st, err
	}
	defer unix.Close(fd)
	if err := unix.Fstat(fd, &st); err != nil {
		return st, &fs.PathError{Op: opFstat, Path: dir.join(name), Err: err}
	}
	return st, nil
}

// stage creates dir/name with O_EXCL, writes b, and syncs the file and dir.
func stage(dir *dirHandle, name string, b []byte) (*Staged, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	path := dir.path + "/" + name
	fd, err := unix.Openat(dir.fd, name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, privateMode)
	if err != nil {
		if errors.Is(err, unix.EEXIST) {
			return nil, fmt.Errorf("%w: %s", errExists, path)
		}
		return nil, &fs.PathError{Op: opOpenat, Path: path, Err: err}
	}
	s := &Staged{f: os.NewFile(uintptr(fd), path)}
	if err := writeAll(fd, b); err != nil {
		s.close()
		return nil, &fs.PathError{Op: "write", Path: path, Err: err}
	}
	if err := errors.Join(syncFd(fd), syncFd(dir.fd)); err != nil {
		s.close()
		return nil, err
	}
	crashAfter("stage")
	return s, nil
}

func writeAll(fd int, b []byte) error {
	for len(b) > 0 {
		n, err := unix.Write(fd, b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// writeStaged creates dir/name whole and durably; it never replaces an existing name.
func writeStaged(dir *dirHandle, name string, b []byte) error {
	s, err := stage(dir, name, b)
	if err != nil {
		return err
	}
	s.close()
	return nil
}

// renew touches the stage and answers errLost unless dir/name still holds its inode.
func (s *Staged) renew(dir *dirHandle, name string) error {
	now := unix.NsecToTimeval(time.Now().UnixNano())
	if err := unix.Futimes(int(s.f.Fd()), []unix.Timeval{now, now}); err != nil {
		return &fs.PathError{Op: "futimes", Path: s.f.Name(), Err: err}
	}
	return s.holds(dir, name)
}

func (s *Staged) holds(dir *dirHandle, name string) error {
	var own, at unix.Stat_t
	if err := unix.Fstat(int(s.f.Fd()), &own); err != nil {
		return &fs.PathError{Op: opFstat, Path: s.f.Name(), Err: err}
	}
	err := unix.Fstatat(dir.fd, name, &at, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) || (err == nil && (at.Dev != own.Dev || at.Ino != own.Ino)) {
		return fmt.Errorf("%w: %s/%s", errLost, dir.path, name)
	}
	if err != nil {
		return &fs.PathError{Op: opFstatat, Path: dir.path + "/" + name, Err: err}
	}
	return nil
}

// private reports whether the unlink helper accepts name in dir: the end ledger and the journal (and their
// .next) and the install record's stage in the config root, the owner record's stage in KIRO_HOME, a beat in a
// marotte-beats folder.
func private(dir *dirHandle, name string) bool {
	if validName(name) != nil {
		return false
	}
	switch dir.kind {
	case kindConfig:
		base := strings.TrimSuffix(name, nextSuffix)
		return base == ledgerName || base == journalName || name == installName+nextSuffix
	case kindHome:
		return name == ownerName+nextSuffix
	case kindBeats:
		return strings.HasSuffix(name, beatSuffix) && name != beatSuffix
	case kindOther, kindTrash, kindWork:
	}
	return false
}

func refuse(dir *dirHandle, name string) error {
	return fmt.Errorf("%w: %s/%s", errNotPrivate, dir.path, name)
}

// replacePrivate replaces the ledger or the journal whole through name.next and one rename.
func replacePrivate(dir *dirHandle, name string, b []byte) error {
	r, err := replaceKept(dir, name, b)
	if err != nil {
		return err
	}
	r.close()
	return nil
}

// replaceJournal replaces the journal whole and answers the new file, against which the compaction's reopen is
// verified.
func replaceJournal(dir *dirHandle, b []byte) (*replacedName, error) {
	return replaceKept(dir, journalName, b)
}

func replaceKept(dir *dirHandle, name string, b []byte) (*replacedName, error) {
	if dir.kind != kindConfig || (name != ledgerName && name != journalName) {
		return nil, refuse(dir, name)
	}
	next := name + nextSuffix
	// A .next left by a crash before the rename is never read, and would make every later O_EXCL fail.
	if err := unix.Unlinkat(dir.fd, next, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return nil, &fs.PathError{Op: opUnlinkat, Path: dir.path + "/" + next, Err: err}
	}
	s, err := stage(dir, next, b)
	if err != nil {
		return nil, err
	}
	if err := unix.Renameat(dir.fd, next, dir.fd, name); err != nil {
		s.close()
		return nil, &fs.PathError{Op: "renameat", Path: dir.path + "/" + name, Err: err}
	}
	if err := syncFd(dir.fd); err != nil {
		s.close()
		return nil, fmt.Errorf("%w: %w", errMovedUnsynced, err)
	}
	return &replacedName{f: s.f}, nil
}

// replacedName is the file a replace published, kept open so a later open of its name can be proven to be it.
type replacedName struct {
	f *os.File
}

func (r *replacedName) close() { _ = r.f.Close() }

// verify answers errLost unless a was opened onto the replaced file itself, then closes r.
func (r *replacedName) verify(a appender) error {
	defer r.close()
	var want, got unix.Stat_t
	if err := unix.Fstat(int(r.f.Fd()), &want); err != nil {
		return &fs.PathError{Op: opFstat, Path: r.f.Name(), Err: err}
	}
	if err := unix.Fstat(int(a.f.Fd()), &got); err != nil {
		return &fs.PathError{Op: opFstat, Path: a.f.Name(), Err: err}
	}
	if got.Dev != want.Dev || got.Ino != want.Ino {
		return fmt.Errorf("%w: %s", errLost, a.f.Name())
	}
	return nil
}

// setAside moves an unreadable end ledger to a name no reader opens, and answers that name.
func setAside(dir *dirHandle, name string) (string, error) {
	if dir.kind != kindConfig || name != ledgerName {
		return "", refuse(dir, name)
	}
	aside := name + ".unread-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := renameNoReplace(dir.fd, name, dir.fd, aside); err != nil {
		return "", &fs.PathError{Op: "renameat2", Path: dir.path + "/" + name, Err: err}
	}
	return aside, syncFd(dir.fd)
}

// unlinkPrivate unlinks a beat or a .next stage.
func unlinkPrivate(dir *dirHandle, name string) error {
	if !private(dir, name) || (dir.kind != kindBeats && !strings.HasSuffix(name, nextSuffix)) {
		return refuse(dir, name)
	}
	if err := unix.Unlinkat(dir.fd, name, 0); err != nil {
		return &fs.PathError{Op: opUnlinkat, Path: dir.path + "/" + name, Err: err}
	}
	return syncFd(dir.fd)
}

// appender is the journal's append descriptor. Only appendSync writes through it, so no other code in the package
// holds a writable descriptor.
type appender struct {
	f *os.File
}

func (a appender) close() { _ = a.f.Close() }

// openAppendPrivate opens the journal for append, creating it when create is true. It answers errNotPrivate
// unless the file is a regular file of marotte's uid with no group or other bit.
func openAppendPrivate(dir *dirHandle, name string, create bool) (appender, error) {
	if dir.kind != kindConfig || name != journalName {
		return appender{}, refuse(dir, name)
	}
	path := dir.path + "/" + name
	fd, err := openJournalFd(dir, name, create)
	if err != nil {
		return appender{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return appender{}, &fs.PathError{Op: opFstat, Path: path, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || !ownedPrivately(&st) {
		_ = unix.Close(fd)
		return appender{}, refuse(dir, name)
	}
	return appender{f: os.NewFile(uintptr(fd), path)}, nil
}

func openJournalFd(dir *dirHandle, name string, create bool) (int, error) {
	path := dir.path + "/" + name
	const flags = unix.O_WRONLY | unix.O_APPEND | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if create {
		fd, err := unix.Openat(dir.fd, name, flags|unix.O_CREAT|unix.O_EXCL, privateMode)
		if err == nil {
			if serr := syncFd(dir.fd); serr != nil {
				_ = unix.Close(fd)
				return -1, serr
			}
			return fd, nil
		}
		if !errors.Is(err, unix.EEXIST) {
			return -1, &fs.PathError{Op: opOpenat, Path: path, Err: err}
		}
	}
	fd, err := unix.Openat(dir.fd, name, flags, 0)
	if errors.Is(err, unix.ELOOP) {
		return -1, refuse(dir, name)
	}
	if err != nil {
		return -1, &fs.PathError{Op: opOpenat, Path: path, Err: err}
	}
	return fd, nil
}

// appendSync appends line whole and syncs it; any error leaves the line's durability unknown and is fatal to the
// operation it was to allow.
func appendSync(a appender, line []byte) error {
	n, err := unix.Write(int(a.f.Fd()), line)
	if err == nil && n != len(line) {
		err = fmt.Errorf("short write: %d of %d bytes", n, len(line))
	}
	if err != nil {
		return &fs.PathError{Op: "write", Path: a.f.Name(), Err: err}
	}
	if err := syncFd(int(a.f.Fd())); err != nil {
		return err
	}
	crashAfter("appendSync")
	return nil
}

// freeStage unlinks a claim stage from a trash root when its bytes hash to sum; it answers false, changing
// nothing, for any other content. A stage shares its inode with the published run.claim, which stays.
func freeStage(trash *dirHandle, name, sum string) (bool, error) {
	if trash.kind != kindTrash {
		return false, refuse(trash, name)
	}
	b, err := readSmall(trash, name, stageReadLimit)
	if err != nil {
		return false, err
	}
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != sum {
		return false, nil
	}
	if err := unix.Unlinkat(trash.fd, name, 0); err != nil {
		return false, &fs.PathError{Op: opUnlinkat, Path: trash.join(name), Err: err}
	}
	return true, syncFd(trash.fd)
}

// freeTree frees a moved object at its trash name, children first. It never enters another mount: a nested mount
// or an EBUSY (a mount point, unlink(2)) stops the free with errMountInside and leaves the rest in place.
func freeTree(trash *dirHandle, name string) error {
	if trash.kind != kindTrash {
		return refuse(trash, name)
	}
	if err := freeAt(trash, name); err != nil {
		return err
	}
	return syncFd(trash.fd)
}

func freeAt(parent *dirHandle, name string) error {
	path := parent.path + "/" + name
	var st unix.Stat_t
	if err := unix.Fstatat(parent.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return &fs.PathError{Op: opFstatat, Path: path, Err: err}
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		if err := freeChildren(parent, name); err != nil {
			return err
		}
	}
	flags := 0
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		flags = unix.AT_REMOVEDIR
	}
	err := unix.Unlinkat(parent.fd, name, flags)
	switch {
	case errors.Is(err, unix.EBUSY):
		return fmt.Errorf("%w: %s", errMountInside, path)
	case err != nil:
		return &fs.PathError{Op: opUnlinkat, Path: path, Err: err}
	}
	return nil
}

func freeChildren(parent *dirHandle, name string) error {
	d, err := openDirAt(parent, name)
	if errors.Is(err, ErrCrossMount) {
		return fmt.Errorf("%w: %s", errMountInside, parent.path+"/"+name)
	}
	if err != nil {
		return err
	}
	defer d.close()
	names, err := listNames(d)
	if err != nil {
		return err
	}
	for _, child := range names {
		if err := freeAt(d, child); err != nil {
			return err
		}
	}
	return nil
}

// listNamesAt reads d's entries through a fresh open of ".": a dup(2) shares d's directory offset, so a second
// listing through one would start at the end and see nothing.
func listNamesAt(d *dirHandle) ([]string, error) {
	fd, err := unix.Openat(d.fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: opOpenat, Path: d.path, Err: err}
	}
	list := os.NewFile(uintptr(fd), d.path)
	defer func() { _ = list.Close() }()
	return list.Readdirnames(-1)
}

// readSmall reads dir/name whole when it is a regular file of at most limit bytes, following no symlink.
func readSmall(dir *dirHandle, name string, limit int) ([]byte, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	path := dir.path + "/" + name
	fd, err := unix.Openat(dir.fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: opOpenat, Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if serr := unix.Fstat(fd, &st); serr != nil {
		return nil, &fs.PathError{Op: opFstat, Path: path, Err: serr}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size > int64(limit) {
		return nil, fmt.Errorf("%w: %s is not a regular file of at most %d bytes", errNotPrivate, path, limit)
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, &fs.PathError{Op: "read", Path: path, Err: err}
	}
	if len(b) > limit {
		return nil, fmt.Errorf("%w: %s grew past %d bytes", errNotPrivate, path, limit)
	}
	return b, nil
}
