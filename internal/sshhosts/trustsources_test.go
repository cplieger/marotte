package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestScanClassifiesEveryTrustSource checks that a pin ssh reads from the global database takes part in the
// changed-key stop: native ssh looks the host up in every known-hosts source it reads.
func TestScanClassifiesEveryTrustSource(t *testing.T) {
	t.Parallel()
	a, b := newHostKey(t, "ed25519"), newHostKey(t, "ed25519")
	const h = "192.168.1.77"
	cases := []struct {
		name      string
		global    string
		personal  string
		want      ScanState
		trustable bool
	}{
		{name: "global-only mismatch", global: h + " " + b.line + "\n", want: ScanChanged},
		{name: "global-only match", global: h + " " + a.line + "\n", want: ScanNew, trustable: true},
		{name: "global revocation", global: "@revoked * " + a.line + "\n", personal: h + " " + a.line + "\n", want: ScanRevoked},
		// ssh accepts the key when any line for the host matches it, whatever another line says.
		{name: "global mismatch beside a personal match", global: h + " " + b.line + "\n", personal: h + " " + a.line + "\n", want: ScanPinned},
		{name: "global match and personal pin", global: h + " " + a.line + "\n", personal: h + " " + a.line + "\n", want: ScanPinned},
		{name: "absent default global database", want: ScanNew, trustable: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sys := t.TempDir()
			s, dir, fake := newKeyService(t, Config{}, sys)
			writeFile(t, filepath.Join(dir, "config"), handConfig, 0o600)
			global := filepath.Join(sys, "ssh_known_hosts")
			if tc.global != "" {
				writeFile(t, global, tc.global, 0o644)
			}
			if tc.personal != "" {
				writeFile(t, knownHostsPath(dir), tc.personal, 0o600)
			}
			scriptSSH(fake, resolvedAs(h, "22",
				"userknownhostsfile "+knownHostsPath(dir)+" "+knownHostsPath(dir)+"2",
				"globalknownhostsfile "+global+" "+global+"2"), nil)
			scriptKeyscan(fake, h, a)

			scan, err := s.scan(t.Context(), "borgcube")
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.State != tc.want {
				t.Errorf("state = %q, want %q", scan.State, tc.want)
			}
			_, err = s.trust(t.Context(), "borgcube", checkHost, []string{a.fp})
			if tc.trustable {
				if err != nil {
					t.Errorf("trust: %v, want the key appended", err)
				}
				return
			}
			if tc.want == ScanPinned {
				return
			}
			if !errors.Is(err, errStateMoved) {
				t.Errorf("trust = %v, want a refusal", err)
			}
			if got, rerr := os.ReadFile(knownHostsPath(dir)); tc.personal == "" && !errors.Is(rerr, os.ErrNotExist) {
				t.Errorf("known_hosts = %q, %v, want nothing appended", got, rerr)
			}
		})
	}
}
