package composition

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/workspace"
)

func TestLogBootPaths_NamesOnlyAcceptedAndClaimedRoots(t *testing.T) {
	cases := map[string]struct {
		setup         func(t *testing.T) (kiroHome string)
		wantKiroHome  string
		wantKiroIsArg bool
	}{
		"KIRO_HOME above HOME is ignored": {
			setup: func(t *testing.T) string {
				root := filepath.Join(t.TempDir(), "review-marker")
				t.Setenv("KIRO_HOME", root)
				t.Setenv("HOME", filepath.Join(root, "home"))
				return workspace.KiroHome()
			},
			wantKiroHome: "HOME/.kiro",
		},
		"a KIRO_HOME that cannot be claimed": {
			setup: func(t *testing.T) string {
				file := filepath.Join(t.TempDir(), "review-marker")
				if err := os.WriteFile(file, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("KIRO_HOME", filepath.Join(file, "kiro"))
				t.Setenv("HOME", t.TempDir())
				return filepath.Join(file, "kiro")
			},
			wantKiroHome: "unclaimed",
		},
		"a taken and claimed KIRO_HOME": {
			setup: func(t *testing.T) string {
				dir := filepath.Join(t.TempDir(), "kiro")
				t.Setenv("KIRO_HOME", dir)
				t.Setenv("HOME", t.TempDir())
				return dir
			},
			wantKiroIsArg: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kiroHome := tc.setup(t)
			config := t.TempDir()
			logs := captureClaimLogs(t)
			held := mustClaim(t, ownedRoot{roleConfigDir, config}, ownedRoot{roleKiroHome, kiroHome})

			logBootPaths(&Config{ConfigDir: config, WorkDir: t.TempDir()}, held)

			got := logs.String()
			want := "kiro_home=" + tc.wantKiroHome
			if tc.wantKiroIsArg {
				want = "kiro_home=" + kiroHome
			}
			if strings.Contains(got, "review-marker") || !strings.Contains(got, want) ||
				!strings.Contains(got, "config_dir="+config) {
				t.Errorf("logs = %q, want %s, the claimed config_dir and no refused path", got, want)
			}
		})
	}
}

func TestLogBootPaths_AnUnclaimedConfigDirIsNotPrinted(t *testing.T) {
	file := filepath.Join(t.TempDir(), "review-marker")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(file, "config")
	t.Setenv("KIRO_HOME", "")
	logs := captureClaimLogs(t)
	held := mustClaim(t, ownedRoot{roleConfigDir, config})

	logBootPaths(&Config{ConfigDir: config, WorkDir: t.TempDir()}, held)

	if got := logs.String(); strings.Contains(got, "review-marker") || !strings.Contains(got, "config_dir=unclaimed") {
		t.Errorf("logs = %q, want config_dir=unclaimed and no refused path", got)
	}
}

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
