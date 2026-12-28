package kascap

import (
	"strings"
	"testing"
)

// TestRefreshRefusalWordingMatchesTheBundle pins what translate's refreshFailedRe reads: RefreshUnavailableError's
// "could not be refreshed (…)" over describeAnswer's "token endpoint answered <status>", the suffix
// describeConnectFailure appends, and that KAS words only an outage so. A refused refresh_token grant (refreshOutcome's
// "refused": 400, 401 or 403 with no OAuth error, or an error that a retry repeats) becomes invalid_grant instead, for
// which KAS asks for a new sign-in itself.
func TestRefreshRefusalWordingMatchesTheBundle(t *testing.T) {
	outcome := scanRe(`function ` + jsIdent + `\(` + jsIdent + `\)\{let\{status:(` + jsIdent + `),oauthError:(` + jsIdent + `)\}=` + jsIdent +
		`;return ` + jsIdent + `\.has\((` + jsIdent + `)\)\?"unavailable":(` + jsIdent + `)===void 0\?(` + jsIdent + `)\.has\((` + jsIdent + `)\)\?"refused":"unavailable":` +
		jsIdent + `\.has\((` + jsIdent + `)\)\?"unavailable":[^{}]*\?"refused":"sdk"\}` + jsIdent + `\(` + jsIdent + `,"refreshOutcome"\)`)
	forEachBundle(t, func(t *testing.T, b bundle) {
		for _, tc := range []struct {
			literal string
			want    int
		}{
			{literal: "could not be refreshed (${", want: 1},
			{literal: "`token endpoint answered ${", want: 2},
			{literal: "The sign-in is kept; retry the server when the token endpoint answers again.", want: 1},
			{literal: `,"asInvalidGrant")`, want: 1},
		} {
			if got := strings.Count(b.src, tc.literal); got != tc.want {
				t.Errorf("found %d of %q, want %d: KAS reworded its failed refresh, so re-check translate.refreshFailedRe against it",
					got, tc.literal, tc.want)
			}
		}
		m := submatches(b.src, findAround(outcome, `,"refreshOutcome")`, b.src))
		if m == nil || m[3] != m[1] || m[6] != m[1] || m[4] != m[2] || m[7] != m[2] {
			t.Fatal("refreshOutcome was reshaped: re-read which answers refuse a saved sign-in, and what KAS then reports")
		}
		if !strings.Contains(b.src, m[5]+`=new Set([400,401,403])`) {
			t.Errorf("KAS's refused statuses %s are no longer 400, 401 and 403; re-read what a refused sign-in reports", m[5])
		}
	})
}
