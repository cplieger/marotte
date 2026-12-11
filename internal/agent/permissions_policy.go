// The read-only native Cedar policy view (_kiro/permissions/list + explain) at GET /api/permissions,
// each on an observer pass whose door also reports the rules KAS skipped, and the sessionless
// presets/stores read behind the profile pill. Editing is a file write KAS hot-reloads (internal/policyfile).

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
)

// policyCallTimeout bounds one list or explain, its observer pass's door included.
const policyCallTimeout = 45 * time.Second

// presetStoresTimeout bounds the sessionless stores read, which KAS answers from a few file reads; the chat pill
// waits on it at every chat open.
const presetStoresTimeout = 10 * time.Second

// policyRaw issues a read-only, session-scoped _kiro/permissions/* request on an observer pass: KAS answers only for
// a resident session, and the pass carries the profile's current presets. It also returns the pass door's
// policy errors, so a reader gets both from one pass.
func (st *Settings) policyRaw(ctx context.Context, method string, extra map[string]any) (json.RawMessage, []marotte.PolicyErrorItem, error) {
	var raw json.RawMessage
	var loadErrs []marotte.PolicyErrorItem
	err := st.observe(ctx, func(ctx context.Context, s engineSession) error {
		var err error
		raw, err = observerCall(ctx, s, fmt.Sprintf("policy call %s", method), method, extra)
		loadErrs = s.PolicyErrors()
		return err
	})
	return raw, loadErrs, err
}

// PolicyList returns the native policy rules, optionally for one scope, via _kiro/permissions/list.
func (st *Settings) PolicyList(ctx context.Context, scope string) ([]marotte.PolicyRule, error) {
	rules, _, err := st.PolicyListing(ctx, scope)
	return rules, err
}

// PolicyListing is PolicyList plus the rules KAS reported skipping at the same pass's door; the
// rules are never nil.
func (st *Settings) PolicyListing(ctx context.Context, scope string) ([]marotte.PolicyRule, []marotte.PolicyErrorItem, error) {
	extra := map[string]any{}
	if scope != "" {
		extra["scope"] = scope
	}
	cctx, cancel := context.WithTimeout(ctx, policyCallTimeout)
	defer cancel()
	raw, loadErrs, err := st.policyRaw(cctx, methodV3PermissionsList, extra)
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		Rules []marotte.PolicyRule `json:"rules"`
	}
	if len(raw) == 0 {
		return []marotte.PolicyRule{}, loadErrs, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, nil, fmt.Errorf("parse permissions/list: %w", err)
	}
	if out.Rules == nil {
		out.Rules = []marotte.PolicyRule{}
	}
	return out.Rules, loadErrs, nil
}

// explainWire mirrors KAS's _kiro/permissions/explain reply.
type explainWire struct {
	Capability  string `json:"capability"`
	Resource    string `json:"resource"`
	Effect      string `json:"effect"`
	MatchedRule *struct {
		Capability string   `json:"capability"`
		Effect     string   `json:"effect"`
		Match      []string `json:"match"`
		Exclude    []string `json:"exclude"`
	} `json:"matchedRule"`
	Scope         string `json:"scope"`
	Source        string `json:"source"`
	IsExplicitAsk bool   `json:"isExplicitAsk"`
}

// PolicyExplain simulates a policy decision without executing or prompting (KAS
// evaluateSingleResource). Exactly one of Capability and ToolID; shell also needs a resource.
func (st *Settings) PolicyExplain(ctx context.Context, req marotte.PolicyExplainRequest) (*marotte.PolicyExplainResult, error) {
	extra := map[string]any{}
	switch {
	case req.Capability != "":
		extra["capability"] = req.Capability
	case req.ToolID != "":
		extra["toolId"] = req.ToolID
	default:
		return nil, errors.New("capability or tool_id required")
	}
	if req.Resource != "" {
		extra["resource"] = req.Resource
	}
	cctx, cancel := context.WithTimeout(ctx, policyCallTimeout)
	defer cancel()
	raw, _, err := st.policyRaw(cctx, methodV3PermissionsExplain, extra)
	if err != nil {
		return nil, err
	}
	return parseExplain(raw)
}

// explainMCPCall judges a call of one MCP tool in the chat's own session, so its grants and agent rules count. The
// key is capability mcp with resource <server>/<tool>, as KAS judges the model's MCP calls: KAS refuses a toolId
// for an MCP tool ("Cannot infer capability for unknown tool").
func explainMCPCall(ctx context.Context, c acpCaller, sid marotte.SessionID, server, tool string) (*marotte.PolicyExplainResult, error) {
	if sid == "" {
		return nil, errors.New("permissions/explain: no session")
	}
	cctx, cancel := context.WithTimeout(ctx, policyCallTimeout)
	defer cancel()
	resp, err := c.Call(cctx, methodV3PermissionsExplain, map[string]any{
		marotte.KeySessionID: sid, "capability": "mcp", "resource": server + "/" + tool,
	})
	if err != nil {
		return nil, fmt.Errorf("permissions/explain: %w", err)
	}
	if resp == nil {
		return nil, errors.New("permissions/explain: nil response")
	}
	return parseExplain(resp.Result)
}

func parseExplain(raw json.RawMessage) (*marotte.PolicyExplainResult, error) {
	var w explainWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("parse permissions/explain: %w", err)
	}
	res := &marotte.PolicyExplainResult{
		Capability:    w.Capability,
		Resource:      w.Resource,
		Effect:        w.Effect,
		IsExplicitAsk: w.IsExplicitAsk,
		Scope:         w.Scope,
		Source:        w.Source,
	}
	if w.MatchedRule != nil {
		res.MatchedRule = &marotte.PolicyRuleCore{
			Capability: w.MatchedRule.Capability,
			Match:      w.MatchedRule.Match,
			Exclude:    w.MatchedRule.Exclude,
			Effect:     w.MatchedRule.Effect,
		}
	}
	return res, nil
}

// PresetStores reads, with no session, which permission files a chat session reads (over the roots its door opens
// on) and the presets each references, via _kiro/permissions/presets/stores; the rows are never nil.
func (st *Settings) PresetStores(ctx context.Context) ([]policyfile.PresetStore, error) {
	cctx, cancel := st.engine.stallAware(ctx, presetStoresTimeout)
	defer cancel()
	raw, err := st.engine.presetStoresRaw(cctx, st.sessionRoots(ctx))
	if err != nil {
		return nil, err
	}
	var out struct {
		Stores []policyfile.PresetStore `json:"stores"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("parse permissions/presets/stores: %w", err)
	}
	if out.Stores == nil {
		out.Stores = []policyfile.PresetStore{}
	}
	return out.Stores, nil
}
