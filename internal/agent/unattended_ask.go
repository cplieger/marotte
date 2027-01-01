package agent

// A permission ask as the Bot turn floor (bot_floor.go) reads it for an absent user: who asked for a person, what the
// ask is about, and the options it offers.

import (
	"cmp"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/core/urlform"
	"github.com/cplieger/marotte/internal/translate"
)

// unattendedApprovalBudget is how long an ask nobody watches waits before the floor answers it: 180s, as KiroCrew's
// `_BACKGROUND_APPROVAL_TIMEOUT_SECS`. Nonzero: the user may be watching.
const unattendedApprovalBudget = 180 * time.Second

// maxToolNameBytes bounds the tool name in the one-line log attribute.
const maxToolNameBytes = 128

// KAS's `_meta.kiro.askKind` values the floor names or refuses an ask by.
const (
	askKindTurnApproval   = "turn_approval"
	askKindSafetyOverride = "safety_override"
)

// turnApprovalName names a turn approval, which carries no tool name and titles itself "Review changes".
const turnApprovalName = "this turn's file changes"

// The two one-shot option kinds; the `_always` twins persist a rule.
const (
	optionKindAllowOnce  = "allow_once"
	optionKindRejectOnce = "reject_once"
)

// The log's `outcome` values.
const (
	outcomeRefused  = "refused"
	outcomeApproved = "approved"
)

// refusedAsk is who asked for the person an unattended refusal stood in for.
type refusedAsk int

const (
	askPolicy refusedAsk = iota
	askAdministrator
	// askUntrusted is any ask on an untrusted engine: an approved .kiro steering write loads in every later session,
	// so the mode keeps every approval with a person.
	askUntrusted
	askSafetyCheck
	askCloudFormation
	// askKiro is Kiro's own ask, which no allow rule or saved answer settles: an ask rule at Kiro's scope, or an
	// explicit ask no rule raised (a recursive delete above home or the workspace, a policy check that could not run
	// with no rule on that capability).
	askKiro
	// askUnreadable is an ask marotte could not read in full, a field that did not decode or a consent naming no ask
	// type it knows: the part it could not read may be the one naming a person.
	askUnreadable
)

// askerOf names who asked for a person, the organization first: no rule outranks one of its rules. The
// CloudFormation block comes before the trust arms, since no rule answers it under either trust. Kiro's own asks come
// after them: under an untrusted engine the trust mode's reason names the remedy. An ask marotte could not read in
// full comes last, after every reason it could still read. untrusted says the running engine was spawned with
// --workspace-trust=untrusted.
func askerOf(ask *kasAsk, delegated, untrusted bool) refusedAsk {
	k := &ask.Meta.Kiro
	c := &k.Consent
	switch {
	case translate.ManagedConsentScope(c.Scope):
		// KAS would count any allow_once as the administrator's consent.
		return askAdministrator
	case k.AskKind == askKindSafetyOverride:
		// The CloudFormation check's enforce mode holds a rule-breaking change behind this ask.
		return askCloudFormation
	case untrusted:
		return askUntrusted
	case c.Scope == translate.ConsentScopeKiro || c.raisedByNoRule():
		return askKiro
	case k.safetyCheckUncleared(delegated):
		// Kiro's safety check did not clear the call; approving it blind defeats the check.
		return askSafetyCheck
	case !ask.readable():
		return askUnreadable
	}
	return askPolicy
}

// refusal is why auto-approve must not answer a's ask, or empty for askPolicy, the one ask it may answer.
func (a refusedAsk) refusal() string {
	switch a {
	case askAdministrator:
		return "an administrator rule requires a person to approve"
	case askUntrusted:
		return "the agent engine is untrusted, so a person approves every request"
	case askSafetyCheck:
		return "Kiro's safety check handed the request to a person"
	case askCloudFormation:
		return "Kiro's CloudFormation check blocked the change"
	case askKiro:
		return "Kiro's own rules require a person to approve"
	case askUnreadable:
		return "the request has a field marotte could not read"
	case askPolicy:
	}
	return ""
}

// consentCapabilityShell is the consent capability whose resource is the command line.
const consentCapabilityShell = "shell"

// askName is what a request asks about: the tool that asked, and the consent subject a permission rule
// would have to cover. Both are defused for a one-line surface.
type askName struct {
	tool    string
	subject string
}

// credentialFreeSubject drops the userinfo, query and fragment of a subject that is an absolute URL, where
// a server URL or fetch target carries its token. A URL-shaped subject that does not parse is dropped whole, and one
// that may hide a password behind a "/", "?" or "#" reads "[url withheld]".
func credentialFreeSubject(s string) string {
	if urlform.Classify(s).HasHiddenUserInfo {
		return urlform.LogURL(s)
	}
	u, err := url.Parse(s)
	if err != nil {
		if strings.Contains(s, "://") {
			return ""
		}
		return s
	}
	// Re-serialising rewrites an untouched subject (a scheme's case, an escape), so only a stripped one is.
	if !u.IsAbs() || (u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "") {
		return s
	}
	u.User = nil
	u.RawQuery, u.ForceQuery = "", false
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// safeToolName defuses a wire name for a one-line surface: the model composes titles. Replacing rather than
// deleting keeps legitimate names byte-identical and makes bidi reversal visible.
func safeToolName(s string) string {
	return textsafe.SanitizeSingleLineBounded(s, maxToolNameBytes)
}

// kasAsk is a session/request_permission's params as the floor reads them, decoded once by decodeAsk.
type kasAsk struct {
	ToolCall struct {
		Title string `json:"title"`
		Kind  string `json:"kind"`
	} `json:"toolCall"`
	Options []struct {
		OptionID string `json:"optionId"`
		Kind     string `json:"kind"`
	} `json:"options"`
	Meta struct {
		Kiro kiroAsk `json:"kiro"`
	} `json:"_meta"`
	// whole reports that every field decoded. A field of the wrong type reads as empty and its siblings keep their
	// values, so one field's error takes no other field's refusal with it.
	whole bool
}

// kiroAsk is an ask's `_meta.kiro` block. The translator decodes the frame first and cancels an ask with a
// wrong-typed field it reads, toolId, askKind, trustClassifier and consent's scope, capability and resources among
// them; hookName, consent.askType and consent.matchedRule only the floor reads.
type kiroAsk struct {
	// ToolID is KAS's own tool id, always present on a tool approval.
	ToolID string `json:"toolId"`
	// HookName comes from a hook file on disk.
	HookName        displayText     `json:"hookName"`
	AskKind         string          `json:"askKind"`
	Consent         askConsent      `json:"consent"`
	TrustClassifier json.RawMessage `json:"trustClassifier"`
}

// displayText is a label the floor only shows: a value that is not a string reads as empty, so a malformed label
// never makes the ask unreadable.
type displayText string

func (d *displayText) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*d = displayText(s)
	}
	return nil
}

// askConsent is an ask's `_meta.kiro.consent`: who raised the ask, and what it is about.
type askConsent struct {
	// Scope is the policy scope whose rule asked; "" when none did.
	Scope       string       `json:"scope"`
	AskType     string       `json:"askType"`
	MatchedRule *consentRule `json:"matchedRule"`
	Capability  string       `json:"capability"`
	Resource    string       `json:"resource"`
	// TriggeringResource is the part of a compound command the ask is about; Resource is the whole command.
	TriggeringResource string `json:"triggeringResource"`
}

// consentRule is the rule KAS copies onto the consent of an explicit ask a rule raised, its effect included.
type consentRule struct {
	Effect string `json:"effect"`
}

// decodeAsk decodes params. Params that are not a JSON object decode nothing and are not whole.
func decodeAsk(params json.RawMessage) *kasAsk {
	a := &kasAsk{}
	a.whole = json.Unmarshal(params, a) == nil
	return a
}

// readable reports whether marotte read the ask in full: every field decoded, and a consent that names a capability
// names an ask type marotte knows, as KAS's every consent does.
func (a *kasAsk) readable() bool {
	c := &a.Meta.Kiro.Consent
	return a.whole && (c.Capability == "" || c.AskType == consentAskTypeExplicit || c.AskType == consentAskTypeImplicit)
}

// name is what the ask is about, machine-authored names first, the model's prose last. Best-effort: an unnamed
// request is still denied. A shell ask has no subject: its resource is the command line, which can carry a
// credential into the log. Nor has an ask that did not decode whole, whose capability may be
// the shell's.
func (a *kasAsk) name() askName {
	kiro := &a.Meta.Kiro
	var name askName
	if c := &kiro.Consent; a.whole && c.Capability != consentCapabilityShell {
		name.subject = safeToolName(credentialFreeSubject(cmp.Or(c.TriggeringResource, c.Resource)))
	}
	switch {
	case kiro.ToolID != "":
		name.tool = safeToolName(kiro.ToolID)
	case kiro.HookName != "":
		name.tool = safeToolName(string(kiro.HookName))
	case kiro.AskKind == askKindTurnApproval:
		name.tool = turnApprovalName
	case a.ToolCall.Title != "":
		name.tool = safeToolName(a.ToolCall.Title)
	default:
		name.tool = safeToolName(a.ToolCall.Kind)
	}
	return name
}

// explicit reports whether the ask is an explicit one: an ask rule's, or one KAS raises itself.
func (c *askConsent) explicit() bool { return c.AskType == consentAskTypeExplicit }

// raisedByNoRule reports whether KAS raised the explicit ask itself: KAS copies the rule that raised an explicit ask
// onto its consent, and that rule's effect is "ask".
func (c *askConsent) raisedByNoRule() bool {
	return c.explicit() && (c.MatchedRule == nil || c.MatchedRule.Effect != ruleEffectAsk)
}

// ruleEffectAsk is the effect of the permission rule that raises an explicit ask.
const ruleEffectAsk = "ask"

// The `_meta.kiro.consent` values that keep an ask out of Kiro's safety check: an explicit ask, and a workflow
// ask, which KAS answers before any classifier call. consentAskTypeImplicit is the other ask type KAS sends.
const (
	consentAskTypeExplicit    = "explicit"
	consentAskTypeImplicit    = "implicit"
	consentCapabilityWorkflow = "workflow"
)

// safetyCheckUncleared reports whether Kiro's safety check was responsible for the ask and did not clear it. A
// trustClassifier stamp says so, and from kiro-cli 3.10.3 KAS stamps every verdict that hands a call to a person
// (a failed, timed-out or abstaining check, a tripped breaker, an oversized action) but a sensitive or unresolved
// path exclusion and a block with no rule to name: under a delegated session those reach a person as a plain
// implicit tool ask.
func (k *kiroAsk) safetyCheckUncleared(delegated bool) bool {
	if len(k.TrustClassifier) > 0 && string(k.TrustClassifier) != jsonNull {
		return true
	}
	return delegated && k.ToolID != "" &&
		k.Consent.AskType != consentAskTypeExplicit && k.Consent.Capability != consentCapabilityWorkflow
}

// planApproval reports whether the ask is a workflow plan's approval.
func (k *kiroAsk) planApproval() bool { return k.ToolID == translate.ToolIDUpdateWorkflow }

// optionID picks the advertised option of one exact kind: a prefix would reach the `_always` kinds, which persist
// a standing rule. An option whose id did not decode is never picked.
func (a *kasAsk) optionID(kind string) string {
	for _, o := range a.Options {
		if o.Kind == kind && o.OptionID != "" {
			return o.OptionID
		}
	}
	return ""
}
