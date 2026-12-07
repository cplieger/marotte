package sshhosts

import (
	"net/http"
	"testing"
)

// TestHTTPPrivateKeyMustBeString proves a private_key that is present but not a string is refused, never read
// as "absent" and answered with a generated key.
func TestHTTPPrivateKeyMustBeString(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"null":   `{"name":"deploy","private_key":null}`,
		"number": `{"name":"deploy","private_key":5}`,
		"object": `{"name":"deploy","private_key":{"a":"b"}}`,
		"array":  `{"name":"deploy","private_key":["x"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mux, _, dir, fake := newHTTPFixture(t)
			before := treeOf(t, dir)
			got := fieldNames(t, serve(t, mux, http.MethodPost, "/api/ssh/keys", body))
			if got[fieldPrivateKey] != errPrivateKeyNotString {
				t.Errorf("fields = %v, want private_key %q", got, errPrivateKeyNotString)
			}
			if calls := fake.callsOf(binKeygen); len(calls) != 0 {
				t.Errorf("a refused request ran ssh-keygen: %q", calls)
			}
			if after := treeOf(t, dir); !mapsEqual(before, after) {
				t.Errorf("the SSH directory changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}
