package forges

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/slogx/capture"
)

// A widened store directory serves a credential, and its wider reach is logged
// as a warning: filesafe refuses only a wrong file.
func TestOpenCredentialStore_AWidenedDirectoryServesAndWarns(t *testing.T) {
	cfg := t.TempDir()
	dir := filepath.Join(cfg, credentialStoreDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	logs := capture.Default(t)

	store, reason := openCredentialStore(cfg)
	if store == nil {
		t.Fatalf("openCredentialStore over a group-readable directory = nil (%s), want a store", reason)
	}
	if err := store.Save("k", rotatingCredential("https://forge.test", time.Minute)); err != nil {
		t.Fatalf("Save over a group-readable directory = %v, want it stored", err)
	}
	if _, ok, err := store.Load("k"); err != nil || !ok {
		t.Errorf("Load over a group-readable directory = (found %v, %v), want the saved credential", ok, err)
	}
	warned := false
	for _, r := range logs.Records() {
		warned = warned || r.Level == slog.LevelWarn
	}
	if !warned {
		t.Error("a group-readable store directory logged no warning")
	}
}

func TestOpenCredentialStore_ALinkedDirectoryDegradesWithAReason(t *testing.T) {
	cfg := t.TempDir()
	unopenableStore(t, cfg)
	dir := filepath.Join(cfg, credentialStoreDir)

	store, reason := openCredentialStore(cfg)
	if store != nil {
		t.Fatal("openCredentialStore over a symlinked directory returned a store")
	}
	for _, want := range []string{dir, "not a symlink or a file"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q does not name %q", reason, want)
		}
	}
	if info, err := os.Lstat(dir); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("store link after a refused open = %v (%v), want it left as found", info, err)
	}
}

func TestOpenCredentialStore_CreatesThePrivateDirectory(t *testing.T) {
	cfg := t.TempDir()
	store, reason := openCredentialStore(cfg)
	if store == nil {
		t.Fatalf("openCredentialStore on a fresh config dir: %s", reason)
	}
	info, err := os.Stat(filepath.Join(cfg, credentialStoreDir))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("store directory mode = %#o, want 0700", mode)
	}
}

// The git helper names why the store could not be opened in marotte's words,
// never with forgeapi's text, which names the store's path.
func TestStoreFault_NamesEachRefusalInMarottesWords(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("credential directory /c/forge-store: %w", fs.ErrPermission), "permission denied"},
		{fmt.Errorf("credential directory /c/forge-store: %w", fs.ErrNotExist), "its folder does not exist"},
		{fmt.Errorf("credential directory /c/forge-store: %w", creds.ErrDirNotPrivate), "its folder is owned by another user"},
		{errors.New("credential directory /c/forge-store: a symlink"), "its folder must be a directory this process owns, not a symlink or a file"},
	} {
		if got := storeFault(tc.err); got != tc.want {
			t.Errorf("storeFault(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
