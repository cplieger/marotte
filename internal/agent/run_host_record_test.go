package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/translate"
)

// plantHostRecord writes the record of workflowID's parentless launch beside its log: session as its host, the security
// it opened with, and origin, "" for a launch from before origins were recorded.
func plantHostRecord(t *testing.T, h *Runtime, workflowID, session string, presets []string, origin runlease.Origin) {
	t.Helper()
	dir := filepath.Join(h.runs.log.root, workflowID)
	mkdirAll(t, dir)
	security, err := json.Marshal(&runlease.HostSecurity{Presets: presets})
	if err != nil {
		t.Fatalf("Setup: %s", err)
	}
	writeTestFile(t, filepath.Join(dir, hostFileName), session)
	writeTestFile(t, filepath.Join(dir, hostSecurityFileName), string(security))
	if origin != "" {
		writeTestFile(t, filepath.Join(dir, hostOriginFileName), string(origin))
	}
}

// seedParentless leaves wf_1 of recipe publish running as a launch with no chat left it: its host session resident on
// run:wf_1, recorded on disk with the saved profile's presets and origin, and leased under its deadline. It answers the
// host session.
func seedParentless(t *testing.T, h *Runtime, br *fakeBridge, origin runlease.Origin) string {
	t.Helper()
	const id = "wf_1"
	host := hostSecurityOf(h.runs.doorSettings(t.Context()).RunPresets)
	if h.runs.log != nil {
		plantHostRecord(t, h, id, testLaunchSession, host.Presets, origin)
	}
	h.insertBridgeNow(marotte.RunHostChatID(id), testBridge(br, bridgeReady))
	leaseOrigin := origin
	if origin == "" {
		leaseOrigin = runlease.OriginManual
	}
	h.runs.grantLease(t.Context(), id, "publish", launchOrigin{origin: leaseOrigin}, host)
	h.runs.recordParentSession(t.Context(), id, testLaunchSession)
	h.runs.router.registerOwner(id, testLaunchSession)
	h.runs.armDeadline(t.Context(), id)
	return testLaunchSession
}

// lateWriteCase is a run's state when a late write arrives; record is whether the write may create its log.
type lateWriteCase struct {
	setup  func(t *testing.T, d *diskRig) (done func())
	name   string
	record bool
}

func lateWriteCases() []lateWriteCase {
	return []lateWriteCase{
		{name: "a run on disk", record: true, setup: func(*testing.T, *diskRig) func() { return func() {} }},
		{name: "a run gone from disk", setup: func(t *testing.T, d *diskRig) func() {
			if err := os.RemoveAll(d.runDir("wf_1")); err != nil {
				t.Fatal(err)
			}
			return func() {}
		}},
		{name: "a removed run", setup: func(t *testing.T, d *diskRig) func() {
			if _, err := d.h.sessionReaper.RemoveFinishedRun("wf_1", kirosession.AnyEnd, kirosession.RemoveOptions{ScanComplete: true}); err != nil {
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
	}
}

// runLateWrite runs write against each late-write case and checks whether the run's log directory was created.
func runLateWrite(t *testing.T, write func(t *testing.T, d *diskRig)) {
	t.Helper()
	for _, tc := range lateWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t, WithConfigDir(t.TempDir()))
			d.write(t, diskRun{id: "wf_1", status: "completed", parent: testLaunchSession, ended: daysAgo(8)})
			done := tc.setup(t, d)
			defer done()

			write(t, d)

			_, err := os.Stat(filepath.Join(d.h.runs.log.root, "wf_1"))
			if got := err == nil; got != tc.record {
				t.Errorf("run log dir exists = %v (stat %v), want %v", got, err, tc.record)
			}
		})
	}
}

// A step frame arriving after the run's removal was decided, for a run gone from disk, or while a delete holds the run,
// creates no run log directory, so no log outlives its run. A run still on disk is recorded.
func TestRunNodeStart_ALateFrameCreatesNoLog(t *testing.T) {
	t.Parallel()
	runLateWrite(t, func(t *testing.T, d *diskRig) {
		d.h.runs.RunNodeStart(t.Context(), &translate.RunStep{RunID: "wf_1", NodePath: "wf_1/review", SessionID: "sess_s"}, "c1")
	})
}
