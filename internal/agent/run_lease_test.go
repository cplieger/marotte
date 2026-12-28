package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// launchableRecipe is the reply set a launch needs: one recipe, an empty run list, ids for new and invoke.
func launchableRecipe(br *fakeBridge, workflowID string) {
	br.mu.Lock()
	defer br.mu.Unlock()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowListRecipes: json.RawMessage(
			`{"recipes":[{"name":"publish","source":"bundled://publish"}]}`,
		),
		methodKiroWorkflowList:   json.RawMessage(`{"runs":[]}`),
		methodKiroWorkflowNew:    json.RawMessage(`{"workflowId":"` + workflowID + `"}`),
		methodKiroWorkflowInvoke: json.RawMessage(`{}`),
	}
}

// TestLaunchRun_GrantsTheRunsEnvelope pins what a launch records of its run: recipe, origin and start.
func TestLaunchRun_GrantsTheRunsEnvelope(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	launchableRecipe(br, "wf_attached")
	seedAttachChat(t, cs)

	before := time.Now()
	if _, _, _, err := h.runs.launch(t.Context(), "bundled://publish", nil, marotte.RunDefaults{}, attachChat, nil); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	l, ok := h.runs.lease("wf_attached")
	if !ok {
		t.Fatal("the attached launch granted no lease, so nothing bounds or explains the run")
	}
	if l.Origin != runlease.OriginAttached {
		t.Errorf("origin = %q, want attached", l.Origin)
	}
	if l.Recipe != "publish" {
		t.Errorf("recipe = %q, want publish (the single-run rule's key)", l.Recipe)
	}
	if l.StartedAt.Before(before) {
		t.Errorf("StartedAt = %v, want the launch's own, at or after %v", l.StartedAt, before)
	}
	if budget := l.Deadline.Sub(before); budget < runIdleWindow || budget > runIdleWindow+time.Minute {
		t.Errorf("the launch got %v of budget, want one idle window %v", budget, runIdleWindow)
	}
}

// TestLaunchRun_ReleasesTheLeaseWhenInvokeFails pins that a leftover lease makes the recipe look busy and arms an idle run.
func TestLaunchRun_ReleasesTheLeaseWhenInvokeFails(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	launchableRecipe(br, "wf_1")
	seedAttachChat(t, cs)
	delete(br.callResults, methodKiroWorkflowInvoke)
	br.callErrs = map[string]error{methodKiroWorkflowInvoke: errHoldFault}

	id, _, _, err := h.runs.launch(t.Context(), "bundled://publish", nil, marotte.RunDefaults{}, attachChat, nil)
	if id != "wf_1" || !errors.Is(err, errHoldFault) {
		t.Fatalf("launch = %q, %v; want wf_1 with the invoke failure", id, err)
	}
	if _, ok := h.runs.lease("wf_1"); ok {
		t.Error("the lease of a run that never started survived its failed launch")
	}
}

// A launch whose caller stops waiting once workflow/new has answered still starts the run and names it: a run left
// uninvoked would hold its recipe.
func TestLaunch_ACallerCancelOnceTheRunExistsStillLaunchesIt(t *testing.T) {
	t.Parallel()
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	br.mu.Lock()
	br.refuseCancelled = true
	br.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method == methodKiroWorkflowNew {
			cancel()
		}
		return nil, nil, false
	}
	br.mu.Unlock()

	id, _, _, err := h.runs.launch(ctx, "bundled://publish", nil, marotte.RunDefaults{}, attachChat, nil)
	if id != "wf_1" || err != nil {
		t.Errorf("launch = %q, %v; want wf_1 started", id, err)
	}
	if !slices.Contains(br.wireLog(), methodKiroWorkflowInvoke) {
		t.Error("the created run was never invoked")
	}
	if _, held := h.runs.lease("wf_1"); !held {
		t.Error("the created run's lease was released")
	}
}

// Dropping the caller's cancel keeps the launch's deadline: an invoke the engine never answers ends at it. KAS may
// have started the run, so it keeps its lease and bound.
func TestLaunch_ACallerCancelOnceTheRunExistsKeepsTheLaunchDeadline(t *testing.T) {
	saved := launchTimeout
	launchTimeout = 300 * time.Millisecond
	t.Cleanup(func() { launchTimeout = saved })
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	unanswered := make(chan struct{})
	t.Cleanup(func() { close(unanswered) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	br.mu.Lock()
	br.refuseCancelled = true
	br.blockOn = map[string]chan struct{}{methodKiroWorkflowInvoke: unanswered}
	br.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method == methodKiroWorkflowNew {
			cancel()
		}
		return nil, nil, false
	}
	br.mu.Unlock()
	type answer struct {
		err error
		id  string
	}
	done := make(chan answer, 1)
	go func() {
		id, _, _, lErr := h.runs.launch(ctx, "bundled://publish", nil, marotte.RunDefaults{}, attachChat, nil)
		done <- answer{id: id, err: lErr}
	}()

	var got answer
	select {
	case got = <-done:
	case <-time.After(10 * launchTimeout):
		t.Fatal("the launch outlived its launch deadline")
	}
	if got.id != "wf_1" || !errors.Is(got.err, errLaunchUnconfirmed) {
		t.Errorf("launch = %q, %v; want wf_1 with its start unconfirmed", got.id, got.err)
	}
	if _, held := h.runs.lease("wf_1"); !held {
		t.Error("the lease was released, so a run KAS may have started runs with no envelope")
	}
	if !h.runs.bounded("wf_1") {
		t.Error("the run's deadline was not armed, so nothing bounds a run KAS may have started")
	}
}

// TestObserveRunComplete_ReleasesTheLeaseOfATerminalRun pins that the one site every origin reaches, including an
// agent run with no bridge of its own.
func TestObserveRunComplete_ReleasesTheLeaseOfATerminalRun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status    string
		stillHeld bool
	}{
		"completed": {"completed", false},
		"failed":    {"failed", false},
		"aborted":   {"aborted", false},
		// A policy pause is still resumable, so its envelope survives.
		"a policy pause": {"paused", true},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, _ := newTestHub()
			const id = "wf_1"
			h.runs.grantLease(t.Context(), id, "publish", manualLaunch(), hostSec())

			h.runs.observeComplete(t.Context(), "", runNotif(methodWFRunComplete, map[string]any{
				"workflowId": id, "status": tc.status,
			}))

			_, held := h.runs.lease(id)
			if held != tc.stillHeld {
				t.Errorf("lease held = %v after status %q, want %v", held, tc.status, tc.stillHeld)
			}
		})
	}
}

// heldRun hosts a run under run:<id> with a disk-backed lease, so a cancel lands on br and CancelRun waits on the lease.
func heldRun(t *testing.T, id, recipe string) (*Runtime, *fakeBridge) {
	t.Helper()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowCancel: json.RawMessage(`{}`)}
	h.insertBridgeNow(marotte.RunHostChatID(id), testBridge(br, bridgeReady))
	st, err := runlease.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	h.runs.leases = st
	h.runs.grantLease(t.Context(), id, recipe, manualLaunch(), hostSec())
	return h, br
}

func rewindCancelWaitOf(t *testing.T, d time.Duration) {
	t.Helper()
	prev := rewindCancelWait
	rewindCancelWait = d
	t.Cleanup(func() { rewindCancelWait = prev })
}

// A lease release during CancelRun's polling answers nil, with one cancel issued.
func TestCancelRun_ReturnsOnceTheLeaseIsReleasedInsideTheWait(t *testing.T) {
	rewindCancelWaitOf(t, 5*time.Second)
	h, br := heldRun(t, "wf_1", "code-review")
	var err error
	ended := make(chan struct{})
	go func() {
		err = h.runs.CancelRun(t.Context(), "wf_1")
		close(ended)
	}()
	if _, ok := br.awaitRecordedOr(ended, func(r callRecord) bool { return r.has(methodKiroWorkflowCancel) }); !ok {
		t.Fatal("CancelRun never issued its cancel")
	}
	// The node boundary, a few polls after the cancel.
	time.Sleep(6 * rewindCancelPoll)
	select {
	case <-ended:
		t.Fatalf("CancelRun(wf_1) = %v before the lease was released, want it waiting on the lease", err)
	default:
	}
	h.runs.releaseLease(t.Context(), "wf_1")

	select {
	case <-ended:
	case <-testsupport.WaitLimit():
		t.Fatal("CancelRun never returned after the lease was released")
	}
	if err != nil {
		t.Fatalf("CancelRun(wf_1) = %v, want nil once the lease is released", err)
	}
	if n := br.callCount(methodKiroWorkflowCancel); n != 1 {
		t.Errorf("cancels issued = %d, want 1: the wait re-reads the lease, never re-cancels", n)
	}
}

func TestCancelRun_AHeldLeasePastTheWaitIsStillLive(t *testing.T) {
	rewindCancelWaitOf(t, 100*time.Millisecond)
	h, br := heldRun(t, "wf_1", "code-review")

	err := h.runs.CancelRun(t.Context(), "wf_1")
	if !errors.Is(err, command.ErrRunStillLive) {
		t.Fatalf("CancelRun(wf_1) = %v, want command.ErrRunStillLive with the lease still held", err)
	}
	if _, held := h.runs.lease("wf_1"); !held {
		t.Errorf("the lease was released, so the wait had nothing to run out on")
	}
	if n := br.callCount(methodKiroWorkflowCancel); n != 1 {
		t.Errorf("cancels issued = %d, want 1: the wait re-reads the lease, never re-cancels", n)
	}
}

func TestCancelRun_ACancelledContextEndsTheWait(t *testing.T) {
	rewindCancelWaitOf(t, 5*time.Second)
	h, _ := heldRun(t, "wf_1", "code-review")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := h.runs.CancelRun(ctx, "wf_1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("CancelRun(dead ctx) = %v, want context.Canceled", err)
	}
}

// LiveRuns answers leased runs; released or unknown ids are not live.
func TestLiveRuns_NamesTheHeldLeasesAndNoOthers(t *testing.T) {
	t.Parallel()
	h, _ := heldRun(t, "wf_held", "code-review")
	h.runs.grantLease(t.Context(), "wf_released", "publish", manualLaunch(), hostSec())
	h.runs.releaseLease(t.Context(), "wf_released")

	got := h.runs.LiveRuns([]string{"wf_held", "wf_released", "wf_unknown"})
	want := []command.LiveRunRef{{ID: "wf_held", Label: "code-review"}}
	if !slices.Equal(got, want) {
		t.Errorf("LiveRuns([held released unknown]) = %+v, want %+v", got, want)
	}
}

// TestLeaseStore_FallsBackToMemory pins that a lease carries the run's clock, so there is no leases-off mode.
func TestLeaseStore_FallsBackToMemory(t *testing.T) {
	t.Parallel()
	h := &Runs{chats: newTestChatStore()}
	h.grantLease(t.Context(), "wf_1", "publish", manualLaunch(), hostSec())
	if _, ok := h.lease("wf_1"); !ok {
		t.Fatal("a runtime with no durable store lost the lease, so the run would be unbounded")
	}
}

// TestGrantLease_ReportsAnEnvelopeItCouldNotPersist pins that a restart would find an unrecognisable, unbounded run,
// so the line is the only warning, and must not fire on success.
func TestGrantLease_ReportsAnEnvelopeItCouldNotPersist(t *testing.T) {
	const wantLine = "run lease not persisted; this run's envelope will not survive a restart"

	t.Run("a lease that could not be written is reported", func(t *testing.T) {
		logs := captureLogs(t)
		h := &Runs{chats: newTestChatStore(), leases: undurableLeaseStore(t)}

		h.grantLease(t.Context(), "wf_1", "publish", manualLaunch(), hostSec())

		if _, held := h.lease("wf_1"); !held {
			t.Fatal("the failed persist also dropped the in-memory lease, so this process " +
				"no longer bounds the run either")
		}
		out := logs.String()
		if !strings.Contains(out, `"msg":"`+wantLine+`"`) {
			t.Errorf("a run whose envelope was lost said nothing; want a line reading %q. Got: %s",
				wantLine, out)
		}
		if !strings.Contains(out, `"recipe":"publish"`) {
			t.Errorf("the line does not name the recipe whose run is now unbounded: %s", out)
		}
	})

	t.Run("an ordinary launch is quiet about it", func(t *testing.T) {
		logs := captureLogs(t)
		h := &Runs{chats: newTestChatStore()}

		h.grantLease(t.Context(), "wf_1", "publish", manualLaunch(), hostSec())

		if out := logs.String(); strings.Contains(out, `"msg":"`+wantLine+`"`) {
			t.Errorf("a lease that persisted fine was reported as lost: %s", out)
		}
	})
}

// TestReleaseLease_ReportsAReleaseItCouldNotWrite pins that a stale lease would resurrect at restart.
func TestReleaseLease_ReportsAReleaseItCouldNotWrite(t *testing.T) {
	const wantLine = "run lease not released on disk"

	t.Run("a release that could not be written is reported", func(t *testing.T) {
		logs := captureLogs(t)
		h := &Runs{chats: newTestChatStore(), leases: undurableLeaseStore(t)}
		h.grantLease(t.Context(), "wf_1", "publish", manualLaunch(), hostSec())

		h.releaseLease(t.Context(), "wf_1")

		if out := logs.String(); !strings.Contains(out, `"msg":"`+wantLine+`"`) {
			t.Errorf("a release that stayed on disk said nothing; want a line reading %q. Got: %s",
				wantLine, out)
		}
	})

	t.Run("an ordinary release is quiet about it", func(t *testing.T) {
		logs := captureLogs(t)
		h := &Runs{chats: newTestChatStore()}
		h.grantLease(t.Context(), "wf_1", "publish", manualLaunch(), hostSec())

		h.releaseLease(t.Context(), "wf_1")

		if out := logs.String(); strings.Contains(out, `"msg":"`+wantLine+`"`) {
			t.Errorf("a release that worked was reported as failed: %s", out)
		}
	})
}
