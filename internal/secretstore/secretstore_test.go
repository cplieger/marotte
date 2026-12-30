package secretstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

// realKey has the exact shape KAS derives (sha256("http://127.0.0.1:46877/mcp" + "|")).
const realKey = "kiro.mcp.2a0a3d1d4672ffaff77fcbe95f21be210e2e444f1b152fb537773dd72a3ddf3a.client"

// keyOf is realKey's server configuration's key for kind.
func keyOf(kind string) string { return strings.TrimSuffix(realKey, "client") + kind }

// idpKey has the shape KAS gives the organization session (sha256 of "<issuer>|<client id>").
var idpKey = "kiro.mcp.idp." + strings.Repeat("ab", 32) + ".session"

// grantKey is the client key of the i-th distinct server configuration.
func grantKey(i int) string { return fmt.Sprintf("kiro.mcp.%064x.client", i) }

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}
	return s
}

// TestRoundTripAcrossProcesses pins that a credential stored by one process is readable by
// the next.
func TestRoundTripAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()

	first, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	blob := `{"client_id":"probe-client-1","client_secret":"s3cret"}`
	if err := first.Set(ctx, 0, realKey, blob); err != nil {
		t.Fatalf("Set() error = %v, want nil", err)
	}

	// A second Store over the same directory stands in for the next process.
	second, err := New(dir)
	if err != nil {
		t.Fatalf("New() (second) error = %v", err)
	}
	got, ok := second.Get(0, realKey)
	if !ok {
		t.Fatal("Get() ok = false after a Set in a previous process, want true")
	}
	if got != blob {
		t.Errorf("Get() = %q, want %q (the store must return the exact bytes it was given)", got, blob)
	}
}

// TestFileIs0600 pins the permission. These are OAuth client secrets and
// refresh tokens, so a group- or world-readable file is a leak.
func TestFileIs0600(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := s.Set(t.Context(), 0, realKey, "v"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	info, err := os.Stat(s.path)
	if err != nil {
		t.Fatalf("stat store: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("store perms = %#o, want 0600", perm)
	}
}

// TestLoadTightensLoosePerms covers a file written by an older build, or copied
// onto the volume by hand: opening it must narrow the mode rather than trust it.
func TestLoadTightensLoosePerms(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	seeded := `{"secrets":{"` + realKey + `":"` + base64.StdEncoding.EncodeToString([]byte("v")) + `"}}`
	if err := os.WriteFile(path, []byte(seeded), 0o644); err != nil {
		t.Fatalf("seed store: %v", err)
	}
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	info, err := os.Stat(s.path)
	if err != nil {
		t.Fatalf("stat store: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("store perms = %#o after load, want 0600 (load must tighten)", perm)
	}
	if v, ok := s.Get(0, realKey); !ok || v != "v" {
		t.Errorf("Get() = (%q, %v), want (\"v\", true): tightening must not lose the contents", v, ok)
	}
}

// TestGetMissIsNotAnError pins the contract KAS relies on: an absent
// credential is "not registered yet", which is the first-run answer.
func TestGetMissIsNotAnError(t *testing.T) {
	s := newStore(t)
	if v, ok := s.Get(0, "kiro.mcp.deadbeef.tokens"); ok || v != "" {
		t.Errorf("Get(absent) = (%q, %v), want (\"\", false)", v, ok)
	}
}

func TestDelete(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	if err := s.Set(ctx, 0, realKey, "v"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if err := s.Delete(ctx, 0, realKey); err != nil {
		t.Fatalf("Delete() error = %v, want nil", err)
	}
	if _, ok := s.Get(0, realKey); ok {
		t.Error("Get() ok = true after Delete, want false")
	}
	// Absent-key delete succeeds: the requested post-state already holds.
	if err := s.Delete(ctx, 0, realKey); err != nil {
		t.Errorf("Delete(absent) error = %v, want nil", err)
	}
}

// TestDeleteAbsentDoesNotWrite pins that a no-op delete leaves the file alone.
func TestDeleteAbsentDoesNotWrite(t *testing.T) {
	s := newStore(t)
	if err := s.Delete(t.Context(), 0, realKey); err != nil {
		t.Fatalf("Delete(absent) error = %v", err)
	}
	if _, err := os.Stat(s.path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat store err = %v, want ErrNotExist: an absent-key delete must not create the file", err)
	}
}

func TestBounds(t *testing.T) {
	ctx := t.Context()

	t.Run("value over limit", func(t *testing.T) {
		s := newStore(t)
		err := s.Set(ctx, 0, realKey, strings.Repeat("x", maxValueBytes+1))
		if !errors.Is(err, errTooLarge) {
			t.Errorf("Set(oversize value) error = %v, want ErrTooLarge", err)
		}
		if _, ok := s.Get(0, realKey); ok {
			t.Error("a rejected Set left the key present")
		}
	})

	t.Run("key over limit", func(t *testing.T) {
		s := newStore(t)
		if err := s.Set(ctx, 0, strings.Repeat("k", maxKeyBytes+1), "v"); !errors.Is(err, errTooLarge) {
			t.Errorf("Set(oversize key) error = %v, want ErrTooLarge", err)
		}
	})

	// The limits are inclusive: a blob exactly at the cap is stored.
	t.Run("value exactly at the limit is stored", func(t *testing.T) {
		s := newStore(t)
		value := strings.Repeat("x", maxValueBytes)
		if err := s.Set(ctx, 0, realKey, value); err != nil {
			t.Fatalf("Set(value of exactly %d bytes) error = %v, want nil", maxValueBytes, err)
		}
		got, ok := s.Get(0, realKey)
		if !ok {
			t.Fatalf("Get(%q) missing after a Set at the value limit", realKey)
		}
		if len(got) != maxValueBytes {
			t.Errorf("Get(%q) returned %d bytes, want %d", realKey, len(got), maxValueBytes)
		}
	})

	t.Run("key exactly at the limit is stored", func(t *testing.T) {
		s := newStore(t)
		key := strings.Repeat("k", maxKeyBytes)
		if err := s.Set(ctx, 0, key, "v"); err != nil {
			t.Fatalf("Set(key of exactly %d bytes) error = %v, want nil", maxKeyBytes, err)
		}
		if got, ok := s.Get(0, key); !ok || got != "v" {
			t.Errorf("Get(key of exactly %d bytes) = %q, %v, want %q, true", maxKeyBytes, got, ok, "v")
		}
	})

	t.Run("empty key", func(t *testing.T) {
		s := newStore(t)
		if err := s.Set(ctx, 0, "", "v"); err == nil {
			t.Error("Set(\"\") error = nil, want an error")
		}
	})

	t.Run("entry count", func(t *testing.T) {
		s := newStore(t)
		for i := range maxEntries {
			if err := s.Set(ctx, 0, grantKey(i), "v"); err != nil {
				t.Fatalf("Set(#%d) error = %v", i, err)
			}
		}
		if got := s.count(); got != maxEntries {
			t.Fatalf("count = %d, want %d", got, maxEntries)
		}
		if err := s.Set(ctx, 0, grantKey(maxEntries), "v"); !errors.Is(err, errTooLarge) {
			t.Errorf("Set() past the entry cap error = %v, want ErrTooLarge", err)
		}
		// An OVERWRITE at the cap is still allowed: KAS refreshes a token set in place.
		existing := firstKey(s)
		if err := s.Set(ctx, 0, existing, "refreshed"); err != nil {
			t.Errorf("Set(existing key) at the cap error = %v, want nil", err)
		}
	})
}

func (s *Store) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.secrets)
}

// firstKey returns any key the store holds. Only for the cap test.
func firstKey(s *Store) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.secrets {
		return k
	}
	return ""
}

// TestCorruptStoreRemoved covers the recovery posture: these credentials are re-derivable, so an unparseable file
// must not stop the store from opening, and no copy of its grants is kept.
func TestCorruptStoreRemoved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	const truncated = `{"secrets":{"kiro.mcp.first.tokens":"c2VudGluZWw=","kiro.mcp.second.client":`
	if err := os.WriteFile(path, []byte(truncated), 0o600); err != nil {
		t.Fatalf("seed corrupt store: %v", err)
	}
	logs := captureLogs(t)
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() over a corrupt store error = %v, want nil (credentials are re-derivable)", err)
	}
	if got := s.count(); got != 0 {
		t.Errorf("count = %d, want 0", got)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want it removed", path, err)
	}
	if got := corruptSiblings(t, dir); len(got) != 0 {
		t.Errorf("quarantine siblings = %v, want none", got)
	}
	if got := logs.String(); !strings.Contains(got, "secretstore: store unparseable, removed") || strings.Contains(got, "c2VudGluZWw") {
		t.Errorf("logs = %q, want the removal recorded without the stored value", got)
	}
	if err := s.Set(t.Context(), 0, realKey, "v"); err != nil {
		t.Errorf("Set() after corrupt recovery error = %v, want nil", err)
	}
}

// Copies an earlier build moved aside hold grants no delete reaches, so opening the store removes them.
func TestOpenRemovesMovedAsideCopies(t *testing.T) {
	for _, live := range []bool{false, true} {
		dir := t.TempDir()
		for _, name := range []string{fileName + ".corrupt", fileName + ".corrupt.20260101-000000.12"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(`{"secrets":{"kiro.mcp.a.tokens":"eA==`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if live {
			if err := os.WriteFile(filepath.Join(dir, fileName), []byte(`{"secrets":{}}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := New(dir); err != nil {
			t.Fatalf("New(): %v", err)
		}
		if got := corruptSiblings(t, dir); len(got) != 0 {
			t.Errorf("live store %v: siblings = %v after open, want none", live, got)
		}
	}
}

// Operator files beside the store that only resemble a moved-aside copy survive the open.
func TestOpenKeepsUnrelatedCorruptLookingSiblings(t *testing.T) {
	dir := t.TempDir()
	keep := []string{fileName + ".corruption-notes", fileName + ".corrupt.notes", fileName + ".corrupt-dir"}
	for _, name := range keep[:2] {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, keep[2]), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, fileName+".corrupt"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dir); err != nil {
		t.Fatalf("New(): %v", err)
	}
	for _, name := range append(keep, fileName+".corrupt") {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s after open: %v, want it kept", name, err)
		}
	}
}

// A grant-holding file the open cannot delete fails the open, so no store serves beside it.
func TestOpenFailsWhenACorruptFileCannotBeRemoved(t *testing.T) {
	for name, seed := range map[string]string{"the live store": fileName, "a moved-aside copy": fileName + ".corrupt"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, seed), []byte(`{"secrets":{"kiro.mcp.a.tokens":"eA==`), 0o600); err != nil {
				t.Fatal(err)
			}
			orig := removeFile
			t.Cleanup(func() { removeFile = orig })
			removeFile = func(string) error { return errors.New("read-only filesystem") }
			if s, err := New(dir); err == nil || s != nil {
				t.Errorf("New() = %v, %v; want an error and no store", s, err)
			}
		})
	}
}

// A folder the open cannot list may hold a moved-aside copy no delete reaches, so the open fails.
func TestOpenFailsWhenTheFolderCannotBeListed(t *testing.T) {
	orig := readDir
	t.Cleanup(func() { readDir = orig })
	readDir = func(string) ([]os.DirEntry, error) { return nil, errors.New("input/output error") }
	if s, err := New(t.TempDir()); err == nil || s != nil {
		t.Errorf("New() = %v, %v; want an error and no store", s, err)
	}
}

// The handler is global, so this package's tests never run in parallel.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

// corruptSiblings returns the moved-aside copies in dir, by prefix.
func corruptSiblings(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var found []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), fileName+".corrupt") {
			found = append(found, e.Name())
		}
	}
	return found
}

// TestPersistFailureRollsBack pins that the in-memory map never claims a durability the disk
// lacks. The persist is broken with a DIRECTORY at the store path: rename(2) refuses it
// even for root, where an unwritable parent would not (uid 0 bypasses DAC).
func TestPersistFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	ctx := t.Context()
	if err := s.Set(ctx, 0, realKey, "original"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	// Replace the store file with a directory so the atomic rename cannot land.
	if err := os.Remove(s.path); err != nil {
		t.Fatalf("remove store file: %v", err)
	}
	if err := os.Mkdir(s.path, 0o700); err != nil {
		t.Fatalf("mkdir in place of the store file: %v", err)
	}

	if err := s.Set(ctx, 0, realKey, "replacement"); err == nil {
		t.Fatal("Set() error = nil with a directory at the store path, want an error")
	}
	if v, _ := s.Get(0, realKey); v != "original" {
		t.Errorf("Get() = %q after a failed Set, want %q (the failed write must roll back)", v, "original")
	}

	if err := s.Delete(ctx, 0, realKey); err == nil {
		t.Fatal("Delete() error = nil with a directory at the store path, want an error")
	}
	if v, ok := s.Get(0, realKey); !ok || v != "original" {
		t.Errorf("Get() = (%q, %v) after a failed Delete, want (%q, true)", v, ok, "original")
	}
}

// TestOnDiskShape pins the file format: a flat map of PLAINTEXT key → base64 value.
func TestOnDiskShape(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := s.Set(t.Context(), 0, realKey, "blob"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	var f struct {
		Secrets map[string]string `json:"secrets"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("unmarshal store: %v", err)
	}
	if len(f.Secrets) != 1 {
		t.Fatalf("len(secrets) = %d, want 1", len(f.Secrets))
	}
	want := base64.StdEncoding.EncodeToString([]byte("blob"))
	if f.Secrets[realKey] != want {
		t.Errorf("secrets[%q] = %q, want %q (base64 of the value)", realKey, f.Secrets[realKey], want)
	}
	// The value must NOT appear verbatim, or the encoding is not applied.
	if strings.Contains(string(data), `"blob"`) {
		t.Error("the raw value appears in the file; values must be base64-encoded")
	}
}

// TestUndecodableEntryDropped covers a hand-edited or truncated entry: it costs
// that one credential (KAS re-derives it), never the whole store.
func TestUndecodableEntryDropped(t *testing.T) {
	dir := t.TempDir()
	good := base64.StdEncoding.EncodeToString([]byte("keepme"))
	seeded := `{"secrets":{"` + keyOf("client") + `":"` + good + `","` + keyOf("tokens") + `":"!!!not base64!!!"}}`
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(seeded), 0o600); err != nil {
		t.Fatalf("seed store: %v", err)
	}
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}
	if v, ok := s.Get(0, keyOf("client")); !ok || v != "keepme" {
		t.Errorf("Get(good) = (%q, %v), want (\"keepme\", true)", v, ok)
	}
	if _, ok := s.Get(0, keyOf("tokens")); ok {
		t.Error("Get(bad) ok = true, want false: an undecodable entry must be dropped")
	}
}

// FuzzKeysAndValues checks arbitrary (untrusted) keys and values: an accepted pair
// round-trips byte-for-byte, a rejected one leaves no trace, nothing escapes the directory.
func FuzzKeysAndValues(f *testing.F) {
	f.Add(realKey, `{"client_id":"x"}`)
	f.Add(keyOf("verifier"), "pkce")
	f.Add(strings.ToUpper(realKey), "not the grant's case")
	f.Add("", "")
	f.Add("../../etc/passwd", "pwned")
	f.Add("kiro.mcp.../../../x.client", "traversal")
	f.Add("a/b/c", "slashes")
	f.Add("k\x00v", "nul")
	f.Add("ключ", "юникод")
	f.Add(strings.Repeat("k", maxKeyBytes), "at the key limit")
	// Seeds for the two round-trip bugs found: a non-UTF-8 value and a non-UTF-8 key.
	f.Add(realKey, "\x9c")
	f.Add("\xfe", "0")

	f.Fuzz(func(t *testing.T, key, value string) {
		dir := t.TempDir()
		s, err := New(dir)
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		ctx := t.Context()
		setErr := s.Set(ctx, 0, key, value)
		if setErr != nil {
			if _, ok := s.Get(0, key); ok {
				t.Errorf("Set(%q) failed but the key is present", key)
			}
		} else {
			got, ok := s.Get(0, key)
			if !ok {
				t.Fatalf("Set(%q) succeeded but Get missed", key)
			}
			if got != value {
				t.Errorf("round-trip changed the value: got %q, want %q", got, value)
			}
			// Durability: a fresh Store over the same dir sees the same bytes for a grant key and
			// nothing for any other.
			reopened, rErr := New(dir)
			if rErr != nil {
				t.Fatalf("New() (reopen) error = %v", rErr)
			}
			v, ok2 := reopened.Get(0, key)
			if durableKey.MatchString(key) && (!ok2 || v != value) {
				t.Errorf("reopen lost the pair: got (%q, %v), want (%q, true)", v, ok2, value)
			}
			if !durableKey.MatchString(key) && ok2 {
				t.Errorf("reopen served the non-durable key %q from disk", key)
			}
		}

		// The ONLY file the store may create is its own: a key is never a path component.
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir: %v", err)
		}
		for _, e := range entries {
			if e.Name() != fileName {
				t.Errorf("store created an unexpected entry %q from key %q", e.Name(), key)
			}
		}
	})
}

// storedKeys returns the keys the file at dir holds.
func storedKeys(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("unmarshal store: %v", err)
	}
	return slices.Sorted(maps.Keys(f.Secrets))
}

// TestOnlyTheGrantPersists pins that the file holds the grant and nothing else: KAS reads the verifier and the
// discovery state from storage only on a new connection object, so persisting them carries a spent verifier and a
// stale authorization server across restarts.
func TestOnlyTheGrantPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	ctx := t.Context()
	keys := []string{
		keyOf("client"), keyOf("first-party-document-refused"), keyOf("tokens"), keyOf("verifier"), keyOf("discovery"),
		keyOf("kiro-path-client"), keyOf("kiro-path-tokens"), keyOf("kiro-path-verifier"), "kiro.mcp.deadbeef.tokens", idpKey,
		strings.TrimSuffix(idpKey, "session") + "verifier",
		"kiro.mcp.idp." + strings.Repeat("a", 63) + ".session",
		"kiro.mcp.idp." + strings.TrimPrefix(keyOf("tokens"), "kiro.mcp."),
	}
	for _, k := range keys {
		if err := s.Set(ctx, 0, k, "v-"+k); err != nil {
			t.Fatalf("Set(%q) error = %v", k, err)
		}
	}

	grant := []string{
		keyOf("client"), keyOf("first-party-document-refused"), keyOf("tokens"), keyOf("kiro-path-client"), keyOf("kiro-path-tokens"), idpKey,
	}
	slices.Sort(grant)
	if got := storedKeys(t, dir); !slices.Equal(got, grant) {
		t.Errorf("file keys = %v, want only %v", got, grant)
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("New() (reopen) error = %v", err)
	}
	for _, k := range keys {
		_, ok := reopened.Get(0, k)
		if want := slices.Contains(grant, k); ok != want {
			t.Errorf("after a reopen Get(%q) ok = %v, want %v", k, ok, want)
		}
	}
}

// TestOwnedGrantPersists pins KAS's per-owner wrapper (ownedSecretStorage, kiro-cli 3.10.0): a server's client,
// refused-document and token keys, on either callback path, behind kiro.mcp.owner.<sha256(owner id)>. persist as the bare ones do, and every
// other owned key stays in memory.
func TestOwnedGrantPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	owner := "kiro.mcp.owner." + sha256Hex("home") + "."
	grant := []string{
		owner + keyOf("client"), owner + keyOf("first-party-document-refused"), owner + keyOf("tokens"), keyOf("tokens"),
		owner + keyOf("kiro-path-client"), owner + keyOf("kiro-path-tokens"),
	}
	memory := []string{
		owner + keyOf("verifier"),
		owner + idpKey,
		owner + owner + keyOf("tokens"),
		"kiro.mcp.owner." + sha256Hex("home")[:63] + "." + keyOf("tokens"),
		"kiro.mcp.owner." + strings.ToUpper(sha256Hex("home")) + "." + keyOf("tokens"),
		strings.TrimSuffix(owner, ".") + keyOf("tokens"),
	}
	for _, k := range slices.Concat(grant, memory) {
		if err := s.Set(t.Context(), 0, k, "v-"+k); err != nil {
			t.Fatalf("Set(%q) error = %v", k, err)
		}
	}
	slices.Sort(grant)
	if got := storedKeys(t, dir); !slices.Equal(got, grant) {
		t.Errorf("file keys = %v, want only %v", got, grant)
	}
}

// sha256Hex is KAS's digest: the hex sha256 of its parts joined with "|".
func sha256Hex(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}

// TestClientSecretSurvivesAnEngineGeneration pins the confidential-client keys KAS 3.8.0's ClientSecretStore builds:
// `kiro.mcp.client-secret.<digest(url, client id)>` and `kiro.mcp.client-secret-issuer.<digest(target, digest(secret))>`.
// They outlive the engine and the process, a Delete removes them from disk, and the sign-in state stays in memory.
func TestClientSecretSurvivesAnEngineGeneration(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	ctx := t.Context()
	target := sha256Hex("https://mcp.example.com/mcp", "client-1")
	secretKey := "kiro.mcp.client-secret." + target
	issuerKey := "kiro.mcp.client-secret-issuer." + sha256Hex(target, sha256Hex("test-value"))
	transient := []string{
		keyOf("verifier"), keyOf("discovery"),
		"kiro.mcp.client-secret." + target[:63],
		"kiro.mcp.client-secret-issuer." + strings.ToUpper(target),
		"kiro.mcp.client-secret." + target + ".tokens",
	}
	for _, k := range append([]string{secretKey, issuerKey}, transient...) {
		if err := s.Set(ctx, 0, k, "v-"+k); err != nil {
			t.Fatalf("Set(%q) error = %v", k, err)
		}
	}

	durable := []string{issuerKey, secretKey}
	slices.Sort(durable)
	if got := storedKeys(t, dir); !slices.Equal(got, durable) {
		t.Errorf("file keys = %v, want only %v", got, durable)
	}
	s.BeginGeneration(0)
	for _, k := range durable {
		if v, ok := s.Get(0, k); !ok || v != "v-"+k {
			t.Errorf("Get(%q) after BeginGeneration = (%q, %v), want it kept", k, v, ok)
		}
	}
	for _, k := range transient {
		if _, ok := s.Get(0, k); ok {
			t.Errorf("Get(%q) ok = true after BeginGeneration, want it gone", k)
		}
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("New() (reopen) error = %v", err)
	}
	for _, k := range durable {
		if v, ok := reopened.Get(0, k); !ok || v != "v-"+k {
			t.Errorf("Get(%q) after a reopen = (%q, %v), want it kept", k, v, ok)
		}
	}
	for _, k := range durable {
		if err := reopened.Delete(ctx, 0, k); err != nil {
			t.Fatalf("Delete(%q) error = %v", k, err)
		}
	}
	if got := storedKeys(t, dir); len(got) != 0 {
		t.Errorf("file keys after both Deletes = %v, want none", got)
	}
}

// TestSignInStateServesWithinTheStore pins that a memory-only key reads back: KAS's redirect callback can land on
// another connection object, whose verifier falls back to storage.
func TestSignInStateServesWithinTheStore(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	for _, k := range []string{keyOf("verifier"), keyOf("discovery")} {
		if err := s.Set(ctx, 0, k, "state"); err != nil {
			t.Fatalf("Set(%q) error = %v", k, err)
		}
		if v, ok := s.Get(0, k); !ok || v != "state" {
			t.Errorf("Get(%q) = (%q, %v), want (\"state\", true)", k, v, ok)
		}
	}
	if err := s.Delete(ctx, 0, keyOf("verifier")); err != nil {
		t.Fatalf("Delete(verifier) error = %v", err)
	}
	if _, ok := s.Get(0, keyOf("verifier")); ok {
		t.Error("Get(verifier) ok = true after its Delete, want false")
	}
}

// TestBeginGenerationKeepsTheGrant pins the per-generation reset: the memory half goes, the grant stays.
func TestBeginGenerationKeepsTheGrant(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	for _, k := range []string{keyOf("client"), keyOf("first-party-document-refused"), keyOf("tokens"), keyOf("verifier"), keyOf("discovery")} {
		if err := s.Set(ctx, 0, k, "v"); err != nil {
			t.Fatalf("Set(%q) error = %v", k, err)
		}
	}

	s.BeginGeneration(0)

	for _, k := range []string{keyOf("verifier"), keyOf("discovery")} {
		if _, ok := s.Get(0, k); ok {
			t.Errorf("Get(%q) ok = true after BeginGeneration, want false", k)
		}
	}
	for _, k := range []string{keyOf("client"), keyOf("first-party-document-refused"), keyOf("tokens")} {
		if _, ok := s.Get(0, k); !ok {
			t.Errorf("Get(%q) ok = false after BeginGeneration, want the grant kept", k)
		}
	}
	var none *Store
	none.BeginGeneration(0)
}

// TestEndGenerationRefusesTheEndedEnginesLaterRequests pins that an engine that exited reads and writes nothing
// before the next one begins, that its memory half goes with it, and that a late end leaves a newer generation alone.
func TestEndGenerationRefusesTheEndedEnginesLaterRequests(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	s.BeginGeneration(1)
	for _, k := range []string{realKey, keyOf("verifier")} {
		if err := s.Set(ctx, 1, k, "v"); err != nil {
			t.Fatalf("Set(%q) error = %v", k, err)
		}
	}

	s.EndGeneration(1)

	if _, ok := s.Get(1, realKey); ok {
		t.Error("Get(grant) from the ended generation ok = true, want a miss")
	}
	if err := s.Set(ctx, 1, grantKey(7), "late"); !errors.Is(err, ErrEndedGeneration) {
		t.Errorf("Set(grant) from the ended generation error = %v, want ErrEndedGeneration", err)
	}
	if err := s.Delete(ctx, 1, realKey); !errors.Is(err, ErrEndedGeneration) {
		t.Errorf("Delete(grant) from the ended generation error = %v, want ErrEndedGeneration", err)
	}
	s.BeginGeneration(2)
	if _, ok := s.Get(2, grantKey(7)); ok {
		t.Error("the ended generation's late write reached the next generation")
	}
	if v, ok := s.Get(2, realKey); !ok || v != "v" {
		t.Errorf("Get(grant) in the next generation = (%q, %v), want the grant kept", v, ok)
	}
	if _, ok := s.Get(2, keyOf("verifier")); ok {
		t.Error("the ended generation's verifier reached the next generation")
	}
	s.EndGeneration(1)
	if err := s.Set(ctx, 2, keyOf("verifier"), "next"); err != nil {
		t.Errorf("Set in generation 2 after a late end of 1 error = %v, want nil", err)
	}
	var none *Store
	none.EndGeneration(1)
}

// TestIdentityProviderSessionSurvivesAnEngineGeneration pins that the organization session outlives its engine as a
// server's grant does: kiro-cli's own TUI keeps it on disk, so losing it would force a browser sign-in every restart.
func TestIdentityProviderSessionSurvivesAnEngineGeneration(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := s.Set(t.Context(), 0, idpKey, "session"); err != nil {
		t.Fatalf("Set(idp session) error = %v", err)
	}
	s.BeginGeneration(0)
	if v, ok := s.Get(0, idpKey); !ok || v != "session" {
		t.Errorf("Get(idp session) after BeginGeneration = (%q, %v), want (\"session\", true)", v, ok)
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("New() (reopen) error = %v", err)
	}
	if v, ok := reopened.Get(0, idpKey); !ok || v != "session" {
		t.Errorf("Get(idp session) after a reopen = (%q, %v), want (\"session\", true)", v, ok)
	}
	if err := reopened.Delete(t.Context(), 0, idpKey); err != nil {
		t.Fatalf("Delete(idp session) error = %v", err)
	}
	if got := storedKeys(t, dir); len(got) != 0 {
		t.Errorf("file keys after the sign-out's Delete = %v, want none", got)
	}
}

// TestLoadDropsNonDurableEntries pins the file boundary: an entry Set would not have written is not served, and the
// next persist rewrites the file without it.
func TestLoadDropsNonDurableEntries(t *testing.T) {
	dir := t.TempDir()
	enc := func(v string) string { return base64.StdEncoding.EncodeToString([]byte(v)) }
	seeded := `{"secrets":{"` + keyOf("client") + `":"` + enc("grant") + `","` + keyOf("discovery") + `":"` + enc("stale") +
		`","` + keyOf("verifier") + `":"` + enc("spent") + `"}}`
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(seeded), 0o600); err != nil {
		t.Fatalf("seed store: %v", err)
	}
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if v, ok := s.Get(0, keyOf("client")); !ok || v != "grant" {
		t.Errorf("Get(client) = (%q, %v), want (\"grant\", true)", v, ok)
	}
	for _, k := range []string{keyOf("discovery"), keyOf("verifier")} {
		if v, ok := s.Get(0, k); ok {
			t.Errorf("Get(%q) = %q from the file, want a miss", k, v)
		}
	}

	if err := s.Set(t.Context(), 0, keyOf("tokens"), "t"); err != nil {
		t.Fatalf("Set(tokens) error = %v", err)
	}
	if got, want := storedKeys(t, dir), []string{keyOf("client"), keyOf("tokens")}; !slices.Equal(got, want) {
		t.Errorf("file keys after the next persist = %v, want %v", got, want)
	}
}

// TestMemoryHalfIsBounded pins that the memory half has its own entry cap and the same value cap.
func TestMemoryHalfIsBounded(t *testing.T) {
	ctx := t.Context()

	t.Run("entry count", func(t *testing.T) {
		s := newStore(t)
		for i := range maxSignInEntries {
			if err := s.Set(ctx, 0, fmt.Sprintf("kiro.mcp.%064x.verifier", i), "v"); err != nil {
				t.Fatalf("Set(#%d) error = %v", i, err)
			}
		}
		over := fmt.Sprintf("kiro.mcp.%064x.verifier", maxSignInEntries)
		if err := s.Set(ctx, 0, over, "v"); !errors.Is(err, errTooLarge) {
			t.Errorf("Set() past the memory cap error = %v, want errTooLarge", err)
		}
		if err := s.Set(ctx, 0, fmt.Sprintf("kiro.mcp.%064x.verifier", 0), "replaced"); err != nil {
			t.Errorf("Set(existing key) at the memory cap error = %v, want nil", err)
		}
		if err := s.Set(ctx, 0, realKey, "grant"); err != nil {
			t.Errorf("Set(grant) with the memory half full error = %v, want nil: the halves cap apart", err)
		}
	})

	t.Run("value over limit", func(t *testing.T) {
		s := newStore(t)
		if err := s.Set(ctx, 0, keyOf("discovery"), strings.Repeat("x", maxValueBytes+1)); !errors.Is(err, errTooLarge) {
			t.Errorf("Set(oversize discovery) error = %v, want errTooLarge", err)
		}
		if _, ok := s.Get(0, keyOf("discovery")); ok {
			t.Error("a rejected Set left the key present")
		}
	})
}

// A provider whose issuer or client id changed leaves a session KAS can never read: every organization key goes,
// on disk and in memory, and every server's grant stays.
func TestBeginIdentityProviderChangeDeletesOnlyThem(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	otherIDP := "kiro.mcp.idp." + strings.Repeat("cd", 32) + ".session"
	idpVerifier := strings.TrimSuffix(idpKey, "session") + "verifier"
	kept := []string{keyOf("client"), keyOf("first-party-document-refused"), keyOf("tokens")}
	for _, k := range append(slices.Clone(kept), idpKey, otherIDP, idpVerifier, keyOf("verifier")) {
		if err := s.Set(t.Context(), 0, k, "v-"+k); err != nil {
			t.Fatalf("Set(%q) error = %v", k, err)
		}
	}

	change := s.BeginIdentityProviderChange(true)
	if err := change.DeleteSessions(t.Context()); err != nil {
		t.Fatalf("DeleteSessions() error = %v", err)
	}
	change.End()

	slices.Sort(kept)
	if got := storedKeys(t, dir); !slices.Equal(got, kept) {
		t.Errorf("file keys = %v, want only the server grants %v", got, kept)
	}
	for _, k := range []string{idpKey, otherIDP, idpVerifier} {
		if _, ok := s.Get(0, k); ok {
			t.Errorf("Get(%q) found it, want every organization key gone", k)
		}
	}
	if _, ok := s.Get(0, keyOf("verifier")); !ok {
		t.Error("a server's in-memory verifier was dropped, want only organization keys deleted")
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("New() reopen error = %v", err)
	}
	if _, ok := reopened.Get(0, idpKey); ok {
		t.Error("the organization session came back from disk")
	}
}

// An organization sign-in that ran on an engine generation from before a provider change stores nothing after it, even
// once a read after the change re-reads its key: only a generation begun after the change reads and stores the
// organization keys. A generation begun while the change is under way started on the previous provider's file.
func TestIdentityProviderChange_FencesTheGenerationsThatRanBeforeIt(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	s.BeginGeneration(1)
	first := s.BeginIdentityProviderChange(false)
	if err := first.DeleteSessions(ctx); err != nil {
		t.Fatalf("DeleteSessions() error = %v", err)
	}
	first.End()
	if s.IdentityProviderFenced(1) {
		t.Error("a first provider install fenced the running generation, want it to keep signing in")
	}
	if err := s.Set(ctx, 1, idpKey, "old-grant"); err != nil {
		t.Fatalf("Set() before the change error = %v", err)
	}
	if _, ok := s.Get(1, idpKey); !ok {
		t.Fatal("Get() before the change missed the stored grant")
	}
	change := s.BeginIdentityProviderChange(true)
	if err := change.DeleteSessions(ctx); err != nil {
		t.Fatalf("DeleteSessions() error = %v", err)
	}
	if err := s.Set(ctx, 1, idpKey, "renewed-under-old"); !errors.Is(err, errIdentityProviderChanged) {
		t.Errorf("Set() during the change = %v, want errIdentityProviderChanged", err)
	}
	change.End()
	s.Get(1, idpKey)
	if err := s.Set(ctx, 1, idpKey, "renewed-under-old"); !errors.Is(err, errIdentityProviderChanged) {
		t.Errorf("the old generation's Set() after a new read = %v, want errIdentityProviderChanged", err)
	}
	if !s.IdentityProviderFenced(1) || s.IdentityProviderFenced(2) {
		t.Errorf("IdentityProviderFenced(1, 2) = %v, %v; want true, false", s.IdentityProviderFenced(1), s.IdentityProviderFenced(2))
	}

	again := s.BeginIdentityProviderChange(true)
	s.BeginGeneration(2)
	if err := again.DeleteSessions(ctx); err != nil {
		t.Fatalf("DeleteSessions() error = %v", err)
	}
	again.End()
	if err := s.Set(ctx, 2, idpKey, "begun-during-the-change"); !errors.Is(err, errIdentityProviderChanged) {
		t.Errorf("Set() by a generation begun during the change = %v, want errIdentityProviderChanged", err)
	}

	s.BeginGeneration(3)
	if err := s.Set(ctx, 3, idpKey, "new-grant"); err != nil {
		t.Errorf("Set() by a generation begun after the change = %v, want it stored", err)
	}
	if v, _ := s.Get(3, idpKey); v != "new-grant" {
		t.Errorf("Get() = %q, want the new generation's grant", v)
	}
	if err := s.Set(ctx, 3, keyOf("tokens"), "server-grant"); err != nil {
		t.Errorf("a server's Set() = %v, want the fence on organization keys alone", err)
	}
}

// A change ended without deleting its sessions, as on a refused sign-out, leaves the grant stored and usable: it reads
// as absent only while fenced, and a sign-in that read it before may store again.
func TestIdentityProviderChangeAbandonedKeepsTheGrant(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := s.Set(t.Context(), 0, idpKey, "grant"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if _, ok := s.Get(0, idpKey); !ok {
		t.Fatal("Get() missed the stored grant")
	}
	change := s.BeginIdentityProviderChange(true)
	if _, ok := s.Get(0, idpKey); ok {
		t.Error("Get() while fenced found the grant, want it hidden")
	}
	change.End()
	if v, ok := s.Get(0, idpKey); !ok || v != "grant" {
		t.Errorf("Get() after an abandoned change = %q, %v; want the grant", v, ok)
	}
	if err := s.Set(t.Context(), 0, idpKey, "renewed"); err != nil {
		t.Errorf("Set() after an abandoned change = %v, want it stored", err)
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("New() reopen error = %v", err)
	}
	if v, ok := reopened.Get(0, idpKey); !ok || v != "renewed" {
		t.Errorf("reopened Get() = %q, %v; want the grant kept on disk", v, ok)
	}
}

// signInLines counts the sign-in report lines in logs by message.
func signInLines(logs *bytes.Buffer) map[string]int {
	got := map[string]int{}
	for line := range strings.Lines(logs.String()) {
		for _, msg := range []string{msgSignInFound, msgSignInMissing, msgSignInSaved, msgSignInCleared} {
			if strings.Contains(line, `msg="`+msg+`"`) {
				got[msg]++
			}
		}
	}
	return got
}

// TestSignInReportsEachTransitionOnce pins that a server's saved sign-in, on either callback path, is reported when it
// changes between present and absent, never on a repeat: KAS reads on every MCP connect and refreshes tokens in place.
func TestSignInReportsEachTransitionOnce(t *testing.T) {
	for _, kind := range []string{"tokens", "kiro-path-tokens"} {
		t.Run(kind, func(t *testing.T) { signInReportsEachTransitionOnce(t, keyOf(kind)) })
	}
}

func signInReportsEachTransitionOnce(t *testing.T, key string) {
	s := newStore(t)
	ctx := t.Context()
	logs := captureLogs(t)

	s.Get(0, key)
	s.Get(0, key)
	if err := s.Set(ctx, 0, key, "t1"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	s.Get(0, key)
	if err := s.Set(ctx, 0, key, "t2"); err != nil {
		t.Fatalf("Set() refresh error = %v", err)
	}
	if err := s.Delete(ctx, 0, key); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if err := s.Delete(ctx, 0, key); err != nil {
		t.Fatalf("Delete(absent) error = %v", err)
	}
	s.Get(0, key)

	want := map[string]int{msgSignInMissing: 1, msgSignInSaved: 1, msgSignInCleared: 1}
	if got := signInLines(logs); !maps.Equal(got, want) {
		t.Errorf("sign-in lines = %v, want %v\nlogs:\n%s", got, want, logs)
	}
	if !strings.Contains(logs.String(), "key="+key) {
		t.Errorf("logs = %q, want the lines to name %s", logs, key)
	}
}

// TestSignInReportIsRearmedPerEngineGeneration pins that each engine generation leaves its own trace: the first read
// after ForgetSignInState, or in a new process, is reported even though the state did not change.
func TestSignInReportIsRearmedPerEngineGeneration(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	key := keyOf("tokens")
	if err := s.Set(t.Context(), 0, key, "t"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	logs := captureLogs(t)

	s.BeginGeneration(0)
	s.Get(0, key)
	s.Get(0, key)
	if got := signInLines(logs)[msgSignInFound]; got != 1 {
		t.Errorf("%q lines after ForgetSignInState = %d, want 1\nlogs:\n%s", msgSignInFound, got, logs)
	}

	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("New() (reopen) error = %v", err)
	}
	reopened.Get(0, key)
	if got := signInLines(logs)[msgSignInFound]; got != 2 {
		t.Errorf("%q lines after a reopen = %d, want 2\nlogs:\n%s", msgSignInFound, got, logs)
	}
}

// TestSignInReportIgnoresOtherKinds pins that only a server's token set is a sign-in: a client registration, the
// organization session and the memory-only keys write no report line.
func TestSignInReportIgnoresOtherKinds(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	logs := captureLogs(t)
	for _, k := range []string{
		keyOf("client"), keyOf("kiro-path-client"), keyOf("verifier"), keyOf("discovery"), idpKey,
		"kiro.mcp.deadbeef.tokens",
	} {
		s.Get(0, k)
		if err := s.Set(ctx, 0, k, "v"); err != nil {
			t.Fatalf("Set(%q) error = %v", k, err)
		}
		s.Get(0, k)
		if err := s.Delete(ctx, 0, k); err != nil {
			t.Fatalf("Delete(%q) error = %v", k, err)
		}
	}
	if got := signInLines(logs); len(got) != 0 {
		t.Errorf("sign-in lines = %v, want none\nlogs:\n%s", got, logs)
	}
}

// TestSignInReportNeverCarriesTheValue pins that no line the store writes, at any level, holds a credential.
func TestSignInReportNeverCarriesTheValue(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	logs := captureLogs(t)
	const first, refreshed, client = "tok-first-secret", "tok-refreshed-secret", "client-secret-blob"
	for _, step := range []struct {
		key, value string
	}{{keyOf("tokens"), first}, {keyOf("tokens"), refreshed}, {keyOf("client"), client}} {
		if err := s.Set(ctx, 0, step.key, step.value); err != nil {
			t.Fatalf("Set(%q) error = %v", step.key, err)
		}
		s.Get(0, step.key)
	}
	if err := s.Delete(ctx, 0, keyOf("tokens")); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if got := signInLines(logs); got[msgSignInSaved] != 1 || got[msgSignInCleared] != 1 {
		t.Fatalf("sign-in lines = %v, want the save and the clear reported", got)
	}
	for _, v := range []string{first, refreshed, client} {
		if strings.Contains(logs.String(), v) {
			t.Errorf("logs carry the stored value %q:\n%s", v, logs)
		}
	}
}

// TestSignInReportSkipsAFailedSave pins that a save the store does not hold is never reported as saved: the failure
// is the caller's to report, and the next read still says no saved sign-in.
func TestSignInReportSkipsAFailedSave(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	key := keyOf("tokens")
	logs := captureLogs(t)

	if err := s.Set(ctx, 0, key, strings.Repeat("x", maxValueBytes+1)); !errors.Is(err, errTooLarge) {
		t.Fatalf("Set(oversize) error = %v, want errTooLarge", err)
	}
	// A directory at the store path fails the atomic rename, even for root.
	if err := os.Mkdir(s.path, 0o700); err != nil {
		t.Fatalf("mkdir in place of the store file: %v", err)
	}
	if err := s.Set(ctx, 0, key, "t"); err == nil {
		t.Fatal("Set() error = nil with a directory at the store path, want an error")
	}
	s.Get(0, key)

	want := map[string]int{msgSignInMissing: 1}
	if got := signInLines(logs); !maps.Equal(got, want) {
		t.Errorf("sign-in lines = %v, want %v\nlogs:\n%s", got, want, logs)
	}
}

// TestSignInReportIsBounded pins the report state's cap: past maxEntries distinct tokens keys nothing new is tracked.
func TestSignInReportIsBounded(t *testing.T) {
	s := newStore(t)
	captureLogs(t)
	for i := range maxEntries + 1 {
		s.Get(0, fmt.Sprintf("kiro.mcp.%064x.tokens", i))
	}
	s.mu.Lock()
	n := len(s.reported)
	s.mu.Unlock()
	if n != maxEntries {
		t.Errorf("len(reported) = %d after %d distinct keys, want the cap %d", n, maxEntries+1, maxEntries)
	}
}

// Credentials lists what text shown to a person must never carry: a client secret whole, and the tokens and
// client secret a JSON grant names at any depth; an issuer, a client id and an in-memory key are no credential.
func TestCredentials(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	target := strings.Repeat("cd", 32)
	for key, value := range map[string]string{
		"kiro.mcp.client-secret." + target:                        "cs-value",
		"kiro.mcp.client-secret-issuer." + sha256Hex(target, "x"): "https://login.example.com",
		realKey:         `{"client_id":"probe-client","client_secret":"dcr-secret"}`,
		keyOf("tokens"): `{"access_token":"at-value","refresh_token":"rt-value","expires_in":3600}`,
		idpKey:          `{"tokens":{"id_token":"idt-value","access_token":"idp-at"},"account":"me"}`,
		keyOf("pkce"):   "verifier-value",
	} {
		if err := s.Set(ctx, 0, key, value); err != nil {
			t.Fatalf("Set(%s) = %v", key, err)
		}
	}
	got := s.Credentials()
	slices.Sort(got)
	want := []string{"at-value", "cs-value", "dcr-secret", "idp-at", "idt-value", "rt-value"}
	if !slices.Equal(got, want) {
		t.Errorf("Credentials() = %q, want %q", got, want)
	}
	var none *Store
	if c := none.Credentials(); c != nil {
		t.Errorf("nil store Credentials() = %q, want nil", c)
	}
}
