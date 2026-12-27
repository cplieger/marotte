package forges

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustOpenCredentialStore(t *testing.T, configDir string) *credentialStore {
	t.Helper()
	cs, reason := openCredentialStore(t.Context(), configDir)
	if cs == nil {
		t.Fatalf("openCredentialStore(%s): %s", configDir, reason)
	}
	return cs
}

func closeCredentialStore(t *testing.T, cs *credentialStore) {
	t.Helper()
	if err := cs.close(); err != nil {
		t.Fatalf("close the credential store: %v", err)
	}
}

func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %#o, want %#o", path, got, want)
	}
}

func TestOpenCredentialStore_FreshConfigCreatesThePrivateStoreAndKey(t *testing.T) {
	cfg := t.TempDir()
	cs := mustOpenCredentialStore(t, cfg)
	defer closeCredentialStore(t, cs)

	if cs.keys.Sealer().KeyIDs().Current == "" {
		t.Error("the store's Sealer holds no key after a first start")
	}
	wantMode(t, filepath.Join(cfg, credentialStoreDir), 0o700)
	wantMode(t, filepath.Join(cfg, credentialKeyDir), 0o700)
	wantMode(t, filepath.Join(cfg, credentialKeyDir, credentialKeyFile), 0o600)
}

func TestOpenCredentialStore_SecondBootReopensTheSameKey(t *testing.T) {
	cfg := t.TempDir()
	first := mustOpenCredentialStore(t, cfg)
	id := first.keys.Sealer().KeyIDs().Current
	closeCredentialStore(t, first)

	second := mustOpenCredentialStore(t, cfg)
	defer closeCredentialStore(t, second)
	if got := second.keys.Sealer().KeyIDs().Current; got != id {
		t.Errorf("key id after a reopen = %q, want %q: a second boot made a new key", got, id)
	}
}

func TestOpenCredentialStore_KeyHeldElsewhereDegrades(t *testing.T) {
	cfg := t.TempDir()
	held := mustOpenCredentialStore(t, cfg)
	defer closeCredentialStore(t, held)

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	cs, reason := openCredentialStore(ctx, cfg)
	if cs != nil {
		_ = cs.close()
		t.Fatal("a second open of a held key file returned a store")
	}
	for _, want := range []string{filepath.Join(cfg, credentialKeyDir, credentialKeyFile), "Another process holds it"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q does not name %q", reason, want)
		}
	}
}

func TestOpenCredentialStore_WidenedStoreDirectoryDegradesAndReleasesTheKey(t *testing.T) {
	cfg := t.TempDir()
	dir := filepath.Join(cfg, credentialStoreDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	cs, reason := openCredentialStore(t.Context(), cfg)
	if cs != nil {
		_ = cs.close()
		t.Fatal("openCredentialStore over a group-readable directory returned a store")
	}
	for _, want := range []string{dir, "0700"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q does not name %q", reason, want)
		}
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("store directory gone after a refused open: %v", err)
	}

	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	closeCredentialStore(t, mustOpenCredentialStore(t, cfg))
}

func TestOpenCredentialStore_WidenedKeyDirectoryDegrades(t *testing.T) {
	cfg := t.TempDir()
	closeCredentialStore(t, mustOpenCredentialStore(t, cfg))
	keyDir := filepath.Join(cfg, credentialKeyDir)
	if err := os.Chmod(keyDir, 0o750); err != nil {
		t.Fatal(err)
	}

	cs, reason := openCredentialStore(t.Context(), cfg)
	if cs != nil {
		_ = cs.close()
		t.Fatal("openCredentialStore over a group-readable key directory returned a store")
	}
	for _, want := range []string{keyDir, "0700"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q does not name %q", reason, want)
		}
	}
}

func TestOpenCredentialStore_LostKeyBesideSealedRecordsMakesNoNewKey(t *testing.T) {
	cfg := t.TempDir()
	dir := filepath.Join(cfg, credentialStoreDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sealedStoreFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	cs, reason := openCredentialStore(t.Context(), cfg)
	if cs != nil {
		_ = cs.close()
		t.Fatal("openCredentialStore made a new key beside a sealed store")
	}
	keyPath := filepath.Join(cfg, credentialKeyDir, credentialKeyFile)
	for _, want := range []string{keyPath, "Restore the key file"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q does not name %q", reason, want)
		}
	}
	if _, err := os.Lstat(keyPath); !os.IsNotExist(err) {
		t.Errorf("key file after a refused open: %v, want none", err)
	}
}

func TestManagerOldRecordFile_NamesTheEarlierFileWhileItIsOnDisk(t *testing.T) {
	cfg := t.TempDir()
	dir := filepath.Join(cfg, credentialStoreDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "credentials.json")
	if err := os.WriteFile(old, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{custody: mustOpenCredentialStore(t, cfg)}
	defer func() {
		if err := m.Close(); err != nil {
			t.Errorf("Close() = %v", err)
		}
	}()

	if got := m.OldRecordFile(); got != old {
		t.Errorf("OldRecordFile() = %q, want %q", got, old)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if got := m.OldRecordFile(); got != "" {
		t.Errorf("OldRecordFile() after the file is removed = %q, want \"\"", got)
	}
}

func TestManagerOldRecordFile_NoneWithoutAnEarlierFile(t *testing.T) {
	m := &Manager{custody: mustOpenCredentialStore(t, t.TempDir())}
	defer func() { _ = m.Close() }()
	if got := m.OldRecordFile(); got != "" {
		t.Errorf("OldRecordFile() = %q, want \"\"", got)
	}
}

func TestManagerClose_ReleasesTheKeyForTheNextOpen(t *testing.T) {
	cfg := t.TempDir()
	m := &Manager{custody: mustOpenCredentialStore(t, cfg)}
	if err := m.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if err := m.Close(); err != nil {
		t.Errorf("a second Close() = %v, want nil", err)
	}
	closeCredentialStore(t, mustOpenCredentialStore(t, cfg))
}
