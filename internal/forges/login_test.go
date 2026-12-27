package forges

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/go/keyenc"
)

// giteaFake is a Gitea fake every token of which signs in as alice, and the
// option that reaches it whatever host a connection names.
func giteaFake(t *testing.T) (*giteatest.Fake, forgeapi.Option) {
	t.Helper()
	f := giteatest.New(t, forgeapi.ProductGitea)
	f.SetUser(&giteatest.User{ID: 1, Login: "alice"})
	return f, toFake(t, f)
}

func TestPATLogin_ValidatesItsBodyAndAnswersTheServerMintedID(t *testing.T) {
	t.Run("a Gitea host with a port", func(t *testing.T) {
		_, opt := giteaFake(t)
		h := newConnectHarness(t, opt)
		id := h.signedIn(t, KindGitea, "git.test:3000", "gitea-secret", "")
		if want := keyenc.Join("gitea", "git.test:3000"); id != want {
			t.Errorf("minted id = %q, want %q", id, want)
		}
		if rec := h.do(t, http.MethodGet, "/api/forges/"+url.PathEscape(id), ""); rec.Code != http.StatusOK {
			t.Errorf("GET the minted id = %d %s, want its row", rec.Code, rec.Body)
		}
	})

	refusals := []struct {
		name, body string
		status     int
		code       string
		message    string
	}{
		{"an unknown kind", `{"kind":"bitbucket","token":"t"}`, http.StatusBadRequest, codeKindInvalid, ""},
		{"a null body", `null`, http.StatusBadRequest, "", "invalid json"},
		{"an array body", `[{"kind":"github","token":"t"}]`, http.StatusBadRequest, "", "invalid json"},
		{"a trailing value", `{"kind":"github","token":"t"}{"kind":"gitlab"}`, http.StatusBadRequest, "", "invalid json"},
		{"a host with a path", `{"kind":"gitea","host":"git.test/x","token":"t"}`, http.StatusBadRequest, "", errHostInvalid.Error()},
		{"a host with userinfo", `{"kind":"gitea","host":"u@git.test","token":"t"}`, http.StatusBadRequest, "", errHostInvalid.Error()},
		{"a host with a backslash", `{"kind":"gitea","host":"git\\.test","token":"t"}`, http.StatusBadRequest, "", errHostInvalid.Error()},
		{"an empty token", `{"kind":"github","token":""}`, http.StatusBadRequest, codeTokenRequired, ""},
		{
			"a proxy with userinfo", `{"kind":"gitea","host":"git.test","token":"t","proxy":"http://alice:s3cret@proxy.test:3128"}`,
			http.StatusBadRequest, "", errProxyInvalid.Error(),
		},
		{
			"a web base on another host", `{"kind":"github","token":"t","web_base_url":"https://evil.test"}`,
			http.StatusBadRequest, codeWebBaseInvalid, "",
		},
		{"a Gitea body with no host", `{"kind":"gitea","token":"t"}`, http.StatusBadRequest, "", errHostInvalid.Error()},
		{"a non-ASCII host", `{"kind":"gitea","host":"g\u0130thub.com","token":"t"}`, http.StatusBadRequest, "", errHostInvalid.Error()},
		{
			"a web base whose host equals the host only under a Unicode fold",
			`{"kind":"gitea","host":"kit.test","token":"t","web_base_url":"https://\u212Ait.test"}`,
			http.StatusBadRequest, codeWebBaseInvalid, "",
		},
		{
			"a 260-byte host", `{"kind":"gitea","host":"` + dnsName253 + `.e:65535","token":"t"}`,
			http.StatusBadRequest, "", errHostInvalid.Error(),
		},
		{
			"a 9 KiB host", `{"kind":"gitea","host":"` + strings.Repeat("a", 9<<10) + `","token":"t"}`,
			http.StatusBadRequest, "", errHostInvalid.Error(),
		},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			f, opt := giteaFake(t)
			h := newConnectHarness(t, opt)
			rec := h.do(t, http.MethodPost, loginPath, tc.body)
			body := decodeBody(t, rec)
			if rec.Code != tc.status || (tc.code != "" && body["code"] != tc.code) ||
				(tc.message != "" && body["error"] != tc.message) {
				t.Errorf("POST %s %s = %d %v, want %d code %q error %q", loginPath, tc.name, rec.Code, body, tc.status, tc.code, tc.message)
			}
			if n := len(f.Requests()); n != 0 {
				t.Errorf("the forge saw %d requests, want none", n)
			}
			h.assertNothingStored(t, "https://git.test")
		})
	}

	t.Run("a token the forge refuses", func(t *testing.T) {
		f := aliceGitHub(t)
		f.Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
		h := newConnectHarness(t, reach(f)...)
		rec := h.login(t, KindGitHub, "", "ghp_revoked", "")
		if body := decodeBody(t, rec); rec.Code != http.StatusUnauthorized || body["kind"] != "unauthorized" || body["error"] == "" {
			t.Errorf("a refused token = %d %v, want 401 with the envelope's sentence and kind unauthorized", rec.Code, body)
		}
	})
	t.Run("a forge outage", func(t *testing.T) {
		f := aliceGitHub(t)
		f.Answer("GET /user", http.StatusServiceUnavailable, nil, `{"message":"down"}`)
		h := newConnectHarness(t, append(reach(f), forgeapi.WithRetries(0))...)
		rec := h.login(t, KindGitHub, "", "ghp", "")
		if body := decodeBody(t, rec); rec.Code != http.StatusBadGateway || body["kind"] != "upstream" {
			t.Errorf("a forge answering 503 = %d %v, want 502 with forgeapi's upstream envelope", rec.Code, body)
		}
	})

	t.Run("the longest host whose id the store keys", func(t *testing.T) {
		_, opt := giteaFake(t)
		h := newConnectHarness(t, opt)
		host := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." +
			strings.Repeat("d", maxIDBytes-len(MakeID(KindGitea, strings.Repeat("x", 192)+":65535"))) + ":65535"
		if n := len(MakeID(KindGitea, host)); n != maxIDBytes {
			t.Fatalf("Setup: the id is %d bytes, want %d", n, maxIDBytes)
		}
		rec := h.login(t, KindGitea, host, "gitea-secret", "")
		var got LoginResult
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("POST %s with a %d-byte host = %d %s, want 200", loginPath, len(host), rec.Code, rec.Body)
		}
		if _, parsed, ok := parseID(got.ForgeID); keyenc.IsHashed(got.ForgeID) || !ok || parsed != host {
			t.Errorf("minted id %q: hashed %v, parsed host %q (%v); want a readable id naming the host",
				got.ForgeID, keyenc.IsHashed(got.ForgeID), parsed, ok)
		}
		if rec := h.do(t, http.MethodDelete, h.signOutPath(t, got.ForgeID), ""); rec.Code != http.StatusOK {
			t.Errorf("DELETE the minted id = %d %s, want 200", rec.Code, rec.Body)
		}
	})
	t.Run("a host whose id the store cannot key", func(t *testing.T) {
		f, opt := giteaFake(t)
		h := newConnectHarness(t, opt)
		rec := h.login(t, KindGitea, dnsName253+":65535", "gitea-secret", "")
		if body := decodeBody(t, rec); rec.Code != http.StatusBadRequest || body["error"] != errHostInvalid.Error() {
			t.Errorf("a 259-byte host = %d %v, want 400 naming the host", rec.Code, body)
		}
		if n := len(f.Requests()); n != 0 {
			t.Errorf("the forge saw %d requests, want none", n)
		}
	})

	t.Run("a device start with a 9 KiB host", func(t *testing.T) {
		h := newConnectHarness(t)
		rec := h.do(t, http.MethodPost, "/api/forges/oauth/gitlab/start",
			`{"host":"`+strings.Repeat("a", 9<<10)+`","client_id":"app"}`)
		if body := decodeBody(t, rec); rec.Code != http.StatusBadRequest || body["error"] != errHostInvalid.Error() {
			t.Errorf("a device start with a 9 KiB host = %d %v, want 400 naming the host", rec.Code, body)
		}
	})
}
