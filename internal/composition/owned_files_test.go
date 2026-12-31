package composition

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/ownedfile"
	"github.com/cplieger/toolbelt/v3"
)

// ownedFilesFixture serves the file browser over one config dir with tools.json owned by its slot.
type ownedFilesFixture struct {
	handler   http.Handler
	tools     *toolsSlot
	logs      *lockedBuffer
	configDir string
	toolsDir  string
	manifest  string
	mu        sync.Mutex
	kinds     []string
}

// toolsSetup shapes the fixture's tools engine: the tools.json it boots over ("" for none, which
// New seeds) and an edit of its config.
type toolsSetup struct {
	config   func(*toolbelt.Config)
	prepare  func(t *testing.T, configDir, toolsDir string)
	manifest string
}

func newOwnedFilesFixture(t *testing.T) *ownedFilesFixture {
	t.Helper()
	return newOwnedFilesFixtureWith(t, toolsSetup{})
}

func newOwnedFilesFixtureWith(t *testing.T, ts toolsSetup) *ownedFilesFixture {
	t.Helper()
	dir := t.TempDir()
	fx := &ownedFilesFixture{configDir: dir, manifest: filepath.Join(dir, toolsManifestName)}
	if ts.manifest != "" {
		if err := os.WriteFile(fx.manifest, []byte(ts.manifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	toolsDir := filepath.Join(t.TempDir(), "tools")
	fx.toolsDir = toolsDir
	if ts.prepare != nil {
		ts.prepare(t, dir, toolsDir)
	}
	fx.tools = newToolsSlot(fx.manifest, func() (*toolbelt.Engine, error) {
		cfg := &toolbelt.Config{
			ConfigDir: dir,
			ToolsDir:  toolsDir,
			OnJobChanged: func(j *toolbelt.Job) {
				if j.State == toolbelt.JobQueued {
					fx.mu.Lock()
					fx.kinds = append(fx.kinds, j.Kind)
					fx.mu.Unlock()
				}
			},
		}
		if ts.config != nil {
			ts.config(cfg)
		}
		return toolbelt.New(cfg)
	})
	fx.logs = captureDefaultLogger(t)
	if err := fx.tools.start(); err != nil {
		t.Fatalf("Setup: start the tools slot: %v", err)
	}
	t.Cleanup(fx.tools.close)
	files, err := filebrowse.New(filebrowse.NewSensitive(dir), []filebrowse.Root{{Dir: dir, Label: "KIRO_WORK_DIR"}},
		filebrowse.WithOwner(fx.manifest, fx.tools))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	files.RegisterRoutes(mux)
	fx.handler = mux
	return fx
}

// awaitEnqueued is enqueued once it holds n jobs: a job is told of by whichever goroutine is telling, so the call that
// queued it can return first.
func (fx *ownedFilesFixture) awaitEnqueued(t *testing.T, n int) []string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if got := fx.enqueued(); len(got) >= n {
			return got
		}
	}
	return fx.enqueued()
}

// enqueued answers the kinds of the jobs the tools engine told of so far.
func (fx *ownedFilesFixture) enqueued() []string {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return append([]string(nil), fx.kinds...)
}

// editorRead reads path through the editor's read.
func (fx *ownedFilesFixture) editorRead(t *testing.T, path string) filebrowse.FileRead {
	t.Helper()
	rec := httptest.NewRecorder()
	fx.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/file?path="+url.QueryEscape(path), nil))
	var read filebrowse.FileRead
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &read) != nil {
		t.Fatalf("Setup: editor read of %s = %d %s", path, rec.Code, rec.Body.String())
	}
	return read
}

// fileID reads path through the editor's read and answers the identity it was served under.
func (fx *ownedFilesFixture) fileID(t *testing.T, path string) string {
	t.Helper()
	return fx.editorRead(t, path).FileID
}

// saveReply PUTs content to path through the editor's write, with fileID unless it is empty.
func (fx *ownedFilesFixture) saveReply(t *testing.T, path, content, fileID string) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"content": content}
	if fileID != "" {
		body["file_id"] = fileID
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/file?path="+url.QueryEscape(path), strings.NewReader(string(raw)))
	// The editor is marotte's page; a request with neither header is a program's (apicaller.Is).
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	fx.handler.ServeHTTP(rec, req)
	return rec
}

// save is saveReply answering the status and the error text.
func (fx *ownedFilesFixture) save(t *testing.T, path, content, fileID string) (code int, msg string) {
	t.Helper()
	rec := fx.saveReply(t, path, content, fileID)
	var reply struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return rec.Code, reply.Error
}

func TestEditorSaveOfToolsJSON_GoesThroughTheEngine(t *testing.T) {
	fx := newOwnedFilesFixture(t)
	doc := `{"version":2,"tools":{"hello":{"source":"manual","install":"true"}}}`

	if code, msg := fx.save(t, fx.manifest, doc, ""); code != http.StatusOK {
		t.Fatalf("save of a valid manifest = %d %q, want 200", code, msg)
	}

	// The reconcile may already have rewritten the file in the engine's own layout.
	written, _ := os.ReadFile(fx.manifest)
	if m, err := toolbelt.ParseManifest(written); err != nil || m.Tools["hello"].Source != "manual" {
		t.Errorf("tools.json = %q (parse error %v), want the saved hello entry", written, err)
	}
	if got := fx.awaitEnqueued(t, 1); len(got) != 1 || got[0] != toolbelt.JobKindReconcile {
		t.Errorf("jobs enqueued by the save = %v, want exactly one %q (no update pass)", got, toolbelt.JobKindReconcile)
	}
}

func TestEditorSaveOfToolsJSON_InvalidIsRefusedWithTodaysText(t *testing.T) {
	t.Run("a wrong version", func(t *testing.T) {
		fx := newOwnedFilesFixture(t)
		before, err := os.ReadFile(fx.manifest)
		if err != nil {
			t.Fatalf("Setup: the engine seeds tools.json at start: %v", err)
		}

		code, msg := fx.save(t, fx.manifest, `{"version":987654,"tools":{}}`, "")

		if code != http.StatusBadRequest || !strings.HasPrefix(msg, "tools.json was not saved:") ||
			!strings.Contains(msg, "unsupported manifest schema version") || strings.Contains(msg, "987654") {
			t.Errorf("save of a wrong-version manifest = %d %q, want 400 tools.json was not saved: version unsupported, without the version", code, msg)
		}
		if after, _ := os.ReadFile(fx.manifest); string(after) != string(before) {
			t.Errorf("tools.json after a refused save = %q, want %q unchanged", after, before)
		}
		if got := fx.enqueued(); len(got) != 0 {
			t.Errorf("jobs enqueued by a refused save = %v, want none", got)
		}
	})
	t.Run("an essential row dropped", func(t *testing.T) {
		catalog := filepath.Join(t.TempDir(), "catalog.json")
		writeConfig(t, catalog, `{"entries":{"node":{"name":"node","source":"manual","essential":true}}}`)
		doc := manifestOf(disabledRow("node"), disabledRow("x"))
		fx := newOwnedFilesFixtureWith(t, toolsSetup{manifest: doc, config: func(c *toolbelt.Config) { c.CatalogPath = catalog }})
		if engine, reason := fx.tools.Engine(); engine == nil {
			t.Fatalf("Setup: Engine() = (nil, %v), want the engine up", reason)
		}

		code, msg := fx.save(t, fx.manifest, manifestOf(disabledRow("x")), "")

		const want = "tools.json was not saved: node is essential to this application; disable it instead"
		if code != http.StatusBadRequest || msg != want {
			t.Errorf("save of a manifest without the essential node = %d %q, want 400 %q", code, msg, want)
		}
		if after, _ := os.ReadFile(fx.manifest); string(after) != doc {
			t.Errorf("tools.json after a refused save = %q, want %q unchanged", after, doc)
		}
	})
}

// manifestOf is a tools.json document of rows at the engine's manifest version.
func manifestOf(rows ...string) string {
	return fmt.Sprintf(`{"version":%d,"tools":{%s}}`, toolbelt.ManifestVersion, strings.Join(rows, ","))
}

// disabledRow is a manual row the engine records and never installs.
func disabledRow(name string) string {
	return fmt.Sprintf(`%q:{"source":"manual","install":"true","disabled":true}`, name)
}

func TestToolsJSONSaveOverABrokenFileIsApplied(t *testing.T) {
	fx := newOwnedFilesFixtureWith(t, toolsSetup{manifest: `{"version":1,"tools":{}}`})
	assertWaits(t, fx.tools, "unsupported manifest schema version")

	if code, msg := fx.save(t, fx.manifest, manifestOf(disabledRow("mine")), fx.fileID(t, fx.manifest)); code != http.StatusOK {
		t.Fatalf("save of a valid manifest over a broken one = %d %q, want 200", code, msg)
	}

	assertUp(t, fx.tools, "after a valid save")
	if inv, ok := liveInventory(t, fx.tools); ok && (len(inv.Tools) != 1 || inv.Tools[0].Name != "mine") {
		t.Errorf("Inventory().Tools after the save = %v, want the saved row", inv.Tools)
	}
}

func TestToolsJSONSaveWhileDownStartsTheEngine(t *testing.T) {
	fx := newOwnedFilesFixtureWith(t, toolsSetup{prepare: unfitTools})
	if engine, reason := fx.tools.Engine(); !errors.Is(reason, errToolsRootUnfit) {
		t.Fatalf("Setup: Engine() over an unfit tools folder = (%v, %v), want down", engine, reason)
	}
	repairTools(t, fx.toolsDir)

	if code, msg := fx.save(t, fx.manifest, manifestOf(), ""); code != http.StatusOK {
		t.Fatalf("save of a valid manifest over a down engine = %d %q, want 200", code, msg)
	}

	assertUp(t, fx.tools, "after a valid save, without a restart")
	if inv, ok := liveInventory(t, fx.tools); ok && len(inv.Tools) != 0 {
		t.Errorf("Inventory().Tools on the engine the save started = %v, want the saved empty manifest", inv.Tools)
	}
}

func TestToolsJSONSave_AFileItCannotReadRefusesACheckedSave(t *testing.T) {
	t.Run("up", func(t *testing.T) { testSaveOverAWithheldFile(t, nil) })
	t.Run("down", func(t *testing.T) { testSaveOverAWithheldFile(t, unfitTools) })
}

func testSaveOverAWithheldFile(t *testing.T, prepare func(*testing.T, string, string)) {
	t.Helper()
	const stored = `{"version":1,"tools":{}}`
	fx := newOwnedFilesFixtureWith(t, toolsSetup{manifest: stored, prepare: prepare})
	id := fx.fileID(t, fx.manifest)
	real := classifyManifest
	classifyManifest = func(path string, o ownedfile.Options, accept func([]byte) error) (ownedfile.Read, []byte, fs.FileInfo, error) {
		if path != fx.manifest {
			return real(path, o, accept)
		}
		err := &fs.PathError{Op: "read", Path: path, Err: syscall.EIO}
		return ownedfile.Read{Kind: ownedfile.Unreadable, Key: "error " + err.Error()}, nil, nil, err
	}
	t.Cleanup(func() { classifyManifest = real })

	if code, msg := fx.save(t, fx.manifest, `{"version":2,"tools":{}}`, id); code < 300 {
		t.Errorf("save under a file_id over a tools.json that cannot be read = %d %q, want a refusal", code, msg)
	}
	if got, err := os.ReadFile(fx.manifest); err != nil || string(got) != stored {
		t.Errorf("tools.json = %q, %v after the refusal, want it unchanged %q", got, err, stored)
	}
	if code, msg := fx.save(t, fx.manifest, `{"version":2,"tools":{}}`, ""); code != http.StatusOK {
		t.Errorf("save with no file_id = %d %q, want 200", code, msg)
	}
}

func TestToolsJSONShellEditConvergesAtTheNextTick(t *testing.T) {
	t.Run("an edit, then an invalid edit", func(t *testing.T) {
		fx := newOwnedFilesFixture(t)
		writeConfig(t, fx.manifest, manifestOf(disabledRow("x")))

		fx.tools.tick(t.Context())
		if got := fx.awaitEnqueued(t, 1); !slices.Equal(got, []string{toolbelt.JobKindReconcile}) {
			t.Errorf("jobs after a tick over a hand edit = %v, want one %q", got, toolbelt.JobKindReconcile)
		}

		writeConfig(t, fx.manifest, `{"version":3,"tools":{}}`)
		fx.tools.tick(t.Context())
		fx.tools.tick(t.Context())
		assertWaits(t, fx.tools, "unsupported manifest schema version")
		if got := fx.enqueued(); len(got) != 1 {
			t.Errorf("jobs after two ticks over an invalid edit = %v, want no new one", got)
		}
	})
	t.Run("a directory at tools.json", func(t *testing.T) {
		fx := newOwnedFilesFixture(t)
		if err := os.Remove(fx.manifest); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(fx.manifest, 0o750); err != nil {
			t.Fatal(err)
		}

		for range 3 {
			fx.tools.tick(t.Context())
			assertWaits(t, fx.tools, "not a regular file")
		}
		if n := len(loggedAs(t, fx.logs, brokenManifestMsg)); n != 1 {
			t.Errorf("records of the broken tools.json after three ticks = %d, want 1", n)
		}

		if err := os.Remove(fx.manifest); err != nil {
			t.Fatal(err)
		}
		writeConfig(t, fx.manifest, manifestOf())
		fx.tools.tick(t.Context())
		assertUp(t, fx.tools, "after a valid manifest and a tick")
	})
}
