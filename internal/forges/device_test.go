package forges

// Signing in by code, as the page does it over the routes: the site's page for it stands in the test's own process, so
// that its waits run on a synctest clock.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

const (
	githubGrantStart  = "/api/forges/oauth/github/start"
	githubGrantPoll   = "/api/forges/oauth/github/poll"
	githubGrantCancel = "/api/forges/oauth/github/cancel"
	githubCodePath    = "/login/device/code"
)

// started posts a start that must answer a code, and answers its grant id and body.
func (h *harness) started(t *testing.T, path, body string) (string, map[string]any) {
	t.Helper()
	h.serve()
	rec := h.do(t, http.MethodPost, path, body)
	got := decodeBody(t, rec)
	id, _ := got["grant_id"].(string)
	if rec.Code != http.StatusOK || id == "" {
		t.Fatalf("POST %s = %d %v, want a code", path, rec.Code, got)
	}
	return id, got
}

func (h *harness) polled(t *testing.T, ctx context.Context, path, id string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"grant_id":%q}`, id))))
	return rec
}

// poll is the body of one question of the page, which is always a 200.
func (h *harness) poll(t *testing.T, path, id string) map[string]any {
	t.Helper()
	rec := h.polled(t, t.Context(), path, id)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s = %d %s, want 200", path, rec.Code, rec.Body)
	}
	return decodeBody(t, rec)
}

// inBubble runs f on a synctest clock with github.com and its page for sign-ins, whose answers are polls. The stand-ins
// begin outside it, since a listener would hold its clock.
func inBubble(t *testing.T, polls []string, f func(t *testing.T, h *harness, o *oauth)) {
	t.Helper()
	home := isolateGit(t)
	n := &internet{}
	n.github(t)
	o := n.githubOAuth(polls...)
	synctest.Test(t, func(t *testing.T) { f(t, harnessIn(t, home, n), o) })
}

func TestDeviceStart_AnswersACodeAndKeepsItsSecret(t *testing.T) {
	inBubble(t, []string{pendingPoll}, func(t *testing.T, h *harness, o *oauth) {
		id, body := h.started(t, githubGrantStart, `{}`)
		if body["user_code"] != "ABCD-1234" || body["verification_uri"] != "https://github.com/login/device" ||
			body["interval"] != float64(5) || body["expires_in"] != float64(900) {
			t.Errorf("start body = %v, want the site's code, page, interval 5 and expires_in 900", body)
		}
		if strings.Contains(fmt.Sprint(body), madeUpDeviceCode) || !regexp.MustCompile(`^[A-Za-z0-9_-]{16,}$`).MatchString(id) {
			t.Errorf("start body = %v, want an id of marotte's own and not the site's secret", body)
		}
		if other, _ := h.started(t, githubGrantStart, `{}`); other == id {
			t.Error("two sign-ins have one id")
		}
		form := o.requests(githubCodePath)[0]
		if form.Get("client_id") != "Ov23li9ja8ak5hoZACXH" || form.Get("scope") != "repo read:org workflow" {
			t.Errorf("the site was asked for client %q with %q, want marotte's application and repo read:org workflow", form.Get("client_id"), form.Get("scope"))
		}
	})
}

// The person approves after a while: the account is there with everything a token sign-in has, and its token is renewed
// from then on.
func TestDeviceSignIn_CompletesOnceApproved(t *testing.T) {
	inBubble(t, []string{pendingPoll, approvedPoll}, func(t *testing.T, h *harness, o *oauth) {
		id, _ := h.started(t, githubGrantStart, `{}`)
		if got := h.poll(t, githubGrantPoll, id); got["status"] != statePending {
			t.Errorf("the first question = %v, want pending", got)
		}
		time.Sleep(6 * time.Second)
		if got := h.poll(t, githubGrantPoll, id); got["status"] != statePending {
			t.Errorf("the question before the approval = %v, want pending", got)
		}
		time.Sleep(6 * time.Second)
		if got := h.poll(t, githubGrantPoll, id); got["status"] != stateComplete || got["forge_id"] != ghID {
			t.Fatalf("the question after the approval = %v, want complete naming %s", got, ghID)
		}
		cred := storedCredential(t, h.m, ghID)
		if cred.Kind != forgeapi.CredKindRotatingOAuth || cred.Token.Reveal() != "ghu_made-up-1" || cred.RefreshToken.Reveal() != "ghr_made-up-1" ||
			cred.Account != "alice" || cred.ClientID != githubOAuthClientID {
			t.Errorf("the row holds %v of %s for %s, want alice's renewable sign-in", cred.Kind, cred.Account, cred.ClientID)
		}
		if got := viewFor(t, h.m, ghID); got.Status != forgeConnected || got.Username != "alice" {
			t.Errorf("row = %+v, want alice connected", got)
		}
		if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, []string{"", h.helperValue(t)}) {
			t.Errorf("credential.%s.helper = %q, want marotte's", githubOrigin, got)
		}
		// Another page that shows the same sign-in learns of it too, and nothing is saved twice.
		saves := h.disk.saves.Load()
		if got := h.poll(t, githubGrantPoll, id); got["status"] != stateComplete || got["forge_id"] != ghID || h.disk.saves.Load() != saves {
			t.Errorf("a second question = %v after %d more saves, want complete and none", got, h.disk.saves.Load()-saves)
		}
		if n := len(o.requests(githubTokenPath)); n != 2 {
			t.Errorf("the site was asked %d times, want 2: at its own pace and not at the page's", n)
		}
	})
}

func TestDeviceSignIn_TwoPagesAskingAtOnceSaveOneAccount(t *testing.T) {
	inBubble(t, []string{approvedPoll}, func(t *testing.T, h *harness, _ *oauth) {
		id, _ := h.started(t, githubGrantStart, `{}`)
		time.Sleep(6 * time.Second)
		answers := make([]map[string]any, 2)
		var wg sync.WaitGroup
		for i := range answers {
			wg.Go(func() { answers[i] = h.poll(t, githubGrantPoll, id) })
		}
		wg.Wait()
		for _, got := range answers {
			if got["status"] != stateComplete || got["forge_id"] != ghID {
				t.Errorf("one of two questions at once = %v, want complete", got)
			}
		}
		if n := len(h.changes.all()); n != 1 {
			t.Errorf("%d accounts were announced, want one", n)
		}
	})
}

func TestDeviceSignIn_DenialAndExpiryEndIt(t *testing.T) {
	cases := []struct{ answer, status, code string }{
		{`{"error":"access_denied"}`, grantDenied, forgeapi.CodeGrantDenied},
		{`{"error":"expired_token"}`, grantExpired, forgeapi.CodeGrantExpired},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			inBubble(t, []string{tc.answer}, func(t *testing.T, h *harness, _ *oauth) {
				id, _ := h.started(t, githubGrantStart, `{}`)
				time.Sleep(6 * time.Second)
				if got := h.poll(t, githubGrantPoll, id); got["status"] != tc.status || got["code"] != tc.code {
					t.Errorf("question = %v, want %s with code %s", got, tc.status, tc.code)
				}
				h.assertNothingStored(t, githubOrigin)
			})
		})
	}
	t.Run("nobody ever approves", func(t *testing.T) {
		inBubble(t, []string{pendingPoll}, func(t *testing.T, h *harness, _ *oauth) {
			id, _ := h.started(t, githubGrantStart, `{}`)
			time.Sleep(15*time.Minute + 10*time.Second)
			if got := h.poll(t, githubGrantPoll, id); got["status"] != grantExpired {
				t.Errorf("question just after the code's end = %v, want expired", got)
			}
		})
	})
}

// A failure the code survives stays pending; a word that ends it would end a sign-in that can still be approved.
func TestDeviceSignIn_AnOutageOfTheSiteIsWaitedOut(t *testing.T) {
	inBubble(t, []string{approvedPoll}, func(t *testing.T, h *harness, o *oauth) {
		id, _ := h.started(t, githubGrantStart, `{}`)
		h.net.put("github.com", nil)
		time.Sleep(30 * time.Second)
		if got := h.poll(t, githubGrantPoll, id); got["status"] != statePending {
			t.Errorf("question while the site cannot be reached = %v, want pending", got)
		}
		h.net.put("github.com", handled{o})
		time.Sleep(2 * time.Minute)
		if got := h.poll(t, githubGrantPoll, id); got["status"] != stateComplete {
			t.Errorf("question once it can = %v, want complete", got)
		}
	})
}

func TestDeviceCancel_EndsTheSignIn(t *testing.T) {
	inBubble(t, []string{approvedPoll}, func(t *testing.T, h *harness, o *oauth) {
		id, _ := h.started(t, githubGrantStart, `{}`)
		for range 2 { // a repeated cancel is no error
			if rec := h.polled(t, t.Context(), githubGrantCancel, id); rec.Code != http.StatusNoContent {
				t.Errorf("POST %s = %d %s, want 204", githubGrantCancel, rec.Code, rec.Body)
			}
		}
		time.Sleep(time.Minute)
		if got := h.poll(t, githubGrantPoll, id); got["status"] != statusError || got["code"] != codeGrantNotFound {
			t.Errorf("question after a cancel = %v, want %s", got, codeGrantNotFound)
		}
		if n := len(o.requests(githubTokenPath)); n != 0 {
			t.Errorf("the site was asked %d times after the cancel, want none", n)
		}
		h.assertNothingStored(t, githubOrigin)
	})
}

// The code is spent once the site has answered, so whoever closes the page at that moment has the account all the same.
func TestDeviceSignIn_IsSavedWhenThePageGoes(t *testing.T) {
	inBubble(t, []string{approvedPoll}, func(t *testing.T, h *harness, _ *oauth) {
		id, _ := h.started(t, githubGrantStart, `{}`)
		time.Sleep(6 * time.Second)
		ctx, cancel := context.WithCancel(t.Context())
		leave := func(context.Context) error { cancel(); return nil }
		h.disk.onSave.Store(&leave)

		if rec := h.polled(t, ctx, githubGrantPoll, id); rec.Body.Len() != 0 {
			t.Errorf("a page that went was answered %s", rec.Body)
		}
		if got := viewFor(t, h.m, ghID); got.Status != forgeConnected || got.Username != "alice" {
			t.Errorf("row = %+v, want alice connected", got)
		}
		if got := h.changes.all(); len(got) != 1 || !got[0].AccountChanged {
			t.Errorf("notified %+v, want the account announced", got)
		}
	})
}

// A code lives in memory alone: after a restart the page is told to begin again.
func TestDeviceSignIn_ARestartLosesTheCode(t *testing.T) {
	inBubble(t, []string{approvedPoll}, func(t *testing.T, h *harness, _ *oauth) {
		id, _ := h.started(t, githubGrantStart, `{}`)
		h.restart(t)
		if got := h.poll(t, githubGrantPoll, id); got["code"] != codeGrantNotFound || got["error"] == "" {
			t.Errorf("question after a restart = %v, want %s with a sentence", got, codeGrantNotFound)
		}
	})
}

// A site of one's own is signed in to with the application registered there.
func TestDeviceSignIn_ASelfManagedSiteWithItsOwnApplication(t *testing.T) {
	home := isolateGit(t)
	n := &internet{}
	n.gitlab(t, "gitlab.test")
	o := &oauth{codes: deviceCodes("https://gitlab.test/oauth/device", 300), polls: []string{
		`{"access_token":"made-up-gloas","refresh_token":"made-up-renew","token_type":"Bearer","expires_in":7200,"scope":"api","created_at":946684806}`,
	}}
	n.put("gitlab.test", besides{o: o, rest: n.hosts["gitlab.test"], prefix: "/oauth/"})
	synctest.Test(t, func(t *testing.T) {
		h := harnessIn(t, home, n)
		id, _ := h.started(t, "/api/forges/oauth/gitlab/start", `{"host":"gitlab.test","client_id":"admin-app"}`)
		time.Sleep(6 * time.Second)
		if got := h.poll(t, "/api/forges/oauth/gitlab/poll", id); got["status"] != stateComplete || got["forge_id"] != "gitlab:gitlab.test" {
			t.Fatalf("question after the approval = %v, want complete", got)
		}
		form := o.requests("/oauth/authorize_device")[0]
		if form.Get("client_id") != "admin-app" || form.Get("scope") != "api" {
			t.Errorf("the site was asked for client %q with %q, want admin-app and api", form.Get("client_id"), form.Get("scope"))
		}
		if cred := storedCredential(t, h.m, "gitlab:gitlab.test"); cred.ClientID != "admin-app" || cred.Account != "alice" {
			t.Errorf("the row holds the sign-in of %s for %s", cred.Account, cred.ClientID)
		}

		// What marotte's own sign-in brought ends with it, at the site too.
		if got := signedOut(t, h, "gitlab:gitlab.test"); !got.TokenEnded || got.TokenPage != "https://gitlab.test/-/user_settings/applications" {
			t.Errorf("sign-out = %+v, want the token ended", got)
		}
		if n := len(o.requests("/oauth/revoke")); n == 0 {
			t.Error("the site was not asked to end the token")
		}
	})
}

func TestDeviceStart_Refusals(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	o := h.net.githubOAuth(pendingPoll)
	cases := []struct {
		name, kind, body, code, message string
		status                          int
	}{
		{"another instance naming no application", "github", `{"host":"ghe.example.com"}`, codeClientIDInvalid, "", http.StatusBadRequest},
		{"a GitLab of one's own naming none", "gitlab", `{"host":"gitlab.example.com"}`, codeClientIDInvalid, "", http.StatusBadRequest},
		{"the public instance naming an application", "github", `{"client_id":"Iv1.someone-else"}`, codeClientIDInvalid, "", http.StatusBadRequest},
		{"a proxy with userinfo", "github", `{"proxy":"http://alice:made-up@proxy.test:3128"}`, "", errProxyInvalid.Error(), http.StatusBadRequest},
		{"a 9 KiB host", "gitlab", `{"host":"` + strings.Repeat("a", 9<<10) + `","client_id":"app"}`, "", errHostInvalid.Error(), http.StatusBadRequest},
		{"Gitea, which has no sign-in by code", "gitea", `{}`, "", "", http.StatusNotFound},
		{"Codeberg", "codeberg", `{}`, "", "", http.StatusNotFound},
		{"a kind nobody has", "bogus", `{}`, "", "", http.StatusNotFound},
	}
	for _, tc := range cases {
		h.serve()
		rec := h.do(t, http.MethodPost, "/api/forges/oauth/"+tc.kind+"/start", tc.body)
		if body := decodeBody(t, rec); rec.Code != tc.status || (tc.code != "" && body["code"] != tc.code) || (tc.message != "" && body["error"] != tc.message) {
			t.Errorf("%s = %d %v, want %d code %q error %q", tc.name, rec.Code, body, tc.status, tc.code, tc.message)
		}
	}
	restore := breakStore(t, h.m)
	h.serve()
	if rec := h.do(t, http.MethodPost, githubGrantStart, `{}`); rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != codeConnectionUnusable {
		t.Errorf("a start while no account can be saved = %d %s, want 503 %s", rec.Code, rec.Body, codeConnectionUnusable)
	}
	if n := len(o.requests(githubCodePath)); n != 0 {
		t.Errorf("the refused starts asked the site for %d codes, want none", n)
	}
	restore()
	h.started(t, githubGrantStart, `{}`)
}

// A start past what the library holds at once is a 429, which the dialog reads as try again later, and asks the site
// for nothing.
func TestDeviceStart_PastTheCeilingIs429(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	o := h.net.githubOAuth(pendingPoll)
	for range 200 {
		h.serve()
		asked := len(o.requests(githubCodePath))
		rec := h.do(t, http.MethodPost, githubGrantStart, `{}`)
		if rec.Code == http.StatusOK {
			continue
		}
		if rec.Code != http.StatusTooManyRequests || len(o.requests(githubCodePath)) != asked || asked == 0 {
			t.Errorf("start %d = %d %s, asked %d codes; want 429 and none", asked+1, rec.Code, rec.Body, len(o.requests(githubCodePath))-asked)
		}
		return
	}
	t.Error("200 sign-ins at once, want a ceiling")
}

// Detection and a start draw on one bucket, and a question of the page never does: it comes every few seconds.
func TestOutboundProbes_ShareOneBucketThatPollsDoNotDraw(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.net.githubOAuth(pendingPoll)
	for i := range outboundBurst {
		if rec := h.do(t, http.MethodPost, detectPath, `{"web_base_url":"not an origin"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("Setup: detect %d with no origin = %d, want 400", i, rec.Code)
		}
	}
	rec := h.do(t, http.MethodPost, githubGrantStart, `{}`)
	body := decodeBody(t, rec)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || body["code"] != "rate_limited" ||
		body["error"] != "Too many sign-ins or detections were started. Wait a moment and try again" {
		t.Errorf("POST %s after %d detections = %d %v (Retry-After %q), want 429 with marotte's sentence and a hint",
			githubGrantStart, outboundBurst, rec.Code, body, rec.Header().Get("Retry-After"))
	}
	if got := h.poll(t, githubGrantPoll, "0123456789abcdef"); got["code"] != codeGrantNotFound {
		t.Errorf("a question with the bucket empty = %v, want it answered", got)
	}
}

func TestForgesList_OffersDeviceSignInOnGitHubAndGitLab(t *testing.T) {
	body := decodeBody(t, newHarness(t).do(t, http.MethodGet, "/api/forges", ""))
	got, _ := body["oauth"].(map[string]any)
	if got["github"] != true || got["gitlab"] != true || len(got) != 2 {
		t.Errorf("GET /api/forges oauth = %v, want github and gitlab", got)
	}
}

func TestDeviceStart_AtGitLabComNamesMarottesApplication(t *testing.T) {
	h := newHarness(t)
	h.net.gitlab(t, "gitlab.com")
	o := &oauth{codes: deviceCodes("https://gitlab.com/oauth/device", 300), polls: []string{pendingPoll}}
	h.net.put("gitlab.com", besides{o: o, rest: h.net.hosts["gitlab.com"], prefix: "/oauth/"})
	h.started(t, "/api/forges/oauth/gitlab/start", `{}`)
	form := o.requests("/oauth/authorize_device")[0]
	if form.Get("client_id") != "55c83c54905fe86fc799b972eed5fe8c3af32f59bf7ac35d70b92240d45403ea" || form.Get("scope") != "api" {
		t.Errorf("gitlab.com was asked for client %q with %q, want marotte's application and api", form.Get("client_id"), form.Get("scope"))
	}
}
