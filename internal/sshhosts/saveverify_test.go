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

// TestListReportsMapping is GET /api/ssh evaluating every managed alias over the current tree, so a mapping Save
// could not confirm, or a later file that overrides it, still shows after a reload.
func TestListReportsMapping(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, file, data string
		mode             os.FileMode
		mapping          MappingState
		detail           string
	}{
		{"verified", "", "", 0, MappingVerified, ""},
		{
			"overridden", "00-new.conf", "Host web1\n  User other\n", 0o600, MappingOverridden,
			"user: ssh uses user other from config.d/00-new.conf",
		},
		{
			"unverified", "zz.conf", "Host other\n  User x\n", 0o666, MappingUnverified,
			"marotte cannot read config.d/zz.conf",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir := newTestService(t, Config{})
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\nHost hand\n  HostName h\n", 0o600)
			if _, err := s.SaveHost(t.Context(), web1()); err != nil {
				t.Fatalf("SaveHost: %v", err)
			}
			if tc.file != "" {
				writeFile(t, filepath.Join(dir, "config.d", tc.file), tc.data, tc.mode)
			}
			v, err := s.list(t.Context())
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if len(v.Hosts) != 2 {
				t.Fatalf("hosts = %+v, want web1 and hand", v.Hosts)
			}
			got := v.Hosts[0]
			if got.Alias != "web1" || got.Mapping != tc.mapping || got.MappingDetail != tc.detail {
				t.Fatalf("web1 mapping = %q %q, want %q %q", got.Mapping, got.MappingDetail, tc.mapping, tc.detail)
			}
			if hand := v.Hosts[1]; hand.Mapping != "" || hand.MappingDetail != "" {
				t.Fatalf("hand-written mapping = %q %q, want none", hand.Mapping, hand.MappingDetail)
			}
		})
	}
}
