package filebrowse

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// The server half of the steering-shape contract; static-src/steering-docs.node.test.ts
// reads the same file against the client's isKiroSteeringDoc.
func TestKiroSteering_ShapesMatchTheContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "kiro-steering-shapes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var shapes struct {
		SteeringDir string `json:"steering_dir"`
		Paths       []struct {
			Path    string `json:"path"`
			Granted bool   `json:"granted"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(data, &shapes); err != nil {
		t.Fatal(err)
	}
	g := readGrant{dir: shapes.SteeringDir, admits: kiroSteeringRel}
	for _, c := range shapes.Paths {
		if got := g.admitsPath(filepath.Clean("/" + c.Path)); got != c.Granted {
			t.Errorf("admits %q = %v, want %v", c.Path, got, c.Granted)
		}
	}
}

// kiroSteeringFixture mounts a config dir whose home/ the deny list blocks, with a global steering
// document, a non-markdown file beside it and a credential elsewhere in HOME.
func kiroSteeringFixture(t *testing.T) (h *Handler, home, doc string) {
	t.Helper()
	cfg := t.TempDir()
	h, err := New(NewSensitive(cfg), testRoots(cfg))
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(cfg, "home")
	steering := filepath.Join(home, ".kiro", "steering")
	h.AllowKiroSteering(steering)
	for path, body := range map[string]string{
		filepath.Join(steering, "environment.md"):        "# Environment",
		filepath.Join(steering, "notes.txt"):             "notes",
		filepath.Join(home, ".kiro", "settings", "x.md"): "settings",
		filepath.Join(home, ".ssh", "id_ed25519"):        "secret",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return h, home, filepath.Join(steering, "environment.md")
}

func statReq(h *Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.handleStat(rec, httptest.NewRequest(http.MethodGet, "/api/file/stat?path="+url.QueryEscape(path), nil))
	return rec
}

func TestKiroSteering_ADocumentIsReadableAndMarkedReadOnly(t *testing.T) {
	h, _, doc := kiroSteeringFixture(t)
	for name, rec := range map[string]*httptest.ResponseRecorder{"read": fileReq(h, http.MethodGet, doc), "stat": statReq(h, doc)} {
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d, want 200 (%s)", name, doc, rec.Code, rec.Body.String())
		}
		var body struct {
			Content        string         `json:"content"`
			ReadOnlyReason ReadOnlyReason `json:"read_only_reason"`
			Renamable      bool           `json:"renamable"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.ReadOnlyReason != readOnlyGlobalSteering || body.Renamable || (name == "read" && body.Content != "# Environment") {
			t.Errorf("%s body = %+v, want the document read-only and not renamable", name, body)
		}
	}
}

func TestKiroSteering_NeverWritable(t *testing.T) {
	h, _, doc := kiroSteeringFixture(t)
	if rec := fileReq(h, http.MethodPut, doc); rec.Code != http.StatusForbidden {
		t.Errorf("PUT %s = %d, want 403", doc, rec.Code)
	}
	if got, _ := os.ReadFile(doc); string(got) != "# Environment" {
		t.Errorf("document after PUT = %q, want it unchanged", got)
	}
}

func TestKiroSteering_EveryOtherHomePathStaysDenied(t *testing.T) {
	h, home, doc := kiroSteeringFixture(t)
	steering := filepath.Dir(doc)
	for _, p := range []string{
		filepath.Join(steering, "notes.txt"),
		filepath.Join(steering, "..", "settings", "x.md"),
		filepath.Join(home, ".kiro", "settings", "x.md"),
		filepath.Join(home, ".ssh", "id_ed25519"),
	} {
		if rec := fileReq(h, http.MethodGet, p); rec.Code != http.StatusForbidden {
			t.Errorf("GET %s = %d %q, want 403", p, rec.Code, rec.Body.String())
		}
	}
}

// A link inside the steering folder is refused at the leaf and at a directory, so it cannot carry
// a read out to the rest of HOME.
func TestKiroSteering_SymlinkIsRefused(t *testing.T) {
	h, home, doc := kiroSteeringFixture(t)
	steering := filepath.Dir(doc)
	settings := filepath.Join(home, ".kiro", "settings")
	leaf := filepath.Join(steering, "leak.md")
	if err := os.Symlink(filepath.Join(settings, "x.md"), leaf); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(settings, filepath.Join(steering, "linked")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{leaf, filepath.Join(steering, "linked", "x.md")} {
		if rec := fileReq(h, http.MethodGet, p); rec.Code != http.StatusForbidden {
			t.Errorf("GET %s = %d %q, want 403", p, rec.Code, rec.Body.String())
		}
		if rec := downloadReq(h, p); rec.Code != http.StatusForbidden {
			t.Errorf("download %s = %d %q, want 403", p, rec.Code, rec.Body.String())
		}
	}
}

// A grant only widens: a steering folder a mount already admits stays an ordinary, editable file.
func TestKiroSteering_AMountedFolderKeepsTheMountsAccess(t *testing.T) {
	h, dir, _ := testDir(t)
	steering := filepath.Join(dir, ".kiro", "steering")
	h.AllowKiroSteering(steering)
	doc := filepath.Join(steering, "environment.md")
	if err := os.MkdirAll(steering, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("# Environment"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := statReq(h, doc)
	var stat FileStat
	if err := json.NewDecoder(rec.Body).Decode(&stat); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || stat.ReadOnlyReason != "" || !stat.Renamable {
		t.Errorf("stat %s = %d %+v, want 200, not read-only, renamable", doc, rec.Code, stat)
	}
}

// The folder's own path is opened as configured, so a steering folder linked elsewhere (a dotfiles
// tree) serves its documents; a link below it is refused (TestKiroSteering_SymlinkIsRefused).
func TestKiroSteering_ALinkedFolderServesItsDocuments(t *testing.T) {
	h, home, _ := kiroSteeringFixture(t)
	target := filepath.Join(t.TempDir(), "dotfiles")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "mine.md"), []byte("# Mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(home, ".kiro", "linked-steering")
	if err := os.Symlink(target, linked); err != nil {
		t.Fatal(err)
	}
	h.AllowKiroSteering(linked)
	if rec := fileReq(h, http.MethodGet, filepath.Join(linked, "mine.md")); rec.Code != http.StatusOK {
		t.Errorf("GET through the linked folder = %d %q, want 200", rec.Code, rec.Body.String())
	}
}

func TestKiroSteering_RelativeFolderGrantsNothing(t *testing.T) {
	h, _, _ := testDir(t)
	h.AllowKiroSteering(".kiro/steering")
	if len(h.grants) != 0 {
		t.Errorf("grants = %v, want none for a relative folder", h.grants)
	}
}
