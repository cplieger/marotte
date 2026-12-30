package composition

import (
	"strings"
	"testing"
)

// A rejected entry can be a credential pasted into the wrong setting, so the warning names its
// position in the list and never its text.
func TestRejectedListEntriesAreReportedByPositionNotValue(t *testing.T) {
	cases := []struct {
		name, raw, secret, want string
		parse                   func(string)
	}{
		{
			name:   "ALLOWED_HOSTS",
			raw:    "localhost, http://user:s3cr3t-host@example.com, marotte.example.com, ghp_hostTOKEN/x",
			secret: "s3cr3t-host", want: `"positions":"2, 4"`,
			parse: func(raw string) { parseAllowedHosts(raw) },
		},
		{
			name:   "TRUSTED_PROXIES",
			raw:    "10.0.0.5,,sk-proxyTOKEN, 192.0.2.10",
			secret: "sk-proxyTOKEN", want: `"positions":"3"`,
			parse: func(raw string) { trustedProxies(t.Context(), strings.Split(raw, ",")) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureDefaultLogger(t)
			tc.parse(tc.raw)
			out := logs.String()
			if strings.Contains(out, tc.secret) || strings.Contains(out, "TOKEN") {
				t.Errorf("logs = %q, must not echo a rejected entry's text", out)
			}
			if !strings.Contains(out, tc.name) || !strings.Contains(out, tc.want) {
				t.Errorf("logs = %q, want a warning naming %s and %s", out, tc.name, tc.want)
			}
		})
	}
}
