package sshhosts

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Names recovery treats as marotte's own under .marotte.
const (
	keysDirName    = "marotte-keys"
	confDirName    = "config.d"
	txKeyDir       = "k"
	txKeyPrivate   = "id"
	txKeyPublic    = "id.pub"
	txManagedNew   = "marotte.conf.new"
	txConfigNew    = "config.new"
	txConfigOut    = "config.out"
	runCapturedLog = "captured"
)

// The details a recoveryIssue carries.
const (
	detailMount       = "mount"
	detailUnknown     = "unknown"
	detailInterrupted = "include_interrupted"
)

var (
	txIDRE   = regexp.MustCompile(`^[0-9a-f]{16}$`)
	runLogRE = regexp.MustCompile(`^ssh-(0|[1-9]\d*)\.log$`)
)

// recoveryIssue is a person's data recovery left under .marotte; subject is relative to the SSH directory.
type recoveryIssue struct {
	subject, detail string
}

// errMount is a subtree on another mount than .marotte, or one whose mount cannot be proved.
var errMount = errors.New("another mount")

// recoverPrivate runs start-up recovery steps 1 to 3 under the locked d. Every unlink and rename goes through fs and
// names an entry of a directory opened beneath .marotte with no symlink and no mount crossing.
func (p *privDir) recoverPrivate(d *Dir, fs fsx) []recoveryIssue {
	r := &recovery{p: p, fs: fs}
	r.syncPublished(d)
	if !p.mountChecked {
		return []recoveryIssue{{subject: privDirName, detail: detailMount}}
	}
	r.published = publishedKeyInodes(d)
	r.walk(p.run, privRun, r.runEntry)
	r.walk(p.tx, privTx, r.txEntry)
	_ = fs.Fsync(int(p.run.Fd()))
	_ = fs.Fsync(int(p.tx.Fd()))
	return r.issues
}

type recovery struct {
	p         *privDir
	fs        fsx
	published map[uint64]bool
	issues    []recoveryIssue
}

func (r *recovery) report(subject, detail string) {
	r.issues = append(r.issues, recoveryIssue{subject: subject, detail: detail})
}

// syncPublished makes every publication rename durable before any staging it may have come from is removed.
func (r *recovery) syncPublished(d *Dir) {
	for _, name := range []string{keysDirName, confDirName} {
		fd, err := unix.Openat(int(d.f.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			continue
		}
		_ = r.fs.Fsync(fd)
		_ = unix.Close(fd)
	}
	_ = r.fs.Fsync(int(d.f.Fd()))
}

// publishedKeyInodes is the inode of every marotte-keys/<name>/id, so a staging that shares one is kept.
func publishedKeyInodes(d *Dir) map[uint64]bool {
	out := map[uint64]bool{}
	fd, err := unix.Openat(int(d.f.Fd()), keysDirName, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return out
	}
	f := os.NewFile(uintptr(fd), keysDirName)
	defer func() { _ = f.Close() }()
	names, err := readNames(f)
	if err != nil {
		return out
	}
	for _, name := range names {
		var st unix.Stat_t
		if unix.Fstatat(fd, name+"/"+txKeyPrivate, &st, unix.AT_SYMLINK_NOFOLLOW) == nil {
			out[st.Ino] = true
		}
	}
	return out
}

// walk calls fn for each entry of parent, a .marotte subdirectory named rel.
func (r *recovery) walk(parent *os.File, rel string, fn func(parent *os.File, rel, name string)) {
	names, err := readNames(parent)
	if err != nil {
		r.report(path.Join(privDirName, rel), detailUnknown)
		return
	}
	for _, name := range names {
		fn(parent, rel, name)
	}
}

// openDir opens name beneath parent as a directory on .marotte's mount; errMount when it is not provably one.
func (r *recovery) openDir(parent *os.File, name string) (*os.File, error) {
	fd, err := r.p.open(parent, name, unix.O_RDONLY|unix.O_DIRECTORY)
	if errors.Is(err, unix.EXDEV) {
		return nil, errMount
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	if id, err := r.p.seams.MountID(fd); err != nil || id != r.p.mountID {
		_ = f.Close()
		return nil, errMount
	}
	return f, nil
}

// regularBeneath reports whether name under parent opens as a regular file on .marotte's mount.
func (r *recovery) regularBeneath(parent *os.File, name string) (bool, error) {
	fd, err := r.p.open(parent, name, unix.O_RDONLY)
	if errors.Is(err, unix.EXDEV) {
		return false, errMount
	}
	if err != nil {
		return false, nil
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return false, nil
	}
	return st.Mode&unix.S_IFMT == unix.S_IFREG, nil
}

// runEntry removes a run directory holding only run-name-table files and moves any other to recovered/.
func (r *recovery) runEntry(parent *os.File, rel, name string) {
	subject := path.Join(privDirName, rel, name)
	dir, err := r.openDir(parent, name)
	switch {
	case errors.Is(err, errMount):
		r.report(subject, detailMount)
		return
	case err != nil:
		r.quarantine(parent, rel, name)
		return
	}
	defer func() { _ = dir.Close() }()
	names, err := readNames(dir)
	valid := err == nil && txIDRE.MatchString(name)
	for _, n := range names {
		if !valid {
			break
		}
		if n != runCapturedLog && !runLogRE.MatchString(n) {
			valid = false
			break
		}
		ok, err := r.regularBeneath(dir, n)
		if errors.Is(err, errMount) {
			r.report(subject, detailMount)
			return
		}
		valid = ok
	}
	if !valid {
		r.quarantine(parent, rel, name)
		return
	}
	r.removeDir(parent, dir, name, names)
}

// txEntry removes a transaction's unpublished staging and keeps what an editor's save may be in.
func (r *recovery) txEntry(parent *os.File, rel, name string) {
	subject := path.Join(privDirName, rel, name)
	dir, err := r.openDir(parent, name)
	switch {
	case errors.Is(err, errMount):
		r.report(subject, detailMount)
		return
	case err != nil:
		r.quarantine(parent, rel, name)
		return
	}
	defer func() { _ = dir.Close() }()
	names, err := readNames(dir)
	if err != nil || !txIDRE.MatchString(name) {
		r.quarantine(parent, rel, name)
		return
	}
	plan, err := r.classifyTx(dir, names)
	switch {
	case errors.Is(err, errMount):
		r.report(subject, detailMount)
		return
	case err != nil:
		r.quarantine(parent, rel, name)
		return
	}
	if plan.key != nil {
		defer func() { _ = plan.key.Close() }()
		if plan.keyPublished {
			r.report(path.Join(subject, txKeyDir), detailUnknown)
		} else if !r.removeDir(dir, plan.key, txKeyDir, plan.keyNames) {
			return
		}
	}
	if plan.managedNew && r.fs.Unlinkat(int(dir.Fd()), txManagedNew, 0) != nil {
		return
	}
	for _, c := range plan.configs {
		slot, err := r.moveToSlot(dir, c, name)
		if err != nil {
			r.report(path.Join(subject, c), detailInterrupted)
			return
		}
		r.report(path.Join(privDirName, privDisplaced, slot), detailInterrupted)
	}
	if plan.keyPublished {
		return
	}
	_ = r.fs.Fsync(int(dir.Fd()))
	_ = r.fs.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
}

// moveToSlot moves tx/<txid>/<name> into the next free displaced slot of txid, never unlinking it: after an
// exchange it can hold an editor's save.
func (r *recovery) moveToSlot(tx *os.File, name, txid string) (string, error) {
	names, err := readNames(r.p.displaced)
	if err != nil {
		return "", err
	}
	slot := fmt.Sprintf("config.%s.%d", txid, nextSlot(names, txid))
	if err := r.fs.Renameat2(int(tx.Fd()), name, int(r.p.displaced.Fd()), slot, unix.RENAME_NOREPLACE); err != nil {
		return "", err
	}
	if err := r.fs.Fsync(int(r.p.displaced.Fd())); err != nil {
		return slot, err
	}
	return slot, r.fs.Fsync(int(tx.Fd()))
}

// nextSlot is one past the highest slot number txid holds in names, so a slot the person deleted is never reused.
func nextSlot(names []string, txid string) int {
	prefix := "config." + txid + "."
	last := 0
	for _, n := range names {
		rest, ok := strings.CutPrefix(n, prefix)
		if !ok {
			continue
		}
		if v, err := strconv.Atoi(rest); err == nil && v > last && strconv.Itoa(v) == rest {
			last = v
		}
	}
	return last + 1
}

type txPlan struct {
	key          *os.File
	keyNames     []string
	configs      []string
	keyPublished bool
	managedNew   bool
}

// classifyTx checks a transaction's entries against the tx-name table; an error means it is not marotte's whole.
func (r *recovery) classifyTx(dir *os.File, names []string) (txPlan, error) {
	var plan txPlan
	fail := func(err error) (txPlan, error) {
		if plan.key != nil {
			_ = plan.key.Close()
		}
		return txPlan{}, err
	}
	for _, n := range names {
		switch n {
		case txKeyDir:
			k, kn, shared, err := r.openKeyStaging(dir)
			if err != nil {
				return fail(err)
			}
			plan.key, plan.keyNames, plan.keyPublished = k, kn, shared
		case txManagedNew, txConfigNew, txConfigOut:
			if err := r.requireRegular(dir, n); err != nil {
				return fail(err)
			}
			if n == txManagedNew {
				plan.managedNew = true
			} else {
				plan.configs = append(plan.configs, n)
			}
		default:
			return fail(errors.New("unknown entry " + n))
		}
	}
	return plan, nil
}

func (r *recovery) requireRegular(dir *os.File, name string) error {
	ok, err := r.regularBeneath(dir, name)
	if err == nil && !ok {
		err = errors.New("not a regular file")
	}
	return err
}

// openKeyStaging opens tx/<id>/k holding only regular id and id.pub; shared is an id whose inode a published key
// also holds.
func (r *recovery) openKeyStaging(tx *os.File) (k *os.File, names []string, shared bool, err error) {
	k, err = r.openDir(tx, txKeyDir)
	if err != nil {
		return nil, nil, false, err
	}
	names, err = readNames(k)
	if err != nil {
		_ = k.Close()
		return nil, nil, false, err
	}
	for _, n := range names {
		if n != txKeyPrivate && n != txKeyPublic {
			_ = k.Close()
			return nil, nil, false, errors.New("unknown entry k/" + n)
		}
		ok, err := r.regularBeneath(k, n)
		if err != nil || !ok {
			_ = k.Close()
			if err == nil {
				err = errors.New("k/" + n + " is not a regular file")
			}
			return nil, nil, false, err
		}
		var st unix.Stat_t
		if n == txKeyPrivate && unix.Fstatat(int(k.Fd()), n, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && r.published[st.Ino] {
			shared = true
		}
	}
	return k, names, shared, nil
}

// removeDir unlinks names from dir, syncs it, then removes dir's entry name from parent.
func (r *recovery) removeDir(parent, dir *os.File, name string, names []string) bool {
	for _, n := range names {
		if r.fs.Unlinkat(int(dir.Fd()), n, 0) != nil {
			return false
		}
	}
	if r.fs.Fsync(int(dir.Fd())) != nil {
		return false
	}
	return r.fs.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR) == nil
}

// quarantine moves parent's entry name whole to recovered/ and reports it.
func (r *recovery) quarantine(parent *os.File, rel, name string) {
	err := r.fs.Renameat2(int(parent.Fd()), name, int(r.p.recovered.Fd()), name, unix.RENAME_NOREPLACE)
	if err != nil {
		r.report(path.Join(privDirName, rel, name), detailUnknown)
		return
	}
	_ = r.fs.Fsync(int(r.p.recovered.Fd()))
	_ = r.fs.Fsync(int(parent.Fd()))
	r.report(path.Join(privDirName, privRecovered, name), detailUnknown)
}

// readNames lists every entry of f from the start, leaving f's own offset untouched.
func readNames(f *os.File) ([]string, error) {
	dup, err := unix.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	d := os.NewFile(uintptr(dup), f.Name())
	defer func() { _ = d.Close() }()
	if _, err := d.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return d.Readdirnames(-1)
}
