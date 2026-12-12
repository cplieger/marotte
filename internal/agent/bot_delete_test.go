package agent

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// TestDeleteChat_ABotLeavesNothingNamingItsID pins that a Bot's memory file is in its chat directory, so delete_chat of
// a started Bot whose door made the file removes the folder with the chat, and once its teardown ends nothing under
// the chats directory or the home names the id.
func TestDeleteChat_ABotLeavesNothingNamingItsID(t *testing.T) {
	h, cs := botRuntime(t, reporting(marotte.BotRoleID, marotte.DefaultModeID, marotte.BotRoleID))
	seedModeChat(t, cs, "c1", true, false)
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("open the Bot: %v", err)
	}
	chatDir, file := botMemoryOf(t, cs)
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the Bot's memory file in its chat directory: %v", err)
	}

	if rec := postCmd(t, h, deleteCmd(t, h, "c1")); rec.Code != http.StatusOK {
		t.Fatalf("delete_chat = %d %s, want 200", rec.Code, rec.Body)
	}
	awaitTeardown(t, h, "c1")

	if _, err := os.Lstat(chatDir); !os.IsNotExist(err) {
		t.Errorf("the chat directory after the delete: lstat %v, want it gone", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{cs.Dir(), home} {
		err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if filepath.Base(path) == "c1" {
				t.Errorf("%s names the deleted Bot", path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}
