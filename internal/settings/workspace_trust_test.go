package settings

import (
	"encoding/json"
	"slices"
	"testing"
)

// Trusted is kiro-cli's own default for an absent key; a present value that is neither is not known, so the engine
// does not read it as trusted.
func TestWorkspaceTrust_TrustedUnlessStoredUntrusted(t *testing.T) {
	for _, tc := range []struct {
		name, stored string
		want         string
		rejected     bool
	}{
		{"absent", `{}`, workspaceTrustTrusted, false},
		{"stored trusted", `{"workspace_trust":"trusted"}`, workspaceTrustTrusted, false},
		{"stored untrusted", `{"workspace_trust":"untrusted"}`, WorkspaceTrustUntrusted, false},
		{"a wrong type", `{"workspace_trust":true}`, workspaceTrustTrusted, true},
		{"an unknown value", `{"workspace_trust":"no"}`, workspaceTrustTrusted, true},
		{"null", `{"workspace_trust":null}`, workspaceTrustTrusted, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSettings(t, dir, []byte(tc.stored))
			d, _, _ := Read(t.Context(), dir)
			if got, known := WorkspaceTrustIn(d); got != tc.want || known == tc.rejected {
				t.Errorf("WorkspaceTrustIn(%s) = %q, known %v; want %q, known %v", tc.stored, got, known, tc.want, !tc.rejected)
			}
			var stored map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.stored), &stored); err != nil {
				t.Fatal(err)
			}
			eff, rejected := EffectiveFrom(stored)
			if eff.WorkspaceTrust != tc.want {
				t.Errorf("EffectiveFrom(%s).WorkspaceTrust = %q, want %q", tc.stored, eff.WorkspaceTrust, tc.want)
			}
			if got := slices.Contains(rejected, KeyWorkspaceTrust); got != tc.rejected {
				t.Errorf("EffectiveFrom(%s) rejected %v, want workspace_trust rejected %v", tc.stored, rejected, tc.rejected)
			}
		})
	}
	if got := EffectiveDefaults().WorkspaceTrust; got != workspaceTrustTrusted {
		t.Errorf("EffectiveDefaults().WorkspaceTrust = %q, want trusted: the client renders the select from it", got)
	}
}

func TestWorkspaceTrust_PatchRefusesOtherValues(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		wantErr bool
	}{
		{`"trusted"`, false},
		{`"untrusted"`, false},
		{`"maybe"`, true},
		{`""`, true},
		{`true`, true},
		{`null`, true},
	} {
		patch := map[string]json.RawMessage{KeyWorkspaceTrust: json.RawMessage(tc.raw)}
		if err := validateAgentPatch(patch); (err != nil) != tc.wantErr {
			t.Errorf("validateAgentPatch(workspace_trust: %s) = %v, want error %v", tc.raw, err, tc.wantErr)
		}
	}
	if _, ok := KnownKeys[KeyWorkspaceTrust]; !ok {
		t.Error("KnownKeys lacks workspace_trust, so PATCH refuses the key")
	}
}
