package chat

import (
	"os"
	"path/filepath"
	"testing"
)

// A link at a Bot's bot.json would let the store compare its copy with another file.
func TestOpenChatFile_RefusesASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte(`{"id":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, botFileName)
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unsupported here: %v", err)
	}
	f, err := openChatFile(link)
	if err == nil {
		f.Close()
		t.Error("openChatFile followed a symlink")
	}
}
