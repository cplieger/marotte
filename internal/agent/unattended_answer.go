package agent

import (
	"encoding/json"
	"log/slog"

	"github.com/cplieger/marotte/internal/marotte"
)

// unattendedAnswer is what a floor sends for the absent user, and why.
type unattendedAnswer struct {
	outcome *marotte.PermissionOutcome
	// verb is outcomeRefused or outcomeApproved.
	verb  string
	asker refusedAsk
}

// decideUnattended answers an ask nobody answered within the budget, for both floors: refused with note on the
// advertised one-shot reject, or allow_once when approve is set and the ask is one a switch may answer, never an
// `_always` option. delegated says the session hands unsettled requests to Kiro's safety check; untrusted says the
// running engine is untrusted, under which no ask is one a switch may answer.
func decideUnattended(chatID marotte.ChatID, params json.RawMessage, approve, delegated, untrusted bool, note string) unattendedAnswer {
	name := permissionAskName(params)
	a := unattendedAnswer{asker: askerOf(params, delegated, untrusted), verb: outcomeRefused}
	if refusal := a.asker.refusal(); approve && refusal != "" {
		slog.Warn("unattended auto-approve: refusing, "+refusal,
			"chat_id", chatID, "tool", name.tool, "subject", name.subject)
		approve = false
	}
	a.outcome = refusalOutcome(optionIDByKind(params, optionKindRejectOnce), planApprovalAsk(params), note)
	if !approve {
		return a
	}
	opt := optionIDByKind(params, optionKindAllowOnce)
	if opt == "" {
		// Never invent an id; fall back to refusal.
		slog.Warn("unattended auto-approve: request offered no allow option, refusing instead",
			"chat_id", chatID, "tool", name.tool)
		return a
	}
	a.outcome, a.verb = marotte.PermissionOutcomeSelected(opt), outcomeApproved
	return a
}

// refusedAskNext ends both floors' deny notes: what the agent does after an automatic refusal.
const refusedAskNext = "Do not reach the refused effect by another route. If the task needs it, " +
	"name the exact step a person would run; then find another allowed way and continue."

// steerRejectionReason is the deny note on a permission a person's steer superseded.
const steerRejectionReason = "The user sent a message instead of answering this approval. " +
	"Their message follows as the next user message; read it before you continue."

// refusalOutcome refuses a permission on its advertised one-shot reject, rejectOnceID, with note; cancelled only
// when no reject is offered. KAS keeps a plan approval's note and hands it to the steps of the creator's next
// approved plan as the user's correction, so a plan approval is refused with no note.
func refusalOutcome(rejectOnceID string, plan bool, note string) *marotte.PermissionOutcome {
	switch {
	case rejectOnceID == "":
		return marotte.PermissionOutcomeCancelled()
	case plan:
		return marotte.PermissionOutcomeSelected(rejectOnceID)
	}
	return marotte.PermissionOutcomeWithRejectionReason(rejectOnceID, note)
}
