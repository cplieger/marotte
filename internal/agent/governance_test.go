package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

func sampleGovernance() marotte.GovernanceStatePayload {
	return marotte.GovernanceStatePayload{
		Known:        true,
		IsEnterprise: false,
		Features: marotte.GovernanceFeatures{
			MCPEnabled:        true,
			WebToolsEnabled:   true,
			ContentCollection: true,
			AutonomousAgents:  true,
		},
	}
}

func TestGovernanceCache_SetGetWarm(t *testing.T) {
	t.Parallel()
	c := newGovernanceCache()
	if _, ok := c.get(); ok {
		t.Fatal("cold cache should report !ok")
	}
	select {
	case <-c.warm:
		t.Fatal("warm channel should be open on a cold cache")
	default:
	}

	c.setProfile(sampleGovernance(), false)
	c.markWarm()
	got, ok := c.get()
	if !ok || !got.Known || !got.Features.MCPEnabled {
		t.Fatalf("after set: got=%+v ok=%v", got, ok)
	}
	select {
	case <-c.warm:
	default:
		t.Fatal("warm channel should be closed after the first set")
	}

	// A second set must not panic (close-once) and must overwrite.
	c.setProfile(marotte.GovernanceStatePayload{Known: true}, false)
	c.markWarm()
	if got, _ := c.get(); got.Features.MCPEnabled {
		t.Error("second set did not overwrite the cached state")
	}
}

func TestGovernanceCache_AdminRulesResolveOnce(t *testing.T) {
	t.Parallel()
	c := newGovernanceCache()
	if c.adminPolicyKnown() {
		t.Fatal("cold cache reports the administrator rules known")
	}
	if ch := c.setAdminFailed(false); ch.adminResolved || c.adminPolicyKnown() {
		t.Error("a reload with no fatal error resolved the administrator rules; nothing was read")
	}
	if ch := c.setAdmin(reduceAdminRules(nil)); !ch.adminResolved || !c.adminPolicyKnown() {
		t.Errorf("the first rules read: adminResolved=%v known=%v, want both true", ch.adminResolved, c.adminPolicyKnown())
	}
	if ch := c.setAdmin(reduceAdminRules(nil)); ch.adminResolved {
		t.Error("a second rules read reported a first resolution")
	}

	failed := newGovernanceCache()
	if ch := failed.setAdminFailed(true); !ch.adminResolved || !failed.adminPolicyKnown() {
		t.Errorf("a fatal policy error: adminResolved=%v known=%v, want both true (it fails closed)", ch.adminResolved, failed.adminPolicyKnown())
	}
}

// The environment's opt-out locks telemetry before any profile arrives, so the first engine spawn already sends it off.
func TestGovernanceCache_EnvironmentLockIsInForceBeforeTheFirstProfile(t *testing.T) {
	t.Parallel()
	c := newGovernanceCache()
	c.setTelemetryOffVar("Q_DISABLE_TELEMETRY")
	want := marotte.GovernanceLock{
		Value: false, Source: marotte.LockSourceEnvironment, Reason: "Turned off by Q_DISABLE_TELEMETRY in Marotte's environment",
	}
	if got, ok := c.locks()[marotte.LockTelemetry]; !ok || got != want {
		t.Errorf("locks()[%s] = %+v (present %v), want %+v", marotte.LockTelemetry, got, ok, want)
	}
	if got, ok := c.peek().Locks[marotte.LockTelemetry]; !ok || got != want {
		t.Errorf("peek().Locks[%s] = %+v (present %v), want %+v", marotte.LockTelemetry, got, ok, want)
	}
	if _, ok := c.get(); ok {
		t.Error("get() answers ok with no profile; the governance payload is not warm yet")
	}
}

func TestHandleGovernance_ServesWarmCache(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	// Pre-seeded, so no bridge warm-up.
	reportAccount(t, h, sampleGovernance())

	rec := httptest.NewRecorder()
	h.config.handleGovernance(rec, httptest.NewRequest(http.MethodGet, "/api/governance", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var got marotte.GovernanceStatePayload
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if !got.Known {
		t.Error("served snapshot Known = false, want true")
	}
	if !got.Features.MCPEnabled || !got.Features.WebToolsEnabled {
		t.Errorf("served features = %+v", got.Features)
	}
}

// Every session door carries the governance profile; whichever lane it lands on, it is the server's copy.
func TestApplyGovernance_CachesTheProfileFromAnySession(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	raw := json.RawMessage(`{"sessionId":"s","isEnterprise":false,"disabledReason":"org policy",` +
		`"features":{"mcpEnabled":false,"webToolsEnabled":true,"usageAnalytics":false,` +
		`"contentCollection":true,"promptLogging":false,"codeReferenceTracker":false,` +
		`"autonomousAgents":true}}`)

	if p, inForce, ok := translate.DecodeGovernanceState(raw); ok {
		fakeSourceOf(t, h).account.set(p, inForce)
	}
	h.config.applyGovernance(raw)

	got, ok := h.config.governance.get()
	if !ok || !got.Known {
		t.Fatalf("cache not populated from the session's copy: %+v ok=%v", got, ok)
	}
	if got.Features.MCPEnabled {
		t.Error("mcp_enabled should be false (disabled by org)")
	}
	if got.DisabledReason != "org policy" {
		t.Errorf("disabled_reason = %q, want 'org policy'", got.DisabledReason)
	}

	// An invalid copy is ignored.
	h.config.applyGovernance(json.RawMessage("{"))
	if got2, _ := h.config.governance.get(); got2.DisabledReason != "org policy" {
		t.Error("an invalid copy clobbered the cache")
	}
}

// KAS reports the sandbox unavailable only while it requires one, so the block names the organization when its
// policy is in force and kiro-cli's own fail-closed requirement when the policy is unread or undecided.
func TestGovernanceCache_SandboxBlock(t *testing.T) {
	t.Parallel()
	profile := func(policyState string) marotte.GovernanceStatePayload {
		p := sampleGovernance()
		p.IsEnterprise = policyState == "in-force"
		return p
	}
	cases := []struct {
		name        string
		policyState string
		unavailable bool
		want        string
	}{
		{name: "in force and unavailable", policyState: "in-force", unavailable: true, want: marotte.SandboxBlockOrganization},
		{name: "policy unavailable and sandbox unavailable", policyState: "unavailable", unavailable: true, want: marotte.SandboxBlockUnreadable},
		{name: "undecided and unavailable", policyState: "undecided", unavailable: true, want: marotte.SandboxBlockUnreadable},
		{name: "in force and not unavailable", policyState: "in-force", unavailable: false, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newGovernanceCache()
			c.setProfile(profile(tc.policyState), tc.policyState == "in-force")
			ch := c.setSandboxUnavailable(tc.unavailable)
			if ch.next.SandboxBlock != tc.want {
				t.Errorf("SandboxBlock = %q, want %q", ch.next.SandboxBlock, tc.want)
			}
			body, err := json.Marshal(ch.next)
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(body, &keys); err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"policy_in_force", "PolicyInForce", "policyState"} {
				if _, ok := keys[k]; ok {
					t.Errorf("published JSON carries %s: %s", k, body)
				}
			}
		})
	}

	t.Run("clears when the sandbox stops being unavailable", func(t *testing.T) {
		t.Parallel()
		c := newGovernanceCache()
		c.setProfile(profile("in-force"), true)
		c.setSandboxUnavailable(true)
		ch := c.setSandboxUnavailable(false)
		if !ch.changed || ch.next.SandboxBlock != "" {
			t.Errorf("after disabled: changed=%v SandboxBlock=%q, want a change to empty", ch.changed, ch.next.SandboxBlock)
		}
	})

	t.Run("a policyState-only change publishes nothing", func(t *testing.T) {
		t.Parallel()
		c := newGovernanceCache()
		c.setProfile(profile("undecided"), false)
		if ch := c.setProfile(profile("undecided"), true); ch.changed {
			t.Errorf("policyState undecided to in-force with the sandbox available reported a change: %+v", ch.next)
		}
	})
}
