package forges

// One client for each sign-in: every reader shares it, so what it has read serves them all, and only
// a sign-in, a sign-out or a Load replaces it.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// builtSites keeps every client that was opened.
type builtSites struct {
	built []*whoSite
	mu    sync.Mutex
}

func (b *builtSites) open(context.Context, forgeapi.Connection, ...forgeapi.Option) (site, error) {
	c := &whoSite{}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.built = append(b.built, c)
	return c, nil
}

func TestConn_SignInAndSignOutCloseTheClientOnce(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	b := &builtSites{}
	h.m.openSite = b.open
	h.signedIn(t, KindGitHub, "", "ghp_made-up-a", "")
	h.signedIn(t, KindGitHub, "", "ghp_made-up-b", "")

	if len(b.built) != 2 {
		t.Fatalf("two sign-ins opened %d clients, want one each", len(b.built))
	}
	if b.built[0].closed.Load() != 1 || b.built[1].closed.Load() != 0 {
		t.Errorf("closes: A %d, B %d; want A closed once by the replacing sign-in and B open", b.built[0].closed.Load(), b.built[1].closed.Load())
	}
	if rh, err := h.m.reader(ghID); err != nil || rh.core != b.built[1] {
		t.Errorf("reader() answers %v (%v), want B's client", rh.core, err)
	}
	if _, err := h.m.signOut(t.Context(), h.m.deadlines.from(time.Now()), ghID, ""); err != nil {
		t.Fatal(err)
	}
	if n := b.built[1].closed.Load(); n != 1 {
		t.Errorf("after a sign-out B's client was closed %d times, want once", n)
	}
}

func TestConn_ARenewedTokenKeepsTheClient(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.net.githubOAuth()
	seedRotating(t, h.m, 10*time.Minute)
	loadConnected(t, h.m)
	before, err := h.m.reader(ghID)
	if err != nil {
		t.Fatal(err)
	}
	seedRotatingAgain := storedCredential(t, h.m, ghID)
	seedRotatingAgain.Expiry = time.Now().Add(time.Minute).Truncate(time.Second)
	text, err := seedRotatingAgain.Stored()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.table.Update(t.Context(), ghID, text); err != nil {
		t.Fatal(err)
	}

	NewKeeper(h.m).pass(t.Context())

	if storedCredential(t, h.m, ghID).Token.Reveal() != "ghu_made-up-2" {
		t.Fatal("Setup: the pass renewed nothing")
	}
	if after, err := h.m.reader(ghID); err != nil || after.core != before.core {
		t.Errorf("after a renewal the client is %v (%v), want the same", after.core, err)
	}
}
