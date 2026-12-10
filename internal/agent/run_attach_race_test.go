package agent

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

const attachLaunchBody = `{"source":"bundled://publish","chat_id":"c1"}`

// endAttachChat closes c1's tab, or deletes c1, as a close or a delete commits and tears it down: the gate held, the
// tab or record gone, the hold committed, the teardown run, then the hold released.
func endAttachChat(t *testing.T, h *Runtime, cs *testChatStore, tabGone *atomic.Bool, deleted bool) {
	t.Helper()
	ctx := context.Background()
	hold := h.HoldChat(attachChat)
	tabGone.Store(true)
	if deleted {
		if _, err := testsupport.DeleteCurrent(ctx, cs, attachChat); err != nil {
			t.Errorf("Setup: deleting the chat: %v", err)
		}
	}
	hold.Commit()
	if deleted {
		h.DeleteChatStateByChain(ctx, attachChat, []string{chatSession}, command.RunStopChatDeleted)
	} else {
		h.BeginChatTeardown(attachChat, true)
		h.AwaitSessionLeases(ctx, attachChat)
		h.CloseChatState(ctx, attachChat, nil)
	}
	hold.Release()
}

// A close or a delete of the chat while its attached launch waits on the recipe's lookup or its launch lock leaves no
// run: the close lands after the launch's tab check, and the chat's door still refuses the launch.
func TestLaunchAttached_ACloseOrDeleteBeforeTheDoorLeavesNoRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		atLock  bool
		deleted bool
	}{
		{name: "a close during the recipe lookup"},
		{name: "a close while the launch waits on the launch lock", atLock: true},
		{name: "a delete during the recipe lookup", deleted: true},
		{name: "a delete while the launch waits on the launch lock", atLock: true, deleted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, cs, br := attachHub(t)
			var tabGone atomic.Bool
			h.coord.chatHasTab = func(marotte.ChatID) bool { return !tabGone.Load() }
			var rec *httptest.ResponseRecorder
			if tc.atLock {
				unlock, err := h.runs.launchLocks.Lock(t.Context(), "publish")
				if err != nil {
					t.Fatalf("Setup: taking the launch lock: %v", err)
				}
				launched := make(chan *httptest.ResponseRecorder, 1)
				go func() { launched <- postLaunch(t, h, attachLaunchBody) }()
				waitUntil(t, "the launch's recipe lookup", func() bool { return br.called(methodKiroWorkflowListRecipes) })
				endAttachChat(t, h, cs, &tabGone, tc.deleted)
				unlock()
				rec = <-launched
			} else {
				var once sync.Once
				br.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
					if method == methodKiroWorkflowListRecipes {
						once.Do(func() { endAttachChat(t, h, cs, &tabGone, tc.deleted) })
					}
					return nil, nil, false
				})
				rec = postLaunch(t, h, attachLaunchBody)
			}

			want := marotte.RunLaunchChatClosed
			if tc.deleted {
				want = marotte.RunLaunchChatNotFound
			}
			var body struct {
				Code marotte.RunLaunchRefusal `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != want {
				t.Errorf("POST /api/runs = %d %s, want code %s: the chat was gone before its door", rec.Code,
					rec.Body.String(), want)
			}
			if br.called(methodKiroWorkflowNew) {
				t.Error("workflow/new was sent on a chat closed or deleted before its door")
			}
			if _, held := h.runs.lease("wf_1"); held {
				t.Error("a launch on a chat closed or deleted before its door left a lease")
			}
		})
	}
}

// A delete landing once the launch read the chat's record for the last time, while workflow/new is in flight, still
// removes the run it creates: the delete's teardown waits for the admitted launch, so its run inventory sees the run.
// A teardown that does not wait reaches its session close first, and there the launch is let finish on the session it
// still holds, so the run outlives the deleted chat.
func TestLaunchAttached_ADeleteDuringWorkflowNewDeletesTheRun(t *testing.T) {
	t.Parallel()
	h, cs, br := attachHub(t)
	openAttachChat(t, h)
	releaseNew := holdCall(t, br, methodKiroWorkflowNew)
	var invoked atomic.Bool
	br.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		switch {
		case method == methodKiroWorkflowInvoke:
			invoked.Store(true)
		case method == methodKiroWorkflowList && invoked.Load():
			return json.RawMessage(`{"runs":[{"workflowId":"wf_1","workflowName":"publish","status":"running",` +
				`"parentSessionId":"` + chatSession + `"}]}`), nil, true
		}
		return nil, nil, false
	})
	launched := make(chan struct{})
	go func() {
		defer close(launched)
		postLaunch(t, h, attachLaunchBody)
	}()
	waitUntil(t, "workflow/new in flight", func() bool { return br.called(methodKiroWorkflowNew) })
	onStep := func(step string) {
		if step != "begun" {
			return
		}
		releaseNew()
		select {
		case <-launched:
		case <-time.After(5 * time.Second):
			t.Error("the launch did not finish once workflow/new answered")
		}
	}
	h.teardownHook.Store(&onStep)
	t.Cleanup(func() { h.teardownHook.Store(nil) })

	hold := h.HoldChat(attachChat)
	if _, err := testsupport.DeleteCurrent(context.Background(), cs, attachChat); err != nil {
		t.Fatalf("Setup: deleting the chat: %v", err)
	}
	hold.Commit()
	torn := make(chan struct{})
	go func() {
		defer close(torn)
		h.DeleteChatStateByChain(context.Background(), attachChat, []string{chatSession}, command.RunStopChatDeleted)
		hold.Release()
	}()
	// A teardown that waits for the launch is still waiting here, with workflow/new held.
	select {
	case <-torn:
	case <-time.After(300 * time.Millisecond):
		releaseNew()
	}
	for what, done := range map[string]<-chan struct{}{"the launch": launched, "the delete's teardown": torn} {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s did not finish", what)
		}
	}

	if _, held := h.runs.lease("wf_1"); held {
		t.Error("the deleted chat's run still holds its lease: the delete's teardown never saw it")
	}
	if got := br.paramsFor(methodKiroWorkflowDelete)[keyWorkflowID]; got != "wf_1" {
		t.Errorf("workflow/delete params id = %v, want the run the launch created on the deleted chat", got)
	}
}
