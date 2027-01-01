package signin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

func emailOf(st Status) string { return st.Label.Email }

func emailFor(account string) string {
	if account == "" {
		return ""
	}
	return account + "@example.com"
}

func failNext(n int) func(f *faultFile) { return func(f *faultFile) { f.failSaves = n } }

// TestLoad_AnUnusableSignInIsKeptUntilASignInReplacesIt: a saved sign-in that does not open, or that its backend refuses,
// is unavailable, and only a saved sign-in of that backend ends that.
func TestLoad_AnUnusableSignInIsKeptUntilASignInReplacesIt(t *testing.T) {
	put := func(h *harness, id BackendID, account string) {
		h.t.Helper()
		if err := h.v.save(h.t.Context(), id, &record{cred: credOf(h.t, h.account(account))}); err != nil {
			h.t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		put  func(h *harness)
		name string
	}{
		{name: "sealed with another key", put: func(h *harness) {
			h.makeKey()
			h.v.keys = testsupport.SetupDB(h.t, Part).Keys()
			put(h, "cb", "alice")
		}},
		{name: "sealed for another backend", put: func(h *harness) {
			put(h, "cb2", "alice")
			h.sql(`update kiro_sign_ins set backend = 'cb'`)
		}},
		{name: "refused by its backend", put: func(h *harness) { put(h, "cb", "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fa, fb := newFake(nil, "cb", "_test/auth/token"), newFake(nil, "cb2", "_test/auth/token2")
			h := newHarness(t, fa, fb)
			h.close()
			tc.put(h)
			saved := h.sealedFor("cb")
			h.open()
			unusable := func(when string) {
				t.Helper()
				if st := h.v.Status("cb"); st.Kind != statusUnavailable || st.Reason != textUnreadable {
					t.Errorf("%s = %+v, want unavailable with %q", when, st, textUnreadable)
				}
				if got := h.sealedFor("cb"); got == "" || got != saved {
					t.Errorf("%s the saved credential changed", when)
				}
			}
			unusable("at the start")
			if err := h.v.SignOut("cb"); err != nil {
				t.Errorf("SignOut = %v", err)
			}
			unusable("after a sign-out")
			h.signIn(fb, approval{cred: credOf(t, h.account("bob"))})
			unusable("after another backend's sign-in")
			h.file.set(failNext(1))
			h.signIn(fa, approval{cred: credOf(t, h.account("alice"))})
			unusable("after a sign-in that was not saved")

			h.signIn(fa, approval{cred: credOf(t, h.account("alice"))})
			for _, v := range []*Vault{h.v, h.crashed()} {
				if st := v.Status("cb"); st.Kind != StatusSignedIn || emailOf(st) != "alice@example.com" {
					t.Errorf("after a sign-in = %+v, want alice", st)
				}
			}
		})
	}
}

// TestReload_TakesUpWhatOpensNow: a key file that is right again gives each saved sign-in back without a restart, tells who
// listens, and leaves one that somebody made meanwhile alone.
func TestReload_TakesUpWhatOpensNow(t *testing.T) {
	fa, fb := newFake(nil, "cb", "_test/auth/token"), newFake(nil, "cb2", "_test/auth/token2")
	h := newHarness(t, fa, fb)
	h.signIn(fa, approval{cred: credOf(t, h.account("alice"))})
	h.close()
	keys := h.keys
	h.keys = brokenKeys{}
	h.open()
	if err := h.v.Reload(t.Context()); err == nil || h.v.Status("cb").Kind != statusUnavailable {
		t.Fatalf("Reload without the key = %v, cb %+v; want its error and unavailable", err, h.v.Status("cb"))
	}
	changes := make(chan Change, 4)
	h.v.OnChange(func(c Change) { changes <- c })
	h.v.keys = keys
	if err := h.v.Reload(t.Context()); err != nil {
		t.Errorf("Reload = %v", err)
	}
	if got := emailOf(h.v.Status("cb")); got != "alice@example.com" {
		t.Errorf("cb = %q, want alice", got)
	}
	if st := h.v.Status("cb2"); st.Kind != StatusSignedOut {
		t.Errorf("cb2 = %+v, want signed_out: nothing is saved for it", st)
	}
	got := map[BackendID]StatusKind{}
	for range 2 {
		c := <-changes
		got[c.Backend] = c.To
	}
	if got["cb"] != StatusSignedIn || got["cb2"] != StatusSignedOut {
		t.Errorf("told %v", got)
	}
}

// A reload for one backend leaves the sign-in of another as the engine has it, whatever the file says meanwhile.
func TestReload_LeavesWhoeverIsSignedIn(t *testing.T) {
	fa, fb := newFake(nil, "cb", "_test/auth/token"), newFake(nil, "cb2", "_test/auth/token2")
	h := newHarness(t, fa, fb)
	h.signIn(fa, approval{cred: credOf(t, h.account("alice"))})
	h.sql(`update kiro_sign_ins set credential = 'x'`)
	h.reopen()
	h.signIn(fb, approval{cred: credOf(t, h.account("bob"))})
	h.sql(`update kiro_sign_ins set credential = 'x'`)
	if err := h.v.Reload(t.Context()); err != nil {
		t.Errorf("Reload over a value that never opens = %v, want no reason to do it again", err)
	}
	if st := h.v.Status("cb"); st.Kind != statusUnavailable {
		t.Errorf("cb = %+v, want unavailable", st)
	}
	if got := emailOf(h.v.Status("cb2")); got != "bob@example.com" {
		t.Errorf("cb2 = %q, want bob", got)
	}
}

// TestLoad_ARowWithNoCredentialIsSignedOut is the start after a restore, whose backup holds no secret.
func TestLoad_ARowWithNoCredentialIsSignedOut(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newHarness(t, fb)
	h.signIn(fb, approval{cred: credOf(t, h.account("alice"))})
	h.sql(`update kiro_sign_ins set credential = null`)
	h.reopen()
	if st := h.v.Status("cb"); st.Kind != StatusSignedOut {
		t.Errorf("Status = %+v, want signed_out", st)
	}
	h.signIn(fb, approval{cred: credOf(t, h.account("bob"))})
	if got := emailOf(h.crashed().Status("cb")); got != "bob@example.com" {
		t.Errorf("after the next sign-in a restart reads %q, want bob", got)
	}
}

// TestLoad_AStoreOrKeyThatCannotBeReadChangesNothing: every backend is unavailable, whether it was signed in or not, a
// sign-in fails, and once the store or the key is back the saved sign-in is there.
func TestLoad_AStoreOrKeyThatCannotBeReadChangesNothing(t *testing.T) {
	for name, damage := range map[string]func(h *harness){
		"store": func(h *harness) { h.file.set(func(f *faultFile) { f.shut = errFault }) },
		"key":   func(h *harness) { h.keys = brokenKeys{} },
	} {
		t.Run(name, func(t *testing.T) {
			fa, fb := newFake(nil, "cb", "_test/auth/token"), newFake(nil, "cb2", "_test/auth/token2")
			h := newHarness(t, fa, fb)
			h.signIn(fa, approval{cred: credOf(t, h.account("alice"))})
			h.close()
			keys := h.keys
			damage(h)
			h.open()
			shut, notSaved := textShut, textSaveFailed
			if name == "key" {
				shut, notSaved = textNoKey+errFault.Error(), textNoKeySave+errFault.Error()
			}
			if st := h.v.Status("cb"); st.Kind != statusUnavailable || st.Reason != shut {
				t.Errorf("cb = %+v, want unavailable with %q", st, shut)
			}
			st := h.signIn(fb, approval{cred: credOf(t, h.account("bob"))})
			if st.Kind != statusUnavailable || st.Reason != shut || st.SignIn.State != AttemptFailed || st.SignIn.Error != notSaved {
				t.Errorf("cb2 after a sign-in = %+v, want unavailable with %q and the attempt failed with %q", st, shut, notSaved)
			}
			h.close()
			h.file.set(func(f *faultFile) { f.shut = nil })
			h.keys = keys
			h.open()
			if got := emailOf(h.v.Status("cb")); got != "alice@example.com" {
				t.Errorf("cb once it can be read = %q, want alice", got)
			}
			if st := h.v.Status("cb2"); st.Kind != StatusSignedOut {
				t.Errorf("cb2 once it can be read = %+v, want signed_out", st)
			}
		})
	}
}

func TestLoad_ASignInOfABackendMarotteDoesNotHaveIsLeftAlone(t *testing.T) {
	fa, fb := newFake(nil, "cb", "_test/auth/token"), newFake(nil, "cb2", "_test/auth/token2")
	h := newHarness(t, fa, fb)
	h.signIn(fb, approval{cred: credOf(t, h.account("bob"))})
	both := h.backends
	h.backends = both[:1]
	h.reopen()
	h.signIn(fa, approval{cred: credOf(t, h.account("alice"))})
	if err := h.v.SignOut("cb"); err != nil {
		t.Fatal(err)
	}
	h.backends = both
	h.reopen()
	if got := emailOf(h.v.Status("cb2")); got != "bob@example.com" {
		t.Errorf("cb2 once marotte has it again = %q, want bob", got)
	}
}

func TestSave_TheCredentialIsNotReadableInTheFiles(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newHarness(t, fb)
	h.signIn(fb, approval{cred: credOf(t, h.account("alice"))})
	if err := h.v.SaveAPIKey(t.Context(), "cb", "hush-key"); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(filepath.Dir(t.TempDir()), "*", store.DirName, "marotte.db*"))
	if err != nil {
		t.Fatal(err)
	}
	var all []byte
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, data...)
	}
	if !bytes.Contains(all, []byte(h.sealedFor("cb"))) {
		t.Fatalf("Setup: the saved sign-in is not in %v", files)
	}
	for _, plain := range []string{"alice-token", `"account"`, "hush-key"} {
		if bytes.Contains(all, []byte(plain)) {
			t.Errorf("the files hold %q as it is", plain)
		}
	}
}

// TestPersist_EveryOutcomeIsPublishedAsSaved: until a sign-in, switch or sign-out has its verdict the vault shows the
// state before, and after it what a restart reads. A sign-out past its wait reports ErrInDoubt, and the save goes on.
func TestPersist_EveryOutcomeIsPublishedAsSaved(t *testing.T) {
	ops := []struct{ name, before, request string }{
		{name: "first_sign_in", request: "alice"},
		{name: "switch", before: "alice", request: "bob"},
		{name: "sign_out", before: "alice"},
	}
	outcomes := []struct {
		name    string
		heldFor time.Duration
		refused bool
	}{
		{name: "saved"},
		{name: "refused", refused: true},
		{name: "held", heldFor: verdictWait - time.Second},
		{name: "held_past_the_wait", heldFor: verdictWait + time.Second},
	}
	for _, op := range ops {
		for _, out := range outcomes {
			t.Run(op.name+"_"+out.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					fb := newFake(nil, "cb", "_test/auth/token")
					h := newRetryingHarness(t, fb)
					want := Attempt{ID: 1, State: AttemptSignedIn}
					if op.before != "" {
						h.signIn(fb, approval{cred: credOf(t, h.account(op.before))})
						want.ID = 2
					}
					seen := h.watch()
					release := func() {}
					if out.heldFor > 0 {
						_, release = h.file.hold(t)
					}
					if out.refused {
						h.file.set(failNext(1))
					}
					start := time.Now()
					var signedOut error
					var took time.Duration
					if op.request == "" {
						go func() { signedOut, took = h.v.SignOut("cb"), time.Since(start) }()
					} else {
						if _, err := h.v.StartSignIn(t.Context(), "cb", FlowParams{Flow: FlowDevice}); err != nil {
							t.Fatal(err)
						}
						fb.approvals <- approval{cred: credOf(t, h.account(op.request))}
					}
					if out.heldFor > 0 {
						time.Sleep(out.heldFor)
						synctest.Wait()
						st := h.v.Status("cb")
						if emailOf(st) != emailFor(op.before) || (op.request != "" && st.SignIn.State != AttemptPending) {
							t.Errorf("while held = %+v, want %q and a sign-in pending", st, emailFor(op.before))
						}
						release()
					}
					synctest.Wait()

					account, changes := op.request, 1
					if out.refused {
						account, changes = op.before, 0
						want.State, want.Error = AttemptFailed, textSaveFailed
					}
					switch {
					case op.request != "":
						if got := h.v.Status("cb").SignIn; !sameAttempt(got, want) {
							t.Errorf("attempt = %+v, want %+v", got, want)
						}
					case out.refused:
						if !errors.Is(signedOut, errNotSaved) || errors.Is(signedOut, ErrInDoubt) {
							t.Errorf("SignOut = %v, want errNotSaved alone", signedOut)
						}
					case out.heldFor > verdictWait:
						if !errors.Is(signedOut, ErrInDoubt) || took != verdictWait {
							t.Errorf("SignOut = %v after %v, want ErrInDoubt after %v", signedOut, took, verdictWait)
						}
					case signedOut != nil:
						t.Errorf("SignOut = %v, want nil", signedOut)
					}
					if got := emailOf(h.v.Status("cb")); got != emailFor(account) {
						t.Errorf("Status shows %q, want %q", got, emailFor(account))
					}
					if a, _ := h.answer("cb"); a.Account != account {
						t.Errorf("answered %q, want %q", a.Account, account)
					}
					if got := emailOf(h.crashed().Status("cb")); got != emailFor(account) {
						t.Errorf("a restart reads %q, want %q", got, emailFor(account))
					}
					if got := seen.list(); len(got) != changes {
						t.Errorf("changes = %+v, want %d", got, changes)
					}
				})
			})
		}
	}
}

// TestPersist_ASubmissionAfterADeadlineWaitsForTheHeldSave: a sign-out that gave up on a held save leaves that save the
// worker's, so a sign-in submitted next is saved after it, never beside it.
func TestPersist_ASubmissionAfterADeadlineWaitsForTheHeldSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fb := newFake(nil, "cb", "_test/auth/token")
		h := newRetryingHarness(t, fb)
		h.signIn(fb, approval{cred: credOf(t, h.account("alice"))})
		seen := h.watch()
		_, release := h.file.hold(t)
		if err := h.v.SignOut("cb"); !errors.Is(err, ErrInDoubt) {
			t.Fatalf("SignOut = %v, want ErrInDoubt", err)
		}
		if _, err := h.v.StartSignIn(t.Context(), "cb", FlowParams{Flow: FlowDevice}); err != nil {
			t.Fatal(err)
		}
		fb.approvals <- approval{cred: credOf(t, h.account("carol"))}
		synctest.Wait()
		if got := emailOf(h.v.Status("cb")); got != "alice@example.com" {
			t.Errorf("while held Status shows %q, want alice", got)
		}
		release()
		synctest.Wait()
		want := []Change{
			{Backend: "cb", From: StatusSignedIn, To: StatusSignedOut},
			{Backend: "cb", From: StatusSignedOut, To: StatusSignedIn},
		}
		if got := seen.list(); !slices.Equal(got, want) {
			t.Errorf("changes = %+v, want %+v", got, want)
		}
		if got := emailOf(h.crashed().Status("cb")); got != "carol@example.com" {
			t.Errorf("a restart reads %q, want carol", got)
		}
		if n := h.file.maxOverlap(); n != 1 {
			t.Errorf("at most %d saves ran at once, want 1", n)
		}
	})
}

// TestSignOut_BeforeTheSignInsTurnDropsIt: a sign-in approved while the worker is busy, then
// cancelled by a sign-out before its turn, is never saved or shown.
func TestSignOut_BeforeTheSignInsTurnDropsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fa, fb := newFake(nil, "cb", "_test/auth/token"), newFake(nil, "cb2", "_test/auth/token2")
		h := newRetryingHarness(t, fa, fb)
		seen := h.watch()
		entered, release := h.file.hold(t)
		if _, err := h.v.StartSignIn(t.Context(), "cb2", FlowParams{Flow: FlowDevice}); err != nil {
			t.Fatal(err)
		}
		fb.approvals <- approval{cred: credOf(t, h.account("bob"))}
		<-entered
		if _, err := h.v.StartSignIn(t.Context(), "cb", FlowParams{Flow: FlowDevice}); err != nil {
			t.Fatal(err)
		}
		fa.approvals <- approval{cred: credOf(t, h.account("alice"))}
		synctest.Wait()
		out := make(chan error, 1)
		go func() { out <- h.v.SignOut("cb") }()
		synctest.Wait()
		release()
		if err := <-out; err != nil {
			t.Errorf("SignOut = %v", err)
		}
		synctest.Wait()
		if st := h.v.Status("cb"); st.Kind != StatusSignedOut || st.SignIn.State != attemptCancelled {
			t.Errorf("cb = %+v, want signed out with the attempt cancelled", st)
		}
		want := []Change{{Backend: "cb2", From: StatusSignedOut, To: StatusSignedIn}}
		if got := seen.list(); !slices.Equal(got, want) {
			t.Errorf("changes = %+v, want only bob's %+v", got, want)
		}
		if n := h.file.saveCount(); n != 1 {
			t.Errorf("saves = %d, want bob's alone", n)
		}
	})
}

// TestPersist_AnIdleJobSharingARenewalsWakeStillSavesIt: the wake coalesces, so a renewal's nudge
// can be the one a sign-out with nothing to remove consumes. The renewal is installed here as renew
// leaves it when its nudge was dropped.
func TestPersist_AnIdleJobSharingARenewalsWakeStillSavesIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fa, fb := newFake(nil, "cb", "_test/auth/token"), newFake(nil, "cb2", "_test/auth/token2")
		h := newRetryingHarness(t, fa, fb)
		h.signIn(fa, approval{cred: credOf(t, h.account("alice"))})
		s := h.v.slots["cb"]
		rotated := h.account("alice")
		rotated.Token = "rotated"
		s.mu.Lock()
		renewed := &record{cred: credOf(t, rotated), gen: s.desired.gen}
		s.desired, s.effective, s.dirty = renewed, renewed, true
		s.mu.Unlock()
		if err := h.v.SignOut("cb2"); err != nil {
			t.Fatalf("SignOut = %v", err)
		}
		synctest.Wait()
		if h.anyDirty() {
			t.Error("the pass that took the sign-out did not save the renewal")
		}
		if got := h.savedToken("cb"); got != "rotated" {
			t.Errorf("a restart reads the token %q, want the renewal", got)
		}
	})
}

// TestPersist_AFailingBackendDoesNotStopAnothers: a pass goes over the backends in no fixed order, so only many passes
// show that none of them ends at the failure.
func TestPersist_AFailingBackendDoesNotStopAnothers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fa, fb := newFake(nil, "cb", "_test/auth/token"), newFake(nil, "cb2", "_test/auth/token2")
		h := newTimedHarness(t, time.Hour, verdictWait, fa, fb)
		for _, f := range []*fakeBackend{fa, fb} {
			h.signIn(f, approval{cred: credOf(t, staleAccount(h, "alice"))})
		}
		h.sql(`
create trigger refuse before update on kiro_sign_ins when new.backend = 'cb' begin select raise(abort, 'refused'); end`)
		h.mustAnswer("cb")
		for i := range 20 {
			token := fmt.Sprintf("token-%d", i)
			rotate(h, fb, token)
			h.clk.advance(time.Hour)
			h.mustAnswer("cb2")
			synctest.Wait()
			if got := h.savedToken("cb2"); got != token {
				t.Fatalf("a restart reads cb2's token %q, want %q", got, token)
			}
		}
		if got := h.savedToken("cb"); got != "alice-token" {
			t.Errorf("a restart reads cb's token %q, want the one from before its failed save", got)
		}
	})
}

// saveFailures is the count of failed sign-in saves of backend.
func saveFailures(t *testing.T, backend string) float64 {
	t.Helper()
	return testsupport.MetricValue(t, `marotte_signin_save_failures_total{backend="`+backend+`",reason="write_failed"}`)
}

func TestSignIn_AFailedSaveCountsOnce(t *testing.T) {
	rec := capture.Default(t)
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newHarness(t, fb)
	before := saveFailures(t, "cb")
	h.file.set(failNext(1))
	h.signIn(fb, approval{cred: credOf(t, h.account("alice"))})
	if got := saveFailures(t, "cb") - before; got != 1 {
		t.Errorf("signin_save_failures_total moved by %v, want 1", got)
	}
	if n := rec.CountLevel(slog.LevelError, "sign-in: the sign-in could not be saved"); n != 1 {
		t.Errorf("ERROR records of the failed save = %d, want 1", n)
	}
}

// TestSignOut_AfterShutdownIsNotSaved: no worker is left to save it, so it fails at once.
func TestSignOut_AfterShutdownIsNotSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fb := newFake(nil, "cb", "_test/auth/token")
		h := newRetryingHarness(t, fb)
		h.signIn(fb, approval{cred: credOf(t, h.account("alice"))})
		h.close()
		start := time.Now()
		if err := h.v.SignOut("cb"); !errors.Is(err, errNotSaved) {
			t.Errorf("SignOut = %v, want errNotSaved", err)
		}
		if took := time.Since(start); took != 0 {
			t.Errorf("SignOut took %v, want no wait", took)
		}
		if got := emailOf(h.crashed().Status("cb")); got != "alice@example.com" {
			t.Errorf("a restart reads %q, want alice", got)
		}
	})
}

// TestSaveLoop_AFailedSaveIsRetriedOnlyOnTheBackoff: at 1 s doubling to 60 s and never sooner.
func TestSaveLoop_AFailedSaveIsRetriedOnlyOnTheBackoff(t *testing.T) {
	edges := []time.Duration{
		0, 1 * time.Second, 3 * time.Second, 7 * time.Second, 15 * time.Second, 31 * time.Second,
		63 * time.Second, 123 * time.Second, 183 * time.Second, 243 * time.Second,
	}
	synctest.Test(t, func(t *testing.T) {
		fb := newFake(nil, "cb", "_test/auth/token")
		h := newRetryingHarness(t, fb)
		h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
		h.file.set(failNext(len(edges)))
		base := h.file.saveCount()
		h.mustAnswer("cb")
		synctest.Wait()
		start := time.Now()
		if got := h.file.saveCount() - base; got != 1 {
			t.Errorf("after the renewal: %d attempts, want 1", got)
		}
		for i, edge := range edges[1:] {
			at := start.Add(edge)
			time.Sleep(time.Until(at) - time.Millisecond)
			synctest.Wait()
			if got := h.file.saveCount() - base; got != i+1 {
				t.Errorf("just before %v: %d attempts, want %d", edge, got, i+1)
			}
			time.Sleep(time.Until(at))
			synctest.Wait()
			if got := h.file.saveCount() - base; got != i+2 {
				t.Errorf("at %v: %d attempts, want %d", edge, got, i+2)
			}
		}
	})
}

// TestSaveLoop_ARenewalThatChangesNothingLeavesTheBackoffAlone: while a save keeps failing, every
// ask renews again and fails transiently; those renewals change nothing on disk, so the save is
// still retried only at the backoff's edges, never at the ask rate.
func TestSaveLoop_ARenewalThatChangesNothingLeavesTheBackoffAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fb := newFake(nil, "cb", "_test/auth/token")
		h := newRetryingHarness(t, fb)
		h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
		rotate(h, fb, "rotated")
		h.file.set(failNext(1_000_000))
		base := h.file.saveCount()
		h.mustAnswer("cb")
		synctest.Wait()
		start := time.Now()
		h.clk.advance(56 * time.Minute)
		fb.setRefresh(func(context.Context, fakeCred) (fakeCred, error) { return fakeCred{}, errors.New("fault: unreachable") })
		for i, edge := range []time.Duration{time.Second, 3 * time.Second, 7 * time.Second} {
			time.Sleep(time.Until(start.Add(edge)) - 100*time.Millisecond)
			for range 5 {
				if a := h.mustAnswer("cb"); a.Token != "rotated" {
					t.Fatalf("answered %q, want the unrenewed token still served", a.Token)
				}
				synctest.Wait()
			}
			if got := h.file.saveCount() - base; got != i+1 {
				t.Errorf("before %v, after five asks: %d save attempts, want %d", edge, got, i+1)
			}
			time.Sleep(time.Until(start.Add(edge)))
			synctest.Wait()
			if got := h.file.saveCount() - base; got != i+2 {
				t.Errorf("at %v: %d save attempts, want %d", edge, got, i+2)
			}
		}
		if n := fb.refreshCount(); n < 16 {
			t.Errorf("refreshes = %d, want one per ask", n)
		}
	})
}

// rotate makes fb's refresh rotate the refresh token, standing in for a new "Token".
func rotate(h *harness, fb *fakeBackend, token string) {
	fb.setRefresh(func(_ context.Context, c fakeCred) (fakeCred, error) {
		c.Token = token
		c.Expiry = h.clk.now().Add(time.Hour)
		return c, nil
	})
}

// TestRefresh_ASaveFailureStillAnswersCountsAndRetries: each failed save of a renewal counts once, and the retry saves it.
func TestRefresh_ASaveFailureStillAnswersCountsAndRetries(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newHarness(t, fb)
	h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
	rotate(h, fb, "rotated")
	before := saveFailures(t, "cb")
	h.file.set(failNext(2))
	if a := h.mustAnswer("cb"); a.Token != "rotated" {
		t.Errorf("answered %q, want the renewal despite the failed save", a.Token)
	}
	if st := h.v.Status("cb"); st.Kind != StatusSignedIn {
		t.Errorf("Status = %v, want signed_in", st.Kind)
	}
	testsupport.Eventually(t, "the retry to save it", func() bool { return !h.anyDirty() })
	if got := saveFailures(t, "cb") - before; got != 2 {
		t.Errorf("signin_save_failures_total moved by %v, want 2, one for each failed save", got)
	}
	if got := h.savedToken("cb"); got != "rotated" {
		t.Errorf("a restart reads the token %q, want the renewal", got)
	}
}

// TestRefresh_TheLastSaveAtTheShutdownSavesARenewal: a renewal whose retry is still an hour away reaches the next start.
func TestRefresh_TheLastSaveAtTheShutdownSavesARenewal(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newTimedHarness(t, time.Hour, 5*time.Second, fb)
	h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
	rotate(h, fb, "rotated")
	h.file.set(failNext(1))
	h.mustAnswer("cb")
	testsupport.Eventually(t, "the renewal's save to fail", func() bool { return h.file.saveCount() == 2 })
	h.close()
	if got := h.savedToken("cb"); got != "rotated" {
		t.Errorf("a restart reads the token %q, want the renewal", got)
	}
}

// TestRefresh_ARenewalThatEndsAfterTheShutdownIsSaved: the provider has rotated the refresh token by then, so the next
// start needs the new one, whether the worker has made its last save or is still at it with the record of before.
func TestRefresh_ARenewalThatEndsAfterTheShutdownIsSaved(t *testing.T) {
	for _, tc := range []struct {
		name string
		held bool
	}{{name: "after the last save"}, {name: "during the last save", held: true}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fb := newFake(nil, "cb", "_test/auth/token")
				h := newTimedHarness(t, time.Hour, verdictWait, fb)
				h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
				release := func() {}
				if tc.held {
					h.file.set(failNext(1))
					h.mustAnswer("cb")
					synctest.Wait()
					h.clk.advance(time.Hour)
					_, release = h.file.hold(t)
				}
				provider := make(chan struct{})
				fb.setRefresh(func(_ context.Context, c fakeCred) (fakeCred, error) {
					<-provider
					c.Token, c.Expiry = "last", h.clk.now().Add(time.Hour)
					return c, nil
				})
				go h.v.Answer(t.Context(), h.v.Admit("cb"))
				synctest.Wait()
				h.cancel()
				synctest.Wait()
				close(provider)
				synctest.Wait()
				release()
				h.v.Wait()
				if got := h.savedToken("cb"); got != "last" {
					t.Errorf("a restart reads the token %q, want the last renewal's", got)
				}
			})
		})
	}
}

func TestRefresh_ANewerSignInStopsTheRetry(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newHarness(t, fb)
	h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
	h.file.set(failNext(1_000_000))
	h.mustAnswer("cb")
	testsupport.Eventually(t, "the retry to fail at least twice", func() bool { return h.file.saveCount() >= 3 })
	h.file.set(failNext(0))
	h.signIn(fb, approval{cred: credOf(t, h.account("bob"))})
	if h.anyDirty() {
		t.Error("the sign-in's save left the backend dirty, so the retry would save an older record")
	}
	h.reopen()
	if st := h.v.Status("cb"); st.Label.Email != "bob@example.com" {
		t.Errorf("after reopen = %+v, want bob", st)
	}
}

// TestRefresh_ARenewalDuringTheSaveOfTheOneBeforeIsStillSaved: the save under way took the older record, so it must not
// count as saving the newer one.
func TestRefresh_ARenewalDuringTheSaveOfTheOneBeforeIsStillSaved(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newHarness(t, fb)
	h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
	entered, release := h.file.hold(t)
	h.mustAnswer("cb")
	<-entered
	h.clk.advance(time.Hour)
	if a := h.mustAnswer("cb"); a.Token != "alice-token+r+r" {
		t.Errorf("answered %q, want the second renewal", a.Token)
	}
	release()
	testsupport.Eventually(t, "the second renewal to be saved", func() bool { return h.savedToken("cb") == "alice-token+r+r" })
}

func TestLapse_SaveFailureStillAnswersAccessDenied(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	h := newHarness(t, fb)
	h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
	fb.setRefresh(func(context.Context, fakeCred) (fakeCred, error) { return fakeCred{}, ErrRejected })
	h.file.set(failNext(1_000_000))
	if _, rerr := h.answer("cb"); rerr == nil || rerr.Message != "cb: rejected" {
		t.Errorf("answer = %v, want the rejected refusal", rerr)
	}
	if st := h.v.Status("cb"); st.Kind != StatusSignedOut {
		t.Errorf("Status = %v, want the lapse held in memory", st.Kind)
	}
}

func TestRefresh_PendingSwitchRenewsEffectiveInMemoryOnly(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	notLive(fb)
	h := newHarness(t, fb)
	h.signIn(fb, approval{cred: credOf(t, staleAccount(h, "alice"))})
	h.answer("cb")
	h.signIn(fb, approval{cred: credOf(t, h.account("bob"))})
	saves := h.file.saveCount()
	h.clk.advance(58 * time.Minute)
	if a := h.mustAnswer("cb"); a.Account != "alice" || a.Token != "alice-token+r+r" {
		t.Errorf("answered %+v, want alice's second renewal", a)
	}
	h.close()
	if got := h.file.saveCount(); got != saves {
		t.Errorf("saves = %d, want %d: a renewal of the pending switch's old account was saved", got, saves)
	}
	h.open()
	if st := h.v.Status("cb"); st.Label.Email != "bob@example.com" {
		t.Errorf("after reopen = %+v, want the desired record, bob", st)
	}
}
