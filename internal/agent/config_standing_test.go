package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// standingReply is a getState answer holding one displaced agent read from each file in uris.
func standingReply(uris ...string) json.RawMessage {
	return standingReplyWithSkills(nil, uris...)
}

// standingReplyWithSkills is standingReply plus one active skill read from each SKILL.md in skills.
func standingReplyWithSkills(skills []string, uris ...string) json.RawMessage {
	items := make([]map[string]any, 0, len(uris))
	for _, uri := range uris {
		items = append(items, map[string]any{
			"layer":    "workspace",
			"standing": map[string]any{"kind": "displaced", "decidedBy": "user-local"},
			"readFrom": map[string]any{"uri": "file://" + uri},
			"value":    map[string]any{"name": "reviewer"},
		})
	}
	skillItems := make([]map[string]any, 0, len(skills))
	for _, uri := range skills {
		skillItems = append(skillItems, map[string]any{
			"layer":    "workspace",
			"standing": map[string]any{"kind": "active"},
			"readFrom": map[string]any{"uri": "file://" + uri},
		})
	}
	raw, _ := json.Marshal(map[string]any{
		"layers": []map[string]any{{"id": "user-local", "name": "Local Settings (~/.kiro)"}},
		"resources": []map[string]any{
			{"type": "agent", "items": items},
			{"type": "skill", "items": skillItems},
		},
	})
	return raw
}

// standingFixture is a configStanding whose fetch answers reply and records the roots it was asked for.
type standingFixture struct {
	c     *configStanding
	lt    *lifetime
	fail  error
	reply json.RawMessage
	// hold, when set, holds each fetch until it is closed.
	hold       chan struct{}
	broadcasts atomic.Int32
	fetches    atomic.Int32
	mu         sync.Mutex
}

func newStandingFixture(t *testing.T) *standingFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f := &standingFixture{lt: watchSettle(&lifetime{shutdownCtx: ctx, shutdownCancel: cancel, done: make(chan struct{})})}
	f.c = newConfigStanding(f.lt, "work/.kiro", func(context.Context) (json.RawMessage, error) {
		f.fetches.Add(1)
		f.mu.Lock()
		hold, fail, reply := f.hold, f.fail, f.reply
		f.mu.Unlock()
		if hold != nil {
			<-hold
		}
		if fail != nil {
			return nil, fail
		}
		return reply, nil
	}, func(context.Context) { f.broadcasts.Add(1) })
	t.Cleanup(func() { cancel(); settleInflight(f.lt) })
	return f
}

func (f *standingFixture) answer(raw json.RawMessage) {
	f.mu.Lock()
	f.reply = raw
	f.mu.Unlock()
}

func (f *standingFixture) refetch() {
	f.c.refetchSoon()
	settleInflight(f.lt)
}

// retryState reads the standing's armed retry, whether a read runs, and whether one is queued behind it.
func (f *standingFixture) retryState() (timer *time.Timer, running, again bool) {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	return f.c.retryTimer, f.c.running, f.c.again
}

// fireRetry fires a retry timer the test holds, now, and returns once its body has run, reporting whether the timer
// was still armed. Nothing else on f's inflight may return meanwhile.
func (f *standingFixture) fireRetry(timer *time.Timer) (armed bool) {
	n := finishedOn(f.lt)
	armed = timer.Reset(0)
	awaitFinished(f.lt, n+1)
	return armed
}

func TestConfigStanding_RefetchesOnPushAndBroadcastsOnChange(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	f.answer(standingReply("/work/.kiro/agents/reviewer.json"))
	f.refetch()
	if n := f.broadcasts.Load(); n != 1 {
		t.Fatalf("broadcasts after the first standing = %d, want 1", n)
	}
	f.refetch()
	if n := f.broadcasts.Load(); n != 1 {
		t.Errorf("broadcasts after an unchanged refetch = %d, want still 1", n)
	}
	f.answer(standingReply())
	f.refetch()
	if n := f.broadcasts.Load(); n != 2 {
		t.Errorf("broadcasts after the item became active = %d, want 2", n)
	}
	if got := f.c.response().Standing; len(got) != 0 {
		t.Errorf("standing = %+v, want none", got)
	}
}

// A rescan KAS announced publishes its read even when the loaded set is equal: a file edited and refused again is
// judged by the newer read_at, which an open page only fetches on the event.
func TestConfigStanding_AnAnnouncedRescanBroadcastsAnEqualRead(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	var tick atomic.Int64
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.c.now = func() time.Time { return base.Add(time.Duration(tick.Add(1)) * time.Second) }
	f.answer(standingReply())
	f.refetch()
	before := f.c.response().Loaded.ReadAt
	f.c.scanMoved()
	settleInflight(f.lt)
	if n := f.broadcasts.Load(); n != 2 {
		t.Errorf("broadcasts after an announced rescan with equal keys = %d, want 2", n)
	}
	if got := f.c.response().Loaded.ReadAt; !got.After(before) {
		t.Errorf("read_at = %v after the rescan, want later than %v", got, before)
	}
	f.refetch()
	if n := f.broadcasts.Load(); n != 2 {
		t.Errorf("broadcasts after an unannounced equal read = %d, want still 2", n)
	}
}

// A rescan whose read failed or did not decode is still owed: the next equal read publishes it.
func TestConfigStanding_AFailedReadKeepsTheAnnouncedRescan(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(*standingFixture){
		"a failed read": func(f *standingFixture) {
			f.mu.Lock()
			f.fail = errors.New("timed out")
			f.mu.Unlock()
		},
		"an undecodable read": func(f *standingFixture) { f.answer(json.RawMessage(`{}`)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newStandingFixture(t)
			f.answer(standingReply())
			f.refetch()
			fail(f)
			f.c.scanMoved()
			settleInflight(f.lt)
			if n := f.broadcasts.Load(); n != 1 {
				t.Fatalf("broadcasts after the failed read = %d, want still 1", n)
			}
			f.mu.Lock()
			f.fail = nil
			f.mu.Unlock()
			f.answer(standingReply())
			f.refetch()
			if n := f.broadcasts.Load(); n != 2 {
				t.Errorf("broadcasts after the next equal read = %d, want 2", n)
			}
		})
	}
}

// A rescan announced once, whose read fails, is retried by the service itself: no second announcement or page read
// is needed for the recovered read to publish, at a read_at later than the previous read's.
func TestConfigStanding_AFailedAnnouncedRescanRetriesUntilItLands(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	var tick atomic.Int64
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.c.now = func() time.Time { return base.Add(time.Duration(tick.Add(1)) * time.Second) }
	f.c.retryMin, f.c.retryMax = time.Millisecond, 4*time.Millisecond
	f.answer(standingReply())
	f.refetch()
	before := f.c.response().Loaded.ReadAt
	f.mu.Lock()
	f.fail = context.DeadlineExceeded
	f.mu.Unlock()

	f.c.scanMoved()
	deadline := time.Now().Add(5 * time.Second)
	for f.fetches.Load() < 4 {
		if time.Now().After(deadline) {
			t.Fatalf("fetches = %d after a failed announced read, want retries", f.fetches.Load())
		}
		time.Sleep(time.Millisecond)
	}
	f.mu.Lock()
	f.fail = nil
	f.mu.Unlock()
	for f.broadcasts.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the recovered read never published the announced rescan")
		}
		time.Sleep(time.Millisecond)
	}

	if got := f.c.response().Loaded.ReadAt; !got.After(before) {
		t.Errorf("read_at = %v after the rescan landed, want later than %v", got, before)
	}
	settleInflight(f.lt)
	if timer, running, _ := f.retryState(); timer != nil || running {
		t.Errorf("after the rescan landed: retry armed %v, read running %v; want neither, so the retries end",
			timer != nil, running)
	}
}

// A second failed read before the first's retry fires stops that retry, and a recovery stops the second: an outage
// keeps one retry chain, and a stopped retry whose body runs anyway claims nothing.
func TestConfigStanding_AFreshReadStopsTheRetryItSupersedes(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	f.c.retryMin, f.c.retryMax = time.Hour, time.Hour
	f.mu.Lock()
	f.fail = errors.New("timed out")
	f.mu.Unlock()
	f.c.scanMoved()
	settleInflight(f.lt)
	first, _, _ := f.retryState()
	if first == nil {
		t.Fatal("no retry armed after the first failed announced read")
	}
	f.c.scanMoved()
	settleInflight(f.lt)
	second, _, _ := f.retryState()
	if second == nil || second == first {
		t.Fatal("the second failed read did not arm its own retry")
	}
	if f.fireRetry(first) {
		t.Error("the first retry was still armed after the second failed read superseded it")
	}
	if timer, _, _ := f.retryState(); timer != second || f.fetches.Load() != 2 {
		t.Errorf("after the stopped first retry ran: fetches = %d, second retry still armed %v; want 2 and true",
			f.fetches.Load(), timer == second)
	}
	f.mu.Lock()
	f.fail = nil
	f.mu.Unlock()
	f.answer(standingReply())
	f.refetch()
	if f.fireRetry(second) {
		t.Error("the second retry was still armed after the recovery")
	}
	settleInflight(f.lt)
	timer, running, again := f.retryState()
	if n := f.fetches.Load(); n != 3 || timer != nil || running || again {
		t.Errorf("fetches = %d, retry armed %v, read running %v, queued %v after two failures, a recovery and both "+
			"stopped retries running; want 3 and none", n, timer != nil, running, again)
	}
}

// armFailedRescan leaves an announced rescan whose read failed with its retry armed an hour out, and returns that
// retry's timer; the next fetch is held until the returned release and then answers. The release also runs at
// cleanup, so a failed test never leaves the fixture's join on a held fetch.
func armFailedRescan(t *testing.T, f *standingFixture) (armed *time.Timer, release func()) {
	t.Helper()
	f.c.retryMin, f.c.retryMax = time.Hour, time.Hour
	f.mu.Lock()
	f.fail = errors.New("timed out")
	f.mu.Unlock()
	f.c.scanMoved()
	settleInflight(f.lt)
	armed, _, _ = f.retryState()
	if armed == nil {
		t.Fatal("no retry armed after a failed announced read")
	}
	hold := make(chan struct{})
	f.mu.Lock()
	f.fail, f.hold = nil, hold
	f.mu.Unlock()
	f.answer(standingReply())
	release = sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release)
	return armed, release
}

// waitFetches waits until the fixture has seen n fetches.
func waitFetches(t *testing.T, f *standingFixture, n int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for f.fetches.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("fetches = %d, want %d", f.fetches.Load(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// A read requested after the retry was armed retires it: the retry firing while that read runs claims nothing, so
// the outage ends with one read and no retry left.
func TestConfigStanding_ARetryFiringAfterAFreshReadClaimsNothing(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	armed, release := armFailedRescan(t, f)

	f.c.refetchSoon()
	waitFetches(t, f, 2)
	if f.fireRetry(armed) { // while the read it lost to is still held
		t.Error("the retry was still armed after a fresh read superseded it")
	}
	release()
	settleInflight(f.lt)

	timer, _, again := f.retryState()
	if n := f.fetches.Load(); n != 2 || timer != nil || again {
		t.Errorf("fetches = %d, retry armed %v, read queued %v; want 2 and neither", n, timer != nil, again)
	}
}

// A retry that fired claims its read before a read requested meanwhile, which queues behind it once.
func TestConfigStanding_AReadRequestedDuringAFiredRetryQueuesOnce(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	armed, release := armFailedRescan(t, f)

	if !f.fireRetry(armed) {
		t.Fatal("Setup: the armed retry was not armed")
	}
	waitFetches(t, f, 2)
	f.c.refetchSoon()
	f.c.refetchSoon()
	if _, running, again := f.retryState(); !running || !again || f.fetches.Load() != 2 {
		t.Errorf("two reads requested during the retry's held read: fetches = %d, running %v, queued %v; want 2, "+
			"true and true", f.fetches.Load(), running, again)
	}
	release()
	settleInflight(f.lt)

	timer, _, _ := f.retryState()
	if n := f.fetches.Load(); n != 3 || timer != nil {
		t.Errorf("fetches = %d, retry armed %v; want the retry's read, one queued read, and no retry", n, timer != nil)
	}
}

// A failed read with no announced rescan owes nothing, so it schedules no retry.
func TestConfigStanding_AFailedUnannouncedReadSchedulesNoRetry(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	f.mu.Lock()
	f.fail = errors.New("timed out")
	f.mu.Unlock()
	f.refetch()
	timer, running, _ := f.retryState()
	if n := f.fetches.Load(); n != 1 || timer != nil || running {
		t.Errorf("fetches = %d, retry armed %v, read running %v; want 1 and no retry", n, timer != nil, running)
	}
}

func TestConfigStanding_RootsAreWorkDirOnly(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	h.standing.refetch(t.Context())
	br.mu.Lock()
	p := br.lastParams[methodKiroConfigurationGet]
	br.mu.Unlock()
	roots, _ := json.Marshal(p["roots"])
	want, _ := json.Marshal([]string{h.lifecycle.workDir})
	if string(roots) != string(want) || p["observer"] != "workspace" {
		t.Errorf("getState params = %v, want a workspace observer of only the work dir %s", p, want)
	}
}

// Same-named agents in two repositories: the standing names the file it was read from, so only that row is badged.
func TestConfigStanding_AgentStandingJoinsOnlyItsOwnRow(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	f.answer(standingReply("/work/repo-a/.kiro/agents/reviewer.json"))
	f.refetch()
	got := f.c.response().Standing
	if len(got) != 1 || got[0].Key != "work/repo-a/.kiro/agents/reviewer.json" {
		t.Errorf("standing = %+v, want one row keyed by repo-a's file only", got)
	}
	for _, s := range got {
		if s.Key == "work/repo-b/.kiro/agents/reviewer.json" || s.Key == "reviewer" {
			t.Errorf("standing joined %q: an agent's standing joins its own file, never a name", s.Key)
		}
	}
}

// agentLoadErrorFrame is _kiro/customAgent/config_error for path.
func agentLoadErrorFrame(path string) *marotte.RPCResponse {
	params, _ := json.Marshal(map[string]any{"path": path, "reasonCode": "invalid_json", "error": "bad json"})
	return &marotte.RPCResponse{Method: methodV3CustomAgentConfigErr, Params: params}
}

func TestConfigStanding_AgentLoadErrorClearsWhenTheFileChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "reviewer.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newStandingFixture(t)
	f.c.noteAgentFrame(agentLoadErrorFrame(path))
	key := path[1:]
	if _, ok := f.c.response().LoadErrors[key]; !ok {
		t.Fatalf("load errors = %v, want %s", f.c.response().LoadErrors, key)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.c.response().LoadErrors[key]; ok {
		t.Error("the load error survived its file changing")
	}
}

func TestAgentLoadErrors_KeyIsTheDocsRowPath(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	f.c.lstat = func(string) (fs.FileInfo, error) { return nil, fs.ErrNotExist }
	f.c.noteAgentFrame(agentLoadErrorFrame("/work/repo/.kiro/agents/reviewer.json"))
	f.c.mu.Lock()
	_, ok := f.c.errors["work/repo/.kiro/agents/reviewer.json"]
	f.c.mu.Unlock()
	if !ok {
		t.Errorf("load errors = %v, want the key a Docs row's Path carries", f.c.errors)
	}
	f.c.noteAgentFrame(agentLoadErrorFrame("relative/reviewer.json"))
	f.c.mu.Lock()
	n := len(f.c.errors)
	f.c.mu.Unlock()
	if n != 1 {
		t.Errorf("load errors = %d after a relative path, want it dropped", n)
	}
}

func TestAgentLoadErrors_ClearOnlyTheChangedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := newStandingFixture(t)
	f.c.noteAgentFrame(agentLoadErrorFrame(a))
	f.c.noteAgentFrame(agentLoadErrorFrame(b))
	if err := os.WriteFile(a, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := slices.Sorted(func(yield func(string) bool) {
		for k := range f.c.response().LoadErrors {
			if !yield(k) {
				return
			}
		}
	})
	if !slices.Equal(got, []string{b[1:]}) {
		t.Errorf("load errors after a.json changed = %v, want only b.json's", got)
	}
}

func TestConfigStanding_ResponseCarriesTheLoadedSetOfTheLastRead(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	if got := f.c.response().Loaded; got != nil {
		t.Fatalf("loaded before any read = %+v, want nil", got)
	}
	issued := time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)
	f.c.now = func() time.Time { return issued }
	f.answer(standingReplyWithSkills([]string{"/work/.kiro/skills/a/SKILL.md"}, "/work/.kiro/agents/r.json"))
	f.c.fetch = func(ctx context.Context) (json.RawMessage, error) {
		// The clock moves while the read runs: ReadAt is when it was issued.
		f.c.now = func() time.Time { return issued.Add(time.Minute) }
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.reply, nil
	}
	f.refetch()
	want := marotte.LoadedFiles{
		Scope:  "work/.kiro",
		Keys:   []string{"work/.kiro/agents/r.json", "work/.kiro/skills/a/SKILL.md"},
		ReadAt: issued,
	}
	assertLoaded := func(when string) {
		t.Helper()
		got := f.c.response().Loaded
		if got == nil || got.Scope != want.Scope || !slices.Equal(got.Keys, want.Keys) || !got.ReadAt.Equal(want.ReadAt) {
			t.Errorf("loaded %s = %+v, want %+v", when, got, want)
		}
	}
	assertLoaded("after a read")
	f.c.fetch = func(context.Context) (json.RawMessage, error) { return nil, errors.New("engine gone") }
	f.refetch()
	assertLoaded("after a failed read")
}

func TestConfigStanding_AMovedLoadedSetBroadcasts(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	agent := "/work/.kiro/agents/r.json"
	f.answer(standingReplyWithSkills([]string{"/work/.kiro/skills/a/SKILL.md"}, agent))
	f.refetch()
	f.refetch()
	if n := f.broadcasts.Load(); n != 1 {
		t.Fatalf("broadcasts after two equal reads = %d, want 1", n)
	}
	f.answer(standingReplyWithSkills(nil, agent))
	f.refetch()
	if n := f.broadcasts.Load(); n != 2 {
		t.Errorf("broadcasts after the skill left the loaded set = %d, want 2 although the standing did not move", n)
	}
}

func TestWorkspaceNotify_ProgressiveContextRefetchesStanding(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	before := countCalls(br, methodKiroConfigurationGet)
	if !h.dispatchWorkspace(t.Context(), "", nil, &marotte.RPCResponse{Method: methodV3ProgressiveContext, Params: json.RawMessage(`{}`)}) {
		t.Fatal("progressiveContext was not claimed as a workspace notification")
	}
	joinInflight(h)
	if got := countCalls(br, methodKiroConfigurationGet) - before; got != 1 {
		t.Errorf("getState calls after progressiveContext = %d, want 1", got)
	}
}
