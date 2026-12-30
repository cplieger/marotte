package composition

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/marotte/internal/rule"
)

// The Bots' rules see an account turn to "sign in again" when its site ends the token.
func TestGitAccounts_FollowTheManagersRows(t *testing.T) {
	stub, _ := stubGitHub(t)
	var dead atomic.Bool
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dead.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		stub.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(site.Close)
	w := wireForges(t)
	read := gitAccounts(w.m)
	id := w.signIn(t, site)
	want := rule.Account{ID: "github:" + strings.TrimPrefix(site.URL, "http://"), Forge: "github", Login: "alice"}

	if got, ok := read(); !ok || len(got) != 1 || got[0] != want {
		t.Fatalf("signed in: %+v, %v, want %+v", got, ok, want)
	}
	dead.Store(true)
	w.send(t, http.MethodPost, "/api/forges/"+id+"/probe", "")
	want.SignInAgain = true
	if got, ok := read(); !ok || len(got) != 1 || got[0] != want {
		t.Errorf("after the site ended the token: %+v, %v, want %+v", got, ok, want)
	}
}
