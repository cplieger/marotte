package forges

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

const githubTokenPath = "/login/oauth/access_token"

// The site at which nobody asks anything would let its token end otherwise.
func TestKeeper_RenewsATokenBeforeItEnds(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	o := h.net.githubOAuth()
	seedRotating(t, h.m, time.Minute)
	h.m.Load(t.Context())

	NewKeeper(h.m).pass(t.Context())

	if got := storedCredential(t, h.m, ghID); got.Token.Reveal() != "ghu_made-up-2" || got.RefreshToken.Reveal() != "ghr_made-up-2" {
		t.Error("the row holds the old pair after a pass, want the renewed one")
	}
	renewals := o.requests(githubTokenPath)
	if len(renewals) != 1 || renewals[0].Get("refresh_token") != "ghr_made-up-1" {
		t.Errorf("the site was sent %v, want one renewal with the saved refresh token", renewals)
	}
	if got := h.net.tokensAt("api.github.com"); !slices.Equal(got, []string{"ghu_made-up-2"}) {
		t.Errorf("the check went out with %q, want the renewed token", got)
	}
	if row := viewFor(t, h.m, ghID); row.Status != forgeConnected || row.Username != "alice" {
		t.Errorf("row = %+v, want alice connected", row)
	}
	NewKeeper(h.m).pass(t.Context())
	if n := len(o.requests(githubTokenPath)); n != 1 {
		t.Errorf("a second pass renewed again (%d), want the new token kept", n)
	}
}

func TestKeeper_ATokenThatNeverEndsIsNotRenewed(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	o := h.net.githubOAuth()
	h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
	NewKeeper(h.m).pass(t.Context())
	if n := len(o.requests(githubTokenPath)); n != 0 {
		t.Errorf("%d renewals of a token without one, want none", n)
	}
	if got := storedCredential(t, h.m, ghID); got.Token.Reveal() != "ghp_made-up" {
		t.Error("the row lost its token")
	}
}

// A renewal the site failed without refusing it leaves the account usable, and a later pass asks again.
func TestKeeper_AFailedRenewalIsTriedAgain(t *testing.T) {
	inBubble(t, nil, func(t *testing.T, h *harness, o *oauth) {
		h.net.put("github.com", nil)
		seedRotating(t, h.m, -time.Minute)
		h.m.Load(t.Context())
		k := NewKeeper(h.m)

		k.pass(t.Context())
		if row := viewFor(t, h.m, ghID); row.Status != forgeRetrying {
			t.Errorf("row while the site's sign-in page cannot be reached = %+v, want retrying", row)
		}
		h.net.put("github.com", handled{o})
		time.Sleep(5 * time.Minute)
		k.pass(t.Context())
		if row := viewFor(t, h.m, ghID); row.Status != forgeConnected {
			t.Errorf("row after a later pass = %+v (%+v), want connected", row, row.Error)
		}
	})
}

// The site says that the renewal is over for good: Reconnect, also after a restart, and the site is not asked again.
func TestKeeper_ARefusedRenewalIsReconnect(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	o := h.net.githubOAuth()
	o.set(func(o *oauth) { o.renew = deadPair })
	seedRotating(t, h.m, -time.Minute)
	h.m.Load(t.Context())

	NewKeeper(h.m).pass(t.Context())
	row := viewFor(t, h.m, ghID)
	if row.Status != forgeReconnect || row.Error == nil || row.Error.Code != forgeapi.CodeReconnectRequired {
		t.Errorf("row after a refused renewal = %+v, want reconnect", row)
	}
	h.restart(t)
	NewKeeper(h.m).pass(t.Context())
	if row := viewFor(t, h.m, ghID); row.Status != forgeReconnect {
		t.Errorf("row after a restart = %+v, want reconnect", row)
	}
	if n := len(o.requests(githubTokenPath)); n != 1 {
		t.Errorf("the site was asked for %d renewals, want 1", n)
	}
	if out := gitAnswer(t, h.m, "github.com"); out != "" {
		t.Errorf("git hears %q, want nothing", out)
	}
}

func TestKeeper_SavesAMovedRotationCursor(t *testing.T) {
	isolateGit(t)
	core := &whoSite{}
	s := specFor(kindGitea, "git.example.com")
	s.RotationCursor, s.OwnerScopes = "repo-1:4", []string{"acme"}
	core.setCursor("repo-1:4")
	r := managerWith(t, always(core), s)
	k := NewKeeper(r.m)
	k.pass(t.Context())
	saves := r.disk.saves.Load()

	k.pass(t.Context())
	if n := r.disk.saves.Load() - saves; n != 0 {
		t.Errorf("a pass with nothing new saved %d times, want none", n)
	}
	core.setCursor("repo-7:12")
	k.pass(t.Context())
	got := storedRow(t, r.m, s.ID).record
	if got.RotationCursor != "repo-7:12" || got.SignIn != testSignIn || !slices.Equal(got.OwnerScopes, []string{"acme"}) {
		t.Errorf("the saved row = %+v, want the moved cursor and the rest as it was", got)
	}
}

func TestKeeper_RunsAPassAtOnceAndEveryMinute(t *testing.T) {
	isolateGit(t)
	synctest.Test(t, func(t *testing.T) {
		core := &whoSite{}
		m := managerWith(t, always(core), githubRecord()).m
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			NewKeeper(m).Run(ctx)
			close(done)
		}()
		for i, want := range []int{1, 2, 3} {
			if i > 0 {
				time.Sleep(time.Minute)
			}
			synctest.Wait()
			if n := core.calls(); n != want {
				t.Errorf("%d minutes in: %d checks, want %d", i, n, want)
			}
		}
		cancel()
		<-done
	})
}
