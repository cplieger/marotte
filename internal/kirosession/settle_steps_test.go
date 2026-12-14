//go:build linux

package kirosession

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/runlease"
)

var leaseStart = time.Date(2026, 8, 1, 3, 0, 0, 0, time.UTC)

// crashedDelete is a person's delete that stopped after its run dir moved and before any step, sidecar, log or
// lease: the begin row names step sess_1, the run log's identity and the lease's start.
type crashedDelete struct {
	env                    *settleEnv
	store                  *runlease.Store
	entry                  string
	step, sidecar, logPath string
	trash                  string
}

// edit, when given, changes the begin row before it is written.
func newCrashedDelete(t *testing.T, leaseAt time.Time, edit ...func(c *crashedDelete, begin *journalRow)) *crashedDelete {
	t.Helper()
	env := newSettleEnv(t)
	store, err := runlease.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(t.Context(), &runlease.Lease{StartedAt: leaseAt, WorkflowID: testWF, Origin: runlease.OriginManual}); err != nil {
		t.Fatal(err)
	}
	env.lease = func(id string, at time.Time) error { return store.ReleaseIf(t.Context(), id, at) }
	env.attach()
	c := &crashedDelete{
		env: env, store: store, entry: testEntry(t, testWF),
		step:    filepath.Join(env.sessionsPath, "b1", "sess_1"),
		sidecar: filepath.Join(env.sessionsPath, kirocli.CLIDirName, "sess_1.history"),
		logPath: filepath.Join(env.cfg, runsDirName, testWF),
	}
	loc := env.makeRun(t, "b1")
	env.makeStep(t, "b1", "sess_1")
	mustWrite(t, c.sidecar, "h")
	mustWrite(t, c.logPath, "log\n")
	begin := beginRun(c.entry, "b1")
	begin.Locations[0] = loc
	begin.Log = logStamp(t, c.logPath)
	started := leaseStart
	begin.LeaseStartedAt = &started
	for _, f := range edit {
		f(c, &begin)
	}
	mustAppend(t, env.j, begin, env.intent(t, c.entry, 1, objRun, baseHome, "sessions/b1/workflows", testWF),
		journalRow{E: c.entry, Op: opMoved, N: 1})
	c.trash = env.trashPath(baseHome, c.entry, 1)
	if err := os.Rename(filepath.Join(env.sessionsPath, "b1", kirocli.WorkflowsDirName, testWF), c.trash); err != nil {
		t.Fatal(err)
	}
	return c
}

// logStamp is path's identity as a removal records a run log.
func logStamp(t *testing.T, path string) *logIdentity {
	t.Helper()
	d, err := openRoot(filepath.Dir(path), kindOther)
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	st, err := stampAt(d, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	return st.logIdentity()
}

func (c *crashedDelete) closed(t *testing.T) string {
	t.Helper()
	en, ok := c.env.j.Entry(c.entry)
	if !ok {
		t.Fatalf("no entry %s", c.entry)
	}
	return en.Closed
}

func TestSettle_KeepForeverFinishesTheRemoval(t *testing.T) {
	// Settle reads no retention setting: Keep forever, the switch off or an unreadable config.json change nothing here.
	t.Run("the steps, sidecars, log and lease all go after a restart", func(t *testing.T) {
		c := newCrashedDelete(t, leaseStart)
		c.env.restart(t)
		rep := c.env.settle(t)
		for _, p := range []string{c.step, c.sidecar, c.logPath, c.trash} {
			if present(p) {
				t.Errorf("%s survived the recovery", p)
			}
		}
		if _, held := c.store.Get(testWF); held {
			t.Error("the removed run's lease is still held")
		}
		if got := c.closed(t); got != opDone || rep.Failures != 0 {
			t.Errorf("closed %q, failures %d: want done with none", got, rep.Failures)
		}
		trash, err := os.ReadDir(c.env.trashOfCfg)
		if err != nil || len(trash) != 0 {
			t.Errorf("config trash holds %v (%v), want nothing", trash, err)
		}
	})
	t.Run("a newer start of the run keeps its lease", func(t *testing.T) {
		c := newCrashedDelete(t, leaseStart.Add(time.Hour))
		c.env.restart(t)
		c.env.settle(t)
		if _, held := c.store.Get(testWF); !held {
			t.Error("a newer lease of the id was released")
		}
		if got := c.closed(t); got != opDone {
			t.Errorf("closed %q, want done", got)
		}
	})
	t.Run("an owed step goes once the run is decided and every chat's holds read", func(t *testing.T) {
		c := newCrashedDelete(t, leaseStart)
		c.env.makeStep(t, "b1", "sess_2")
		c.env.makeStep(t, "b1", "sess_3")
		mustAppend(t, c.env.j, journalRow{E: c.entry, Op: opOwed, IDs: []string{"sess_2", "sess_3"}})
		c.env.restart(t)
		c.env.settle(t)
		owed2, owed3 := filepath.Join(c.env.sessionsPath, "b1", "sess_2"), filepath.Join(c.env.sessionsPath, "b1", "sess_3")
		if !present(owed2) || !present(owed3) || c.closed(t) != "" {
			t.Fatalf("sess_2 %v, sess_3 %v, closed %q with no holds wired: want both kept and the entry open",
				present(owed2), present(owed3), c.closed(t))
		}
		c.env.r.holds = func() ([]string, error) { return []string{"sess_3"}, nil }
		c.env.settle(t)
		if present(owed2) || !present(owed3) {
			t.Errorf("sess_2 %v, sess_3 %v: want the unheld owed step gone and the held one kept", present(owed2), present(owed3))
		}
		if got := c.closed(t); got != opDone {
			t.Errorf("closed %q, want done", got)
		}
	})
	t.Run("a step whose references cannot be read stays owed", func(t *testing.T) {
		c := newCrashedDelete(t, leaseStart)
		c.env.restart(t)
		c.env.r.refs = func(string) (bool, error) { return false, os.ErrDeadlineExceeded }
		c.env.settle(t)
		if !present(c.step) || !present(c.sidecar) || !present(c.logPath) || c.closed(t) != "" {
			t.Errorf("step %v, sidecar %v, log %v, closed %q: want all kept and the entry open",
				present(c.step), present(c.sidecar), present(c.logPath), c.closed(t))
		}
		c.env.r.refs = func(string) (bool, error) { return false, nil }
		c.env.settle(t)
		if present(c.step) || c.closed(t) != opDone {
			t.Errorf("step %v, closed %q after the references read: want gone and done", present(c.step), c.closed(t))
		}
	})
}

func TestSettle_ACopyKeepsTheStepsItNames(t *testing.T) {
	t.Run("a copy naming none of the steps keeps the lease of a run with no log", func(t *testing.T) {
		c := newCrashedDelete(t, leaseStart, func(_ *crashedDelete, b *journalRow) { b.Log = nil })
		if err := os.Remove(c.logPath); err != nil {
			t.Fatal(err)
		}
		copyDir := filepath.Join(c.env.sessionsPath, "b2", kirocli.WorkflowsDirName, testWF)
		mustWrite(t, filepath.Join(copyDir, kirocli.RunStateName), `{"status":"paused","root":{"children":[]}}`)
		c.env.settle(t)
		if present(c.step) {
			t.Error("a step no copy names was kept")
		}
		if _, held := c.store.Get(testWF); !held || c.closed(t) != "" {
			t.Errorf("lease held %v, closed %q: a present copy keeps the lease and the entry open", held, c.closed(t))
		}
	})
	t.Run("a copy naming none of the steps keeps the log", func(t *testing.T) {
		c := newCrashedDelete(t, leaseStart)
		copyDir := filepath.Join(c.env.sessionsPath, "b2", kirocli.WorkflowsDirName, testWF)
		mustWrite(t, filepath.Join(copyDir, kirocli.RunStateName), `{"status":"paused","root":{"children":[]}}`)
		c.env.settle(t)
		if present(c.step) || !present(c.logPath) || c.closed(t) != "" {
			t.Errorf("step %v, log %v, closed %q: want the step gone, the log kept, the entry open", present(c.step), present(c.logPath), c.closed(t))
		}
	})

	for _, tc := range []struct {
		name, bucket, state string
	}{
		{name: "a paused copy restored into its bucket", bucket: "b1", state: `{"status":"paused","root":{"children":[{"sessionId":"sess_1"}]}}`},
		{name: "a paused copy restored into another bucket", bucket: "b2", state: `{"status":"paused","root":{"children":[{"sessionId":"sess_1"}]}}`},
		{name: "a write-back copy a client retried", bucket: "b1", state: `{"status":"running","root":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCrashedDelete(t, leaseStart)
			copyDir := filepath.Join(c.env.sessionsPath, tc.bucket, kirocli.WorkflowsDirName, testWF)
			mustWrite(t, filepath.Join(copyDir, kirocli.RunStateName), tc.state)
			transcript := filepath.Join(c.step, "messages.jsonl")
			before, err := os.ReadFile(transcript)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				c.env.restart(t)
				c.env.settle(t)
			}
			after, err := os.ReadFile(transcript)
			if err != nil || string(after) != string(before) {
				t.Fatalf("transcript %q (%v), want %q", after, err, before)
			}
			if !present(c.sidecar) || !present(c.logPath) || !present(c.trash) {
				t.Errorf("sidecar %v, log %v, moved run %v: a copy keeps them", present(c.sidecar), present(c.logPath), present(c.trash))
			}
			if _, held := c.store.Get(testWF); !held {
				t.Error("the copy's lease was released")
			}
			if got := c.closed(t); got != "" {
				t.Errorf("closed %q while a copy exists", got)
			}
			if err := os.RemoveAll(copyDir); err != nil {
				t.Fatal(err)
			}
			c.env.settle(t)
			if present(c.step) || present(c.sidecar) || present(c.logPath) || c.closed(t) != opDone {
				t.Errorf("step %v, sidecar %v, log %v, closed %q once the copy went: want all gone and done",
					present(c.step), present(c.sidecar), present(c.logPath), c.closed(t))
			}
		})
	}
}

// movedStep is a run entry stopped after its step folder moved and before any sidecar: the step's intent names
// sess_1.history as it was then.
func movedStep(t *testing.T) (env *settleEnv, entry, sidecar string) {
	t.Helper()
	env = newSettleEnv(t)
	entry = testEntry(t, testWF)
	env.makeStep(t, "b1", "sess_1")
	sidecar = filepath.Join(env.sessionsPath, kirocli.CLIDirName, "sess_1.history")
	mustWrite(t, sidecar, "h")
	st, err := stampAt(openTestRoot(t, filepath.Dir(sidecar), kindOther), filepath.Base(sidecar))
	if err != nil {
		t.Fatal(err)
	}
	step := env.intent(t, entry, 2, objStep, baseHome, "sessions/b1", "sess_1")
	step.Sidecars = []sidecarRecord{{Name: "sess_1.history", Dev: st.Dev, Ino: st.Ino, Size: st.Size, MtimeNs: st.MtimeNs, BtimeNs: st.BtimeNs}}
	rows := append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...)
	mustAppend(t, env.j, append(rows, step, journalRow{E: entry, Op: opMoved, N: 2})...)
	if err := os.Rename(filepath.Join(env.sessionsPath, "b1", "sess_1"), env.trashPath(baseHome, entry, 2)); err != nil {
		t.Fatal(err)
	}
	return env, entry, sidecar
}

func TestSettle_ReplaysOnlyRecordedIdentities(t *testing.T) {
	t.Run("a later suffix stays", func(t *testing.T) {
		env, entry, sidecar := movedStep(t)
		later := filepath.Join(env.sessionsPath, kirocli.CLIDirName, "sess_1.later")
		mustWrite(t, later, "l")
		env.restart(t)
		env.settle(t)
		if present(sidecar) || !present(later) || present(env.trashPath(baseHome, entry, 2)) {
			t.Errorf("recorded %v, later %v, step %v: want only the recorded sidecar and the step gone",
				present(sidecar), present(later), present(env.trashPath(baseHome, entry, 2)))
		}
	})
	t.Run("a replaced sidecar stays", func(t *testing.T) {
		env, _, sidecar := movedStep(t)
		if err := os.Remove(sidecar); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, sidecar, "a session adopted this name")
		env.restart(t)
		env.settle(t)
		if b, err := os.ReadFile(sidecar); err != nil || string(b) != "a session adopted this name" {
			t.Errorf("the replacement is %q (%v), want it untouched", b, err)
		}
	})
	t.Run("a sidecar rewritten in place stays", func(t *testing.T) {
		env, _, sidecar := movedStep(t)
		if err := os.WriteFile(sidecar, []byte("a session wrote more"), 0o600); err != nil {
			t.Fatal(err)
		}
		env.restart(t)
		env.settle(t)
		if b, err := os.ReadFile(sidecar); err != nil || string(b) != "a session wrote more" {
			t.Errorf("the rewritten sidecar is %q (%v), want it untouched", b, err)
		}
	})
	t.Run("a sidecar whose session has a folder in another bucket stays", func(t *testing.T) {
		env, entry, sidecar := movedStep(t)
		mustWrite(t, filepath.Join(env.sessionsPath, "b2", "sess_1", kirocli.SessionRecordName), withID(stepRecordIn(env.ws, "wf_other"), "sess_1"))
		env.restart(t)
		env.settle(t)
		if !present(sidecar) || !present(filepath.Join(env.sessionsPath, "b2", "sess_1")) {
			t.Errorf("sidecar %v, other folder %v: want both kept", present(sidecar), present(filepath.Join(env.sessionsPath, "b2", "sess_1")))
		}
		if en, _ := env.j.Entry(entry); en.Closed != opDone {
			t.Errorf("closed %q, want done", en.Closed)
		}
	})
	t.Run("a log restored before the log intent stays", func(t *testing.T) {
		c := newCrashedDelete(t, leaseStart)
		if err := os.Remove(c.logPath); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, c.logPath, "restored\n")
		c.env.restart(t)
		c.env.settle(t)
		if b, err := os.ReadFile(c.logPath); err != nil || string(b) != "restored\n" {
			t.Errorf("the restored log is %q (%v), want it untouched", b, err)
		}
		if got := c.closed(t); got != opDone {
			t.Errorf("closed %q, want done", got)
		}
	})
	// ext4 gives a freed inode number to the next file created, so a log restored after the decision can carry the
	// recorded log's device and inode.
	t.Run("a log restored on the recorded log's inode stays", func(t *testing.T) {
		c := newCrashedDelete(t, leaseStart, func(c *crashedDelete, begin *journalRow) {
			if err := os.Remove(c.logPath); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, c.logPath, "restored\n")
			reused := fid(t, c.logPath)
			begin.Log.Dev, begin.Log.Ino = reused.Dev, reused.Ino
		})
		c.env.restart(t)
		c.env.settle(t)
		if b, err := os.ReadFile(c.logPath); err != nil || string(b) != "restored\n" {
			t.Errorf("the restored log is %q (%v), want it untouched", b, err)
		}
		if got := c.closed(t); got != opDone {
			t.Errorf("closed %q, want done", got)
		}
	})
	t.Run("a log that appeared after the decision stays", func(t *testing.T) {
		env := newSettleEnv(t)
		entry := testEntry(t, testWF)
		logPath := filepath.Join(env.cfg, runsDirName, testWF)
		begin := beginRun(entry, "b1")
		begin.Steps = nil
		mustAppend(t, env.j, append([]journalRow{begin}, freedRun(entry)...)...)
		mustWrite(t, logPath, "later\n")
		env.restart(t)
		env.settle(t)
		if !present(logPath) {
			t.Error("a log no begin row identified was removed")
		}
		if en, _ := env.j.Entry(entry); en.Closed != opDone {
			t.Errorf("closed %q, want done", en.Closed)
		}
	})
}
