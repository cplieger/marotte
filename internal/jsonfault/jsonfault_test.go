package jsonfault

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestReason_QuotesNoValue(t *testing.T) {
	var v struct {
		N     int                           `json:"n"`
		At    time.Time                     `json:"at"`
		Tools map[string]struct{ V string } `json:"tools"`
		Rows  []map[string]int              `json:"rows"`
	}
	for _, tc := range []struct{ doc, want string }{
		{`{"n":s3cr3t}`, "not valid JSON (at byte 6)"},
		{`{"n":"s3cr3t"}`, "a value has the wrong type (at byte 13)"},
		{`{"n":99999999999999999999999}`, "a value has the wrong type (at byte 28)"},
		{`{"at":"s3cr3t"}`, "a value is not in the form its field takes"},
		{`{"tools":{"ghp_s3cr3t":"x"}}`, "a value has the wrong type (at byte 26)"},
		{`{"rows":[{"ghp_s3cr3t":"x"}]}`, "a value has the wrong type (at byte 26)"},
	} {
		err := json.Unmarshal([]byte(tc.doc), &v)
		if err == nil {
			t.Fatalf("Unmarshal(%s) = nil", tc.doc)
		}
		got := Reason(err)
		if got != tc.want || strings.Contains(got, "s3cr3t") || strings.Contains(got, "999") {
			t.Errorf("Reason(%s) = %q, want %q", tc.doc, got, tc.want)
		}
	}
}
