package forges

import (
	"net/http"
	"strings"
	"testing"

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
		forge func(t *testing.T) reacher
		ev    func() *launchrule.EventSpec
		want  string
	}{
		"an unconfigured connection": {
			forge: func(t *testing.T) reacher { t.Helper(); return testGitHub(t) },
			ev: func() *launchrule.EventSpec {
				ev := spec(launchrule.KindRunConcluded)
				ev.Connection = MakeID(KindGitHub, marker+".test")
				return ev
			},
			want: "Connect this rule's forge in Settings → Integrations first",
		},
		"an unreadable repository": {
			forge: func(t *testing.T) reacher { t.Helper(); return testGitHub(t) },
			ev:    func() *launchrule.EventSpec { return spec(launchrule.KindRunConcluded) },
			want:  "The connection can't read this repository",
		},
		"issues turned off": {
			forge: func(t *testing.T) reacher { t.Helper(); return ruleGitHub(t, "team", marker, false) },
			ev:    func() *launchrule.EventSpec { return spec(launchrule.KindIssueOpened) },
			want:  "This repository has issues turned off",
		},
		"the forge's own refusal": {
			forge: func(t *testing.T) reacher {
				t.Helper()
				f := ruleGitHub(t, "team", marker, true)
				f.Answer("GET /repos/team/"+marker+"/actions/runs", http.StatusForbidden, nil,
					`{"message":"no access to team/`+marker+`"}`)
				return f
			},
			ev:   func() *launchrule.EventSpec { return spec(launchrule.KindRunConcluded) },
			want: "The forge refused this rule's read (status 403)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			fe := refusal(t, recordManager(t, tc.forge(t)).CheckEventRule(t.Context(), tc.ev()))
			if strings.Contains(fe.Text, marker) {
				t.Errorf("refusal %q quotes the rule's value", fe.Text)
			}
			if fe.Text != tc.want {
				t.Errorf("refusal = %q, want %q", fe.Text, tc.want)
			}
		})
	}
}
