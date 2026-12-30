package composition

import (
	"path/filepath"
	"testing"
)

func TestFolderLabels_NameAPathByItsDeepestSetting(t *testing.T) {
	tools := filepath.Join(t.TempDir(), "tools")
	config := filepath.Join(tools, "review-marker")
	labels := folderLabels{{toolsDirVar, tools}, {configDirVar, config}}

	if got, want := labels.replaceIn(filepath.Join(config, "bin")+" is writable"), configDirVar+"/bin is writable"; got != want {
		t.Errorf("replaceIn = %q, want %q", got, want)
	}
}
