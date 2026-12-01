package forges

import (
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/launchrule"
)

// A save-time refusal names the rule's connection or repository by its role, never the host or selector the rule
// was written with, and never relays the forge's own sentence, which can quote either.
func TestCheckEventRule_ARefusalQuotesNeitherTheConnectionNorTheRepository(t *testing.T) {
	const marker = "review-marker"
	spec := func(kind launchrule.Kind) *launchrule.EventSpec {
		return &launchrule.EventSpec{Connection: MakeID(KindGitHub, "github.com"), Repo: "team/" + marker, Kind: kind}
	}
	for name, tc := range map[string]struct {
		core *ruleCheckCore
		ev   func() *launchrule.EventSpec
		want string
	}{
		"an unconfigured connection": {
			core: &ruleCheckCore{},
			ev: func() *launchrule.EventSpec {
				ev := spec(launchrule.KindRunConcluded)
				ev.Connection = MakeID(KindGitHub, marker+".test")
				return ev
			},
			want: "Connect this rule's forge in Settings → Integrations first",
		},
		"an unreadable repository": {
			core: &ruleCheckCore{affErr: &forgeapi.Error{Op: "RepoAffordances", Kind: forgeapi.KindNotFound, Status: 404}},
			ev:   func() *launchrule.EventSpec { return spec(launchrule.KindRunConcluded) },
			want: "The connection can't read this repository",
		},
		"issues turned off": {
			core: &ruleCheckCore{aff: forgeapi.RepoAffordances{HasIssues: forgeapi.SupportNo}},
			ev:   func() *launchrule.EventSpec { return spec(launchrule.KindIssueOpened) },
			want: "This repository has issues turned off",
		},
		"the forge's own refusal": {
			core: &ruleCheckCore{
				aff: forgeapi.RepoAffordances{HasIssues: forgeapi.SupportYes},
				listErr: &forgeapi.Error{
					Op: "ListRuns", Kind: forgeapi.KindForbidden, Status: 403, Message: "no access to team/" + marker,
				},
			},
			ev:   func() *launchrule.EventSpec { return spec(launchrule.KindRunConcluded) },
			want: "The forge refused this rule's read (status 403)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			fe := refusal(t, recordManager(t, tc.core).CheckEventRule(t.Context(), tc.ev()))
			if strings.Contains(fe.Text, marker) {
				t.Errorf("refusal %q quotes the rule's value", fe.Text)
			}
			if fe.Text != tc.want {
				t.Errorf("refusal = %q, want %q", fe.Text, tc.want)
			}
		})
	}
}
