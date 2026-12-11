package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/filebrowse"
)

// docsDeleteServer serves the docs routes and the real file browser over one temp workspace,
// so a row deleted through the route the client calls is read back through the next listing.
func docsDeleteServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	return docsDeleteServerWithConfig(t, "")
}

// docsDeleteServerWithConfig roots the sensitive deny list at work/configRel, or outside the
// workspace when configRel is empty.
func docsDeleteServerWithConfig(t *testing.T, configRel string) (http.Handler, string) {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(filepath.Join(work, ".kiro"), 0o750); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(base, "config")
	if configRel != "" {
		config = filepath.Join(work, configRel)
	}
	sensitive := filebrowse.NewSensitive(config)
	files, err := filebrowse.New(sensitive, []filebrowse.Root{{Dir: work, Label: "KIRO_WORK_DIR"}})
	if err != nil {
		t.Fatal(err)
	}
	srv := docServer(work, WithSensitive(sensitive))
	srv.files = files
	srv.docDeleter = files
	return srv.routes(), work
}

// listDocs fails rather than hangs when the scan blocks, as an open of a fifo does.
func listDocs(t *testing.T, h http.Handler) []KiroDoc {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspace/kiro-docs", http.NoBody))
		done <- rec
	}()
	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("GET kiro-docs blocked")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("GET kiro-docs: status %d: %s", rec.Code, rec.Body.String())
	}
	var res KiroDocsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode kiro-docs: %v", err)
	}
	return res.Docs
}

// deleteRow sends what static-src/actions/docs.ts deleteDoc sends for a row.
func deleteRow(t *testing.T, h http.Handler, doc *KiroDoc) *httptest.ResponseRecorder {
	t.Helper()
	return deletePath(t, h, doc.Path)
}

func deletePath(t *testing.T, h http.Handler, p string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"path":` + jsonString(t, p) + `}`
	req := httptest.NewRequest(http.MethodPost, "/api/workspace/kiro-docs/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func jsonString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustRow(t *testing.T, docs []KiroDoc, category, name string) KiroDoc {
	t.Helper()
	d, ok := findDoc(docsByCategory(docs, category), name)
	if !ok {
		t.Fatalf("no %s row %q in %+v", category, name, docs)
	}
	return d
}

func requireGone(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s survived the delete (lstat err %v)", p, err)
	}
}

// TestKiroDocsDelete_SkillRowRemovesItsDirectoryAndRow is the reported case: a skill's row
// names its SKILL.md, and the delete must take the whole skill with it.
func TestKiroDocsDelete_SkillRowRemovesItsDirectoryAndRow(t *testing.T) {
	cases := []struct {
		name  string
		extra []string
	}{
		{name: "manifest_only"},
		{name: "with_references_and_scripts", extra: []string{"references/guide.md", "scripts/run.sh"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, work := docsDeleteServer(t)
			kiro := filepath.Join(work, ".kiro")
			writeFile(t, kiro, "skills/forme/SKILL.md", "---\nname: forme\ndescription: Governed documents\n---\n")
			writeFile(t, kiro, "skills/keep/SKILL.md", "---\nname: keep\ndescription: Untouched\n---\n")
			for _, rel := range tc.extra {
				writeFile(t, kiro, "skills/forme/"+rel, "x\n")
			}

			row := mustRow(t, listDocs(t, h), catSkill, "forme")
			if rec := deleteRow(t, h, &row); rec.Code != http.StatusOK {
				t.Fatalf("delete: status %d: %s", rec.Code, rec.Body.String())
			}

			requireGone(t, filepath.Join(kiro, "skills", "forme"))
			after := listDocs(t, h)
			if d, ok := findDoc(docsByCategory(after, catSkill), "forme"); ok {
				t.Errorf("the deleted skill's row is still listed: %+v", d)
			}
			mustRow(t, after, catSkill, "keep")
		})
	}
}

// TestKiroDocsDelete_EveryCategoryRowLeavesTheNextListing covers the sibling categories: each
// row's delete must remove everything that row was built from.
func TestKiroDocsDelete_EveryCategoryRowLeavesTheNextListing(t *testing.T) {
	cases := []struct {
		name     string
		category string
		row      string
		files    map[string]string
	}{
		{name: "steering", category: catSteering, row: "gone", files: map[string]string{
			"steering/nested/gone.md": "---\nname: gone\n---\n",
		}},
		{name: "agent_md_json_pair", category: catAgent, row: "gone", files: map[string]string{
			"agents/gone.md":   "---\nname: gone\n---\n",
			"agents/gone.json": `{"name":"gone"}`,
		}},
		{name: "agent_json_only", category: catAgent, row: "gone", files: map[string]string{
			"agents/gone.json": `{"name":"gone"}`,
		}},
		{name: "spec_last_document", category: catSpec, row: "Gone", files: map[string]string{
			"specs/feat/requirements.md": "# Gone\n",
		}},
		{name: "hook", category: catHook, row: "gone", files: map[string]string{
			"hooks/gone.json": `{"version":"v1","hooks":[{"name":"gone","trigger":"PostFileSave",` +
				`"action":{"type":"command","command":"echo"}}]}`,
		}},
		{name: "prompt", category: catPrompt, row: "gone", files: map[string]string{
			"prompts/gone.md": "# Gone\n",
		}},
		{name: "steering_deepest_walked_level", category: catSteering, row: "gone", files: map[string]string{
			"steering/a/b/c/gone.md": "---\nname: gone\n---\n",
		}},
		{name: "spec_deepest_walked_level", category: catSpec, row: "Gone", files: map[string]string{
			"specs/a/b/c/gone.md": "# Gone\n",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, work := docsDeleteServer(t)
			kiro := filepath.Join(work, ".kiro")
			for rel, body := range tc.files {
				writeFile(t, kiro, rel, body)
			}
			row := mustRow(t, listDocs(t, h), tc.category, tc.row)
			if rec := deleteRow(t, h, &row); rec.Code != http.StatusOK {
				t.Fatalf("delete: status %d: %s", rec.Code, rec.Body.String())
			}
			if d, ok := findDoc(docsByCategory(listDocs(t, h), tc.category), tc.row); ok {
				t.Errorf("the deleted row is still listed: %+v", d)
			}
		})
	}
}

// TestKiroDocsDelete_RefusesWhatTheRowDoesNotOwn pins the guards: a linked skill directory or
// agent twin is refused with its target intact, a directory wearing an agent twin's name is left
// alone, and a path no row lists is not deleted.
func TestKiroDocsDelete_RefusesWhatTheRowDoesNotOwn(t *testing.T) {
	t.Run("linked_skill_directory", func(t *testing.T) {
		h, work := docsDeleteServer(t)
		kiro := filepath.Join(work, ".kiro")
		writeFile(t, kiro, "shared/forme/SKILL.md", "---\nname: forme\n---\n")
		if err := os.MkdirAll(filepath.Join(kiro, "skills"), 0o750); err != nil {
			t.Fatal(err)
		}
		symlinkOr(t, filepath.Join(kiro, "shared", "forme"), filepath.Join(kiro, "skills", "forme"))
		row := mustRow(t, listDocs(t, h), catSkill, "forme")
		if !row.DeleteProtected {
			t.Errorf("a linked skill directory offers its delete: %+v", row)
		}
		if rec := deleteRow(t, h, &row); rec.Code != http.StatusForbidden {
			t.Errorf("delete: status %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(kiro, "shared", "forme", "SKILL.md")); err != nil {
			t.Errorf("the link's target was touched: %v", err)
		}
	})
	t.Run("linked_agent_twin", func(t *testing.T) {
		h, work := docsDeleteServer(t)
		kiro := filepath.Join(work, ".kiro")
		writeFile(t, kiro, "agents/pair.md", "---\nname: pair\n---\n")
		writeFile(t, kiro, "shared/other.json", `{"name":"other"}`)
		symlinkOr(t, filepath.Join(kiro, "shared", "other.json"), filepath.Join(kiro, "agents", "pair.json"))
		row := mustRow(t, listDocs(t, h), catAgent, "pair")
		if !row.DeleteProtected {
			t.Errorf("an agent whose twin is a link offers its delete: %+v", row)
		}
		if rec := deleteRow(t, h, &row); rec.Code != http.StatusForbidden {
			t.Errorf("delete: status %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(kiro, "shared", "other.json")); err != nil {
			t.Errorf("the twin link's target was removed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(kiro, "agents", "pair.md")); err != nil {
			t.Errorf("a refused delete removed pair.md: %v", err)
		}
		if after := mustRow(t, listDocs(t, h), catAgent, "pair"); after.Path != row.Path {
			t.Errorf("after the refusal the row is %+v, want it still at %s", after, row.Path)
		}
	})
	t.Run("agent_file_linked_out_of_the_tree", func(t *testing.T) {
		h, work := docsDeleteServer(t)
		kiro := filepath.Join(work, ".kiro")
		outside := filepath.Join(filepath.Dir(work), "outside", "out.md")
		writeFile(t, filepath.Dir(outside), "out.md", "---\nname: out\n---\n")
		writeFile(t, kiro, "agents/keep.md", "---\nname: keep\n---\n")
		symlinkOr(t, outside, filepath.Join(kiro, "agents", "out.md"))
		agents := docsByCategory(listDocs(t, h), catAgent)
		if len(agents) != 1 || agents[0].Name != "keep" {
			t.Errorf("agent rows = %+v, want only keep: the scan reads nothing out of the tree", agents)
		}
		if rec := deletePath(t, h, strings.TrimPrefix(filepath.Join(kiro, "agents", "out.md"), "/")); rec.Code == http.StatusOK {
			t.Errorf("delete of the link out: status %d, want a refusal", rec.Code)
		}
		if _, err := os.Stat(outside); err != nil {
			t.Errorf("the link's target was removed: %v", err)
		}
	})
	t.Run("agent_twin_linked_out_of_the_tree", func(t *testing.T) {
		h, work := docsDeleteServer(t)
		kiro := filepath.Join(work, ".kiro")
		outside := filepath.Join(filepath.Dir(work), "outside", "pair.json")
		writeFile(t, filepath.Dir(outside), "pair.json", `{"name":"pair"}`)
		writeFile(t, kiro, "agents/pair.md", "---\nname: pair\n---\n")
		symlinkOr(t, outside, filepath.Join(kiro, "agents", "pair.json"))
		row := mustRow(t, listDocs(t, h), catAgent, "pair")
		if !row.DeleteProtected {
			t.Errorf("an agent whose twin links out of .kiro offers its delete: %+v", row)
		}
		if rec := deleteRow(t, h, &row); rec.Code != http.StatusForbidden {
			t.Errorf("delete: status %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(outside); err != nil {
			t.Errorf("the twin link's target was removed: %v", err)
		}
	})
	t.Run("agent_file_on_the_sensitive_denylist", func(t *testing.T) {
		// mcp.json is on the deny list, so a config dir at agents/ puts agents/mcp.json on it.
		h, work := docsDeleteServerWithConfig(t, filepath.Join(".kiro", "agents"))
		kiro := filepath.Join(work, ".kiro")
		writeFile(t, kiro, "agents/mcp.json", `{"name":"mcp"}`)
		row := mustRow(t, listDocs(t, h), catAgent, "mcp")
		if !row.DeleteProtected {
			t.Errorf("an agent file on the deny list offers its delete: %+v", row)
		}
		if rec := deleteRow(t, h, &row); rec.Code != http.StatusForbidden {
			t.Errorf("delete: status %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(kiro, "agents", "mcp.json")); err != nil {
			t.Errorf("a denylisted agent file was removed: %v", err)
		}
	})
	t.Run("twin_on_the_sensitive_denylist", func(t *testing.T) {
		h, work := docsDeleteServerWithConfig(t, filepath.Join(".kiro", "agents"))
		kiro := filepath.Join(work, ".kiro")
		writeFile(t, kiro, "agents/mcp.md", "---\nname: mcp\n---\n")
		writeFile(t, kiro, "agents/mcp.json", `{"name":"mcp"}`)
		row := mustRow(t, listDocs(t, h), catAgent, "mcp")
		if !row.DeleteProtected {
			t.Errorf("an agent whose twin is on the deny list offers its delete: %+v", row)
		}
		if rec := deleteRow(t, h, &row); rec.Code != http.StatusForbidden {
			t.Errorf("delete: status %d, want 403: %s", rec.Code, rec.Body.String())
		}
		for _, name := range []string{"mcp.md", "mcp.json"} {
			if _, err := os.Stat(filepath.Join(kiro, "agents", name)); err != nil {
				t.Errorf("a refused delete removed %s: %v", name, err)
			}
		}
	})
	t.Run("twin_is_a_directory", func(t *testing.T) {
		h, work := docsDeleteServer(t)
		kiro := filepath.Join(work, ".kiro")
		writeFile(t, kiro, "agents/pair.md", "---\nname: pair\n---\n")
		writeFile(t, kiro, "agents/pair.json/keep.txt", "kept\n")
		row := mustRow(t, listDocs(t, h), catAgent, "pair")
		if rec := deleteRow(t, h, &row); rec.Code != http.StatusOK {
			t.Fatalf("delete: status %d, want 200: %s", rec.Code, rec.Body.String())
		}
		requireGone(t, filepath.Join(kiro, "agents", "pair.md"))
		if _, err := os.Stat(filepath.Join(kiro, "agents", "pair.json", "keep.txt")); err != nil {
			t.Errorf("a directory wearing the twin's name was removed: %v", err)
		}
		if d, ok := findDoc(docsByCategory(listDocs(t, h), catAgent), "pair"); ok {
			t.Errorf("the deleted agent is still listed: %+v", d)
		}
	})
	t.Run("skill_link_to_its_own_tree", func(t *testing.T) {
		h, work := docsDeleteServer(t)
		kiro := filepath.Join(work, ".kiro")
		writeFile(t, kiro, "steering/a.md", "# A\n")
		if err := os.MkdirAll(filepath.Join(kiro, "skills"), 0o750); err != nil {
			t.Fatal(err)
		}
		symlinkOr(t, "..", filepath.Join(kiro, "skills", "root"))
		listDocs(t, h)
		p := strings.TrimPrefix(filepath.Join(kiro, "skills", "root", "SKILL.md"), "/")
		if rec := deletePath(t, h, p); rec.Code != http.StatusNotFound {
			t.Errorf("delete: status %d, want 404: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(kiro, "steering", "a.md")); err != nil {
			t.Errorf("the .kiro tree behind the link was touched: %v", err)
		}
	})
	t.Run("unlisted_path", func(t *testing.T) {
		h, work := docsDeleteServer(t)
		writeFile(t, work, "notes.md", "# Notes\n")
		listDocs(t, h)
		if rec := deletePath(t, h, strings.TrimPrefix(filepath.Join(work, "notes.md"), "/")); rec.Code != http.StatusNotFound {
			t.Errorf("delete: status %d, want 404: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(work, "notes.md")); err != nil {
			t.Errorf("a file no row lists was deleted: %v", err)
		}
	})
}

func mkfifoOr(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
}

// socketAt binds a Unix socket in a short directory and moves it to p, since a temp path can
// exceed the socket address length.
func socketAt(t *testing.T, p string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Skipf("unix socket unavailable: %v", err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	t.Cleanup(func() { _ = l.Close() })
	if err := os.Rename(filepath.Join(dir, "s"), p); err != nil {
		t.Skipf("cannot move the socket into place: %v", err)
	}
}

// TestKiroDocsDelete_AgentTwinThatIsNoFileLeavesNoRow pins that a fifo or socket wearing the
// twin's name is no agent file: the delete removes the row's own file and no row comes back.
func TestKiroDocsDelete_AgentTwinThatIsNoFileLeavesNoRow(t *testing.T) {
	cases := []struct {
		plant func(t *testing.T, kiro string)
		name  string
	}{
		{name: "fifo", plant: func(t *testing.T, kiro string) {
			mkfifoOr(t, filepath.Join(kiro, "agents", "pair.json"))
		}},
		{name: "socket", plant: func(t *testing.T, kiro string) {
			socketAt(t, filepath.Join(kiro, "agents", "pair.json"))
		}},
		{name: "link_to_a_fifo", plant: func(t *testing.T, kiro string) {
			mkfifoOr(t, filepath.Join(kiro, "shared", "pipe"))
			symlinkOr(t, filepath.Join(kiro, "shared", "pipe"), filepath.Join(kiro, "agents", "pair.json"))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, work := docsDeleteServer(t)
			kiro := filepath.Join(work, ".kiro")
			writeFile(t, kiro, "agents/pair.md", "---\nname: pair\n---\n")
			tc.plant(t, kiro)
			row := mustRow(t, listDocs(t, h), catAgent, "pair")
			if rec := deleteRow(t, h, &row); rec.Code != http.StatusOK {
				t.Fatalf("delete: status %d, want 200: %s", rec.Code, rec.Body.String())
			}
			requireGone(t, filepath.Join(kiro, "agents", "pair.md"))
			if d, ok := findDoc(docsByCategory(listDocs(t, h), catAgent), "pair"); ok {
				t.Errorf("the deleted agent is still listed: %+v", d)
			}
		})
	}
}

// TestKiroDocsDelete_ReportsTheRemovedFiles pins the one reaction every device refetches from: the delete hands the
// paths it removed to the file-change function and broadcasts nothing itself.
func TestKiroDocsDelete_ReportsTheRemovedFiles(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	writeFile(t, filepath.Join(work, ".kiro"), "skills/gone/SKILL.md", "---\nname: gone\n---\n")
	sensitive := filebrowse.NewSensitive(filepath.Join(base, "config"))
	files, err := filebrowse.New(sensitive, []filebrowse.Root{{Dir: work, Label: "KIRO_WORK_DIR"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []filebrowse.Change
	srv := docServer(work, WithSensitive(sensitive), WithDocDeleter(files),
		WithFileChanges(func(_ context.Context, ch filebrowse.Change) { got = append(got, ch) }))
	engine := &fakeEngine{}
	srv.agent = engine
	h := srv.routes()
	row := mustRow(t, listDocs(t, h), catSkill, "gone")
	if rec := deleteRow(t, h, &row); rec.Code != http.StatusOK {
		t.Fatalf("delete: status %d: %s", rec.Code, rec.Body.String())
	}
	want := filepath.Join(work, ".kiro", "skills", "gone")
	if len(got) != 1 || !slices.Equal(got[0].Paths, []string{want}) || got[0].From != "" {
		t.Errorf("file changes = %+v, want one naming %s", got, want)
	}
	if len(engine.events) != 0 {
		t.Errorf("events = %+v, want none: the file-change reaction broadcasts", engine.events)
	}
}

// TestKiroDocs_ListsASkillAddedOnDiskWithoutARestart pins live pickup through the memoized scan,
// including a skill whose directory, or a link to it, was listed before its SKILL.md landed.
func TestKiroDocs_ListsASkillAddedOnDiskWithoutARestart(t *testing.T) {
	h, work := docsDeleteServer(t)
	kiro := filepath.Join(work, ".kiro")
	writeFile(t, kiro, "skills/keep/SKILL.md", "---\nname: keep\n---\n")
	if err := os.MkdirAll(filepath.Join(kiro, "skills", "fresh"), 0o750); err != nil {
		t.Fatal(err)
	}
	if d, ok := findDoc(docsByCategory(listDocs(t, h), catSkill), "fresh"); ok {
		t.Errorf("an empty skill directory is a row: %+v", d)
	}
	writeFile(t, kiro, "skills/fresh/SKILL.md", "---\nname: fresh\ndescription: Just added\n---\n")
	if d := mustRow(t, listDocs(t, h), catSkill, "fresh"); d.Description != "Just added" {
		t.Errorf("fresh = %+v, want its manifest's description", d)
	}
	writeFile(t, kiro, "skills/other/SKILL.md", "---\nname: other\n---\n")
	mustRow(t, listDocs(t, h), catSkill, "other")

	if err := os.MkdirAll(filepath.Join(kiro, "shared", "linked"), 0o750); err != nil {
		t.Fatal(err)
	}
	symlinkOr(t, filepath.Join(kiro, "shared", "linked"), filepath.Join(kiro, "skills", "linked"))
	if d, ok := findDoc(docsByCategory(listDocs(t, h), catSkill), "linked"); ok {
		t.Errorf("a link to an empty directory is a row: %+v", d)
	}
	writeFile(t, kiro, "shared/linked/SKILL.md", "---\nname: linked\n---\n")
	mustRow(t, listDocs(t, h), catSkill, "linked")
}

// TestKiroDocs_AgentLinkListsOnlyWhenItsTargetIsARegularFile is the docs half of the shared
// agents/ rule: a link is an agent only when it resolves to a file.
func TestKiroDocs_AgentLinkListsOnlyWhenItsTargetIsARegularFile(t *testing.T) {
	cases := []struct {
		plant   func(t *testing.T, kiro string) string
		name    string
		wantRow bool
	}{
		{name: "dangling", plant: func(t *testing.T, kiro string) string {
			return filepath.Join(kiro, "shared", "missing.md")
		}},
		{name: "to_a_directory", plant: func(t *testing.T, kiro string) string {
			writeFile(t, kiro, "shared/dir/keep.txt", "x\n")
			return filepath.Join(kiro, "shared", "dir")
		}},
		{name: "to_a_fifo", plant: func(t *testing.T, kiro string) string {
			p := filepath.Join(kiro, "shared", "pipe")
			mkfifoOr(t, p)
			return p
		}},
		{name: "to_a_file", wantRow: true, plant: func(t *testing.T, kiro string) string {
			writeFile(t, kiro, "shared/real.md", "---\nname: linked\n---\n")
			return filepath.Join(kiro, "shared", "real.md")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, work := docsDeleteServer(t)
			kiro := filepath.Join(work, ".kiro")
			if err := os.MkdirAll(filepath.Join(kiro, "agents"), 0o750); err != nil {
				t.Fatal(err)
			}
			symlinkOr(t, tc.plant(t, kiro), filepath.Join(kiro, "agents", "linked.md"))
			want := 0
			if tc.wantRow {
				want = 1
			}
			if agents := docsByCategory(listDocs(t, h), catAgent); len(agents) != want {
				t.Errorf("agent rows = %+v, want %d", agents, want)
			}
		})
	}
}

// TestKiroDocs_LinkRowFollowsItsTargetWithoutAReload pins live pickup for a row built through a
// link: the target appearing, changing or vanishing changes nothing in the category directory itself.
func TestKiroDocs_LinkRowFollowsItsTargetWithoutAReload(t *testing.T) {
	hook := func(command string) string {
		return `{"version":"v1","hooks":[{"name":"a",` +
			`"trigger":"PostFileSave","action":{"type":"command","command":"` + command + `"}}]}`
	}
	description := func(d KiroDoc) string { return d.Description }
	cases := []struct {
		name     string
		category string
		link     string
		body     string
		edited   string
		field    func(KiroDoc) string
		want     string
	}{
		{
			name: "agent", category: catAgent, link: "agents/a.md", body: "---\nname: a\n---\n",
			edited: "---\nname: a\ndescription: edited\n---\n", field: description, want: "edited",
		},
		{
			name: "steering", category: catSteering, link: "steering/a.md", body: "---\nname: a\n---\n",
			edited: "---\nname: a\ndescription: edited\n---\n", field: description, want: "edited",
		},
		{
			name: "hook", category: catHook, link: "hooks/a.json", body: hook("echo"),
			edited: hook("true"), field: func(d KiroDoc) string { return d.Action }, want: "true",
		},
		{
			name: "prompt", category: catPrompt, link: "prompts/a.md", body: "# A\n",
			edited: "# Edited\n", field: description, want: "Edited",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, work := docsDeleteServer(t)
			kiro := filepath.Join(work, ".kiro")
			writeFile(t, kiro, "steering/keep.md", "---\nname: keep\n---\n")
			for _, dir := range []string{"shared", filepath.Dir(tc.link)} {
				if err := os.MkdirAll(filepath.Join(kiro, dir), 0o750); err != nil {
					t.Fatal(err)
				}
			}
			target := filepath.Join(kiro, "shared", filepath.Base(tc.link))
			symlinkOr(t, target, filepath.Join(kiro, filepath.FromSlash(tc.link)))
			if d, ok := findDoc(docsByCategory(listDocs(t, h), tc.category), "a"); ok {
				t.Fatalf("a dangling link is a row: %+v", d)
			}
			writeFile(t, kiro, "shared/"+filepath.Base(tc.link), tc.body)
			mustRow(t, listDocs(t, h), tc.category, "a")
			writeFile(t, kiro, "shared/"+filepath.Base(tc.link), tc.edited)
			// Linux stamps mtimes from a coarse clock, so the rewrite alone may leave the mtime unchanged.
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(target, later, later); err != nil {
				t.Fatal(err)
			}
			if got := tc.field(mustRow(t, listDocs(t, h), tc.category, "a")); got != tc.want {
				t.Errorf("after the target was edited the row shows %q, want %q", got, tc.want)
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if d, ok := findDoc(docsByCategory(listDocs(t, h), tc.category), "a"); ok {
				t.Errorf("the row outlived its link's target: %+v", d)
			}
		})
	}
}
