package forges

// The key the sign-ins are sealed with lies in a file of its own, outside every backup: made once, never made anew
// while something is sealed, and never written over.

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/core/sealed"
)

func (r *rig) keyPath() string { return filepath.Join(r.dir, "keys", "marotte.key") }

func TestKeyFile_IsMadeOnceForItsOwnerAlone(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	info, err := os.Stat(h.keyPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the key file after a first start: %v (%v), want mode 0600", info, err)
	}
	id, bytes := h.keys.ID(), fileBytes(t, h.keyPath())
	if id == "" {
		t.Error("the backups are told no name of the key")
	}
	h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
	h.restart(t)
	if h.keys.ID() != id || fileBytes(t, h.keyPath()) != bytes {
		t.Error("a second start made another key")
	}
}

// lostKey is a harness with two accounts whose key file is gone after a restart.
func lostKey(t *testing.T) (h *harness, putBack func()) {
	t.Helper()
	h = newHarness(t)
	h.net.github(t)
	h.net.gitlab(t, "gitlab.com")
	h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
	h.signedIn(t, kindGitLab, "", "glpat-made-up", "")
	h.stop()
	aside := filepath.Join(t.TempDir(), "key")
	if err := os.Rename(h.keyPath(), aside); err != nil {
		t.Fatal(err)
	}
	h.restart(t)
	return h, func() {
		if err := os.Rename(aside, h.keyPath()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKeyFile_MissingWithSavedSignIns(t *testing.T) {
	h, putBack := lostKey(t)
	assertLost := func(when string) {
		t.Helper()
		for _, row := range h.m.List() {
			if row.Status != forgeUnusable || row.Error == nil || row.Error.Code != codeConnectionUnusable ||
				!strings.Contains(row.Error.Message, h.keyPath()) || !strings.Contains(row.Error.Message, "missing") {
				t.Errorf("%s: row %s = %+v (%+v), want unusable naming the missing file", when, row.ID, row, row.Error)
			}
		}
		if n := len(h.m.List()); n != 2 {
			t.Errorf("%s: %d rows, want both", when, n)
		}
		if _, err := os.Stat(h.keyPath()); !os.IsNotExist(err) {
			t.Errorf("%s: a new key was made (%v), with which the saved sign-ins never open", when, err)
		}
	}
	sent := len(h.net.requests())
	assertLost("after a start")
	NewKeeper(h.m).pass(t.Context())
	assertLost("after a pass")
	if rec := h.login(t, kindGitHub, "", "ghp_made-up-2", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("sign-in = %d %s, want 503: it would be saved over one that can still come back", rec.Code, rec.Body)
	}
	if rec := h.do(t, http.MethodPut, rowPath(ghID, "/owners"), `{"owners":["acme"]}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("PUT owners = %d %s, want 503", rec.Code, rec.Body)
	}
	if got := len(h.net.requests()); got != sent {
		t.Errorf("the sites were sent %v", h.net.requests()[sent:])
	}
	if out := gitAnswer(t, h.m, "github.com"); strings.Contains(out, "password") {
		t.Errorf("git hears %q", out)
	}

	putBack()
	NewKeeper(h.m).pass(t.Context())
	for _, row := range h.m.List() {
		if row.Status != forgeConnected {
			t.Errorf("row %s once the file is back = %+v, want connected without a restart", row.ID, row)
		}
	}
	if got := storedCredential(t, h.m, ghID); got.Token.Reveal() != "ghp_made-up" {
		t.Error("the row holds another token than before the loss")
	}
}

// Whoever has no copy of the key takes the accounts out and signs in again: the last one that goes makes room for a new
// key.
func TestKeyFile_MissingForGood(t *testing.T) {
	h, _ := lostKey(t)
	signedOut(t, h, "gitlab:gitlab.com")
	if got := viewFor(t, h.m, ghID); got.Status != forgeUnusable {
		t.Errorf("the other row = %+v, want it still waiting for the file", got)
	}
	signedOut(t, h, ghID)
	h.assertNothingLeft(t)
	h.signedIn(t, kindGitHub, "", "ghp_made-up-2", "")
	h.restart(t)
	NewKeeper(h.m).pass(t.Context())
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected {
		t.Errorf("row after signing in again and a restart = %+v, want connected", got)
	}
}

// Another key, as after files of two machines were mixed: each account says so, nothing is sent or written over, and
// the right file brings them back.
func TestKeyFile_AnotherOne(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
	h.stop()
	right := fileBytes(t, h.keyPath())
	if err := os.Remove(h.keyPath()); err != nil {
		t.Fatal(err)
	}
	other, err := sealed.OpenKeyFile(t.Context(), h.keyPath())
	if err == nil {
		err = other.Create(t.Context())
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	h.restart(t)
	sent := len(h.net.requests())
	NewKeeper(h.m).pass(t.Context())

	got := viewFor(t, h.m, ghID)
	if got.Status != forgeUnusable || got.Error == nil || !strings.Contains(got.Error.Message, "another installation") || got.Username != "alice" {
		t.Errorf("row under another key = %+v (%+v), want alice's, unusable, naming the key file", got, got.Error)
	}
	if n := len(h.net.requests()) - sent; n != 0 {
		t.Errorf("the site was sent %d requests", n)
	}
	if out := gitAnswer(t, h.m, "github.com"); strings.Contains(out, "password") {
		t.Errorf("git hears %q", out)
	}

	h.stop()
	writeFixture(t, h.keyPath(), right)
	h.restart(t)
	NewKeeper(h.m).pass(t.Context())
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected {
		t.Errorf("row under the right key again = %+v (%+v), want connected", got, got.Error)
	}
}

func TestKeyFile_Unreadable(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
	h.stop()
	writeFixture(t, h.keyPath(), "not a key")
	h.restart(t)
	got := viewFor(t, h.m, ghID)
	if got.Status != forgeUnusable || got.Error == nil || !strings.Contains(got.Error.Message, h.keyPath()) {
		t.Errorf("row = %+v (%+v), want unusable naming the file", got, got.Error)
	}
	if fileBytes(t, h.keyPath()) != "not a key" {
		t.Error("the file was written over")
	}
}

// No secret of an account stands in any file of the config folder.
func TestSignIn_NoSecretLiesInTheConfigFolder(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.signedIn(t, kindGitHub, "", "ghp_made-up-secret", "")
	h.stop()
	var files []string
	if err := filepath.WalkDir(h.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files = append(files, filepath.Base(path))
		if strings.Contains(fileBytes(t, path), "ghp_made-up-secret") {
			t.Errorf("%s holds the token in clear", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(files, "marotte.key") || len(files) < 3 {
		t.Errorf("only %q were looked at", files)
	}
}

// The sign-out of the last account and the keeper's pass repair a lost key file at the same moment. One of them makes the
// new key, and whoever signs in after that is still there when the other has ended.
// A repair that waited for another one does nothing: its rows would lack who has signed in since it read them.
func TestKeyFile_ASecondRepairReadsNothing(t *testing.T) {
	h, putBack := lostKey(t)
	putBack()
	_ = h.m.Reload(t.Context())
	before := h.disk.reads.Load()
	_ = h.m.Reload(t.Context())
	if got := h.disk.reads.Load() - before; got != 0 {
		t.Errorf("the second repair read the rows %d times, want none", got)
	}
}

func TestKeyFile_TwoRepairsAtOnce(t *testing.T) {
	h, _ := lostKey(t)
	signedOut(t, h, "gitlab:gitlab.com")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var both sync.WaitGroup
	for range 4 {
		both.Go(func() { _ = h.m.Reload(ctx) })
	}
	signedOut(t, h, ghID)
	h.signedIn(t, kindGitHub, "", "ghp_made-up-new", "")
	both.Wait()
	if ctx.Err() != nil {
		t.Error("a repair waited for the key file that another one held")
	}
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected || len(h.m.List()) != 1 {
		t.Errorf("accounts = %+v, want the one that signed in after the repair", h.m.List())
	}
}
