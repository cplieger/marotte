package kirosession

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// runClockQuarantine is how long a boot's first day and a same-boot wall jump keep the wall untrusted.
	runClockQuarantine = 24 * time.Hour
	// runClockTolerance is the wall drift between two passes that counts as a jump; NTP slew stays far below it.
	runClockTolerance = 2 * time.Minute
	// ledgerReadLimit bounds the end ledger read; an entry is under 4 KiB and a store holds tens of thousands.
	ledgerReadLimit = 256 << 20
	ledgerVersion   = 1
	reseedSuffix    = ".reseed"
	unreadInfix     = ".unread-"

	seedFirst  = "first"
	seedReseed = "reseed"
)

// ErrClockUnknown means the recorded clock cannot be read: no pass has set this boot's base, or the boot id is
// unreadable. A decision that reads an end keeps the run.
var ErrClockUnknown = errors.New("kirosession: the recorded retention clock is unknown")

// bootIDNow is a seam so a test can reboot the host.
var bootIDNow = bootIdentity

// Anchor is a wall instant read at a recorded instant.
type Anchor struct {
	R    R     `json:"r"`
	Wall int64 `json:"wall"`
}

// Boot is the recorded clock's base for one boot: R_now = R0 + (boottime − BT0). Offset is wall − boottime at the
// last pass; WindowUntil and JumpUntil are on boottime.
type Boot struct {
	ID          string        `json:"id"`
	R0          R             `json:"r0"`
	BT0         time.Duration `json:"bt0"`
	Offset      int64         `json:"offset"`
	WindowUntil time.Duration `json:"window_until"`
	JumpUntil   time.Duration `json:"jump_until"`
}

// LedgerEntry is one location's execution and its end on the recorded clock. End is nil for a live location and for
// a pending one, whose age waits for a trusted pass.
type LedgerEntry struct {
	End          *R                `json:"end"`
	Content      map[string]string `json:"content"`
	ObservedBoot string            `json:"observed_boot"`
	Exec         Exec              `json:"exec"`
	Pending      bool              `json:"pending,omitempty"`
}

type ledgerClock struct {
	First *Anchor `json:"first"`
	Boot  Boot    `json:"boot"`
	RLast R       `json:"r_last"`
}

// ledgerFile is run-ends.json. Seed names the one-time pass a new ledger still owes: seedFirst converts the
// backlog at a proven first initialization, seedReseed records every location at R_now.
type ledgerFile struct {
	Runs    map[string]*LedgerEntry `json:"runs"`
	Seed    string                  `json:"seed,omitempty"`
	Clock   ledgerClock             `json:"clock"`
	Version int                     `json:"version"`
}

// LocationRead is one run location as a pass read it. State is nil when the read is doubtful (a folder with no
// state file, a state that does not decode, a read error other than ENOENT); Mtime is the state file's.
type LocationRead struct {
	Mtime time.Time
	State *RunState
	Key   string
}

// End is a finished location's end on the recorded clock; Pending is a young first ledger's backlog, whose age is
// unknown until a trusted pass, and R is then zero.
type End struct {
	R       R
	Pending bool
}

// PassClock is one pass's reading of the recorded clock. TrustedAt is when the open quarantines close, on R, while
// Trusted is false.
type PassClock struct {
	Seeded    string
	RNow      R
	TrustedAt R
	Trusted   bool
}

// EndLedger records each run location's end on the recorded clock (run-ends.json in the config root). One writer,
// under mu, a leaf.
type EndLedger struct {
	boot func() time.Duration
	dir  *Dir
	file ledgerFile
	mu   sync.Mutex
}

// OpenEndLedger reads the end ledger in cfg, writing the first ledger when nothing proves one existed (no ledger,
// set-aside or journal) and reseeding one that is missing or unreadable otherwise. It must run before the journal is
// first created, so a later start that finds the journal and no ledger knows a ledger existed.
func OpenEndLedger(cfg *Dir) (*EndLedger, error) {
	return openEndLedger(cfg, func() time.Duration { return bootNow() })
}

func openEndLedger(cfg *Dir, boot func() time.Duration) (*EndLedger, error) {
	l := &EndLedger{dir: cfg, boot: boot}
	names, err := listNames(cfg)
	if err != nil {
		return nil, err
	}
	if slices.Contains(names, ledgerName+reseedSuffix) {
		if ferr := l.finishReseed(names); ferr != nil {
			return nil, ferr
		}
		names, err = listNames(cfg)
		if err != nil {
			return nil, err
		}
	}
	b, err := readSmall(cfg, ledgerName, ledgerReadLimit)
	switch {
	case err == nil:
		f, ok := decodeLedger(b)
		if ok {
			l.file = f
			return l, nil
		}
		err = l.reseed(names, true)
	case !errors.Is(err, unix.ENOENT):
		err = l.reseed(names, true)
	case firstInitialization(names):
		err = l.writeFirst()
	default:
		err = l.reseed(names, false)
	}
	if err != nil {
		return nil, err
	}
	return l, nil
}

// firstInitialization reports whether nothing in the config root proves a ledger ever existed.
func firstInitialization(names []string) bool {
	for _, n := range names {
		if n == ledgerName || n == journalName || strings.HasPrefix(n, ledgerName+unreadInfix) {
			return false
		}
	}
	return true
}

func decodeLedger(b []byte) (ledgerFile, bool) {
	var f ledgerFile
	if json.Unmarshal(b, &f) != nil || f.Version != ledgerVersion || f.Clock.Boot.ID == "" {
		return ledgerFile{}, false
	}
	switch f.Seed {
	case "", seedFirst, seedReseed:
	default:
		return ledgerFile{}, false
	}
	if f.Runs == nil {
		f.Runs = map[string]*LedgerEntry{}
	}
	for k, e := range f.Runs {
		if k == "" || e == nil || (e.Pending && (e.End != nil || f.Clock.First == nil)) {
			return ledgerFile{}, false
		}
	}
	return f, true
}

func (l *EndLedger) writeFirst() error {
	id, err := bootIDNow()
	if err != nil {
		return err
	}
	bt, wall := l.boot(), wallNow().UnixNano()
	f := ledgerFile{Version: ledgerVersion, Seed: seedFirst, Runs: map[string]*LedgerEntry{}}
	f.Clock.Boot = Boot{ID: id, R0: R(wall), BT0: bt, Offset: wall - int64(bt)}
	f.Clock.RLast = R(wall)
	if bt < runClockQuarantine {
		f.Clock.Boot.WindowUntil = runClockQuarantine
		f.Clock.First = &Anchor{R: R(wall), Wall: wall}
	}
	if err := replacePrivate(l.dir, ledgerName, encodeLedger(&f)); err != nil {
		return err
	}
	l.file = f
	return nil
}

// reseed stages a fresh ledger, sets the unreadable one aside when there is one, and renames the stage over the
// vacant name, so no instant has neither a ledger nor a set-aside. R continues from the newest set-aside's r_last.
func (l *EndLedger) reseed(names []string, aside bool) error {
	slog.Warn("run retention: the run end record could not be read; ages restart from now")
	id, err := bootIDNow()
	if err != nil {
		return err
	}
	bt, wall := l.boot(), wallNow().UnixNano()
	f := ledgerFile{Version: ledgerVersion, Seed: seedReseed, Runs: map[string]*LedgerEntry{}}
	src := l.readAside(newestAside(names))
	if aside {
		src = l.readAside(ledgerName)
	}
	r0 := R(wall)
	if last, ok := rLastIn(src); ok {
		r0 = last
	}
	f.Clock.Boot = Boot{ID: id, R0: r0, BT0: bt, Offset: wall - int64(bt), WindowUntil: runClockQuarantine}
	f.Clock.RLast = r0
	if err := writeStaged(l.dir, ledgerName+reseedSuffix, encodeLedger(&f)); err != nil {
		return err
	}
	if aside {
		if _, err := setAside(l.dir, ledgerName); err != nil {
			return err
		}
	}
	if err := moveNoReplace(l.dir, ledgerName+reseedSuffix, l.dir, ledgerName); err != nil {
		return err
	}
	l.file = f
	return nil
}

// finishReseed completes a reseed a crash interrupted: the unreadable ledger still at its name is set aside, then
// the stage takes the vacant name.
func (l *EndLedger) finishReseed(names []string) error {
	if slices.Contains(names, ledgerName) {
		if _, err := setAside(l.dir, ledgerName); err != nil {
			return err
		}
	}
	return moveNoReplace(l.dir, ledgerName+reseedSuffix, l.dir, ledgerName)
}

// newestAside names the newest set-aside ledger by the nanoseconds in its name, "" when there is none.
func newestAside(names []string) string {
	var newest string
	var at int64 = -1
	for _, n := range names {
		suffix, ok := strings.CutPrefix(n, ledgerName+unreadInfix)
		if !ok {
			continue
		}
		if v, err := strconv.ParseInt(suffix, 10, 64); err == nil && v > at {
			newest, at = n, v
		}
	}
	return newest
}

func (l *EndLedger) readAside(name string) []byte {
	if name == "" {
		return nil
	}
	b, err := readSmall(l.dir, name, ledgerReadLimit)
	if err != nil {
		return nil
	}
	return b
}

// rLastIn finds the clock's r_last in a ledger that may not decode as a whole.
func rLastIn(b []byte) (R, bool) {
	const key = `"r_last":`
	i := strings.LastIndex(string(b), key)
	if i < 0 {
		return 0, false
	}
	rest := strings.TrimLeft(string(b[i+len(key):]), " \t\r\n")
	end := strings.IndexFunc(rest, func(c rune) bool { return (c < '0' || c > '9') && c != '-' })
	if end < 0 {
		end = len(rest)
	}
	v, err := strconv.ParseInt(rest[:end], 10, 64)
	if err != nil {
		return 0, false
	}
	return R(v), true
}

func encodeLedger(f *ledgerFile) []byte {
	b, err := json.Marshal(f)
	if err != nil {
		panic(fmt.Sprintf("encoding the end ledger: %v", err))
	}
	return b
}

// Clock answers R_now, false until this boot's first pass has set its base.
func (l *EndLedger) Clock() (R, bool) {
	if l == nil {
		return 0, false
	}
	id, err := bootIDNow()
	if err != nil {
		return 0, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.file.Clock.Boot
	if b.ID != id {
		return 0, false
	}
	return b.R0 + R(l.boot()-b.BT0), true
}

// JumpOpen reports whether a same-boot wall jump's quarantine is open; while it is, no claim marker is stale. A
// nil ledger or an unreadable boot id answers true, the keep direction.
func (l *EndLedger) JumpOpen() bool {
	if l == nil {
		return true
	}
	id, err := bootIDNow()
	if err != nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.file.Clock.Boot
	return b.ID == id && l.boot() < b.JumpUntil
}

// Pass advances the recorded clock, records every read's end and drops the entries of locations not in reads, then
// writes the ledger. reads must list every location on disk, doubtful ones included, whose entries are kept as
// they were. On an error nothing is recorded and the pass has no clock.
func (l *EndLedger) Pass(reads []LocationRead) (PassClock, map[string]End, error) {
	id, err := bootIDNow()
	if err != nil {
		return PassClock{}, nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.file
	f.Runs = maps.Clone(l.file.Runs)
	bt, wall := l.boot(), wallNow()
	rNow := f.advance(id, bt, wall.UnixNano())
	pc := f.clockAt(bt, rNow)
	ends := map[string]End{}
	seen := map[string]bool{}
	for i := range reads {
		rd := &reads[i]
		seen[rd.Key] = true
		if rd.State == nil {
			continue
		}
		e := f.observe(f.Runs[rd.Key], rd, rNow, wall, id)
		if pc.Trusted && e.Pending {
			e = f.convert(e, rd, rNow, wall)
		}
		f.Runs[rd.Key] = e
		if FinishedStatus(rd.State.Status) {
			ends[rd.Key] = endOf(e)
		}
	}
	for k := range f.Runs {
		if !seen[k] {
			delete(f.Runs, k)
		}
	}
	if !anyPending(f.Runs) {
		f.Clock.First = nil
	}
	f.Seed = ""
	f.Clock.RLast = rNow
	if err := replacePrivate(l.dir, ledgerName, encodeLedger(&f)); err != nil {
		return PassClock{}, nil, err
	}
	l.file = f
	return pc, ends, nil
}

// clockAt is the pass clock at boottime bt: trusted once both quarantines have closed.
func (f *ledgerFile) clockAt(bt time.Duration, rNow R) PassClock {
	pc := PassClock{RNow: rNow, Seeded: f.Seed}
	quiet := max(f.Clock.Boot.WindowUntil, f.Clock.Boot.JumpUntil)
	pc.Trusted = bt >= quiet
	if !pc.Trusted {
		pc.TrustedAt = f.Clock.Boot.R0 + R(quiet-f.Clock.Boot.BT0)
	}
	return pc
}

// Observe records one location read between passes, by Pass's rule for one read, and answers its end with the
// clock. It drops no other entry, converts no pending one and compares no wall, so it answers ErrClockUnknown until
// this boot's first pass. A read that is not finished answers a zero End.
func (l *EndLedger) Observe(rd LocationRead) (End, PassClock, error) {
	if l == nil || rd.State == nil {
		return End{}, PassClock{}, ErrClockUnknown
	}
	id, err := bootIDNow()
	if err != nil {
		return End{}, PassClock{}, fmt.Errorf("%w: %w", ErrClockUnknown, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.file.Clock.Boot
	if b.ID != id {
		return End{}, PassClock{}, ErrClockUnknown
	}
	bt := l.boot()
	pc := l.file.clockAt(bt, b.R0+R(bt-b.BT0))
	prev := l.file.Runs[rd.Key]
	e := l.file.observe(prev, &rd, pc.RNow, wallNow(), id)
	if !FinishedStatus(rd.State.Status) {
		return End{}, pc, nil
	}
	if prev != nil && sameEntry(prev, e) {
		return endOf(prev), pc, nil
	}
	f := l.file
	f.Runs = maps.Clone(l.file.Runs)
	f.Runs[rd.Key] = e
	if err := replacePrivate(l.dir, ledgerName, encodeLedger(&f)); err != nil {
		return End{}, PassClock{}, err
	}
	l.file = f
	return endOf(e), pc, nil
}

// Lookup answers a location's recorded end, false when the ledger holds none for it. It writes nothing.
func (l *EndLedger) Lookup(key string) (End, bool) {
	if l == nil {
		return End{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.file.Runs[key]
	if !ok || (e.End == nil && !e.Pending) {
		return End{}, false
	}
	return endOf(e), true
}

func sameEntry(a, b *LedgerEntry) bool {
	return a.Pending == b.Pending && (a.End == nil) == (b.End == nil) && (a.End == nil || *a.End == *b.End) &&
		a.Exec == b.Exec && maps.Equal(a.Content, b.Content)
}

func anyPending(runs map[string]*LedgerEntry) bool {
	for _, e := range runs {
		if e.Pending {
			return true
		}
	}
	return false
}

func endOf(e *LedgerEntry) End {
	if e.Pending || e.End == nil {
		return End{Pending: true}
	}
	return End{R: *e.End}
}

// advance sets this pass's clock: a new boot continues R from r_last and compares nothing, a same-boot pass opens
// the jump quarantine when wall − boottime moved more than runClockTolerance. The offset is rewritten every pass so
// slew never accumulates.
func (f *ledgerFile) advance(id string, bt time.Duration, wall int64) R {
	b := &f.Clock.Boot
	offset := wall - int64(bt)
	if b.ID != id {
		*b = Boot{ID: id, R0: f.Clock.RLast, BT0: bt, Offset: offset, WindowUntil: bt + runClockQuarantine}
		return b.R0
	}
	if skew := time.Duration(offset - b.Offset); f.Seed == "" && (skew > runClockTolerance || skew < -runClockTolerance) {
		b.JumpUntil = bt + runClockQuarantine
		slog.Warn("run retention: the system clock jumped; ages follow the recorded clock", "skew", skew)
	}
	b.Offset = offset
	return b.R0 + R(bt-b.BT0)
}

// observe applies one read to its entry: a new execution or an ambiguous terminal change records R_now as its end
// at its first terminal read, and any other read keeps the entry, so alternating serializations never postpone it.
// A first ledger's pass imports the backlog instead (pending on a young boot); a reseed records R_now.
func (f *ledgerFile) observe(prev *LedgerEntry, rd *LocationRead, rNow R, wall time.Time, boot string) *LedgerEntry {
	s := rd.State
	content := contentOf(s)
	fresh := &LedgerEntry{Exec: s.Exec, Content: content, ObservedBoot: boot}
	if !FinishedStatus(s.Status) {
		return fresh
	}
	if prev == nil {
		switch {
		case f.Seed == seedFirst && f.Clock.First != nil:
			fresh.Pending = true
		case f.Seed == seedFirst:
			end := rNow - R(max(0, wall.Sub(backlogSeed(rd))))
			fresh.End = &end
		default:
			fresh.End = &rNow
		}
		return fresh
	}
	if NewExecution(prev.Exec, s) || (prev.End == nil && !prev.Pending) || ambiguous(prev.Content, content) {
		fresh.End = &rNow
		return fresh
	}
	kept := *prev
	kept.Content = maps.Clone(prev.Content)
	maps.Copy(kept.Content, content)
	if kept.Exec.StartedAt == "" {
		kept.Exec.StartedAt = s.Exec.StartedAt
	}
	return &kept
}

// convert records a pending entry's end at a trusted pass from its backlog seed (PendingAge).
func (f *ledgerFile) convert(e *LedgerEntry, rd *LocationRead, rNow R, wall time.Time) *LedgerEntry {
	out := *e
	end := rNow - R(PendingAge(*f.Clock.First, rNow, wall, backlogSeed(rd)))
	out.End, out.Pending = &end, false
	return &out
}

// PendingAge is a young first ledger's backlog age at a trusted pass: the smaller of the seed's age on the wall the
// first ledger read, carried forward on R, and its age on the wall now. The first is right for a stamp written
// during the young boot, the second for one written before it, and the minimum errs only toward keeping.
func PendingAge(first Anchor, rNow R, wallNow, seed time.Time) time.Duration {
	carried := time.Unix(0, first.Wall+int64(rNow-first.R))
	return min(max(0, carried.Sub(seed)), max(0, wallNow.Sub(seed)))
}

// backlogSeed is when KAS last wrote a terminal state: root.endedAt when present (stamped only on completion),
// else the later of the latest stamp in the state and the file's mtime.
func backlogSeed(rd *LocationRead) time.Time {
	if !rd.State.rootEnded.IsZero() {
		return rd.State.rootEnded
	}
	return laterOf(time.Unix(0, rd.State.Exec.MaxLatest), rd.Mtime)
}

// ambiguous reports a read that changes a status or a timestamp present in both, or adds a timestamp other than a
// missing root.startedAt, the one field a claimless write-back adds.
func ambiguous(prev, read map[string]string) bool {
	for k, v := range read {
		old, had := prev[k]
		switch {
		case had && old != v:
			return true
		case !had && k != rootStartedKey && !strings.HasSuffix(k, "."+stateStatusKey) && k != stateStatusKey:
			return true
		}
	}
	return false
}

const rootStartedKey = "root." + keyStartedAt

// contentOf is the status and timestamp fields of the state and of every node under root, keyed by JSON path.
func contentOf(s *RunState) map[string]string {
	out := map[string]string{stateStatusKey: s.Status}
	maps.Copy(out, s.content)
	return out
}

// nodeContent walks a decoded root, keeping each object's status, startedAt and endedAt strings by path.
func nodeContent(path string, v any, out map[string]string) {
	switch n := v.(type) {
	case map[string]any:
		for k, child := range n {
			if s, ok := child.(string); ok && (k == stateStatusKey || k == keyStartedAt || k == keyEndedAt) {
				out[path+"."+k] = s
				continue
			}
			nodeContent(path+"."+k, child, out)
		}
	case []any:
		for i, child := range n {
			nodeContent(path+"["+strconv.Itoa(i)+"]", child, out)
		}
	}
}

// Clock answers the reaper's R_now (EndLedger.Clock), false with no ledger attached.
func (r *Reaper) Clock() (R, bool) {
	if r == nil {
		return 0, false
	}
	return r.ledger.Clock()
}
