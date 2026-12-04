package jsonfault

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestReason_QuotesNoValue(t *testing.T) {
	var v struct {
		N  int       `json:"n"`
		At time.Time `json:"at"`
	}
	for _, tc := range []struct{ doc, want string }{
		{`{"n":s3cr3t}`, "not valid JSON (at byte 6)"},
		{`{"n":"s3cr3t"}`, `"n" has the wrong type`},
		{`{"n":99999999999999999999999}`, `"n" has the wrong type`},
		{`{"at":"s3cr3t"}`, "a value is not in the form its field takes"},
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
