package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnreadableDatabaseRefused checks that a known-hosts database that exists but cannot be read whole stops Scan,
// Trust and Check before any connection: ssh would skip it, which could hide a pin or a revocation.
func TestUnreadableDatabaseRefused(t *testing.T) {
	k := newHostKey(t, "ed25519")
	const h = "192.168.1.77"
	cases := []struct {
		name, reason string
		setup        func(t *testing.T, path string)
	}{
		{name: "unreadable", reason: "unreadable", setup: func(t *testing.T, path string) {
			// A regular file where a directory should be: stat fails with ENOTDIR, also as root.
			writeFile(t, filepath.Dir(path), "", 0o644)
		}},
		{name: "not regular", reason: "not_regular", setup: func(t *testing.T, path string) {
			mkdir(t, filepath.Dir(path))
			mkdir(t, path)
		}},
		{name: "too large", reason: "too_large", setup: func(t *testing.T, path string) {
			mkdir(t, filepath.Dir(path))
			writeFile(t, path, strings.Repeat("#\n", 1<<19+1), 0o644)
		}},
	}
	for _, list := range []string{"userknownhostsfile", "globalknownhostsfile"} {
		for _, tc := range cases {
			t.Run(list+" "+tc.name, func(t *testing.T) {
				sys := t.TempDir()
				path := filepath.Join(sys, "sub", "kh")
				tc.setup(t, path)
				s, dir, fake := newKeyService(t, Config{}, sys)
				writeFile(t, filepath.Join(dir, "config"), handConfig, 0o600)
				writeFile(t, knownHostsPath(dir), h+" "+k.line+"\n", 0o600)
				user, global := knownHostsPath(dir), sshNone
				if list == "userknownhostsfile" {
					user += " " + path
				} else {
					global = path
				}
				scriptSSH(fake, resolvedAs(h, "22", "userknownhostsfile "+user, "globalknownhostsfile "+global), nil)
				scriptKeyscan(fake, h, k)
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
				_, err = s.trust(t.Context(), "borgcube", []string{k.fp})
				want("trust", err)
				_, err = s.check(t.Context(), "borgcube")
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
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}
