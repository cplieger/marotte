package subject

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cplieger/marotte/internal/marotte"
)

// RingVersions is how many versions a row collection remembers for `?since`. A version older
// than the ring answers the whole collection.
const RingVersions = 64

// Row is one keyed row at the version it last changed. A Row is never written after Apply
// publishes it: a change replaces the pointer, so a held snapshot keeps the value it read. RV
// encodes as a decimal string: a uint64 past 2^53 does not survive a JSON number.
type Row[T any] struct {
	Value T      `json:"value"`
	Key   string `json:"key"`
	RV    uint64 `json:"rv,string"`
}

// Change is what a reader applies: the rows changed and the keys removed after the version it
// held, and the collection's version. Whole means Upserts is every current row and replaces
// what the reader holds, so Removed is empty.
type Change[T any] struct {
	kind    Kind
	ref     string
	Upserts []*Row[T]
	Removed []string
	Version uint64
	Whole   bool
}

// Stamp is the frame stamp of the change's version.
func (c Change[T]) Stamp() marotte.SubjectStamp {
	return marotte.SubjectStamp{Kind: string(c.kind), Ref: c.ref, Version: strconv.FormatUint(c.Version, 10)}
}

type ringEntry struct {
	keys    []string
	version uint64
}

// Rows is a row subject's state, its version and its `since` ring. Its writer calls Apply
// inside the critical section that publishes the change, so the frame and the version come
// from one section; Rows' own mutex only orders Apply against the readers.
type Rows[T any] struct {
	versions *Versions
	equal    func(a, b T) bool
	rows     map[string]*Row[T]
	kind     Kind
	ref      string
	ring     []ringEntry
	// floor is the oldest version Since answers as a delta: versions minted for this subject
	// before the collection existed, or evicted from the ring, are not in it.
	floor   uint64
	version uint64
	mu      sync.Mutex
}

// NewRows starts the collection of (kind, ref) at the registry's current version. equal
// decides an unchanged value, which Apply mints nothing for.
func NewRows[T any](versions *Versions, kind Kind, ref string, equal func(a, b T) bool) *Rows[T] {
	cur := versions.current(kind, ref)
	return &Rows[T]{
		versions: versions, equal: equal, rows: map[string]*Row[T]{},
		kind: kind, ref: ref, floor: cur, version: cur,
	}
}

// Version is the collection's current version.
func (r *Rows[T]) Version() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.version
}

// Apply upserts and then removes, minting one version when a row's value changed, a row was
// added or a held key was removed. A removal wins over an upsert of the same key. It answers
// the change, or false when nothing changed and nothing was minted.
func (r *Rows[T]) Apply(upserts map[string]T, removed []string) (Change[T], bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	dropped := make(map[string]bool, len(removed))
	gone := map[string]bool{}
	for _, k := range removed {
		dropped[k] = true
		if _, ok := r.rows[k]; ok {
			gone[k] = true
		}
	}
	changed := make([]string, 0, len(upserts))
	for k, v := range upserts {
		if dropped[k] {
			continue
		}
		if old, ok := r.rows[k]; ok && r.equal(old.Value, v) {
			continue
		}
		changed = append(changed, k)
	}
	if len(changed) == 0 && len(gone) == 0 {
		return Change[T]{}, false
	}
	slices.Sort(changed)
	version := r.versions.bump(r.kind, r.ref)
	c := Change[T]{kind: r.kind, ref: r.ref, Version: version, Upserts: make([]*Row[T], 0, len(changed))}
	for _, k := range changed {
		row := &Row[T]{Key: k, Value: upserts[k], RV: version}
		r.rows[k] = row
		c.Upserts = append(c.Upserts, row)
	}
	for k := range gone {
		delete(r.rows, k)
		c.Removed = append(c.Removed, k)
	}
	slices.Sort(c.Removed)
	r.version = version
	r.ring = append(r.ring, ringEntry{version: version, keys: append(changed, c.Removed...)})
	if len(r.ring) > RingVersions {
		r.floor = r.ring[0].version
		r.ring = slices.Delete(r.ring, 0, 1)
	}
	return c, true
}

// Since answers what changed after v: the current row of each key changed after it, each key
// removed after it, and the version. A v the ring no longer covers, or one above the current
// version (a reader holding another process's version), answers the whole collection.
func (r *Rows[T]) Since(v uint64) Change[T] {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v < r.floor || v > r.version {
		return r.wholeLocked()
	}
	c := Change[T]{kind: r.kind, ref: r.ref, Version: r.version}
	seen := map[string]bool{}
	for _, e := range r.ring {
		if e.version <= v {
			continue
		}
		for _, k := range e.keys {
			if seen[k] {
				continue
			}
			seen[k] = true
			if row, ok := r.rows[k]; ok {
				c.Upserts = append(c.Upserts, row)
			} else {
				c.Removed = append(c.Removed, k)
			}
		}
	}
	slices.SortFunc(c.Upserts, func(a, b *Row[T]) int { return strings.Compare(a.Key, b.Key) })
	slices.Sort(c.Removed)
	return c
}

// Snapshot answers the whole collection at its version.
func (r *Rows[T]) Snapshot() Change[T] {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.wholeLocked()
}

func (r *Rows[T]) wholeLocked() Change[T] {
	c := Change[T]{kind: r.kind, ref: r.ref, Version: r.version, Whole: true, Upserts: make([]*Row[T], 0, len(r.rows))}
	for _, row := range r.rows {
		c.Upserts = append(c.Upserts, row)
	}
	slices.SortFunc(c.Upserts, func(a, b *Row[T]) int { return strings.Compare(a.Key, b.Key) })
	return c
}
