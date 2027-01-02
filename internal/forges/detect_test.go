package forges

import (
	"bytes"
	"log/slog"
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/slogx/capture"
)

const (
	detectPath  = "/api/forges/detect"
	detectToken = "tea-made-up-secret"
)

func detectRequest(webBase, more string) string {
	return `{"token":"` + detectToken + `","web_base_url":"` + webBase + `"` + more + `}`
}

func TestDetect_AnswersTheKindAndStoresNothing(t *testing.T) {
	cases := []struct {
		open func(t *testing.T, n *internet)
		host string
		want Kind
	}{
		{func(t *testing.T, n *internet) { n.gitea(t, "forge.test", forgeapi.ProductGitea) }, "forge.test", kindGitea},
		{func(t *testing.T, n *internet) { n.gitea(t, "forge.test", forgeapi.ProductForgejo) }, "forge.test", kindGitea},
		{func(t *testing.T, n *internet) { n.gitlab(t, "forge.test") }, "forge.test", kindGitLab},
		{func(t *testing.T, n *internet) { n.ghes(t, "forge.test") }, "forge.test", kindGitHub},
		// Codeberg is a Forgejo under a kind of its own, so detection there answers the one its own button connects under.
		{func(t *testing.T, n *internet) { n.gitea(t, "codeberg.org", forgeapi.ProductForgejo) }, "codeberg.org", kindCodeberg},
	}
	for _, tc := range cases {
		h := newHarness(t)
		tc.open(t, h.net)
		rec := h.do(t, http.MethodPost, detectPath, detectRequest("https://"+tc.host, ""))
		if got := decodeBody(t, rec); rec.Code != http.StatusOK || got["kind"] != string(tc.want) {
			t.Errorf("detect at %s = %d %v, want 200 with kind %s", tc.host, rec.Code, got, tc.want)
		}
		if !slices.Contains(h.net.tokensAt(tc.host), detectToken) {
			t.Errorf("detect at %s sent %v without the token, which a site that answers nobody else needs", tc.host, h.net.requests())
		}
		h.assertNothingStored(t, "https://"+tc.host)
	}
}

// Without a token the address is asked as anybody, so a site that shows itself is known before a token is made there.
func TestDetect_WithoutATokenAsksAsAnybody(t *testing.T) {
	h := newHarness(t)
	h.net.gitea(t, "forge.test", forgeapi.ProductGitea)
	rec := h.do(t, http.MethodPost, detectPath, `{"web_base_url":"https://forge.test"}`)
	if got := decodeBody(t, rec); rec.Code != http.StatusOK || got["kind"] != string(kindGitea) {
		t.Errorf("detect with no token = %d %v, want 200 with kind gitea", rec.Code, got)
	}
	if got := h.net.tokensAt("forge.test"); len(got) != 0 {
		t.Errorf("the site was sent %q", got)
	}
}

// An address that is no site of a kind marotte knows is 422: its remedy is a corrected address.
func TestDetect_UndetectedIs422(t *testing.T) {
	h := newHarness(t)
	h.net.put("forge.test", handled{http.NotFoundHandler()})
	rec := h.do(t, http.MethodPost, detectPath, detectRequest("https://forge.test", ""))
	if got := decodeBody(t, rec); rec.Code != http.StatusUnprocessableEntity || got["code"] != forgeapi.CodeFamilyUndetected {
		t.Errorf("detect at an address answering 404 everywhere = %d %v, want 422 coded %q", rec.Code, got, forgeapi.CodeFamilyUndetected)
	}
	if len(h.net.requests()) == 0 {
		t.Error("detect sent no request")
	}
}

func TestDetect_ASiteAtHomeNeedsItsSwitches(t *testing.T) {
	h, origin, _ := onLoopback(t, func(h *harness) http.RoundTripper { return h.net })
	for _, tc := range []struct{ switches, code string }{
		{`,"plaintext_http":true`, forgeapi.CodePrivateAddressRefused},
		{`,"private_addresses":true`, forgeapi.CodePlaintextRefused},
	} {
		rec := h.do(t, http.MethodPost, detectPath, detectRequest(origin, tc.switches))
		if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != tc.code {
			t.Errorf("detect with only %s = %d %v, want 400 coded %q", tc.switches, rec.Code, got, tc.code)
		}
	}
	if seen := h.net.requests(); len(seen) != 0 {
		t.Errorf("the refused detections sent %v, want nothing", seen)
	}
	rec := h.do(t, http.MethodPost, detectPath, detectRequest(origin, `,"plaintext_http":true,"private_addresses":true`))
	if got := decodeBody(t, rec); rec.Code != http.StatusOK || got["kind"] != string(kindGitea) {
		t.Errorf("detect with both switches = %d %v, want 200 with kind gitea", rec.Code, got)
	}
}

// The connect after a detection takes the address by its origin, so detection refuses what the connect could not take.
func TestDetect_TheAddressMustBeAnOrigin(t *testing.T) {
	h := newHarness(t)
	for _, webBase := range []string{
		"", "forge.test", "https://forge.test/gitea", "https://alice@forge.test", "https://forge.test?x=1", "https://forge.test#top",
		"https://g\u0130thub.com", "https://g%C4%B0thub.com", "https://" + dnsName253 + ".e:65535",
	} {
		h.serve()
		rec := h.do(t, http.MethodPost, detectPath, detectRequest(webBase, ""))
		if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != codeWebBaseInvalid {
			t.Errorf("detect %q = %d %v, want 400 coded %q", webBase, rec.Code, got, codeWebBaseInvalid)
		}
	}
	h.serve()
	rec := h.do(t, http.MethodPost, detectPath, detectRequest("https://forge.test", `,"proxy":"http://alice:made-up@proxy.test:3128"`))
	if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["error"] != errProxyInvalid.Error() {
		t.Errorf("detect through a proxy with userinfo = %d %v, want 400 %q", rec.Code, got, errProxyInvalid.Error())
	}
	if seen := h.net.requests(); len(seen) != 0 {
		t.Errorf("the refused detections sent %v, want nothing", seen)
	}
}

func rendered(t *testing.T, logs *capture.Recorder) []byte {
	t.Helper()
	var buf bytes.Buffer
	text := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	for _, r := range logs.Records() {
		if err := text.Handle(t.Context(), r); err != nil {
			t.Fatalf("Setup: rendering a captured record: %v", err)
		}
	}
	return buf.Bytes()
}

func TestDetect_TheTokenIsNeverLogged(t *testing.T) {
	logs := capture.Default(t)
	h := newHarness(t)
	h.net.gitea(t, "found.test", forgeapi.ProductGitea)
	h.net.put("empty.test", handled{http.NotFoundHandler()})
	for _, host := range []string{"found.test", "empty.test", "nobody.test"} {
		h.do(t, http.MethodPost, detectPath, detectRequest("https://"+host, ""))
	}
	if !logs.Contains("forgeapi.request.ended") {
		t.Fatalf("captured messages %q hold no per-request line, so the check below reads nothing", logs.Messages())
	}
	if out := rendered(t, logs); bytes.Contains(out, []byte(detectToken)) {
		t.Errorf("the detection logs carry the token:\n%s", out)
	}
}
