package forges

import (
	"net/http"
	"testing"
)

// An account the site has refused is asked nothing any more: no list, no pull request, no right.
func TestRefused_NoReaderSendsARequest(t *testing.T) {
	core := scripted(errUnauthorized)
	r := checkManager(t, core)
	checkNow(t, r.m, ghID)
	if got := viewFor(t, r.m, ghID); got.Status != forgeReconnect {
		t.Fatalf("Setup: row after a 401 = %+v, want reconnect", got)
	}
	src := NewManagerPRSource(r.m, fixedOrigins(RepoOrigin{Dir: "app", WebBase: githubOrigin, Slug: "bob/app"}))
	p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{present: true}).Open)
	p.sweep(t.Context())
	mux := inventoryRoutes(r.m, p)

	if reads := src.Read(t.Context(), true, firstPage); len(reads) != 0 {
		t.Errorf("a present read = %+v, want no connection read", reads)
	}
	for _, path := range []string{rowPath(ghID, "/repos"), githubCapsPath} {
		if rec := getRoute(t, mux, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
	if got := readInventory(t, mux); len(got) != 0 {
		t.Errorf("inventory = %+v, want the refused row left out", got)
	}
	if core.listCalls != 0 || core.capsRead != 0 {
		t.Errorf("the client was asked %d lists and %d capability reads, want none", core.listCalls, core.capsRead)
	}
}
