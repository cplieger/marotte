package kirosession

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/cplieger/go/kirocli"
)

// AttachOptions are recovery's inputs besides the authority's roots.
type AttachOptions struct {
	// Refs answers whether a chat or a run references a session; nil leaves every step owed.
	Refs func(sessionID string) (bool, error)
	// Holds answers every session id a chat's chain names, an error unless every chat was read; nil leaves every
	// step an incomplete scan deferred owed.
	Holds func() ([]string, error)
	// Clock answers R_now, false while it cannot be computed; nil reads the end ledger's.
	Clock func() (R, bool)
	// ReleaseLease forgets a run's lease row only while it is the start the removal recorded.
	ReleaseLease func(workflowID string, startedAt time.Time) error
	// LeaseStart answers the start of a run's lease row, false with none; a removal records it so recovery
	// releases that row and no later one. Nil records none.
	LeaseStart func(workflowID string) (startedAt time.Time, ok bool)
	// Boottime is the end ledger's CLOCK_BOOTTIME; nil reads the kernel's. A test sets it to stand on an old boot.
	Boottime func() time.Duration
}

// Attach gives the reaper its storage authority and opens the end ledger, then the removal journal, in the
// authority's config root: the ledger first, so a journal with no ledger beside it proves a ledger existed. Every
// removal and Settle answers ErrNotExclusive or ErrJournalUnread until it has. The sessions dir must be the
// authority's KIRO_HOME/sessions, and the workspace root, when it exists, is the one legacy work dir. Detach closes
// what Attach opened.
func (r *Reaper) Attach(a *Authority, o AttachOptions) error {
	if filepath.Clean(r.sessionsDir) != filepath.Join(a.home.String(), kirocli.SessionsDirName) {
		return fmt.Errorf("%w: %s is not %s's sessions folder", errBadName, r.sessionsDir, a.home.String())
	}
	work := map[string]*dirHandle{}
	var names []string
	if r.workspaceRoot != "" {
		d, err := openRoot(r.workspaceRoot, kindWork)
		switch {
		case err == nil:
			work[r.workspaceRoot], names = d, []string{r.workspaceRoot}
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
	}
	boot := o.Boottime
	if boot == nil {
		boot = func() time.Duration { return bootNow() }
	}
	l, err := openEndLedger(a.cfg, boot)
	if err != nil {
		closeWork(work)
		return err
	}
	j, err := openRemovalJournal(a.cfg, names)
	if err != nil {
		closeWork(work)
		return err
	}
	r.attachRecovery(&recovery{
		Authority: a, Journal: j, Ledger: l, Work: work, Refs: o.Refs, Holds: o.Holds, Clock: o.Clock,
		ReleaseLease: o.ReleaseLease, LeaseStart: o.LeaseStart,
	})
	return nil
}

// Detach closes the journal and the work dir handles Attach opened; the authority stays its owner's to close.
func (r *Reaper) Detach() {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if r.journal != nil {
		r.journal.Close()
		r.journal = nil
	}
	closeWork(r.roots.Work)
	r.roots.Work = nil
	r.ledger, r.clock = nil, nil
}

func closeWork(work map[string]*dirHandle) {
	for _, d := range work {
		d.close()
	}
}

// RunNamesParent reports whether a run directory on disk names sessionID as its parent; a state that cannot be
// read is an error, so the caller keeps the session.
func (r *Reaper) RunNamesParent(sessionID string) (bool, error) {
	parents, err := r.parentsNaming(nil)
	if err != nil {
		return false, err
	}
	_, named := parents[sessionID]
	return named, nil
}
