package agent

import (
	"fmt"
	"io/fs"
	"sync"
	"syscall"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/testsupport"
)

// answerStore is the rig's run store with Remove answering answers[id] for a listed id, recording every call.
type answerStore struct {
	*kirosession.Reaper
	answers map[string]error
	calls   []string
	mu      sync.Mutex
}

func (s *answerStore) Remove(id string, o kirosession.RemoveOptions) (kirosession.Removed, error) {
	s.mu.Lock()
	s.calls = append(s.calls, id)
	s.mu.Unlock()
	if err, ok := s.answers[id]; ok {
		return kirosession.Removed{}, err
	}
	return s.Reaper.Remove(id, o)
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
		"wf_1": &fs.PathError{Op: "rename", Path: d.runDir("wf_1"), Err: syscall.EIO},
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

// A run the store keeps is kept with no failure counted and its reason logged; one kiro-cli still holds is tried again.
// Serial: slog capture and the process-wide counter.
func TestPurgeFinishedRuns_AKeptOrBusyRunIsNoFailure(t *testing.T) {
	d := newDiskRig(t)
	for _, id := range []string{"wf_kept", "wf_busy"} {
		d.write(t, diskRun{id: id, status: "completed", parent: "sess_host", ended: daysAgo(8)})
	}
	store := d.answering(map[string]error{
		"wf_kept": fmt.Errorf("%w: another workspace's copy", kirosession.ErrRunKept), "wf_busy": kirosession.ErrRunBusy,
	})
	logs := capture.Default(t)
	before := testsupport.MetricValue(t, removalFailures)

	first := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)
	second := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	for i, res := range []RunPurgeResult{first, second} {
		if res.Errors != 0 || res.Kept != 2 || res.Purged != 0 || res.NextDeadline.IsZero() {
			t.Errorf("pass %d = %+v, want 2 kept, no error, and the busy run tried again", i+1, res)
		}
	}
	if got := testsupport.MetricValue(t, removalFailures) - before; got != 0 {
		t.Errorf("%s moved by %v, want 0", removalFailures, got)
	}
	if !logs.HasAttr("run retention: keeping a run", "workflow_id", "wf_kept") {
		t.Error("no line says that wf_kept is kept")
	}
	if got := len(store.called()); got != 4 {
		t.Errorf("Remove called %d times, want 4 (two runs, two passes)", got)
	}
}
