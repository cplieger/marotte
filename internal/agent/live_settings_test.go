package agent

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp"
	"github.com/cplieger/marotte/internal/push"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

type liveRecorder struct {
	*recordingPush
	store        *mcp.Store
	beforeRender func()
	applied      map[marotte.PushKind]bool
	kasPath      string
	mcpWaits     []bool
	debug        []bool
	prefs        []map[marotte.PushKind]bool
	mu           sync.Mutex
	debugOn      bool
}

func newLiveRecorder(t *testing.T) *liveRecorder {
	t.Helper()
	return &liveRecorder{recordingPush: &recordingPush{}, applied: push.ResolvePreferences(testsupport.Settings(t, `{}`).Now())}
}

func (r *liveRecorder) options() []Option {
	return []Option{WithKASMCPRenderer(r), WithDebugLogs(r.debugLogs, r.setDebug), WithPush(r)}
}

func (r *liveRecorder) RenderKASConfig(ctx context.Context) error {
	r.mu.Lock()
	hook := r.beforeRender
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	beforeWait, beforeKnown := r.store.RenderedWaitForReady()
	if err := r.store.RenderKASConfig(ctx); err != nil {
		return err
	}
	if wait, known := r.store.RenderedWaitForReady(); beforeKnown && known == beforeKnown && wait == beforeWait {
		return nil
	}
	raw, err := os.ReadFile(r.kasPath)
	if err != nil {
		return err
	}
	var doc struct {
		MCPServers map[string]struct {
			WaitForReady bool `json:"waitForReady"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	r.mu.Lock()
	r.mcpWaits = append(r.mcpWaits, doc.MCPServers["local"].WaitForReady)
	r.mu.Unlock()
	return nil
}

func (r *liveRecorder) RenderedWaitForReady() (waitForReady, known bool) {
	return r.store.RenderedWaitForReady()
}

func (r *liveRecorder) debugLogs() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.debugOn
}

func (r *liveRecorder) setDebug(on bool) {
	r.mu.Lock()
	r.debug = append(r.debug, on)
	r.debugOn = on
	r.mu.Unlock()
}

func (r *liveRecorder) SetPreferences(prefs map[marotte.PushKind]bool) {
	r.mu.Lock()
	r.prefs = append(r.prefs, prefs)
	r.applied = maps.Clone(prefs)
	r.mu.Unlock()
}

func (r *liveRecorder) Preferences() map[marotte.PushKind]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.applied)
}

func (r *liveRecorder) openWithStore(t *testing.T, set *settings.Store) {
	t.Helper()
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	r.kasPath = filepath.Join(home, ".kiro", "settings", "mcp.json")
	store, err := mcp.New(t.Context(), t.TempDir(), nil,
		mcp.WithWaitForReady(func(context.Context) (bool, bool) { return set.Now().MCPWaitForReady, true }))
	if err != nil {
		t.Fatalf("Setup: mcp.New: %v", err)
	}
	if _, err := store.Create(t.Context(), &mcp.Server{Name: "local", Transport: mcp.TransportStdio, Command: "npx", Enabled: true}); err != nil {
		t.Fatalf("Setup: create an MCP server: %v", err)
	}
	r.store = store
}

type livePushesSeen struct {
	prefs             []map[marotte.PushKind]bool
	ignore            []string
	terminal          []string
	contentCollection []marotte.ContentCollection
	mcpWaits          []bool
	debug             []bool
}

func pushesSeen(br *fakeBridge, r *liveRecorder) livePushesSeen {
	r.mu.Lock()
	defer r.mu.Unlock()
	return livePushesSeen{
		ignore:            br.notified(marotte.MethodPolicyIgnoreFilesChanged),
		terminal:          br.notified(marotte.MethodTerminalSettingsChanged),
		contentCollection: contentCollectionWrites(br),
		mcpWaits:          r.mcpWaits,
		debug:             r.debug,
		prefs:             r.prefs,
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("Setup: marshal %v: %v", v, err)
	}
	return string(raw)
}

func TestOpenBridge_AHandEditPushesExactlyTheLiveSurfacesItMoved(t *testing.T) {
	ignoreFrame := jsonOf(t, map[string]any{marotte.ParamIgnoreFiles: []string{settings.AgentIgnoreFloor, ".gitignore"}})
	terminalFrame := jsonOf(t, marotte.TerminalSettingsParams(300000))
	for _, tc := range []struct {
		name string
		body string
		want livePushesSeen
	}{
		{name: "ignore_files", body: `{"agent_ignore_files":[".gitignore"]}`, want: livePushesSeen{ignore: []string{ignoreFrame}}},
		{name: "terminal_timeout", body: `{"terminal_command_timeout_ms":300000}`, want: livePushesSeen{terminal: []string{terminalFrame}}},
		{
			name: "content_collection", body: `{"content_collection_enabled":false}`,
			want: livePushesSeen{contentCollection: []marotte.ContentCollection{{}}},
		},
		{name: "mcp_wait", body: `{"mcp_wait_for_ready":true}`, want: livePushesSeen{mcpWaits: []bool{true}}},
		{
			name: "notification_toggle", body: `{"notify_pr_status":true,"notifications_enabled":true}`,
			want: livePushesSeen{prefs: []map[marotte.PushKind]bool{{
				marotte.PushKindAgentFinished: true, marotte.PushKindPermission: true,
				marotte.PushKindPRStatus: true, marotte.PushKindRunOutcome: true, marotte.PushKindSignIn: true,
				marotte.PushKindBotRule: false, marotte.PushKindBotSetup: true,
			}}},
		},
		{name: "an_unrelated_key", body: `{"last_merge_method":"squash"}`},
		{
			name: "values_resolving_as_before",
			body: `{"agent_ignore_files":[],"terminal_command_timeout_ms":0,"content_collection_enabled":true,` +
				`"mcp_wait_for_ready":false,"debug_logs":false,"notify_agent_finished":true,"notify_pr_status":false}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := newLiveRecorder(t)
			h, set := reopenFixture(t, rec.options()...)
			rec.openWithStore(t, set)
			first, err := h.coord.openReleased(t.Context(), "c1", "")
			if err != nil {
				t.Fatalf("OpenBridge: %v", err)
			}

			testsupport.Set(t, set, tc.body)
			second, err := h.coord.openReleased(t.Context(), "c1", "")
			if err != nil {
				t.Fatalf("OpenBridge after the hand edit: %v", err)
			}

			if second != first {
				t.Fatalf("a hand edit of %s reopened the chat; a live setting is pushed into the running engine", tc.body)
			}
			if got := pushesSeen(fakeSourceOf(t, h).lane, rec); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("after a hand edit to %s the next open pushed %+v, want %+v", tc.body, got, tc.want)
			}
		})
	}
}

// A hand edit of debug_logs switches marotte's log level at the next open. It is also an engine restart reason
// (KAS reads its level at spawn), so whether that open finds the same chat depends on the restart's timing and is not
// asserted here.
func TestOpenBridge_AHandEditOfDebugLogsSwitchesTheLogLevel(t *testing.T) {
	rec := newLiveRecorder(t)
	h, set := reopenFixture(t, rec.options()...)
	rec.openWithStore(t, set)
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	testsupport.Set(t, set, `{"debug_logs":true}`)
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("OpenBridge after the hand edit: %v", err)
	}
	rec.mu.Lock()
	debug := slices.Clone(rec.debug)
	rec.mu.Unlock()
	if !slices.Equal(debug, []bool{true}) {
		t.Errorf("after a hand edit of debug_logs the log level was set %v, want [true]", debug)
	}
}

func TestOpenBridge_ValuesTheDocumentHeldBeforeBootReachTheSurfacesThatNeverAppliedThem(t *testing.T) {
	t.Parallel()
	set := testsupport.Settings(t, `{}`)
	testsupport.Set(t, set, `{"mcp_wait_for_ready":true,"debug_logs":true,"notify_pr_status":true,"notifications_enabled":true}`)
	rec := newLiveRecorder(t)
	render := &fakeMCPRender{render: writesTrue}
	h := reopenFixtureIn(t, set, nil, WithKASMCPRenderer(render), WithDebugLogs(rec.debugLogs, rec.setDebug), WithPush(rec))

	for i := range 2 {
		if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
			t.Fatalf("OpenBridge %d: %v", i+1, err)
		}
		if got := render.count(); got != 1 {
			t.Errorf("after open %d the MCP file was rendered %d times, want 1: it was rendered with the wait off", i+1, got)
		}
		rec.mu.Lock()
		debug, prefs := slices.Clone(rec.debug), slices.Clone(rec.prefs)
		rec.mu.Unlock()
		if !slices.Equal(debug, []bool{true}) {
			t.Errorf("after open %d debug logs were set %v, want [true]: the log level was installed at info", i+1, debug)
		}
		if len(prefs) != 1 || !prefs[0][marotte.PushKindPRStatus] {
			t.Errorf("after open %d the notification toggles were pushed %v, want once with pr_status on", i+1, prefs)
		}
	}
}

func TestOpenBridge_AnMCPFileTheBootRenderFailedToWriteIsRenderedAtTheFirstOpen(t *testing.T) {
	t.Parallel()
	render := &fakeMCPRender{unknown: true, render: func(context.Context, int) (bool, error) { return false, nil }}
	h, _ := reopenFixture(t, WithKASMCPRenderer(render))

	for i := range 2 {
		if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
			t.Fatalf("OpenBridge %d: %v", i+1, err)
		}
		if got := render.count(); got != 1 {
			t.Errorf("after open %d the MCP file was rendered %d times, want 1: KAS's file was never written", i+1, got)
		}
	}
}

func openChat(t *testing.T, h *Runtime, chatID marotte.ChatID) {
	t.Helper()
	_, _ = h.chatStore.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool { c.Name = string(chatID); return true })
	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("OpenBridge %s: %v", chatID, err)
	}
}
