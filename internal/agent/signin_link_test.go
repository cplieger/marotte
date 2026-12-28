package agent

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/filemode/filemodetest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
)

// signOutFixture is a ready runtime over a vault signed in to backend "test". answered says whether the engine was
// answered the account before the sign-out; signOut signs out and returns once the runtime's listener has returned.
func signOutFixture(t *testing.T, answered bool) (h *Runtime, src *fakeEngineSource, vault *signin.Vault, signOut func()) {
	t.Helper()
	vault = openVault(t, filemodetest.NewDisk(), &flowBackend{id: "test"})
	h, _ = reopenFixture(t, WithSignIn(vault, "test"))
	awaitBoot(h)
	src = fakeSourceOf(t, h)
	// Registered after the runtime's listener, so a delivery here means the runtime's has returned.
	delivered := make(chan struct{}, 2)
	vault.OnChange(func(signin.Change) { delivered <- struct{}{} })
	wait := func(what string) {
		t.Helper()
		select {
		case <-delivered:
		case <-time.After(5 * time.Second):
			t.Fatalf("Setup: no %s change delivered within 5s", what)
		}
	}
	if _, err := vault.StartSignIn(t.Context(), "test", signin.FlowParams{Flow: signin.FlowDevice}); err != nil {
		t.Fatalf("Setup: StartSignIn: %v", err)
	}
	wait("sign-in")
	if answered {
		if rerr := vault.Answer(t.Context(), vault.Admit("test")).Err; rerr != nil {
			t.Fatalf("Setup: the sign-in did not answer the engine: %v", rerr)
		}
	}
	return h, src, vault, func() {
		t.Helper()
		if err := vault.SignOut("test"); err != nil {
			t.Fatalf("SignOut: %v", err)
		}
		wait("sign-out")
	}
}

func TestSignOut_RestartsAQuiescentEngine(t *testing.T) {
	t.Parallel()
	h, src, vault, signOut := signOutFixture(t, true)
	signOut()
	assertOneRestart(t, h, src)
	if vault.SignOutPending("test") || h.engine.restartPending() {
		t.Errorf("after the restart: SignOutPending = %v, restart pending = %v; want neither on generation 2",
			vault.SignOutPending("test"), h.engine.restartPending())
	}
}

func TestSignOut_RestartWaitsForAnExecutingRun(t *testing.T) {
	t.Parallel()
	h, src, _, signOut := signOutFixture(t, true)
	executingLease(t, h, "wf_1")
	signOut()
	if st := h.engine.status(); !st.Restart.Pending || !slices.Equal(st.Restart.Reasons, []marotte.EngineReason{marotte.EngineReasonSignOut}) {
		t.Errorf("status = %+v, want a restart pending for sign_out alone", st.Restart)
	}
	assertNoRestart(t, src, "a run executes")
	h.runs.disarmDeadline(t.Context(), "wf_1")
	assertOneRestart(t, h, src)
}

func TestSignOut_NeverAnsweredEngineIsNotRestarted(t *testing.T) {
	t.Parallel()
	h, src, _, signOut := signOutFixture(t, false)
	signOut()
	assertNoRestart(t, src, "the engine was never answered the account")
	if h.engine.restartPending() {
		t.Errorf("restart pending for %v, want none for an engine holding no token", h.engine.status().Restart.Reasons)
	}
}

// hostCallbackNow admits method as the current engine generation's lane would.
func (rt *Runtime) hostCallbackNow(method string) (hostAnswer, bool) {
	_, gen := rt.engine.current()
	return rt.signin.hostCallback(gen, method)
}

// otherCallbackBackend declares its own host callback beside the engine's backend.
type otherCallbackBackend struct{ declBackend }

func (*otherCallbackBackend) Declaration() signin.Declaration {
	return signin.Declaration{Backend: "other", HostCallback: "_other/auth/token"}
}

// Only the engine backend's own host callback is the engine's: another backend's callback is not taken from the
// lane, and so is never answered from the engine backend's claim.
func TestHostCallback_AnotherBackendsCallbackIsNotTaken(t *testing.T) {
	t.Parallel()
	src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
	cs := newTestChatStore(t)
	vault := openVault(t, filemodetest.NewDisk(), &declBackend{callback: "_test/auth/token"}, &otherCallbackBackend{})
	h := newRuntimeOn(context.Background(), "/tmp/work", src, cs, WithSignIn(vault, "test"))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	awaitBoot(h)

	if _, ok := h.hostCallbackNow("_other/auth/token"); ok {
		t.Error("the engine lane takes another backend's host callback")
	}
	if _, ok := h.hostCallbackNow("_test/auth/token"); !ok {
		t.Error("the engine backend's own host callback is not taken")
	}
}

// A generation that holds no claim, none attached yet or one newer than the last claim, is answered as replaced and
// never from the vault.
func TestHostCallback_AGenerationWithNoClaimIsReplaced(t *testing.T) {
	t.Parallel()
	for name, attached := range map[string]bool{"no lane attached": false, "a newer generation": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGateRun(t, filemodetest.NewDisk())
			g.signIn(t)
			l := signinLink{vault: g.vault, backend: gateBackendID, asks: &signInAsks{}, claim: &laneClaim{}}
			if attached {
				l.engineAttached(1)
			}
			answer, ok := l.hostCallback(2, gateCallback)
			if !ok {
				t.Fatal("the backend's host callback is not taken")
			}
			if rep := answer(t.Context()); !rep.Replaced || rep.Result != nil {
				t.Errorf("answer = %+v, want replaced with no credential", rep)
			}
		})
	}
}
