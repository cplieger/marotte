package agent

// The unattended floor: a scheduled or triggered run's permission request has nobody to answer, so it is refused
// on a short budget rather than parking the run (and, through the single-run rule, its whole recipe), and a
// pause nobody resumes ends the run on the same budget. Unattended leases only. Deny by default;
// `scheduled_auto_approve` opts in for both origins.

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/translate"
)

// unattendedApprovalBudget is how long an ask nobody watches waits before a floor answers it: 180s, as KiroCrew's
// `_BACKGROUND_APPROVAL_TIMEOUT_SECS`. Nonzero: the user may be watching.
const unattendedApprovalBudget = 180 * time.Second

// maxToolNameBytes bounds the tool name in the log attribute and the schedule row, both one-line and persisted on every fire.
const maxToolNameBytes = 128

// unattendedRejectionReason is the run floor's deny note: it asks the step's agent for a reroute, not a retry.
const unattendedRejectionReason = "This run started with no one watching it, " +
	"so the permission was refused automatically. " + refusedAskNext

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

const logMsgUnattendedPermission = "unattended permission answered with no user present"

// The log's `outcome` values.
const (
	outcomeRefused  = "refused"
	outcomeApproved = "approved"
)

const logMsgRunOverran = "scheduled run still going when its next slot came due; cancelling"

// reasonOverran is the schedule row's failure text, written for the person: what happened and what to do.
const reasonOverran = "still running when its next slot came due, so it was cancelled. " +
	"Give the schedule a longer interval, or make the workflow finish inside it"

// reasonStalled is the row's text for the idle window (cancelExpired).
var reasonStalled = "made no progress and had no live shell for " +
	strconv.Itoa(int(runIdleWindow.Minutes())) + " minutes, so it was cancelled. " +
	"Open the run to see the step it stopped in"

// reasonSilent is the row's text for a parentless run whose open step turn sent nothing past runSilenceBound.
var reasonSilent = "had a step that sent nothing for " +
	strconv.Itoa(int(runSilenceBound.Minutes())) + " minutes, so it was cancelled. " +
	"Open the run to see the step it stopped in"

// reasonCancelRefused is the row's text once retryTermination gives up on a stop marotte decided.
var reasonCancelRefused = "reached a limit that stops it, but kiro-cli refused the cancel " +
	strconv.Itoa(1+maxCancelRetries) + " times, so it may still be running. Cancel it from its run page"

const logMsgRunPausedUnattended = "scheduled run paused with nobody to resume it; cancelling"

// The row's text for endUnattended, by the pause it found and what it waited out.
var (
	pauseBudgetText   = strconv.Itoa(int(unattendedApprovalBudget.Minutes())) + " minutes"
	reasonPausedFault = "paused on a fault that marotte's automatic resumes did not clear within " + pauseBudgetText +
		", so it was cancelled. Open the run to see the step it paused in"
	reasonHealsSpent = "paused on a fault again after each of marotte's " + strconv.Itoa(maxAutoHeals) +
		" automatic resumes, so it was cancelled. Open the run to see the step it paused in"
)

// reasonPausedOther is the row's text for any other pause (seenOtherPause), quoting KAS's pause reason: only it says
// which pause this was, a step's question, a repeat's limit or a fault KAS does not class as transient.
func reasonPausedOther(pauseReason string) string {
	quoted := ""
	if r := launchrule.ReasonText(pauseReason); r != "" {
		quoted = " (" + r + ")"
	}
	return "paused with nobody watching" + quoted + ", so it was cancelled after " + pauseBudgetText +
		". Open the run to see the step it paused in"
}

// permissionWithUnattendedFloor wraps the permission handler: the request reaches the client unchanged, plus
// a deadline after which marotte answers.
func (rs *Runs) permissionWithUnattendedFloor(inner askHandler) askHandler {
	return func(ctx context.Context, chatID marotte.ChatID, origin translate.AskOrigin, msg *marotte.RPCResponse) {
		inner(ctx, chatID, origin, msg)

		// The lease's mark, so the floor survives a restart. The key yields "" for anything but a `run:` chat id.
		l, held := rs.lease(marotte.RunHostWorkflowID(chatID))
		if !held || !l.Unattended || msg.ID == nil {
			return
		}
		// A lease with no recorded presets cannot show the safety check was off, so it counts as delegated.
		delegated := l.Host == nil || policyfile.DelegatesToSafetyCheck(l.Host.Presets)
		acpID, params := *msg.ID, msg.Params
		// A timer parks no goroutine and is a no-op once answered: both paths claim from the tracker.
		rs.lifecycle.afterUnlessDraining(rs.unattendedAskBudget, func() {
			rs.answerUnattended(chatID, origin, acpID, &l, delegated, params)
		})
	}
}

// answerUnattended settles a still-pending request of l's unattended run for an absent user: refuse, or approve when
// opted in. delegated says the run's session hands unsettled requests to Kiro's safety check.
func (rs *Runs) answerUnattended(
	chatID marotte.ChatID, origin acpResponder, acpID int64, l *runlease.Lease, delegated bool, msgParams json.RawMessage,
) {
	run := ruleRun(l)
	ctx, cancel := rs.lifecycle.derivedContext()
	defer cancel()

	approve := scheduledAutoApprove(ctx, rs.lifecycle.configDir)
	// The claim decides the race with a human on the page; losing it, or the bridge ending first, gives
	// up. Claimed by the bridge and its own id: a successor reuses ids from zero. The decision follows it, so an ask
	// already answered logs no refusal.
	reply, ok := rs.perms.TakePendingPermOn(origin, acpID, marotte.SettledByUnattended)
	if !ok {
		return
	}
	a := decideUnattended(chatID, msgParams, approve, delegated, rs.engine.untrustedNow(), unattendedRejectionReason)
	name := a.name
	if a.notice != "" {
		rs.steerRefusalNotice(ctx, chatID, msgParams, a.notice)
	}
	switch answered, err := reply.Respond(ctx, a.outcome); answered {
	case command.AnswerDelivered:
	case command.AnswerWithdrawn:
		// The ask settled first, so no answer reached the run to report or explain.
		return
	default:
		slog.Error("unattended permission answer failed", "chat_id", chatID, "error", err)
		return
	}
	// One message for both answers, the outcome a field, so one search finds every answer given with nobody there.
	slog.Warn(logMsgUnattendedPermission,
		"outcome", a.verb, "chat_id", chatID, "tool", name.tool, "subject", name.subject,
		"budget", unattendedApprovalBudget, "schedule_id", run.ScheduleID, "rule_id", run.RuleID)
	if a.verb == outcomeApproved {
		// An approval is not a failure.
		obs.UnattendedApproved(string(l.Origin))
		return
	}

	countUnattendedFailure(l, obs.RunNeedsApproval)
	// Surface it on the schedule row, or the run fails silently every night.
	reason := unattendedRefusalReason(name.label(), a.asker)
	rs.recordScheduleOutcome(ctx, run, launchrule.Outcome{Status: launchrule.StatusFailed, Reason: reason})
}

// countUnattendedFailure counts the failure of l's run under reason, one of obs's Run reasons; a run someone launched
// and watches counts nothing.
func countUnattendedFailure(l *runlease.Lease, reason string) {
	if l.Unattended {
		obs.UnattendedRunFailed(string(l.Origin), reason)
	}
}

// refusedAsk is who asked for the person an unattended refusal stood in for.
type refusedAsk int

const (
	askPolicy refusedAsk = iota
	askAdministrator
	// askUntrustedEngine is an explicit ask (an ask rule's, KAS's injected ones included, or one of KAS's fixed asks),
	// which no allow rule outranks;
	// askUntrustedDefault is a default ask, which an allow rule settles.
	askUntrustedEngine
	askUntrustedDefault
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
	case untrusted && c.explicit():
		// Every ask KAS adds there is an explicit ask (an ask rule's, or one of KAS's fixed asks), and an approved .kiro
		// steering write loads in every later session, so the mode keeps every approval with a person.
		return askUntrustedEngine
	case untrusted:
		return askUntrustedDefault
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
	case askUntrustedEngine, askUntrustedDefault:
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

// unattendedRefusalReason is the schedule row's reason for a refused ask on label (empty when the ask names
// nothing).
// An organization's or Kiro's own ask gets no rule remedy: no workspace or user rule outranks either, and no rule
// answers a CloudFormation block or an ask rule's ask.
func unattendedRefusalReason(label string, asker refusedAsk) string {
	named := func(blank string) string {
		if label == "" {
			return blank
		}
		return label
	}
	const ruleRemedy = "Approve it in a chat, or add a permission rule to allow it"
	switch asker {
	case askAdministrator:
		return "your organization requires a person to approve " + named("this") + ", and nobody was watching"
	case askUntrustedEngine:
		return untrustedEngineLead + named("this request") + " needs a person to approve it, and nobody was watching. Approve it in a chat"
	case askUntrustedDefault:
		return untrustedEngineLead + named("this request") + " needs a person to approve it, and nobody was watching. " + ruleRemedy
	case askSafetyCheck:
		return "Kiro's safety check asked a person to approve " + named("a request") + " with nobody watching. " + ruleRemedy
	case askCloudFormation:
		return "Kiro's CloudFormation check blocked a change that breaks one of your account's safety rules, and nobody was watching. Make the change in a chat to decide"
	case askKiro:
		return "Kiro requires a person to approve " + named("this") + ", and nobody was watching. Approve it in a chat"
	case askUnreadable:
		// No rule is shown to help: the part marotte could not read may be the one a rule would match.
		return "needed approval for " + named("a request") + " that marotte could not read in full, with nobody watching. Approve it in a chat"
	case askPolicy:
	}
	if label == "" {
		return "needed an approval with nobody watching. Add a permission rule to allow it"
	}
	return "needed approval for " + label + " with nobody watching. Add a permission rule to allow it"
}

// untrustedEngineLead opens a schedule row's reason that the engine's trust mode caused.
const untrustedEngineLead = "the agent engine is untrusted (Settings → Workspace trust), so "

// watchUnattendedPause ends a scheduled run Runs.unattendedPauseBudget after this pause, unless an arm since resumed
// it.
func (rs *Runs) watchUnattendedPause(workflowID string) {
	l, held := rs.lease(workflowID)
	if !held || !l.Unattended {
		return
	}
	seq := rs.lastArmSeq(workflowID)
	rs.lifecycle.afterUnlessDraining(rs.unattendedPauseBudget, func() {
		if rs.lastArmSeq(workflowID) != seq {
			return
		}
		ctx, cancel := rs.lifecycle.derivedContext()
		defer cancel()
		if _, err := rs.transition(ctx, workflowID, &runRequest{want: pauseExpiry}); err != nil {
			slog.Error("could not end a scheduled run paused with nobody to resume it; retrying, and its next slot ends it if every retry fails",
				"workflow_id", workflowID, "error", err)
		}
	})
}

// endUnattended ends a scheduled run whose pause r found nobody resuming, under the run's resume lock. req is what
// found it, the pause budget's expiry or a heal past its budget, and a refused cancel's retry sends it again unless
// the run was armed since. A fault's pause is left while the gate is closed, since the gate's release resumes the
// heal it held.
func (rs *Runs) endUnattended(ctx context.Context, workflowID string, req *runRequest, r *pauseRead) error {
	seq := rs.lastArmSeq(workflowID)
	l, held := rs.lease(workflowID)
	if !held || !l.Unattended {
		return nil
	}
	fault := r.seen != seenOtherPause
	if fault && !rs.gateOpen() {
		return nil
	}
	if !rs.claimTermination(workflowID) {
		return nil
	}
	reason, waitedKey, waited := reasonPausedFault, "budget", any(rs.unattendedPauseBudget)
	switch {
	case req.want == healResume:
		reason, waitedKey, waited = reasonHealsSpent, "heals", maxAutoHeals
	case !fault:
		reason = reasonPausedOther(r.res.State.PauseReason)
	}
	slog.Error(logMsgRunPausedUnattended, "workflow_id", workflowID, "origin", string(l.Origin),
		"schedule_id", l.ScheduleID, "rule_id", l.RuleID, "recipe", l.Recipe, "fault", fault, "pause_reason", scrubLog(r.res.State.PauseReason), waitedKey, waited)
	// The retry is this pause's alone: a pause after an arm (a resume) has its own watch or heal.
	again := func(ctx context.Context) error {
		if rs.lastArmSeq(workflowID) != seq {
			return nil
		}
		_, err := rs.transition(ctx, workflowID, &runRequest{want: req.want, chatID: req.chatID})
		return err
	}
	if err := rs.finishTermination(ctx, workflowID, runEndUnattended, runStop{}, again); err != nil {
		return err
	}
	countUnattendedFailure(&l, obs.RunPaused)
	// Overwrites the cancel's own ending, which may land first and names no pause.
	rs.recordScheduleOutcome(ctx, ruleRun(&l), launchrule.Outcome{Status: launchrule.StatusFailed, Reason: reason})
	return nil
}

// consentCapabilityShell is the consent capability whose resource is the command line.
const consentCapabilityShell = "shell"

// askName is what a request asks about: the tool that asked, and the consent subject a permission rule
// would have to cover. Both are defused for a one-line surface.
type askName struct {
	tool    string
	subject string
}

// label is the schedule row's name for the ask: "tool (subject)", or whichever of the two is set.
func (n askName) label() string {
	switch {
	case n.subject == "" || n.subject == n.tool:
		return n.tool
	case n.tool == "":
		return n.subject
	}
	return n.tool + " (" + n.subject + ")"
}

// credentialFreeSubject drops the userinfo, query and fragment of a subject that is an absolute URL, where
// a server URL or fetch target carries its token. A URL-shaped subject that does not parse is dropped whole.
func credentialFreeSubject(s string) string {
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

// kasAsk is a session/request_permission's params as both unattended floors read them, decoded once by decodeAsk.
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
// them; hookName, consent.askType and consent.matchedRule only the floors read.
type kiroAsk struct {
	// ToolID is KAS's own tool id, always present on a tool approval.
	ToolID string `json:"toolId"`
	// HookName comes from a hook file on disk.
	HookName        displayText     `json:"hookName"`
	AskKind         string          `json:"askKind"`
	Consent         askConsent      `json:"consent"`
	TrustClassifier json.RawMessage `json:"trustClassifier"`
}

// displayText is a label the floors only show: a value that is not a string reads as empty, so a malformed label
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
// credential into the persisted row and the log. Nor has an ask that did not decode whole, whose capability may be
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

// Off by default, and off over a config.json the config watch settled as absent or unreadable.
func scheduledAutoApprove(ctx context.Context, configDir string) bool {
	var b bool
	if !settings.FieldInto(ctx, configDir, settings.KeyScheduledAutoApprove, &b) {
		return false
	}
	return b
}
