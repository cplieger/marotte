package agent

import (
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/testsupport"
)

// answerStore is the rig's run store with RemoveFinishedRun answering answers[id] for a listed id, recording every
// call.
type answerStore struct {
	*kirosession.Reaper
	answers map[string]error
	calls   []string
	mu      sync.Mutex
}

func (s *answerStore) RemoveFinishedRun(id string, endedBefore kirosession.R, opts kirosession.RemoveOptions) (kirosession.RunRemoval, error) {
	s.mu.Lock()
	s.calls = append(s.calls, id)
	s.mu.Unlock()
	if err, ok := s.answers[id]; ok {
		return kirosession.RunRemoval{}, err
	}
	return s.Reaper.RemoveFinishedRun(id, endedBefore, opts)
}

func (s *answerStore) called() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// answering installs an answerStore over d's reaper.
func (d *diskRig) answering(answers map[string]error) *answerStore {
	s := &answerStore{Reaper: d.h.sessionReaper, answers: answers}
	d.h.runs.store = s
	return s
}

const removalFailures = `marotte_retention_removal_failures_total`

// A run-dir rename that fails moves the shipped removal-failure counter, so its alert can fire. Serial: the series
// is process-wide.
func TestPurgeFinishedRuns_AFailedRenameCountsARemovalFailure(t *testing.T) {
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
	d.answering(map[string]error{
		"wf_1": &fs.PathError{Op: "renameat2", Path: d.runDir("wf_1"), Err: syscall.EIO},
	})
	before := testsupport.MetricValue(t, removalFailures)

	res := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	if got := testsupport.MetricValue(t, removalFailures) - before; got != 1 {
		t.Errorf("%s moved by %v, want 1", removalFailures, got)
	}
	if res.Errors != 1 {
		t.Errorf("Errors = %d, want 1", res.Errors)
	}
}

// A run another workspace owns, or whose copy is doubtful or not yet readable, is kept with no failure counted; a
// doubtful copy warns once per path across passes. Serial: slog capture and the process-wide counter.
func TestPurgeFinishedRuns_KeepsForeignDoubtfulAndUnreadCopies(t *testing.T) {
	d := newDiskRig(t)
	for _, id := range []string{"wf_foreign", "wf_ambig", "wf_ambig2", "wf_unproved"} {
		d.write(t, diskRun{id: id, status: "completed", parent: "sess_host", ended: daysAgo(8)})
	}
	store := d.answering(map[string]error{
		"wf_foreign":  kirosession.ErrRunForeign,
		"wf_ambig":    &kirosession.PathError{Err: kirosession.ErrRunAmbiguous, Path: "/w/ambig", Why: "no workspacePath"},
		"wf_ambig2":   &kirosession.PathError{Err: kirosession.ErrRunAmbiguous, Path: "/w/ambig2", Why: "no workspacePath"},
		"wf_unproved": &kirosession.PathError{Err: kirosession.ErrRunUnproved, Path: "/w/unproved", Why: "no state file"},
	})
	logs := capture.Default(t)
	before := testsupport.MetricValue(t, removalFailures)

	first := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)
	second := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	for i, res := range []RunPurgeResult{first, second} {
		if res.Errors != 0 || res.Kept != 4 || res.Purged != 0 {
			t.Errorf("pass %d = %+v, want 4 kept, 0 errors, 0 purged", i+1, res)
		}
		if res.NextDeadline.IsZero() {
			t.Errorf("pass %d NextDeadline is zero, want the unreadable copy's retry", i+1)
		}
	}
	if got := testsupport.MetricValue(t, removalFailures) - before; got != 0 {
		t.Errorf("%s moved by %v, want 0", removalFailures, got)
	}
	const msg capture.Message = "run retention: a copy of this run cannot be judged as this workspace's; keeping the run"
	if n := logs.CountExact(string(msg)); n != 2 {
		t.Errorf("WARN %q logged %d times over two passes, want 2, once per path", msg, n)
	}
	for _, path := range []string{"/w/ambig", "/w/ambig2"} {
		if !logs.HasAttr(msg, "path", path) {
			t.Errorf("WARN %q does not name path %s", msg, path)
		}
	}
	if n := logs.CountLevel(slog.LevelWarn, "run retention: removal failed"); n != 0 {
		t.Errorf("%d removal-failed WARNs, want 0", n)
	}
	if got := len(store.called()); got != 8 {
		t.Errorf("RemoveFinishedRun called %d times, want 8 (four runs, two passes)", got)
	}
}

// An answer that refuses every removal on this host stops the pass at the first run, counts no failure and warns
// once per kind across passes (the authority's own refusal is logged by the authority); a refusal that lapses by
// itself wakes the next pass when it can. Serial: slog capture.
func TestPurgeFinishedRuns_AHostRefusalStopsThePass(t *testing.T) {
	cases := []struct {
		err   error
		name  string
		wake  time.Duration
		warns int
	}{
		{
			name: "a foreign beat being watched",
			err: &kirosession.NotExclusiveError{
				Reason: "another marotte's beat is live", RetryIn: 90 * time.Second,
			},
			wake: 90 * time.Second,
		},
		{name: "redirected trash", err: fmt.Errorf("%w: %s", kirosession.ErrTrashRedirected, "/k/marotte-trash"), warns: 1},
		{name: "no rename without replace", err: kirosession.ErrNoReplaceUnsupported, warns: 1},
		{name: "cross mount", err: fmt.Errorf("%w: %s", kirosession.ErrCrossMount, "/k/sessions/b1"), warns: 1},
		{name: "unread journal", err: fmt.Errorf("%w: closed", kirosession.ErrJournalUnread), wake: runOwnedRetry, warns: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDiskRig(t)
			d.write(t, diskRun{id: "wf_old", status: "completed", parent: "sess_host", ended: daysAgo(9)})
			d.write(t, diskRun{id: "wf_young", status: "completed", parent: "sess_host", ended: daysAgo(8)})
			store := d.answering(map[string]error{"wf_old": tc.err, "wf_young": tc.err})
			logs := capture.Default(t)
			before := testsupport.MetricValue(t, removalFailures)

			first := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)
			second := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

			if got := store.called(); len(got) != 2 || got[0] != "wf_old" || got[1] != "wf_old" {
				t.Errorf("RemoveFinishedRun calls = %v, want wf_old once per pass", got)
			}
			if first.Errors != 0 || second.Errors != 0 {
				t.Errorf("Errors = %d, %d, want 0, 0", first.Errors, second.Errors)
			}
			if got := testsupport.MetricValue(t, removalFailures) - before; got != 0 {
				t.Errorf("%s moved by %v, want 0", removalFailures, got)
			}
			if n := logs.CountExact("run retention: removals cannot run on this host; removing nothing"); n != tc.warns {
				t.Errorf("host refusal WARN logged %d times over two passes, want %d", n, tc.warns)
			}
			if tc.wake > 0 {
				if first.NextDeadline.IsZero() || first.NextDeadline.After(time.Now().Add(tc.wake)) {
					t.Errorf("NextDeadline = %v, want within %v", first.NextDeadline, tc.wake)
				}
			}
		})
	}
}
