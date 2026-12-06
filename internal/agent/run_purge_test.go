package agent

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

func newPurgeRigScan(t *testing.T, runs json.RawMessage, scan func(context.Context, chat.OwnerScan) chat.OwnerScan) (*Runtime, *deleteRig) {
	t.Helper()
	return newEngineRig(t, map[string]json.RawMessage{methodKiroWorkflowList: runs}, nil, scan)
}

// newEngineRig is a runtime over a real chat store and a tab store whose engine answers results and rpcErrs, with
// every delete taken.
func newEngineRig(
	t *testing.T, results map[string]json.RawMessage, rpcErrs map[string]*marotte.RPCError,
	scan func(context.Context, chat.OwnerScan) chat.OwnerScan,
) (*Runtime, *deleteRig) {
	t.Helper()
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("Setup: tabs.NewStore: %v", err)
	}
	return newEngineRigOver(t, results, rpcErrs, scan, st)
}

// newEngineRigOver is newEngineRig over the tab store st, with opts.
func newEngineRigOver(
	t *testing.T, results map[string]json.RawMessage, rpcErrs map[string]*marotte.RPCError,
	scan func(context.Context, chat.OwnerScan) chat.OwnerScan, st *tabs.Store, opts ...Option,
) (*Runtime, *deleteRig) {
	t.Helper()
	return newEngineRigAt(t, testReaperWorkDir, results, rpcErrs, scan, st, opts...)
}

// newEngineRigAt is newEngineRigOver with workDir as the workspace.
func newEngineRigAt(
	t *testing.T, workDir string, results map[string]json.RawMessage, rpcErrs map[string]*marotte.RPCError,
	scan func(context.Context, chat.OwnerScan) chat.OwnerScan, st *tabs.Store, opts ...Option,
) (*Runtime, *deleteRig) {
	t.Helper()
	rig := &deleteRig{results: map[string]json.RawMessage{methodKiroWorkflowDelete: json.RawMessage(`{}`)}, rpcErrs: rpcErrs}
	maps.Copy(rig.results, results)
	if _, scripted := results[methodKiroWorkflowInspect]; !scripted {
		rig.answer = inspectFromList(results[methodKiroWorkflowList])
	}
	return newRigAt(t, workDir, rig, scan, st, opts...)
}

// newRigOver is a runtime over rig's engine, a real chat store scanned through scan, and the tab store st.
func newRigOver(t *testing.T, rig *deleteRig, scan func(context.Context, chat.OwnerScan) chat.OwnerScan, st *tabs.Store) *Runtime {
	t.Helper()
	h, _ := newRigAt(t, testReaperWorkDir, rig, scan, st)
	return h
}

// newRigAt is newRigOver with workDir as the workspace, with opts.
func newRigAt(
	t *testing.T, workDir string, rig *deleteRig, scan func(context.Context, chat.OwnerScan) chat.OwnerScan,
	st *tabs.Store, opts ...Option,
) (*Runtime, *deleteRig) {
	t.Helper()
	cs := newTestChatStore()
	cs.ownerScan = scan
	h := newRuntimeOn(t.Context(), workDir, rig.engine(), cs, append([]Option{WithTabs(st)}, opts...)...)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	return h, rig
}

func purgeRuns(t *testing.T, rows ...map[string]string) json.RawMessage {
	t.Helper()
	if rows == nil {
		rows = []map[string]string{}
	}
	raw, err := json.Marshal(map[string]any{"runs": rows})
	if err != nil {
		t.Fatalf("Setup: marshal runs: %v", err)
	}
	return raw
}

func purgeRow(id, status, parent string, updated time.Time) map[string]string {
	return map[string]string{
		"workflowId": id, "status": status, "parentSessionId": parent,
		"updatedAt": updated.UTC().Format(time.RFC3339),
	}
}

func deletedRunIDs(rig *deleteRig) []string {
	var out []string
	for _, c := range rig.of(methodKiroWorkflowDelete) {
		id, _ := c.params[keyWorkflowID].(string)
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// inspectOf is KAS's inspect of a run whose state reads status and whose root ended at ended, the instant KAS's list
// reports as the run's updatedAt; a zero ended records no time.
func inspectOf(workflowID string, status marotte.RunStatus, ended time.Time) json.RawMessage {
	return inspectOfRoot(workflowID, status, time.Time{}, ended)
}

// inspectOfRoot is inspectOf with the root's startedAt too; a zero time records none.
func inspectOfRoot(workflowID string, status marotte.RunStatus, started, ended time.Time) json.RawMessage {
	state := map[string]any{"status": status}
	root := map[string]any{"nodeId": "root"}
	if !started.IsZero() {
		root["startedAt"] = started.UTC().Format(time.RFC3339Nano)
	}
	if !ended.IsZero() {
		root["endedAt"] = ended.UTC().Format(time.RFC3339Nano)
	}
	if len(root) > 1 {
		state["root"] = root
	}
	raw, _ := json.Marshal(map[string]any{"workflowId": workflowID, "state": state})
	return raw
}

// inspectFromList answers an inspect of a listed run with the status, last activity, launching session and recipe
// the list gives it, as KAS's inspect state carries them.
func inspectFromList(list json.RawMessage) func(string, map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
	var rows struct {
		Runs []struct {
			WorkflowID      string            `json:"workflowId"`
			Status          marotte.RunStatus `json:"status"`
			UpdatedAt       string            `json:"updatedAt"`
			ParentSessionID string            `json:"parentSessionId"`
			WorkflowName    string            `json:"workflowName"`
		} `json:"runs"`
	}
	_ = json.Unmarshal(list, &rows)
	return func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != methodKiroWorkflowInspect {
			return nil, nil, false
		}
		id, _ := params[keyWorkflowID].(string)
		for _, r := range rows.Runs {
			if r.WorkflowID == id {
				ended, _ := time.Parse(time.RFC3339, r.UpdatedAt)
				return withRunOrigin(inspectOf(id, r.Status, ended), r.ParentSessionID, r.WorkflowName), nil, true
			}
		}
		return nil, nil, false
	}
}

// withRunOrigin adds the launching session and the recipe, when named, to an inspect reply's state.
func withRunOrigin(raw json.RawMessage, parent, recipe string) json.RawMessage {
	var reply struct {
		State      map[string]any `json:"state"`
		WorkflowID string         `json:"workflowId"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return raw
	}
	if parent != "" {
		reply.State["parentSessionId"] = parent
	}
	if recipe != "" {
		reply.State["workflowName"] = recipe
	}
	out, _ := json.Marshal(reply)
	return out
}

// expiringCtx is a context that ends with context.DeadlineExceeded once expired, or as its parent ends; Deadline is
// still the parent's. Done is its own channel, never the parent's: a context derived from it then takes its Err
// through Err, where one sharing a cancelCtx's channel would take that cancelCtx's context.Canceled.
type expiringCtx struct {
	context.Context
	done    chan struct{}
	expired atomic.Bool
}

func (c *expiringCtx) Done() <-chan struct{} { return c.done }

func (c *expiringCtx) Err() error {
	select {
	case <-c.done:
	default:
		return nil
	}
	if c.expired.Load() {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

// expiringContext is parent with an end that comes when expire runs, an instant the test chooses; the cleanup expires
// it.
func expiringContext(t *testing.T, parent context.Context) (ctx context.Context, expire func()) {
	t.Helper()
	c := &expiringCtx{Context: parent, done: make(chan struct{})}
	end := sync.OnceFunc(func() { close(c.done) })
	stop := context.AfterFunc(parent, end)
	expire = sync.OnceFunc(func() {
		if stop() {
			c.expired.Store(true)
			end()
		}
	})
	t.Cleanup(expire)
	return c, expire
}

func failedAffordance(h *Runtime, workflowID string) *runAffordance {
	return h.runs.affordance(workflowID, launchedHead(marotte.RunStatusFailed, "sess_host", "publish"))
}

func retryMarked(h *Runtime, workflowID string) bool {
	m := &h.runs.retries
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.at[workflowID]
	return ok
}

// ownerTurnUsers is how many callers hold or wait for workflowID's owner turn (runOwners.hold).
func ownerTurnUsers(h *Runtime, workflowID string) int {
	o := &h.runs.owners
	o.mu.Lock()
	defer o.mu.Unlock()
	if t := o.turns[workflowID]; t != nil {
		return t.users
	}
	return 0
}

// A retry mark keeps its run until a read shows the run's end on the recorded clock at or after the send, or until
// retryInFlightBound passes on the monotonic clock.
func TestRetryMarks_HoldUntilTheRunMovesOrTheBoundPasses(t *testing.T) {
	t.Parallel()
	sent := time.Now()
	const sentR = kirosession.R(5_000_000_000_000)
	before := sentR - kirosession.R(time.Hour)
	cases := map[string]struct {
		now          time.Time
		end          kirosession.R
		marked, want bool
		unknownClock bool
	}{
		"no retry sent":                        {end: before, now: sent},
		"the run shows nothing since the send": {marked: true, end: before, now: sent.Add(retryInFlightBound - time.Millisecond), want: true},
		"the run ended at the send":            {marked: true, end: sentR, now: sent.Add(time.Second)},
		"the run ended after the send":         {marked: true, end: sentR + kirosession.R(time.Second), now: sent.Add(2 * time.Second)},
		"the bound passed":                     {marked: true, end: before, now: sent.Add(retryInFlightBound)},
		"sent while the clock was unknown":     {marked: true, unknownClock: true, end: sentR + kirosession.R(time.Hour), now: sent.Add(time.Second), want: true},
		"sent unknown, then the bound passed":  {marked: true, unknownClock: true, end: sentR, now: sent.Add(retryInFlightBound)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var m retryMarks
			if tc.marked {
				m.mark("wf_1", sent, sentR, !tc.unknownClock)
			}

			until, got := m.inFlight("wf_1", tc.end, tc.now)

			if got != tc.want {
				t.Errorf("inFlight = %v, want %v", got, tc.want)
			}
			if tc.want && !until.Equal(sent.Add(retryInFlightBound)) {
				t.Errorf("inFlight lapses at %v, want %v", until, sent.Add(retryInFlightBound))
			}
		})
	}
}

// A fresh read drops the mark only once its end is at or after the send; once dropped, a later read of an older end
// does not bring it back.
func TestRetryMarks_DropOvertakenNeedsAnEndSinceTheSend(t *testing.T) {
	t.Parallel()
	sent := time.Now()
	const sentR = kirosession.R(5_000_000_000_000)
	var m retryMarks
	m.mark("wf_1", sent, sentR, true)

	m.dropOvertaken("wf_1", sentR-1)
	if _, ok := m.inFlight("wf_1", sentR-kirosession.R(time.Hour), sent.Add(time.Second)); !ok {
		t.Fatal("dropOvertaken on an end before the send dropped the mark, want it held")
	}
	m.dropOvertaken("wf_1", sentR)

	if _, ok := m.inFlight("wf_1", sentR-kirosession.R(time.Hour), sent.Add(time.Second)); ok {
		t.Error("inFlight after an end at the send = true, want the mark dropped")
	}
}

// inFlight is a read: a read of an end since the send answers not in flight without dropping the mark, which only
// dropOvertaken and the bound do.
func TestRetryMarks_InFlightNeverDropsAMark(t *testing.T) {
	t.Parallel()
	sent := time.Now()
	const sentR = kirosession.R(5_000_000_000_000)
	var m retryMarks
	m.mark("wf_1", sent, sentR, true)
	if _, ok := m.inFlight("wf_1", sentR+kirosession.R(time.Second), sent.Add(time.Second)); ok {
		t.Fatal("Setup: inFlight on an end since the send = true, want false")
	}

	if _, ok := m.inFlight("wf_1", sentR-kirosession.R(time.Hour), sent.Add(time.Second)); !ok {
		t.Error("inFlight after an earlier read of a newer end = false, want the mark still held")
	}
}

// A terminal run wakes the purge (purgeable at once with retention off); a pause does not.
func TestObserveComplete_OnlyATerminalRunWakesRetention(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status string
		wakes  int
	}{
		{"completed", 1},
		{"aborted", 1},
		{"paused", 0},
	} {
		t.Run(tc.status, func(t *testing.T) {
			h := newBudgetRuntime(t)
			wakes := 0
			h.Membership().SetRetentionWake(func() { wakes++ })

			h.runs.observeComplete(t.Context(), "", runNotif(methodWFRunComplete, map[string]any{
				"workflowId": "wf_1", "status": tc.status,
			}))

			if wakes != tc.wakes {
				t.Errorf("observeComplete(%q) woke retention %d times, want %d", tc.status, wakes, tc.wakes)
			}
		})
	}
}

func daysAgo(d int) time.Time { return time.Now().Add(-time.Duration(d) * 24 * time.Hour) }

const sevenDays = 7 * 24 * time.Hour

var sevenDayRetention = RunRetention{Window: sevenDays, Enabled: true}

// A finished run past Days kept goes with its step sessions whatever its chat: open, closed or gone, and whether its
// launching session is valid or there at all. At 0 a run goes once it ended runSettle ago, its chat open or not.
func TestPurgeFinishedRuns_RemovesAnOldFinishedRunWhateverItsChat(t *testing.T) {
	t.Parallel()
	cases := []struct {
		setup  func(t *testing.T, d *diskRig)
		name   string
		parent string
		p      RunRetention
		ended  time.Time
	}{
		{name: "its chat is open", parent: "sess_chat", p: sevenDayRetention, ended: daysAgo(8), setup: openChatOn("sess_chat")},
		{name: "its chat is closed", parent: "sess_chat", p: sevenDayRetention, ended: daysAgo(8), setup: closedChatOn("sess_chat")},
		{name: "its chat is gone", parent: "sess_gone", p: sevenDayRetention, ended: daysAgo(8)},
		{name: "it has no parent", p: sevenDayRetention, ended: daysAgo(8)},
		{name: "its parent is not a session id", parent: "../sess", p: sevenDayRetention, ended: daysAgo(8)},
		{
			name: "Days kept 0 with its chat open", parent: "sess_chat", p: RunRetention{Enabled: true},
			ended: time.Now().Add(-11 * time.Minute), setup: openChatOn("sess_chat"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t)
			if tc.setup != nil {
				tc.setup(t, d)
			}
			d.write(t, diskRun{id: "wf_1", status: "completed", parent: tc.parent, ended: tc.ended, steps: []string{"sess_s1", "sess_s2"}})

			res := d.h.PurgeFinishedRuns(t.Context(), tc.p)

			if !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") || d.stepExists(t, "sess_s2") {
				t.Errorf("after the pass: run removed %v, steps left %v %v; want the run and both steps gone",
					d.runRemoved(t, "wf_1"), d.stepExists(t, "sess_s1"), d.stepExists(t, "sess_s2"))
			}
			if res.Purged != 1 || res.Errors != 0 {
				t.Errorf("PurgeFinishedRuns = purged %d errors %d, want purged 1 errors 0", res.Purged, res.Errors)
			}
			if got := d.rig.of(methodKiroWorkflowDelete); len(got) != 0 {
				t.Errorf("the pass sent %d workflow deletes, want none: retention removes on disk", len(got))
			}
		})
	}
}

// openChatOn seeds a chat whose chain holds sessionID, with its tab open.
func openChatOn(sessionID string) func(t *testing.T, d *diskRig) {
	return func(t *testing.T, d *diskRig) {
		t.Helper()
		closedChatOn(sessionID)(t, d)
		if _, err := d.h.Membership().OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-owner"}, "op-chat"); err != nil {
			t.Fatalf("Setup: OpenTab(c-owner): %v", err)
		}
	}
}

// closedChatOn seeds a chat whose chain holds sessionID, with no tab.
func closedChatOn(sessionID string) func(t *testing.T, d *diskRig) {
	return func(t *testing.T, d *diskRig) {
		t.Helper()
		d.h.chatStore.(*testChatStore).seed(t, "c-owner", func(c *marotte.Chat) { c.RecordSession(sessionID) })
	}
}

// The retention pass makes no engine call, so an engine that answers nothing does not stop it.
func TestPurgeFinishedRuns_RemovesWhileTheEngineNeverAnswers(t *testing.T) {
	t.Parallel()
	never := make(chan struct{})
	rig := &deleteRig{blockOn: map[string]chan struct{}{
		methodKiroWorkflowList: never, methodKiroWorkflowInspect: never, methodKiroWorkflowDelete: never,
		methodKiroWorkflowCancel: never,
	}}
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("Setup: tabs.NewStore: %v", err)
	}
	home, workDir := t.TempDir(), t.TempDir()
	sessions := filepath.Join(home, "sessions")
	h, _ := newRigAt(t, workDir, rig, nil, st, WithSessionReaper(attachedReaper(t, sessions, workDir, nil)))
	d := &diskRig{h: h, rig: rig, tabs: st, home: home, sessions: sessions, workDir: workDir}
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1"}})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	res := h.PurgeFinishedRuns(ctx, sevenDayRetention)

	if ctx.Err() != nil {
		t.Fatal("the pass waited on the engine until its context ended")
	}
	if res.Purged != 1 || !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") {
		t.Errorf("pass = purged %d, run removed %v, step left %v; want 1, true, false",
			res.Purged, d.runRemoved(t, "wf_1"), d.stepExists(t, "sess_s1"))
	}
}

// A failed run carries no root.endedAt; its end is its state's last write, so a run that started 10 days ago and
// failed 2 days ago stays at 7 days.
func TestPurgeFinishedRuns_AgesAFailedRunFromItsEnd(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "failed", parent: "sess_host", ended: daysAgo(2), steps: []string{"sess_s1"}})
	state := filepath.Join(d.runDir("wf_1"), "workflow-state.json")
	raw, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["root"].(map[string]any)["startedAt"] = daysAgo(10).UTC().Format(time.RFC3339Nano)
	raw, _ = json.Marshal(m)
	writeTestFile(t, state, string(raw))
	setTestMtime(t, state, daysAgo(2))

	res := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	if d.runRemoved(t, "wf_1") || !d.stepExists(t, "sess_s1") || res.Purged != 0 {
		t.Errorf("a failed run that ended 2 days ago: removed %v, purged %d; want it kept at 7 days", d.runRemoved(t, "wf_1"), res.Purged)
	}
}

// A completed run whose checkpoint cleanup reads unsettled (settled before the state's last write) is removed once
// it ended runSettle ago, with the INFO that says so. Serial: it captures the process log.
func TestPurgeFinishedRuns_RemovesAnOldCompletedRunWhoseCleanupLooksUnsettled(t *testing.T) {
	rec := capture.Default(t)
	d := newDiskRig(t)
	d.write(t, diskRun{
		id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1"},
		cleanup: "settled", cleanupAfter: -time.Hour,
	})

	res := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	if res.Purged != 1 || !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") {
		t.Errorf("pass = purged %d, run removed %v; want the run and its step removed", res.Purged, d.runRemoved(t, "wf_1"))
	}
	if !rec.Contains("never settled this run's checkpoint cleanup") {
		t.Errorf("no INFO naming the unsettled cleanup; messages: %v", rec.Messages())
	}
}

// Running, paused, cancelled, unknown and waiting runs are live whatever their age.
func TestPurgeFinishedRuns_NeverRemovesALiveRun(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	for i, status := range []string{"running", "paused", "cancelled", "rewinding"} {
		d.write(t, diskRun{
			id: "wf_" + status, status: status, parent: "sess_host", ended: daysAgo(30),
			steps: []string{"sess_s" + strconv.Itoa(i)},
		})
	}

	for range 2 {
		d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)
	}

	for _, status := range []string{"running", "paused", "cancelled", "rewinding"} {
		if d.runRemoved(t, "wf_"+status) {
			t.Errorf("a %s run was removed, want it kept", status)
		}
	}
	for i := range 4 {
		if !d.stepExists(t, "sess_s"+strconv.Itoa(i)) {
			t.Errorf("sess_s%d was removed, want a live run's steps kept", i)
		}
	}
}

// What changes between the candidate read and the removal decides: a retry kiro-cli took, a step that became
// resident, a beat that came back. The run stays and no engine call is sent.
func TestPurgeFinishedRuns_KeepsARunChangedBeforeItsHold(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		change func(t *testing.T, d *diskRig)
		// retried is whether the keep arms a retry: a run kiro-cli still holds is tried again, a running one is judged
		// when it next finishes.
		retried bool
	}{
		"retried to running": {change: func(t *testing.T, d *diskRig) {
			t.Helper()
			d.write(t, diskRun{id: "wf_1", status: "running", parent: "sess_host", ended: time.Now(), steps: []string{"sess_s1"}})
		}},
		"a step lease is live": {retried: true, change: func(t *testing.T, d *diskRig) {
			t.Helper()
			writeTestFile(t, filepath.Join(d.home, "session-leases", "sess_s1.lease"), liveStamp(t))
		}},
		"a run.beat is live": {retried: true, change: func(t *testing.T, d *diskRig) {
			t.Helper()
			writeTestFile(t, filepath.Join(d.runDir("wf_1"), "run.beat"), liveStamp(t))
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t)
			d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1"}})
			d.hook(func(string, *kirosession.RemoveOptions) { tc.change(t, d) })

			res := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

			if d.runRemoved(t, "wf_1") || !d.stepExists(t, "sess_s1") {
				t.Errorf("run removed %v, step kept %v; want both kept", d.runRemoved(t, "wf_1"), d.stepExists(t, "sess_s1"))
			}
			if res.Purged != 0 || res.Errors != 0 || res.Kept != 1 {
				t.Errorf("pass = purged %d errors %d kept %d; want one keep", res.Purged, res.Errors, res.Kept)
			}
			if armed := !res.NextDeadline.IsZero(); armed != tc.retried {
				t.Errorf("NextDeadline = %v, want one set %v", res.NextDeadline, tc.retried)
			}
			if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 0 {
				t.Errorf("%d workflow deletes sent, want none", n)
			}
		})
	}
}

// A retry marked after the candidate read keeps the run: the keep set runs under the run's hold, and the pass wakes
// when the mark lapses.
func TestPurgeFinishedRuns_KeepsARunWhoseRetryTimedOut(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "failed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1"}})
	var marked time.Time
	d.hook(func(id string, _ *kirosession.RemoveOptions) {
		marked = time.Now()
		r, known := d.h.runs.recordedNow()
		d.h.runs.retries.mark(id, marked, r, known)
	})

	res := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	if d.runRemoved(t, "wf_1") || !d.stepExists(t, "sess_s1") {
		t.Error("a run whose retry is in flight was removed, want it kept")
	}
	if want := marked.Add(retryInFlightBound); res.NextDeadline.Sub(want).Abs() > time.Second {
		t.Errorf("NextDeadline = %v, want the mark's lapse %v", res.NextDeadline, want)
	}
}

// Keep forever still records every run's end, so a later Days kept ages a run from when it ended and the cost prune
// can order it.
func TestPurgeFinishedRuns_KeepForeverStillRecordsEnds(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "failed", parent: "sess_host", ended: daysAgo(2), steps: []string{"sess_s1"}})

	d.h.PurgeFinishedRuns(t.Context(), RunRetention{})

	inv, err := d.h.sessionReaper.FinishedRunSteps()
	if runs := inv.Runs; err != nil || len(runs) != 1 || runs[0].State.WorkflowID != "wf_1" {
		t.Errorf("FinishedRunSteps() after a Keep forever pass = %+v, %v; want wf_1 with its recorded end", inv.Runs, err)
	}
}

// Keep forever removes no run and touches no file.
func TestPurgeFinishedRuns_KeepForeverDeletesNothing(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(400), steps: []string{"sess_s1"}})

	res := d.h.PurgeFinishedRuns(t.Context(), RunRetention{Window: sevenDays})

	if d.runRemoved(t, "wf_1") || !d.stepExists(t, "sess_s1") || res != (RunPurgeResult{}) {
		t.Errorf("Keep forever: removed %v, result %+v; want nothing removed and the zero result", d.runRemoved(t, "wf_1"), res)
	}
	if _, err := os.Stat(filepath.Join(d.home, "marotte-trash")); err == nil {
		t.Error("Keep forever made a trash directory, want the store untouched")
	}
}

// Keep forever still finishes a removal a person's or a chat's delete left open: here a step another workspace's
// copy of the run named, which moves once that copy is gone.
func TestPurgeFinishedRuns_KeepForeverFinishesAnInterruptedRemoval(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(400), steps: []string{"sess_s1"}})
	copyDir := filepath.Join(d.sessions, "b2", "workflows", "wf_1")
	writeTestFile(t, filepath.Join(copyDir, "workflow-state.json"),
		`{"status":"completed","workspacePath":"/elsewhere","root":{"children":[{"sessionId":"sess_s1"}]}}`)
	if _, err := d.h.sessionReaper.RemoveFinishedRun("wf_1", kirosession.AnyEnd, kirosession.RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("Setup: RemoveFinishedRun = %v", err)
	}
	if !d.stepExists(t, "sess_s1") {
		t.Fatal("Setup: the step moved while another copy named it")
	}
	if err := os.RemoveAll(copyDir); err != nil {
		t.Fatal(err)
	}

	res := d.h.PurgeFinishedRuns(t.Context(), RunRetention{Window: sevenDays})

	if d.stepExists(t, "sess_s1") || res.Errors != 0 || res.Purged != 0 {
		t.Errorf("Keep forever: step left = %v, result %+v; want the removal finished and nothing purged",
			d.stepExists(t, "sess_s1"), res)
	}
}

// A run a tab shows, pinned or not, is kept past Days kept; once its tab closes the next pass removes it.
func TestPurgeFinishedRuns_KeepsARunATabShowsThenRemovesItOnClose(t *testing.T) {
	t.Parallel()
	for _, pinned := range []bool{false, true} {
		t.Run("pinned "+strconv.FormatBool(pinned), func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t)
			d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1"}})
			d.inspectable("wf_1", "sess_host")
			opened, err := d.h.Membership().OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}, "op-open")
			if err != nil {
				t.Fatalf("Setup: OpenTab: %v", err)
			}
			if pinned {
				if _, err := d.tabs.SetPinned(t.Context(), opened.Subject.ID, true); err != nil {
					t.Fatalf("Setup: SetPinned: %v", err)
				}
			}

			d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)
			if d.runRemoved(t, "wf_1") {
				t.Fatal("a run a tab shows was removed")
			}
			if code := postCloseTabOp(t, d.h, opened.Subject, "op-close"); code != http.StatusOK {
				t.Fatalf("Setup: close_tab = %d", code)
			}
			d.lapseClaim(t, "wf_1")
			d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

			if !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") {
				t.Error("after its tab closed the run was kept, want it removed")
			}
		})
	}
}

// While a removal runs, the run's tab cannot open.
func TestPurgeFinishedRuns_ARunTabCannotOpenWhileItsRemovalIsInFlight(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
	d.inspectable("wf_1", "sess_host")
	var openErr error
	d.hook(func(id string, opts *kirosession.RemoveOptions) {
		keep := opts.Keep
		opts.Keep = func(s kirosession.RunState) (string, kirosession.R) {
			why, until := keep(s)
			_, openErr = d.h.Membership().OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: id}, "op-race")
			return why, until
		}
	})

	d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	if !d.runRemoved(t, "wf_1") {
		t.Fatal("Setup: the run was not removed")
	}
	if code, _, _ := command.StatusOf(openErr); code != http.StatusConflict {
		t.Errorf("OpenTab during the removal = %v, want a 409 refusal: the tab would show a removed run", openErr)
	}
}

// At 0, a run that ended a minute ago stays until runSettle has passed.
func TestPurgeFinishedRuns_ZeroWindowWaitsForTheSettle(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_new", status: "completed", parent: "sess_host", ended: time.Now().Add(-time.Minute)})
	d.write(t, diskRun{id: "wf_old", status: "completed", parent: "sess_host", ended: time.Now().Add(-11 * time.Minute)})

	d.h.PurgeFinishedRuns(t.Context(), RunRetention{Enabled: true})

	if d.runRemoved(t, "wf_new") {
		t.Error("a run that ended a minute ago was removed at 0, want it kept for runSettle")
	}
	if !d.runRemoved(t, "wf_old") {
		t.Error("a run that ended 11 minutes ago was kept at 0, want it removed")
	}
}

// What keeps every run: a lease row, an unread lease file's absence of proof, the launching chat's teardown.
func TestPurgeFinishedRuns_KeepsWhatEachExemptionNames(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, d *diskRig){
		"marotte leases it": func(t *testing.T, d *diskRig) {
			t.Helper()
			l := runlease.Lease{WorkflowID: "wf_1", Origin: runlease.OriginManual}
			if err := d.h.runs.leaseStore().Put(t.Context(), &l); err != nil {
				t.Fatal(err)
			}
		},
		"its launching chat is in teardown": func(t *testing.T, d *diskRig) {
			t.Helper()
			d.h.chatStore.(*testChatStore).tearDown("sess_host")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t)
			d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1"}})
			d.write(t, diskRun{id: "wf_control", status: "completed", parent: "sess_other", ended: daysAgo(8)})
			setup(t, d)

			d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

			if d.runRemoved(t, "wf_1") || !d.stepExists(t, "sess_s1") {
				t.Error("the kept run was removed")
			}
			if !d.runRemoved(t, "wf_control") {
				t.Error("the control run was kept, want it removed")
			}
		})
	}
}

// An unread chat file or an unread tab arrangement removes nothing; so does a runtime that began shutting down.
func TestPurgeFinishedRuns_RemovesNothingWhatItCannotRule(t *testing.T) {
	t.Parallel()
	t.Run("a chat file is unreadable", func(t *testing.T) {
		t.Parallel()
		d := newDiskRig(t)
		d.h.chatStore.(*testChatStore).ownerScan = func(_ context.Context, s chat.OwnerScan) chat.OwnerScan {
			s.Complete = false
			return s
		}
		d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
		d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)
		if d.runRemoved(t, "wf_1") {
			t.Error("removed a run with a chat file unreadable")
		}
	})
	t.Run("the tab arrangement is unread", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "tabs.json"), "{not json")
		st, _ := tabs.NewStore(dir, settings.DefaultHistoryWindow)
		d := newDiskRigOver(t, st)
		d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
		d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)
		if d.runRemoved(t, "wf_1") {
			t.Error("removed a run with the tab arrangement unread")
		}
	})
	t.Run("shutdown began", func(t *testing.T) {
		t.Parallel()
		d := newDiskRig(t)
		d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
		beginDraining(d.h)
		d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)
		if d.runRemoved(t, "wf_1") {
			t.Error("removed a run once shutdown began")
		}
	})
}

// A live run rewrites its state every second, so its moving mtime never arms the pass.
func TestPurgeFinishedRuns_LiveRunsDoNotWakeThePass(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "running", parent: "sess_host", ended: time.Now().Add(-2 * time.Second)})
	d.h.PurgeFinishedRuns(t.Context(), RunRetention{Enabled: true})
	setTestMtime(t, filepath.Join(d.runDir("wf_1"), "workflow-state.json"), time.Now())

	res := d.h.PurgeFinishedRuns(t.Context(), RunRetention{Enabled: true})

	if !res.NextDeadline.IsZero() {
		t.Errorf("NextDeadline = %v, want zero: a live run's state keeps moving", res.NextDeadline)
	}
}

// A finished run inside the window arms the pass on its due time, its end plus the window.
func TestPurgeFinishedRuns_ArmsOnAWaitingRunsDueTime(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	ended := time.Now().Add(-sevenDays + time.Hour)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: ended})

	res := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	if want := ended.Add(sevenDays); res.NextDeadline.Sub(want).Abs() > time.Second {
		t.Errorf("NextDeadline = %v, want %v, the run's due time", res.NextDeadline, want)
	}
}

// The removal counters move by the runs and step sessions removed, under reason age. Serial: the series are
// process-wide.
func TestPurgeFinishedRuns_CountsWhatItRemoved(t *testing.T) {
	runs := `marotte_retention_removed_total{kind="run",reason="age"}`
	steps := `marotte_retention_removed_total{kind="step_session",reason="age"}`
	runsBefore, stepsBefore := testsupport.MetricValue(t, runs), testsupport.MetricValue(t, steps)
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1", "sess_s2"}})
	d.write(t, diskRun{id: "wf_2", status: "aborted", parent: "sess_host", ended: daysAgo(9), steps: []string{"sess_s3"}})

	d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	if got := testsupport.MetricValue(t, runs) - runsBefore; got != 2 {
		t.Errorf("%s moved by %v, want 2", runs, got)
	}
	if got := testsupport.MetricValue(t, steps) - stepsBefore; got != 3 {
		t.Errorf("%s moved by %v, want 3", steps, got)
	}
}
