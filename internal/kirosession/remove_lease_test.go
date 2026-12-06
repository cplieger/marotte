//go:build linux

package kirosession

import (
	"errors"
	"testing"
	"time"
)

// leaseCall is one release a removal asked for.
type leaseCall struct {
	at time.Time
	id string
}

// A whole run's removal records its lease row's start, and the teardown releases exactly that start: a removal
// interrupted before the release finishes it on a later Settle, and a run with no lease releases nothing.
func TestRemoveFinishedRun_RecordsTheLeaseStartItReleases(t *testing.T) {
	started := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		leased    bool
		failFirst bool
	}{
		{name: "leased", leased: true},
		{name: "release fails, then settles", leased: true, failFirst: true},
		{name: "no lease"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			writeRun(t, sessions, testWorkspace, fixtureRun{
				id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1"},
			})
			r := testReaper(t, sessions, testWorkspace)
			r.leaseStart = func(id string) (time.Time, bool) { return started, tc.leased && id == "wf_a" }
			var calls []leaseCall
			fail := tc.failFirst
			r.releaseLease = func(id string, at time.Time) error {
				if fail {
					return errors.New("runs.json is read-only")
				}
				calls = append(calls, leaseCall{at: at, id: id})
				return nil
			}

			if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
				t.Fatalf("RemoveFinishedRun() = %v", err)
			}
			if tc.failFirst {
				if len(calls) != 0 {
					t.Fatalf("releases before the retry = %+v, want none", calls)
				}
				fail = false
				if _, err := r.Settle(); err != nil {
					t.Fatalf("Settle() = %v", err)
				}
			}

			var begin *journalRow
			for _, row := range journalOps(t, sessions) {
				if row.Op == opBegin {
					begin = &row
				}
			}
			switch {
			case begin == nil:
				t.Fatal("no begin row")
			case !tc.leased:
				if begin.LeaseStartedAt != nil || len(calls) != 0 {
					t.Errorf("begin lease %v, releases %+v; want none of either", begin.LeaseStartedAt, calls)
				}
			default:
				if begin.LeaseStartedAt == nil || !begin.LeaseStartedAt.Equal(started) {
					t.Errorf("begin lease_started_at = %v, want %v", begin.LeaseStartedAt, started)
				}
				if len(calls) != 1 || calls[0].id != "wf_a" || !calls[0].at.Equal(started) {
					t.Errorf("releases = %+v, want wf_a at %v once", calls, started)
				}
			}
		})
	}
}
