package agent

import (
	"errors"
	"slices"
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

// kiro-cli exits on a flag it does not know; no setting may keep the chats down.
func TestACPArgs_FlagsTheEngineDoesNotStartWithAreLeftOutUntilTheyChange(t *testing.T) {
	set := testsupport.Settings(t, `{"acp_args": "--unknown"}`)
	rt, _, _ := newTestHub(t, WithSettings(set))
	t.Cleanup(func() { shutdownHub(t, rt) })
	o := rt.engine
	start := func(err error) []string {
		t.Helper()
		spec := rt.resolveEngine(t.Context(), "/k")
		if err != nil {
			o.startedBadly(&spec)
		}
		return spec.opts.ExtraArgs
	}
	bad := errors.New("exit status 2")
	if got := start(bad); len(got) != 1 {
		t.Fatalf("Setup: the first start has %v, want the flag", got)
	}
	if got := start(nil); len(got) != 0 {
		t.Errorf("the next start has %v, want no flag", got)
	}
	spec := rt.resolveEngine(t.Context(), "/k")
	if spec.fingerprint[reasonACPArgs] != "--unknown" {
		t.Error("the flags left out would ask for a restart each time")
	}
	testsupport.Set(t, set, `{"acp_args": "-v"}`)
	if got := start(nil); !slices.Equal(got, []string{"-v"}) {
		t.Errorf("after the change the start has %v, want the new flag", got)
	}
	testsupport.Set(t, set, `{"acp_args": "--unknown"}`)
	start(bad) // without the flag: it was not the reason
	if got := start(nil); len(got) != 1 {
		t.Errorf("once the start fails without the flag too, the next has %v, want it back", got)
	}
}

// An engine started with a key gets it by its environment alone, and another key is a reason to restart.
func TestAPIKey_TheNextEngineGetsItAndRestartsForIt(t *testing.T) {
	s := newHealthHub(t)
	pending := func() string {
		return s.h.resolveEngine(t.Context(), "/k").fingerprint[marotte.EngineReasonAPIKey]
	}
	if env := s.h.signin.env(); env != nil || pending() != "false" {
		t.Fatalf("with no key the engine gets %d variables, pending %s; want none", len(env), pending())
	}
	if err := s.vault.SaveAPIKey(t.Context(), gateBackendID, "test-key"); err != nil {
		t.Fatal(err)
	}
	if env := s.h.signin.env(); env != nil || pending() != "true" {
		t.Errorf("before the restart the engine gets %d variables, pending %s; want none and a restart", len(env), pending())
	}
	s.h.signin.engineSpawned()
	spec := s.h.resolveEngine(t.Context(), "/k")
	if !slices.Equal(spec.env, []string{"KIRO_API_KEY=test-key"}) || pending() != "false" {
		t.Errorf("the next engine gets %d variables, pending %s; want the key alone", len(spec.env), pending())
	}
	s.vault.KeepAPIKeyBack(func() bool { return true })
	if pending() != "true" {
		t.Error("an engine that runs on a key which has to wait for a yes goes on with it")
	}
	s.h.signin.engineSpawned()
	if s.h.signin.keyed() {
		t.Error("a key which has to wait for a yes signs the engine in")
	}
}
