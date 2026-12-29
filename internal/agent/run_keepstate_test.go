package agent

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// newMarkRig is a runtime over a real chat store whose c-launcher holds sess_launcher.
func newMarkRig(t *testing.T, rpcErrs map[string]*marotte.RPCError) (*Runtime, *testChatStore) {
	t.Helper()
	h, _ := newEngineRig(t, map[string]json.RawMessage{
		methodKiroWorkflowList:   purgeRuns(t),
		methodKiroWorkflowCancel: json.RawMessage(`{}`),
	}, rpcErrs, nil)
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

func holdsKey(t *testing.T, cs *testChatStore, id marotte.ChatID, key string) bool {
	t.Helper()
	c, found, err := cs.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("Lookup(%s) = found %v, %v", id, found, err)
	}
	_, ok := c.Keep[key]
	return ok
}

const runKey = "run:wf_1"

func TestStartRunMarks_HoldsTheFactAndRecordsItsHolders(t *testing.T) {
	t.Parallel()
	h, cs := newMarkRig(t, nil)
	cs.seed(t, "c-other", nil)
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", KeepChats: []string{"c-other"},
	}); err != nil {
		t.Fatal(err)
	}
	startRun(t, h, "", "wf_1", "sess_launcher")
	if !holdsKey(t, cs, "c-launcher", runKey) {
		t.Error("run_start wrote no run fact on the chat owning its parent session")
	}
	l, _ := h.runs.lease("wf_1")
	if !slices.Equal(l.KeepChats, []string{"c-launcher", "c-other"}) {
		t.Errorf("KeepChats = %v, want the union [c-launcher c-other]; a resume's start removed a holder", l.KeepChats)
	}
}

func TestStartRunMarks_AnUnlistableChatsDirectoryMarksTheRunUntilReattributed(t *testing.T) {
	t.Parallel()
	h, cs := newMarkRig(t, nil)
	unlisted := true
	cs.ownerScan = func(_ context.Context, s chat.OwnerScan) chat.OwnerScan {
		if unlisted {
			return chat.OwnerScan{}
		}
		return s
	}
	startRun(t, h, "", "wf_1", "sess_launcher")
	if l, _ := h.runs.lease("wf_1"); !l.Unattributed {
		t.Fatal("a run whose launcher could not be named carries no unattributed mark")
	}
	if v, _ := cs.PurgeIdle(t.Context(), "c-launcher", testsupport.RecordAt(t.Context(), cs, "c-launcher"), time.Now().Add(time.Hour)); v.Outcome != archive.PurgeKept {
		t.Errorf("PurgeIdle with an unattributed run = %v, want kept", v.Outcome)
	}
	unlisted = false
	h.runs.reattributeRuns(t.Context())
	l, _ := h.runs.lease("wf_1")
	if l.Unattributed || l.ChatID != "c-launcher" || !slices.Contains(l.KeepChats, "c-launcher") || !holdsKey(t, cs, "c-launcher", runKey) {
		t.Errorf("after ReattributeRuns: lease %+v, fact %v; want attributed to c-launcher",
			l, holdsKey(t, cs, "c-launcher", runKey))
	}
}

// A run_start that reaches marotte on the engine lane, as a resume of a chat's run whose lease a restart lost does
// while the chat is not resident, is granted as that chat's run when the owner scan names one chat for its parent.
func TestStartRunMarks_AnEngineLaneStartOfAChatsRunIsLeasedToThatChat(t *testing.T) {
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
func TestStartRunMarks_AnotherChatsUnreadableFileStillNamesTheRunsChat(t *testing.T) {
	t.Parallel()
	h, cs := newMarkRig(t, nil)
	unreadableChat(t, cs, "c-broken")

	startRun(t, h, "", "wf_1", "sess_launcher")

	if l, _ := h.runs.lease("wf_1"); l.ChatID != "c-launcher" {
		t.Errorf("lease = chat %q, want c-launcher", l.ChatID)
	}
}

// A lease granted while the file of its own chat could not be read is never dropped meanwhile. Once the chat reads, the
// lease and the run's questions name it, and its session is opened, which resumes the run.
func TestSweepLeases_ALeaseWaitsForItsUnreadableChat(t *testing.T) {
	t.Parallel()
	h, cs := newMarkRig(t, nil)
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
	h.runs.reattributeRuns(t.Context())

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

func TestRecordedRuns_AreTheOnesWithALog(t *testing.T) {
	t.Parallel()
	db := testsupport.ChatDB(t, t.TempDir())
	rs := &Runs{log: newRunLog(db)}
	if got, err := rs.RecordedRuns(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("RecordedRuns of an empty store = %v, %v, want none", got, err)
	}
	plantOldRunLog(t, db, "wf_b", 1)
	plantOldRunLog(t, db, "wf_a", 2)
	if got, err := rs.RecordedRuns(t.Context()); err != nil || !slices.Equal(got, []string{"wf_a", "wf_b"}) {
		t.Errorf("RecordedRuns = %v, %v, want [wf_a wf_b]", got, err)
	}
	if err := db.Close(t.Context()); err != nil {
		t.Fatalf("Setup: close the store: %v", err)
	}
	if got, err := rs.RecordedRuns(t.Context()); err == nil {
		t.Errorf("RecordedRuns of a store that is not open = %v, want an error", got)
	}
}

func markToken(t *testing.T, cs *testChatStore, id marotte.ChatID) string {
	t.Helper()
	c, found, err := cs.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("Lookup(%s) = found %v, %v", id, found, err)
	}
	return c.Keep[runKey].Token
}

// Progress is a sign of life: it rewrites the run's mark once the last write is RunMarkRefresh old, and not before.
func TestRunMadeProgress_RewritesTheMarkAtMostOncePerRefresh(t *testing.T) {
	t.Parallel()
	h, cs := newMarkRig(t, nil)
	startRun(t, h, "", "wf_1", "sess_launcher")
	started := markToken(t, cs, "c-launcher")

	h.runs.RunMadeProgress("wf_1")
	if got := markToken(t, cs, "c-launcher"); got != started {
		t.Error("progress inside the refresh interval rewrote the mark")
	}
	h.runs.marks.written("wf_1", time.Now().Add(-chat.RunMarkRefresh))
	h.runs.RunMadeProgress("wf_1")
	if got := markToken(t, cs, "c-launcher"); got == started {
		t.Error("progress past the refresh interval left the mark as the start wrote it")
	}
}

// An unattributed run whose lease ends before the chats can be named is still attributed later, so its mark is
// written and the purge stops keeping every chat for it.
func TestReattributeRuns_AttributesARunWhoseLeaseEndedUnattributed(t *testing.T) {
	t.Parallel()
	h, cs := newMarkRig(t, nil)
	cs.seed(t, "c-idle", nil)
	unlisted := true
	cs.ownerScan = func(_ context.Context, s chat.OwnerScan) chat.OwnerScan {
		if unlisted {
			return chat.OwnerScan{}
		}
		return s
	}
	startRun(t, h, "", "wf_1", "sess_launcher")
	h.runs.releaseLease(t.Context(), "wf_1")
	unlisted = false

	h.runs.reattributeRuns(t.Context())

	if !holdsKey(t, cs, "c-launcher", runKey) {
		t.Error("the ended run's launcher holds no mark after the reattribution")
	}
	if v, err := cs.PurgeIdle(t.Context(), "c-idle", testsupport.RecordAt(t.Context(), cs, "c-idle"), time.Now().Add(time.Hour)); err != nil || v.Outcome != archive.PurgePurged {
		t.Errorf("PurgeIdle(c-idle) = %+v, %v; want purged: no unattributed run is left", v, err)
	}
}
