package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A KIRO_HOME relocated into the workspace keeps its key folder out of every agent file verb, as the file browser does.
func TestConfine_RefusesTheKiroHomeKeys(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	keys := filepath.Join(work, "kiro-state", "keys")
	if err := os.MkdirAll(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, "gateway.json"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	lt := &lifetime{
		workDir: work, workRoot: root, settings: testsupport.Settings(t, `{}`),
		sensitive: filebrowse.NewSensitive(t.TempDir()).WithProtectedDirs(keys),
	}
	for _, tc := range []struct {
		p      string
		access fsAccess
	}{
		{"kiro-state/keys/gateway.json", fsRead},
		{filepath.Join(keys, "gateway.json"), fsRead},
		{"kiro-state/keys/new.json", fsWrite},
		{"kiro-state/keys", fsRead},
		{"kiro-state/keys/gateway.json", fsUnlink},
	} {
		if _, err := lt.confine(tc.p, tc.access); !errors.Is(err, errProtectedPath) {
			t.Errorf("confine(%s, %d) err = %v, want errProtectedPath", tc.p, tc.access, err)
		}
	}
	if target, err := lt.confine("kiro-state", fsRead); err != nil {
		t.Errorf("confine(kiro-state) err = %v, want the folder itself allowed", err)
	} else {
		target.release()
	}
}

const keySentinel = "SENTINEL-KEY"

// kiroHomeInWork writes work/kiro-state with keys/gateway.json holding keySentinel and settings/ordinary.json, and
// returns the WithSensitive option protecting keys/.
func kiroHomeInWork(t *testing.T, work string) Option {
	t.Helper()
	keys := filepath.Join(work, "kiro-state", "keys")
	for name, body := range map[string]string{
		filepath.Join(keys, "gateway.json"):                            keySentinel,
		filepath.Join(work, "kiro-state", "settings", "ordinary.json"): "{}",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return WithSensitive(filebrowse.NewSensitive(t.TempDir()).WithProtectedDirs(keys))
}

func TestKiroFSReadDirectory_HidesTheKiroHomeKeys(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	h, br := hubForFSTest(t, work, kiroHomeInWork(t, work))

	h.inbound.respondKiroFSReadDirectory(t.Context(), "c1", h.originOf("c1"), kiroFSMsg(t, 1, methodKiroFSReadDirectory, "kiro-state"))
	<-br.done
	body, ok := br.response.result.(kiroReadDirBody)
	if br.response.err != nil || !ok {
		t.Fatalf("answer = (%v, %v), want a listing", br.response.result, br.response.err)
	}
	got := map[string]bool{}
	for _, e := range body.Entries {
		got[e.Name] = true
	}
	if got["keys"] || !got["settings"] {
		t.Errorf("listing of kiro-state = %v, want settings without keys", body.Entries)
	}
}

func TestKiroSearch_HidesTheKiroHomeKeys(t *testing.T) {
	stageRipgrep(t, `case "$1" in
--files) printf '%s\n' ./kiro-state/keys/gateway.json ./kiro-state/settings/ordinary.json ;;
*) printf '%s\n' '{"type":"match","data":{"path":{"text":"./kiro-state/keys/gateway.json"},"lines":{"text":"`+keySentinel+`\n"},"line_number":1}}' \
  '{"type":"match","data":{"path":{"text":"./kiro-state/settings/ordinary.json"},"lines":{"text":"`+keySentinel+`\n"},"line_number":1}}' ;;
esac`)
	for method, params := range map[string]map[string]any{
		methodKiroFindFiles:  {"sessionId": "sess_1", "pattern": "**/*.json", "maxResults": 11},
		methodKiroTextSearch: {"sessionId": "sess_1", "pattern": keySentinel, "caseSensitive": true},
	} {
		t.Run(method, func(t *testing.T) {
			work := t.TempDir()
			h, br := hubForFSTest(t, work, kiroHomeInWork(t, work))
			h.inbound.trackKiroSearch("c1", h.originOf("c1"), kiroSearchMsg(t, 1, method, params))()
			got, err := awaitSearchAnswer(t, br)
			if err != nil || strings.Contains(got, "gateway.json") || !strings.Contains(got, "kiro-state/settings/ordinary.json") {
				t.Errorf("answer = (%s, %v), want ordinary.json without gateway.json", got, err)
			}
		})
	}
}

// The command dispatcher's mention reader gets the runtime's deny list, so a mention of the key carries none of its bytes.
func TestPrompt_AMentionOfTheKiroHomeKeysCarriesNoKeyBytes(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "notes.txt"), []byte("remember the milk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, _, br, _ := idleAfterFirstTurn(t, work, kiroHomeInWork(t, work))

	rec := postCmd(t, h, marotte.ClientCommand{
		Type: marotte.CmdPrompt, ChatID: "c1",
		Payload: json.RawMessage(`{"text":"read #[[file:kiro-state/keys/gateway.json]] #[[file:notes.txt]]","message_id":"m-key"}`),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("prompt = %d %s, want 200", rec.Code, rec.Body.String())
	}
	prompted := awaitBridge(t, br, "no prompt carried message m-key", func(r callRecord) bool { return r.last(marotte.MethodPrompt).params["messageId"] == "m-key" })
	raw, err := json.Marshal(prompted.last(marotte.MethodPrompt).params[marotte.KeyPrompt])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), keySentinel) || !strings.Contains(string(raw), "remember the milk") {
		t.Errorf("prompt blocks = %s, want notes.txt's text without the key's bytes", raw)
	}
}

// The open-files answer, which KAS writes into the spec prompt, names no tab under the key folder: by its own path, by
// a link into it, or after the folder moved within the workspace.
func TestKiroWorkspaceOpenFiles_NamesNoKiroHomeKey(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	protect := kiroHomeInWork(t, work)
	writeWorkspaceFile(t, filepath.Join(work, "notes.txt"))
	symlinkWorkspace(t, filepath.Join("kiro-state", "keys", "gateway.json"), filepath.Join(work, "key-link.json"))
	st := newWorkspaceTabStore(t)
	for _, rel := range []string{"kiro-state/keys/gateway.json", "key-link.json", "moved/gateway.json", "kiro-state/settings/ordinary.json", "notes.txt"} {
		openWorkspaceTab(t, st, marotte.TabKindEditor, filepath.Join(work, rel))
	}
	h, br := hubForFSTest(t, work, protect, WithTabs(st))
	want := []string{"kiro-state/settings/ordinary.json", "notes.txt"}
	assertPaths(t, openFilePathsOf(t, h, br), want)

	if err := os.Rename(filepath.Join(work, "kiro-state", "keys"), filepath.Join(work, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(work, "kiro-state", "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	assertPaths(t, openFilePathsOf(t, h, br), want)
}
