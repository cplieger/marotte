package translate

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// fullFeatures is the 7-flag governance feature set as it appears on the wire
// (verified live on a Builder-ID login).
func fullFeatures() map[string]any {
	return map[string]any{
		"mcpEnabled":           true,
		"webToolsEnabled":      true,
		"usageAnalytics":       false,
		"contentCollection":    true,
		"promptLogging":        false,
		"codeReferenceTracker": false,
		"autonomousAgents":     true,
	}
}

// DecodeGovernanceState maps the wire shape to the domain payload and rejects
// empty/invalid input.
func TestDecodeGovernanceState(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"sessionId":      "s",
		"isEnterprise":   true,
		"disabledReason": "org policy",
		"features":       fullFeatures(),
	})
	g, _, ok := DecodeGovernanceState(raw)
	if !ok {
		t.Fatal("DecodeGovernanceState returned !ok for valid input")
	}
	if !g.Known || !g.IsEnterprise || g.DisabledReason != "org policy" {
		t.Errorf("decoded = %+v", g)
	}
	if !g.Features.MCPEnabled || g.Features.PromptLogging {
		t.Errorf("features = %+v", g.Features)
	}

	if _, _, ok := DecodeGovernanceState(nil); ok {
		t.Error("empty params should decode to !ok")
	}
	if _, _, ok := DecodeGovernanceState([]byte("{")); ok {
		t.Error("malformed params should decode to !ok")
	}
}

func TestDecodeGovernanceState_Gateway(t *testing.T) {
	decode := func(t *testing.T, gateway map[string]any) *marotte.GovernanceGateway {
		t.Helper()
		g, _, ok := DecodeGovernanceState(mustJSON(t, map[string]any{
			"isEnterprise": true, "features": fullFeatures(), "gateway": gateway,
		}))
		if !ok {
			t.Fatal("DecodeGovernanceState returned !ok")
		}
		return g.Gateway
	}
	t.Run("grace with a date and an admin key", func(t *testing.T) {
		g := decode(t, map[string]any{
			"state": "grace", "url": "https://gw.example.com/v1", "enforcedDate": "2027-01-15",
			"key": map[string]any{"stored": true, "updatedBy": "admin", "updatedAt": "2026-12-01T10:00:00.000Z"},
		})
		want := marotte.GovernanceGateway{
			State: "grace", URL: "https://gw.example.com/v1", EnforcedDate: "2027-01-15",
			KeyStored: true, KeyUpdatedBy: "admin", KeyUpdatedAt: "2026-12-01T10:00:00.000Z",
		}
		if g == nil || *g != want {
			t.Errorf("gateway = %+v, want %+v", g, want)
		}
	})
	t.Run("enforced with no key", func(t *testing.T) {
		g := decode(t, map[string]any{"state": "enforced", "url": "https://gw.example.com", "key": map[string]any{"stored": false}})
		if g == nil || g.State != "enforced" || g.KeyStored || g.KeyUpdatedBy != "" {
			t.Errorf("gateway = %+v", g)
		}
	})
	t.Run("a stored key the gateway rejected", func(t *testing.T) {
		stored := map[string]any{"stored": true, "updatedBy": "user"}
		g := decode(t, map[string]any{
			"state": "enforced", "url": "https://gw.example.com", "key": stored,
			"blocked": map[string]any{"errorType": "GatewayKeyRejectedError"},
		})
		if g == nil || !g.KeyStored || !g.KeyRejected {
			t.Errorf("gateway = %+v, want a stored, rejected key", g)
		}
		if g = decode(t, map[string]any{"state": "enforced", "url": "https://gw.example.com", "key": stored}); g == nil || g.KeyRejected {
			t.Errorf("gateway = %+v, want no rejection once KAS reports none", g)
		}
	})
	t.Run("another block is no rejection", func(t *testing.T) {
		g := decode(t, map[string]any{
			"state": "enforced", "url": "https://gw.example.com", "key": map[string]any{"stored": false},
			"blocked": map[string]any{"errorType": "GatewayKeyMissingError"},
		})
		if g == nil || g.KeyRejected {
			t.Errorf("gateway = %+v, want no rejection for a missing key", g)
		}
	})
	t.Run("disabled is no gateway", func(t *testing.T) {
		if g := decode(t, map[string]any{"state": "disabled"}); g != nil {
			t.Errorf("gateway = %+v, want nil", g)
		}
	})
	t.Run("absent is no gateway", func(t *testing.T) {
		if g := decode(t, nil); g != nil {
			t.Errorf("gateway = %+v, want nil", g)
		}
	})
}

func TestDecodeGovernanceState_PolicyState(t *testing.T) {
	for _, state := range []string{"in-force", "unavailable", "undecided"} {
		t.Run(state, func(t *testing.T) {
			_, inForce, ok := DecodeGovernanceState(mustJSON(t, map[string]any{
				"isEnterprise": state == "in-force", "features": fullFeatures(), "policyState": state,
			}))
			if want := state == "in-force"; !ok || inForce != want {
				t.Errorf("policyInForce = %v (ok %v), want %v", inForce, ok, want)
			}
		})
	}
	t.Run("absent on an ungoverned account", func(t *testing.T) {
		_, inForce, ok := DecodeGovernanceState(mustJSON(t, map[string]any{"isEnterprise": false, "features": fullFeatures()}))
		if !ok || inForce {
			t.Errorf("policyInForce = %v (ok %v), want false", inForce, ok)
		}
	})
}
