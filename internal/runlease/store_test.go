package runlease

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/testsupport"
)

func openStore(t *testing.T, db *store.DB) *Store {
	t.Helper()
	s, err := NewStore(t.Context(), db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s
}

// TestStore_RoundTripsALeaseAcrossARestart pins lease durability: a run outlives the process.
func TestStore_RoundTripsALeaseAcrossARestart(t *testing.T) {
	t.Parallel()
	db := testsupport.ChatDB(t, t.TempDir())
	s := openStore(t, db)
	deadline := time.Date(2026, 8, 1, 4, 0, 0, 0, time.UTC)
	want := Lease{
		StartedAt:     time.Date(2026, 8, 1, 3, 0, 0, 0, time.UTC),
		Deadline:      deadline,
		WorkflowID:    "wf_1",
		Recipe:        "publish",
		FirstAbsentAt: deadline.Add(-time.Hour),
	}
	if err := s.Put(t.Context(), &want); err != nil {
		t.Fatalf("Put: %v", err)
	}

	reopened := openStore(t, db)
	got, ok := reopened.Get("wf_1")
	if !ok {
		t.Fatal("the lease did not survive the restart, so the run is unbounded and unattributed")
	}
	if got.Recipe != want.Recipe {
		t.Errorf("recipe = %q, want %q", got.Recipe, want.Recipe)
	}
	if !got.StartedAt.Equal(want.StartedAt) {
		t.Errorf("StartedAt = %v, want %v", got.StartedAt, want.StartedAt)
	}
	if !got.FirstAbsentAt.Equal(want.FirstAbsentAt) {
		t.Errorf("FirstAbsentAt = %v, want %v; the continuous-absence clock did not survive restart", got.FirstAbsentAt, want.FirstAbsentAt)
	}
	// The DEADLINE must NOT survive: it was set by a dead process.
	if got.Bounded() {
		t.Errorf("the reloaded lease carries deadline %v; a stale deadline would cancel a run "+
			"the moment it resumed", got.Deadline)
	}
}

// TestStore_RoundTripsTheLaunchingChat: the chat id is the live-runs projection's payload.
func TestStore_RoundTripsTheLaunchingChat(t *testing.T) {
	t.Parallel()
	db := testsupport.ChatDB(t, t.TempDir())
	if err := db.PutHead(t.Context(), "c-live", 1, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := openStore(t, db).Put(t.Context(), &Lease{Recipe: "publish", WorkflowID: "wf_1", ChatID: "c-live"}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	got, ok := openStore(t, db).Get("wf_1")
	if !ok || got.ChatID != "c-live" {
		t.Errorf("the lease after a restart = %+v, %v; want it with its chat", got, ok)
	}
	if k, _, err := db.Keeper(t.Context(), "c-live"); err != nil || k.LastUse < time.Now().Add(-time.Minute).UnixMilli() {
		t.Errorf("the chat's last use = %d, %v; want the start of its run", k.LastUse, err)
	}
}

// A run of a chat that is gone is on the wire all the same, so its lease stays in memory and the caller hears why it is
// not saved.
func TestStore_ALeaseOfAChatThatIsGone(t *testing.T) {
	t.Parallel()
	db := testsupport.ChatDB(t, t.TempDir())
	s := openStore(t, db)
	if err := s.Put(t.Context(), &Lease{WorkflowID: "wf_1", ChatID: "c-gone"}); !errors.Is(err, store.ErrNoChat) {
		t.Errorf("Put = %v, want ErrNoChat", err)
	}
	if _, held := s.Get("wf_1"); !held {
		t.Error("the lease is not held in memory")
	}
	if rows, err := db.Leases(t.Context()); err != nil || len(rows) != 0 {
		t.Errorf("saved leases = %v, %v; want none", rows, err)
	}
}

// Leases that could not be read are never written over: the caller hears why nothing is saved.
func TestStore_LeasesNobodyReadAreNotWrittenOver(t *testing.T) {
	t.Parallel()
	db := testsupport.ChatDB(t, t.TempDir())
	if err := openStore(t, db).Put(t.Context(), &Lease{WorkflowID: "wf_1", Recipe: "kept"}); err != nil {
		t.Fatal(err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	s, err := NewStore(ended, db)
	if err == nil {
		t.Fatal("Setup: the leases were read")
	}

	if err := s.Put(t.Context(), &Lease{WorkflowID: "wf_1", Recipe: "new"}); err == nil {
		t.Error("Put = nil, want why the leases are not known")
	}

	if l, held := openStore(t, db).Get("wf_1"); !held || l.Recipe != "kept" {
		t.Errorf("the saved lease = %+v, held %v; want the one from before", l, held)
	}
}

// TestStore_RefusesALeaseItCouldNotActOn: a lease with no id has no key, and one whose id is no workflow's is refused
// when it is read again.
func TestStore_RefusesALeaseItCouldNotActOn(t *testing.T) {
	t.Parallel()
	s := NewMemory()
	for _, id := range []string{"", "wf/../x"} {
		if err := s.Put(t.Context(), &Lease{WorkflowID: id, Recipe: "publish"}); err == nil {
			t.Errorf("a lease with the workflow id %q was accepted", id)
		}
	}
	if got := len(s.List()); got != 0 {
		t.Errorf("a refused lease landed anyway: %d held", got)
	}
}

// TestStore_SetFirstAbsentAtTracksContinuousAbsence: the first miss stamps the
// persisted clock, and a later sighting clears it.
func TestStore_SetFirstAbsentAtTracksContinuousAbsence(t *testing.T) {
	t.Parallel()
	s := NewMemory()
	const id = "wf_1"
	if err := s.Put(t.Context(), &Lease{WorkflowID: id}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	absentAt := time.Date(2026, 9, 5, 12, 0, 0, 0, time.UTC)
	if err := s.SetFirstAbsentAt(t.Context(), id, absentAt); err != nil {
		t.Fatalf("SetFirstAbsentAt: %v", err)
	}
	got, _ := s.Get(id)
	if !got.FirstAbsentAt.Equal(absentAt) {
		t.Errorf("FirstAbsentAt = %v, want %v", got.FirstAbsentAt, absentAt)
	}

	if err := s.SetFirstAbsentAt(t.Context(), id, time.Time{}); err != nil {
		t.Fatalf("clear FirstAbsentAt: %v", err)
	}
	got, _ = s.Get(id)
	if !got.FirstAbsentAt.IsZero() {
		t.Errorf("FirstAbsentAt = %v after the run reappeared, want zero", got.FirstAbsentAt)
	}

	if err := s.SetFirstAbsentAt(t.Context(), "wf_gone", absentAt); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetFirstAbsentAt(wf_gone) = %v, want ErrNotFound", err)
	}
}

// TestStore_SetDeadlineIsTheReArm: every start re-stamps, every pause parks, and a lease
// that is gone cannot be re-armed.
func TestStore_SetDeadlineIsTheReArm(t *testing.T) {
	t.Parallel()
	s := NewMemory()
	const id = "wf_1"
	if err := s.Put(t.Context(), &Lease{WorkflowID: id}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	first := time.Now().Add(time.Hour)
	if err := s.SetDeadline(t.Context(), id, first); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	if got, _ := s.Get(id); !got.Deadline.Equal(first) {
		t.Errorf("deadline = %v, want %v", got.Deadline, first)
	}

	if err := s.SetDeadline(t.Context(), id, time.Time{}); err != nil {
		t.Fatalf("park: %v", err)
	}
	if got, _ := s.Get(id); got.Bounded() {
		t.Error("a parked lease still reports bounded, so its timer could still cancel it")
	}

	// The resume gets a FRESH budget, not the first one's remainder.
	second := time.Now().Add(time.Hour)
	if err := s.SetDeadline(t.Context(), id, second); err != nil {
		t.Fatalf("re-arm: %v", err)
	}
	if got, _ := s.Get(id); !got.Deadline.Equal(second) {
		t.Errorf("the resume did not take the fresh deadline: %v", got.Deadline)
	}

	if err := s.SetDeadline(t.Context(), "wf_gone", first); err == nil {
		t.Error("a released lease was re-armed, so a timer would outlive its run")
	}
}

// TestStore_ReleaseIsIdempotent: both the terminal frame and the cancel path
// release, and neither knows which arrived first.
func TestStore_ReleaseIsIdempotent(t *testing.T) {
	t.Parallel()
	s := NewMemory()
	if err := s.Put(t.Context(), &Lease{WorkflowID: "wf_1"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Release(t.Context(), "wf_1"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := s.Release(t.Context(), "wf_1"); err != nil {
		t.Errorf("a second release failed: %v", err)
	}
	if err := s.Release(t.Context(), ""); err != nil {
		t.Errorf("releasing the empty id failed: %v", err)
	}
	if _, ok := s.Get("wf_1"); ok {
		t.Error("the lease survived its release")
	}
}

// The inventory every page reads keeps its order.
func TestStore_ListIsOrdered(t *testing.T) {
	t.Parallel()
	s := NewMemory()
	for _, id := range []string{"wf_c", "wf_a", "wf_b"} {
		if err := s.Put(t.Context(), &Lease{WorkflowID: id}); err != nil {
			t.Fatalf("Put %s: %v", id, err)
		}
	}
	got := s.List()
	for i, want := range []string{"wf_a", "wf_b", "wf_c"} {
		if got[i].WorkflowID != want {
			t.Errorf("List()[%d] = %q, want %q", i, got[i].WorkflowID, want)
		}
	}
}

// announcement is one row change BindInventory's announcer was handed.
type announcement struct {
	version string
	row     Row
	live    bool
}

// bindInventory binds s to a fresh registry and returns the announcements it records.
func bindInventory(s *Store) *[]announcement {
	got := &[]announcement{}
	s.BindInventory(&subject.Versions{}, func(row Row, live bool, version string) {
		*got = append(*got, announcement{row: row, live: live, version: version})
	})
	return got
}

// TestStoreAnnouncesEachRowChange pins the `runs` version as a count of row changes: each one
// mints a strictly greater version and announces its row, a mutation that leaves the row as it
// was mints nothing, and ListStamped serves the last announced version.
func TestStoreAnnouncesEachRowChange(t *testing.T) {
	s := NewMemory()
	got := bindInventory(s)
	if leases, version := s.ListStamped(); len(leases) != 0 || version != subject.Unminted {
		t.Fatalf("fresh ListStamped = (%d leases, %q), want (0, %q)", len(leases), version, subject.Unminted)
	}
	ctx := t.Context()
	start := time.Now()
	armed := start.Add(time.Hour)
	steps := []struct {
		do   func() error
		want *announcement
		name string
	}{
		{name: "Put", do: func() error {
			return s.Put(ctx, &Lease{WorkflowID: "wf_1", ChatID: "c1", StartedAt: start})
		}, want: &announcement{row: Row{StartedAt: start, WorkflowID: "wf_1", ChatID: "c1"}, live: true}},
		{name: "an unchanged Put", do: func() error {
			return s.Put(ctx, &Lease{WorkflowID: "wf_1", ChatID: "c1", Recipe: "r", StartedAt: start})
		}},
		{
			name: "SetDeadline arms", do: func() error { return s.SetDeadline(ctx, "wf_1", armed) },
			want: &announcement{row: Row{StartedAt: start, WorkflowID: "wf_1", ChatID: "c1", Executing: true}, live: true},
		},
		{name: "a refill", do: func() error { return s.SetDeadline(ctx, "wf_1", armed.Add(time.Minute)) }},
		{name: "SetParentSessionID", do: func() error { return s.SetParentSessionID(ctx, "wf_1", "sess") }},
		{
			name: "SetDeadline parks", do: func() error { return s.SetDeadline(ctx, "wf_1", time.Time{}) },
			want: &announcement{row: Row{StartedAt: start, WorkflowID: "wf_1", ChatID: "c1"}, live: true},
		},
		{
			name: "Release", do: func() error { return s.Release(ctx, "wf_1") },
			want: &announcement{row: Row{WorkflowID: "wf_1", ChatID: "c1"}, live: false},
		},
		{name: "releasing a released lease", do: func() error { return s.Release(ctx, "wf_1") }},
	}
	last := subject.Unminted
	for _, step := range steps {
		before := len(*got)
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch added := (*got)[before:]; {
		case step.want == nil && len(added) != 0:
			t.Errorf("%s moved no row but announced %+v", step.name, added)
		case step.want != nil && len(added) != 1:
			t.Fatalf("%s: %d announcements, want 1", step.name, len(added))
		case step.want != nil:
			a := added[0]
			if a.row != step.want.row || a.live != step.want.live {
				t.Errorf("%s announced %+v live=%v, want %+v live=%v", step.name, a.row, a.live, step.want.row, step.want.live)
			}
			if !versionAbove(a.version, last) {
				t.Errorf("%s announced version %q, not above %q", step.name, a.version, last)
			}
			last = a.version
		}
		if _, v := s.ListStamped(); v != last {
			t.Errorf("after %s: ListStamped version = %q, want the last announced %q", step.name, v, last)
		}
	}
}

// A failed persist keeps the in-memory change, so the change is announced and served at its
// version: a reader holding that version is never refused the row it was told about.
func TestStoreAnnouncesARowChangeWhosePersistFailed(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, testsupport.ChatDB(t, dir))
	got := bindInventory(s)
	testsupport.CloseChatDB(t, dir)
	ctx := t.Context()

	if err := s.Put(ctx, &Lease{WorkflowID: "wf_1"}); err == nil {
		t.Fatal("Put saved into a closed database; the failed-persist arm is untested")
	}
	leases, v := s.ListStamped()
	if len(*got) != 1 || !(*got)[0].live || len(leases) != 1 || v != (*got)[0].version {
		t.Fatalf("after a failed Put: announced %+v, ListStamped (%d leases, %q); want one live announcement served at its version",
			*got, len(leases), v)
	}

	if err := s.Release(ctx, "wf_1"); err == nil {
		t.Fatal("Release saved into a closed database")
	}
	leases, v = s.ListStamped()
	if len(*got) != 2 || (*got)[1].live || len(leases) != 0 || v != (*got)[1].version {
		t.Errorf("after a failed Release: announced %+v, ListStamped (%d leases, %q); want a gone announcement served at its version",
			*got, len(leases), v)
	}
}

// versionAbove compares two decimal `runs` versions.
func versionAbove(a, b string) bool {
	x, errA := strconv.ParseUint(a, 10, 64)
	y, errB := strconv.ParseUint(b, 10, 64)
	return errA == nil && errB == nil && x > y
}

// The parent session survives a restart: after one, it is the only host marotte reads the run's
// questions through.
func TestStore_SetParentSessionIDIsDurable(t *testing.T) {
	t.Parallel()
	db := testsupport.ChatDB(t, t.TempDir())
	s := openStore(t, db)
	if err := s.Put(t.Context(), &Lease{WorkflowID: "wf_1"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.SetParentSessionID(t.Context(), "wf_1", "sess_parent"); err != nil {
		t.Fatalf("SetParentSessionID: %v", err)
	}
	reopened := openStore(t, db)
	if got, _ := reopened.Get("wf_1"); got.ParentSessionID != "sess_parent" {
		t.Errorf("after a restart ParentSessionID = %q, want sess_parent", got.ParentSessionID)
	}
	if err := s.SetParentSessionID(t.Context(), "wf_gone", "sess_parent"); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetParentSessionID on no lease = %v, want ErrNotFound", err)
	}
}

func TestStore_SetDepthIsDurable(t *testing.T) {
	t.Parallel()
	db := testsupport.ChatDB(t, t.TempDir())
	s := openStore(t, db)
	if err := s.Put(t.Context(), &Lease{WorkflowID: "wf_1", Depth: 2}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.SetDepth(t.Context(), "wf_1", 0); err != nil {
		t.Fatalf("SetDepth: %v", err)
	}
	reopened := openStore(t, db)
	if got, _ := reopened.Get("wf_1"); got.Depth != 0 {
		t.Errorf("after a restart Depth = %d, want 0", got.Depth)
	}
	if err := s.SetDepth(t.Context(), "wf_gone", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetDepth on no lease = %v, want ErrNotFound", err)
	}
}
