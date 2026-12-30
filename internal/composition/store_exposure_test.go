package composition

import (
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/store"
)

func TestBrowseSensitive_HidesTheStoreAndItsBackups(t *testing.T) {
	configDir := t.TempDir()
	sensitive := browseSensitive(configDir, filepath.Join(configDir, "home", ".kiro"), nil, nil)
	for _, dir := range []string{store.DirName, store.BackupDir} {
		if file := filepath.Join(configDir, dir, "chats.db"); !sensitive.Blocks(file) {
			t.Errorf("Blocks(%q) = false, want true: every chat is in it", file)
		}
	}
}
