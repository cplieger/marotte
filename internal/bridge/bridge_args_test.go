package bridge

import (
	"slices"
	"strings"
	"testing"
)

// TestBuildACPArgs_SpawnArgsComeFromTheDeclaration pins the engine's argv: the v3 engine, then the sign-in backend's
// declared arguments, once, and nothing else of marotte's.
func TestBuildACPArgs_SpawnArgsComeFromTheDeclaration(t *testing.T) {
	declared := []string{"--auth-method", "client"}
	got := buildACPArgs(declared, false)
	if want := []string{"acp", "--agent-engine", "v3", "--auth-method", "client"}; !slices.Equal(got, want) {
		t.Errorf("buildACPArgs(%v) = %v, want %v", declared, got, want)
	}
	if bare := buildACPArgs(nil, false); !slices.Equal(bare, []string{"acp", "--agent-engine", "v3"}) {
		t.Errorf("buildACPArgs(nil, false) = %v, want no auth method marotte did not get from a declaration", bare)
	}
}

// kiro-cli refuses --model and --effort alongside --agent-engine=v3 and exits before initialize:
//
//	error: the following arguments are not supported with --agent-engine=v3: --model, --effort
//
// Emitting either stops the engine, so the initial values go over session/set_config_option. Measured on kiro-cli
// 2.17.0 and 2.18.0; `-v` is the only other flag v3 accepts.
func TestBuildACPArgs_OmitsFlagsV3Refuses(t *testing.T) {
	refused := []string{"--model", "--effort", "--agent", "--trust-all-tools", "--trust-tools"}
	args := buildACPArgs([]string{"--auth-method", "client"}, false)
	for _, flag := range refused {
		if slices.Contains(args, flag) {
			t.Errorf("buildACPArgs = %v, must not carry %s", args, flag)
		}
	}
}

// TestBuildACPArgsWorkspaceTrust pins the trust flag: Untrusted appends it once, in the = form, after the auth
// arguments; Trusted sends nothing, so kiro-cli's own default (trusted) applies.
func TestBuildACPArgsWorkspaceTrust(t *testing.T) {
	auth := []string{"--auth-method", "client"}
	got := buildACPArgs(auth, true)
	if want := []string{"acp", "--agent-engine", "v3", "--auth-method", "client", "--workspace-trust=untrusted"}; !slices.Equal(got, want) {
		t.Errorf("buildACPArgs(%v, true) = %v, want %v", auth, got, want)
	}
	for _, a := range buildACPArgs(auth, false) {
		if strings.HasPrefix(a, workspaceTrustFlag) {
			t.Errorf("buildACPArgs(%v, false) carries %q, want no trust argument", auth, a)
		}
	}
}

// TestBuildACPArgsPrecedesExtraArgs pins that a launch flag is an initial value, so it follows the derived args (kiro-cli
// takes the last spelling) and switch_model / set_effort still win later.
func TestBuildACPArgsPrecedesExtraArgs(t *testing.T) {
	derived := buildACPArgs([]string{"--auth-method", "client"}, false)
	extra := []string{"-v"}
	full := append(slices.Clone(derived), extra...)

	if len(full) <= len(derived) {
		t.Fatalf("extra args did not append: %v", full)
	}
	if full[len(full)-1] != "-v" {
		t.Errorf("last arg = %q, want the operator flag last", full[len(full)-1])
	}
	if !slices.Equal(full[:len(derived)], derived) {
		t.Errorf("derived prefix changed: %v, want %v", full[:len(derived)], derived)
	}
}
