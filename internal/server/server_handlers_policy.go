package server

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/go/httpserver/v2"
	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/workspace"
)

// Native Cedar policy endpoints: GET /api/permissions (the enforced view), POST
// /api/permissions/explain (a simulation, no consent prompt), POST /api/permissions/rules (a
// permissions.yaml write KAS hot-reloads). The writer is conservative: a new rule defaults to
// `ask`, only user and workspace scopes are writable, and widening needs an explicit confirm.

// handlePolicyView serves GET /api/permissions via _kiro/permissions/list on an observer
// session, with the load errors of that session's door, degrading to the editable files
// (Available=false, no load errors) when the engine does not answer.
func (s *Server) handlePolicyView(w http.ResponseWriter, r *http.Request) {
	// Gated here, not on the pattern (see ListenAndServe).
	if !httpreply.RequireMethod(w, r, http.MethodGet) {
		return
	}
	scope := r.URL.Query().Get("scope")
	profile, runProfile, saved := s.agent.SecurityProfileChoice(r.Context())
	view := marotte.PolicyView{
		WritableScopes: []string{policyfile.ScopeUser, policyfile.ScopeWorkspace},
		Profiles:       securityProfileCatalog(),
		Profile:        profile,
		RunProfile:     runProfile,
		ProfileSaved:   saved,
		LoadErrors:     []marotte.PolicyErrorItem{},
		Available:      true,
	}
	if s.policy != nil {
		rules, loadErrs, err := s.policy.PolicyListing(r.Context(), scope)
		if err == nil {
			if loadErrs != nil {
				view.LoadErrors = loadErrs
			}
			writePolicyView(w, &view, rules)
			return
		}
		slog.Warn("policy view: live list failed, falling back to file read", "error", logsafe.Field(err.Error()))
	}
	// Fallback: read the editable files directly so the editor works even
	// when the engine cannot answer (e.g. not signed in).
	view.Available = false
	writePolicyView(w, &view, s.policyRulesFromFiles(scope))
}

func writePolicyView(w http.ResponseWriter, view *marotte.PolicyView, rules []marotte.PolicyRule) {
	view.Rules = dedupePolicyRules(rules)
	for i := range view.Rules {
		r := &view.Rules[i]
		r.Editable = policyfile.Editable(r.Scope, r.Source, r.Effect)
	}
	view.Capabilities = pickerCapabilities(view.Rules)
	httpserver.WriteJSON(w, view)
}

// dedupePolicyRules drops rules identical in EVERY field, keeping first-arrival order:
// _kiro/permissions/list reports one rule several times. The key is the whole value, because
// scope and source legitimately separate two rows (one rule in two files is two files to edit).
// Done here because both the live and the file-fallback projections pass through.
func dedupePolicyRules(rules []marotte.PolicyRule) []marotte.PolicyRule {
	if len(rules) == 0 {
		// Preserve the empty-not-null contract the wire field carries.
		return []marotte.PolicyRule{}
	}
	out := make([]marotte.PolicyRule, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for _, r := range rules {
		key := policyRuleKey(&r)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, r)
	}
	if dropped := len(rules) - len(out); dropped > 0 {
		slog.Debug("policy view: dropped identical duplicate rules", "dropped", dropped, "kept", len(out))
	}
	return out
}

// policyRuleKey is a total, collision-free key over a rule's six fields: every element is
// length-prefixed, because a glob can contain any separator. Glob order is significant.
func policyRuleKey(r *marotte.PolicyRule) string {
	var b strings.Builder
	for _, s := range []string{r.Capability, r.Effect, r.Scope, r.Source} {
		fmt.Fprintf(&b, "%d:%s", len(s), s)
	}
	for _, list := range [][]string{r.Match, r.Exclude} {
		fmt.Fprintf(&b, "|%d|", len(list))
		for _, s := range list {
			fmt.Fprintf(&b, "%d:%s", len(s), s)
		}
	}
	return b.String()
}

// pickerCapabilities is what the capability dropdowns offer: marotte's suggested set UNION
// every capability the returned rules use, so a capability KAS gains becomes selectable with
// no release. Not a write filter. Sorted as one list; never empty, so the wire field is not null.
func pickerCapabilities(rules []marotte.PolicyRule) []string {
	suggested := policyfile.Capabilities()
	seen := make(map[string]struct{}, len(suggested)+len(rules))
	for _, c := range suggested {
		seen[c] = struct{}{}
	}
	for i := range rules {
		if c := rules[i].Capability; c != "" {
			seen[c] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// Used only as the no-bridge fallback for the view.
func (s *Server) policyRulesFromFiles(scope string) []marotte.PolicyRule {
	kiroHome, err := workspace.KiroHomeDir()
	if err != nil {
		return []marotte.PolicyRule{}
	}
	out := []marotte.PolicyRule{}
	for _, sc := range []string{policyfile.ScopeUser, policyfile.ScopeWorkspace} {
		if scope != "" && scope != sc {
			continue
		}
		path, perr := policyfile.PathFor(sc, policyfile.Roots{KiroHome: kiroHome, WorkDir: s.workDir})
		if perr != nil {
			continue
		}
		f, lerr := policyfile.Load(path)
		if lerr != nil || f == nil {
			continue
		}
		for _, ru := range f.Rules {
			out = append(out, marotte.PolicyRule{
				Capability: ru.Capability, Effect: ru.Effect,
				Match: ru.Match, Exclude: ru.Exclude,
				Scope: sc, Source: path,
			})
		}
	}
	return out
}

// handlePolicyExplain serves POST /api/permissions/explain: a pure simulation (KAS's
// evaluateSingleResource raises no consent prompt).
func (s *Server) handlePolicyExplain(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	if s.policy == nil {
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSON("policy explain unavailable"))
		return
	}
	var req marotte.PolicyExplainRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Capability == "" && req.ToolID == "" {
		httpreply.BadRequest(w, "capability or tool_id required")
		return
	}
	// KAS requires a resource for the shell capability, so refuse here with a clear reason.
	if req.Capability == capShell && strings.TrimSpace(req.Resource) == "" {
		httpreply.BadRequest(w, "the shell capability needs a resource, the command, to evaluate")
		return
	}
	res, err := s.policy.PolicyExplain(r.Context(), req)
	if err != nil {
		slog.Warn("policy explain failed", "error", logsafe.Field(err.Error()))
		httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("policy explain failed"))
		return
	}
	httpserver.WriteJSON(w, res)
}

// op is "add", "remove" or "update". An add's empty effect defaults to "ask". For remove and update
// the rule fields identify the EXISTING rule; a widening change needs confirm=true.
type policyRuleBody struct {
	Op         string   `json:"op"`
	Scope      string   `json:"scope"`
	Capability string   `json:"capability"`
	Effect     string   `json:"effect"`
	NewEffect  string   `json:"new_effect"`
	Match      []string `json:"match"`
	Exclude    []string `json:"exclude"`
	Confirm    bool     `json:"confirm"`
}

// capShell is the capability whose decisions are always resource-scoped.
const capShell = "shell"

// effectRank orders effects by strictness for the widening gate: moving a
// rule to a lower rank grants the agent more than it had.
var effectRank = map[string]int{
	policyfile.EffectDeny:     3,
	policyfile.EffectAsk:      2,
	policyfile.EffectEvaluate: 1,
	policyfile.EffectAllow:    0,
}

// ownerOnlyBody is the 403 envelope for a program's owner-only request, the shape /api/command's refusals carry.
type ownerOnlyBody struct {
	Error  string `json:"error"`
	Reason string `json:"reason"`
}

// refuseProgram answers 403 owner_only with msg and reports true when r came from a program rather than marotte's
// page (apicaller.Is).
func refuseProgram(w http.ResponseWriter, r *http.Request, msg string) bool {
	if !apicaller.Is(r) {
		return false
	}
	// The registered pattern, never the request path: the path is the caller's text.
	slog.Warn("request refused: owner-only route from a program", "method", r.Method, "route", r.Pattern)
	httpserver.WriteJSONStatus(w, http.StatusForbidden, ownerOnlyBody{Error: msg, Reason: apicaller.ReasonOwnerOnly})
	return true
}

// Writes the scope's permissions.yaml; KAS hot-reloads and emits _kiro/policy/changed → the
// permissions_changed SSE.
func (s *Server) handlePolicyRules(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	if refuseProgram(w, r, "permission rules are changed from marotte's page; a program cannot change them") {
		return
	}
	var body policyRuleBody
	if !decodeBody(w, r, &body) {
		return
	}
	if !policyfile.ValidScope(body.Scope) {
		httpreply.BadRequest(w, "scope must be user or workspace")
		return
	}
	kiroHome, err := workspace.KiroHomeDir()
	if err != nil {
		httpreply.InternalError(w, err)
		return
	}
	path, err := policyfile.PathFor(body.Scope, policyfile.Roots{KiroHome: kiroHome, WorkDir: s.workDir})
	if err != nil {
		httpreply.BadRequest(w, err.Error())
		return
	}
	switch body.Op {
	case "add":
		s.policyRuleAdd(w, r, &body, path)
	case "remove":
		policyRuleRemove(w, r, &body, path)
	case "update":
		policyRuleUpdate(w, r, &body, path)
	default:
		httpreply.BadRequest(w, "op must be add, remove, or update")
	}
}

func (*Server) policyRuleAdd(w http.ResponseWriter, r *http.Request, body *policyRuleBody, path string) {
	// Conservative default: a new rule with no explicit effect is `ask`, never `allow`.
	effect := cmp.Or(body.Effect, policyfile.EffectAsk)
	rule, err := policyfile.SanitizeRule(&policyfile.Rule{
		Capability: body.Capability, Effect: effect,
		Match: body.Match, Exclude: body.Exclude,
	})
	if err != nil {
		httpreply.BadRequest(w, err.Error())
		return
	}
	// marotte does not own the capability vocabulary, so an unrecognised name is written through
	// for KAS to judge; log it, since KAS skips such a rule with no server-side trace.
	if !slices.Contains(policyfile.Capabilities(), rule.Capability) {
		slog.Warn("writing a policy rule naming a capability marotte does not recognise; "+
			"kiro-cli decides whether it loads",
			"capability", logsafe.Field(rule.Capability), "effect", rule.Effect, "scope", body.Scope)
	}
	var present bool
	err = policyfile.Mutate(r.Context(), path, addRuleEdit(&rule, &present))
	if err != nil {
		writePolicyWriteError(w, err)
		return
	}
	if present {
		httpserver.OK(w) // idempotent: identical rule already present
		return
	}
	slog.Info("policy rule added", "scope", body.Scope, "capability", logsafe.Field(rule.Capability), "effect", rule.Effect)
	httpserver.OK(w)
}

func policyRuleRemove(w http.ResponseWriter, r *http.Request, body *policyRuleBody, path string) {
	if !policyfile.ValidEffect(body.Effect) {
		httpreply.BadRequest(w, "effect required to remove a rule")
		return
	}
	// Removing a deny widens access: require an explicit confirm.
	if body.Effect == policyfile.EffectDeny && !body.Confirm {
		httpserver.WriteJSONStatus(w, http.StatusConflict,
			httpreply.ErrorJSON("removing a deny rule widens access. Resend with confirm=true"))
		return
	}
	rule, err := policyfile.SanitizeRule(&policyfile.Rule{
		Capability: body.Capability, Effect: body.Effect,
		Match: body.Match, Exclude: body.Exclude,
	})
	if err != nil {
		httpreply.BadRequest(w, err.Error())
		return
	}
	var removed bool
	err = policyfile.Mutate(r.Context(), path, func(f *policyfile.File) (bool, error) {
		removed = f.Remove(&rule)
		return removed, nil
	})
	if err != nil {
		writePolicyWriteError(w, err)
		return
	}
	if !removed {
		httpserver.OK(w) // idempotent: rule already absent
		return
	}
	slog.Info("policy rule removed", "scope", body.Scope, "capability", logsafe.Field(rule.Capability), "effect", rule.Effect)
	httpserver.OK(w)
}

// A widening change requires confirm=true.
func policyRuleUpdate(w http.ResponseWriter, r *http.Request, body *policyRuleBody, path string) {
	if !policyfile.ValidEffect(body.Effect) {
		httpreply.BadRequest(w, "effect required to identify the rule")
		return
	}
	if !policyfile.ValidEffect(body.NewEffect) {
		httpreply.BadRequest(w, "new_effect must be allow, deny, ask, or evaluate")
		return
	}
	if effectRank[body.NewEffect] < effectRank[body.Effect] && !body.Confirm {
		httpserver.WriteJSONStatus(w, http.StatusConflict,
			httpreply.ErrorJSON("changing "+body.Effect+" to "+body.NewEffect+" widens access. Resend with confirm=true"))
		return
	}
	rule, err := policyfile.SanitizeRule(&policyfile.Rule{
		Capability: body.Capability, Effect: body.Effect,
		Match: body.Match, Exclude: body.Exclude,
	})
	if err != nil {
		httpreply.BadRequest(w, err.Error())
		return
	}
	var replayed bool
	err = policyfile.Mutate(r.Context(), path, updateRuleEdit(&rule, body.NewEffect, &replayed))
	if err != nil {
		writePolicyWriteError(w, err)
		return
	}
	if replayed {
		httpserver.OK(w)
		return
	}
	slog.Info("policy rule updated", "scope", body.Scope,
		"capability", logsafe.Field(rule.Capability), "effect", body.Effect, "new_effect", body.NewEffect)
	httpserver.OK(w)
}

// addRuleEdit is the add route's edit; present reports whether the attempt that ran last found the
// rule already there, so a discarded attempt leaves no trace in it.
func addRuleEdit(rule *policyfile.Rule, present *bool) func(*policyfile.File) (bool, error) {
	return func(f *policyfile.File) (bool, error) {
		changed, err := f.Upsert(rule)
		if err != nil {
			return false, policyRefusalError{err}
		}
		*present = !changed
		return changed, nil
	}
}

// updateRuleEdit is the update route's edit; replayed reports whether the attempt that ran last
// found the target state already there.
func updateRuleEdit(rule *policyfile.Rule, effect string, replayed *bool) func(*policyfile.File) (bool, error) {
	return func(f *policyfile.File) (bool, error) {
		*replayed = false
		if f.ReplaceEffect(rule, effect) {
			return true, nil
		}
		// Idempotent replay: the target state may already be on disk.
		target := *rule
		target.Effect = effect
		if f.Has(&target) {
			*replayed = true
			return false, nil
		}
		return false, errRuleNotFound
	}
}

var errRuleNotFound = errors.New("rule not found. Refresh the policy view")

// errPolicyBusy is the answer to policyfile.ErrBusy, shared by every route that writes a policy file.
const errPolicyBusy = "the permissions file kept changing while it was saved. Try again"

// policyRefusalError is a rule the file refuses to take (its rule cap), the caller's problem.
type policyRefusalError struct{ err error }

func (r policyRefusalError) Error() string { return r.err.Error() }
func (r policyRefusalError) Unwrap() error { return r.err }

// writePolicyWriteError answers a failed policyfile.Mutate of a rules route.
func writePolicyWriteError(w http.ResponseWriter, err error) {
	var refused policyRefusalError
	switch {
	case errors.Is(err, policyfile.ErrUnreadable):
		httpserver.WriteJSONStatus(w, http.StatusConflict,
			httpreply.ErrorJSON("existing policy file could not be parsed. Edit it manually"))
	case errors.Is(err, policyfile.ErrBusy):
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON(errPolicyBusy))
	case errors.As(err, &refused):
		httpreply.BadRequest(w, refused.Error())
	case errors.Is(err, errRuleNotFound):
		httpreply.NotFound(w, errRuleNotFound.Error())
	default:
		httpreply.InternalError(w, err)
	}
}
