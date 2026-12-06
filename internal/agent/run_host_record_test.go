package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/runlease"
)

// A host record written after the run's removal was decided, for a run gone from disk, or while a delete holds the
// run, creates no run log directory, so a late launch answer cannot leave a log no run backs. A run still on disk is
// recorded.
func TestRecordHost_ALateCallCreatesNoLog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T, d *diskRig) (done func())
		record bool
	}{
		{name: "a run on disk", record: true, setup: func(*testing.T, *diskRig) func() { return func() {} }},
		{name: "a run gone from disk", setup: func(t *testing.T, d *diskRig) func() {
			if err := os.RemoveAll(d.runDir("wf_1")); err != nil {
				t.Fatal(err)
			}
			return func() {}
		}},
		{name: "a removed run", setup: func(t *testing.T, d *diskRig) func() {
			if _, err := d.h.sessionReaper.RemoveFinishedRun("wf_1", kirosession.AnyEnd, kirosession.RemoveOptions{}); err != nil {
				t.Fatalf("Setup: RemoveFinishedRun = %v", err)
			}
			return func() {}
		}},
		{name: "a delete holding the run", setup: func(t *testing.T, d *diskRig) func() {
			del, err := d.h.runs.life.beginDelete(t.Context(), "wf_1")
			if err != nil {
				t.Fatalf("Setup: beginDelete = %v", err)
			}
			return del.settle
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t, WithConfigDir(t.TempDir()))
			d.write(t, diskRun{id: "wf_1", status: "completed", parent: testLaunchSession, ended: daysAgo(8)})
			done := tc.setup(t, d)
			defer done()

			d.h.runs.recordHost(t.Context(), "wf_1", testLaunchSession, &runlease.HostSecurity{Presets: []string{}})

			_, err := os.Stat(filepath.Join(d.h.runs.log.root, "wf_1"))
			if got := err == nil; got != tc.record {
				t.Errorf("run log dir exists = %v (stat %v), want %v", got, err, tc.record)
			}
		})
	}
}
