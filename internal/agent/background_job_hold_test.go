package agent

import (
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// sendJob is kiro-cli telling of the background job "job-1" of o's session.
func sendJob(t *testing.T, o *ownerHub, state marotte.BackgroundJobState) {
	t.Helper()
	params, err := json.Marshal(map[string]any{
		"sessionId": o.sid, "id": "job-1", "kind": "shell", "description": "npm run build", "status": state,
	})
	if err != nil {
		t.Fatal(err)
	}
	send(t, o.h, &marotte.RPCResponse{Method: methodKiroJobUpdate, Params: params})
}

// The agent says "I tell you when it is done": the session of a chat without a tab stays for the job, then for the wake
// kiro-cli sends at its end, and goes when none came.
func TestBackgroundJob_KeepsTheSessionUntilItsEndWasTold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOwnerHub(t, false)
		sendJob(t, o, marotte.BackgroundJobRunning)
		o.h.coord.releaseIfUnheld("c1")
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if !o.keptOpen() {
			t.Fatal("the session closed under its background job")
		}

		sendJob(t, o, marotte.BackgroundJobCompleted)
		time.Sleep(wakeHoldBound - time.Second)
		synctest.Wait()
		if !o.keptOpen() {
			t.Fatal("the session closed before kiro-cli could tell of the job's end")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if !o.closed() {
			t.Error("the session stays though its last job ended and no wake came")
		}
	})
}

// The restart of the engine that waited for the job is asked for again once no wake came, and by nobody but the clock.
func TestBackgroundJob_ItsEndLetsAWaitingRestartGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOwnerHub(t, true)
		var asked atomic.Int32
		o.h.coord.onJobsOver = func() { asked.Add(1) }
		sendJob(t, o, marotte.BackgroundJobRunning)
		sendJob(t, o, marotte.BackgroundJobCompleted)
		time.Sleep(wakeHoldBound - time.Second)
		synctest.Wait()
		if n := asked.Load(); n != 0 {
			t.Fatalf("asked %d times before the wake's time was over", n)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if n := asked.Load(); n != 1 {
			t.Errorf("asked %d times after it, want once", n)
		}
	})
}

// An engine that dies tells of no job's end: the jobs of a session that ended are gone, also when the chat's next
// session has the same id, and a restart that waited for them is asked for.
func TestBackgroundJob_EndsWithASessionThatDied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOwnerHub(t, true)
		var asked atomic.Int32
		o.h.coord.onJobsOver = func() { asked.Add(1) }
		sendJob(t, o, marotte.BackgroundJobRunning)

		o.br.end()
		synctest.Wait()

		if b := o.h.engineBusy(); len(b.jobs) != 0 || !b.quiet() || o.h.translator.RunsJob("c1", string(o.sid)) {
			t.Errorf("busy after the session died = quiet %v, jobs %+v; want nothing running", b.quiet(), b.jobs)
		}
		if n := asked.Load(); n != 1 {
			t.Errorf("a waiting restart was asked for %d times, want once", n)
		}
	})
}

// A setting read at a session's start waits for the job; a security profile does not, since the person was asked.
func TestBackgroundJob_AProfileChangeCutsItAndASettingWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOwnerHub(t, true)
		sendJob(t, o, marotte.BackgroundJobRunning)
		o.h.markSessionsForReload("test")
		o.openReturnsCurrent(t, openAsync(t, o.h), "a background job runs")

		if _, changed, err := o.h.MoveChatProfile(t.Context(), "c1", "read-only"); err != nil || !changed {
			t.Fatalf("MoveChatProfile = changed %v, %v", changed, err)
		}
		synctest.Wait()
		if !sessionClosed(o.br) || o.h.bridge.mgr.get("c1") == o.sb {
			t.Error("the chat still runs on the session of its old profile")
		}
	})
}

// The engine restarts by itself only once no background job runs and the wake for the last one's end is over.
func TestBackgroundJob_HoldsAnEngineRestartBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOwnerHub(t, true)
		quiet := func() bool { b := o.h.engineBusy(); return b.quiet() }
		if !quiet() {
			t.Fatal("Setup: the engine is busy with nothing running")
		}
		sendJob(t, o, marotte.BackgroundJobRunning)
		b := o.h.engineBusy()
		if want := []marotte.EngineBusyJob{{ChatName: "A", Description: "npm run build"}}; b.quiet() || !slices.Equal(b.jobs, want) {
			t.Errorf("busy with a job = quiet %v, jobs %+v; want %+v", b.quiet(), b.jobs, want)
		}
		sendJob(t, o, marotte.BackgroundJobCompleted)
		if quiet() {
			t.Error("the engine is quiet while kiro-cli owes the chat the wake for its job's end")
		}
		time.Sleep(wakeHoldBound + time.Second)
		synctest.Wait()
		if !quiet() {
			t.Error("the engine stays busy after the wake's time is over")
		}
	})
}

func TestCloseImpact_NamesABackgroundJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOwnerHub(t, true)
		sendJob(t, o, marotte.BackgroundJobRunning)
		if w := o.h.CloseImpact(t.Context(), []marotte.ChatID{"c1"})["c1"]; !slices.Equal(w.Jobs, []string{"job-1"}) {
			t.Errorf("Jobs = %v, want the running one", w.Jobs)
		}
	})
}
