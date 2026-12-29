// Package tabs is the open-tab set: what is open, in what order, at what version. One record
// per tab, removal stated explicitly, one version for the collection. No HTTP or SSE here.
//
// The lock ordering is the correctness argument. Every mutation runs:
//
//	writeMu.Lock
//	  stateMu.Lock ; clone the state ; stateMu.Unlock
//	  mutate and validate the clone ; save the clone
//	  stateMu.Lock ; publish the clone ; stateMu.Unlock
//	writeMu.Unlock
//
// writeMu FIRST, or two opens clone one state and the second saves over the first
// (TestOpen_ConcurrentOpensAllSurvive). No path may hold stateMu while waiting on writeMu.
// List takes stateMu alone, so a reader never waits for the disk.
package tabs

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// MaxTabs bounds what a client may name in one request, not what may be open.
const MaxTabs = 500

// MaxOpenTabs is the PRODUCT limit; Open refuses past it with ErrTooMany. At the limit New
// chat stops working (it opens a tab), so the client says "close a tab first".
const MaxOpenTabs = 48

// maxRefBytes caps one subject's Ref (a chat id or an absolute path).
const maxRefBytes = 512

// The sentinels this package returns, compared with errors.Is; each is wrapped with the
// offending value.
var (
	// ErrOrderMismatch means the ids handed to Reorder do not name every open
	// tab exactly once. Nothing is applied.
	ErrOrderMismatch = errors.New("tab order does not name every open tab exactly once")
	// ErrTooMany means MaxOpenTabs tabs are already open.
	ErrTooMany = errors.New("too many open tabs")
	// ErrBadKind means the kind is not a marotte.TabKind.
	ErrBadKind = errors.New("unknown tab kind")
	// ErrBadRef means the ref does not fit its kind: missing where the kind
	// needs one, present on a singleton, or over maxRefBytes.
	ErrBadRef = errors.New("bad tab ref")
	// errNotOpen means the id handed to Reparent names no open tab (unlike a pin, a reparent is a
	// statement about a tab, so it is refused).
	errNotOpen = errors.New("tab is not open")
	// ErrCycle means Reparent was asked to hang a tab under itself or under one
	// of its own descendants.
	ErrCycle = errors.New("a tab cannot be its own ancestor")
	// errRefTaken means Retarget was asked for a (kind, ref) another open tab holds.
	errRefTaken = errors.New("another tab holds that ref")
)

// Store is the open-tab set, safe for concurrent use. The ZERO VALUE IS NOT USABLE; construct
// with NewStore. The slice IS the order; lookup indexes are per call so they cannot desync.
// The caller must hand version N's event to its hub before starting the mutation that makes
// N+1 (the membership coordinator's lock does); a slip costs a client re-list, not a tab.
// The version counts from 0 in each process: a page compares it within one epoch.
type Store struct {
	db *store.DB
	// unread is why the tabs could not be read, set by NewStore alone.
	unread error
	// now is time.Now outside tests, which set it before the first mutation.
	now     func() time.Time
	tabs    []marotte.TabSubject  // guarded by stateMu
	recent  []marotte.RecentClose // guarded by stateMu
	shown   []marotte.RecentClose // guarded by stateMu
	version uint64                // guarded by stateMu
	// window is the History window, written under writeMu and stateMu, so either lock reads it.
	window  time.Duration
	stateMu sync.Mutex // guards tabs, recent, shown and version; held briefly, NEVER across I/O
	writeMu sync.Mutex // serialises mutate-and-save; the I/O lock
}

// NewStore reads the open tabs of db, showing the held closes inside window. It ALWAYS returns a store; the error is
// diagnostic (warn and continue, invariant 6), and then the set is empty and nothing can be saved (Err).
func NewStore(ctx context.Context, db *store.DB, window time.Duration) (*Store, error) {
	s := &Store{db: db, now: time.Now, window: window}
	open, recent, err := db.Tabs(ctx)
	if err != nil {
		s.unread = fmt.Errorf("read the open tabs: %w", err)
		return s, s.unread
	}
	now := s.now().UnixMilli()
	s.tabs, s.recent = open, dropPastHold(recent, now)
	s.shown = shownAt(s.recent, window, now)
	return s, nil
}

// Err is nil while the tabs can be read and saved, else why not: what is open is then unknown, and a save would write
// the empty set over it.
func (s *Store) Err() error { return cmp.Or(s.unread, s.db.Err()) }

// newID mints a tab id: hex of 16 bytes from crypto/rand (the id is an address a client
// sends back). rand.Read never fails since Go 1.24.
func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// checkSubject reports whether (kind, ref) names something this store can hold.
// Returns ErrBadKind or ErrBadRef.
func checkSubject(kind marotte.TabKind, ref string) error {
	if !kind.Valid() {
		return fmt.Errorf("%w: %q", ErrBadKind, kind)
	}
	switch {
	case kind.Singleton() && ref != "":
		return fmt.Errorf("%w: kind %q is a singleton and takes no ref, got %q", ErrBadRef, kind, ref)
	case !kind.Singleton() && ref == "":
		return fmt.Errorf("%w: kind %q needs a ref", ErrBadRef, kind)
	case len(ref) > maxRefBytes:
		return fmt.Errorf("%w: ref is %d bytes, max %d", ErrBadRef, len(ref), maxRefBytes)
	}
	return nil
}
