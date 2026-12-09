package command

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/filebrowse"
)

// A KIRO_HOME relocated into the workspace keeps its key folder out of a prompt's file, folder and spec mentions and
// out of an attachment, as the file browser does.
func TestBuildPromptBlocks_MentionRefusesTheKiroHomeKeys(t *testing.T) {
	ws := testWorkspace(t)
	home := filepath.Join(ws.Dir, "kiro-state")
	deny := filebrowse.NewSensitive(ws.ConfigDir).WithProtectedDirs(filepath.Join(home, "keys"))
	ws.Sensitive = &deny
	writeFile(t, ws.Dir, "kiro-state/keys/gateway.json", "SENTINEL-KEY")
	writeFile(t, ws.Dir, "kiro-state/settings.json", "{}")

	for _, token := range []string{
		"#[[file:kiro-state/keys/gateway.json]]",
		"#[[file:" + filepath.Join(home, "keys", "gateway.json") + "]]",
		"#[[folder:kiro-state/keys]]",
	} {
		got := mentionText(t, BuildPromptBlocks(t.Context(), "see "+token, nil, 0, ws, nil), token)
		if strings.Contains(got, "SENTINEL") || !strings.Contains(got, "(a protected path)") {
			t.Errorf("%s = %q, want the key refused", token, got)
		}
	}
	token := "#[[folder:kiro-state]]"
	got := mentionText(t, BuildPromptBlocks(t.Context(), "see "+token, nil, 0, ws, nil), token)
	if strings.Contains(got, "keys") || !strings.Contains(got, "settings.json") {
		t.Errorf("%s = %q, want settings.json listed and keys/ left out", token, got)
	}
	if _, _, _, err := ws.openAttachment(filepath.Join(home, "keys", "gateway.json")); err == nil {
		t.Error("openAttachment opened the gateway key")
	}
}
