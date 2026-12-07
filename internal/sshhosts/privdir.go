package sshhosts

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// reasonTxDirForeign refuses a ~/.ssh/.marotte that marotte did not make for this directory.
const reasonTxDirForeign = "tx_dir_foreign"

// Names inside ~/.ssh/.marotte.
const (
	privDirName   = ".marotte"
	privOwnerName = "owner"
	privTx        = "tx"
	privRun       = "run"
	privDisplaced = "displaced"
	privRecovered = "recovered"
)

// ownerFileMax bounds the owner read: the text is one short line, so anything longer is not marotte's.
const ownerFileMax = 4096

// ownerText is what marotte writes into .marotte/owner; a directory whose owner says anything else is not adopted.
func ownerText(uid int) []byte {
	return fmt.Appendf(nil, "marotte transaction directory, uid %d; files here are recovery copies, see Settings → Integrations\n", uid)
}

// privSeams replaces the kernel calls a test cannot make fail otherwise. Nil fields use unix.Openat2 and statx.
type privSeams struct {
	Openat2 func(dirfd int, path string, how *unix.OpenHow) (int, error)
	MountID func(fd int) (uint64, error)
}

// errNoMountID is a kernel that cannot report a mount ID (statx without STATX_MNT_ID).
var errNoMountID = errors.New("statx reports no mount ID")

func statxMountID(fd int) (uint64, error) {
	var stx unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_STATX_SYNC_AS_STAT, unix.STATX_MNT_ID, &stx); err != nil {
		return 0, err
	}
	if stx.Mask&unix.STATX_MNT_ID == 0 {
		return 0, errNoMountID
	}
	return stx.Mnt_id, nil
}

// privDir is ~/.ssh/.marotte and its subdirectories, each opened once from its parent's descriptor.
type privDir struct {
	root, tx, run, displaced, recovered *os.File
	seams                               privSeams
	// mountChecked is false on a kernel without openat2 or a statx mount ID: nothing proves the tree is not
	// another mount, so recovery removes nothing under it.
	mountChecked bool
	mountID      uint64
}

// Close releases every descriptor.
func (p *privDir) Close() error {
	var errs []error
	for _, f := range []*os.File{p.tx, p.run, p.displaced, p.recovered, p.root} {
		if f != nil {
			errs = append(errs, f.Close())
		}
	}
	return errors.Join(errs...)
}

func foreign(detail string) error {
	return &dirError{Reason: reasonTxDirForeign, Detail: detail}
}

// openPrivate establishes ~/.ssh/.marotte under the locked d and opens its subdirectories. The private tree is
// reached from d's descriptor with no symlink and no mount crossing, and its mount ID must equal Dir's, so a
// .marotte bind-mounted from another deployment is refused before any owner read or write touches it.
func openPrivate(d *Dir, uid int, seams privSeams) (*privDir, error) {
	if seams.Openat2 == nil {
		seams.Openat2 = unix.Openat2
	}
	if seams.MountID == nil {
		seams.MountID = statxMountID
	}
	p := &privDir{seams: seams, mountChecked: true}
	dirfd := int(d.f.Fd())
	switch id, err := seams.MountID(dirfd); {
	case err == nil:
		p.mountID = id
	case errors.Is(err, errNoMountID), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EINVAL):
		p.mountChecked = false
	default:
		return nil, &dirError{Reason: "statx " + d.Path, Detail: err.Error()}
	}
	created := true
	if err := unix.Mkdirat(dirfd, privDirName, 0o700); err != nil {
		if !errors.Is(err, unix.EEXIST) {
			return nil, &dirError{Reason: "mkdir " + privDirName, Detail: err.Error()}
		}
		created = false
	}
	root, err := p.openSub(d.f, privDirName, uid)
	if err != nil {
		return nil, err
	}
	p.root = root
	if err := p.adopt(d.f, uid, created); err != nil {
		_ = p.Close()
		return nil, err
	}
	for _, sub := range []struct {
		dst  **os.File
		name string
	}{{&p.tx, privTx}, {&p.run, privRun}, {&p.displaced, privDisplaced}, {&p.recovered, privRecovered}} {
		f, err := p.establishSub(sub.name, uid)
		if err != nil {
			_ = p.Close()
			return nil, err
		}
		*sub.dst = f
	}
	return p, nil
}

// adopt requires .marotte's owner text, writing it into a directory this start made or found empty (a crash
// between mkdirat and the owner write).
func (p *privDir) adopt(dir *os.File, uid int, created bool) error {
	want := ownerText(uid)
	if !created {
		got, err := p.readOwner()
		switch {
		case err == nil && bytes.Equal(got, want):
			return nil
		case err == nil:
			return foreign("~/.ssh/.marotte/owner is not marotte's for uid " + strconv.Itoa(uid))
		case !errors.Is(err, unix.ENOENT):
			return foreign(err.Error())
		}
		empty, err := dirEmpty(p.root)
		if err != nil {
			return foreign(err.Error())
		}
		if !empty {
			return foreign("~/.ssh/.marotte holds files but no owner")
		}
	}
	if err := writeExcl(p.root, privOwnerName, want, 0o600); err != nil {
		return &dirError{Reason: "write " + privDirName + "/" + privOwnerName, Detail: err.Error()}
	}
	if err := p.root.Sync(); err != nil {
		return &dirError{Reason: "sync " + privDirName, Detail: err.Error()}
	}
	if err := dir.Sync(); err != nil {
		return &dirError{Reason: "sync ~/.ssh", Detail: err.Error()}
	}
	return nil
}

func (p *privDir) readOwner() ([]byte, error) {
	fd, err := p.open(p.root, privOwnerName, unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), privOwnerName)
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("~/.ssh/.marotte/owner is not a regular file")
	}
	return io.ReadAll(io.LimitReader(f, ownerFileMax))
}

// establishSub makes a subdirectory of .marotte when absent and opens it with the same checks as .marotte.
func (p *privDir) establishSub(name string, uid int) (*os.File, error) {
	switch err := unix.Mkdirat(int(p.root.Fd()), name, 0o700); {
	case err == nil:
		if serr := p.root.Sync(); serr != nil {
			return nil, &dirError{Reason: "sync " + privDirName, Detail: serr.Error()}
		}
	case !errors.Is(err, unix.EEXIST):
		return nil, &dirError{Reason: "mkdir " + privDirName + "/" + name, Detail: err.Error()}
	}
	return p.openSub(p.root, name, uid)
}

// openSub opens name under parent as a directory owned by uid with mode 0700 on the same mount as Dir. mkdirat's
// mode is masked by the umask, so a directory this start made gets its mode set before the check.
func (p *privDir) openSub(parent *os.File, name string, uid int) (*os.File, error) {
	fd, err := p.open(parent, name, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		if errors.Is(err, unix.EXDEV) {
			return nil, foreign("~/.ssh/.marotte is on another mount")
		}
		return nil, foreign(fmt.Sprintf("open %s: %v", name, err))
	}
	f := os.NewFile(uintptr(fd), name)
	if err := p.checkSub(f, uid); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (p *privDir) checkSub(f *os.File, uid int) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return foreign(err.Error())
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return foreign(f.Name() + " is not a directory")
	}
	if int(st.Uid) != uid {
		return foreign(fmt.Sprintf("%s is owned by uid %d", f.Name(), st.Uid))
	}
	if st.Mode&0o7777 != 0o700 {
		return foreign(fmt.Sprintf("%s has mode %04o, not 0700", f.Name(), st.Mode&0o7777))
	}
	if !p.mountChecked {
		return nil
	}
	id, err := p.seams.MountID(int(f.Fd()))
	if err != nil {
		return foreign(err.Error())
	}
	if id != p.mountID {
		return foreign(f.Name() + " is on another mount than ~/.ssh")
	}
	return nil
}

// open resolves name beneath parent with no symlink and no mount crossing. A kernel without openat2 falls back to
// openat with O_NOFOLLOW and marks the tree unchecked, so recovery removes nothing in it.
func (p *privDir) open(parent *os.File, name string, flags uint64) (int, error) {
	how := unix.OpenHow{
		Flags:   flags | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_BENEATH,
	}
	fd, err := p.seams.Openat2(int(parent.Fd()), name, &how)
	if errors.Is(err, unix.ENOSYS) {
		p.mountChecked = false
		return unix.Openat(int(parent.Fd()), name, int(how.Flags), 0) //nolint:gosec // how.Flags holds only open(2) flag bits.
	}
	return fd, err
}

func dirEmpty(f *os.File) (bool, error) {
	dup, err := unix.Dup(int(f.Fd()))
	if err != nil {
		return false, err
	}
	d := os.NewFile(uintptr(dup), f.Name())
	defer func() { _ = d.Close() }()
	if _, err = d.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	names, err := d.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return len(names) == 0, err
}

// writeExcl creates name under dir with O_EXCL, writes data and syncs it.
func writeExcl(dir *os.File, name string, data []byte, perm uint32) error {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, perm)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), name)
	if err := unix.Fchmod(fd, perm); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
