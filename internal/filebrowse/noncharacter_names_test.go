package filebrowse

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// A listed name can hold a Unicode noncharacter, and the client sends it back unchanged in the body.
const noncharName = "a\uffffb"

func TestFileActions_DeleteAndRenameANameHoldingANoncharacter(t *testing.T) {
	h, dir, _ := testDir(t)
	file := filepath.Join(dir, noncharName)
	writeTestFile(t, file, "x")

	if code, msg := postAction(t, h, actRename, file, noncharName+".txt"); code != http.StatusOK {
		t.Fatalf("rename %q = %d %q, want 200", noncharName, code, msg)
	}
	renamed := filepath.Join(dir, noncharName+".txt")
	if got := readTestFile(t, renamed); got != "x" {
		t.Fatalf("renamed file = %q, want %q", got, "x")
	}
	if code, msg := postAction(t, h, actDelete, renamed, ""); code != http.StatusOK {
		t.Fatalf("delete %q = %d %q, want 200", renamed, code, msg)
	}
	if _, err := os.Lstat(renamed); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%q still there after delete: %v", renamed, err)
	}
}

func TestHandleDownloadZip_ANameHoldingANoncharacter(t *testing.T) {
	h, dir, prefix := testDir(t)
	writeTestFile(t, filepath.Join(dir, noncharName), "alpha")

	rec := postReq(t, h, "/api/files/download", "{\"paths\":[\""+prefix+"/"+noncharName+"\"]}")
	if rec.Code != http.StatusOK {
		t.Fatalf("download = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := zipNames(t, rec.Body.Bytes()); got[noncharName] != "alpha" {
		t.Errorf("zip entries = %v, want %q archived", got, noncharName)
	}
}
