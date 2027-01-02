package agent

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

// ignoreFrames is every ignore list the engine lane was sent, oldest first.
func ignoreFrames(t *testing.T, lane *fakeBridge) [][]string {
	t.Helper()
	var out [][]string
	for _, raw := range lane.notified(marotte.MethodPolicyIgnoreFilesChanged) {
		var p struct {
			Files []string `json:"files"`
		}
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatalf("decode an ignore-list frame %s: %v", raw, err)
		}
		out = append(out, p.Files)
	}
	return out
}

// liveEngine is a runtime with two open chats over one engine; the ignore frames sent before it returns are dropped.
func liveEngine(t *testing.T, set *settings.Store) (*Runtime, *fakeBridge) {
	t.Helper()
	lane := newFakeBridge()
	cs := newTestChatStore(t)
	h := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(func() engineSession { return newFakeBridge() }, lane), cs,
		WithSettings(set))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	for _, id := range []marotte.ChatID{"c1", "c2"} {
		openChat(t, h, id)
	}
	lane.mu.Lock()
	lane.notifies, lane.notifyParams = nil, nil
	lane.mu.Unlock()
	return h, lane
}

// A settings write sends the ignore list once, on the engine, however many sessions are open.
func TestSettingsWrite_SendsTheIgnoreListOnceOnTheEngine(t *testing.T) {
	t.Parallel()
	set := testsupport.Settings(t, `{}`)
	h, lane := liveEngine(t, set)
	writeIgnoreFiles(t, set, []string{".gitignore"})

	h.ReconcileSessionSettings(t.Context())

	want := []string{settings.AgentIgnoreFloor, ".gitignore"}
	frames := ignoreFrames(t, lane)
	if len(frames) != 1 || !slices.Equal(frames[0], want) {
		t.Errorf("engine ignore-list frames = %v, want exactly [%v]: the floor leads and the user's entries follow", frames, want)
	}
}

// The one engine build carries the ignore-list resolver, read at send time with the floor leading.
func TestResolveEngine_CarriesTheIgnoreListResolver(t *testing.T) {
	t.Parallel()
	set := testsupport.Settings(t, `{}`)
	writeIgnoreFiles(t, set, []string{".gitignore"})
	h := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(func() engineSession { return newFakeBridge() }, nil),
		newTestChatStore(t), WithSettings(set))
	t.Cleanup(func() { shutdownHub(t, h) })

	opts := h.resolveEngine(t.Context(), "/fake/kiro-cli").opts
	if opts.IgnoreFiles == nil {
		t.Fatal("EngineOpts.IgnoreFiles = nil, so the engine starts enforcing nothing")
	}
	writeIgnoreFiles(t, set, []string{".dockerignore"})
	if got, want := opts.IgnoreFiles(t.Context()), []string{settings.AgentIgnoreFloor, ".dockerignore"}; !slices.Equal(got, want) {
		t.Errorf("IgnoreFiles() after a save = %v, want %v read at send time", got, want)
	}
}
