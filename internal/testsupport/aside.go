package testsupport

import (
	"path/filepath"
	"testing"
)

// Aside is the path of the copy that asidefile.Move left of name in dir, "" for none.
func Aside(t testing.TB, dir, name string) string {
	t.Helper()
	all, err := filepath.Glob(filepath.Join(dir, name+".unreadable-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		return ""
	}
	return all[0]
}
