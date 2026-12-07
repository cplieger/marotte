package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestRemoveWalksProposedTree pins Remove step 3: the tree as it will be after the removal is walked as a Save's
// is, so a reachable file ssh's mode rule refuses, or a directive marotte cannot evaluate, stops the Remove with
// marotte.conf byte-identical.
func TestRemoveWalksProposedTree(t *testing.T) {
	t.Parallel()
	cases := []struct {
		plant func(t *testing.T, dir string)
		want  error
		file  string
		name  string
	}{
		{
			name: "unreadable file",
			plant: func(t *testing.T, dir string) {
				t.Helper()
				p := filepath.Join(dir, "config.d", "00-a.conf")
				writeFile(t, p, "# shared\n", 0o600)
				if err := os.Chmod(p, 0o666); err != nil {
					t.Fatal(err)
				}
			},
			want: errConfigUnreadable,
			file: "config.d/00-a.conf",
		},
		{
			name: "unsupported directive",
			plant: func(t *testing.T, dir string) {
				t.Helper()
				writeFile(t, filepath.Join(dir, configName), includeLine+"\nMatch exec=true\n  User x\n", 0o600)
			},
			want: errConfigUnsupported,
			file: configName,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir := newTestService(t, Config{})
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, configName), includeLine+"\n", 0o600)
			saveHosts(t, s, "web0", "web1")
			rev := revisionOf(t, s, "web1")
			managed := filepath.Join(dir, managedName)
			before := readFile(t, managed)
			tc.plant(t, dir)
			err := s.removeHost(t.Context(), "web1", rev)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			var file string
			if errors.Is(err, errConfigUnreadable) {
				file = refusalBody(errConfigUnreadable, ReasonConfigUnreadable, err).File
			} else {
				file = refusalBody(errConfigUnsupported, ReasonConfigUnsupported, err).File
			}
			if file != tc.file {
				t.Errorf("file = %q, want %q", file, tc.file)
			}
			if got := readFile(t, managed); got != before {
				t.Errorf("marotte.conf changed:\n%s\nwant\n%s", got, before)
			}
		})
	}
}
