package forges

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/go/slogx/capture"
)

const bothOptIns = `,"plaintext_http":true,"private_addresses":true`

// dnsName253 is a DNS name of the 253 octets RFC 1035 allows.
var dnsName253 = strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." +
	strings.Repeat("d", 61)

// giteaAt is a Gitea fake served at the root of a loopback origin, and that
// origin.
func giteaAt(t *testing.T) (*giteatest.Fake, string) {
	t.Helper()
	f := giteatest.New(t, forgeapi.ProductGitea)
	return f, rootedAt(t, f)
}

// answeredBy404 is a loopback origin answering 404 to everything, counting
// what it was sent.
func answeredBy404(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

func detectRequest(webBase, optIns string) string {
	return `{"web_base_url":"` + webBase + `"` + optIns + `}`
}

// Detection is anonymous: it reads the instance's family with no credential
// and stores nothing.
func TestDetect_AnswersTheFamilyAnonymouslyAndStoresNothing(t *testing.T) {
	f, web := giteaAt(t)
	h := newConnectHarness(t)

	rec := h.do(t, http.MethodPost, detectPath, detectRequest(web, bothOptIns))
	if got := decodeBody(t, rec); rec.Code != http.StatusOK || got["kind"] != string(KindGitea) {
		t.Errorf("detect %s = %d %v, want 200 with kind gitea", web, rec.Code, got)
	}
	reqs := f.Requests()
	if len(reqs) == 0 {
		t.Fatalf("detect %s sent no request", web)
	}
	for _, r := range reqs {
		if r.Authorized {
			t.Errorf("detect sent %s with a credential, want none", r.Route)
		}
	}
	h.assertNothingStored(t, web)
}

// An address every family's read refuses is the one case detection itself
// fails on, and its remedy is a corrected address.
func TestDetect_UndetectedIs422(t *testing.T) {
	web, sent := answeredBy404(t)
	h := newConnectHarness(t)

	rec := h.do(t, http.MethodPost, detectPath, detectRequest(web, bothOptIns))
	if got := decodeBody(t, rec); rec.Code != http.StatusUnprocessableEntity || got["code"] != forgeapi.CodeFamilyUndetected {
		t.Errorf("detect %s answering 404 everywhere = %d %v, want 422 coded %q",
			web, rec.Code, got, forgeapi.CodeFamilyUndetected)
	}
	if sent.Load() == 0 {
		t.Errorf("detect %s sent no request, want every family's read asked", web)
	}
	h.assertNothingStored(t, web)
}

// A loopback instance over plain HTTP needs both opt-ins, and the library's own
// refusal names the one that is missing before anything is sent.
func TestDetect_LoopbackNeedsBothOptIns(t *testing.T) {
	f, web := giteaAt(t)
	h := newConnectHarness(t)

	refusals := []struct{ optIns, code string }{
		{`,"plaintext_http":true`, forgeapi.CodePrivateAddressRefused},
		{`,"private_addresses":true`, forgeapi.CodePlaintextRefused},
	}
	for _, tc := range refusals {
		rec := h.do(t, http.MethodPost, detectPath, detectRequest(web, tc.optIns))
		if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != tc.code {
			t.Errorf("detect %s with only %s = %d %v, want 400 coded %q", web, tc.optIns, rec.Code, got, tc.code)
		}
	}
	if seen := f.Requests(); len(seen) != 0 {
		t.Errorf("the refused detections sent %+v, want no request", seen)
	}

	rec := h.do(t, http.MethodPost, detectPath, detectRequest(web, bothOptIns))
	if got := decodeBody(t, rec); rec.Code != http.StatusOK || got["kind"] != string(KindGitea) {
		t.Errorf("detect %s with both opt-ins = %d %v, want 200 with kind gitea", web, rec.Code, got)
	}
}

// The connect that follows a detection addresses the instance by its origin,
// so a detection is refused for any address the connect could not take.
func TestDetect_WebBaseMustBeAnOrigin(t *testing.T) {
	f, _ := giteaAt(t)
	h := newConnectHarness(t, toFake(t, f))

	for _, webBase := range []string{
		"",
		"forge.test",
		"https://forge.test/gitea",
		"https://alice@forge.test",
		"https://forge.test?x=1",
		"https://forge.test#top",
	} {
		rec := h.do(t, http.MethodPost, detectPath, detectRequest(webBase, ""))
		if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != codeWebBaseInvalid {
			t.Errorf("detect %q = %d %v, want 400 coded %q", webBase, rec.Code, got, codeWebBaseInvalid)
		}
	}
	if seen := f.Requests(); len(seen) != 0 {
		t.Errorf("the refused detections sent %+v, want no request", seen)
	}
}

// Detection takes the host rule connect takes, so it never names a kind for a
// host connect would then refuse. Each case has its own harness: the six above
// empty the outbound bucket.
func TestDetect_WebBaseHostFollowsTheHostRule(t *testing.T) {
	for _, webBase := range []string{
		"https://g\u0130thub.com",
		"https://g%C4%B0thub.com",
		"https://" + dnsName253 + ".e:65535",
	} {
		f, _ := giteaAt(t)
		h := newConnectHarness(t, toFake(t, f))
		rec := h.do(t, http.MethodPost, detectPath, detectRequest(webBase, ""))
		if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != codeWebBaseInvalid {
			t.Errorf("detect %q = %d %v, want 400 coded %q", webBase, rec.Code, got, codeWebBaseInvalid)
		}
		if seen := f.Requests(); len(seen) != 0 {
			t.Errorf("detect %q sent %+v, want no request", webBase, seen)
		}
	}
}

func TestDetect_ProxyWithUserinfoIsRefused(t *testing.T) {
	f, _ := giteaAt(t)
	h := newConnectHarness(t, toFake(t, f))

	rec := h.do(t, http.MethodPost, detectPath, detectRequest("https://forge.test", `,"proxy":"http://alice:s3cret@proxy.test:3128"`))
	if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["error"] != errProxyInvalid.Error() {
		t.Errorf("detect through a proxy with userinfo = %d %v, want 400 %q", rec.Code, got, errProxyInvalid.Error())
	}
	if seen := f.Requests(); len(seen) != 0 {
		t.Errorf("the refused detection sent %+v, want no request", seen)
	}
}

// Detection takes no credential, so a body naming a token is refused before
// anything is sent and the token reaches no log line.
func TestDetect_ATokenInTheBodyIsRefusedUnsentAndUnlogged(t *testing.T) {
	const pasted = "tea-detect-secret"
	logs := capture.Default(t)
	f, web := giteaAt(t)
	h := newConnectHarness(t)

	body := `{"token":"` + pasted + `","web_base_url":"` + web + `"` + bothOptIns + `}`
	if rec := h.do(t, http.MethodPost, detectPath, body); rec.Code != http.StatusBadRequest {
		t.Errorf("detect with a token in the body = %d %s, want 400", rec.Code, rec.Body)
	}
	if seen := f.Requests(); len(seen) != 0 {
		t.Errorf("the refused detection sent %+v, want no request", seen)
	}
	if out := rendered(t, logs); bytes.Contains(out, []byte(pasted)) {
		t.Errorf("the logs carry the token:\n%s", out)
	}
}

func TestDetectedKind_NamesEachFamilysKind(t *testing.T) {
	for family, want := range map[forgeapi.Family]Kind{
		forgeapi.FamilyGitHub: KindGitHub, forgeapi.FamilyGitLab: KindGitLab, forgeapi.FamilyGitea: KindGitea,
		forgeapi.FamilyUnknown: "",
	} {
		caps := forgeapi.ConnectionCaps{Family: family}
		if got := detectedKind(&caps); got != want || (want != "" && got.family() != family) {
			t.Errorf("detectedKind(%v) = %q, want %q", family, got, want)
		}
	}
}

// Codeberg is a Gitea instance under a kind of its own, so detection there
// answers the kind its own button connects under: one id for one instance.
func TestDetectedKind_CodebergKeepsItsOwnKind(t *testing.T) {
	caps := forgeapi.ConnectionCaps{Family: forgeapi.FamilyGitea, Instance: forgeapi.Codeberg}
	if got := detectedKind(&caps); got != KindCodeberg {
		t.Errorf("detectedKind(gitea on Codeberg) = %q, want %q", got, KindCodeberg)
	}
	if !strings.EqualFold(KindCodeberg.defaultHost(), "codeberg.org") {
		t.Errorf("Codeberg's host = %q, want codeberg.org", KindCodeberg.defaultHost())
	}
}
