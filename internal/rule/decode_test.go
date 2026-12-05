package rule

import (
	"strings"
	"testing"
)

// An unknown member is a client's own text, so its refusal names the object holding it and the member's one-based
// position there, never the member's name.
func TestDecode_AnUnknownMemberIsNamedByPositionNotByKey(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		field string
		error string
	}{
		{"at the top", `{"name":"x","prompt":"y","review-marker":1,"triggers":[]}`, "", "Field 3 of this object is not part of a rule"},
		{"in a trigger kind", `{"name":"x","prompt":"y","triggers":[{"kind":"every","every":{"review-marker":60}}]}`, "triggers[0].every", "Field 1 of this object is not part of a rule"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := Decode([]byte(tc.body))
			if len(errs) != 1 {
				t.Fatalf("errors %v, want one", errs)
			}
			if errs[0].Field != tc.field || errs[0].Error != tc.error {
				t.Errorf("error = %+v, want field %q error %q", errs[0], tc.field, tc.error)
			}
			for _, e := range errs {
				if strings.Contains(e.Field+e.Error, "review") {
					t.Errorf("error %+v carries the member's name", e)
				}
			}
		})
	}
}
