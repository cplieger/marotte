package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// plantManagedPair writes a usable marotte-keys/<name>/ pair with the real ssh-keygen.
func plantManagedPair(t *testing.T, dir, name string) {
	t.Helper()
	keyDir := filepath.Join(dir, keysDirName, name)
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	keygen(t, "-q", "-t", "ed25519", "-N", "", "-C", name, "-f", filepath.Join(keyDir, "id"))
}

func keyByRef(t *testing.T, v View, ref string) Key {
	t.Helper()
	i := slices.IndexFunc(v.Keys, func(k Key) bool { return k.Ref == ref })
	if i < 0 {
		t.Fatalf("no key with ref %s in %+v", ref, v.Keys)
	}
	return v.Keys[i]
}

func wantKeyUnusable(t *testing.T, err error, ref string, status KeyStatus) {
	t.Helper()
	var ku *keyUnusableError
	if !errors.As(err, &ku) || ku.Ref != ref || ku.Status != status {
		t.Errorf("err = %v, want key_unusable %s %s", err, ref, status)
	}
}

func TestLegacyPairsListed(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "id_ed25519")
	sv, err := s.SaveHost(t.Context(), &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: "id_ed25519"})
	v := sv.View
	if err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	k := keyByRef(t, v, "id_ed25519")
	if k.Location != keyLocationLegacy || k.Name != "id_ed25519" || k.Status != KeyUsable {
		t.Errorf("key = %+v, want legacy usable id_ed25519", k)
	}
	if !slices.Equal(k.UsedBy, []string{"web1"}) {
		t.Errorf("used_by = %v, want [web1]", k.UsedBy)
	}
	conf := readFile(t, filepath.Join(dir, managedName))
	if want := " IdentityFile \"" + dir + "/id_ed25519\"\n"; !strings.Contains(conf, want) {
		t.Errorf("marotte.conf %q lacks %q", conf, want)
	}
}

func TestKeyNameCollisionListedTwice(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "deploy")
	plantManagedPair(t, dir, "deploy")
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	managed, legacy := keyByRef(t, v, managedKeyRef("deploy")), keyByRef(t, v, "deploy")
	if managed.Location != keyLocationManaged || legacy.Location != keyLocationLegacy || managed.Fingerprint == legacy.Fingerprint {
		t.Errorf("managed %+v, legacy %+v: want two distinct listings", managed, legacy)
	}
	sv, err := s.SaveHost(t.Context(), &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: managedKeyRef("deploy")})
	v = sv.View
	if err != nil {
		t.Fatalf("SaveHost by ref: %v", err)
	}
	if h := findHost(t, v, "web1"); h.IdentityFile != dir+"/"+managedKeyRef("deploy") {
		t.Errorf("identity_file = %s, want the managed pair's", h.IdentityFile)
	}
}

func TestUnrelatedSaveKeepsHostWithMissingKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, ref, removed string
		plant              func(t *testing.T, dir string)
	}{
		{"managed without id.pub", managedKeyRef("gone"), keysDirName + "/gone/id.pub", func(t *testing.T, dir string) { plantManagedPair(t, dir, "gone") }},
		{"legacy without its private half", "gone", "gone", func(t *testing.T, dir string) { plantKeyFiles(t, dir, "gone") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, dir, fake := newKeyService(t, Config{})
			c.plant(t, dir)
			plantKeyFiles(t, dir, "other")
			if _, err := s.SaveHost(t.Context(), &HostInput{Alias: "first", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: c.ref}); err != nil {
				t.Fatalf("SaveHost first: %v", err)
			}
			conf := filepath.Join(dir, managedName)
			before := readFile(t, conf)
			kept := filepath.Join(t.TempDir(), "kept")
			if err := os.Rename(filepath.Join(dir, c.removed), kept); err != nil {
				t.Fatal(err)
			}
			sv, err := s.SaveHost(t.Context(), &HostInput{Alias: "second", HostName: "10.0.0.6", User: "deploy", Port: 22, Key: "other"})
			v := sv.View
			if err != nil {
				t.Fatalf("SaveHost second: %v", err)
			}
			after := readFile(t, conf)
			if len(after) < len(before) || after[:len(before)] != before {
				t.Errorf("marotte.conf lost or changed first's block:\nbefore %q\nafter  %q", before, after)
			}
			if h := findHost(t, v, "first"); h.KeyStatus != KeyMissing {
				t.Errorf("first's key_status = %q, want missing", h.KeyStatus)
			}
			_, err = s.check(t.Context(), "first", "10.0.0.5")
			wantKeyUnusable(t, err, c.ref, KeyMissing)
			if calls := fake.callsOf(binSSH); len(calls) != 0 {
				t.Errorf("Check of a host with a missing key ran ssh %q", calls)
			}
			written := readFile(t, conf)
			if err := os.Rename(kept, filepath.Join(dir, c.removed)); err != nil {
				t.Fatal(err)
			}
			v, err = s.list(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if h := findHost(t, v, "first"); h.KeyStatus != KeyUsable {
				t.Errorf("first's key_status after the restore = %q, want usable", h.KeyStatus)
			}
			if readFile(t, conf) != written {
				t.Error("listing after the restore wrote marotte.conf")
			}
		})
	}
}

// TestMismatchedPairBoundary uses the real ssh-keygen: a private half that derives another key than its .pub.
func TestMismatchedPairBoundary(t *testing.T) {
	t.Parallel()
	other := fixtureKey(t, "")
	cases := []struct {
		name, ref, pub string
		plant          func(t *testing.T, dir string)
	}{
		{"managed", managedKeyRef("mixed"), keysDirName + "/mixed/id.pub", func(t *testing.T, dir string) { plantManagedPair(t, dir, "mixed") }},
		{"legacy", "mixed", "mixed.pub", func(t *testing.T, dir string) { plantKeyFiles(t, dir, "mixed") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, dir, fake := newKeyService(t, Config{}, filepath.Dir(other))
			c.plant(t, dir)
			if _, err := s.SaveHost(t.Context(), &HostInput{Alias: "web1", HostName: "10.0.0.5", User: "deploy", Port: 22, Key: c.ref}); err != nil {
				t.Fatalf("SaveHost while usable: %v", err)
			}
			writeFile(t, filepath.Join(dir, c.pub), readFile(t, other+".pub"), 0o644)
			v, err := s.list(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if k := keyByRef(t, v, c.ref); k.Status != KeyMismatched {
				t.Errorf("status = %q, want mismatched", k.Status)
			}
			_, err = s.SaveHost(t.Context(), &HostInput{Alias: "web2", HostName: "10.0.0.6", User: "deploy", Port: 22, Key: c.ref})
			wantKeyUnusable(t, err, c.ref, KeyMismatched)
			_, err = s.check(t.Context(), "web1", "10.0.0.5")
			wantKeyUnusable(t, err, c.ref, KeyMismatched)
			if calls := fake.callsOf(binSSH); len(calls) != 0 {
				t.Errorf("Check of a mismatched pair ran ssh %q", calls)
			}
		})
	}
}

// keyPairState fails unless marotte-keys/<name> under dir holds both halves with private's bytes or is absent,
// and tx/ is empty. It answers whether the pair is present.
func keyPairState(t *testing.T, dir, name, private string) bool {
	t.Helper()
	keyDir := filepath.Join(dir, keysDirName, name)
	if !exists(keyDir) {
		return false
	}
	priv, err := os.ReadFile(filepath.Join(keyDir, txKeyPrivate))
	if err != nil || string(priv) != private {
		t.Errorf("marotte-keys/%s/id = %q, %v; want the imported key", name, priv, err)
	}
	if _, err := os.ReadFile(filepath.Join(keyDir, txKeyPublic)); err != nil {
		t.Errorf("marotte-keys/%s holds no id.pub: %v", name, err)
	}
	return true
}

// TestKeyCreateCrashPoints stops the process at every fsx call of an import, then restarts; and at each stop a
// power loss drops any subset of the changes not yet synced before the restart.
func TestKeyCreateCrashPoints(t *testing.T) {
	t.Parallel()
	src := fixtureKey(t, "")
	private := readFile(t, src)
	calls := func() int {
		s, dir, _ := newKeyService(t, Config{}, filepath.Dir(src))
		c := newCrashFS(t, dir)
		s.fs = c
		if _, err := s.importKey(t.Context(), "deploy", []byte(private)); err != nil {
			t.Fatalf("importKey without a crash: %v", err)
		}
		return c.Calls()
	}()
	for n := 1; n <= calls; n++ {
		t.Run("call "+strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			s, dir, _ := newKeyService(t, Config{}, filepath.Dir(src))
			c := newCrashFS(t, dir)
			s.fs = c
			c.CrashAt(n)
			// A death after the publish sync can still answer 201: only the cleanup's calls failed.
			_, _ = s.importKey(t.Context(), "deploy", []byte(private))
			restart := func(t *testing.T, tree string) {
				t.Helper()
				r, err := New(&Config{Dir: openTestDir(t, tree), Runner: newFakeRunner(t, tree)})
				if err != nil {
					t.Fatalf("New after the crash: %v", err)
				}
				_ = r.Close()
				keyPairState(t, tree, "deploy", private)
				if left := txEntries(t, tree); len(left) != 0 {
					t.Errorf("tx/ holds %q after the restart", left)
				}
			}
			forEachSubset(t, c.Pending(), func(keep func(int) bool) { restart(t, c.PowerLoss(keep)) })
			restart(t, dir)
		})
	}
	t.Run("power loss after the answer", func(t *testing.T) {
		t.Parallel()
		s, dir, _ := newKeyService(t, Config{}, filepath.Dir(src))
		c := newCrashFS(t, dir)
		s.fs = c
		if _, err := s.importKey(t.Context(), "deploy", []byte(private)); err != nil {
			t.Fatal(err)
		}
		forEachSubset(t, c.Pending(), func(keep func(int) bool) {
			if tree := c.PowerLoss(keep); !keyPairState(t, tree, "deploy", private) {
				t.Error("a power loss after the 201 lost the key")
			}
		})
	})
}
