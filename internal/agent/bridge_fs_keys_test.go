package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/filebrowse"
)

// A KIRO_HOME relocated into the workspace keeps its key folder out of every agent file verb, as the file browser does.
func TestConfine_RefusesTheKiroHomeKeys(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	keys := filepath.Join(work, "kiro-state", "keys")
	if err := os.MkdirAll(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, "gateway.json"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	lt := &lifetime{
		workDir: work, workRoot: root,
		sensitive: filebrowse.NewSensitive(t.TempDir()).WithProtectedDirs(keys),
	}
	for _, tc := range []struct {
		p      string
		access fsAccess
	}{
		{"kiro-state/keys/gateway.json", fsRead},
		{filepath.Join(keys, "gateway.json"), fsRead},
		{"kiro-state/keys/new.json", fsWrite},
		{"kiro-state/keys", fsRead},
		{"kiro-state/keys/gateway.json", fsUnlink},
	} {
		if _, err := lt.confine(t.Context(), tc.p, tc.access); !errors.Is(err, errProtectedPath) {
			t.Errorf("confine(%s, %d) err = %v, want errProtectedPath", tc.p, tc.access, err)
		}
	}
	if target, err := lt.confine(t.Context(), "kiro-state", fsRead); err != nil {
		t.Errorf("confine(kiro-state) err = %v, want the folder itself allowed", err)
	} else {
		target.release()
	}
}
