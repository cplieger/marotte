package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
)

// newLaunchRig is a runtime over a real chat store whose c-launcher holds sess_launcher.
func newLaunchRig(t *testing.T) (*Runtime, *testChatStore) {
	t.Helper()
	h, _ := newEngineRig(t, map[string]json.RawMessage{
		methodKiroWorkflowList:   purgeRuns(t),
		methodKiroWorkflowCancel: json.RawMessage(`{}`),
	}, nil, nil)
	cs := h.chatStore.(*testChatStore)
	cs.seed(t, "c-launcher", func(c *marotte.Chat) { c.RecordSession("sess_launcher") })
	return h, cs
}

func startRun(t *testing.T, h *Runtime, lane marotte.ChatID, wf, parent string) {
	t.Helper()
	h.runs.observeStart(t.Context(), lane, runNotif(methodWFRunStart, map[string]any{
		"workflowId": wf, "workflowName": "r", "parentSessionId": parent,
	}))
}

// A run_start that reaches marotte on the engine lane, as a resume of a chat's run whose lease a restart lost does
// while the chat is not resident, is granted as the run of the chat that holds its launching session.
func TestLeaseStarted_AnEngineLaneStartOfAChatsRunIsLeasedToThatChat(t *testing.T) {
	t.Parallel()
	h, rig := newEngineRig(t, map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "name": "r", "status": marotte.RunStatusPaused, "parentSessionId": "sess_launcher",
		}),
		methodKiroWorkflowInspect: inspectPaused(t, "wf_1", stalePauseReason),
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
	}, nil, nil)
	h.chatStore.(*testChatStore).seed(t, "c-launcher", func(c *marotte.Chat) { c.RecordSession("sess_launcher") })

	startRun(t, h, "", "wf_1", "sess_launcher")

	if l, _ := h.runs.lease("wf_1"); l.ChatID != "c-launcher" {
		t.Errorf("lease = chat %q, want c-launcher", l.ChatID)
	}
	h.runs.sweepLeases(t.Context())
	if n := len(rig.of(methodKiroWorkflowCancel)); n != 0 {
		t.Errorf("the boot sweep sent %d cancels for a chat's restart-paused run, want none", n)
	}
}

// Another chat's unreadable file does not hide the chat a run was launched from.
func TestLeaseStarted_AnotherChatsUnreadableFileStillNamesTheRunsChat(t *testing.T) {
	t.Parallel()
	h, cs := newLaunchRig(t)
	unreadableChat(t, cs, "c-broken")

	startRun(t, h, "", "wf_1", "sess_launcher")

	if l, _ := h.runs.lease("wf_1"); l.ChatID != "c-launcher" {
		t.Errorf("lease = chat %q, want c-launcher", l.ChatID)
	}
}

// A lease granted while the file of its own chat could not be read is never dropped meanwhile. Once the chat reads, the
// lease and the run's questions name it, and its session is opened, which resumes the run.
func TestNameLeases_ALeaseWaitsForItsUnreadableChat(t *testing.T) {
	t.Parallel()
	h, cs := newLaunchRig(t)
	hidden := true
	cs.ownerScan = func(_ context.Context, s chat.OwnerScan) chat.OwnerScan {
		if hidden {
			s.Owners, s.Complete, s.Skipped = chat.SessionOwners{}, false, []marotte.ChatID{"c-launcher"}
		}
		return s
	}
	startRun(t, h, "", "wf_1", "sess_launcher")

	h.runs.sweepLeases(t.Context())
	if l, held := h.runs.lease("wf_1"); !held || l.ChatID != "" || l.ParentSessionID != "sess_launcher" {
		t.Fatalf("lease while its chat is unreadable = %+v held %v, want it kept with its launching session alone", l, held)
	}
	hidden = false
	h.runs.nameLeases(t.Context())

	if l, held := h.runs.lease("wf_1"); !held || l.ChatID != "c-launcher" {
		t.Errorf("lease once its chat reads = %+v held %v, want it kept for c-launcher", l, held)
	}
	asks := h.runs.asks.list()
	if len(asks) != 1 || asks[0].ChatID != "c-launcher" {
		t.Errorf("the run's questions = %+v, want them under c-launcher", asks)
	}
	if h.bridge.mgr.get("c-launcher") == nil {
		t.Error("the chat's session was not opened, so nothing resumes its run")
	}
}
