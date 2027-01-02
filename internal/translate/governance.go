package translate

// _kiro/governance/state, pushed at session/new and session/load and on change. The state is
// account-global: the runtime caches it and owns the governance_state SSE, which adds the lock map.
// policyState is undecided, unavailable or in-force, and absent on an ungoverned account.

import (
	"encoding/json"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

type v3GovernanceState struct {
	Gateway        *v3GovernanceGateway `json:"gateway"`
	DisabledReason string               `json:"disabledReason"`
	PolicyState    string               `json:"policyState"`
	Features       v3GovernanceFeatures `json:"features"`
	IsEnterprise   bool                 `json:"isEnterprise"`
}

// v3GovernanceGateway mirrors KAS's governanceGateway(): url, enforcedDate and key are absent while disabled, blocked
// while a call could go out.
type v3GovernanceGateway struct {
	State        string `json:"state"`
	URL          string `json:"url"`
	EnforcedDate string `json:"enforcedDate"`
	Key          struct {
		UpdatedBy string `json:"updatedBy"`
		UpdatedAt string `json:"updatedAt"`
		Stored    bool   `json:"stored"`
	} `json:"key"`
	Blocked struct {
		ErrorType string `json:"errorType"`
	} `json:"blocked"`
}

// payload is nil unless a grace or enforced gateway names a URL.
func (g *v3GovernanceGateway) payload() *marotte.GovernanceGateway {
	if g == nil || g.URL == "" || (g.State != marotte.GatewayStateGrace && g.State != marotte.GatewayStateEnforced) {
		return nil
	}
	return &marotte.GovernanceGateway{
		State: g.State, URL: g.URL, EnforcedDate: g.EnforcedDate,
		KeyStored: g.Key.Stored, KeyUpdatedBy: g.Key.UpdatedBy, KeyUpdatedAt: g.Key.UpdatedAt,
		KeyRejected: rpcerr.GatewayKeyRejected(g.Blocked.ErrorType),
	}
}

// v3GovernanceFeatures mirrors KAS's GovernanceFeatures (getFeatures()).
type v3GovernanceFeatures struct {
	MCPEnabled           bool `json:"mcpEnabled"`
	WebToolsEnabled      bool `json:"webToolsEnabled"`
	UsageAnalytics       bool `json:"usageAnalytics"`
	ContentCollection    bool `json:"contentCollection"`
	PromptLogging        bool `json:"promptLogging"`
	CodeReferenceTracker bool `json:"codeReferenceTracker"`
	AutonomousAgents     bool `json:"autonomousAgents"`
}

// payload converts the wire shape into the domain payload with Known=true; SessionID is
// dropped (governance is account-global).
func (w v3GovernanceState) payload() marotte.GovernanceStatePayload {
	return marotte.GovernanceStatePayload{
		Known:          true,
		IsEnterprise:   w.IsEnterprise,
		DisabledReason: w.DisabledReason,
		Gateway:        w.Gateway.payload(),
		Features: marotte.GovernanceFeatures{
			MCPEnabled:           w.Features.MCPEnabled,
			WebToolsEnabled:      w.Features.WebToolsEnabled,
			UsageAnalytics:       w.Features.UsageAnalytics,
			ContentCollection:    w.Features.ContentCollection,
			PromptLogging:        w.Features.PromptLogging,
			CodeReferenceTracker: w.Features.CodeReferenceTracker,
			AutonomousAgents:     w.Features.AutonomousAgents,
		},
	}
}

// DecodeGovernanceState decodes a raw _kiro/governance/state params object into the domain
// payload, ok false on empty/invalid params. policyInForce is KAS's policyState reading in-force: the
// organization's policy is read and applies. Exported for the runtime's governance cache.
func DecodeGovernanceState(raw json.RawMessage) (p marotte.GovernanceStatePayload, policyInForce, ok bool) {
	if len(raw) == 0 {
		return marotte.GovernanceStatePayload{}, false, false
	}
	var w v3GovernanceState
	if err := json.Unmarshal(raw, &w); err != nil {
		return marotte.GovernanceStatePayload{}, false, false
	}
	return w.payload(), w.PolicyState == "in-force", true
}
