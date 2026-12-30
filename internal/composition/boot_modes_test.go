package composition

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

func permOf(t *testing.T, path string) fs.FileMode {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestCloseSSHDir(t *testing.T) {
	const closed = "~/.ssh could be entered by others, which ssh refuses; it is closed now"
	for name, tc := range map[string]struct {
		// plant makes ssh and answers the folder whose mode counts.
		plant func(t *testing.T, ssh string) string
		want  fs.FileMode
		log   string
	}{
		"open to others": {
			plant: func(t *testing.T, ssh string) string { t.Helper(); mkdirMode(t, ssh, 0o755); return ssh },
			want:  0o700, log: closed,
		},
		"closed": {
			plant: func(t *testing.T, ssh string) string { t.Helper(); mkdirMode(t, ssh, 0o700); return ssh },
			want:  0o700,
		},
		"narrower than ssh needs": {
			plant: func(t *testing.T, ssh string) string { t.Helper(); mkdirMode(t, ssh, 0o500); return ssh },
			want:  0o700, log: closed,
		},
		"a link": {
			plant: func(t *testing.T, ssh string) string {
				t.Helper()
				outside := filepath.Join(t.TempDir(), "outside")
				mkdirMode(t, outside, 0o755)
				if err := os.Symlink(outside, ssh); err != nil {
					t.Fatal(err)
				}
				return outside
			},
			want: 0o755, log: "the mode of ~/.ssh could not be set",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ssh := filepath.Join(t.TempDir(), ".ssh")
			dir := tc.plant(t, ssh)
			logs := captureDefaultLogger(t)

			closeSSHDir(ssh)

			if got := permOf(t, dir); got != tc.want {
				t.Errorf("mode = %04o, want %04o", got, tc.want)
			}
			out := logs.String()
			if tc.log == "" && out != "" || !strings.Contains(out, tc.log) || strings.Contains(out, ssh) {
				t.Errorf("logs = %q, want %q and no path", out, tc.log)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		ssh := filepath.Join(t.TempDir(), ".ssh")
		logs := captureDefaultLogger(t)

		closeSSHDir(ssh)

		if logs.Len() != 0 || !absent(ssh) {
			t.Errorf("logs = %q, made %v; want silence and no folder", logs, !absent(ssh))
		}
	})
}

// claimLayout is the image's layout, every folder open to all: HOME and the tools below the config folder.
func claimLayout(t *testing.T) (cfg *Config, ssh string) {
	t.Helper()
	config := filepath.Join(t.TempDir(), "config")
	home := filepath.Join(config, "home")
	ssh = filepath.Join(home, ".ssh")
	for _, dir := range []string{config, filepath.Join(config, "tools", "bin"), home, filepath.Join(home, ".kiro"), filepath.Join(home, ".cache"), ssh} {
		mkdirMode(t, dir, 0o777)
	}
	testhome.SetVar(t, "HOME", home)
	return &Config{ConfigDir: config, Tools: toolsRoot{dir: filepath.Join(config, "tools")}}, ssh
}

func TestClaimFolders_ClosesSSHAlone(t *testing.T) {
	cfg, ssh := claimLayout(t)
	before := modesBelow(t, cfg.ConfigDir)
	captureDefaultLogger(t)

	roots, err := claimFolders(cfg)
	if err != nil {
		t.Fatalf("claimFolders = %v", err)
	}
	t.Cleanup(roots.release)

	after := modesBelow(t, cfg.ConfigDir)
	for path, mode := range before {
		want := mode
		if path == ssh {
			want = fs.ModeDir | 0o700
		}
		if after[path] != want {
			t.Errorf("%s has mode %v, want %v", path, after[path], want)
		}
	}
}

// A second marotte is refused before it changes anything in the folders of the first.
func TestClaimFolders_ARefusedClaimLeavesSSHAlone(t *testing.T) {
	cfg, ssh := claimLayout(t)
	captureDefaultLogger(t)
	first, err := claimFolders(cfg)
	if err != nil {
		t.Fatalf("Setup: claimFolders = %v", err)
	}
	t.Cleanup(first.release)
	mkdirMode(t, ssh, 0o755)

	if second, err := claimFolders(cfg); err == nil {
		second.release()
		t.Fatal("a second claim of the same folders succeeded, want it refused")
	}

	if got := permOf(t, ssh); got != 0o755 {
		t.Errorf(".ssh has mode %04o after the refused claim, want 0755 kept", got)
	}
}
