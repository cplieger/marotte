package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/tabs"
)

// KAS 3.9.0's pull params, as its resolvers send them.
const workspacePullParams = `{"sessionId":"sess-1"}`

func newWorkspaceTabStore(t *testing.T) *tabs.Store {
	t.Helper()
	st, err := tabs.NewStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatalf("tabs.NewStore: %v", err)
	}
	return st
}

func openWorkspaceTab(t *testing.T, st *tabs.Store, kind marotte.TabKind, ref string) {
	t.Helper()
	if _, _, _, err := st.Open(t.Context(), marotte.OpenTab{Kind: kind, Ref: ref}); err != nil {
		t.Fatalf("open %s tab %q: %v", kind, ref, err)
	}
}

func writeWorkspaceFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func symlinkWorkspace(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// pullWorkspace sends one KAS pull on the chat lane and answers the raw success result.
func pullWorkspace(t *testing.T, h *Runtime, br *respondingBridge, method string) []byte {
	t.Helper()
	id := int64(77)
	h.translateACPEvent("c1", h.originOf("c1"), &marotte.RPCResponse{
		Method: method,
		ID:     &id,
		Params: json.RawMessage(workspacePullParams),
	})
	select {
	case <-br.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("no response to %s", method)
	}
	br.respMu.Lock()
	got := br.response
	br.respMu.Unlock()
	if got.id != id {
		t.Fatalf("responded to id %d, want %d", got.id, id)
	}
	if got.err != nil {
		t.Fatalf("%s answered an error (%v): KAS reads any error as unavailable", method, got.err)
	}
	raw, err := json.Marshal(got.result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	return raw
}

func openFilePathsOf(t *testing.T, h *Runtime, br *respondingBridge) []string {
	t.Helper()
	raw := pullWorkspace(t, h, br, "_kiro/workspace/currently_open_files")
	var res struct {
		Paths *[]string `json:"paths"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("result %s is not an object: %v", raw, err)
	}
	if res.Paths == nil {
		t.Fatalf("result %s has no paths array", raw)
	}
	return *res.Paths
}

func assertPaths(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("paths = %q, want %q", got, want)
	}
}

// TestKiroWorkspaceOpenFiles_EditorAndSpecTabs pins tab-strip order, workspace-relative spellings, a spec
// tab's documents in the spec page's order (no non-.md file, no symlinked entry) and one entry per path.
func TestKiroWorkspaceOpenFiles_EditorAndSpecTabs(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	specDir := filepath.Join(ws, ".kiro", "specs", "feat")
	for _, f := range []string{"tasks.md", "design.md", "requirements.md", "notes.txt"} {
		writeWorkspaceFile(t, filepath.Join(specDir, f))
	}
	symlinkWorkspace(t, filepath.Join(specDir, "requirements.md"), filepath.Join(specDir, "alias.md"))
	writeWorkspaceFile(t, filepath.Join(ws, "a", "b.go"))

	st := newWorkspaceTabStore(t)
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(ws, "a", "b.go"))
	openWorkspaceTab(t, st, marotte.TabKindSpec, ".kiro/specs/feat")
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(specDir, "tasks.md"))
	h, br := hubForFSTest(t, ws, WithTabs(st))

	assertPaths(t, openFilePathsOf(t, h, br), []string{
		"a/b.go",
		".kiro/specs/feat/requirements.md",
		".kiro/specs/feat/design.md",
		".kiro/specs/feat/tasks.md",
	})
}

// TestKiroWorkspaceOpenFiles_NestedSpecsAbsent pins that no path feeds KAS a spec name it would resolve under
// the workspace root's .kiro/specs when the spec lives in a repository's .kiro.
func TestKiroWorkspaceOpenFiles_NestedSpecsAbsent(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	writeWorkspaceFile(t, filepath.Join(ws, "repo", ".kiro", "specs", "r", "tasks.md"))
	writeWorkspaceFile(t, filepath.Join(ws, "repo", ".kiro", "specs", "foo", "requirements.md"))
	writeWorkspaceFile(t, filepath.Join(ws, ".kiro", "specs", "foo", "requirements.md"))
	writeWorkspaceFile(t, filepath.Join(ws, "repo", "main.go"))
	// A file named `foo\bar.md`: KAS's pattern reads the backslash as a separator and names spec foo.
	backslashed := filepath.Join(ws, ".kiro", "specs", `foo\bar.md`)
	writeWorkspaceFile(t, backslashed)

	st := newWorkspaceTabStore(t)
	openWorkspaceTab(t, st, marotte.TabKindSpec, "repo/.kiro/specs/r")
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(ws, "repo", ".kiro", "specs", "r", "tasks.md"))
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(ws, "repo", "main.go"))
	openWorkspaceTab(t, st, marotte.TabKindSpec, ".kiro/specs/foo")
	openWorkspaceTab(t, st, marotte.TabKindSpec, "repo/.kiro/specs/foo")
	openWorkspaceTab(t, st, marotte.TabKindEditor, backslashed)
	h, br := hubForFSTest(t, ws, WithTabs(st))

	assertPaths(t, openFilePathsOf(t, h, br), []string{
		"repo/main.go",
		".kiro/specs/foo/requirements.md",
	})
}

// TestKiroWorkspaceOpenFiles_NamesNothingOutsideWorkspace pins the boundary: nothing outside the workspace,
// by spelling or by symlink, no file of the .kiro/settings mcp.json family, and no tab kind but editor and
// spec. The rest of a workspace .kiro stays named.
func TestKiroWorkspaceOpenFiles_NamesNothingOutsideWorkspace(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	outside := t.TempDir()
	writeWorkspaceFile(t, filepath.Join(outside, "secret.txt"))
	writeWorkspaceFile(t, filepath.Join(outside, ".kiro", "specs", "y", "tasks.md"))
	symlinkWorkspace(t, outside, filepath.Join(ws, "escape"))
	mcp := filepath.Join(ws, ".kiro", "settings", "mcp.json")
	writeWorkspaceFile(t, mcp)
	writeWorkspaceFile(t, filepath.Join(ws, "repo", ".kiro", "settings", "mcp.json.bak"))
	temp := filepath.Join(ws, ".kiro", "settings", filesafe.TempName())
	writeWorkspaceFile(t, temp)
	symlinkWorkspace(t, mcp, filepath.Join(ws, "innocent.json"))
	writeWorkspaceFile(t, filepath.Join(ws, ".kiro", "specs", "feat", "tasks.md"))
	writeWorkspaceFile(t, filepath.Join(ws, ".kiro", "steering", "x.md"))
	writeWorkspaceFile(t, filepath.Join(ws, "ok.txt"))

	st := newWorkspaceTabStore(t)
	for _, ref := range []string{
		filepath.Join(outside, "secret.txt"),
		ws + "/../" + filepath.Base(outside) + "/secret.txt",
		filepath.Join(ws, "escape", "secret.txt"),
		mcp,
		filepath.Join(ws, "repo", ".kiro", "settings", "mcp.json.bak"),
		temp,
		filepath.Join(ws, "innocent.json"),
		ws,
		filepath.Join(ws, "ok.txt"),
		filepath.Join(ws, ".kiro", "steering", "x.md"),
	} {
		openWorkspaceTab(t, st, marotte.TabKindEditor, ref)
	}
	openWorkspaceTab(t, st, marotte.TabKindWeb, "https://example.com/ok.txt")
	openWorkspaceTab(t, st, marotte.TabKindChat, "c1")
	openWorkspaceTab(t, st, marotte.TabKindSpec, "../"+filepath.Base(outside)+"/.kiro/specs/y")
	openWorkspaceTab(t, st, marotte.TabKindSpec, filepath.Join(ws, ".kiro", "specs", "feat"))
	h, br := hubForFSTest(t, ws, WithTabs(st))

	assertPaths(t, openFilePathsOf(t, h, br), []string{"ok.txt", ".kiro/steering/x.md"})
}

// TestKiroWorkspaceOpenFiles_SkipsKiroHomeAndConfigDir pins that kiro-cli's state directory and marotte's
// config directory are never named, by either spelling, even in a layout that puts them in the workspace.
// Not parallel: KiroHome follows HOME.
func TestKiroWorkspaceOpenFiles_SkipsKiroHomeAndConfigDir(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("HOME", filepath.Join(ws, "home"))
	cfg := filepath.Join(ws, "cfg")
	writeWorkspaceFile(t, filepath.Join(ws, "home", ".kiro", "settings", "cli.json"))
	writeWorkspaceFile(t, filepath.Join(cfg, "config.json"))
	symlinkWorkspace(t, filepath.Join(ws, "home", ".kiro"), filepath.Join(ws, "kirolink"))
	writeWorkspaceFile(t, filepath.Join(ws, "home", "notes.txt"))

	st := newWorkspaceTabStore(t)
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(ws, "home", ".kiro", "settings", "cli.json"))
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(cfg, "config.json"))
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(ws, "kirolink", "settings", "cli.json"))
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(ws, "home", "notes.txt"))
	h, br := hubForFSTest(t, ws, WithTabs(st), WithConfigDir(cfg))

	assertPaths(t, openFilePathsOf(t, h, br), []string{"home/notes.txt"})
}

// TestKiroWorkspaceOpenFiles_EmptyIsAnArray pins `{"paths":[]}`: KAS reads `paths` only when it is a key.
func TestKiroWorkspaceOpenFiles_EmptyIsAnArray(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string][]Option{
		"no tabs":  {WithTabs(newWorkspaceTabStore(t))},
		"no store": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, br := hubForFSTest(t, t.TempDir(), opts...)
			raw := pullWorkspace(t, h, br, "_kiro/workspace/currently_open_files")
			if string(raw) != `{"paths":[]}` {
				t.Errorf("result = %s, want {\"paths\":[]}", raw)
			}
		})
	}
}

// TestKiroWorkspaceActiveFile_AnswersNoPath pins an object without `path`: KAS then leaves activeFile unset and
// reads the open files. null would count as a rejected pull.
func TestKiroWorkspaceActiveFile_AnswersNoPath(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	writeWorkspaceFile(t, filepath.Join(ws, "a.go"))
	st := newWorkspaceTabStore(t)
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(ws, "a.go"))
	h, br := hubForFSTest(t, ws, WithTabs(st))

	raw := pullWorkspace(t, h, br, "_kiro/workspace/active_file")
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		t.Fatalf("result %s is not a JSON object", raw)
	}
	if _, ok := obj["path"]; ok {
		t.Errorf("result %s carries a path", raw)
	}
}

// TestKiroWorkspacePulls_RunHostLane pins both pulls answered on a run's host session. A step session takes its
// step's agent as its mode, so a step whose agent is spec, quick-spec or bug-fix pulls before its turns.
func TestKiroWorkspacePulls_RunHostLane(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	writeWorkspaceFile(t, filepath.Join(ws, "a.go"))
	st := newWorkspaceTabStore(t)
	openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(ws, "a.go"))
	h, _, br := newTestHubIn(ws, WithTabs(st))
	host := marotte.RunHostChatID("wf_1")
	h.insertBridgeNow(host, testBridge(br, bridgeReady))

	want := map[string]string{
		"_kiro/workspace/active_file":          `{}`,
		"_kiro/workspace/currently_open_files": `{"paths":["a.go"]}`,
	}
	ids := map[string]int64{"_kiro/workspace/active_file": 11, "_kiro/workspace/currently_open_files": 12}
	for method, id := range ids {
		msg := &marotte.RPCResponse{Method: method, ID: &id, Params: json.RawMessage(workspacePullParams)}
		h.dispatch(t.Context(), host, h.originOf(host), msg)
	}
	deadline := time.Now().Add(5 * time.Second)
	for method, id := range ids {
		resp, ok := br.responseTo(id)
		for !ok && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
			resp, ok = br.responseTo(id)
		}
		if !ok {
			t.Fatalf("%s on the run host lane: no response", method)
		}
		if resp.err != nil {
			t.Fatalf("%s on the run host lane answered %v", method, resp.err)
		}
		raw, err := json.Marshal(resp.result)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != want[method] {
			t.Errorf("%s = %s, want %s", method, raw, want[method])
		}
	}
}
