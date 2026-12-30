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
	"time"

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

// connectedBuild opens /api/events on the app's own routes and answers the build the connected frame states.
func connectedBuild(t *testing.T, app *App) string {
	t.Helper()
	mux := http.NewServeMux()
	app.Runtime.RegisterRoutes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("SSE-Wire", "1")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	for frames := ssetest.NewFrameReader(res.Body); ; {
		next, err := frames.Read(1)
		if err != nil || len(next) != 1 {
			t.Fatalf("GET /api/events (status %d) wrote no connected frame: %v", res.StatusCode, err)
		}
		var evt struct {
			Type    marotte.EventType        `json:"type"`
			Payload marotte.ConnectedPayload `json:"payload"`
		}
		if next[0].Event == "" && json.Unmarshal([]byte(next[0].Data), &evt) == nil && evt.Type == marotte.EventConnected {
			return evt.Payload.Build
		}
	}
}
