package runlease

import (
	"strings"
	"testing"
	"time"
)

// TestLeaseBounded_IsTheSuccessorOfTheArmMap pins the zero-deadline meaning three readers
// depend on: the timer's liveness test, the step cap, and the re-arm.
func TestLeaseBounded_IsTheSuccessorOfTheArmMap(t *testing.T) {
	t.Parallel()
	now := time.Now()

	parked := Lease{WorkflowID: "wf_1", Origin: OriginManual}
	if parked.Bounded() {
		t.Error("a lease with no deadline reported bounded; a parked run must not be cancellable")
	}
	if parked.expired(now.Add(time.Hour)) {
		t.Error("a parked lease reported expired; a run parked for a week must not be cancelled for it")
	}

	live := Lease{WorkflowID: "wf_1", Origin: OriginManual, Deadline: now.Add(time.Minute)}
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

// TestOriginValid pins that an unknown origin is refused on write and dropped on load.
func TestOriginValid(t *testing.T) {
	t.Parallel()
	for _, o := range []Origin{OriginScheduled, OriginTriggered, OriginManual, OriginAgent, OriginAttached} {
		if !o.valid() {
			t.Errorf("%q rejected", o)
		}
	}
	for _, o := range []Origin{"", "tui", "Scheduled", "manual "} {
		if o.valid() {
			t.Errorf("%q accepted", o)
		}
	}
}

// TestOriginChatParented pins which origins name a run parented on a chat's session: the agent's own launch and an
// API caller's attached one, never a parentless launch.
func TestOriginChatParented(t *testing.T) {
	t.Parallel()
	for o, want := range map[Origin]bool{
		OriginAgent: true, OriginAttached: true,
		OriginManual: false, OriginScheduled: false, OriginTriggered: false,
	} {
		if got := o.ChatParented(); got != want {
			t.Errorf("%q.ChatParented() = %v, want %v", o, got, want)
		}
	}
}

// TestAttachedLeaseRoundTrips pins that an attached lease is written and loaded back with its chat.
func TestAttachedLeaseRoundTrips(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	l := &Lease{WorkflowID: "wf_1", Recipe: "publish", Origin: OriginAttached, ChatID: "c1", ParentSessionID: "sess_chat"}
	if err := s.Put(t.Context(), l); err != nil {
		t.Fatalf("Put of an attached lease: %v", err)
	}
	reopened, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, held := reopened.Get("wf_1")
	if !held {
		t.Fatal("the attached lease was dropped on load")
	}
	if got.Origin != OriginAttached || got.ChatID != "c1" || got.ParentSessionID != "sess_chat" {
		t.Errorf("loaded lease = origin %q chat %q parent %q, want attached c1 sess_chat",
			got.Origin, got.ChatID, got.ParentSessionID)
	}
}

// TestCheck_NamesTheKnownOrigins pins check's refusal of an unknown origin as naming the known ones.
func TestCheck_NamesTheKnownOrigins(t *testing.T) {
	t.Parallel()
	err := (&Lease{WorkflowID: "wf_1", Origin: "tui"}).check()
	if err == nil || !strings.Contains(err.Error(), "scheduled/manual/agent/triggered") {
		t.Errorf("check() = %v, want the refusal to list the known origins", err)
	}
}

// expired reports whether the lease's deadline has passed at now; a parked lease never expires.
func (l *Lease) expired(now time.Time) bool {
	return l.Bounded() && !now.Before(l.Deadline)
}
