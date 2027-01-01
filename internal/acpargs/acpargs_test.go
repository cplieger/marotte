package acpargs

import (
	"strings"
	"testing"
)

// A person whose flag is refused reads where the thing is set instead.
func TestRefused_NamesTheRealSurface(t *testing.T) {
	cases := []struct {
		flag        string
		wantSubstrs []string
	}{
		{flagAgentEngine, []string{"v3-only", "exits before initialize"}},
		{flagLogin, []string{"exits", "sign in on the page"}},
		{flagHelp, []string{"exits"}},
		{flagHelpShort, []string{"exits"}},
		{flagAuthMethod, []string{"marotte owns the sign-in", "declaration"}},
		{flagAuthMethodAlias, []string{"marotte owns the sign-in", "declaration"}},
		{flagTrustAll, []string{"exits before initialize", "permissions.yaml"}},
		{flagTrustAllShort, []string{"exits before initialize", "permissions.yaml"}},
		{flagTrustTools, []string{"exits before initialize", "permissions.yaml"}},
		{flagAgent, []string{"exits before initialize", "mode"}},
		// The fatal pair must say why and where the real control lives.
		{flagModel, []string{"exits before initialize", "composer"}},
		{flagEffort, []string{"exits before initialize", "composer"}},
		{flagWorkspaceTrust, []string{"marotte owns workspace trust", "Settings → General → Agent engine → Workspace trust"}},
	}
	for _, tc := range cases {
		t.Run(tc.flag, func(t *testing.T) {
			for _, flags := range []string{tc.flag, "-v  " + tc.flag + " x", tc.flag + "=x -v"} {
				err := Refused(flags)
				if err == nil {
					t.Fatalf("Refused(%q) = nil, want the reason", flags)
				}
				for _, want := range append(tc.wantSubstrs, tc.flag+" cannot be set here") {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("Refused(%q) = %q, want %q in it", flags, err, want)
					}
				}
			}
		})
	}
	// A flag upstream adds later must pass.
	for _, flags := range []string{"", "  ", "-v", "-v --future x", "--agentic", "--models=x"} {
		if err := Refused(flags); err != nil {
			t.Errorf("Refused(%q) = %v, want nil", flags, err)
		}
	}
}
