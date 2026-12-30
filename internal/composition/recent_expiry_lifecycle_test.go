package composition

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// TestBuild_StartsTheRecentlyClosedExpiry boots the real Build over a Recently closed list whose one line's default
// window ends a few seconds after the boot: only a running expiry moves the tabs' version, since no mutation happens,
// and the line stays held for a wider window.
func TestBuild_StartsTheRecentlyClosedExpiry(t *testing.T) {
	capture.SwapDefault(t, slog.Default())

	root := t.TempDir()
	home := filepath.Join(root, "home")
	testhome.SetVar(t, "HOME", home)
	testhome.SetVar(t, "KIRO_HOME", filepath.Join(home, ".kiro"))
	cfg := &Config{
		ConfigDir:       mkdir(t, root, "config"),
		WorkDir:         mkdir(t, root, "work"),
		Tools:           toolsRoot{dir: filepath.Join(root, "tools")},
		ToolCatalogPath: filepath.Join(root, "absent-catalog.json"),
		ToolCatalogURL:  "http://127.0.0.1:1/",
	}
	cfg.BrowseRoots = []filebrowse.Root{{Dir: cfg.WorkDir, Label: "KIRO_WORK_DIR"}}
	chats, err := chattest.Open(t, cfg.ConfigDir)
	if err != nil {
		t.Fatalf("Setup: chat store: %v", err)
	}
	if _, err := chats.Mutate(t.Context(), "c-old", func(c *marotte.Chat, _ bool) bool {
		c.Name = "Old"
		return true
	}); err != nil {
		t.Fatalf("Setup: seed c-old: %v", err)
	}
	closedAt := time.Now().Add(-settings.DefaultHistoryWindow + 3*time.Second).UnixMilli()
	testsupport.ChatSQL(t, cfg.ConfigDir, `insert into recent(chat, place, closed_at) values('c-old', 0, ?)`, closedAt)
	testsupport.CloseChatDB(t, cfg.ConfigDir)

	app, err := Build(t.Context(), cfg, fstest.MapFS{"static/index.html": {Data: []byte("x")}})
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	defer app.Shutdown()

	mux := http.NewServeMux()
	app.Runtime.RegisterRoutes(mux)
	version := func() string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader(
			`{"epoch":"`+app.Runtime.Epoch()+`","subjects":[{"kind":"tabs","ref":"","version":"none"}]}`,
		))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(rec, req)
		var out struct {
			Changed []struct {
				Version string `json:"version"`
			} `json:"changed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Changed) != 1 {
			t.Fatalf("the tabs' digest = %d %s", rec.Code, rec.Body.String())
		}
		return out.Changed[0].Version
	}
	atBoot := version()

	if !testsupport.Await(func() bool { return version() != atBoot }) {
		t.Fatalf("the tabs stay at version %s after c-old's window ended", atBoot)
	}
	if held := heldRecent(t, cfg.ConfigDir); !slices.Equal(held, []string{"c-old"}) {
		t.Errorf("the saved list after the expiry = %v, want c-old still held", held)
	}
}

// TestApp_ShutdownStopsTheRecentlyClosedExpiry drives App.Shutdown, the function production calls,
// because the runner lives on the app's lifetime and only the stop the App holds ends it.
func TestApp_ShutdownStopsTheRecentlyClosedExpiry(t *testing.T) {
	var exited atomic.Bool
	started := make(chan struct{})
	app := &App{
		stopRecentExpiry: runBackground(context.Background(), "recently closed expiry",
			func(ctx context.Context) {
				close(started)
				<-ctx.Done()
				exited.Store(true)
			}),
	}
	<-started

	app.Shutdown()

	if !exited.Load() {
		t.Error("the Recently closed expiry was still running after App.Shutdown returned; " +
			"it would keep writing the tabs after the process stopped owning it")
	}
}
