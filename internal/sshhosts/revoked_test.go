package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// revocationFixture is a service whose hand-written host borgcube resolves with the given RevokedHostKeys line
// and whose known_hosts already pins k.
func revocationFixture(t *testing.T, sys string, k hostKeyFixture, revoked string) (*Service, string, *fakeRunner) {
	t.Helper()
	const h = "192.168.1.77"
	s, dir, fake := newKeyService(t, Config{}, sys)
	writeFile(t, filepath.Join(dir, "config"), handConfig, 0o600)
	writeFile(t, knownHostsPath(dir), h+" "+k.line+"\n", 0o600)
	extra := []string{"userknownhostsfile " + knownHostsPath(dir), "globalknownhostsfile none"}
	if revoked != "" {
		extra = append(extra, "revokedhostkeys "+revoked)
	}
	scriptSSH(fake, resolvedAs(h, "22", extra...), nil)
	scriptKeyscan(fake, h, k)
	return s, dir, fake
}

// krlFor is a binary KRL that ssh-keygen -k writes revoking k.
func krlFor(t *testing.T, k hostKeyFixture) []byte {
	t.Helper()
	tmp := t.TempDir()
	writeFile(t, filepath.Join(tmp, "k.pub"), k.line+"\n", 0o600)
	keygen(t, "-k", "-f", filepath.Join(tmp, "krl"), filepath.Join(tmp, "k.pub"))
	data, err := os.ReadFile(filepath.Join(tmp, "krl"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestRevokedHostKeysRefused checks that a configured revocation source ssh cannot read stops Scan, Trust and Check
// before any connection: native ssh fails host authentication on each of these files.
func TestRevokedHostKeysRefused(t *testing.T) {
	k := newHostKey(t, "ed25519")
	cases := []struct {
		name, reason string
		// setup makes the source at path; nil leaves it absent.
		setup func(t *testing.T, path string)
	}{
		{name: "absent", reason: "absent"},
		{name: "unreadable", reason: "unreadable", setup: func(t *testing.T, path string) {
			// A regular file where a directory should be: open fails with ENOTDIR, also as root.
			writeFile(t, filepath.Dir(path), "", 0o644)
		}},
		{name: "not regular", reason: "not_regular", setup: func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "too large", reason: "too_large", setup: func(t *testing.T, path string) {
			writeFile(t, path, strings.Repeat("#\n", 1<<19+1), 0o644)
		}},
		{name: "known-hosts line in a text list", reason: "malformed", setup: func(t *testing.T, path string) {
			writeFile(t, path, "192.168.1.77 "+k.line+"\n", 0o644)
		}},
		{name: "damaged KRL magic", reason: "malformed", setup: func(t *testing.T, path string) {
			writeFile(t, path, "SSHKRL\nx", 0o644)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sys := t.TempDir()
			path := filepath.Join(sys, "sub", "krl")
			if tc.name != "unreadable" {
				if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.setup != nil {
				tc.setup(t, path)
			}
			s, dir, fake := revocationFixture(t, sys, k, path)
			before := readFile(t, knownHostsPath(dir))
			want := func(op string, err error) {
				t.Helper()
				li, ok := errors.AsType[*lookupIncompleteError](err)
				if !ok || li.Source != path || li.Reason != tc.reason {
					t.Errorf("%s = %v, want lookup_incomplete {%s, %s}", op, err, path, tc.reason)
				}
			}
			_, err := s.scan(t.Context(), "borgcube")
			want("scan", err)
			_, err = s.trust(t.Context(), "borgcube", checkHost, []string{k.fp})
			want("trust", err)
			_, err = s.check(t.Context(), "borgcube", checkHost)
			want("check", err)
			if n := len(fake.callsOf(binKeyscan)); n != 0 {
				t.Errorf("%d keyscan calls, want none", n)
			}
			if got := readFile(t, knownHostsPath(dir)); got != before {
				t.Errorf("known_hosts = %q, want it unchanged", got)
			}
		})
	}
}

// TestRevokedHostKeysClassified checks that a readable revocation source is parsed as what it is: a KRL through
// ssh-keygen -Q, anything else as a text list of public keys.
func TestRevokedHostKeysClassified(t *testing.T) {
	k, other := newHostKey(t, "ed25519"), newHostKey(t, "ed25519")
	cases := []struct {
		name string
		// data is the source's content; nil with revoked "" leaves RevokedHostKeys unset.
		data    []byte
		revoked string
		want    ScanState
	}{
		{name: "unset", want: ScanPinned},
		{name: "none", revoked: sshNone, want: ScanPinned},
		{name: "KRL naming the key", data: krlFor(t, k), want: ScanRevoked},
		{name: "KRL naming another key", data: krlFor(t, other), want: ScanPinned},
		{name: "text list naming the key", data: []byte("# revoked\n\n" + k.line + " old gateway\n"), want: ScanRevoked},
		{name: "text list naming another key", data: []byte(other.line + "\n"), want: ScanPinned},
		{name: "empty text list", data: []byte{}, want: ScanPinned},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sys := t.TempDir()
			revoked := tc.revoked
			if tc.data != nil {
				revoked = filepath.Join(sys, "krl")
				if err := os.WriteFile(revoked, tc.data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			s, dir, _ := revocationFixture(t, sys, k, revoked)
			before := readFile(t, knownHostsPath(dir))
			scan, err := s.scan(t.Context(), "borgcube")
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.State != tc.want {
				t.Errorf("state = %q, want %q", scan.State, tc.want)
			}
			if tc.want == ScanRevoked {
				if _, err := s.trust(t.Context(), "borgcube", checkHost, []string{k.fp}); !errors.Is(err, errStateMoved) {
					t.Errorf("trust = %v, want a refusal", err)
				}
				if got := readFile(t, knownHostsPath(dir)); got != before {
					t.Errorf("known_hosts = %q, want it unchanged", got)
				}
			}
		})
	}
}
