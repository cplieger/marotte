package agent

import (
	"context"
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

// Every lane delivers its own copy of a broadcast, so a repeat announces nothing, a lane running behind cannot bring
// back a build that already ended, and a store change shows once its pull answers.
func TestCodeIndexStatus_KeepsTheLatestPerRootAndBroadcasts(t *testing.T) {
	fastCodeIndexPull(t, 10*time.Millisecond)
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	serveCodeIndexPasses(t, h, &codeIndexPasses{replay: func() []string { return []string{indexReady, indexOtherRoot} }})
	for _, f := range []string{indexBuildingParse, indexReady, indexReady, indexBuildingParse, indexOtherRoot} {
		h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(f))
	}
	waitFor(t, func() bool {
		st := codeIndexView(t, h).Statuses
		return len(st) == 2 && st[1].Store.State == "ready"
	})

	v := codeIndexView(t, h)
	if v.Root != "/tmp/work" {
		t.Errorf("root = %q, want the work dir /tmp/work", v.Root)
	}
	if len(v.Statuses) != 2 {
		t.Fatalf("statuses = %+v, want one per root", v.Statuses)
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
		t.Errorf("work dir build = %+v, want b1 succeeded at save", work.Build)
	}
	if n := len(eventsOfType(h, marotte.EventCodeIndexStatus)); n != 3 {
		t.Errorf("code_index_status events = %d, want 3: building, the other root, the ended build with its pulled store", n)
	}
}

// 3.10.3 reports a built index whose files changed as stale with why, under the build that made it, which has ended;
// the pulled store shows with its reason made safe to display.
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
	for _, f := range []string{indexReady, stale(3, `"files-changed"`), stale(3, `"files-changed"`), stale(4, `"files-changed\u001b[31m"`)} {
		h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(f))
	}
	waitFor(t, func() bool { st := codeIndexView(t, h).Statuses; return len(st) == 1 && st[0].Store.State == "stale" })
	v := codeIndexView(t, h)
	if len(v.Statuses) != 1 {
		t.Fatalf("statuses = %+v, want one", v.Statuses)
	}
	st := v.Statuses[0].Store
	want := marotte.CodeIndexStaleness{Reason: codeIndexText("files-changed\x1b[31m"), Edited: 4, Added: 1}
	if st.State != "stale" || st.Summary == nil || st.Summary.Files != 1234 || st.Staleness == nil || *st.Staleness != want {
		t.Errorf("store = %+v (staleness %+v), want stale with 1234 files and %+v", st, st.Staleness, want)
	}
	if n := len(eventsOfType(h, marotte.EventCodeIndexStatus)); n != 2 {
		t.Errorf("code_index_status events = %d, want 2: ready, then the pulled stale store", n)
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

// The three ways a merge of pushed stores went back to an older one: a store value that recurs in KAS's sequence
// (an edit and its undo), an order that forgot its history after 64 stores, and two observer passes sharing one lane.
// No pushed store writes the line now, whichever lane or session it arrives on; only the latest pull's own session
// does, so each case keeps the pulled store by construction.
func TestCodeIndexStatus_OnlyThePullWritesTheStore(t *testing.T) {
	pushes := func(c *codeIndexStatuses, session marotte.SessionID, sts ...*marotte.CodeIndexStatusPayload) {
		t.Helper()
		for _, st := range sts {
			changed, dirty := c.set(&codeIndexFrameIn{gen: 1, session: session, st: *st})
			want := !codeIndexStoreEqual(&c.view()[0].Store, &st.Store)
			if changed || dirty != want {
				t.Errorf("push on %s of %s %+v: set = (%v, %v), want (false, %v)", session, st.Store.State, st.Store.Staleness, changed, dirty, want)
			}
		}
	}
	pulled := func(c *codeIndexStatuses, session marotte.SessionID, st *marotte.CodeIndexStatusPayload) {
		t.Helper()
		c.pull.running, c.pull.session = true, session
		if changed, dirty := c.set(&codeIndexFrameIn{gen: 1, session: session, st: *st}); dirty || !changed {
			t.Errorf("the pull's answer on %s: set = (%v, %v), want (true, false)", session, changed, dirty)
		}
		c.pull.running, c.pull.session = false, ""
	}
	wantShown := func(c *codeIndexStatuses, want *marotte.CodeIndexStatusPayload) {
		t.Helper()
		if got := c.view()[0].Store; !codeIndexStoreEqual(&got, &want.Store) {
			t.Errorf("shown store = %+v (staleness %+v), want %+v (staleness %+v)", got, got.Staleness, want.Store, want.Store.Staleness)
		}
	}
	t.Run("a recurring store value", func(t *testing.T) {
		var c codeIndexStatuses
		c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *codeIndexReadyStatus()})
		pulled(&c, "sess_p1", codeIndexStaleStatus(3))
		pushes(&c, "sess_a", codeIndexReadyStatus(), codeIndexStaleStatus(3), codeIndexReadyStatus())
		pushes(&c, "sess_b", codeIndexStaleStatus(3), codeIndexReadyStatus())
		wantShown(&c, codeIndexStaleStatus(3))
	})
	t.Run("past 64 stores", func(t *testing.T) {
		var c codeIndexStatuses
		c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *codeIndexReadyStatus()})
		for n := range 100 {
			pushes(&c, "sess_a", codeIndexStaleStatus(n+1))
		}
		pulled(&c, "sess_p1", codeIndexStaleStatus(100))
		pushes(&c, "sess_b", codeIndexReadyStatus(), codeIndexStaleStatus(50))
		wantShown(&c, codeIndexStaleStatus(100))
	})
	t.Run("two passes on one lane", func(t *testing.T) {
		var c codeIndexStatuses
		c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *codeIndexReadyStatus()})
		pulled(&c, "sess_p2", codeIndexStaleStatus(4))
		pushes(&c, "sess_p1", codeIndexStaleStatus(3))
		pushes(&c, "", codeIndexReadyStatus())
		wantShown(&c, codeIndexStaleStatus(4))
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
	replay  func() []string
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

// A pushed store change opens one pull at once; changes during it queue exactly one more, which waits out the gap
// after the first ends; and the line shows each pull's answer.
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
	h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(indexReady))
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

// KAS can write a pass's replay before the door returns, so its frames are held until the pass names its session:
// the pass's own are its answer, and another session's whose store differed reads again on the next pass.
func TestCodeIndexPull_BindsTheReplayHeldBeforeTheDoorReturned(t *testing.T) {
	var c codeIndexStatuses
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *codeIndexReadyStatus()})
	c.pull.running, c.pull.waiting = true, map[string]bool{"/tmp/work": true}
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
	if !c.pull.dirty["/tmp/work"] {
		t.Error("sess_b's differing store did not mark the root for the next pass")
	}
	if c.pull.answer != nil || len(c.pull.waiting) != 0 {
		t.Error("the bound answer did not wake the pass")
	}
}

// One pass reads every dirty root: two roots dirtied together cost one session/new, which opens on both, and a root
// the replay leaves out shows its status as unknown rather than its last store, logged once.
func TestCodeIndexPull_OnePassReadsEveryRoot(t *testing.T) {
	fastCodeIndexPull(t, 200*time.Millisecond)
	codeIndexAnswerWait = 300 * time.Millisecond
	logs := captureLogs(t)
	h, _, _ := newTestHubIn("/tmp/work/")
	t.Cleanup(func() { shutdownHub(t, h) })
	other := func(state string) string {
		return `{"sessionId":"sess_a","workspaceRoot":"/srv/other","store":{"state":"` + state + `"}}`
	}
	gone := `{"sessionId":"sess_a","workspaceRoot":"/srv/gone","store":{"state":"none"}}`
	cp := &codeIndexPasses{hold: make(chan struct{}), replay: func() []string { return []string{indexReady, other("ready")} }}
	serveCodeIndexPasses(t, h, cp)
	// The gap counts from a pass that just ended, so every root below is dirty before the pass starts.
	h.codeIndex.mu.Lock()
	h.codeIndex.pull.ended = time.Now()
	h.codeIndex.mu.Unlock()
	for _, f := range []string{indexBuildingParse, other("none"), gone} {
		h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(f))
	}
	for _, f := range []string{indexReady, other("ready"), strings.Replace(gone, "none", "ready", 1)} {
		h.translateACPEvent("c2", h.originOf("c2"), indexStatusFrame(f))
	}
	waitFor(t, func() bool { return cp.count() == 1 })
	close(cp.hold)
	waitFor(t, func() bool {
		v := codeIndexView(t, h).Statuses
		return len(v) == 3 && v[0].Store.State == codeIndexStoreUnknown
	})
	time.Sleep(3 * codeIndexPullGap)
	if n := cp.count(); n != 1 {
		t.Errorf("observer passes = %d, want one for the three roots", n)
	}
	v := codeIndexView(t, h).Statuses
	if v[1].WorkspaceRoot != "/srv/other" || v[1].Store.State != "ready" || v[2].Store.State != "ready" {
		t.Errorf("statuses = %+v, want /srv/other and the work dir read ready", v)
	}
	cp.mu.Lock()
	dirs := cp.bridges[0].lastSessionOpts().AdditionalDirectories
	cp.mu.Unlock()
	if !slices.Contains(dirs, "/srv/gone") || !slices.Contains(dirs, "/srv/other") || slices.Contains(dirs, "/tmp/work") {
		t.Errorf("the pass opened on %v, want every shown folder but the work dir", dirs)
	}
	h.translateACPEvent("c2", h.originOf("c2"), indexStatusFrame(gone))
	waitFor(t, func() bool { return cp.count() == 2 })
	time.Sleep(2 * codeIndexAnswerWait)
	if n := strings.Count(logs.String(), "did not report the folder"); n != 1 {
		t.Errorf("missing-folder warnings = %d, want 1 for /srv/gone across two passes", n)
	}
}

// A push that ends a build carries a store only the pull may write, so the line keeps the running build until the
// answer and then switches build and store together: no "No index yet" after a first build succeeds.
func TestCodeIndexPull_AnEndedBuildWaitsForItsStore(t *testing.T) {
	var c codeIndexStatuses
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *codeIndexBuildStatus("b1", "running", "scan")})
	ended := codeIndexReadyStatus()
	if changed, dirty := c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *ended}); changed || !dirty {
		t.Errorf("the ending push: set = (%v, %v), want (false, true)", changed, dirty)
	}
	if v := c.view()[0]; v.Build.State != "running" || v.Store.State != "none" {
		t.Errorf("shown before the answer = %s with %s, want the running build with the old store", v.Build.State, v.Store.State)
	}
	c.pull.running, c.pull.session = true, "sess_pass"
	c.set(&codeIndexFrameIn{gen: 1, session: "sess_pass", st: *ended})
	if v := c.view()[0]; v.Build.State != "succeeded" || v.Store.State != "ready" {
		t.Errorf("shown after the answer = %s with %s, want the ended build with its ready store", v.Build.State, v.Store.State)
	}
}

// staleFrame is an indexStatus frame for /tmp/work whose store build b1 made is stale with edited files.
func staleFrame(edited int) string {
	return `{"sessionId":"sess_a","workspaceRoot":"/tmp/work","store":{"state":"stale","summary":{"files":1234,"functions":5678},` +
		`"staleness":{"reason":"files-changed","edited":` + strconv.Itoa(edited) + `,"added":1,"deleted":0,"paths":["a.go"]}},` +
		`"build":{"buildId":"b1","analysisScope":"structural-only","state":"succeeded","message":"The code index was built."}}`
}

// codeIndexBuildStatus is a /tmp/work status carrying one build at progress line msg.
func codeIndexBuildStatus(id, state, msg string) *marotte.CodeIndexStatusPayload {
	return &marotte.CodeIndexStatusPayload{
		WorkspaceRoot: "/tmp/work", Store: marotte.CodeIndexStore{State: "none"},
		Build: &marotte.CodeIndexBuild{BuildID: id, State: state, Message: msg},
	}
}

// codeIndexStoreStatus is a /tmp/work status carrying no build, which KAS sends while its process has none.
func codeIndexStoreStatus() *marotte.CodeIndexStatusPayload {
	return &marotte.CodeIndexStatusPayload{WorkspaceRoot: "/tmp/work", Store: marotte.CodeIndexStore{State: "ready"}}
}

func codeIndexFrameText(f *marotte.CodeIndexStatusPayload) string {
	if f.Build == nil {
		return "no build"
	}
	return f.Build.BuildID + " " + f.Build.State + " " + f.Build.Message
}

// codeIndexFrame is one frame and the startedAt KAS sent with its build, zero when it sent none.
type codeIndexFrame struct {
	started time.Time
	st      *marotte.CodeIndexStatusPayload
}

func unstarted(st *marotte.CodeIndexStatusPayload) codeIndexFrame { return codeIndexFrame{st: st} }

// Every lane delivers its own copy of KAS's ordered sequence, so a lagging lane's copy of an ended build, of an
// earlier state of the shown one, or of a build that started before the shown one is refused, and the view converges
// on the latest build whichever lane's copy marotte saw first.
func TestCodeIndexStatus_RefusesAnEarlierStateAndAnEndedBuild(t *testing.T) {
	t1 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	at := func(when time.Time, st *marotte.CodeIndexStatusPayload) codeIndexFrame {
		return codeIndexFrame{started: when, st: st}
	}
	for _, tc := range []struct {
		name   string
		frames []codeIndexFrame
		want   []bool
		shown  *marotte.CodeIndexBuild
	}{{
		name: "late same-build state",
		frames: []codeIndexFrame{
			unstarted(codeIndexBuildStatus("b1", "queued", "")), at(t1, codeIndexBuildStatus("b1", "running", "listing files")),
			unstarted(codeIndexBuildStatus("b1", "queued", "")), at(t1, codeIndexBuildStatus("b1", "running", "analyzing")),
			at(t1, codeIndexBuildStatus("b1", "succeeded", "built")), at(t1, codeIndexBuildStatus("b1", "running", "analyzing")),
		},
		want:  []bool{true, true, false, true, true, false},
		shown: codeIndexBuildStatus("b1", "succeeded", "built").Build,
	}, {
		name: "late older build",
		frames: []codeIndexFrame{
			at(t1, codeIndexBuildStatus("b1", "running", "parse")), at(t1, codeIndexBuildStatus("b1", "succeeded", "save")),
			unstarted(codeIndexBuildStatus("b2", "queued", "")),
			at(t1, codeIndexBuildStatus("b1", "succeeded", "save")), at(t1, codeIndexBuildStatus("b1", "running", "save")),
			at(t2, codeIndexBuildStatus("b2", "running", "scan")),
		},
		want:  []bool{true, true, true, false, false, true},
		shown: codeIndexBuildStatus("b2", "running", "scan").Build,
	}, {
		name: "newer build seen first",
		frames: []codeIndexFrame{
			unstarted(codeIndexBuildStatus("b2", "queued", "")), at(t1, codeIndexBuildStatus("b1", "running", "parse")),
			at(t1, codeIndexBuildStatus("b1", "failed", "parse")), at(t2, codeIndexBuildStatus("b2", "running", "scan")),
			at(t2, codeIndexBuildStatus("b2", "succeeded", "save")),
		},
		want:  []bool{true, true, true, true, true},
		shown: codeIndexBuildStatus("b2", "succeeded", "save").Build,
	}, {
		name: "newer build ended before a lagging lane's older build",
		frames: []codeIndexFrame{
			at(t2, codeIndexBuildStatus("b2", "succeeded", "save")), at(t1, codeIndexBuildStatus("b1", "running", "parse")),
			at(t1, codeIndexBuildStatus("b1", "succeeded", "save")), at(t2, codeIndexBuildStatus("b2", "running", "scan")),
			at(t2, codeIndexBuildStatus("b2", "succeeded", "save")),
		},
		want:  []bool{true, false, false, false, false},
		shown: codeIndexBuildStatus("b2", "succeeded", "save").Build,
	}, {
		name: "ended build stays ended",
		frames: []codeIndexFrame{
			at(t1, codeIndexBuildStatus("b1", "running", "save")), at(t1, codeIndexBuildStatus("b1", "canceled", "save")),
			at(t1, codeIndexBuildStatus("b1", "running", "save")),
		},
		want:  []bool{true, true, false},
		shown: codeIndexBuildStatus("b1", "canceled", "save").Build,
	}, {
		name: "build-less frame after a finished build",
		frames: []codeIndexFrame{
			at(t1, codeIndexBuildStatus("b1", "succeeded", "save")), unstarted(codeIndexStoreStatus()),
		},
		want:  []bool{true, false},
		shown: codeIndexBuildStatus("b1", "succeeded", "save").Build,
	}, {
		name: "build-less frame while a build runs",
		frames: []codeIndexFrame{
			at(t2, codeIndexBuildStatus("b2", "running", "scan")), unstarted(codeIndexStoreStatus()),
			at(t2, codeIndexBuildStatus("b2", "succeeded", "save")), unstarted(codeIndexStoreStatus()),
		},
		want:  []bool{true, false, true, false},
		shown: codeIndexBuildStatus("b2", "succeeded", "save").Build,
	}} {
		t.Run(tc.name, func(t *testing.T) {
			var c codeIndexStatuses
			for i, f := range tc.frames {
				if got, _ := c.set(&codeIndexFrameIn{gen: 1, session: "sess_a", st: *f.st, started: f.started}); got != tc.want[i] {
					t.Errorf("set(frame %d: %s) = %v, want %v", i, codeIndexFrameText(f.st), got, tc.want[i])
				}
			}
			v := c.view()
			if len(v) != 1 {
				t.Fatalf("view = %+v, want one root", v)
			}
			if got := v[0].Build; (got == nil) != (tc.shown == nil) || (got != nil && *got != *tc.shown) {
				t.Errorf("shown build = %+v, want %+v", got, tc.shown)
			}
		})
	}
}

// KAS's startedAt orders two builds on the wire, so a lagging lane's older build cannot replace a newer one.
func TestCodeIndexStatus_OrdersBuildsByTheirStartedAt(t *testing.T) {
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	for _, f := range []string{
		`{"workspaceRoot":"/tmp/work","store":{"state":"ready"},"build":{"buildId":"b2","state":"succeeded","startedAt":"2026-11-19T10:01:00.000Z"}}`,
		`{"workspaceRoot":"/tmp/work","store":{"state":"none"},"build":{"buildId":"b1","state":"running","startedAt":"2026-11-19T10:00:00.000Z"}}`,
	} {
		h.translateACPEvent("c1", h.originOf("c1"), indexStatusFrame(f))
	}
	if v := codeIndexView(t, h); len(v.Statuses) != 1 || v.Statuses[0].Build == nil || v.Statuses[0].Build.BuildID != "b2" {
		t.Errorf("statuses = %+v, want b2, the later-started build", v.Statuses)
	}
}

// An engine that ended mid-build takes its in-memory status with it, so the next engine's build-less replay shows, and
// a status of the ended engine a lane still held is refused.
func TestCodeIndexStatus_RetireLetsTheNextEngineReplayShow(t *testing.T) {
	var c codeIndexStatuses
	c.set(&codeIndexFrameIn{gen: 1, st: *codeIndexBuildStatus("b1", "running", "scan")})
	c.retire(2)
	if changed, _ := c.set(&codeIndexFrameIn{gen: 1, st: *codeIndexBuildStatus("b1", "running", "index")}); changed {
		t.Error("set(generation 1) after generation 1 was retired = true, want the ended engine's status refused")
	}
	if changed, _ := c.set(&codeIndexFrameIn{gen: 2, st: *codeIndexStoreStatus()}); !changed {
		t.Error("set(no build) from generation 2 after the retirement = false, want true")
	}
	if v := c.view(); len(v) != 1 || v[0].Build != nil || v[0].Store.State != "ready" {
		t.Errorf("view = %+v, want the ready store with no build", v)
	}
}

func TestCodeIndexStatus_ArrivesFromARunHostSession(t *testing.T) {
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })

	h.dispatch(t.Context(), marotte.RunHostChatID("wf_1"), br, indexStatusFrame(indexBuildingParse))

	v := codeIndexView(t, h)
	if len(v.Statuses) != 1 || v.Statuses[0].Build == nil || v.Statuses[0].Build.State != "running" {
		t.Errorf("statuses = %+v, want the run host session's building status", v.Statuses)
	}
}

// A build started from Settings reports through the observer pass that started it.
func TestCodeIndexStatus_ArrivesFromAnObserverPass(t *testing.T) {
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	o := oneObserver(t, h)

	err := h.observe(t.Context(), func(context.Context, engineSession) error {
		o.deliver(indexStatusFrame(indexBuildingParse))
		for deadline := time.Now().Add(5 * time.Second); len(codeIndexView(t, h).Statuses) == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				return errors.New("the observer's indexStatus was not kept within 5s")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := codeIndexView(t, h); len(v.Statuses) != 1 || v.Statuses[0].Build == nil || v.Statuses[0].Build.State != "running" {
		t.Errorf("statuses = %+v, want the observer pass's building status", v.Statuses)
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
