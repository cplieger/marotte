// Package obs owns marotte's Prometheus metrics and the registry that serves
// them, with the exposition prefix "marotte_". The registry is unexported, so
// a caller can scrape the page but cannot register, rename or delete a series.
//
// Each counter is pre-set at zero for every value of its labels, so increase()
// sees the first event after a start. The values are the owning package's
// names; a test there pins them to the lists below.
package obs

import (
	"context"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/marotte/internal/conditions"
	"github.com/cplieger/marotte/internal/version"
)

var registry = measure.NewRegistry("marotte")

// requestedStopCauses are the names internal/agent's exitCause gives a stop marotte asked for.
var requestedStopCauses = []string{"restart_confirmed", "restart_auto", "shutdown", "stopped"}

// engineExitCauses are the names internal/agent's exitCause gives an engine's end.
var engineExitCauses = slices.Concat(requestedStopCauses,
	[]string{"stdin_stalled", "parse_breaker", "lane_overflow", "external_stop", "crash"})

// RequestedStop reports whether an engine exit cause names a stop marotte asked for, a restart or a shutdown. Every
// other cause is an end marotte did not ask for.
func RequestedStop(cause string) bool { return slices.Contains(requestedStopCauses, cause) }

// promptFailureClasses are the names internal/command gives a failed prompt's class.
var promptFailureClasses = []string{
	"fatal", "pipe_death", "busy", "transient", "throttled", "rejected", "auth", "signin_outage", "hook_blocked",
}

// throughputOffReasons are the names marotte.ThroughputOff gives why the engine runs without the high throughput
// optimizations.
var throughputOffReasons = []string{
	"node_path_set", "server_path_set", "cli_unreadable", "launcher_unknown", "node_unverified", "node_version",
}

// signInStates are the names marotte.SignInState gives the Kiro sign-in's state.
var signInStates = []string{"ok", "failing", "signed_out", "none"}

// signInWriteFailed is the one reason a sign-in save fails.
const signInWriteFailed = "write_failed"

// The answers the floor gives an automatic Bot turn's permission ask for the absent user.
const (
	BotAnswerRefused  = "refused"
	BotAnswerApproved = "approved"
)

var botAnswers = []string{BotAnswerRefused, BotAnswerApproved}

// ruleTriggers are internal/rule's built trigger kinds plus "manual", a Run now press, which belongs to no trigger.
var ruleTriggers = []string{"every", "at", "run_concluded", "pr_opened", "pr_labeled", "issue_opened", "issue_labeled", "release_published", "forge_reconnect", "manual"}

// The outcomes of a rule's evaluation.
const (
	RuleFired   = "fired"
	RuleSkipped = "skipped"
)

var ruleEvaluationOutcomes = []string{RuleFired, RuleSkipped}

// The outcomes of one delivery try of a rule's prompt.
const (
	RuleDeliveryDelivered = "delivered"
	RuleDeliveryRetry     = "retry"
	// RuleDeliveryFailed is a prompt dropped after its last try, one the door refused as no retry can pass, or an
	// event whose evaluation panicked or whose prompt did not render.
	RuleDeliveryFailed = "failed"
	// RuleDeliveryDropped is a prompt dropped for a Bot closed or deleted under it, or a queued prompt the user
	// discarded before its turn.
	RuleDeliveryDropped = "dropped"
)

var ruleDeliveryOutcomes = []string{RuleDeliveryDelivered, RuleDeliveryRetry, RuleDeliveryFailed, RuleDeliveryDropped}

// The kinds and reasons of a retention removal.
const (
	// RetentionKindRun is a whole run: its state and its step sessions.
	RetentionKindRun = "run"
	// RetentionKindStepSession is one step session's folder.
	RetentionKindStepSession = "step_session"
	// RetentionAge is a removal by Days kept.
	RetentionAge = "age"
	// RetentionCost is a removal by the step-log prune, which follows the engine's index-write cost.
	RetentionCost = "cost"
	// RetentionDelete is a person's delete, a chat delete's cascade or a tab close's stop.
	RetentionDelete = "delete"
)

var (
	retentionKinds   = []string{RetentionKindRun, RetentionKindStepSession}
	retentionReasons = []string{RetentionAge, RetentionCost, RetentionDelete}
)

// labelReason is the one label name more than one family carries.
const labelReason = "reason"

var buildInfo = measure.NewInfo("build_info", "Build information, always 1.", []string{"version"})

var (
	engineExits = measure.NewLabeledCounter("engine_exits_total",
		"Agent engine exits, by the cause the exit line names.", measure.UnitCount, []string{"cause"},
		measure.WithSeed(each(engineExitCauses)...))
	promptFailures = measure.NewLabeledCounter("prompt_failures_total",
		"Failed prompts, failed empty-turn retries included, by failure class; "+
			"pipe_death is a prompt the engine's own exit ended, signin_outage one refused at once during a known "+
			"Kiro sign-in outage.", measure.UnitCount, []string{"class"},
		measure.WithSeed(each(promptFailureClasses)...))
	signInSaveFailures = measure.NewLabeledCounter("signin_save_failures_total",
		"Sign-in changes that could not be saved, by backend and reason.", measure.UnitCount,
		[]string{"backend", labelReason})
	signInState = measure.NewLabeledGauge("signin_state",
		"1 for the Kiro sign-in's current state and 0 for the others: ok, failing (renewals have failed for 2 "+
			"minutes and the identity provider is unreachable), signed_out (the sign-in ended), none (no account).",
		measure.UnitNone, []string{"state"}, measure.WithSeed(each(signInStates)...))
	engineUp = measure.NewGauge("engine_up", "1 while the agent engine is ready to take prompts, else 0.",
		measure.UnitNone)
	engineThroughputOff = measure.NewLabeledGauge("engine_high_throughput_off",
		"1 for why the ready agent engine runs without the high throughput optimizations its setting asks for, "+
			"0 for the other reasons; all 0 while it runs with them, while the setting is off and while no engine is ready.",
		measure.UnitNone, []string{labelReason}, measure.WithSeed(each(throughputOffReasons)...))
	// The memory gauges carry no label; a labeled gauge is what lets Delete take a series off the page.
	engineResident = measure.NewLabeledGauge("engine_resident_memory_bytes",
		"Resident memory of the running agent engine's node process at its last sample.", measure.UnitBytes, nil)
	engineHeapLimit = measure.NewLabeledGauge("engine_heap_limit_bytes",
		"JavaScript heap limit of the running agent engine; absent while the limit is unknown.", measure.UnitBytes, nil)
	botUnattendedAnswers = measure.NewLabeledCounter("bot_unattended_answers_total",
		"Permission asks of automatic Bot turns answered with nobody watching, by answer.", measure.UnitCount,
		[]string{"answer"}, measure.WithSeed(each(botAnswers)...))
	ruleEvaluations = measure.NewLabeledCounter("rule_evaluations_total",
		"Evaluations of a Bot's rules, by trigger kind and outcome.", measure.UnitCount,
		[]string{"trigger", "outcome"}, measure.WithSeed(product(ruleTriggers, ruleEvaluationOutcomes)...))
	ruleDeliveries = measure.NewLabeledCounter("rule_deliveries_total",
		"Delivery tries of a Bot's rule prompts, by outcome.", measure.UnitCount, []string{"outcome"},
		measure.WithSeed(each(ruleDeliveryOutcomes)...))
	ruleQueueEvents = measure.NewGauge("rule_queue_events",
		"Events waiting in the queues of every Bot's rules.", measure.UnitCount)
	ruleWriteFailing = measure.NewGauge("rule_engine_write_failing",
		"1 while the rule engine cannot write a Bot's record and has stopped, else 0.", measure.UnitNone)
	ruleLooksFailing = measure.NewGauge("rule_looks_failing",
		"Triggers of the Bots' rules whose git site could not be read at the last two looks or more.", measure.UnitCount)
	ruleDeadline = measure.NewGauge("rule_engine_deadline_timestamp_seconds",
		"When the next look through the Bots' rules must have ended, in Unix seconds; 0 before the first.", measure.UnitSeconds)
	ruleLastSuccess = measure.NewGauge("rule_engine_last_success_timestamp_seconds",
		"When the last look through the Bots' rules that got through every Bot ended, in Unix seconds; 0 before one.", measure.UnitSeconds)
	retentionRemoved = measure.NewLabeledCounter("retention_removed_total",
		"Finished workflow runs and step sessions removed from the agent engine's store, by kind and reason.",
		measure.UnitCount, []string{"kind", labelReason}, measure.WithSeed(product(retentionKinds, retentionReasons)...))
	retentionRemovalFailures = measure.NewCounter("retention_removal_failures_total",
		"Run, step-session and leftover removals that failed, so their files stay on disk.", measure.UnitCount)
	retentionDeadline = measure.NewGauge("retention_deadline_timestamp_seconds",
		"When the retention scheduler's next pass is due, in Unix seconds; 0 before its first schedule.",
		measure.UnitSeconds)
	retentionLastSuccess = measure.NewGauge("retention_last_success_timestamp_seconds",
		"When the last retention pass whose run retention completed without error ended, in Unix seconds; 0 before one.",
		measure.UnitSeconds)
	engineIndexWrite = measure.NewGauge("engine_index_write_seconds",
		"The highest median time the agent engine took to rewrite a session index, over the last usable 15 minutes of "+
			"any workspace's index writes; 0 before one.", measure.UnitSeconds)
	retentionLastPrune = measure.NewGauge("retention_last_prune_timestamp_seconds",
		"When the step-log prune last removed step sessions, in Unix seconds; 0 since marotte started until it does.",
		measure.UnitSeconds)
	retentionLastPruneSteps = measure.NewGauge("retention_last_prune_step_sessions",
		"How many step sessions the step-log prune's last removing batch took; 0 since marotte started until one.",
		measure.UnitCount)
	retentionSignalMissing = measure.NewGauge("retention_index_signal_missing",
		"1 while the agent engine creates sessions and its log shows no index write for 15 minutes, so the step-log "+
			"prune cannot see the engine's cost, else 0.", measure.UnitNone)
	retentionSignalParseFailures = measure.NewCounter("retention_index_signal_parse_failures_total",
		"Index-write lines in the agent engine's log that marotte could not read.", measure.UnitCount)
	chatBackupDesc = measure.NewGaugeDesc("chat_backup_failing",
		"1 while the last nightly backup of the chats failed or is missing, else 0.", measure.UnitNone, nil)
	chatBackupFailing = measure.NewCollector(func(ctx context.Context, e *measure.Emitter) error {
		active, _, err := conditionsNow(ctx)
		if err != nil {
			return err
		}
		e.Emit(chatBackupDesc, flag(slices.ContainsFunc(active, noGoodBackup)))
		return nil
	}, chatBackupDesc)
	conditionDesc = measure.NewGaugeDesc("condition",
		"1 while the condition with this code and instance id stands, else 0.", measure.UnitNone, []string{"code", "id"})
	conditionSeries = measure.NewCollector(func(ctx context.Context, e *measure.Emitter) error {
		active, ids, err := conditionsNow(ctx)
		if err != nil {
			return err
		}
		for _, s := range conditions.Codes.Series(active, ids) {
			e.Emit(conditionDesc, flag(s.Active), s.Code, s.ID)
		}
		return nil
	}, conditionDesc)
	conditionRead        atomic.Pointer[ConditionRead]
	errorsLogged         = measure.NewErrorsLogged()
	unownedSessionFrames = measure.NewCounter("unowned_session_frames_total",
		"Session frames from the agent engine that no chat, workflow step or sub-agent owned, so marotte dropped or "+
			"refused them.", measure.UnitCount)
)

func init() {
	registry.MustRegister(buildInfo, engineExits, promptFailures, signInSaveFailures, signInState, engineUp, engineResident,
		engineThroughputOff, engineHeapLimit, botUnattendedAnswers, ruleEvaluations, ruleDeliveries, ruleQueueEvents, ruleWriteFailing, ruleLooksFailing, ruleDeadline, ruleLastSuccess,
		retentionRemoved,
		retentionRemovalFailures, retentionDeadline, retentionLastSuccess, engineIndexWrite, retentionLastPrune,
		retentionLastPruneSteps, retentionSignalMissing, retentionSignalParseFailures, chatBackupFailing,
		conditionSeries, errorsLogged, unownedSessionFrames)
	buildInfo.Set(version.Build)
}

// each is one label set per value, for a one-label seed.
func each(values []string) [][]string {
	sets := make([][]string, 0, len(values))
	for _, v := range values {
		sets = append(sets, []string{v})
	}
	return sets
}

// product is every pair of a first and a second value, for a two-label seed.
func product(first, second []string) [][]string {
	sets := make([][]string, 0, len(first)*len(second))
	for _, f := range first {
		for _, s := range second {
			sets = append(sets, []string{f, s})
		}
	}
	return sets
}

// Handler serves the Prometheus text exposition: every marotte series plus the
// Go and process families measure adds to every registry. It is the page's
// only writer, because a second writer of those families repeats their TYPE
// lines and Prometheus then rejects the whole scrape.
func Handler() http.Handler {
	return registry.Handler()
}

// EngineExited counts one engine exit under cause, one of engineExitCauses.
func EngineExited(cause string) { engineExits.Inc(cause) }

// PromptFailed counts one failed prompt under class, one of promptFailureClasses.
func PromptFailed(class string) { promptFailures.Inc(class) }

// SignInBackend pre-sets the sign-in save failure series of a backend at zero.
func SignInBackend(backend string) { signInSaveFailures.Add(0, backend, signInWriteFailed) }

// SignInSaveFailed counts one failed sign-in save of backend.
func SignInSaveFailed(backend string) { signInSaveFailures.Inc(backend, signInWriteFailed) }

// SignInState sets marotte_signin_state: 1 for state, one of signInStates, and 0 for the others.
func SignInState(state string) {
	for _, st := range signInStates {
		v := 0.0
		if st == state {
			v = 1
		}
		signInState.Set(v, st)
	}
}

// EngineUp sets marotte_engine_up: 1 when the engine is ready, else 0.
func EngineUp(ready bool) {
	v := 0.0
	if ready {
		v = 1
	}
	engineUp.Set(v)
}

// EngineThroughputOff sets marotte_engine_high_throughput_off: 1 for reason, one of throughputOffReasons, and 0 for
// the others; "" sets every reason 0.
func EngineThroughputOff(reason string) {
	for _, r := range throughputOffReasons {
		v := 0.0
		if r == reason {
			v = 1
		}
		engineThroughputOff.Set(v, r)
	}
}

// EngineMemory records the running engine's last memory sample. A heapLimitBytes of 0 or less is an unknown limit and
// removes the limit series, so a ratio over it has nothing to divide by.
func EngineMemory(residentBytes, heapLimitBytes int64) {
	engineResident.Set(float64(residentBytes))
	if heapLimitBytes <= 0 {
		engineHeapLimit.Delete()
		return
	}
	engineHeapLimit.Set(float64(heapLimitBytes))
}

// BotUnattendedAnswer counts one permission ask of an automatic Bot turn answered for the absent user, answer one of
// BotAnswerRefused and BotAnswerApproved.
func BotUnattendedAnswer(answer string) { botUnattendedAnswers.Inc(answer) }

// EngineMemoryGone removes both engine memory series, for an engine that is no longer running.
func EngineMemoryGone() {
	engineResident.Delete()
	engineHeapLimit.Delete()
}

// RuleEvaluated counts one evaluation of a rule from trigger, a trigger kind or "manual", under outcome, RuleFired
// or RuleSkipped.
func RuleEvaluated(trigger, outcome string) { ruleEvaluations.Inc(trigger, outcome) }

// RuleDelivery counts one delivery try under outcome, one of the RuleDelivery outcomes above.
func RuleDelivery(outcome string) { ruleDeliveries.Inc(outcome) }

// RuleQueueEvents sets the events waiting over every Bot's rules.
func RuleQueueEvents(n int) { ruleQueueEvents.Set(float64(n)) }

// RuleEngineWriteFailing sets marotte_rule_engine_write_failing: 1 while the engine's writes fail, else 0.
func RuleEngineWriteFailing(failing bool) { ruleWriteFailing.Set(flag(failing)) }

// RuleLooksFailing sets how many triggers cannot read their git site.
func RuleLooksFailing(n int) { ruleLooksFailing.Set(float64(n)) }

// RuleEngineDeadline sets when the rule engine's next look must have ended.
func RuleEngineDeadline(at time.Time) { ruleDeadline.Set(float64(at.Unix())) }

// RuleEngineSucceeded sets when the rule engine last got through every Bot.
func RuleEngineSucceeded(at time.Time) { ruleLastSuccess.Set(float64(at.Unix())) }

// RetentionRemoved counts n removals of kind, RetentionKindRun or RetentionKindStepSession, under reason, one of
// RetentionAge, RetentionCost and RetentionDelete. n of 0 or less counts nothing.
func RetentionRemoved(kind, reason string, n int) {
	if n > 0 {
		retentionRemoved.Add(int64(n), kind, reason)
	}
}

// UnownedSessionFrame counts one session frame no chat, step or sub-agent owned.
func UnownedSessionFrame() { unownedSessionFrames.Inc() }

// ErrorLogged counts one line at ERROR by its event name, "other" for one without.
func ErrorLogged(event string) { errorsLogged.Inc(event) }

// ConditionRead says what is wrong with marotte itself, and the ids that each subject of its codes has.
type ConditionRead = func(context.Context) ([]health.Condition, map[string][]string, error)

// ReadConditions names who says it, at each scrape and so from memory.
func ReadConditions(read ConditionRead) { conditionRead.Store(&read) }

func conditionsNow(ctx context.Context) (active []health.Condition, ids map[string][]string, err error) {
	if read := conditionRead.Load(); read != nil {
		return (*read)(ctx)
	}
	return nil, nil, nil
}

// noGoodBackup says that c means that the last night has no good backup.
func noGoodBackup(c health.Condition) bool {
	return c.Code != backup.CondOldStay && slices.Contains(backup.ConditionCodes().Names(), c.Code)
}

// RetentionRemovalFailed counts n failed removals; n of 0 or less counts nothing.
func RetentionRemovalFailed(n int) {
	if n > 0 {
		retentionRemovalFailures.Add(int64(n))
	}
}

// RetentionDeadline sets when the retention scheduler's next pass is due.
func RetentionDeadline(at time.Time) { retentionDeadline.Set(float64(at.Unix())) }

// RetentionSucceeded sets when the last retention pass whose run retention completed without error ended.
func RetentionSucceeded(at time.Time) { retentionLastSuccess.Set(float64(at.Unix())) }

// EngineIndexWrite sets the highest median index-write time among the buckets the step-log prune last measured.
func EngineIndexWrite(d time.Duration) { engineIndexWrite.Set(d.Seconds()) }

// RetentionPruned records the step-log prune's last removing batch: when, and how many step sessions it took.
func RetentionPruned(at time.Time, steps int) {
	retentionLastPrune.Set(float64(at.Unix()))
	retentionLastPruneSteps.Set(float64(steps))
}

// RetentionSignalMissing sets marotte_retention_index_signal_missing: 1 while the prune cannot see the engine's cost.
func RetentionSignalMissing(missing bool) { retentionSignalMissing.Set(flag(missing)) }

// RetentionSignalParseFailed counts n index-write log lines that did not decode; n of 0 or less counts nothing.
func RetentionSignalParseFailed(n int) {
	if n > 0 {
		retentionSignalParseFailures.Add(int64(n))
	}
}

func flag(on bool) float64 {
	if on {
		return 1
	}
	return 0
}
