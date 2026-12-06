package kascap

import (
	"strings"
	"testing"
)

// TestRefreshRefusalWordingMatchesTheBundle pins the KAS sentences translate's refreshRefusedRe reads to tell a
// refused saved sign-in from a refresh a retry can clear: RefreshUnavailableError's "could not be refreshed (…)",
// describeAnswer's two "token endpoint answered <status>" forms, and the suffix describeConnectFailure appends.
func TestRefreshRefusalWordingMatchesTheBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		for _, tc := range []struct {
			literal string
			want    int
		}{
			{literal: "could not be refreshed (${", want: 1},
			{literal: "`token endpoint answered ${String(", want: 2},
			{literal: "The sign-in is kept; retry the server when the token endpoint answers again.", want: 1},
		} {
			if got := strings.Count(b.src, tc.literal); got != tc.want {
				t.Errorf("found %d of %q, want %d: KAS reworded its refresh refusal, so re-check translate.refreshRefusedRe against it",
					got, tc.literal, tc.want)
			}
		}
	})
}
