package asidefile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMove_KeepsTheFileUnderANameOfItsOwn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tabs.json")
	if err := os.WriteFile(path, []byte("torn"), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	moved, err := Move(path)
	if err != nil {
		t.Fatalf("Move: %v", err)
	}

	if data, err := os.ReadFile(moved); err != nil || string(data) != "torn" || !strings.HasPrefix(moved, path+infix) {
		t.Errorf("%s holds %q, %v; want the file as it was, beside its old name", moved, data, err)
	}
	if _, err := os.Lstat(path); !Absent(err) {
		t.Errorf("Lstat(%s) = %v, want it absent", path, err)
	}
}
