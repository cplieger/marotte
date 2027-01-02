package agent

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func TestACPArgs_TheFlagsOfTheSettingsReachTheEngine(t *testing.T) {
	for saved, want := range map[string][]string{`{}`: nil, `{"acp_args": "-v  --future x"}`: {"-v", "--future", "x"}} {
		rt, _, _ := newTestHub(t, WithSettings(testsupport.Settings(t, saved)))
		t.Cleanup(func() { shutdownHub(t, rt) })
		if got := rt.resolveEngine(t.Context(), "/k").opts.ExtraArgs; !slices.Equal(got, want) {
			t.Errorf("with %s the engine gets %v, want %v", saved, got, want)
		}
	}
}

// kiro-cli exits on a flag it does not know; no setting may keep the chats down. Each restart tries the flags once, so a
// start that failed for another reason does not cost them.
func TestACPArgs_AStartThatFailsLeavesTheFlagsOutOfTheNextAlone(t *testing.T) {
	set := testsupport.Settings(t, `{"acp_args": "--unknown"}`)
	cs := newTestChatStore(t)
	src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
	src.badFlag = "--unknown"
	rt := newRuntimeOn(context.Background(), "/tmp/work", src, cs, WithSettings(set))
	cs.wire(rt)
	t.Cleanup(func() { shutdownHub(t, rt) })
	starts := func() []string {
		src.mu.Lock()
		defer src.mu.Unlock()
		return slices.Clone(src.flags)
	}
	want := func(leftOut bool, what string, args ...string) {
		t.Helper()
		if !testsupport.Await(func() bool {
			st := rt.engine.status()
			return st.State == marotte.EngineReady && st.FlagsLeftOut == leftOut && slices.Equal(starts(), args)
		}) {
			t.Fatalf("%s: starts with %q, status %+v; want %q and left out %v", what, starts(), rt.engine.status(), args, leftOut)
		}
	}
	want(true, "a flag kiro-cli does not know", "--unknown", "")
	src.mu.Lock()
	src.badFlag = ""
	src.mu.Unlock()
	rec := httptest.NewRecorder()
	rt.handleEngineRestart(rec, nil)
	if rec.Code >= 300 {
		t.Fatalf("restart = %d %s", rec.Code, rec.Body)
	}
	want(false, "the next restart", "--unknown", "", "--unknown")
}

// A key saved while nothing runs restarts the engine by itself, which then gets the key by its environment alone.
func TestAPIKey_TheEngineRestartsForItAndGetsItByItsEnvironment(t *testing.T) {
	s := newHealthHub(t)
	wantEnv := func(want ...string) {
		t.Helper()
		if !testsupport.Await(func() bool {
			spec := s.h.resolveEngine(t.Context(), "/k")
			return slices.Equal(spec.env, want) && spec.fingerprint[marotte.EngineReasonAPIKey] == "false"
		}) {
			t.Errorf("the engine never ran with %d variables of the sign-in", len(want))
		}
	}
	wantEnv()
	if err := s.vault.SaveAPIKey(t.Context(), gateBackendID, "test-key"); err != nil {
		t.Fatal(err)
	}
	wantEnv("KIRO_API_KEY=test-key")
	first := s.h.signin.account()
	if err := s.vault.SaveAPIKey(t.Context(), gateBackendID, "test-key-2"); err != nil {
		t.Fatal(err)
	}
	wantEnv("KIRO_API_KEY=test-key-2")
	if second := s.h.signin.account(); !first.foreign(second) || strings.Contains(string(second), "test-key") {
		t.Errorf("under another key the account is %q after %q; want another one that does not name the key", second, first)
	}
	if !testsupport.Await(func() bool { return s.h.SignInHealth().State == marotte.SignInOK }) {
		t.Errorf("the sign-in reads %q with a key, want ok", s.h.SignInHealth().State)
	}
	if err := s.vault.SaveAPIKey(t.Context(), gateBackendID, ""); err != nil {
		t.Fatal(err)
	}
	wantEnv()
}
