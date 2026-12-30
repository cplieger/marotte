package composition

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// TestBuild_LeavesAnOldBotsFolderAlone pins that a Bot's notes live in its chat directory, so the boot sweeps no
// Bot folder under KIRO_HOME: a bots/ an earlier build left, with a chat id no record holds, is kept for the user's
// copy.
func TestBuild_LeavesAnOldBotsFolderAlone(t *testing.T) {
	capture.SwapDefault(t, slog.Default())

	root := t.TempDir()
	home := filepath.Join(root, "home")
	kiroHome := filepath.Join(home, ".kiro")
	testhome.SetVar(t, "HOME", home)
	testhome.SetVar(t, "KIRO_HOME", kiroHome)
	left := filepath.Join(kiroHome, "bots", "c-gone", "memory.md")
	if err := os.MkdirAll(filepath.Dir(left), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left, []byte("- the old notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		ConfigDir:       mkdir(t, root, "config"),
		WorkDir:         mkdir(t, root, "work"),
		Tools:           toolsRoot{dir: filepath.Join(root, "tools")},
		ToolCatalogPath: filepath.Join(root, "absent-catalog.json"),
		ToolCatalogURL:  "http://127.0.0.1:1/",
	}
	cfg.BrowseRoots = []filebrowse.Root{{Dir: cfg.WorkDir, Label: "KIRO_WORK_DIR"}}

	app, err := Build(t.Context(), cfg, fstest.MapFS{"static/index.html": {Data: []byte("x")}})
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	defer app.Shutdown()

	if got, err := os.ReadFile(left); err != nil || string(got) != "- the old notes\n" {
		t.Errorf("the old Bot folder's notes after the boot = %q, %v; want them left", got, err)
	}
}
