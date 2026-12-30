package composition

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sse/v3/ssetest"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// The served tree's build.json is the stamp every connect states: without it a page of another
// build never learns the server moved, because "" is the no-claim value.
func TestBuild_ConnectedStatesTheServedBundlesStamp(t *testing.T) {
	app, err := Build(t.Context(), stampConfig(t), fstest.MapFS{
		"static/index.html": {Data: []byte("x")},
		"static/build.json": {Data: []byte(`{"build":"0123456789abcdef"}`)},
	})
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	defer app.Shutdown()

	if got := connectedBuild(t, app); got != "0123456789abcdef" {
		t.Errorf("connected.build = %q, want the served bundle's stamp %q", got, "0123456789abcdef")
	}
}

// A build.json that is present but malformed is a broken bundle, never a bundle-less tree: the
// boot refuses rather than serve pages a stamp they cannot compare.
func TestBuild_RefusesAMalformedBuildStamp(t *testing.T) {
	app, err := Build(t.Context(), stampConfig(t), fstest.MapFS{
		"static/index.html": {Data: []byte("x")},
		"static/build.json": {Data: []byte(`{"build":"x"}`)},
	})
	if app != nil {
		app.Shutdown()
	}
	if err == nil || !strings.Contains(err.Error(), "bundle build stamp") {
		t.Errorf("Build = %v, want a refusal naming the bundle build stamp", err)
	}
}

func stampConfig(t *testing.T) *Config {
	t.Helper()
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
	return cfg
}

// connectedBuild opens /api/events on the app's own routes with an already-done context, so the
// handler writes the connect frames and returns.
func connectedBuild(t *testing.T, app *App) string {
	t.Helper()
	mux := http.NewServeMux()
	app.Runtime.RegisterRoutes(mux)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	req.Header.Set("SSE-Wire", "1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	frames, err := ssetest.ReadFrames(strings.NewReader(rec.Body.String()), 0)
	if err != nil {
		t.Fatalf("Setup: parse frames: %v", err)
	}
	for _, f := range frames {
		var evt struct {
			Type    marotte.EventType        `json:"type"`
			Payload marotte.ConnectedPayload `json:"payload"`
		}
		if f.Event != "" || json.Unmarshal([]byte(f.Data), &evt) != nil || evt.Type != marotte.EventConnected {
			continue
		}
		return evt.Payload.Build
	}
	t.Fatalf("GET /api/events wrote no connected frame (status %d): %s", rec.Code, rec.Body.String())
	return ""
}
