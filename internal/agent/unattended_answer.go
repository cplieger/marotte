package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// unattendedAnswer is what a floor sends for the absent user, and why.
type unattendedAnswer struct {
	outcome *marotte.PermissionOutcome
	// verb is outcomeRefused or outcomeApproved.
	verb string
	// notice is the note a refusal that cannot carry it sends as a notice instead (steerRefusalNotice), else "".
	notice string
	// name is what the ask is about, for the floor's log and the schedule row.
	name  askName
	asker refusedAsk
}

// decideUnattended answers an ask nobody answered within the budget, for both floors: refused with note on the
// advertised one-shot reject, or allow_once when approve is set and the ask is one a switch may answer, never an
// `_always` option. A switch answers only an ask marotte read in full (askUnreadable), since a part it could not
// read may be the one naming a person. A plan approval is refused with no note, and its note becomes the answer's
// notice. delegated says the session hands unsettled requests to Kiro's safety check; untrusted says the running
// engine is untrusted, under which no ask is one a switch may answer.
func decideUnattended(chatID marotte.ChatID, params json.RawMessage, approve, delegated, untrusted bool, note string) unattendedAnswer {
	ask := decodeAsk(params)
	name := ask.name()
	a := unattendedAnswer{name: name, asker: askerOf(ask, delegated, untrusted), verb: outcomeRefused}
	if refusal := a.asker.refusal(); approve && refusal != "" {
		slog.Warn("unattended auto-approve: refusing, "+refusal,
			"chat_id", chatID, "tool", name.tool, "subject", name.subject)
		approve = false
	}
	plan, rejectOnce := ask.Meta.Kiro.planApproval(), ask.optionID(optionKindRejectOnce)
	a.outcome = refusalOutcome(rejectOnce, plan, note)
	if plan && rejectOnce != "" {
		a.notice = note
	}
	if !approve {
		return a
	}
	opt := ask.optionID(optionKindAllowOnce)
	if opt == "" {
		// Never invent an id; fall back to refusal.
		slog.Warn("unattended auto-approve: request offered no allow option, refusing instead",
			"chat_id", chatID, "tool", name.tool)
		return a
	}
	a.outcome, a.verb, a.notice = marotte.PermissionOutcomeSelected(opt), outcomeApproved, ""
	return a
}

// warningNoticePrefix makes KAS queue a steer as a system notification, never as the user's words.
const warningNoticePrefix = "[notification/warning] "

// planRefusalNoticeLead opens a refused plan approval's notice: KAS tells the model a reject with no note is the user's.
const planRefusalNoticeLead = `No person answered your update_workflow plan approval, so "The user rejected this tool call." ` +
	`does not mean a person rejected the plan.`

const planRefusalNoticeIDPrefix = "plan-refusal-"

// refusalNoticeTimeout bounds the notice's steer, so a stalled engine never holds the refusal behind it.
var refusalNoticeTimeout = 10 * time.Second

// steerRefusalNotice queues notice as a system notification in the session that asked. A floor calls it after
// claiming the ask, so a person who answered first never reads it, and before answering, so KAS holds it when the
// refusal resumes the model. Best-effort: a notice KAS did not queue is logged, and the caller refuses regardless.
func (rs *Runs) steerRefusalNotice(ctx context.Context, chatID marotte.ChatID, params json.RawMessage, notice string) {
	var p struct {
		SessionID string `json:"sessionId"`
		Meta      struct {
			Kiro struct {
				Requester struct {
					Workflow struct {
						WorkflowID string `json:"workflowId"`
					} `json:"workflow"`
				} `json:"requester"`
			} `json:"kiro"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	workflowID := p.Meta.Kiro.Requester.Workflow.WorkflowID
	notQueued := func(attrs ...any) {
		slog.Warn("unattended plan refusal: the notice was not queued",
			append([]any{"chat_id", chatID, logKeySession, p.SessionID}, attrs...)...)
	}
	if p.SessionID == "" {
		notQueued("error", "the ask names no session")
		return
	}
	a, err := rs.admitRunWork(refuseClosed, workflowID, "")
	if err != nil {
		notQueued("error", err)
		return
	}
	defer a.settle(workflowID)
	callCtx, cancel := context.WithTimeout(ctx, refusalNoticeTimeout)
	defer cancel()
	caller := stepCaller{via: engineCaller{o: rs.engine}, admission: a, session: marotte.SessionID(p.SessionID)}
	outcome, dropped, err := command.SendNotice(callCtx, caller, planRefusalNoticeIDPrefix+newMessageID(),
		warningNoticePrefix+planRefusalNoticeLead+" "+notice)
	switch {
	case err != nil:
		notQueued("error", err)
	case outcome != command.SteerHeld:
		notQueued("dropped", dropped)
	}
}

// refusedAskNext ends both floors' deny notes: what the agent does after an automatic refusal.
const refusedAskNext = "Do not reach the refused effect by another route. If the task needs it, " +
	"name the exact step a person would run; then find another allowed way and continue."

// steerRejectionReason is the deny note on a permission a person's steer superseded.
const steerRejectionReason = "The user sent a message instead of answering this approval. " +
	"Their message follows as the next user message; read it before you continue."

// refusalOutcome refuses a permission on its advertised one-shot reject, rejectOnceID, with note; cancelled only
// when no reject is offered. KAS keeps a plan approval's note and hands it to the steps of the creator's next
// approved plan as the user's correction, so a plan approval is refused with no note; the floors send theirs as a
// notice (steerRefusalNotice).
func refusalOutcome(rejectOnceID string, plan bool, note string) *marotte.PermissionOutcome {
	switch {
	case rejectOnceID == "":
		return marotte.PermissionOutcomeCancelled()
	case plan:
		return marotte.PermissionOutcomeSelected(rejectOnceID)
	}
	return marotte.PermissionOutcomeWithRejectionReason(rejectOnceID, note)
}
