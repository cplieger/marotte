package forges

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
)

// A sign-out names the sign-in the person saw, so one made since in another
// window is never removed by it.
func TestSignOut_AStaleAccountRemovesNothing(t *testing.T) {
	f := aliceGitHub(t)
	h := newConnectHarness(t, reach(f)...)
	id := h.signedIn(t, KindGitHub, "", "ghp_first", "")
	stale := h.signOutPath(t, id)
	h.signedIn(t, KindGitHub, "", "ghp_second", "")

	rec := h.do(t, http.MethodDelete, stale, "")
	if body := decodeBody(t, rec); rec.Code != http.StatusConflict || body["code"] != codeConnectionChanged {
		t.Errorf("DELETE as the replaced sign-in = %d %v, want 409 %s", rec.Code, body, codeConnectionChanged)
	}
	if cred, _ := h.stored(t, id); cred.Token.Reveal() != "ghp_second" {
		t.Errorf("stored token = %q, want the newer sign-in kept", cred.Token.Reveal())
	}
	if got := helperValuesFor(t, githubOrigin); len(got) != 2 {
		t.Errorf("credential.%s.helper = %q, want the registration kept", githubOrigin, got)
	}
}

// A repeat after a lost answer finds no record and completes.
func TestSignOut_NoRecordAnswersNotRevoked(t *testing.T) {
	h := newConnectHarness(t)
	var notified atomic.Int32
	h.m.notify = func(context.Context, Change) { notified.Add(1) }

	rec := h.do(t, http.MethodDelete, "/api/forges/"+url.PathEscape(MakeID(KindGitHub, "github.com"))+"?account=1", "")
	var got SignOutResult
	decodeJSON(t, rec, &got)
	if got.Revoked {
		t.Error("revoked = true for a sign-out that removed nothing")
	}
	if n := notified.Load(); n != 0 {
		t.Errorf("notified %d changes, want none: no row existed", n)
	}
}

// A static GitHub token cannot end itself, so its sign-out removes the record
// and answers revoked false, notifying the change once.
func TestSignOut_AStaticGitHubTokenIsRemovedNotRevoked(t *testing.T) {
	f := aliceGitHub(t)
	h := newConnectHarness(t, reach(f)...)
	id := h.signedIn(t, KindGitHub, "", "ghp_secret", "")
	var changes []Change
	h.m.notify = func(_ context.Context, c Change) { changes = append(changes, c) }

	var got SignOutResult
	decodeJSON(t, h.do(t, http.MethodDelete, h.signOutPath(t, id), ""), &got)
	if got.Revoked {
		t.Error("revoked = true, want false: a static GitHub token cannot end itself")
	}
	if keys := h.storedKeys(t); len(keys) != 0 {
		t.Errorf("store keys = %q, want none", keys)
	}
	if want := []Change{{ID: id, AccountChanged: true}}; !slices.Equal(changes, want) {
		t.Errorf("changes = %+v, want %+v", changes, want)
	}
}
