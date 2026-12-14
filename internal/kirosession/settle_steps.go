package kirosession

import (
	"errors"
	"slices"
	"strings"

	"github.com/cplieger/go/kirocli"
	"golang.org/x/sys/unix"
)

// steps records and moves each step folder of a decided run that no row names yet: every bucket's folder of each
// id the begin row or an owed row lists. A step that must wait records nothing, so its sidecar set is read when it
// moves.
func (s *settler) steps(visit func(n int, o *journalObject) error) error {
	for _, id := range s.stepIDs() {
		buckets, err := s.buckets()
		if err != nil {
			s.fault(0, "run retention: the session buckets cannot be listed; leaving the steps owed", err)
			s.pending = true
			return nil
		}
		for _, b := range buckets {
			if err := s.step(b, id, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

// stepIDs answers the begin row's step ids, then the owed ids it does not list.
func (s *settler) stepIDs() []string {
	var out []string
	for _, ref := range s.e.Begin.Steps {
		out = append(out, ref.ID)
	}
	for _, id := range s.e.Owed {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// buckets answers the names under sessions/ that hold session folders; nil when sessions/ is gone.
func (s *settler) buckets() ([]string, error) {
	sessions, err := s.walk(baseHome, kirocli.SessionsDirName)
	if sessions == nil || err != nil {
		return nil, err
	}
	names, err := listNames(sessions)
	return slices.DeleteFunc(names, func(b string) bool { return b == kirocli.CLIDirName || validName(b) != nil }), err
}

// stepFolders answers the buckets holding a folder of session id.
func (s *settler) stepFolders(id string) ([]string, error) {
	buckets, err := s.buckets()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, b := range buckets {
		d, err := s.walk(baseHome, kirocli.SessionsDirName+"/"+b)
		if err != nil {
			return nil, err
		}
		if d == nil {
			continue
		}
		st, err := statAt(d, id)
		switch {
		case errors.Is(err, unix.ENOENT):
		case err != nil:
			return nil, err
		case st.Mode&unix.S_IFMT == unix.S_IFDIR:
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *settler) step(bucket, id string, visit func(n int, o *journalObject) error) error {
	dir := kirocli.SessionsDirName + "/" + bucket
	if s.hasStep(dir, id) {
		return nil
	}
	d, err := s.walk(baseHome, dir)
	if d == nil && err == nil {
		return nil
	}
	var st unix.Stat_t
	if err == nil {
		st, err = statAt(d, id)
	}
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil
	case err != nil:
		s.fault(0, "run retention: a step folder cannot be read; leaving it owed", err)
		s.pending = true
		return nil
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return nil
	}
	dirIdent, err := dirID(d)
	if err != nil {
		s.fault(0, "run retention: a step folder cannot be read; leaving it owed", err)
		s.pending = true
		return nil
	}
	//nolint:unconvert // Stat_t.Dev's width differs between architectures.
	row := journalRow{
		Op: opIntent, N: s.e.NextN(), Obj: objStep, ID: id, Root: baseHome, Dev: uint64(st.Dev), Ino: st.Ino,
		Src: &srcRecord{Base: baseHome, Dir: dir, Name: id, ID: dirIdent},
	}
	switch s.check(row.N, &journalObject{Intent: row, Phase: opIntent}, d, id) {
	case verdictWait:
		s.pending = true
		return nil
	case verdictFail:
		if aerr := s.append(&row); aerr != nil {
			return aerr
		}
		return s.append(&journalRow{Op: opBack, N: row.N})
	case verdictPass:
	}
	if row.Sidecars, err = s.sidecarSet(id); err != nil {
		s.fault(0, "run retention: a step's sidecars cannot be listed; leaving it owed", err)
		s.pending = true
		return nil
	}
	if err := s.append(&row); err != nil {
		return err
	}
	return visit(row.N, s.e.Objects[row.N])
}

func (s *settler) hasStep(dir, id string) bool {
	for _, o := range s.e.Objects {
		if o.Intent.Obj == objStep && o.Intent.Src.Dir == dir && o.Intent.ID == id {
			return true
		}
	}
	return false
}

// sidecarSet answers the regular files in sessions/cli named for session id, each stamped as it is now. sessions/cli
// holds a file or more per session, so the settler lists it once and searches the sorted names: a listing per step
// costs a removal its steps times the store's sessions. A sidecar created after the listing stays, as one created
// after the intent would.
func (s *settler) sidecarSet(id string) ([]sidecarRecord, error) {
	cli, err := s.walk(baseHome, kirocli.SessionsDirName+"/"+kirocli.CLIDirName)
	if cli == nil || err != nil {
		return nil, err
	}
	if s.cliNames == nil {
		names, lerr := listNames(cli)
		if lerr != nil {
			return nil, lerr
		}
		slices.Sort(names)
		s.cliNames = names
	}
	prefix := id + "."
	i, _ := slices.BinarySearch(s.cliNames, prefix)
	j := i
	for j < len(s.cliNames) && strings.HasPrefix(s.cliNames[j], prefix) {
		j++
	}
	return cliStamps(cli, id, s.cliNames[i:j])
}

// sidecarIntents records an object for each sidecar a decided step's or folder's intent names and no row records
// yet. Only the recorded set is replayed: a file added or replaced after the intent never enters the removal.
func (s *settler) sidecarIntents() error {
	for _, n := range slices.Clone(s.e.Order) {
		if o := s.e.Objects[n]; (o.Intent.Obj == objStep || o.Intent.Obj == objFolder) && o.Decided {
			if err := s.stepSidecars(n, o); err != nil {
				return err
			}
		}
	}
	return nil
}

// stepSidecars records each of step or folder object n's recorded sidecars that no row names yet; a sessions/cli
// that is gone has nothing left to move.
func (s *settler) stepSidecars(n int, o *journalObject) error {
	var cliID fileID
	id := s.sessionOf(o)
	for i := range o.Intent.Sidecars {
		c := &o.Intent.Sidecars[i]
		if s.hasSidecar(id, c) {
			continue
		}
		if cliID == (fileID{}) {
			id, ok := s.cliID(n)
			if !ok {
				return nil
			}
			cliID = id
		}
		row := journalRow{
			Op: opIntent, N: s.e.NextN(), Obj: objSidecar, ID: id, Root: baseHome,
			Src: &srcRecord{Base: baseHome, Dir: kirocli.SessionsDirName + "/" + kirocli.CLIDirName, Name: c.Name, ID: cliID},
			Dev: c.Dev, Ino: c.Ino, Size: c.Size, MtimeNs: c.MtimeNs, BtimeNs: c.BtimeNs,
		}
		if err := s.append(&row); err != nil {
			return err
		}
	}
	return nil
}

// cliID answers sessions/cli's identity; false when it is gone or a fault was counted.
func (s *settler) cliID(n int) (fileID, bool) {
	cli, err := s.walk(baseHome, kirocli.SessionsDirName+"/"+kirocli.CLIDirName)
	if cli == nil && err == nil {
		return fileID{}, false
	}
	var id fileID
	if err == nil {
		id, err = dirID(cli)
	}
	if err != nil {
		s.fault(n, "run retention: the sidecar folder cannot be read; it will be retried", err)
		return fileID{}, false
	}
	return id, true
}

// sessionOf answers the session a step or folder object is: a folder intent names it only in its entry's begin.
func (s *settler) sessionOf(o *journalObject) string {
	if o.Intent.Obj == objFolder {
		return s.e.Begin.SessionID
	}
	return o.Intent.ID
}

func (s *settler) hasSidecar(step string, c *sidecarRecord) bool {
	for _, o := range s.e.Objects {
		if o.Intent.Obj == objSidecar && o.Intent.ID == step && o.Intent.Src.Name == c.Name && rowStamp(&o.Intent) == (fileStamp{Dev: c.Dev, Ino: c.Ino, Size: c.Size, MtimeNs: c.MtimeNs, BtimeNs: c.BtimeNs}) {
			return true
		}
	}
	return false
}

// teardown is a decided run's last obligations once no step is owed: the run log the begin row identified, then
// the lease row of the recorded start. Both wait while any copy of the run is present, which keeps them.
func (s *settler) teardown() error {
	if s.e.Begin.Kind != kindRun || !s.entryDecided() || s.pending || !s.stepsSettled() {
		return nil
	}
	if !s.e.Teardown[partLog] {
		done, err := s.tearLog()
		if err != nil || !done {
			return err
		}
		if err := s.append(&journalRow{Op: opTeardown, Part: partLog}); err != nil {
			return err
		}
	}
	if s.e.Teardown[partLease] || !s.tearLease() {
		return nil
	}
	return s.append(&journalRow{Op: opTeardown, Part: partLease})
}

// stepsSettled reports whether every step folder and sidecar of the entry was decided or left.
func (s *settler) stepsSettled() bool {
	for _, o := range s.e.Objects {
		if (o.Intent.Obj == objStep || o.Intent.Obj == objSidecar) && !o.Decided && !settled(o.Phase) && o.Phase != opHeld {
			return false
		}
	}
	return true
}

// tearLog moves the run log the begin row identified; a begin row with no log identity owes none, and a log
// restored since is never touched.
func (s *settler) tearLog() (bool, error) {
	if s.e.Begin.Log == nil {
		return true, nil
	}
	o := s.logObject()
	if o == nil {
		runs, err := s.walk(baseConfig, runsDirName)
		if runs == nil && err == nil {
			return true, nil
		}
		var id fileID
		if err == nil {
			id, err = dirID(runs)
		}
		if err != nil {
			s.fault(0, "run retention: the run logs folder cannot be read; it will be retried", err)
			return false, nil
		}
		row := journalRow{
			Op: opIntent, N: s.e.NextN(), Obj: objLog, Root: baseConfig, Dev: s.e.Begin.Log.Dev, Ino: s.e.Begin.Log.Ino,
			Size: s.e.Begin.Log.Size, MtimeNs: s.e.Begin.Log.MtimeNs, BtimeNs: s.e.Begin.Log.BtimeNs,
			Src: &srcRecord{Base: baseConfig, Dir: runsDirName, Name: s.e.Begin.WorkflowID, ID: id},
		}
		if err := s.append(&row); err != nil {
			return false, err
		}
		s.visited[row.N] = true
		o = s.e.Objects[row.N]
		if _, err := s.object(row.N, o); err != nil {
			return false, err
		}
		o = s.e.Objects[row.N]
	}
	return o.Decided || settled(o.Phase) || o.Phase == opHeld, nil
}

func (s *settler) logObject() *journalObject {
	for _, o := range s.e.Objects {
		if o.Intent.Obj == objLog {
			return o
		}
	}
	return nil
}

// tearLease releases the lease row of the start the removal recorded; a begin row with none releases nothing.
func (s *settler) tearLease() bool {
	at := s.e.Begin.LeaseStartedAt
	if at == nil {
		return true
	}
	if s.copiesVerdict(runCopies.present) != verdictPass {
		return false
	}
	if s.r.releaseLease == nil {
		return false
	}
	if err := s.r.releaseLease(s.e.Begin.WorkflowID, *at); err != nil {
		s.fault(0, "run retention: a removed run's lease could not be released; it will be retried", err)
		return false
	}
	return true
}
