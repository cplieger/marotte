package settings

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/apicaller"
)

// callerCtx is the context an owner's Replace gets for a request with no page headers (a program) or with them.
func callerCtx(t *testing.T, program bool) context.Context {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/file", nil)
	if !program {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	return apicaller.Context(r)
}

func TestReplace_AProgramCannotChangeAnOwnerKey(t *testing.T) {
	const stored = `{"security_profile":"standard","theme":"dark","workspace_trust":"untrusted"}`
	for _, tc := range []struct {
		name, stored, content, want string
	}{
		{
			name: "trust back to trusted", stored: stored, want: KeyWorkspaceTrust,
			content: `{"security_profile":"standard","theme":"dark","workspace_trust":"trusted"}`,
		},
		{
			name: "trust removed", stored: stored, want: KeyWorkspaceTrust,
			content: `{"security_profile":"standard","theme":"dark"}`,
		},
		{
			name: "profile removed", stored: stored, want: KeySecurityProfile,
			content: `{"theme":"dark","workspace_trust":"untrusted"}`,
		},
		{
			name: "over an unreadable file", stored: `{not json`, want: "cannot be read",
			content: `{"theme":"dark"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dirs, path := replaceFixture(t, tc.stored)
			_, _, err := Replace(callerCtx(t, true), dirs, []byte(tc.content), nil, nil)
			if _, ok := errors.AsType[apicaller.RefusalError](err); !ok || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Replace from a program = %v, want an apicaller.RefusalError naming %q", err, tc.want)
			}
			if got := fileBytes(t, path); string(got) != tc.stored {
				t.Errorf("config.json = %s after the refusal, want it unchanged", got)
			}
		})
	}
	t.Run("a program's other key lands", func(t *testing.T) {
		dirs, _ := replaceFixture(t, stored)
		content := `{"security_profile":"standard","theme":"lite","workspace_trust":"untrusted"}`
		if _, _, err := Replace(callerCtx(t, true), dirs, []byte(content), nil, nil); err != nil {
			t.Fatalf("Replace = %v, want the theme written", err)
		}
	})
	t.Run("the page changes trust", func(t *testing.T) {
		dirs, _ := replaceFixture(t, stored)
		content := `{"security_profile":"standard","theme":"dark","workspace_trust":"trusted"}`
		if _, _, err := Replace(callerCtx(t, false), dirs, []byte(content), nil, nil); err != nil {
			t.Fatalf("Replace = %v, want the page's save written", err)
		}
		if doc := readConfig(t, dirs.Config); string(doc[KeyWorkspaceTrust]) != `"trusted"` {
			t.Errorf("workspace_trust = %s, want trusted", doc[KeyWorkspaceTrust])
		}
	})
}
