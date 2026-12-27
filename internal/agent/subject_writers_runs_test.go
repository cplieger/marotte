package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/subject/subjecttest"
)

// publishedSince decodes every frame the hub buffered after since, as each page receives it.
func publishedSince(t *testing.T, h *Runtime, since uint64) func() []marotte.ServerEvent {
	return func() []marotte.ServerEvent {
		var out []marotte.ServerEvent
		for _, e := range bufferedSince(h, since) {
			var evt marotte.ServerEvent
			if err := json.Unmarshal(e.Event.Data, &evt); err != nil {
				t.Fatalf("decode frame %s: %v", e.Event.Data, err)
			}
			out = append(out, evt)
		}
		return out
	}
}

// runsMutations is the lease store's `runs` writer list: a lease granted, its deadline armed, parked
// and released.
func runsMutations(store *runlease.Store) []subjecttest.Mutation {
	lease := &runlease.Lease{WorkflowID: "wf1", ChatID: "c1", Origin: runlease.OriginAgent}
	deadline := time.Now().Add(time.Hour)
	put := func(t *testing.T) {
		if err := store.Put(t.Context(), lease); err != nil {
			t.Errorf("Put: %v", err)
		}
	}
	arm := func(at time.Time) func(t *testing.T) {
		return func(t *testing.T) {
			if err := store.SetDeadline(t.Context(), "wf1", at); err != nil {
				t.Errorf("SetDeadline: %v", err)
			}
		}
	}
	release := func(t *testing.T) {
		if err := store.Release(t.Context(), "wf1"); err != nil {
			t.Errorf("Release: %v", err)
		}
	}
	return []subjecttest.Mutation{
		{Name: "grant", Change: put, Same: put},
		{Name: "arm the deadline", Change: arm(deadline), Same: arm(deadline)},
		{Name: "park", Change: arm(time.Time{}), Same: arm(time.Time{})},
		{Name: "release", Change: release, Same: release},
	}
}

func TestSubjectWriters_Runs(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	events := publishedSince(t, h, h.bus.fanout.Position().Head)
	subjecttest.Writers(t, subject.KindRuns, events, runsMutations(h.runs.leaseStore()))
}

// A GET /api/runs/live held at its encoder blocks none of the lease store's row changes.
func TestBlockedEncoder_Runs(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	store := h.runs.leaseStore()
	if err := store.Put(t.Context(), &runlease.Lease{WorkflowID: "wf0", ChatID: "c0", Origin: runlease.OriginAgent}); err != nil {
		t.Fatalf("Setup: Put: %v", err)
	}
	subjecttest.BlockedRead(t, http.HandlerFunc(h.runRoutes.handleLiveRuns), func() *http.Request {
		return httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/runs/live", http.NoBody)
	}, runsMutations(store))
}
