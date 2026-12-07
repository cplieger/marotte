package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestRelativeSourceRefused checks that a trust source ssh would open relative to its working directory stops
// Scan before any connection, from whichever directory the server runs.
func TestRelativeSourceRefused(t *testing.T) {
	k := newHostKey(t, "ed25519")
	const h = "192.168.1.77"
	cases := []struct {
		name, directive, line string
	}{
		{name: "user list", directive: "userknownhostsfile", line: "userknownhostsfile rel-kh"},
		{name: "second user member", directive: "userknownhostsfile", line: "userknownhostsfile /abs/kh rel-kh"},
		{name: "global list", directive: "globalknownhostsfile", line: "globalknownhostsfile ~/.ssh/kh"},
		{name: "revocations", directive: "revokedhostkeys", line: "revokedhostkeys rel-krl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, wd := range []string{"empty", "pinned"} {
				s, dir, fake := newScanService(t)
				cwd := t.TempDir()
				if wd == "pinned" {
					writeFile(t, filepath.Join(cwd, "rel-kh"), h+" "+k.line+"\n", 0o600)
				}
				t.Chdir(cwd)
				scriptSSH(fake, resolvedAs(h, "22", tc.line), nil)
				scriptKeyscan(fake, h, k)

				_, err := s.scan(t.Context(), "borgcube")
				un, ok := errors.AsType[*unsupportedError](err)
				if !ok || un.Directive != tc.directive || un.Reason != unsupportedRelativePath || un.Alias != "borgcube" {
					t.Errorf("%s: scan = %v, want config_unsupported %s relative_path for borgcube", wd, err, tc.directive)
				}
				if n := len(fake.callsOf(binKeyscan)); n != 0 {
					t.Errorf("%s: %d keyscan calls, want none", wd, n)
				}
				if _, err := s.trust(t.Context(), "borgcube", checkHost, []string{k.fp}); !errors.Is(err, errConfigUnsupported) {
					t.Errorf("%s: trust = %v, want config_unsupported", wd, err)
				}
				if got, err := os.ReadFile(knownHostsPath(dir)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s: known_hosts = %q, %v, want nothing appended", wd, got, err)
				}
			}
		})
	}
}
