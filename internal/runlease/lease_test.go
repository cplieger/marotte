package runlease

import (
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/testsupport"
)

// TestLeaseBounded_IsTheSuccessorOfTheArmMap pins the zero-deadline meaning three readers
// depend on: the timer's liveness test, the step cap, and the re-arm.
func TestLeaseBounded_IsTheSuccessorOfTheArmMap(t *testing.T) {
	t.Parallel()
	now := time.Now()

	parked := Lease{WorkflowID: "wf_1"}
	if parked.Bounded() {
		t.Error("a lease with no deadline reported bounded; a parked run must not be cancellable")
	}
	if parked.expired(now.Add(time.Hour)) {
		t.Error("a parked lease reported expired; a run parked for a week must not be cancelled for it")
	}

	live := Lease{WorkflowID: "wf_1", Deadline: now.Add(time.Minute)}
	if !live.Bounded() {
		t.Error("a lease with a deadline reported unbounded")
	}
	if live.expired(now) {
		t.Error("a lease expired before its deadline")
	}
	if !live.expired(now.Add(time.Minute)) {
		t.Error("a lease was not expired AT its deadline; the timer fires then")
	}
}

// TestLease_KeepsItsChatAcrossAReload pins that an attached lease is written and loaded back with its chat.
func TestLease_KeepsItsChatAcrossAReload(t *testing.T) {
	t.Parallel()
	db := testsupport.ChatDB(t, t.TempDir())
	if err := db.PutHead(t.Context(), "c1", 1, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, db)
	l := &Lease{WorkflowID: "wf_1", Recipe: "publish", ChatID: "c1", ParentSessionID: "sess_chat"}
	if err := s.Put(t.Context(), l); err != nil {
		t.Fatalf("Put of a lease: %v", err)
	}
	reopened := openStore(t, db)
	got, held := reopened.Get("wf_1")
	if !held {
		t.Fatal("the lease was dropped on load")
	}
	if got.ChatID != "c1" || got.ParentSessionID != "sess_chat" {
		t.Errorf("loaded lease = chat %q parent %q, want c1 sess_chat", got.ChatID, got.ParentSessionID)
	}
}

// expired reports whether the lease's deadline has passed at now; a parked lease never expires.
func (l *Lease) expired(now time.Time) bool {
	return l.Bounded() && !now.Before(l.Deadline)
}
