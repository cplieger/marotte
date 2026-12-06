package composition

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHealBootModes_NamesAFolderOnlyByItsOwnSetting(t *testing.T) {
	cases := map[string]struct {
		// layout plants the folders below kiro and returns the tools dir.
		layout  func(t *testing.T, kiro string) string
		wantDir string
	}{
		"a tools folder symlinked below KIRO_HOME": {
			layout: func(t *testing.T, kiro string) string {
				tools := filepath.Join(kiro, "review-marker")
				if err := os.Symlink(t.TempDir(), tools); err != nil {
					t.Fatal(err)
				}
				return tools
			},
			wantDir: toolsDirVar,
		},
		"a symlink between KIRO_HOME and the tools folder": {
			layout: func(t *testing.T, kiro string) string {
				outside := t.TempDir()
				mkdirMode(t, filepath.Join(outside, "tools"), 0o755)
				if err := os.Symlink(outside, filepath.Join(kiro, "review-marker")); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(kiro, "review-marker", "tools")
			},
			wantDir: "a folder below KIRO_HOME",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kiro := filepath.Join(t.TempDir(), "kiro")
			mkdirMode(t, kiro, 0o755)
			tools := tc.layout(t, kiro)
			logs := captureDefaultLogger(t)

			healBootModes(t.TempDir(), tools, t.TempDir(), kiro)

			var dirs []string
			for _, rec := range modeLogs(t, logs) {
				dirs = append(dirs, rec.Dir)
			}
			if strings.Contains(logs.String(), "review-marker") || len(dirs) != 1 || dirs[0] != tc.wantDir {
				t.Errorf("logged folders %q (logs %q), want only %q and no path fragment", dirs, logs.String(), tc.wantDir)
			}
		})
	}
}

func TestFolderLabels_NameAPathByItsDeepestSetting(t *testing.T) {
	tools := filepath.Join(t.TempDir(), "tools")
	config := filepath.Join(tools, "review-marker")
	labels := folderLabels{{toolsDirVar, tools}, {configDirVar, config}}

	if got, want := labels.of(filepath.Join(config, "bin")), configDirVar+"/bin"; got != want {
		t.Errorf("of(config/bin) = %q, want %q", got, want)
	}
	if got, want := labels.replaceIn(filepath.Join(config, "bin")+" is writable"), configDirVar+"/bin is writable"; got != want {
		t.Errorf("replaceIn = %q, want %q", got, want)
	}
}
