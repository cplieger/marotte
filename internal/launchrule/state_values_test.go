package launchrule

import (
	"strings"
	"testing"
)

func TestParseState_ARefusalQuotesNoStoredValue(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		{`{"status":{"anchor":"` + ruleMarker + `"}}`, "not in the form its field takes"},
		{`{"cursor":` + ruleMarker + `}`, "at byte"},
		{`{"queue":[{"key":"a"},{"nokey":"` + ruleMarker + `"}]}`, "queue entry 2"},
	} {
		_, err := parseState([]byte(tc.doc))
		if err == nil || strings.Contains(err.Error(), ruleMarker) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseState(%s) error = %v, want %q and no stored value", tc.doc, err, tc.want)
		}
	}
}
