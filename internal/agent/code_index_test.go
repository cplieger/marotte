package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// Frames in the shape KAS's CodeIndexStatusReporter sends (notification, storeStatus, buildStatus).
const (
	indexBuildingParse = `{"sessionId":"sess_a","workspaceRoot":"/tmp/work","store":{"state":"none"},` +
		`"build":{"buildId":"b1","analysisScope":"structural-only","state":"running","message":"reading 120 files"}}`
	indexReady = `{"sessionId":"sess_a","workspaceRoot":"/tmp/work","store":{"state":"ready","analysisScope":"structural-only",` +
		`"summary":{"files":1234,"functions":5678}},"build":{"buildId":"b1","analysisScope":"structural-only","state":"succeeded","message":"The code index was built."}}`
	indexOtherRoot = `{"sessionId":"sess_b","workspaceRoot":"/srv/other","store":{"state":"none"}}`
)

func indexStatusFrame(params string) *marotte.RPCResponse {
	return &marotte.RPCResponse{Method: methodKiroCodeIndexStatus, Params: json.RawMessage(params)}
}

func codeIndexView(t *testing.T, h *Runtime) marotte.CodeIndexView {
	t.Helper()
	rec := httptest.NewRecorder()
	h.handleCodeIndex(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/code-index", http.NoBody))
	var v marotte.CodeIndexView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("GET /api/code-index = %d %q: %v", rec.Code, rec.Body.String(), err)
	}
	return v
}

// A push marks its root and writes nothing; the pull's answer writes build and store together, and a push held during
// the pass that equals its answer reads nothing again.
func TestCodeIndexStatus_ShowsThePullsAnswer(t *testing.T) {
	fastCodeIndexPull(t, 10*time.Millisecond)
	// The pass must end on its answers, never on a stalled worker's answer timeout, which marks a second pass.
	codeIndexAnswerWait = time.Minute
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	cp := &codeIndexPasses{
		opening: make(chan struct{}), hold: make(chan struct{}),
		// /srv/other first: the pass reads /tmp/work alone and wakes on its answer, so a held push for /srv/other
		// is compared with that root's answer only once the answer is in.
		replay: func() []string { return []string{indexOtherRoot, indexReady} },
	}
	serveCodeIndexPasses(t, h, cp)
	defer func() {
		for _, gate := range []chan struct{}{cp.opening, cp.hold} {
			select {
			case <-gate:
			default:
				close(gate)
			}
		}
	}()
	// The first push opens a pass for /tmp/work; the other two arrive while it runs, before it names its session, so
	// they are held for it. A push after that, differing from the status shown then, marks the next pass
	// (TestCodeIndexPull_APushAfterTheBindMarksTheNextPass).
	h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(indexReady))
	waitFor(t, func() bool { return cp.count() == 1 })
	for _, f := range []string{indexReady, indexOtherRoot} {
		h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(f))
	}
	close(cp.opening)
	close(cp.hold)
	waitFor(t, func() bool { return len(codeIndexView(t, h).Statuses) == 2 })
	waitFor(t, func() bool { return len(eventsOfType(h, marotte.EventCodeIndexStatus)) == 2 })

	v := codeIndexView(t, h)
	if v.Root != "/tmp/work" {
		t.Errorf("root = %q, want the work dir /tmp/work", v.Root)
	}
	if other := v.Statuses[0]; other.WorkspaceRoot != "/srv/other" || other.Store.State != "none" || other.Build != nil {
		t.Errorf("first status = %+v, want /srv/other with no index and no build", other)
	}
	work := v.Statuses[1]
	if work.WorkspaceRoot != "/tmp/work" || work.Store.State != "ready" || work.Store.Summary == nil ||
		*work.Store.Summary != (marotte.CodeIndexSummary{Files: 1234, Functions: 5678}) {
		t.Errorf("work dir status = %+v, want ready with 1234 files and 5678 functions", work)
	}
	if b := work.Build; b == nil || b.BuildID != "b1" || b.State != "succeeded" || b.Message != "The code index was built." {
		t.Errorf("work dir build = %+v, want b1 succeeded", work.Build)
	}
	time.Sleep(5 * codeIndexPullGap)
	if n := cp.count(); n != 1 {
		t.Errorf("observer passes = %d, want 1: pushes held during the pass that equal its answer mark nothing", n)
	}
	if n := len(eventsOfType(h, marotte.EventCodeIndexStatus)); n != 2 {
		t.Errorf("code_index_status events = %d, want 2: one per root, from the answer", n)
	}
}

// 3.10.3 reports a built index whose files changed as stale with why; the pulled status shows with its reason made
// safe to display.
func TestCodeIndexStatus_KeepsAStaleIndexsReason(t *testing.T) {
	fastCodeIndexPull(t, 10*time.Millisecond)
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	stale := func(edited int, reason string) string {
		return `{"sessionId":"sess_a","workspaceRoot":"/tmp/work","store":{"state":"stale","summary":{"files":1234,"functions":5678},` +
			`"staleness":{"reason":` + reason + `,"edited":` + strconv.Itoa(edited) + `,"added":1,"deleted":0,"paths":["a.go"]}},` +
			`"build":{"buildId":"b1","analysisScope":"structural-only","state":"succeeded","message":"The code index was built."}}`
	}
	serveCodeIndexPasses(t, h, &codeIndexPasses{replay: func() []string { return []string{stale(4, `"files-changed\u001b[31m"`)} }})
	for _, f := range []string{indexReady, stale(3, `"files-changed"`), stale(4, `"files-changed\u001b[31m"`)} {
		h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(f))
	}
	waitFor(t, func() bool { st := codeIndexView(t, h).Statuses; return len(st) == 1 && st[0].Store.State == "stale" })
	st := codeIndexView(t, h).Statuses[0].Store
	want := marotte.CodeIndexStaleness{Reason: codeIndexText("files-changed\x1b[31m"), Edited: 4, Added: 1}
	if st.Summary == nil || st.Summary.Files != 1234 || st.Staleness == nil || *st.Staleness != want {
		t.Errorf("store = %+v (staleness %+v), want stale with 1234 files and %+v", st, st.Staleness, want)
	}
}

// codeIndexStaleStatus is a /tmp/work status whose store build b1 made is stale with edited files.
func codeIndexStaleStatus(edited int) *marotte.CodeIndexStatusPayload {
	st := codeIndexBuildStatus("b1", "succeeded", "built")
	st.Store = marotte.CodeIndexStore{
		State: "stale", Summary: &marotte.CodeIndexSummary{Files: 10, Functions: 20},
		Staleness: &marotte.CodeIndexStaleness{Reason: "files-changed", Edited: edited},
	}
	return st
}

// codeIndexReadyStatus is a /tmp/work status whose store build b1 made is ready.
func codeIndexReadyStatus() *marotte.CodeIndexStatusPayload {
	st := codeIndexBuildStatus("b1", "succeeded", "built")
	st.Store = marotte.CodeIndexStore{State: "ready", Summary: &marotte.CodeIndexSummary{Files: 10, Functions: 20}}
	return st
}

// codeIndexBuildStatus is a /tmp/work status carrying one build at progress line msg.
func codeIndexBuildStatus(id, state, msg string) *marotte.CodeIndexStatusPayload {
	return &marotte.CodeIndexStatusPayload{
		WorkspaceRoot: "/tmp/work", Store: marotte.CodeIndexStore{State: "none"},
		Build: &marotte.CodeIndexBuild{BuildID: id, State: state, Message: msg},
	}
}

// answerWith runs one pull of /tmp/work on session whose answer is st, and stops it.
func answerWith(t *testing.T, c *codeIndexStatuses, session marotte.SessionID, st *marotte.CodeIndexStatusPayload) {
	t.Helper()
	c.pull.running, c.pull.session, c.pull.waiting = true, session, map[string]bool{st.WorkspaceRoot: true}
	if changed, dirty := c.set(&codeIndexFrameIn{gen: 1, session: session, st: *st}); dirty {
		t.Errorf("the answer on %s: set = (%v, %v), want no dirty mark", session, changed, dirty)
	}
	c.pull.running, c.pull.session, c.pull.dirty = false, "", nil
}

// The ways a merge of pushed statuses went back to an older one: a value that recurs in KAS's sequence (an edit and
// its undo), an order that forgot its history after 64 stores, two observer passes on one lane, and a push that
// ends a build ahead of its store. No push writes the line, so each keeps the pulled status by construction.
func TestCodeIndexStatus_NoPushWritesTheLine(t *testing.T) {
	pushes := func(c *codeIndexStatuses, session marotte.SessionID, sts ...*marotte.CodeIndexStatusPayload) {
		t.Helper()
		for _, st := range sts {
			if changed, _ := c.set(&codeIndexFrameIn{gen: 1, session: session, st: *st}); changed {
				t.Errorf("a push on %s of %s changed the line", session, st.Store.State)
			}
		}
	}
	wantShown := func(c *codeIndexStatuses, want *marotte.CodeIndexStatusPayload) {
		t.Helper()
		if got := c.view()[0]; !codeIndexStatusEqual(&got, want) {
			t.Errorf("shown = %+v (build %+v, store %+v), want %+v", got, got.Build, got.Store, want)
		}
	}
	t.Run("a recurring store value", func(t *testing.T) {
		var c codeIndexStatuses
		answerWith(t, &c, "sess_p1", codeIndexStaleStatus(3))
		pushes(&c, "sess_a", codeIndexReadyStatus(), codeIndexStaleStatus(3), codeIndexReadyStatus())
		pushes(&c, "sess_b", codeIndexStaleStatus(3), codeIndexReadyStatus())
		wantShown(&c, codeIndexStaleStatus(3))
	})
	t.Run("past 64 stores", func(t *testing.T) {
		var c codeIndexStatuses
		answerWith(t, &c, "sess_p0", codeIndexReadyStatus())
		for n := range 100 {
			pushes(&c, "sess_a", codeIndexStaleStatus(n+1))
		}
		answerWith(t, &c, "sess_p1", codeIndexStaleStatus(100))
		pushes(&c, "sess_b", codeIndexReadyStatus(), codeIndexStaleStatus(50))
		wantShown(&c, codeIndexStaleStatus(100))
	})
	t.Run("two passes on one lane", func(t *testing.T) {
		var c codeIndexStatuses
		answerWith(t, &c, "sess_p2", codeIndexStaleStatus(4))
		pushes(&c, "sess_p1", codeIndexStaleStatus(3))
		pushes(&c, "", codeIndexReadyStatus())
		wantShown(&c, codeIndexStaleStatus(4))
	})
	t.Run("a build ended ahead of its store", func(t *testing.T) {
		var c codeIndexStatuses
		running := codeIndexBuildStatus("b1", "running", "scan")
		answerWith(t, &c, "sess_p1", running)
		pushes(&c, "sess_a", codeIndexReadyStatus())
		wantShown(&c, running)
		answerWith(t, &c, "sess_p2", codeIndexReadyStatus())
		wantShown(&c, codeIndexReadyStatus())
	})
}

// fastCodeIndexPull shortens the pull's gap and answer wait for one test.
func fastCodeIndexPull(t *testing.T, gap time.Duration) {
	t.Helper()
	oldGap, oldWait := codeIndexPullGap, codeIndexAnswerWait
	codeIndexPullGap, codeIndexAnswerWait = gap, 2*time.Second
	t.Cleanup(func() { codeIndexPullGap, codeIndexAnswerWait = oldGap, oldWait })
}

// codeIndexPasses serves each observer pass from a fresh fake whose door replays replay()'s frames on its own session,
// as KAS's replayCodeIndexStatus does, and records when each pass opened. hold, when set, parks every door until it
// is closed.
type codeIndexPasses struct {
	replay func() []string
	// opening, when set, keeps each counted pass from opening its session until the test closes it.
	opening chan struct{}
	hold    chan struct{}
	opened  []time.Time
	bridges []*fakeBridge
	mu      sync.Mutex
}

func (cp *codeIndexPasses) count() int {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return len(cp.opened)
}

// sessionOpts is what pass i (from 0) opened its session with, or nil until it has: a pass is counted before it
// opens its session.
func (cp *codeIndexPasses) sessionOpts(i int) *marotte.SessionOpts {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if i >= len(cp.bridges) {
		return nil
	}
	return cp.bridges[i].lastSessionOpts()
}

func serveCodeIndexPasses(t *testing.T, h *Runtime, cp *codeIndexPasses) {
	t.Helper()
	src := fakeSourceOf(t, h)
	n := 0
	src.setObserver(func() engineSession {
		cp.mu.Lock()
		n++
		cp.opened = append(cp.opened, time.Now())
		hold := cp.hold
		cp.mu.Unlock()
		if cp.opening != nil {
			<-cp.opening
		}
		b := newFakeBridge()
		b.account = &src.account
		b.sessionID = "sess_pass" + strconv.Itoa(n)
		cp.mu.Lock()
		cp.bridges = append(cp.bridges, b)
		cp.mu.Unlock()
		b.onStart = func() {
			if hold != nil {
				<-hold
			}
			for _, f := range cp.replay() {
				var p map[string]any
				if err := json.Unmarshal([]byte(f), &p); err != nil {
					t.Errorf("replay frame %s: %v", f, err)
					return
				}
				p["sessionId"] = b.sessionID
				raw, _ := json.Marshal(p)
				b.deliver(indexStatusFrame(string(raw)))
			}
		}
		return b
	})
}

// A push that differs opens one pull at once; pushes during it queue exactly one more, which waits out the gap after
// the first ends; and the line shows each pull's answer.
func TestCodeIndexPull_IsSingleFlightAndWaitsOutTheGap(t *testing.T) {
	const gap = 300 * time.Millisecond
	fastCodeIndexPull(t, gap)
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	var mu sync.Mutex
	answer := indexReady
	cp := &codeIndexPasses{hold: make(chan struct{}), replay: func() []string {
		mu.Lock()
		defer mu.Unlock()
		return []string{answer}
	}}
	serveCodeIndexPasses(t, h, cp)

	h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(indexBuildingParse))
	waitFor(t, func() bool { return cp.count() == 1 })
	for edited := range 3 {
		h.translateACPEvent("c2", h.originOf("c2"), indexStatusFrame(staleFrame(edited+1)))
	}
	mu.Lock()
	answer = staleFrame(3)
	mu.Unlock()
	close(cp.hold)
	waitFor(t, func() bool { return cp.count() == 2 })
	waitFor(t, func() bool {
		st := codeIndexView(t, h).Statuses
		return len(st) == 1 && st[0].Store.Staleness != nil && st[0].Store.Staleness.Edited == 3
	})
	time.Sleep(2 * gap)
	if n := cp.count(); n != 2 {
		t.Errorf("observer passes = %d, want 2: one for the first change, one for those during it", n)
	}
	cp.mu.Lock()
	between := cp.opened[1].Sub(cp.opened[0])
	cp.mu.Unlock()
	if between < gap {
		t.Errorf("second pass opened %v after the first, want at least the %v gap", between, gap)
	}
}

// staleFrame is an indexStatus frame for /tmp/work whose store build b1 made is stale with edited files.
func staleFrame(edited int) string {
	return `{"sessionId":"sess_a","workspaceRoot":"/tmp/work","store":{"state":"stale","summary":{"files":1234,"functions":5678},` +
		`"staleness":{"reason":"files-changed","edited":` + strconv.Itoa(edited) + `,"added":1,"deleted":0,"paths":["a.go"]}},` +
		`"build":{"buildId":"b1","analysisScope":"structural-only","state":"succeeded","message":"The code index was built."}}`
}

// A push that arrives once the pass has named its session is not that pass's answer and cannot be ordered against it,
// so when it differs from the status shown then, it marks its root for the next pass, even when it equals what the
// pass then answers.
func TestCodeIndexPull_APushAfterTheBindMarksTheNextPass(t *testing.T) {
	t.Parallel()
	var c codeIndexStatuses
	c.pull.running, c.pull.waiting = true, map[string]bool{"/tmp/work": true}
	c.pull.answer = make(chan struct{})
	c.bind("sess_pass")
	if _, dirty := c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *codeIndexReadyStatus()}); !dirty {
		t.Fatal("a push after the pass named its session marked nothing")
	}
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_pass", st: *codeIndexReadyStatus()})
	c.endPull(true)
	if !c.pull.dirty["/tmp/work"] {
		t.Errorf("roots for the next pass = %v, want /tmp/work: the push came after the pass named its session", c.pull.dirty)
	}
}

// KAS can write a pass's replay before the door returns, so its frames are held for that pass until it names its
// session: the pass's own are its answer, another session's that differs marks its root, and the pass wakes only
// once every root it reads has answered.
func TestCodeIndexPull_BindsTheReplayHeldBeforeTheDoorReturned(t *testing.T) {
	var c codeIndexStatuses
	answerWith(t, &c, "sess_p0", codeIndexReadyStatus())
	c.pull.running, c.pull.waiting = true, map[string]bool{"/tmp/work": true, "/srv/other": true}
	c.pull.answer = make(chan struct{})
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_pass", st: *codeIndexStaleStatus(3)})
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_b", st: *codeIndexStaleStatus(9)})
	if got := c.view()[0].Store.State; got != "ready" {
		t.Fatalf("store before the bind = %s, want ready: a held frame wrote it", got)
	}
	if changed := c.bind("sess_pass"); !slices.Equal(changed, []string{"/tmp/work"}) {
		t.Errorf("bind changed %v, want /tmp/work", changed)
	}
	if st := c.view()[0].Store; st.Staleness == nil || st.Staleness.Edited != 3 {
		t.Errorf("store after the bind = %+v, want the pass's own stale(3)", st)
	}
	if len(c.pull.pushed) != 1 {
		t.Errorf("pushes kept = %d, want sess_b's one", len(c.pull.pushed))
	}
	if c.pull.answer == nil || !c.pull.waiting["/srv/other"] {
		t.Error("the pass woke before /srv/other answered")
	}
	other := codeIndexReadyStatus()
	other.WorkspaceRoot = "/srv/other"
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_pass", st: *other})
	if c.pull.answer != nil || len(c.pull.waiting) != 0 {
		t.Error("the last root's answer did not wake the pass")
	}
	c.endPull(true)
	if !c.pull.dirty["/tmp/work"] {
		t.Error("sess_b's push, which differs from the answer, did not mark the root for the next pass")
	}
}

// A pass that never names its session leaves its held pushes unanswered: each that differs from what is shown
// marks its root for the next pass, a root outside the pass's own included, and none writes the line.
func TestCodeIndexPull_AnUnboundPassKeepsItsHeldPushes(t *testing.T) {
	var c codeIndexStatuses
	answerWith(t, &c, "sess_p0", codeIndexReadyStatus())
	other := codeIndexReadyStatus()
	other.WorkspaceRoot = "/srv/other"
	answerWith(t, &c, "sess_p0", other)
	c.pull.running, c.pull.waiting = true, map[string]bool{"/tmp/work": true}
	c.pull.answer = make(chan struct{})
	changedOther := codeIndexStaleStatus(5)
	changedOther.WorkspaceRoot = "/srv/other"
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_b", st: *changedOther})
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_b", st: *codeIndexReadyStatus()})
	c.endPull(false)
	if !c.pull.dirty["/srv/other"] {
		t.Error("the held push for /srv/other, which differs from its line, was dropped with the pass")
	}
	if !c.pull.dirty["/tmp/work"] {
		t.Error("the pass's own root was not left for the next pass")
	}
	if v := c.view(); v[0].Store.State != "ready" || v[1].Store.State != "ready" {
		t.Errorf("view = %+v, want no held push written", v)
	}
}

// A retired engine's dirty roots and miss counts go with it: the next engine's replay marks what it reports.
func TestCodeIndexStatus_RetireDropsThePullsMarks(t *testing.T) {
	var c codeIndexStatuses
	c.pull.mark("/srv/gone")
	c.pull.missed = map[string]int{"/srv/never": 1}
	c.retire(2)
	if len(c.pull.dirty) != 0 || len(c.pull.missed) != 0 {
		t.Errorf("dirty = %v, missed = %v after retire, want both empty", c.pull.dirty, c.pull.missed)
	}
}

// One pass reads every dirty root, opened on those roots: three roots dirtied together cost one session/new. A
// root the replay leaves out is read again, and only after two passes in a row that ran without it does its line say
// its status is unknown, logged once; a pass that failed counts no miss.
func TestCodeIndexPull_OnePassReadsEveryDirtyRoot(t *testing.T) {
	fastCodeIndexPull(t, 100*time.Millisecond)
	codeIndexAnswerWait = 200 * time.Millisecond
	logs := captureLogs(t)
	h, _, _ := newTestHubIn("/tmp/work/")
	t.Cleanup(func() { shutdownHub(t, h) })
	other := `{"sessionId":"sess_a","workspaceRoot":"/srv/other","store":{"state":"ready"}}`
	gone := `{"sessionId":"sess_a","workspaceRoot":"/srv/gone","store":{"state":"ready"}}`
	var mu sync.Mutex
	replay := []string{indexReady, other, gone}
	cp := &codeIndexPasses{hold: make(chan struct{}), replay: func() []string {
		mu.Lock()
		defer mu.Unlock()
		return replay
	}}
	serveCodeIndexPasses(t, h, cp)
	// The gap counts from a pass that just ended, so every root below is dirty before the pass starts.
	h.codeIndex.mu.Lock()
	h.codeIndex.pull.ended = time.Now()
	h.codeIndex.mu.Unlock()
	for _, f := range []string{indexReady, other, gone} {
		h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(f))
	}
	waitFor(t, func() bool { return cp.count() == 1 })
	close(cp.hold)
	waitFor(t, func() bool { return len(codeIndexView(t, h).Statuses) == 3 })
	dirs := cp.sessionOpts(0).AdditionalDirectories
	if !slices.Contains(dirs, "/srv/gone") || !slices.Contains(dirs, "/srv/other") || slices.Contains(dirs, "/tmp/work") {
		t.Errorf("the pass opened on %v, want the roots it read but the work dir", dirs)
	}

	mu.Lock()
	replay = []string{indexReady, other}
	mu.Unlock()
	h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(strings.Replace(gone, "ready", "stale", 1)))
	waitFor(t, func() bool { return cp.sessionOpts(1) != nil })
	dirs = cp.sessionOpts(1).AdditionalDirectories
	if !slices.Equal(dirs, []string{"/srv/gone"}) {
		t.Errorf("the second pass opened on %v, want only /srv/gone, the root it read", dirs)
	}
	waitFor(t, func() bool { return cp.count() == 3 })
	waitFor(t, func() bool { return codeIndexView(t, h).Statuses[0].Store.State == codeIndexStoreUnknown })
	time.Sleep(5 * codeIndexPullGap)
	if n := cp.count(); n != 3 {
		t.Errorf("observer passes = %d, want 3: the missing root stops being read once it shows unknown", n)
	}
	if n := strings.Count(logs.String(), "did not report the folder"); n != 1 {
		t.Errorf("missing-folder warnings = %d, want 1", n)
	}
	if v := codeIndexView(t, h).Statuses; v[1].Store.State != "ready" || v[2].Store.State != "ready" {
		t.Errorf("statuses = %+v, want /srv/other and the work dir still ready", v)
	}
}

// An engine that ended takes its in-memory statuses with it: a frame of the ended engine is refused, the next
// engine's answer shows, and a root it had stopped reporting counts its misses afresh.
func TestCodeIndexStatus_RetireLetsTheNextEngineShow(t *testing.T) {
	var c codeIndexStatuses
	answerWith(t, &c, "sess_p1", codeIndexBuildStatus("b1", "running", "scan"))
	c.pull.missed = map[string]int{"/tmp/work": codeIndexMissesUnknown}
	c.retire(2)
	if changed, dirty := c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *codeIndexReadyStatus()}); changed || dirty {
		t.Error("a frame of generation 1 after its retirement was taken")
	}
	if len(c.view()) != 0 || c.pull.missed["/tmp/work"] != 0 {
		t.Errorf("view = %+v, misses = %v, want the retired root and its misses gone", c.view(), c.pull.missed)
	}
	c.pull.running, c.pull.session, c.pull.waiting = true, "sess_p2", map[string]bool{"/tmp/work": true}
	if changed, _ := c.set(&codeIndexFrameIn{gen: 2, session: "sess_p2", st: *codeIndexReadyStatus()}); !changed {
		t.Error("generation 2's answer after the retirement did not show")
	}
}

// A run host session's push reaches the pull like a chat's.
func TestCodeIndexStatus_ArrivesFromARunHostSession(t *testing.T) {
	fastCodeIndexPull(t, 10*time.Millisecond)
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	serveCodeIndexPasses(t, h, &codeIndexPasses{replay: func() []string { return []string{indexBuildingParse} }})

	h.dispatch(t.Context(), marotte.RunHostChatID("wf_1"), br, indexStatusFrame(indexBuildingParse))

	waitFor(t, func() bool {
		v := codeIndexView(t, h).Statuses
		return len(v) == 1 && v[0].Build != nil && v[0].Build.State == "running"
	})
}

// A pull pass consumes only its index statuses and the requests its door sends: its slash commands, opened on a
// wider folder set, never replace the workspace's.
func TestCodeIndexPull_PassReadsOnlyIndexStatuses(t *testing.T) {
	fastCodeIndexPull(t, 10*time.Millisecond)
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	commands := slashFrameOf(t, "from-the-pass")
	cp := &codeIndexPasses{replay: func() []string { return []string{indexReady} }}
	serveCodeIndexPasses(t, h, cp)
	src := fakeSourceOf(t, h)
	inner := src.observerFactory()
	src.setObserver(func() engineSession {
		s := inner()
		b := s.(*fakeBridge)
		b.noDoorSeeds = true
		replay := b.onStart
		b.onStart = func() {
			b.deliver(commands)
			replay()
		}
		return b
	})
	h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(indexReady))
	waitFor(t, func() bool { return len(codeIndexView(t, h).Statuses) == 1 })
	joinInflight(h)
	if names, _ := slashMenuOf(t, h, ""); slices.Contains(names, "from-the-pass") {
		t.Fatal("the pull pass's available_commands replaced the workspace's slash list")
	}
}

func postCodeIndex(t *testing.T, path, body string, handler func(http.ResponseWriter, *http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler(rec, req)
	return rec
}

func errorOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return out.Error
}

// Build sends no analysisScope, so kiro-cli's own default decides, and names the work dir as the one folder to build.
func TestCodeIndexBuild_CallsStartBuildOnAnObserverPass(t *testing.T) {
	t.Run("started", func(t *testing.T) {
		h, _, _ := newTestHubIn("/tmp/work/")
		t.Cleanup(func() { shutdownHub(t, h) })
		o := oneObserver(t, h)
		o.callResults = map[string]json.RawMessage{
			methodKiroCodeIndexStartBuild: json.RawMessage(`{"builds":[{"workspaceRoot":"/tmp/work","buildId":"b2","analysisScope":"structural-only","status":"started"}]}`),
		}

		rec := postCodeIndex(t, "/api/code-index/build", "", h.handleCodeIndexBuild)

		if rec.Code != http.StatusNoContent {
			t.Errorf("answer = %d %s, want 204", rec.Code, rec.Body.String())
		}
		p := o.paramsFor(methodKiroCodeIndexStartBuild)
		if p == nil {
			t.Fatalf("startBuild was not called on the observer; calls were %v", o.callLog())
		}
		if p[marotte.KeySessionID] != o.SessionID() {
			t.Errorf("sessionId = %v, want the observer's %q", p[marotte.KeySessionID], o.SessionID())
		}
		if _, ok := p["analysisScope"]; ok {
			t.Errorf("params = %v, want no analysisScope", p)
		}
		if roots, _ := json.Marshal(p["workspaceRoots"]); string(roots) != `["/tmp/work"]` {
			t.Errorf("workspaceRoots = %v, want [/tmp/work]", p["workspaceRoots"])
		}
	})
	t.Run("folder not started", func(t *testing.T) {
		h, _, _ := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		o := oneObserver(t, h)
		o.callResults = map[string]json.RawMessage{
			methodKiroCodeIndexStartBuild: json.RawMessage(`{"builds":[{"workspaceRoot":"/tmp/work","status":"failed","reason":"No supported source files."}]}`),
		}

		rec := postCodeIndex(t, "/api/code-index/build", "", h.handleCodeIndexBuild)

		if rec.Code != http.StatusConflict || errorOf(t, rec) != "No supported source files." {
			t.Errorf("answer = %d %s, want 409 with kiro-cli's reason", rec.Code, rec.Body.String())
		}
	})
	t.Run("refused by kiro-cli", func(t *testing.T) {
		h, _, _ := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		o := oneObserver(t, h)
		o.callRPCErrs = map[string]*marotte.RPCError{methodKiroCodeIndexStartBuild: {
			Code: -32000, Message: "The code index is not enabled.",
			Data: json.RawMessage(`{"errorType":"CodeIntelligenceNotEnabledError","retryErrorType":"CLIENT_ERROR"}`),
		}}

		rec := postCodeIndex(t, "/api/code-index/build", "", h.handleCodeIndexBuild)

		if rec.Code != http.StatusConflict || errorOf(t, rec) != "The code index is not enabled." {
			t.Errorf("answer = %d %s, want 409 with kiro-cli's message", rec.Code, rec.Body.String())
		}
	})
	t.Run("no answer", func(t *testing.T) {
		h, _, _ := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		o := oneObserver(t, h)
		o.callErrs = map[string]error{methodKiroCodeIndexStartBuild: errors.New("kas gone")}

		rec := postCodeIndex(t, "/api/code-index/build", "", h.handleCodeIndexBuild)

		if rec.Code != http.StatusBadGateway || errorOf(t, rec) != "kiro-cli did not start the build." {
			t.Errorf("answer = %d %s, want 502", rec.Code, rec.Body.String())
		}
	})
}

func TestCodeIndexCancel_PassesTheBuildID(t *testing.T) {
	for _, tc := range []struct {
		name, body, kas string
		want            int
		wantError       string
		called          bool
	}{
		{name: "canceled", body: `{"build_id":"b2"}`, kas: `{"status":"canceled"}`, want: http.StatusNoContent, called: true},
		{
			name: "nothing running", body: `{"build_id":"b2"}`, kas: `{"status":"not-running"}`, want: http.StatusConflict,
			wantError: "No index build is running.", called: true,
		},
		{name: "no build named", body: `{}`, want: http.StatusBadRequest, wantError: "build_id names the build to cancel."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _ := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			o := oneObserver(t, h)
			o.callResults = map[string]json.RawMessage{methodKiroCodeIndexCancelBuild: json.RawMessage(tc.kas)}

			rec := postCodeIndex(t, "/api/code-index/cancel", tc.body, h.handleCodeIndexCancel)

			if rec.Code != tc.want {
				t.Errorf("answer = %d %s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
			if tc.wantError != "" && errorOf(t, rec) != tc.wantError {
				t.Errorf("error = %q, want %q", errorOf(t, rec), tc.wantError)
			}
			if called := slices.Contains(o.callLog(), methodKiroCodeIndexCancelBuild); called != tc.called {
				t.Fatalf("cancelBuild called = %v, want %v; calls were %v", called, tc.called, o.callLog())
			}
			if tc.called && o.paramsFor(methodKiroCodeIndexCancelBuild)["buildId"] != "b2" {
				t.Errorf("params = %v, want buildId b2", o.paramsFor(methodKiroCodeIndexCancelBuild))
			}
		})
	}
}
