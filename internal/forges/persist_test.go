package forges

// What a connection is lives in its credential record, written through one
// door per change, so a restart and git's helper read what the live rows show.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

func setOwnersNow(t *testing.T, m *Manager, id string, owners ...string) {
	t.Helper()
	if _, err := m.setOwners(t.Context(), m.deadlines.from(time.Now()), id, owners); err != nil {
		t.Fatalf("setOwners(%q) = %v", owners, err)
	}
}

func TestReader_CannotRefreshTheCredential(t *testing.T) {
	ts := newTokenServer(t, http.StatusOK, rotatedAnswer)
	spec := ts.record()
	cred := rotatingCredential(t, &spec, time.Minute)
	m, _ := keeperManager(t, &spec, &cred)
	storeFile := filepath.Join(m.configDir, credentialStoreDir, sealedStoreFile)
	before := fileBytes(t, storeFile)

	if rec := getRoute(t, repoRoutes(m), "/api/forges/"+spec.ID+"/repos?refresh=1"); rec.Code != http.StatusOK {
		t.Fatalf("GET repos = %d %s", rec.Code, rec.Body)
	}
	if fileBytes(t, storeFile) != before || ts.refreshes.Load() != 0 {
		t.Errorf("a listing read through a refresh-due credential sent %d refreshes and rewrote the store, want neither",
			ts.refreshes.Load())
	}
	NewKeeper(m).pass(t.Context())
	if fileBytes(t, storeFile) == before || ts.refreshes.Load() != 1 {
		t.Errorf("a keeper pass sent %d refreshes, want the one that rotates the credential", ts.refreshes.Load())
	}
}

func TestManager_WritesThroughAndARestartLoadsTheSameState(t *testing.T) {
	who := newWhoForge(t)
	who.SetUser(&githubtest.User{ID: 42, Login: "alice", Name: "Alice"})
	h := newConnectHarness(t, reach(who)...)
	m := h.m
	spec := githubRecord()
	h.signedIn(t, KindGitHub, "", "ghp_a", "")
	setOwnersNow(t, m, spec.ID, "acme", "beta")
	if _, doc := storedRecord(t, m, spec.ID); !slices.Equal(doc.OwnerScopes, []string{"acme", "beta"}) {
		t.Errorf("stored owners after setting them = %q, want [acme beta] written before any later write", doc.OwnerScopes)
	}
	who.answer(whoForbidden)
	if _, err := m.check(t.Context(), spec.ID, checkBudget); err != nil {
		t.Fatal(err)
	}

	was, _, _ := m.current(spec.ID)
	live := viewFor(t, m, spec.ID)
	again := restarted(t, m)
	now, _, _ := again.current(spec.ID)
	if !reflect.DeepEqual(now.durable, was.durable) || now.durable.Standing != standingRefused {
		t.Errorf("settings after a restart = %+v, want the ones written %+v, standing refused", now.durable, was.durable)
	}
	if v := viewFor(t, again, spec.ID); v.Status != live.Status || v.Account != live.Account ||
		!slices.Equal(v.OwnerScopes, live.OwnerScopes) || v.Username != "alice" {
		t.Errorf("row after a restart = %+v, want the live row's status, account and owners %+v", v, live)
	}

	who.answer(whoOK)
	h = &connectHarness{m: again, mux: repoRoutes(again), cfgDir: h.cfgDir}
	h.signedIn(t, KindGitHub, "", "ghp_b", "")
	got := viewFor(t, again, spec.ID)
	if _, doc := storedRecord(t, again, spec.ID); got.Account == live.Account || !slices.Equal(doc.OwnerScopes, []string{"acme", "beta"}) ||
		doc.Standing != standingUsable {
		t.Errorf("after a new sign-in: account %q (was %q), stored %+v; want a new account with the owners kept and the standing usable",
			got.Account, live.Account, doc)
	}

	t.Run("an account the owners named", func(t *testing.T) {
		setOwnersNow(t, again, spec.ID, "acme", "carol")
		who.SetUser(&githubtest.User{ID: 43, Login: "carol", Name: "Carol"})
		h.signedIn(t, KindGitHub, "", "ghp_carol", "")
		if got := viewFor(t, again, spec.ID).OwnerScopes; !slices.Equal(got, []string{"acme"}) {
			t.Errorf("owners after signing in as carol = %q, want carol dropped: the owner scope reads her already", got)
		}
		rh, err := again.reader(spec.ID)
		if err != nil {
			t.Fatal(err)
		}
		owners := 0
		for _, sc := range cycleScopes(&rh, true) {
			if strings.EqualFold(sc.Owner, "carol") {
				owners++
			}
		}
		if owners != 1 {
			t.Errorf("a present cycle reads carol in %d scopes, want one", owners)
		}
	})
}

func TestManager_TwoConnectionsWritingAtOnceKeepBothRecords_Concurrent(t *testing.T) {
	isolateGit(t)
	cfg := t.TempDir()
	gh, gl := githubRecord(), gitlabRecord()
	seedConnections(t, cfg, "bob", gh, gl)
	m, _ := loadedManager(t, cfg, forgeapi.WithWireTransport(deadWire{}), forgeapi.WithRetries(0))

	for round := range 20 {
		var wg sync.WaitGroup
		for i, id := range []string{gh.ID, gl.ID} {
			wg.Go(func() {
				if _, err := m.setOwners(t.Context(), m.deadlines.from(time.Now()), id, []string{fmt.Sprintf("org-%d-%d", round, i)}); err != nil {
					t.Errorf("setOwners(%s) = %v", id, err)
				}
			})
		}
		wg.Wait()
	}

	for i, id := range []string{gh.ID, gl.ID} {
		want := []string{fmt.Sprintf("org-19-%d", i)}
		if _, doc := storedRecord(t, m, id); !slices.Equal(doc.OwnerScopes, want) {
			t.Errorf("%s's stored owners after both connections' writes = %q, want %q", id, doc.OwnerScopes, want)
		}
		if got := viewFor(t, m, id).OwnerScopes; !slices.Equal(got, want) {
			t.Errorf("%s's row owners = %q, want %q", id, got, want)
		}
	}
}

// heldCommit holds m's commit lock until the returned release, so a change
// that reaches its store write waits there holding its id lock.
func heldCommit(m *Manager) (release func()) {
	m.persist.Lock()
	var once sync.Once
	return func() { once.Do(m.persist.Unlock) }
}

// idLocked reports whether connection id's lock is held.
func idLocked(m *Manager, id string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	unlock, err := m.locks.Lock(ctx, id)
	if err != nil {
		return true
	}
	unlock()
	return false
}

// A sign-in whose check read the record a sign-out then removed is refused
// connection_changed, as connect's ticket binds the save to the entry its
// check read; the sign-in sent again ends signed in.
func TestManager_ASignInBehindASignOutAsksToBeSentAgain(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	id := h.signedIn(t, KindGitHub, "", "token-a", "")
	path := h.signOutPath(t, id)
	release := heldCommit(h.m)
	defer release()

	var wg sync.WaitGroup
	wg.Go(func() {
		if rec := h.do(t, http.MethodDelete, path, ""); rec.Code != http.StatusOK {
			t.Errorf("DELETE = %d %s, want 200", rec.Code, rec.Body)
		}
	})
	waitFor(t, "the sign-out to hold the id lock at its store write", func() bool { return idLocked(h.m, id) })
	var raced *httptest.ResponseRecorder
	wg.Go(func() { raced = h.login(t, KindGitHub, "", "token-b", "") })
	time.Sleep(50 * time.Millisecond) // the sign-in reaches the id lock the sign-out holds
	release()
	wg.Wait()

	if raced.Code != http.StatusConflict || decodeBody(t, raced)["code"] != codeConnectionChanged {
		t.Errorf("the sign-in behind the sign-out = %d %s, want 409 connection_changed", raced.Code, raced.Body)
	}
	if keys := h.storedKeys(t); len(keys) != 0 {
		t.Errorf("store keys after the refused sign-in = %q, want none: the sign-out landed and nothing else", keys)
	}
	h.signedIn(t, KindGitHub, "", "token-b", "")
	if rec, _ := h.stored(t, id); rec.Token.Reveal() != "token-b" {
		t.Errorf("stored token after the sign-in sent again = %q, want token-b", rec.Token)
	}
}

func TestSignOut_AFailedStoreWriteKeepsEverything(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	id := h.signedIn(t, KindGitHub, "", "ghp_secret", "")
	path := h.signOutPath(t, id)
	failingWrites(t, h.m)

	if rec := h.do(t, http.MethodDelete, path, ""); rec.Code < http.StatusInternalServerError {
		t.Errorf("DELETE with the store write failing = %d %s, want a 5xx", rec.Code, rec.Body)
	}
	if keys := h.storedKeys(t); !slices.Equal(keys, []string{id}) {
		t.Errorf("store keys = %q, want the record kept", keys)
	}
	if _, err := h.m.reader(id); err != nil {
		t.Errorf("reader() = %v, want the connection still serving", err)
	}
	if !helperRegistered(t, h.cfgDir, "github.com") {
		t.Error("git's config names no marotte helper for github.com, want it still registered")
	}
}

func TestSignIn_AFailedStoreWriteKeepsTheSignedInAccount(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	id := h.signedIn(t, KindGitHub, "", "token-a", "")
	before := viewFor(t, h.m, id)
	failingWrites(t, h.m)

	if rec := h.login(t, KindGitHub, "", "token-b", ""); rec.Code < http.StatusInternalServerError {
		t.Errorf("POST login with the store write failing = %d %s, want a 5xx", rec.Code, rec.Body)
	}
	if got := viewFor(t, h.m, id); got.Account != before.Account {
		t.Errorf("row after the failed sign-in = %+v, want A's %+v", got, before)
	}
	if rec, _ := h.stored(t, id); rec.Token.Reveal() != "token-a" {
		t.Errorf("stored token = %q, want A's kept", rec.Token)
	}
}
