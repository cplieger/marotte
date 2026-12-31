package forges

// What a restart, a restore and a store that comes and goes leave of the accounts.

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
)

func TestRestart_EveryAccountIsThereWithItsState(t *testing.T) {
	h := newHarness(t)
	gh := h.net.github(t)
	gl := h.net.gitlab(t, "gitlab.com")
	h.net.gitea(t, "git.test:3000", forgeapi.ProductGitea)
	h.net.gitea(t, "codeberg.org", forgeapi.ProductForgejo)
	h.signedIn(t, kindGitHub, "", "made-up-1", "")
	h.signedIn(t, kindGitLab, "", "made-up-2", "")
	h.signedIn(t, kindGitea, "git.test:3000", "made-up-3", "")
	h.signedIn(t, kindCodeberg, "", "made-up-4", "")
	setOwnersNow(t, h.m, "gitea:git.test:3000", "acme", "beta")
	gh.Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
	gl.Answer("GET /user", http.StatusForbidden, nil, `{"message":"403 Forbidden - Your IP address is not allowed"}`)
	NewKeeper(h.m).pass(t.Context())

	want := map[string]ForgeStatus{
		"codeberg:codeberg.org": forgeConnected, "gitea:git.test:3000": forgeConnected, ghID: forgeReconnect, "gitlab:gitlab.com": forgeRefused,
	}
	states := func() map[string]ForgeStatus {
		got := map[string]ForgeStatus{}
		for _, row := range h.m.List() {
			got[row.ID] = row.Status
		}
		return got
	}
	for id, st := range want {
		if got := states()[id]; got != st {
			t.Fatalf("Setup: %s = %s, want %s", id, got, st)
		}
	}
	before := h.m.List()

	h.restart(t)
	NewKeeper(h.m).pass(t.Context())
	after := h.m.List()
	if len(after) != len(before) {
		t.Fatalf("%d rows after a restart, want %d", len(after), len(before))
	}
	for i := range before {
		b, a := before[i], after[i]
		if a.ID != b.ID || a.Status != b.Status || a.Account != b.Account || a.Username != b.Username || !slices.Equal(a.OwnerScopes, b.OwnerScopes) {
			t.Errorf("row %s after a restart = %+v, want %+v", b.ID, a, b)
		}
	}
}

func TestList_SortsByKindThenHost(t *testing.T) {
	isolateGit(t)
	m := managerWith(t, always(&fakeSite{}), specFor(kindGitHub, "ccc.example"), specFor(kindGitHub, "bbb.example"), specFor(kindGitLab, "aaa.example")).m
	got := []string{}
	for _, row := range m.List() {
		got = append(got, row.ID)
	}
	if want := []string{"github:bbb.example", "github:ccc.example", "gitlab:aaa.example"}; !slices.Equal(got, want) {
		t.Errorf("List() = %q, want %q", got, want)
	}
}

// A full disk is found before the site is asked, since the site replaces the token in the same step: the old one goes on
// until there is room for the new.
func TestRenewal_WaitsForRoomOnTheDisk(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	o := h.net.githubOAuth()
	seedRotating(t, h.m, time.Minute)
	h.m.Load(t.Context())
	empty := fillDisk(t, h.m)
	NewKeeper(h.m).pass(t.Context())
	if n := len(o.requests(githubTokenPath)); n != 0 {
		t.Errorf("the site was asked for %d renewals that cannot be saved", n)
	}
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected && got.Status != forgeRetrying {
		t.Errorf("row on a full disk = %+v, want the account still usable", got)
	}
	empty()
	h.restart(t)
	NewKeeper(h.m).pass(t.Context())
	if got := storedCredential(t, h.m, ghID); got.Token.Reveal() != "ghu_made-up-2" {
		t.Error("the token is not renewed once there is room")
	}
}

// The disk fails right after the site has replaced the token: the new one goes on in this process, and the row has it
// when marotte ends at the latest. The one it replaced is dead at the site.
func TestRenewal_IsSavedOnceTheDiskTakesIt(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	o := h.net.githubOAuth()
	seedRotating(t, h.m, time.Minute)
	h.m.Load(t.Context())
	fail := func(context.Context) error {
		if len(o.requests(githubTokenPath)) > 0 {
			return sqlitestore.ErrFull
		}
		return nil
	}
	h.disk.onSave.Store(&fail)
	NewKeeper(h.m).pass(t.Context())
	if len(o.requests(githubTokenPath)) != 1 || storedCredential(t, h.m, ghID).Token.Reveal() != "ghu_made-up-1" {
		t.Fatal("Setup: the pass renewed nothing, or the row has it")
	}
	h.disk.onSave.Store(nil)

	h.restart(t)
	if got := storedCredential(t, h.m, ghID); got.Token.Reveal() != "ghu_made-up-2" || got.RefreshToken.Reveal() != "ghr_made-up-2" {
		t.Error("the renewed pair is lost: the row holds the one the site has replaced")
	}
	NewKeeper(h.m).pass(t.Context())
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected || len(o.requests(githubTokenPath)) != 1 {
		t.Errorf("row after the restart = %+v (%+v) with %d renewals, want connected and no other", got, got.Error, len(o.requests(githubTokenPath)))
	}
}

// A backup holds no sign-in. After it is brought back every account shows with what was set for it, and signing in again
// is all there is to do.
func TestRestore_ShowsReconnectWithTheSettingsKept(t *testing.T) {
	h := newHarness(t)
	h.net.gitea(t, "git.test", forgeapi.ProductGitea)
	id := h.signedIn(t, kindGitea, "git.test", "made-up-1", `,"private_addresses":true`)
	setOwnersNow(t, h.m, id, "acme")
	dropCredential(t, h.m, id)
	h.restart(t)
	NewKeeper(h.m).pass(t.Context())

	got := viewFor(t, h.m, id)
	if got.Status != forgeReconnect || got.Username != "alice" || !slices.Equal(got.OwnerScopes, []string{"acme"}) ||
		got.Error == nil || !strings.Contains(got.Error.Message, "backup") {
		t.Errorf("row after a restore = %+v (%+v), want alice's with her owners, to reconnect", got, got.Error)
	}
	if !storedRow(t, h.m, id).record.PrivateAddresses {
		t.Error("the row lost what was set for the address")
	}
	h.signedIn(t, kindGitea, "git.test", "made-up-2", `,"private_addresses":true`)
	if got := viewFor(t, h.m, id); got.Status != forgeConnected || !slices.Equal(got.OwnerScopes, []string{"acme"}) {
		t.Errorf("row after signing in again = %+v, want connected with the owners kept", got)
	}
}

func TestRestore_AnotherPersonMaySignIn(t *testing.T) {
	h := newHarness(t)
	f := h.net.gitea(t, "git.test", forgeapi.ProductGitea)
	id := h.signedIn(t, kindGitea, "git.test", "made-up-1", "")
	setOwnersNow(t, h.m, id, "acme")
	dropCredential(t, h.m, id)
	f.SetUser(&giteaUser)
	h.signedIn(t, kindGitea, "git.test", "made-up-2", "")
	if got := viewFor(t, h.m, id); got.Status != forgeConnected || got.Username != "carol" || !slices.Equal(got.OwnerScopes, []string{"acme"}) {
		t.Errorf("row = %+v, want carol connected with the owners that were chosen for the address", got)
	}
}

// Every row says why while marotte.db cannot be read, one line of the log does too, and all of it goes by itself.
func TestLoad_RowsThatCannotBeReadHealWithoutARestart(t *testing.T) {
	isolateGit(t)
	core := &whoSite{}
	r := newRig(t, t.TempDir(), always(core))
	seed(t, r.m, "bob", githubRecord())
	r.m.Load(t.Context())
	logs := capture.Default(t)
	restore := breakStore(t, r.m)
	k := NewKeeper(r.m)

	if got := viewFor(t, r.m, ghID); got.Status != forgeUnusable || got.Error == nil || got.Error.Code != codeConnectionUnusable {
		t.Errorf("row while marotte.db cannot be read = %+v, want unusable", got)
	}
	k.pass(t.Context())
	k.pass(t.Context())
	if core.calls() != 0 {
		t.Errorf("two passes sent %d requests, want none", core.calls())
	}
	restore()
	k.pass(t.Context())
	if got := viewFor(t, r.m, ghID); got.Status != forgeConnected {
		t.Errorf("row once it can be read = %+v, want connected", got)
	}
	for _, line := range logs.Records() {
		if line.Level >= slog.LevelError && strings.Contains(line.Message, "panic") {
			t.Errorf("log: %s", line.Message)
		}
	}
}

// marotte starts while the file cannot be read, so it knows of no account at all: the first pass after the repair
// brings them, and the page is told to read every row.
func TestLoad_AStartWithoutTheFile(t *testing.T) {
	isolateGit(t)
	r := newRig(t, t.TempDir(), always(&whoSite{}))
	seed(t, r.m, "bob", githubRecord())
	restore := breakStore(t, r.m)
	logs := capture.Default(t)
	r.m.Load(t.Context())
	k := NewKeeper(r.m)
	k.pass(t.Context())
	k.pass(t.Context())
	n := 0
	for _, line := range logs.Records() {
		if line.Level == slog.LevelError {
			n++
		}
	}
	if n != 1 {
		t.Errorf("a start and two passes logged %d errors, want one that says why", n)
	}

	restore()
	k.pass(t.Context())
	if got := viewFor(t, r.m, ghID); got.Status != forgeConnected {
		t.Errorf("row after the repair and a pass = %+v, want connected", got)
	}
	if got := r.changes.all(); len(got) == 0 || got[0] != (Change{}) || slices.Contains(got[1:], Change{}) {
		t.Errorf("notified %+v, want every row once and first", got)
	}
}

// Two accounts changed at once keep both changes.
func TestSetOwners_TwoAccountsAtOnce_Concurrent(t *testing.T) {
	isolateGit(t)
	m := managerWith(t, always(&fakeSite{}), githubRecord(), gitlabRecord()).m
	done := make(chan error, 2)
	for id, owner := range map[string]string{ghID: "org-a", "gitlab:gitlab.com": "org-b"} {
		go func() {
			_, err := m.setOwners(context.Background(), m.deadlines.from(time.Now()), id, []string{owner})
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if a, b := storedRow(t, m, ghID).record.OwnerScopes, storedRow(t, m, "gitlab:gitlab.com").record.OwnerScopes; !slices.Equal(a, []string{"org-a"}) || !slices.Equal(b, []string{"org-b"}) {
		t.Errorf("owners in the rows = %q and %q, want each its own", a, b)
	}
}
