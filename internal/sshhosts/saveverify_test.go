package sshhosts

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSaveVerifiesPublishedTree is Save step 5: after publication marotte walks the published tree again, so a file
// that appears between the publication and the walk decides the verification.
func TestSaveVerifiesPublishedTree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, file, data string
		mode             os.FileMode
		want             Verification
	}{
		{"verified", "", "", 0, Verification{State: VerificationVerified}},
		{
			"unreadable", "zz.conf", "Host other\n  User x\n", 0o666,
			Verification{State: VerificationUnverified, File: "config.d/zz.conf", Reason: VerificationUnreadable},
		},
		{
			"interference", "00-new.conf", "Host web1\n  User other\n", 0o600,
			Verification{State: VerificationUnverified, File: "config.d/00-new.conf", Reason: VerificationInterference},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var dir string
			s, d := newTestService(t, Config{afterPublish: func() {
				if tc.file != "" {
					writeFile(t, filepath.Join(dir, "config.d", tc.file), tc.data, tc.mode)
				}
			}})
			dir = d
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n", 0o600)
			got, err := s.SaveHost(t.Context(), web1())
			if err != nil {
				t.Fatalf("SaveHost: %v", err)
			}
			if got.Verification != tc.want {
				t.Fatalf("verification = %+v, want %+v", got.Verification, tc.want)
			}
			if len(got.View.Hosts) == 0 || got.View.Hosts[0].Alias != "web1" {
				t.Fatalf("view hosts = %+v, want web1 published", got.View.Hosts)
			}
		})
	}
}
