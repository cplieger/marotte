package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/wirenum"
)

// RuleIndex is told after every write that can change which of a Bot's triggers are armed, so the rule engine
// reads the Bot again. Reindex never blocks.
type RuleIndex interface {
	Reindex(chatID marotte.ChatID)
}

// RuleEngine is the rule engine as the Bot commands reach it.
type RuleEngine interface {
	RuleIndex
	// RunNow fires ruleID's manual event manual:<opID> through evaluation and answers what happened; a replayed
	// opID answers its first outcome. It writes the rule's status itself.
	RunNow(ctx context.Context, chatID marotte.ChatID, ruleID, opID string) (RunNowAnswer, error)
}

// RunNowOutcome is what a Run now press did.
type RunNowOutcome string

// The outcomes, spelled as bot_rule_run_now answers them.
const (
	RunNowFired   RunNowOutcome = "fired"
	RunNowQueued  RunNowOutcome = "queued"
	RunNowSkipped RunNowOutcome = "skipped"
)

// RunNowAnswer is RunNow's answer; Reason is the skip reason, set only for RunNowSkipped.
type RunNowAnswer struct {
	Outcome RunNowOutcome `json:"outcome"`
	Reason  string        `json:"reason,omitempty"`
}

const (
	reasonBotClosed    = "bot_closed"
	reasonRuleNotFound = "rule_not_found"
)

var (
	errBotClosed    = errors.New("this Bot is closed; open it again to run its rules")
	errRuleNotFound = errors.New("this Bot has no such rule; reload its setup")
	errNoRuleEngine = errors.New("rules are not running yet; try again in a moment")
)

// The sentences a refused rule field shows beside it.
const (
	sentenceRuleTwice     = "This rule is listed twice"
	sentenceMentionPrompt = "Context mentions are not supported in rule prompts; name the file in words"
	sentenceMention       = "Context mentions are not supported here"
)

// ValidateRuleSpec is rule.Validate's answer for spec plus a refusal at each field holding a context-mention token,
// which the notify door would refuse in the rendered prompt. bot_save and the dry-run route validate only through it.
func ValidateRuleSpec(spec rule.Spec) []rule.FieldError {
	errs := rule.Validate(spec)
	if mentionRe.MatchString(spec.Name) {
		errs = append(errs, rule.FieldError{Field: "name", Error: sentenceMention})
	}
	if mentionRe.MatchString(spec.Prompt) {
		errs = append(errs, rule.FieldError{Field: "prompt", Error: sentenceMentionPrompt})
	}
	return errs
}

// The id sizes: a rule's 16 random bytes and a trigger's 8, in the id vocabulary's lowercase base32.
const (
	ruleIDBytes    = 16
	triggerIDBytes = 8
)

// newBotBlock is a new draft's bot block: memory on and the starter rule.
func newBotBlock() *marotte.Bot {
	return &marotte.Bot{Memory: true, Rules: []rule.Rule{starterRule()}}
}

// starterRule is the rule a new Bot draft starts with: it checks in two hours after the Bot's last reply.
func starterRule() rule.Rule {
	return rule.Rule{
		ID: ids.New(ruleIDBytes, ids.StdLower),
		Spec: rule.Spec{
			Name: "Check in on the goal", Enabled: true,
			Prompt: "Re-read your goal and your memory file, check the workflows you launched, then take the next " +
				"step toward the goal. If nothing is due, answer in one line and stop.",
			Triggers: []rule.Trigger{{
				ID: ids.New(triggerIDBytes, ids.StdLower), Kind: rule.KindEvery,
				Every: &rule.EveryTrigger{Minutes: 120, Anchor: rule.AnchorIdle},
			}},
		},
	}
}

// rulesSave is a bot_save's rules decoded; nil on a botSave that sends none.
type rulesSave struct {
	rules []incomingRule
}

type incomingRule struct {
	errs []rule.FieldError
	id   string
	spec rule.Spec
}

func decodeRulesSave(p *marotte.BotSaveCommand) *rulesSave {
	if p.Rules == nil {
		return nil
	}
	out := &rulesSave{rules: make([]incomingRule, len(p.Rules))}
	for i, r := range p.Rules {
		spec, errs := rule.Decode(r.Spec)
		out.rules[i] = incomingRule{id: r.RuleID, spec: spec, errs: errs}
	}
	return out
}

// planRules validates s and answers its rules as sent, in the sent order, naming every refused field by its JSON
// path. A rule id or trigger id the stored rules lack is a new rule or trigger.
func planRules(s *rulesSave) ([]rule.Rule, []fieldError) {
	var bad []fieldError
	refuse := func(path string, err rule.FieldError) {
		bad = append(bad, fieldError{Field: joinFieldPath(path, err.Field), Error: err.Error})
	}
	seen := map[string]bool{}
	specs := make([]*rule.Spec, len(s.rules))
	for i := range s.rules {
		r := &s.rules[i]
		at := fmt.Sprintf("rules[%d]", i)
		switch {
		case !rule.ValidID(r.id):
			refuse(at, rule.FieldError{Field: "rule_id", Error: fmt.Sprintf("A rule's id is 1 to %d letters, digits, - or _", rule.MaxIDLen)})
			continue
		case seen[r.id]:
			refuse(at, rule.FieldError{Field: "rule_id", Error: sentenceRuleTwice})
			continue
		}
		seen[r.id] = true
		for _, e := range r.errs {
			refuse(at, e)
		}
		if len(r.errs) > 0 {
			continue
		}
		for _, e := range ValidateRuleSpec(r.spec) {
			refuse(at, e)
		}
		specs[i] = &r.spec
	}
	for _, e := range rule.ValidateBot(specs) {
		refuse("", e)
	}
	if len(bad) > 0 {
		return nil, bad
	}
	plan := make([]rule.Rule, len(s.rules))
	for i := range s.rules {
		plan[i] = rule.Rule{ID: s.rules[i].id, Spec: s.rules[i].spec}
	}
	return plan, nil
}

// joinFieldPath joins a rule's path ("rules[1]") and a field path below it, either of which may be empty.
func joinFieldPath(path, field string) string {
	switch {
	case path == "":
		return field
	case field == "":
		return path
	}
	return path + "." + field
}

// rulesArmed reports whether b's enabled rules run: it is started, not paused and not closed.
func rulesArmed(b *marotte.Bot) bool {
	return b.StartedAt != 0 && !b.Paused && b.ClosedAt == 0
}

// ownRules gives b a deep enough copy of its rules for a write to change their status without touching the record
// the store handed out.
func ownRules(b *marotte.Bot) {
	rs := slices.Clone(b.Rules)
	for i := range rs {
		rs[i].Status.Triggers = maps.Clone(rs[i].Status.Triggers)
		rs[i].Status.Queue = slices.Clone(rs[i].Status.Queue)
	}
	b.Rules = rs
}

// armTrigger starts id's next generation at now: the anchors and cursor reset, so nothing fires for the time
// before it, and ArmedAt rises above the last generation's.
func armTrigger(st *rule.Status, id string, now int64) {
	if st.Triggers == nil {
		st.Triggers = map[string]rule.TriggerState{}
	}
	st.Triggers[id] = rule.TriggerState{ArmedAt: max(wirenum.Int64(now), st.Triggers[id].ArmedAt+1)}
}

func armRule(r *rule.Rule, now int64) {
	for _, t := range r.Spec.Triggers {
		armTrigger(&r.Status, t.ID, now)
	}
}

// dropWaiting drops st's waiting events into Dropped, all but one whose prompt is already queued in the chat and,
// with keepPress, a Run now press, which a paused Bot still delivers. It reports whether it dropped any.
func dropWaiting(st *rule.Status, keepPress bool) bool {
	kept := st.Queue[:0:0]
	for i := range st.Queue {
		if ev := &st.Queue[i]; ev.Queued || (keepPress && ev.Trigger == "") {
			kept = append(kept, *ev)
		}
	}
	dropped := len(st.Queue) - len(kept)
	st.Queue, st.Dropped = kept, st.Dropped+wirenum.Int(dropped)
	return dropped > 0
}

// armBot arms every enabled rule of b once its rules run, with one stamp, and reports whether it armed any.
func armBot(b *marotte.Bot, now time.Time) bool {
	if !rulesArmed(b) || !slices.ContainsFunc(b.Rules, func(r rule.Rule) bool { return r.Spec.Enabled }) {
		return false
	}
	ownRules(b)
	for i := range b.Rules {
		if b.Rules[i].Spec.Enabled {
			armRule(&b.Rules[i], now.UnixMilli())
		}
	}
	b.RulesVersion++
	return true
}

// disarmBot drops what every rule of b holds waiting (dropWaiting).
func disarmBot(b *marotte.Bot, keepPress bool) {
	if !slices.ContainsFunc(b.Rules, func(r rule.Rule) bool { return len(r.Status.Queue) > 0 }) {
		return
	}
	ownRules(b)
	changed := false
	for i := range b.Rules {
		changed = dropWaiting(&b.Rules[i].Status, keepPress) || changed
	}
	if changed {
		b.RulesVersion++
	}
}

// applyRules writes plan onto b, whose earlier state was was: a kept rule keeps its status, a changed or added
// trigger is armed afresh while the rule can run, a trigger gone takes its waiting events with it, a disabled rule
// drops what waits, and a Bot that starts arms every enabled rule. Every arming shares now.
func applyRules(b, was *marotte.Bot, plan []rule.Rule, now time.Time) {
	stored := make(map[string]*rule.Rule, len(b.Rules))
	for i := range b.Rules {
		stored[b.Rules[i].ID] = &b.Rules[i]
	}
	starts := !rulesArmed(was) && rulesArmed(b)
	out := make([]rule.Rule, len(plan))
	for i := range plan {
		r := plan[i]
		if old, ok := stored[r.ID]; ok {
			r.Status = keptStatus(old, &r.Spec, rulesArmed(b) && !starts, now.UnixMilli())
		} else if rulesArmed(b) && r.Spec.Enabled && !starts {
			armRule(&r, now.UnixMilli())
		}
		out[i] = r
	}
	b.Rules = out
	b.RulesVersion++
	if starts {
		armBot(b, now)
	}
}

// keptStatus is old's status carried onto spec: armed says the rule's triggers arm on a change.
func keptStatus(old *rule.Rule, spec *rule.Spec, armed bool, now int64) rule.Status {
	st := old.Status
	st.Queue = slices.Clone(st.Queue)
	was := make(map[string]*rule.Trigger, len(old.Spec.Triggers))
	for i := range old.Spec.Triggers {
		was[old.Spec.Triggers[i].ID] = &old.Spec.Triggers[i]
	}
	states := make(map[string]rule.TriggerState, len(spec.Triggers))
	for i := range spec.Triggers {
		t := &spec.Triggers[i]
		prev, existed := was[t.ID]
		state := old.Status.Triggers[t.ID]
		switch {
		case existed && !rule.Rearms(prev, t) && (old.Spec.Enabled || !spec.Enabled):
		case armed && spec.Enabled:
			state = rule.TriggerState{ArmedAt: max(wirenum.Int64(now), state.ArmedAt+1)}
		default:
			state = rule.TriggerState{ArmedAt: state.ArmedAt}
		}
		states[t.ID] = state
	}
	st.Triggers = states
	kept := st.Queue[:0:0]
	for i := range st.Queue {
		ev := &st.Queue[i]
		if _, ok := states[ev.Trigger]; ok || ev.Trigger == "" || ev.Queued {
			kept = append(kept, *ev)
		}
	}
	st.Dropped += wirenum.Int(len(st.Queue) - len(kept))
	st.Queue = kept
	if old.Spec.Enabled && !spec.Enabled {
		dropWaiting(&st, false)
	}
	return st
}

// planBotRules checks s's rules and keeps the plan in s, refusing every bad field in one 400.
func planBotRules(s *botSave) error {
	if s.rules == nil {
		return nil
	}
	plan, bad := planRules(s.rules)
	if len(bad) > 0 {
		return statusErrorFields(http.StatusBadRequest, reasonBotInvalid, bad, errBotInvalid)
	}
	s.plan = plan
	return nil
}

// reindex tells rules, when wired, to read chatID again.
func reindex(rules RuleIndex, chatID marotte.ChatID) {
	if rules != nil {
		rules.Reindex(chatID)
	}
}

// cmdBotRuleRunNow fires one rule of a started, open Bot now, through the rule engine, which evaluates and writes.
func cmdBotRuleRunNow(ctx context.Context, roles *botRoles, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.BotRuleRunNowCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.RuleID == "" || p.OpID == "" || !ids.ValidIdent(p.OpID) {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	c, err := readStartedBot(ctx, roles.chats, cmd.ChatID)
	if err != nil {
		return nil, err
	}
	if c.Bot.ClosedAt != 0 {
		return nil, StatusErrorReason(http.StatusConflict, reasonBotClosed, errBotClosed)
	}
	if !slices.ContainsFunc(c.Bot.Rules, func(r rule.Rule) bool { return r.ID == p.RuleID }) {
		return nil, StatusErrorReason(http.StatusNotFound, reasonRuleNotFound, errRuleNotFound)
	}
	if roles.rules == nil {
		return nil, StatusError(http.StatusServiceUnavailable, errNoRuleEngine)
	}
	ans, err := roles.rules.RunNow(ctx, cmd.ChatID, p.RuleID, p.OpID)
	if err != nil {
		return nil, err
	}
	slog.Info("bots: rule run now", "chat_id", cmd.ChatID, "rule_id", p.RuleID, keyOutcome, ans.Outcome)
	out := map[string]any{keyOutcome: ans.Outcome}
	if ans.Reason != "" {
		out["reason"] = ans.Reason
	}
	return responseWith(out), nil
}
