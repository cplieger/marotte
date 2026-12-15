package sshhosts

import (
	"errors"
	"os"
	"slices"
	"sync"

	"github.com/cplieger/marotte/internal/wirenum"
	"golang.org/x/sys/unix"
)

// backupKey names one verification: the row it checks and the slot's identity and change time when GET opened it,
// so any write to the slot afterwards starts a new one.
type backupKey struct {
	name, digest     string
	size             int64
	dev, ino         uint64
	ctimeSec, ctimeN int64
}

func newBackupKey(name string, row *slotRow, st *unix.Stat_t) backupKey {
	return backupKey{
		name: name, digest: row.SHA256, size: row.Size, dev: st.Dev, ino: st.Ino,
		ctimeSec: st.Ctim.Sec, ctimeN: st.Ctim.Nsec,
	}
}

// same reports whether st is still the slot k was keyed on.
func (k backupKey) same(st *unix.Stat_t) bool {
	return st.Dev == k.dev && st.Ino == k.ino && st.Ctim.Sec == k.ctimeSec && st.Ctim.Nsec == k.ctimeN &&
		st.Size == k.size
}

// backupChecks holds the displaced copies' verifications: done the finished ones, running the ones a job reads.
type backupChecks struct {
	done    map[backupKey]BackupState
	running map[backupKey]bool
	// before runs at the start of each job with its slot name, in tests.
	before func(string)
	jobs   sync.WaitGroup
	mu     sync.Mutex
}

func newBackupChecks(before func(string)) backupChecks {
	if before == nil {
		before = func(string) {}
	}
	return backupChecks{done: map[backupKey]BackupState{}, running: map[backupKey]bool{}, before: before}
}

func displacedSubject(name string) string { return privDirName + "/" + privDisplaced + "/" + name }

// inventoryLocked lists displaced/ against manifest.json with s.mu held: every slot's metadata, the verification
// result already known for it, and the problems it shows. An equal-size slot with no result starts one shared job
// that reads it outside s.mu, and is pending until the job answers.
func (s *Service) inventoryLocked() ([]Backup, []Problem) {
	backups := []Backup{}
	m, err := s.priv.loadManifest()
	if err != nil {
		return backups, []Problem{{
			Code: problemRecoveryNeeded, Subject: displacedSubject(manifestName), Detail: detailManifestInvalid,
		}}
	}
	rows := make(map[string]*slotRow, len(m.Rows))
	names := make([]string, 0, len(m.Rows))
	for i := range m.Rows {
		rows[m.Rows[i].Name] = &m.Rows[i]
		names = append(names, m.Rows[i].Name)
	}
	listed, err := s.priv.slotNames()
	if err != nil {
		s.logger.Warn("ssh: cannot list the displaced configs", "error", err)
	}
	for _, n := range listed {
		if rows[n] == nil {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var problems []Problem
	present := make(map[string]bool, len(names))
	for _, name := range names {
		b, p, ok := s.inspectSlot(name, rows[name])
		if p != nil {
			problems = append(problems, *p)
		}
		if ok {
			present[name] = true
			backups = append(backups, b)
		}
	}
	c := &s.checks
	c.mu.Lock()
	for k := range c.done {
		if !present[k.name] {
			delete(c.done, k)
		}
	}
	c.mu.Unlock()
	return backups, problems
}

// inspectSlot opens one slot name and answers its backup entry, when it is a regular file, and its problem.
func (s *Service) inspectSlot(name string, row *slotRow) (Backup, *Problem, bool) {
	subject := displacedSubject(name)
	unknown := &Problem{Code: problemRecoveryNeeded, Subject: subject, Detail: detailUnknown}
	// O_NONBLOCK keeps a FIFO at the name from blocking the open.
	fd, err := s.priv.open(s.priv.displaced, name, unix.O_RDONLY|unix.O_NONBLOCK)
	if errors.Is(err, unix.ENOENT) {
		// A row whose slot the person deleted is omitted.
		return Backup{}, nil, false
	}
	if err != nil {
		return Backup{}, unknown, false
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(fd)
		return Backup{}, unknown, false
	}
	b := Backup{Path: subject, Observed: wirenum.Int64(st.Size)}
	if row == nil {
		_ = unix.Close(fd)
		b.State = backupUnrecorded
		return b, &Problem{Code: problemRecoveryNeeded, Subject: subject, Detail: detailInterrupted}, true
	}
	b.Size, b.Origin = wirenum.Int64(row.Size), row.Origin
	if st.Size != row.Size {
		// Another size differs without a read.
		_ = unix.Close(fd)
		b.State = backupDiffers
		return b, &Problem{Code: problemConfigBackup, Subject: subject}, true
	}
	b.State = s.checks.state(fd, newBackupKey(name, row, &st))
	if b.State == backupDiffers {
		return b, &Problem{Code: problemConfigBackup, Subject: subject}, true
	}
	return b, nil, true
}

// state answers k's known result and closes fd, or hands fd to a new job when none runs for k and answers
// pending.
func (c *backupChecks) state(fd int, k backupKey) BackupState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state, ok := c.done[k]; ok {
		_ = unix.Close(fd)
		return state
	}
	if c.running[k] {
		_ = unix.Close(fd)
		return backupPending
	}
	c.running[k] = true
	c.jobs.Go(func() { c.verify(fd, k) })
	return backupPending
}

// verify reads the slot behind fd, at most the row's size plus one byte, and records whether it holds the row's
// bytes. A slot that changes while it is read gets no result, so the next GET starts again.
func (c *backupChecks) verify(fd int, k backupKey) {
	f := os.NewFile(uintptr(fd), k.name)
	defer func() {
		_ = f.Close()
		c.mu.Lock()
		delete(c.running, k)
		c.mu.Unlock()
	}()
	c.before(k.name)
	var before, after unix.Stat_t
	if unix.Fstat(fd, &before) != nil || !k.same(&before) {
		return
	}
	digest, n, err := streamFile(fd, k.size+1, nil)
	if err != nil || unix.Fstat(fd, &after) != nil || !k.same(&after) {
		return
	}
	state := backupDiffers
	if n == k.size && digest == k.digest {
		state = backupVerified
	}
	c.mu.Lock()
	c.done[k] = state
	c.mu.Unlock()
}

// slotNames lists displaced/ from the start, to EOF, and answers the names of the config.<txid>.<slot> grammar.
func (p *privDir) slotNames() ([]string, error) {
	// A dup would share displaced/'s directory offset; a fresh open lists from the start.
	fd, err := p.open(p.displaced, ".", unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), privDisplaced)
	defer func() { _ = f.Close() }()
	all, err := f.Readdirnames(-1)
	names := slices.DeleteFunc(all, func(n string) bool {
		_, _, ok := parseNumbered(n, "config")
		return !ok
	})
	return names, err
}
