package secretstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

// realKey has the exact shape KAS derives (sha256("http://127.0.0.1:46877/mcp" + "|")).
const realKey = "kiro.mcp.2a0a3d1d4672ffaff77fcbe95f21be210e2e444f1b152fb537773dd72a3ddf3a.client"

// keyOf is realKey's server configuration's key for kind.
func keyOf(kind string) string { return strings.TrimSuffix(realKey, "client") + kind }

// idpKey has the shape KAS gives the organization session (sha256 of "<issuer>|<client id>").
var idpKey = "kiro.mcp.idp." + strings.Repeat("ab", 32) + ".session"

// grantKey is the client key of the i-th distinct server configuration.
func grantKey(i int) string { return fmt.Sprintf("kiro.mcp.%064x.client", i) }

// TestRoundTripAcrossProcesses pins that a credential stored by one process is readable by
// the next.
// TestFileIs0600 pins the permission. These are OAuth client secrets and
// refresh tokens, so a group- or world-readable file is a leak.
// TestLoadTightensLoosePerms covers a file written by an older build, or copied
// onto the volume by hand: opening it must narrow the mode rather than trust it.
func open(t testing.TB, db *store.DB) *Store {
	t.Helper()
	s, err := New(t.Context(), db.Setup(), db.Keys())
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}
	return s
}

func newStore(t testing.TB) *Store {
	t.Helper()
	return open(t, testsupport.SetupDB(t, Part))
}

// storedKeys returns the keys marotte.db holds.
func storedKeys(t *testing.T, db *store.DB) (stored []string) {
	t.Helper()
	err := db.Setup().Read(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		stored, err = sqlitestore.All(ctx, tx, func(rs *sql.Rows) (key string, err error) {
			err = rs.Scan(&key)
			return key, err
		}, `select key from tool_secrets order by key`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func statement(t *testing.T, db *store.DB, sql string, args ...any) {
	t.Helper()
	err := db.Setup().Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, sql, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// fullDisk is a file no save reaches while err is set.
type fullDisk struct {
	file
	err error
}

func (d *fullDisk) Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	if d.err != nil {
		return d.err
	}
	return d.file.Save(ctx, fn)
}

func newFullDisk(t *testing.T) (*Store, *fullDisk) {
	t.Helper()
	db := testsupport.SetupDB(t, Part)
	d := &fullDisk{file: db.Setup()}
	s, err := New(t.Context(), d, db.Keys())
	if err != nil {
		t.Fatal(err)
	}
	return s, d
}

func TestAFailedSaveChangesNothing(t *testing.T) {
	s, disk := newFullDisk(t)
	ctx := t.Context()
	for _, k := range []string{realKey, idpKey} {
		if err := s.Set(ctx, 0, k, "original"); err != nil {
			t.Fatal(err)
		}
	}
	disk.err = errors.New("the disk is full")
	change := s.BeginIdentityProviderChange(false)
	for what, err := range map[string]error{
		"Set":            s.Set(ctx, 0, realKey, "replacement"),
		"Delete":         s.Delete(ctx, 0, realKey),
		"DeleteSessions": change.DeleteSessions(ctx),
	} {
		if !errors.Is(err, disk.err) {
			t.Errorf("%s = %v, want the disk's error", what, err)
		}
	}
	change.End()
	for _, k := range []string{realKey, idpKey} {
		if v, ok := s.Get(0, k); !ok || v != "original" {
			t.Errorf("Get(%s) = %q, %v, want what was there", k, v, ok)
		}
	}
}

func TestTheFileHoldsNoReadableValue(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir, "test", Part)
	if err != nil {
		t.Fatal(err)
	}
	if err := open(t, db).Set(t.Context(), 0, realKey, "a-value-nobody-may-read"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	seen := false
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte("a-value-nobody-may-read")) {
			t.Errorf("%s holds the value as it is", d.Name())
		}
		seen = seen || bytes.Contains(data, []byte(realKey))
		return err
	})
	if err != nil || !seen {
		t.Errorf("reading the files: %v, the key's row found: %v", err, seen)
	}
}

// Another key file lies there, or a restore brought the row back without its value.
func TestAValueThatIsNotThereAnyMore(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	s := open(t, db)
	for _, kind := range []string{"client", "tokens", "kiro-path-client"} {
		if err := s.Set(t.Context(), 0, keyOf(kind), "v-"+kind); err != nil {
			t.Fatal(err)
		}
	}
	statement(t, db, `update tool_secrets set value = 'sealed with another key' where key = ?`, keyOf("client"))
	statement(t, db, `update tool_secrets set value = null where key = ?`, keyOf("tokens"))
	s = open(t, db)
	for kind, want := range map[string]string{"client": "", "tokens": "", "kiro-path-client": "v-kiro-path-client"} {
		if v, ok := s.Get(0, keyOf(kind)); v != want || ok != (want != "") {
			t.Errorf("Get(%s) = %q, %v, want %q", kind, v, ok, want)
		}
	}
	if err := s.Set(t.Context(), 0, keyOf("client"), "again"); err != nil {
		t.Fatal(err)
	}
	if v, _ := open(t, db).Get(0, keyOf("client")); v != "again" {
		t.Errorf("Get() = %q after the next sign-in and a restart, want it", v)
	}
}

func TestNew_WithoutADatabaseOrAKey(t *testing.T) {
	if _, err := New(t.Context(), testsupport.ChatDB(t, t.TempDir()).Setup(), nil); err == nil {
		t.Error("New over a database that is not open = nil, want its error: the engine must not think its sign-ins are kept")
	}
	db := testsupport.SetupDB(t, Part)
	if err := open(t, db).Set(t.Context(), 0, realKey, "v"); err != nil {
		t.Fatal(err)
	}
	if _, err := New(t.Context(), db.Setup(), noKey{}); !errors.Is(err, errNoKey) {
		t.Errorf("New without the key = %v, want its error", err)
	}
}

var errNoKey = errors.New("the key file is missing")

type noKey struct{}

func (noKey) Sealer(context.Context) (*sealed.Sealer, error) { return nil, errNoKey }

// FuzzKeysAndValues checks arbitrary (untrusted) keys and values: an accepted pair
// round-trips byte-for-byte, also after a restart, and a rejected one leaves no trace.
func FuzzKeysAndValues(f *testing.F) {
	f.Add(realKey, `{"client_id":"x"}`)
	f.Add(keyOf("verifier"), "pkce")
	f.Add(strings.ToUpper(realKey), "not the grant's case")
	f.Add("", "")
	f.Add("k\x00v", "nul")
	f.Add("ключ", "юникод")
	f.Add(strings.Repeat("k", maxKeyBytes), "at the key limit")
	f.Add(realKey, "\x9c")
	f.Add("\xfe", "0")

	db := testsupport.SetupDB(f, Part)
	f.Fuzz(func(t *testing.T, key, value string) {
		s := open(t, db)
		if err := s.Set(t.Context(), 0, key, value); err != nil {
			if _, ok := s.Get(0, key); ok {
				t.Errorf("Set(%q) failed but the key is present", key)
			}
			return
		}
		if got, ok := s.Get(0, key); !ok || got != value {
			t.Errorf("Get(%q) = %q, %v, want %q", key, got, ok, value)
		}
		got, ok := open(t, db).Get(0, key)
		if grant := durableKey.MatchString(key); ok != grant || grant && got != value {
			t.Errorf("after a restart Get(%q) = %q, %v, want it only for a grant", key, got, ok)
		}
		if err := s.Delete(t.Context(), 0, key); err != nil {
			t.Fatal(err)
		}
	})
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
// Copies an earlier build moved aside hold grants no delete reaches, so opening the store removes them.
// Operator files beside the store that only resemble a moved-aside copy survive the open.
// A grant-holding file the open cannot delete fails the open, so no store serves beside it.
// A folder the open cannot list may hold a moved-aside copy no delete reaches, so the open fails.
// The handler is global, so this package's tests never run in parallel.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

// TestPersistFailureRollsBack pins that the in-memory map never claims a durability the disk
// lacks. The persist is broken with a DIRECTORY at the store path: rename(2) refuses it
// even for root, where an unwritable parent would not (uid 0 bypasses DAC).
// TestOnDiskShape pins the file format: a flat map of PLAINTEXT key → base64 value.
// TestUndecodableEntryDropped covers a hand-edited or truncated entry: it costs
// that one credential (KAS re-derives it), never the whole store.
// FuzzKeysAndValues checks arbitrary (untrusted) keys and values: an accepted pair
// round-trips byte-for-byte, a rejected one leaves no trace, nothing escapes the directory.
// storedKeys returns the keys the file at dir holds.
// TestOnlyTheGrantPersists pins that the file holds the grant and nothing else: KAS reads the verifier and the
// discovery state from storage only on a new connection object, so persisting them carries a spent verifier and a
// stale authorization server across restarts.
func TestOnlyTheGrantPersists(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	s := open(t, db)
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
	if got := storedKeys(t, db); !slices.Equal(got, grant) {
		t.Errorf("file keys = %v, want only %v", got, grant)
	}
	reopened := open(t, db)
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
	db := testsupport.SetupDB(t, Part)
	s := open(t, db)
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
	if got := storedKeys(t, db); !slices.Equal(got, grant) {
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
	db := testsupport.SetupDB(t, Part)
	s := open(t, db)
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
	if got := storedKeys(t, db); !slices.Equal(got, durable) {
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
	reopened := open(t, db)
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
	if got := storedKeys(t, db); len(got) != 0 {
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
	db := testsupport.SetupDB(t, Part)
	s := open(t, db)
	if err := s.Set(t.Context(), 0, idpKey, "session"); err != nil {
		t.Fatalf("Set(idp session) error = %v", err)
	}
	s.BeginGeneration(0)
	if v, ok := s.Get(0, idpKey); !ok || v != "session" {
		t.Errorf("Get(idp session) after BeginGeneration = (%q, %v), want (\"session\", true)", v, ok)
	}
	reopened := open(t, db)
	if v, ok := reopened.Get(0, idpKey); !ok || v != "session" {
		t.Errorf("Get(idp session) after a reopen = (%q, %v), want (\"session\", true)", v, ok)
	}
	if err := reopened.Delete(t.Context(), 0, idpKey); err != nil {
		t.Fatalf("Delete(idp session) error = %v", err)
	}
	if got := storedKeys(t, db); len(got) != 0 {
		t.Errorf("file keys after the sign-out's Delete = %v, want none", got)
	}
}

// TestLoadDropsNonDurableEntries pins the file boundary: an entry Set would not have written is not served, and the
// next persist rewrites the file without it.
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
	db := testsupport.SetupDB(t, Part)
	s := open(t, db)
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
	if got := storedKeys(t, db); !slices.Equal(got, kept) {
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
	reopened := open(t, db)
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
	db := testsupport.SetupDB(t, Part)
	s := open(t, db)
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
	reopened := open(t, db)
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
	db := testsupport.SetupDB(t, Part)
	s := open(t, db)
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

	reopened := open(t, db)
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
// TestSignInReportSkipsAFailedSave pins that a save the store does not hold is never reported as saved: the failure
// is the caller's to report, and the next read still says no saved sign-in.
func TestSignInReportSkipsAFailedSave(t *testing.T) {
	s, disk := newFullDisk(t)
	key := keyOf("tokens")
	logs := captureLogs(t)

	disk.err = errors.New("the disk is full")
	if err := s.Set(t.Context(), 0, key, "t"); err == nil {
		t.Fatal("Set() error = nil on a full disk, want an error")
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
