package git

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// A clone's log lines name the address and never a password in it, a malformed address included, which git repeats as
// it was typed.
func TestHandleClone_LogsNoPasswordOfTheAddress(t *testing.T) {
	skipNoGit(t)
	const marker = "made-up-9417"
	for _, tc := range []struct{ name, address, want string }{
		{"a slash in the password", "https://bob:" + marker + "/w@127.0.0.1:1/x.git", "[url withheld]"},
		{"a hash in the password", "https://bob:1#" + marker + "@127.0.0.1:1/x.git", "[url withheld]"},
		{"a question mark in the password", "https://bob:1?" + marker + "@127.0.0.1:1/x.git", "[url withheld]"},
		{"a plain password", "https://bob:" + marker + "@127.0.0.1:1/x.git", "https://127.0.0.1:1/x.git"},
		{"a token alone", "https://" + marker + "@127.0.0.1:1/x.git", "https://127.0.0.1:1/x.git"},
		{"a token in the query", "https://127.0.0.1:1/x.git?private_token=" + marker, "https://127.0.0.1:1/x.git"},
		{"an at sign in the path", "https://127.0.0.1/@scope/x.git", "https://127.0.0.1/@scope/x.git"},
		{"a scheme clone refuses", "ftp://bob:" + marker + "/w@127.0.0.1:1/x.git", "[url withheld]"},
		{"git's short form", "git@127.0.0.1:owner/x.git", "git@127.0.0.1:owner/x.git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GIT_SSH_COMMAND", "false")
			h := newTestHandler(t, t.TempDir())
			logs := captureLogs(t)
			req := httptest.NewRequest(http.MethodPost, "/api/git/clone", strings.NewReader(`{"url":`+strconv.Quote(tc.address)+`}`))
			h.handleClone(httptest.NewRecorder(), req)

			out := logs.String()
			last := `msg="git clone: failed"`
			if strings.HasPrefix(tc.address, "ftp:") {
				last = `msg="git clone: invalid scheme rejected"`
			}
			_, failure, ok := strings.Cut(out, last)
			if !ok {
				t.Fatalf("no line %s:\n%s", last, out)
			}
			if !strings.Contains(failure, tc.want) {
				t.Errorf("the failure does not name the address as %q:\n%s", tc.want, failure)
			}
			if strings.Contains(out, marker) {
				t.Errorf("the password reached the log:\n%s", out)
			}
		})
	}
}

// git may repeat an address other than it was typed: without the user, with a slash behind it, with its query.
func TestCloneLogOutput_ShowsNoSecretOfAnAddress(t *testing.T) {
	for _, tc := range []struct{ name, out, want string }{
		{"a query kept, the user gone", "fatal: unable to access 'https://nas.example/x.git?made-up-9417/': refused", "fatal: unable to access 'https://nas.example/x.git': refused"},
		{"a slash in the password", "fatal: unable to access 'https://bob:12/made-up-9417@nas.example/x.git/': refused", "fatal: unable to access '[url withheld]': refused"},
		{"a quote in the password", "fatal: unable to access 'https://bob:1'made-up-9417/w@nas.example/x.git/': refused", "fatal: unable to access '[url withheld]': refused"},
		{"no address", "fatal: destination path 'x' already exists", "fatal: destination path 'x' already exists"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cloneLogOutput(tc.out); got != tc.want {
				t.Errorf("cloneLogOutput(%q)\n got %q\nwant %q", tc.out, got, tc.want)
			}
		})
	}
}
