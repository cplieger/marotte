package marotte

// TurnOutcome is a turn's result, carried on the turn_close entry and the header's
// last_turn_outcome, rendered as the severity mark on the turn map and as the turn
// footer's tint. Only the server concludes one; the client reads it.
type TurnOutcome string

// TurnOutcomeRunning and the following constants are the valid TurnOutcome values.
// Every one but `running` is DURABLE, because a live stop reason is never stored
// and a reloaded transcript could otherwise only guess.
const (
	// TurnOutcomeRunning is the one value never persisted: the turn in flight,
	// which only the client can know.
	TurnOutcomeRunning     TurnOutcome = "running"
	TurnOutcomeCompleted   TurnOutcome = "completed"
	TurnOutcomeCancelled   TurnOutcome = "cancelled"
	TurnOutcomeInterrupted TurnOutcome = "interrupted"
	TurnOutcomeFailed      TurnOutcome = "failed"
	// TurnOutcomeRefused is the model declining to continue. Its own value rather
	// than `failed`: nothing malfunctioned, so the remedy is a different prompt.
	TurnOutcomeRefused TurnOutcome = "refused"
	// TurnOutcomeUnknown is an unmeasured stop reason, or a turn whose end never
	// arrived. The raw string is kept beside it; no consumer may read it instead.
	TurnOutcomeUnknown TurnOutcome = "unknown"
	// TurnOutcomeEmpty is a turn KAS ended with end_turn and no content. Its own
	// value because the empty-turn retry that follows is a second turn under the
	// same prompt, and the first one's footer has to say why there is a second.
	TurnOutcomeEmpty TurnOutcome = "empty"
)

// Values lists TurnOutcome's wire members in declaration order.
func (TurnOutcome) Values() []string {
	return []string{
		string(TurnOutcomeRunning),
		string(TurnOutcomeCompleted),
		string(TurnOutcomeCancelled),
		string(TurnOutcomeInterrupted),
		string(TurnOutcomeFailed),
		string(TurnOutcomeRefused),
		string(TurnOutcomeUnknown),
		string(TurnOutcomeEmpty),
	}
}

// TurnSeverity is HOW BADLY a turn ended, derived from its TurnOutcome by
// SeverityOf and by nothing else, because five surfaces each carried a partial
// answer to "is this turn broken" and disagreed. CROSS-LANGUAGE like TurnOutcome:
// `static-src/turn-severity.ts` holds the same table, pinned against
// `internal/marotte/testdata/turn_severity.json`.
type TurnSeverity string

// TurnSeverityRunning and the following constants are the valid TurnSeverity
// values. Four rather than three because a turn the user cancelled ended without
// an answer, which is not the same as one that answered.
const (
	// TurnSeverityRunning is a turn in flight: no settled mark on any surface.
	TurnSeverityRunning TurnSeverity = "running"
	// TurnSeverityClean is a turn that answered. The ABSENCE of a mark is its
	// treatment, so no surface paints anything for it.
	TurnSeverityClean TurnSeverity = "clean"
	// TurnSeverityStopped is a turn that produced no answer through no fault: the
	// user cancelled it, or marotte could not read how it ended.
	TurnSeverityStopped TurnSeverity = "stopped"
	// TurnSeverityBroken is a turn that failed: the one value that earns a red
	// mark, an inline reason and a refusal to auto-fold.
	TurnSeverityBroken TurnSeverity = "broken"
)

// Values lists TurnSeverity's wire members in declaration order.
func (TurnSeverity) Values() []string {
	return []string{
		string(TurnSeverityRunning),
		string(TurnSeverityClean),
		string(TurnSeverityStopped),
		string(TurnSeverityBroken),
	}
}

// SeverityOf grades a turn outcome. Total and MECE over the eight TurnOutcome
// values with NO default arm, so a ninth outcome is a compile error here rather
// than a value that reads clean at five surfaces.
//
// `interrupted` is BROKEN: a fault nobody chose stopped the turn. `unknown` is
// STOPPED, never broken and never clean — an unmeasured stop reason says nothing
// about success, and a mark falls back to ambiguous rather than to reassuring.
// `empty` is STOPPED too: nothing malfunctioned and nothing was answered.
func SeverityOf(o TurnOutcome) TurnSeverity {
	switch o {
	case TurnOutcomeRunning:
		return TurnSeverityRunning
	case TurnOutcomeCompleted:
		return TurnSeverityClean
	case TurnOutcomeCancelled, TurnOutcomeUnknown, TurnOutcomeEmpty:
		return TurnSeverityStopped
	case TurnOutcomeInterrupted, TurnOutcomeFailed, TurnOutcomeRefused:
		return TurnSeverityBroken
	}
	// Unreachable for every declared TurnOutcome; an added outcome fails the
	// exhaustiveness fixture. An empty or hand-edited value grades STOPPED.
	return TurnSeverityStopped
}

// DefaultFailureReason is what a turn says when no closer supplied a reason, or for a
// record predating TurnFailureReason. One sentence
// per OUTCOME rather than per severity, because a refusal and a network
// interruption are both broken and want different words; empty where no account is
// needed. Pinned BYTE-IDENTICAL against the fixture the client reads too.
func DefaultFailureReason(o TurnOutcome) string {
	switch o {
	case TurnOutcomeFailed:
		return "The agent reported an error and the turn stopped."
	case TurnOutcomeInterrupted:
		return "The turn was interrupted before the agent finished."
	case TurnOutcomeRefused:
		return "The model declined to continue."
	case TurnOutcomeUnknown:
		return "The turn ended for a reason marotte could not read."
	// `cancelled` says nothing: the footer's own outcome word already reads
	// "Cancelled" a row away, so a sentence here is one fact rendered twice.
	// `empty` says nothing for the same reason.
	case TurnOutcomeCancelled, TurnOutcomeCompleted, TurnOutcomeRunning, TurnOutcomeEmpty:
		return ""
	}
	return ""
}

// DelegateStatus grades a sub-agent's invocation as the turn it was: a `completed` call whose
// delegate stopped on stop is failed when that stop breaks a turn, aborted when it stops one, and
// left alone when it is clean (max_tokens completes, truncated). Any other status stands.
func DelegateStatus(status ToolStatus, stop StopReason) ToolStatus {
	if status != ToolCompleted || stop == "" {
		return status
	}
	switch SeverityOf(ConcludeStopReason(stop).Outcome) {
	case TurnSeverityBroken:
		return ToolFailed
	case TurnSeverityStopped:
		return ToolAborted
	case TurnSeverityClean, TurnSeverityRunning:
	}
	return status
}

// ModelCallLimitTurnReason and ModelCallLimitStepReason are what a FailureKindModelCallLimit
// close says, for a chat turn and a workflow step. They name no count: KAS's agentIterationLimit
// is per graph (300 for the chat, custom and plan graphs and for the plan handoff into vibe,
// 1000 for spec generation in kiro-cli 3.1.0's acp-server.js), and the stop carries neither the
// count nor the graph.
const (
	ModelCallLimitTurnReason = "kiro-cli stopped this turn at its model-call limit, so its work may be unfinished. Type \"continue\" to carry on, or split the work into smaller prompts."
	ModelCallLimitStepReason = "kiro-cli stopped this step at its model-call limit for one turn, so its work may be unfinished. Rerun the step, or split its work into smaller steps."
)

// EmptyAnswerStepReason is what a FailureKindEmptyAnswer close says.
const EmptyAnswerStepReason = "The step ended with an empty model turn and no completion signal, so its work may be unfinished. Kiro counted it as completed and the run went on."

// UnobservedRunReason is what a prompt turn says when kiro-cli answered it end_turn without bracketing its run or
// sending any of it: kiro-cli ran the prompt in an execution its session did not stream.
const UnobservedRunReason = "kiro-cli finished this prompt without sending any of its work, so marotte has no record of what the agent did or said."

// TurnConclusion is one wire stop reason, read. A struct rather than four returns
// because it travels as a unit into the turn_close entry and the header's
// last_turn_outcome, where a transposed pair is silent in both directions.
type TurnConclusion struct {
	Outcome TurnOutcome
	// Reason is the user-facing account of an abnormal stop, in the words of
	// whoever knows the cause. Persisted beside the outcome so a reloaded
	// transcript can SAY why a turn failed rather than show an empty red card.
	Reason string
	// RawStop is the stop reason exactly as the wire sent it, kept whatever the
	// outcome, so an unmeasured value is recoverable rather than flattened away.
	RawStop StopReason
	// FailureKind is the classified failure, persisted as turn_close.failure_kind.
	FailureKind FailureKind
	// Truncated is a turn the model stopped short of finishing. Stored though
	// derivable from RawStop, so two projections do not re-implement the mapping.
	Truncated bool
	// Known is whether the mapping recognised RawStop. False is a cue to log once,
	// never to treat the turn as failed.
	Known bool
	// EmptyIfSilent is the chat closer's ask to grade an end_turn that emitted nothing
	// `empty`; a run node's completed keeps its status whatever the step said.
	EmptyIfSilent bool
	// Unanswered is persisted as turn_close.unanswered.
	Unanswered bool
	// EndedOffTurn is persisted as turn_close.ended_off_turn.
	EndedOffTurn bool
}

// ConcludeStopReason maps a wire stop reason onto the turn's outcome.
//
// stopReason is an OPEN string — KAS exceeds ACP spec v1's closed union — so an
// unrecognised value answers `unknown`, keeps its raw text and reports Known
// false. It never becomes `failed`, which would report a working turn as broken.
// An EMPTY reason is one marotte produced itself, so it resolves silently.
func ConcludeStopReason(stop StopReason) TurnConclusion {
	c := TurnConclusion{RawStop: stop, Known: true}
	switch stop {
	case StopReasonEndTurn:
		c.Outcome = TurnOutcomeCompleted
	case StopReasonCancelled:
		c.Outcome = TurnOutcomeCancelled
	case StopReasonInterrupted:
		c.Outcome = TurnOutcomeInterrupted
	case StopReasonError:
		c.Outcome = TurnOutcomeFailed
	case StopReasonRefusal, StopReasonContentFiltered:
		c.Outcome = TurnOutcomeRefused
	case StopReasonToolUse, StopReasonMaxTurnRequests:
		// The turn-level default, not truncated-and-completed like max_tokens: at the limit the
		// model had asked for more work. A workflow step's grade is KAS's node record's (agent's
		// runLog.gradeLocked), since a tool-requested turn end stops on tool_use too.
		c.Outcome = TurnOutcomeFailed
		c.FailureKind = FailureKindModelCallLimit
		c.Reason = ModelCallLimitTurnReason
	case StopReasonMaxTokens:
		// The turn finished the work it was allowed to do, so it COMPLETED with its
		// answer cut off. Grading it failed would report a bounded turn as broken.
		c.Outcome = TurnOutcomeCompleted
		c.Truncated = true
	case StopReasonUnknown, "":
		c.Outcome = TurnOutcomeUnknown
	default:
		c.Outcome = TurnOutcomeUnknown
		c.Known = false
	}
	return c
}

// WithContent narrows a conclusion that asked for it (EmptyIfSilent) to `empty`
// when the turn emitted nothing. Read the accumulator's emitted flag after its seal.
func (c TurnConclusion) WithContent(emitted bool) TurnConclusion {
	if c.EmptyIfSilent && !emitted {
		c.Outcome = TurnOutcomeEmpty
	}
	return c
}

// Unobserved grades an end_turn answer to a prompt kiro-cli never bracketed and sent nothing for: `unknown`, because
// the run happened where marotte could not see it, which `empty` would deny.
func (c TurnConclusion) Unobserved() TurnConclusion {
	c.Outcome, c.Reason, c.EmptyIfSilent = TurnOutcomeUnknown, UnobservedRunReason, false
	return c
}

// TurnSummary is one row of a chat's session-wide turn index: enough to draw a
// turn on the turn map and label it, and nothing else. Deliberately NOT the turn's
// content — the map spans the whole session while the transcript store holds a
// paginated window, so a map built from resident turns would grow rows as the
// reader scrolled up.
type TurnSummary struct {
	// ID is the turn's opening message id. The client joins on it, so the server
	// stays the single source of truth for what "turn 14" means.
	ID string `json:"id"`
	// FirstLine is the request's first line, whitespace-collapsed and capped, for
	// the turn-map preview; an agent-initiated turn's is its turn_wake's line
	// (WakeLine), and empty when it recorded none.
	FirstLine string      `json:"first_line,omitempty"`
	Outcome   TurnOutcome `json:"outcome"`
	// N is the 1-based, session-absolute turn ordinal.
	N int `json:"n"`
	// Ts is the turn's start: its trigger's timestamp, else its first body
	// message's.
	Ts int64 `json:"ts"`
	// AgentInitiated marks a turn with no user trigger, so the map does not imply
	// the user asked for it.
	AgentInitiated bool `json:"agent_initiated,omitempty"`
	// ElapsedMs is the turn_close's own duration; absent while the turn runs.
	ElapsedMs float64 `json:"elapsed_ms,omitempty"`
}
