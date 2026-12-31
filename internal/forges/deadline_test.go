package forges

// A change takes one deadline at its route's entry: its half at the site ends durableReserve before it, so every answer
// reaches the browser before the browser stops waiting, which it does after 30 seconds.

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

// silent is a site that takes a request and never answers.
type silent struct{}

func (silent) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

const browserWaits = 30 * time.Second

func TestSignIn_ASiteThatNeverAnswersEndsInTime(t *testing.T) {
	home := isolateGit(t)
	n := &internet{}
	n.put("api.github.com", silent{})
	synctest.Test(t, func(t *testing.T) {
		h := harnessIn(t, home, n)
		start := time.Now()
		rec := h.login(t, kindGitHub, "", "ghp_made-up", "")
		if took := time.Since(start); took >= browserWaits {
			t.Errorf("the answer took %v, longer than the browser waits", took)
		}
		if body := decodeBody(t, rec); rec.Code != http.StatusGatewayTimeout || body["code"] != codeSignInTimedOut {
			t.Errorf("sign-in = %d %v, want 504 %s", rec.Code, body, codeSignInTimedOut)
		}
		h.assertNothingStored(t, githubOrigin)
	})
}

// The library keeps its own time for one request to a site; the reads of a sign-in are several, and the route's
// deadline holds them all.
func TestSignIn_ManySlowReadsEndInTimeToo(t *testing.T) {
	inBubble(t, nil, func(t *testing.T, h *harness, _ *oauth) {
		h.net.put("api.github.com", slowly{h.net.hosts["api.github.com"], 7 * time.Second})
		start := time.Now()
		rec := h.login(t, kindGitHub, "", "ghp_made-up", "")
		if took := time.Since(start); took >= browserWaits {
			t.Errorf("the answer took %v, longer than the browser waits", took)
		}
		if rec.Code != http.StatusGatewayTimeout {
			t.Errorf("sign-in = %d %s, want 504", rec.Code, rec.Body)
		}
		h.assertNothingStored(t, githubOrigin)
	})
}

type slowly struct {
	http.RoundTripper
	by time.Duration
}

func (s slowly) RoundTrip(r *http.Request) (*http.Response, error) {
	select {
	case <-time.After(s.by):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return s.RoundTripper.RoundTrip(r)
}

func TestMutations_BehindAnotherChangeAreBusy(t *testing.T) {
	inBubble(t, nil, func(t *testing.T, h *harness, _ *oauth) {
		h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
		unlock, err := h.m.locks.Lock(t.Context(), ghID)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		for name, do := range map[string]func() int{
			"a sign-in":  func() int { return h.login(t, kindGitHub, "", "ghp_made-up-2", "").Code },
			"a sign-out": func() int { return h.do(t, http.MethodDelete, githubRowPath, "").Code },
			"its owners": func() int {
				return h.do(t, http.MethodPut, rowPath(ghID, "/owners"), `{"owners":["acme"]}`).Code
			},
			"a check": func() int { return h.do(t, http.MethodPost, rowPath(ghID, "/probe"), "").Code },
		} {
			start := time.Now()
			if code := do(); code != http.StatusConflict {
				t.Errorf("%s = %d, want 409", name, code)
			}
			if took := time.Since(start); took >= browserWaits {
				t.Errorf("%s took %v, longer than the browser waits", name, took)
			}
		}
	})
}

// A token sign-in the browser leaves before anything is saved saves nothing: the person can still see the form.
func TestSignIn_TheBrowserLeavesBeforeTheSave(t *testing.T) {
	inBubble(t, nil, func(t *testing.T, h *harness, _ *oauth) {
		h.net.put("api.github.com", slowly{h.net.hosts["api.github.com"], time.Second})
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		s := githubRecord()
		if _, err := h.m.signIn(ctx, h.m.deadlines.from(time.Now()), &s, tokenOf("ghp_made-up")); err == nil {
			t.Error("the sign-in went on although nobody waits for it")
		}
		h.assertNothingStored(t, githubOrigin)
	})
}

// The library gives one request to a site 20 seconds, whatever the route has left; the person reads the same sentence.
func TestSignIn_OneRequestOutOfTime(t *testing.T) {
	home := isolateGit(t)
	n := &internet{}
	n.put("api.github.com", silent{})
	synctest.Test(t, func(t *testing.T) {
		h := harnessIn(t, home, n)
		h.m.deadlines = mutationDeadlines{total: time.Hour, reserve: time.Second}
		rec := h.login(t, kindGitHub, "", "ghp_made-up", "")
		if body := decodeBody(t, rec); rec.Code != http.StatusGatewayTimeout || body["code"] != codeSignInTimedOut {
			t.Errorf("sign-in = %d %v, want 504 %s", rec.Code, body, codeSignInTimedOut)
		}
	})
}
