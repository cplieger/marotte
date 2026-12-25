package kirosession

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/kirocli"
	"golang.org/x/sys/unix"
)

// Settle is the one code that advances a journal entry: the journal phase of each object decides what recovery may
// do, then the disk at the object's two names, compared by inode with the record.
// A check reruns only in the intent phase: once moved, final or freeing is durable, freeTree may already have
// unlinked the files a check would read.

const (
	settleStateLimit = 64 << 20

	// Settle points a test's settleHook sees.
	pointSource    = "source"
	pointCollision = "collision"
	pointFree      = "free"
)

// rootSet are the authorized roots recovery resolves a row's names from.
type rootSet struct {
	Config *dirHandle
	Home   *dirHandle
	// Work maps each configured legacy work dir's path to its handle.
	Work map[string]*dirHandle
}

// SettleReport counts one Settle call's outcomes. Failures counts objects an I/O fault left owed (the removal
// failure counter).
type SettleReport struct {
	Closed   int
	Failures int
}

// recovery is what Settle and the removals read besides the disk.
type recovery struct {
	Authority *Authority
	Journal   *removalJournal
	// Ledger is the end ledger; nil judges no claim marker stale.
	Ledger *endLedger
	// Work maps each configured legacy work dir's path to its handle.
	Work map[string]*dirHandle
	// Refs answers whether a chat or a run references a session; an error leaves the step owed.
	Refs func(sessionID string) (bool, error)
	// Holds answers every session id a chat's chain names, an error unless every chat was read; an owed step moves
	// only on its answer, and nil leaves it owed.
	Holds func() ([]string, error)
	// Clock answers R_now, false while it cannot be computed; nil reads the Ledger's.
	Clock func() (R, bool)
	// ReleaseLease forgets a run's lease row only while it is the start the removal recorded.
	ReleaseLease func(workflowID string, startedAt time.Time) error
	// LeaseStart answers the start of a run's lease row, false with none.
	LeaseStart func(workflowID string) (startedAt time.Time, ok bool)
}

func (r *Reaper) attachRecovery(rc *recovery) {
	r.auth, r.journal, r.ledger, r.refs, r.holds, r.clock = rc.Authority, rc.Journal, rc.Ledger, rc.Refs, rc.Holds, rc.Clock
	r.releaseLease, r.leaseStart = rc.ReleaseLease, rc.LeaseStart
	if r.clock == nil && rc.Ledger != nil {
		r.clock = rc.Ledger.Clock
	}
	r.roots = rootSet{Config: rc.Authority.cfg, Home: rc.Authority.home, Work: rc.Work}
	r.settling = map[string]struct{}{}
}

func (r *Reaper) workDirs() []*dirHandle {
	out := make([]*dirHandle, 0, len(r.roots.Work))
	for _, d := range r.roots.Work {
		out = append(out, d)
	}
	return out
}

// Settle works every open journal entry under the storage authority, whatever the retention settings. An entry
// another caller is working is skipped. It answers ErrNotExclusive or ErrJournalUnread before touching an entry
// it may not work.
func (r *Reaper) Settle() (SettleReport, error) {
	var rep SettleReport
	if r.journal == nil {
		return rep, fmt.Errorf("%w: no journal opened", ErrJournalUnread)
	}
	names, err := r.openEntries()
	if err != nil {
		return rep, err
	}
	for _, name := range names {
		if err := r.authority(r.workDirs()...); err != nil {
			return rep, err
		}
		if !r.beginSettle(name) {
			slog.Debug("run retention: another caller is working this removal; skipping it", "entry", name)
			continue
		}
		err := r.settleEntry(name, &rep)
		r.endSettle(name)
		if err != nil {
			return rep, err
		}
	}
	return rep, r.compactJournal()
}

// compactJournal drops the removals the journal no longer needs, so the file read whole at the next start stays
// far below journalReadLimit, then dates the ones closed without a clock. Its error is a journal that had to be
// closed; after any other failure the journal stands as it was and the next Settle tries again.
func (r *Reaper) compactJournal() error {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if r.journal == nil {
		return nil
	}
	if err := r.authority(r.workDirs()...); err != nil {
		slog.Debug("run retention: not the storage's owner; leaving the removal record as it is", "error", err)
		return nil
	}
	var now R
	nowOK := false
	if r.clock != nil {
		now, nowOK = r.clock()
	}
	_, err := r.journal.Compact(now, nowOK, r.runNameTaken())
	if err == nil && nowOK {
		err = r.journal.Stamp(now)
	}
	if err != nil {
		slog.Warn("run retention: the removal record could not be shortened", "error", err)
	}
	return r.journal.Err()
}

// runNameTaken answers whether anything lies at a run id's place in any runs directory. What cannot be read counts
// as taken, so the run's removal stays known.
func (r *Reaper) runNameTaken() func(workflowID string) bool {
	bases, err := r.runStateBases()
	return func(workflowID string) bool {
		if err != nil {
			return true
		}
		for _, base := range bases {
			if _, lErr := os.Lstat(filepath.Join(base, workflowID)); !errors.Is(lErr, fs.ErrNotExist) {
				return true
			}
		}
		return false
	}
}

// openEntries answers the names of the entries Settle may work, read under removeMu.
func (r *Reaper) openEntries() ([]string, error) {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if err := r.journal.Err(); err != nil {
		return nil, err
	}
	var names []string
	for _, e := range r.journal.Entries() {
		if e.Closed == "" && !e.Bad {
			names = append(names, e.Name)
		}
	}
	return names, nil
}

func (r *Reaper) beginSettle(name string) bool {
	r.inflightMu.Lock()
	defer r.inflightMu.Unlock()
	if _, taken := r.settling[name]; taken {
		return false
	}
	r.settling[name] = struct{}{}
	return true
}

func (r *Reaper) endSettle(name string) {
	r.inflightMu.Lock()
	delete(r.settling, name)
	r.inflightMu.Unlock()
}

func (r *Reaper) hookAt(point string, n int) error {
	if r.settleHook == nil {
		return nil
	}
	return r.settleHook(point, n)
}

// settler works one entry. Its handles are opened once per call and closed at its end.
type settler struct {
	r       *Reaper
	e       *journalEntry
	rep     *SettleReport
	dirs    map[string]*dirHandle
	parked  map[int]bool
	visited map[int]bool
	// bumped counts the floor generation bumps this settler made per bucket.
	bumped map[string]uint64
	// synced names the objects whose move this settler saw land with both parents synced.
	synced map[int]bool
	// chatHolds is the Holds answer an owed step of this entry read, read once; holdsErr its error.
	chatHolds map[string]struct{}
	holdsErr  error
	// cliNames is sessions/cli's listing, sorted, read by the settler's first sidecarSet.
	cliNames  []string
	held      []journalRow
	holdsRead bool
	// pending is set while a step of the run is still owed: a copy retains it, its references cannot be read, or a
	// fault stopped its move.
	pending bool
}

func (r *Reaper) settleEntry(name string, rep *SettleReport) error {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	e, ok := r.journal.Entry(name)
	if !ok || e.Closed != "" || e.Bad {
		return nil
	}
	s := r.newSettler(e, rep)
	defer s.closeDirs()
	return s.run()
}

func (r *Reaper) newSettler(e *journalEntry, rep *SettleReport) *settler {
	return &settler{
		r: r, e: e, rep: rep, dirs: map[string]*dirHandle{}, parked: map[int]bool{}, visited: map[int]bool{},
		bumped: map[string]uint64{}, synced: map[int]bool{},
	}
}

// run advances the entry by the table, frees what is decided, and closes it once every object is settled.
func (s *settler) run() error {
	if err := s.phases(); err != nil {
		return err
	}
	if err := s.frees(); err != nil {
		return err
	}
	return s.finish()
}

func (s *settler) closeDirs() {
	for _, d := range s.dirs {
		d.close()
	}
}

// presence is what a name holds against a recorded identity.
type presence int

const (
	absent presence = iota
	recorded
	stranger
)

func presenceAt(d *dirHandle, name string, row *journalRow) (presence, error) {
	if d == nil {
		return absent, nil
	}
	st, err := statAt(d, name)
	if errors.Is(err, unix.ENOENT) {
		return absent, nil
	}
	if err != nil {
		return absent, &fs.PathError{Op: opFstatat, Path: d.join(name), Err: err}
	}
	if statID(&st) == objectID(row) {
		return recorded, nil
	}
	return stranger, nil
}

// base answers the authorized root a row's base names.
func (s *settler) base(base string) *dirHandle {
	switch base {
	case baseHome:
		return s.r.roots.Home
	case baseConfig:
		return s.r.roots.Config
	}
	return s.r.roots.Work[base]
}

// src answers the object's source directory, nil when it is gone or is no longer the recorded directory.
func (s *settler) src(src *srcRecord) (*dirHandle, error) {
	d, err := s.walk(src.Base, src.Dir)
	if d == nil || err != nil {
		return nil, err
	}
	id, err := dirID(d)
	if err != nil || id != src.ID {
		return nil, err
	}
	return d, nil
}

// walk answers base/dir, opened once per call; nil when a component is gone.
func (s *settler) walk(base, dir string) (*dirHandle, error) {
	key := "src:" + base + "/" + dir
	if d, ok := s.dirs[key]; ok {
		return d, nil
	}
	root := s.base(base)
	if root == nil {
		return nil, nil
	}
	d, err := walkDirs(root, strings.Split(dir, "/"))
	if d == nil || err != nil {
		return nil, err
	}
	s.dirs[key] = d
	return d, nil
}

// walkDirs opens root/parts one component at a time; a missing, symlinked or other-mount component answers nil.
func walkDirs(root *dirHandle, parts []string) (*dirHandle, error) {
	cur := root
	for _, p := range parts {
		next, err := openDirAt(cur, p)
		if cur != root {
			cur.close()
		}
		if gone(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		cur = next
	}
	if cur == root {
		return nil, fmt.Errorf("%w: empty source path", errBadName)
	}
	return cur, nil
}

func gone(err error) bool {
	return errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, errSymlink) || errors.Is(err, ErrCrossMount)
}

// trash answers the trash root on base's mount.
func (s *settler) trash(base string) (*dirHandle, error) {
	key := "trash:" + base
	if d, ok := s.dirs[key]; ok {
		return d, nil
	}
	root := s.base(base)
	if root == nil {
		return nil, fmt.Errorf("%w: %q is not an authorized root", ErrNotExclusive, base)
	}
	d, err := trashOf(root)
	if err != nil {
		return nil, err
	}
	s.dirs[key] = d
	return d, nil
}

// trashOf opens the trash root of an authorized root: the root's own, or a work dir's under its .kiro.
func trashOf(root *dirHandle) (*dirHandle, error) {
	parent := root
	if root.work() {
		kiro, err := openDirAt(root, ".kiro")
		if err != nil {
			return nil, err
		}
		defer kiro.close()
		parent = kiro
	}
	return openTrash(parent, parent)
}

func trashName(entry string, n int) string { return fmt.Sprintf("%s.%d", entry, n) }

func objectID(row *journalRow) fileID { return fileID{Dev: row.Dev, Ino: row.Ino} }

func rowStamp(row *journalRow) fileStamp {
	return fileStamp{Dev: row.Dev, Ino: row.Ino, Size: row.Size, MtimeNs: row.MtimeNs, BtimeNs: row.BtimeNs}
}

func (s *settler) append(row *journalRow) error {
	row.E = s.e.Name
	return s.r.journal.Append(row)
}

// fault counts an I/O failure that leaves the object owed for the next Settle.
func (s *settler) fault(n int, msg string, err error) {
	s.rep.Failures++
	slog.Warn(msg, "entry", s.e.Name, "object", n, "error", err)
}

// phases resolves every object whose last row is not yet a free, in the entry's order: run objects first, so a
// location whose move never landed knows whether its run was decided; then the recorded objects; then, once the run
// is decided, its steps and their recorded sidecars; then the teardown.
func (s *settler) phases() error {
	var unlanded []int
	visit := func(n int, o *journalObject) error {
		if s.visited[n] {
			return nil
		}
		s.visited[n] = true
		parked, err := s.object(n, o)
		if parked {
			unlanded = append(unlanded, n)
		}
		return err
	}
	if err := s.each(true, visit); err != nil {
		return err
	}
	if err := s.unlanded(unlanded); err != nil {
		return err
	}
	if err := s.each(false, visit); err != nil {
		return err
	}
	if s.e.Begin.Kind == kindRun && s.entryDecided() {
		if err := s.steps(visit); err != nil {
			return err
		}
	}
	if err := s.sidecarIntents(); err != nil {
		return err
	}
	if err := s.each(false, visit); err != nil {
		return err
	}
	if err := s.teardown(); err != nil {
		return err
	}
	// Held rows come after every other put-back of this call has landed, so a crash between them never strands a
	// put-back behind a hold.
	return s.flushHeld()
}

// each calls fn for every object in journal order whose kind is a run dir (runs true) or not.
func (s *settler) each(runs bool, fn func(n int, o *journalObject) error) error {
	for _, n := range s.e.Order {
		if o := s.e.Objects[n]; (o.Intent.Obj == objRun) == runs {
			if err := fn(n, o); err != nil {
				return err
			}
		}
	}
	return nil
}

// unlanded settles the run locations whose moves never landed: a later location of a decided run stays where KAS
// has it, as a copy that copiesVerdict judges; those of an undecided run are left for the entry's abandon.
func (s *settler) unlanded(ns []int) error {
	decided := s.entryDecided()
	for _, n := range ns {
		if !decided {
			s.parked[n] = true
			continue
		}
		if err := s.append(&journalRow{Op: opBack, N: n}); err != nil {
			return err
		}
	}
	return nil
}

// entryDecided reports whether the removal was committed: for a run, a run dir location was; otherwise any object.
func (s *settler) entryDecided() bool {
	for _, o := range s.e.Objects {
		if o.Decided && (o.Intent.Obj == objRun || s.e.Begin.Kind != kindRun) {
			return true
		}
	}
	return false
}

func (s *settler) hold(n int, why string, src *dirHandle, name string) {
	slog.Warn("run retention: a removal record does not match the disk; leaving that object",
		"entry", s.e.Name, "object", n, "path", src.String()+"/"+name, "why", why)
	s.held = append(s.held, journalRow{Op: opHeld, N: n, Why: why})
}

// object advances one object by its phase; parked reports a run location whose move never landed, which phases
// answers once every landed location is known.
func (s *settler) object(n int, o *journalObject) (parked bool, err error) {
	switch o.Phase {
	case opFreed, opBack, opResolved, opFinal, opFreeing:
		return false, nil
	case opHeld:
		return false, s.recheckHeld(n, o)
	}
	if o.Phase == opMoved && !s.e.trimFolder(o) {
		return false, nil
	}
	if herr := s.r.hookAt(pointSource, n); herr != nil {
		return false, herr
	}
	src, err := s.src(o.Intent.Src)
	if err != nil {
		s.fault(n, "run retention: a removal's source folder cannot be read; it will be retried", err)
		return false, nil
	}
	trash, err := s.trash(o.Intent.Root)
	if err != nil {
		s.fault(n, "run retention: the trash folder cannot be used; it will be retried", err)
		return false, nil
	}
	name, tname := o.Intent.Src.Name, trashName(s.e.Name, n)
	at, err := presenceAt(src, name, &o.Intent)
	if err == nil {
		var tat presence
		tat, err = presenceAt(trash, tname, &o.Intent)
		if err == nil {
			return s.byPresence(n, o, src, trash, at, tat)
		}
	}
	s.fault(n, "run retention: a removal's object cannot be read; it will be retried", err)
	return false, nil
}

func (s *settler) byPresence(n int, o *journalObject, src, trash *dirHandle, at, tat presence) (bool, error) {
	name, tname := o.Intent.Src.Name, trashName(s.e.Name, n)
	switch {
	case tat == stranger:
		s.hold(n, "another file is at the trash name", trash, tname)
	case at == recorded && tat == recorded:
		s.hold(n, "the object is at both names", src, name)
	case tat == recorded && (o.Phase == opMoved || s.e.trimFolder(o)):
		// Recovery never decides a trim: a surviving claim proves nothing about a decision it did not see finish.
		return false, s.putBack(n, src, trash, name, tname)
	case tat == recorded:
		return false, s.landed(n, o, src, trash)
	case at == recorded && o.Intent.Obj == objRun:
		return true, nil
	case at == recorded && s.e.trimFolder(o):
		return false, s.append(&journalRow{Op: opBack, N: n})
	case at == recorded:
		return false, s.retry(n, o, src, trash)
	default:
		slog.Warn("run retention: a recorded object is gone", "entry", s.e.Name, "object", n, "path", trash.join(tname))
		return false, s.append(&journalRow{Op: opFreed, N: n})
	}
	return false, nil
}

// landed finishes an intent whose move reached the trash name: both parents are synced before the check is
// trusted, since the remover may have stopped on a failed sync, unless this settler saw the move land synced.
func (s *settler) landed(n int, o *journalObject, src, trash *dirHandle) error {
	if !s.synced[n] {
		if err := syncDirs(src, trash); err != nil {
			s.fault(n, "run retention: the disk did not confirm a change; stopping this removal", err)
			return nil
		}
	}
	v := s.check(n, o, trash, trashName(s.e.Name, n))
	switch v {
	case verdictPass:
		return s.append(&journalRow{Op: opMoved, N: n})
	case verdictWait:
		return nil
	case verdictFail:
	}
	return s.putBack(n, src, trash, o.Intent.Src.Name, trashName(s.e.Name, n))
}

// retry moves an object whose move never landed, under the same checks as the live removal.
func (s *settler) retry(n int, o *journalObject, src, trash *dirHandle) error {
	name, tname := o.Intent.Src.Name, trashName(s.e.Name, n)
	switch s.check(n, o, src, name) {
	case verdictWait:
		return nil
	case verdictFail:
		return s.append(&journalRow{Op: opBack, N: n})
	case verdictPass:
	}
	s.bump(n)
	err := moveNoReplace(src, name, trash, tname)
	if errors.Is(err, errMovedUnsynced) || errors.Is(err, errNotMoved) {
		s.fault(n, "run retention: a recorded object could not be moved; it will be retried", err)
		return nil
	}
	if err != nil {
		return err
	}
	s.synced[n] = true
	return s.landed(n, o, src, trash)
}

// putBack returns a moved object to its source name. A taken source name holds the object at its trash name.
func (s *settler) putBack(n int, src, trash *dirHandle, name, tname string) error {
	if src == nil {
		s.hold(n, "the source folder is gone", trash, tname)
		return nil
	}
	s.bump(n)
	err := moveNoReplace(trash, tname, src, name)
	switch {
	case err == nil:
		return s.append(&journalRow{Op: opBack, N: n})
	case errors.Is(err, errExists):
		s.hold(n, "the source name is taken", src, name)
		return s.r.hookAt(pointCollision, n)
	default:
		s.fault(n, "run retention: a moved object could not be put back; it will be retried", err)
	}
	return nil
}

// recheckHeld resolves a held object once its trash name is empty (a person freed it or moved it back); a stranger
// there is the fault that held it, so the hold stays.
func (s *settler) recheckHeld(n int, o *journalObject) error {
	trash, err := s.trash(o.Intent.Root)
	if err != nil {
		s.fault(n, "run retention: the trash folder cannot be used; it will be retried", err)
		return nil
	}
	at, err := presenceAt(trash, trashName(s.e.Name, n), &o.Intent)
	if err != nil {
		s.fault(n, "run retention: a removal's object cannot be read; it will be retried", err)
		return nil
	}
	if at != absent {
		return nil
	}
	return s.append(&journalRow{Op: opResolved, N: n})
}

// frees frees every decided object, each step, sidecar, folder and log before any run dir: the run dir is the
// evidence the steps are checked against.
func (s *settler) frees() error {
	pending := false
	visit := func(n int, o *journalObject) error {
		if freeable(o) {
			if err := s.free(n, o); err != nil {
				return err
			}
		}
		pending = pending || !settled(o.Phase)
		return nil
	}
	if err := s.each(false, visit); err != nil || pending || s.pending {
		return err
	}
	return s.each(true, visit)
}

func settled(phase string) bool {
	return phase == opFreed || phase == opBack || phase == opResolved
}

func freeable(o *journalObject) bool {
	return o.Decided && (o.Phase == opMoved || o.Phase == opFinal || o.Phase == opFreeing)
}

// free is freeing, freeTree, freed. removeMu is released around freeTree, which may take long; the entry's
// registration keeps every other caller off it meanwhile.
func (s *settler) free(n int, o *journalObject) error {
	if o.Phase != opFreeing {
		if err := s.append(&journalRow{Op: opFreeing, N: n}); err != nil {
			return err
		}
	}
	trash, err := s.trash(o.Intent.Root)
	if err != nil {
		s.fault(n, "run retention: the trash folder cannot be used; it will be retried", err)
		return nil
	}
	tname := trashName(s.e.Name, n)
	at, err := presenceAt(trash, tname, &o.Intent)
	switch {
	case err != nil:
		s.fault(n, "run retention: a removal's object cannot be read; it will be retried", err)
		return nil
	case at == stranger:
		s.hold(n, "another file is at the trash name", trash, tname)
		return s.flushHeld()
	case at == absent:
		return s.append(&journalRow{Op: opFreed, N: n})
	}
	s.r.removeMu.Unlock()
	err = s.r.hookAt(pointFree, n)
	if err == nil {
		err = freeTree(trash, tname)
	}
	s.r.removeMu.Lock()
	if jerr := s.r.journal.Err(); jerr != nil {
		return jerr
	}
	switch {
	case errors.Is(err, errMountInside):
		s.fault(n, "run retention: a folder being freed has another filesystem mounted inside it; leaving it", err)
		return nil
	case errors.Is(err, errSettleStop):
		return err
	case err != nil:
		s.fault(n, "run retention: a moved object could not be freed; it will be retried", err)
		return nil
	}
	return s.append(&journalRow{Op: opFreed, N: n})
}

// errSettleStop is a settleHook's way to end a call where a crash would.
var errSettleStop = errors.New("settle stopped")

func (s *settler) flushHeld() error {
	for i := range s.held {
		if err := s.append(&s.held[i]); err != nil {
			return err
		}
	}
	s.held = nil
	return nil
}

// finish closes the entry once every object is settled: done when a removal was decided (and, for a run, its
// teardown finished), abandon when nothing was. Its claim stages are freed first.
func (s *settler) finish() error {
	open := s.pending
	for n, o := range s.e.Objects {
		open = open || !settled(o.Phase) && !s.parked[n]
	}
	if open {
		return nil
	}
	decided := s.entryDecided()
	if decided && s.e.Begin.Kind == kindRun && (!s.e.Teardown[partLog] || !s.e.Teardown[partLease]) {
		return nil
	}
	if err := s.freeStages(); err != nil {
		s.fault(0, "run retention: a claim stage could not be freed; it will be retried", err)
		return nil
	}
	op := opAbandon
	if decided {
		op = opDone
	}
	if err := s.append(&journalRow{Op: op, R: s.now()}); err != nil {
		return err
	}
	s.rep.Closed++
	return nil
}

func (s *settler) now() json.RawMessage {
	if s.r.clock != nil {
		if r, ok := s.r.clock(); ok {
			return json.RawMessage(strconv.FormatInt(int64(r), 10))
		}
	}
	return json.RawMessage("null")
}

// freeStages unlinks each claim stage whose bytes still hash to its stage row; one that differs is left.
func (s *settler) freeStages() error {
	for n := range s.e.Stages {
		st := s.e.Stages[n]
		trash, err := s.trash(st.Root)
		if err != nil {
			return err
		}
		ok, err := freeStage(trash, st.Name, st.SHA256)
		switch {
		case errors.Is(err, unix.ENOENT):
		case err != nil:
			return err
		case !ok:
			slog.Debug("run retention: a claim stage changed; leaving it", "entry", s.e.Name, "stage", n, "path", trash.join(st.Name))
		}
	}
	return nil
}

// verdict is a check's answer: pass moves the object on, fail puts it back, wait leaves it owed.
type verdict int

const (
	verdictPass verdict = iota
	verdictFail
	verdictWait
)

// check runs the object's identity check on dir/name: the live removal's checks, read through handles.
func (s *settler) check(n int, o *journalObject, dir *dirHandle, name string) verdict {
	switch o.Intent.Obj {
	case objRun:
		return s.checkRun(o, dir, name)
	case objStep:
		return s.checkStep(o, dir, name)
	case objFolder:
		return s.checkFolder(dir, name)
	case objSidecar:
		return s.checkSidecar(n, o, dir, name)
	case objLog:
		return s.checkLog(n, o, dir, name)
	}
	return verdictFail
}

// checkLog: the file is the recorded log, which a log restored on its freed inode is not, and no copy of the run
// keeps it.
func (s *settler) checkLog(n int, o *journalObject, dir *dirHandle, name string) verdict {
	if o.Intent.MtimeNs != 0 {
		if st, err := stampAt(dir, name); err != nil || st != rowStamp(&o.Intent) {
			slog.Debug("run retention: a run log changed since its record; leaving it", "entry", s.e.Name, "object", n, "path", dir.join(name))
			return verdictFail
		}
	}
	return s.copiesVerdict(runCopies.present)
}

// checkSidecar: its session's folder was decided (a folder entry with no folder object has none), the file is the
// recorded one, no folder of that session is in any bucket (one would own the file), and nothing references it.
func (s *settler) checkSidecar(n int, o *journalObject, dir *dirHandle, name string) verdict {
	if v := s.ownerVerdict(o.Intent.ID); v != verdictPass {
		return v
	}
	if st, err := stampAt(dir, name); err != nil || st != rowStamp(&o.Intent) {
		slog.Debug("run retention: a sidecar changed since its record; leaving it", "entry", s.e.Name, "object", n, "path", dir.join(name))
		return verdictFail
	}
	folders, err := s.stepFolders(o.Intent.ID)
	switch {
	case err != nil:
		s.fault(n, "run retention: the session folders cannot be listed; leaving the step owed", err)
		return verdictWait
	case len(folders) > 0:
		return verdictFail
	}
	return s.refVerdict(o.Intent.ID)
}

// ownerVerdict passes once a folder of session id was decided, waits while one is still owed, and fails when every
// one was left or a run entry has none; a folder entry with no folder object passes, as its files are all it holds.
func (s *settler) ownerVerdict(id string) verdict {
	found, waiting := false, false
	for _, n := range s.e.Order {
		o := s.e.Objects[n]
		if (o.Intent.Obj != objStep && o.Intent.Obj != objFolder) || s.sessionOf(o) != id {
			continue
		}
		if o.Decided {
			return verdictPass
		}
		found = true
		waiting = waiting || !settled(o.Phase)
	}
	switch {
	case waiting:
		return verdictWait
	case found || s.e.Begin.Kind != kindFolder:
		return verdictFail
	}
	return verdictPass
}

// checkRun is the post-move claim check: the moved dir's run.claim is the location's claim, the stage's inode
// for own and the marker's exact inode and mtime for stale, so a KAS takeover or renewal fails it.
func (s *settler) checkRun(o *journalObject, dir *dirHandle, name string) verdict {
	loc := s.e.Begin.Locations[*o.Intent.Loc]
	d, err := openDirAt(dir, name)
	if err != nil {
		return verdictFail
	}
	defer d.close()
	st, err := statAt(d, runClaimName)
	if err != nil || uint64(st.Dev) != loc.Claim.Dev || st.Ino != loc.Claim.Ino { //nolint:unconvert // Stat_t.Dev's width differs between architectures.
		return verdictFail
	}
	if loc.Claim.Kind == claimStale && st.Mtim.Nano() != loc.Claim.MtimeNs {
		return verdictFail
	}
	return verdictPass
}

// checkStep: the folder's session.json names this run and this workspace, nothing references it, every location
// that names it was removed, and no copy of the run retains it.
func (s *settler) checkStep(o *journalObject, dir *dirHandle, name string) verdict {
	rec, ok := s.record(dir, name)
	if !ok || rec.WorkflowID != s.e.Begin.WorkflowID || !namesRoot(rec.WorkspacePaths, s.r.workspaceRoot) {
		return verdictFail
	}
	if slices.Contains(s.e.Owed, o.Intent.ID) {
		if v := s.holdVerdict(o.Intent.ID); v != verdictPass {
			return v
		}
	}
	if v := s.refVerdict(o.Intent.ID); v != verdictPass || s.e.Begin.Kind != kindRun {
		return v
	}
	for _, ref := range s.e.Begin.Steps {
		if ref.ID != o.Intent.ID {
			continue
		}
		for _, loc := range ref.Locs {
			if !s.locationRemoved(loc) {
				return verdictWait
			}
		}
	}
	return s.copiesVerdict(func(c runCopies) bool { return c.retains(o.Intent.ID) })
}

func (s *settler) checkFolder(dir *dirHandle, name string) verdict {
	rec, ok := s.record(dir, name)
	if !ok || rec.ID.String() != s.e.Begin.SessionID || !namesRoot(rec.WorkspacePaths, s.r.workspaceRoot) {
		return verdictFail
	}
	return s.refVerdict(s.e.Begin.SessionID)
}

func (s *settler) locationRemoved(loc int) bool {
	for _, o := range s.e.Objects {
		if o.Intent.Obj == objRun && *o.Intent.Loc == loc && o.Decided {
			return true
		}
	}
	return false
}

// copiesVerdict waits while keeps answers true for the run's copies, or while they cannot be read.
func (s *settler) copiesVerdict(keeps func(runCopies) bool) verdict {
	c, err := s.r.copies(s.e.Begin.WorkflowID)
	if err != nil {
		slog.Warn("run retention: the run's other copies cannot be read; leaving its removal owed", "entry", s.e.Name, "error", err)
		return verdictWait
	}
	if keeps(c) {
		return verdictWait
	}
	return verdictPass
}

// holdVerdict fails a session a chat's chain names and waits until every chat's holds read.
func (s *settler) holdVerdict(id string) verdict {
	if !s.holdsRead {
		s.holdsRead = true
		var ids []string
		if s.r.holds == nil {
			s.holdsErr = errors.New("no chat holds are wired")
		} else {
			ids, s.holdsErr = s.r.holds()
		}
		if s.holdsErr != nil {
			slog.Warn("run retention: the chat list could not all be read; leaving the steps a delete deferred",
				"entry", s.e.Name, "error", s.holdsErr)
		}
		s.chatHolds = make(map[string]struct{}, len(ids))
		for _, h := range ids {
			s.chatHolds[h] = struct{}{}
		}
	}
	if s.holdsErr != nil {
		return verdictWait
	}
	if _, held := s.chatHolds[id]; held {
		return verdictFail
	}
	return verdictPass
}

// refVerdict fails a referenced session and waits while its references cannot be read.
func (s *settler) refVerdict(id string) verdict {
	if s.r.refs == nil {
		return verdictWait
	}
	referenced, err := s.r.refs(id)
	switch {
	case err != nil:
		slog.Warn("run retention: a session's references cannot be read; leaving it owed", "entry", s.e.Name, "session", id, "error", err)
		return verdictWait
	case referenced:
		return verdictFail
	}
	return verdictPass
}

// record reads dir/name/session.json through handles.
func (*settler) record(dir *dirHandle, name string) (kirocli.SessionRecord, bool) {
	d, err := openDirAt(dir, name)
	if err != nil {
		return kirocli.SessionRecord{}, false
	}
	defer d.close()
	b, err := readSmall(d, kirocli.SessionRecordName, kirocli.MaxSessionRecordBytes)
	if err != nil {
		return kirocli.SessionRecord{}, false
	}
	rec, err := kirocli.DecodeSessionRecord(b)
	return rec, err == nil
}

// runCopy is one location that holds the run's id. Steps is nil unless the copy is a directory whose state decodes.
type runCopy struct {
	Steps map[string]struct{}
}

// runCopies are every present location of a run.
type runCopies []runCopy

// present reports whether a copy is present: it keeps the run's log and lease.
func (c runCopies) present() bool { return len(c) > 0 }

// retains reports whether a copy keeps step: it names it, or it cannot say (not a directory, or a state that does
// not decode).
func (c runCopies) retains(step string) bool {
	for _, cp := range c {
		if cp.Steps == nil {
			return true
		}
		if _, ok := cp.Steps[step]; ok {
			return true
		}
	}
	return false
}

// copies answers every location eachRunState lists that holds workflowID now, read through handles. A listing it
// cannot read is an error, which callers treat as a copy.
func (r *Reaper) copies(workflowID string) (runCopies, error) {
	if r.roots.Home == nil {
		return nil, fmt.Errorf("%w: no storage authority opened", ErrNotExclusive)
	}
	out, err := r.bucketCopies(workflowID)
	if err != nil {
		return nil, err
	}
	for _, w := range r.roots.Work {
		if out, err = copyIn(out, w, []string{".kiro", kirocli.WorkflowsDirName}, workflowID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *Reaper) bucketCopies(workflowID string) (runCopies, error) {
	sessions, err := openDirAt(r.roots.Home, kirocli.SessionsDirName)
	if gone(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer sessions.close()
	buckets, err := listNames(sessions)
	if err != nil {
		return nil, err
	}
	var out runCopies
	for _, b := range buckets {
		if b == kirocli.CLIDirName {
			continue
		}
		if out, err = copyIn(out, sessions, []string{b, kirocli.WorkflowsDirName}, workflowID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func copyIn(out runCopies, root *dirHandle, parts []string, workflowID string) (runCopies, error) {
	wf, err := walkDirs(root, parts)
	if wf == nil || err != nil {
		return out, err
	}
	defer wf.close()
	st, err := statAt(wf, workflowID)
	switch {
	case errors.Is(err, unix.ENOENT):
		return out, nil
	case err != nil:
		return nil, &fs.PathError{Op: opFstatat, Path: wf.join(workflowID), Err: err}
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return append(out, runCopy{}), nil
	}
	return append(out, runCopy{Steps: copySteps(wf, workflowID)}), nil
}

// copySteps answers the step ids a real copy names, nil when its state cannot be read or decoded.
func copySteps(wf *dirHandle, workflowID string) map[string]struct{} {
	d, err := openDirAt(wf, workflowID)
	if err != nil {
		return nil
	}
	defer d.close()
	state, err := readSmall(d, kirocli.RunStateName, settleStateLimit)
	if err != nil {
		return nil
	}
	if _, ok := decodeRunState(state); !ok {
		return nil
	}
	steps := map[string]struct{}{}
	var m map[string]any
	if json.Unmarshal(state, &m) == nil {
		collectSessionIDs(m[stateRootKey], steps)
	}
	b, err := readSmall(d, sessionsListName, settleStateLimit)
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err == nil {
		var list struct {
			Sessions []struct {
				SessionID string `json:"sessionId"`
			} `json:"sessions"`
		}
		if json.Unmarshal(b, &list) != nil {
			return nil
		}
		for _, e := range list.Sessions {
			steps[e.SessionID] = struct{}{}
		}
	}
	return steps
}

// fileStamp is a sidecar's or a log's identity: a replacement or a rewrite changes one of its fields.
type fileStamp struct {
	Dev     uint64
	Ino     uint64
	Size    int64
	MtimeNs int64
	BtimeNs int64
}

func (s fileStamp) logIdentity() *logIdentity {
	return &logIdentity{Dev: s.Dev, Ino: s.Ino, Size: s.Size, MtimeNs: s.MtimeNs, BtimeNs: s.BtimeNs}
}

// stampAt answers dir/name's fileStamp, following no symlink.
func stampAt(dir *dirHandle, name string) (fileStamp, error) {
	st, err := statAt(dir, name)
	if err != nil {
		return fileStamp{}, &fs.PathError{Op: opFstatat, Path: dir.join(name), Err: err}
	}
	btime, err := birthTime(dir, name)
	if err != nil {
		return fileStamp{}, &fs.PathError{Op: opStatx, Path: dir.join(name), Err: err}
	}
	//nolint:unconvert // Stat_t.Dev's width differs between architectures.
	return fileStamp{Dev: uint64(st.Dev), Ino: st.Ino, Size: st.Size, MtimeNs: st.Mtim.Nano(), BtimeNs: btime}, nil
}
