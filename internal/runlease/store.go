package runlease

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/subject"
)

// ErrNotFound means no lease owns the given workflow id.
var ErrNotFound = errors.New("run lease not found")

// Store holds the run leases, each a row of the chats' database, and owns the live-runs inventory: its `runs` version
// and the announcement of each row change. Build it with NewStore or NewMemory.
type Store struct {
	leases map[string]Lease
	// versions and announce are what BindInventory binds; announce is nil until then.
	versions *subject.Versions
	announce func(row Row, live bool, version string)
	db       *store.DB
	// unread is why the leases could not be read, set by NewStore alone.
	unread error
	mu     sync.Mutex
}

// NewMemory returns an in-memory store that persists nothing.
func NewMemory() *Store { return &Store{leases: map[string]Lease{}, versions: &subject.Versions{}} }

// BindInventory mints the store's `runs` version in v from now on and hands every row change
// to announce with the version it minted, under the store's lock, so announcements arrive in
// version order. Call it once, before the first mutation anyone reads the version of; v is non-nil.
func (s *Store) BindInventory(v *subject.Versions, announce func(row Row, live bool, version string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versions, s.announce = v, announce
}

// NewStore reads the leases of db. It ALWAYS returns a usable store; the error is diagnostic. A deadline read back
// describes a dead process, so it is parked; the next start re-arms.
func NewStore(ctx context.Context, db *store.DB) (*Store, error) {
	s := NewMemory()
	s.db = db
	rows, err := db.Leases(ctx)
	if err != nil {
		s.unread = fmt.Errorf("read the run leases: %w", err)
		return s, s.unread
	}
	for i := range rows {
		l := Lease{}
		if err := json.Unmarshal(rows[i].JSON, &l); err != nil {
			s.unread = fmt.Errorf("read the lease of run %s: %w", rows[i].Workflow, err)
			return s, s.unread
		}
		l.WorkflowID, l.ChatID, l.Deadline = rows[i].Workflow, rows[i].Chat, time.Time{}
		s.leases[l.WorkflowID] = l
	}
	return s, nil
}

// Err is nil while the leases can be read and saved, else why not.
func (s *Store) Err() error {
	if s.db == nil {
		return nil
	}
	return cmp.Or(s.unread, s.db.Err())
}

// List returns every lease, ordered by workflow id.
func (s *Store) List() []Lease {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sortedLocked()
}

// ListStamped is List plus the `runs` version the set is at, read in the same critical
// section so the two cannot disagree. The version is decimal, subject.Unminted until the
// first row change this process.
func (s *Store) ListStamped() (leases []Lease, version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	version, _ = s.versions.Current(subject.KindRuns, "")
	return s.sortedLocked(), version
}

// rowLocked is a run's inventory row and whether a lease holds the run.
func (s *Store) rowLocked(workflowID string) (Row, bool) {
	l, ok := s.leases[workflowID]
	if !ok {
		return Row{}, false
	}
	return l.Row(), true
}

// commitLocked mints the `runs` version and announces the run's row when the mutation just
// written moved it, so the version counts row changes and every version has its frame. It
// runs before persistLocked: a mutation keeps its in-memory change when the persist fails,
// and ListStamped already serves that row.
func (s *Store) commitLocked(workflowID string, before Row, had bool) {
	after, has := s.rowLocked(workflowID)
	if had == has && before == after {
		return
	}
	version := s.versions.BumpCounter(subject.KindRuns, "")
	if s.announce == nil {
		return
	}
	if has {
		s.announce(after, true, version)
		return
	}
	s.announce(Row{WorkflowID: before.WorkflowID, ChatID: before.ChatID}, false, version)
}

func (s *Store) sortedLocked() []Lease {
	out := make([]Lease, 0, len(s.leases))
	for _, id := range slices.Sorted(maps.Keys(s.leases)) {
		l := s.leases[id]
		out = append(out, l.clone())
	}
	return out
}

// Get returns one lease.
func (s *Store) Get(workflowID string) (Lease, bool) {
	if workflowID == "" {
		return Lease{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.leases[workflowID]
	return l.clone(), ok
}

// Put grants a lease, replacing any held for the run, and counts as a use of its chat, in one save. On a persist
// failure, that of a chat that is gone (store.ErrNoChat) included, the lease is KEPT in memory: the run is on the wire
// either way.
func (s *Store) Put(ctx context.Context, l *Lease) error {
	if err := l.check(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before, had := s.rowLocked(l.WorkflowID)
	s.leases[l.WorkflowID] = l.clone()
	s.commitLocked(l.WorkflowID, before, had)
	return s.persistLocked(ctx, l.WorkflowID, useOf(l.ChatID))
}

// useOf counts as a use of chatID, "" for no chat.
func useOf(chatID string) func(context.Context, *store.Change) error {
	return func(ctx context.Context, c *store.Change) error {
		if chatID == "" {
			return nil
		}
		return c.UseChat(ctx, chatID, time.Now().UnixMilli())
	}
}

// Release forgets a run's lease and counts as a use of its chat, in one save; releasing a gone one is not an error (both
// the terminal frame and the cancel path release), nor is a chat that went before its run.
func (s *Store) Release(ctx context.Context, workflowID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, had := s.rowLocked(workflowID)
	if !had {
		return nil
	}
	delete(s.leases, workflowID)
	s.commitLocked(workflowID, before, had)
	use := useOf(before.ChatID)
	return s.persistLocked(ctx, workflowID, func(ctx context.Context, c *store.Change) error {
		if err := use(ctx, c); !errors.Is(err, store.ErrNoChat) {
			return err
		}
		return nil
	})
}

// SetFirstAbsentAt starts or clears a lease's continuous-absence clock.
func (s *Store) SetFirstAbsentAt(ctx context.Context, workflowID string, at time.Time) error {
	return s.update(ctx, workflowID, func(l *Lease) bool {
		if l.FirstAbsentAt.Equal(at) {
			return false
		}
		l.FirstAbsentAt = at
		return true
	})
}

// SetAutoResumeStoppedAt records when marotte stopped resuming a run on its own, or clears it with the zero time;
// ErrNotFound when no lease holds the run.
func (s *Store) SetAutoResumeStoppedAt(ctx context.Context, workflowID string, at time.Time) error {
	return s.update(ctx, workflowID, func(l *Lease) bool {
		if l.AutoResumeStoppedAt.Equal(at) {
			return false
		}
		l.AutoResumeStoppedAt = at
		return true
	})
}

// SetDepth sets a lease's chain depth; ErrNotFound when no lease holds the run.
func (s *Store) SetDepth(ctx context.Context, workflowID string, depth int) error {
	return s.update(ctx, workflowID, func(l *Lease) bool {
		if l.Depth == depth {
			return false
		}
		l.Depth = depth
		return true
	})
}

// update applies change to a held lease and persists it when change reports a difference.
func (s *Store) update(ctx context.Context, workflowID string, change func(l *Lease) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.leases[workflowID]
	if !ok {
		return ErrNotFound
	}
	before := l.Row()
	l = l.clone()
	if !change(&l) {
		return nil
	}
	s.leases[workflowID] = l
	s.commitLocked(workflowID, before, true)
	return s.persistLocked(ctx, workflowID)
}

// UpdateStoppedProcesses rewrites the run's stopped-process notes through change, which reports whether it changed
// them; ErrNotFound when no lease holds the run.
func (s *Store) UpdateStoppedProcesses(
	ctx context.Context, workflowID string,
	change func(notes []marotte.StoppedProcessNote) ([]marotte.StoppedProcessNote, bool),
) error {
	return s.update(ctx, workflowID, func(l *Lease) bool {
		notes, changed := change(l.StoppedProcesses)
		if changed {
			l.StoppedProcesses = notes
		}
		return changed
	})
}

// SetParentSessionID records the run's parent session; ErrNotFound when no lease holds the run.
func (s *Store) SetParentSessionID(ctx context.Context, workflowID, session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.leases[workflowID]
	if !ok {
		return ErrNotFound
	}
	if l.ParentSessionID == session {
		return nil
	}
	before := l.Row()
	l.ParentSessionID = session
	s.leases[workflowID] = l
	s.commitLocked(workflowID, before, true)
	return s.persistLocked(ctx, workflowID)
}

// SetChatID names the chat that started the run on a lease that names none; ErrNotFound when no lease holds the run.
func (s *Store) SetChatID(ctx context.Context, workflowID, chatID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.leases[workflowID]
	if !ok {
		return ErrNotFound
	}
	if l.ChatID != "" {
		return nil
	}
	before := l.Row()
	l.ChatID = chatID
	s.leases[workflowID] = l
	s.commitLocked(workflowID, before, true)
	return s.persistLocked(ctx, workflowID)
}

// SetDeadline re-stamps a lease's deadline, or parks it with the zero time.
// The error reports DURABILITY, not the mutation: when the lease exists the in-memory
// deadline is set regardless. ErrNotFound is the one error meaning nothing was stored.
func (s *Store) SetDeadline(ctx context.Context, workflowID string, deadline time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.leases[workflowID]
	if !ok {
		return ErrNotFound
	}
	if l.Deadline.Equal(deadline) {
		return nil
	}
	before := l.Row()
	l.Deadline = deadline
	s.leases[workflowID] = l
	s.commitLocked(workflowID, before, true)
	return s.persistLocked(ctx, workflowID)
}

// persistLocked saves the run's lease as it is now, or that it has none, and what also does in the same save.
func (s *Store) persistLocked(ctx context.Context, workflowID string, also ...func(context.Context, *store.Change) error) error {
	if s.db == nil {
		return nil
	}
	// A run missing from a set nobody read may have a lease on disk, whose notes a save would lose.
	if s.unread != nil {
		return s.unread
	}
	l, held := s.leases[workflowID]
	data, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("encode the lease of run %s: %w", workflowID, err)
	}
	if err := s.db.Save(ctx, func(ctx context.Context, c *store.Change) error {
		for _, more := range also {
			if err := more(ctx, c); err != nil {
				return err
			}
		}
		if !held {
			return c.DropLease(ctx, workflowID)
		}
		return c.PutLease(ctx, &store.Lease{Workflow: workflowID, Chat: l.ChatID, JSON: data})
	}); err != nil {
		return fmt.Errorf("save the lease of run %s: %w", workflowID, err)
	}
	return nil
}
