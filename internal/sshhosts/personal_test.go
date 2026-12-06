package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestTrustDestinationMustBePersonal checks that a ~/.ssh/known_hosts the global list also reaches, by the same
// path or the same file, is refused before any connection and before any append: a pin written there would count
// as a global one, so every Trust would append again and never read pinned.
func TestTrustDestinationMustBePersonal(t *testing.T) {
	k := newHostKey(t, "ed25519")
	const h = "192.168.1.77"
	cases := []struct {
		name   string
		exists bool
		global func(t *testing.T, sys, personal string) string
	}{
		{name: "same path before the first trust", global: func(_ *testing.T, _, personal string) string {
			return personal
		}},
		{name: "same path", exists: true, global: func(_ *testing.T, _, personal string) string {
			return personal
		}},
		{name: "hard link", exists: true, global: func(t *testing.T, sys, personal string) string {
			link := filepath.Join(sys, "ssh_known_hosts")
			if err := os.Link(personal, link); err != nil {
				t.Fatal(err)
			}
			return link
		}},
		{name: "symlink", exists: true, global: func(t *testing.T, sys, personal string) string {
			link := filepath.Join(sys, "ssh_known_hosts")
			if err := os.Symlink(personal, link); err != nil {
				t.Fatal(err)
			}
			return link
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sys := t.TempDir()
			s, dir, fake := newKeyService(t, Config{}, sys)
			writeFile(t, filepath.Join(dir, "config"), handConfig, 0o600)
			personal := knownHostsPath(dir)
			if tc.exists {
				writeFile(t, personal, "other.example ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKa1\n", 0o600)
			}
			global := tc.global(t, sys, personal)
			scriptSSH(fake, resolvedAs(h, "22", "userknownhostsfile "+personal, "globalknownhostsfile "+global), nil)
			scriptKeyscan(fake, h, k)
			before, _ := os.ReadFile(personal)
			want := func(op string, err error) {
				t.Helper()
				un, ok := errors.AsType[*unsupportedError](err)
				if !ok || un.Alias != "borgcube" || un.Directive != "globalknownhostsfile" || un.Reason != unsupportedPersonalShared {
					t.Errorf("%s = %v, want config_unsupported globalknownhostsfile personal_shared for borgcube", op, err)
				}
			}
			_, err := s.scan(t.Context(), "borgcube")
			want("scan", err)
			for i := range 2 {
				_, err = s.trust(t.Context(), "borgcube", checkHost, []string{k.fp})
				want("trust "+string(rune('1'+i)), err)
			}
			_, err = s.check(t.Context(), "borgcube", checkHost)
			want("check", err)
			if n := len(fake.callsOf(binKeyscan)); n != 0 {
				t.Errorf("%d keyscan calls, want none", n)
			}
			after, rerr := os.ReadFile(personal)
			switch {
			case !tc.exists && !errors.Is(rerr, os.ErrNotExist):
				t.Errorf("known_hosts = %q, %v, want it still absent", after, rerr)
			case tc.exists && string(after) != string(before):
				t.Errorf("known_hosts = %q, want it unchanged", after)
			}
		})
	}
}
