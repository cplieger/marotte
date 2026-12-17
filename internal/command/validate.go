package command

import (
	"errors"
	"fmt"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
)

// MaxPromptBytes caps the text field of a prompt command.
const MaxPromptBytes = 512 * 1024

// Static command errors returned to the client.
var (
	ErrMissingChatID  = errors.New("missing chat_id")
	ErrInvalidPayload = errors.New("invalid payload")
	errEmptyPrompt    = errors.New("empty prompt")
	errPromptTooLong  = errors.New("prompt too long")
	errDraftTooLong   = errors.New("draft too long")
	// An attachment list's two refusals, on set_attachments and prompt: too
	// many entries (413), a bad entry (400).
	errTooManyAttachments   = errors.New("too many attachments")
	errBadAttachmentPath    = errors.New("attachment path is empty or too long")
	errMissingMessageID     = errors.New("missing message_id")
	errUnknownInterruptMode = errors.New("interrupt_mode must be steer or queue")
	errRewindTargetNotFound = errors.New("rewind target is not a user message in this chat")
	// Prose: the client appends it to "Compact failed: ".
	errCompactRunning  = errors.New("the context is already being compacted")
	errCompactQueued   = errors.New("a compaction is already queued")
	errCompactNoBridge = errors.New("this chat's agent session could not be started, so the conversation was not compacted")

	errCompactInstructionsTooLong = fmt.Errorf("compact instructions must be at most %d characters",
		marotte.MaxCompactInstructionUnits)
	// Prose, not a code: the client appends the reason to "Couldn't rewind
	// chat: ", so it reaches the user verbatim.
	errRewindNoSession         = errors.New("this chat has no agent session yet, so there is nothing to roll back to")
	errRewindSessionNotResumed = errors.New("this chat's original session could not be resumed, so there is nothing to roll back to")
	// Stands in for an internal error the client must not be shown.
	errRewindNoBridge = errors.New("this chat's agent session could not be started, so the rewind was not attempted")
	// errRewindTurnOpen is the 409 for a rewind while a turn is running:
	// KAS refuses a mid-turn revert, and the log's cut must not race a fold.
	errRewindTurnOpen   = errors.New("a turn is still running in this chat. Wait for it to finish, then rewind")
	errRewindBusy       = errors.New("this chat is busy with another change, so nothing was rewound. Try again in a moment")
	errRewindChatClosed = errors.New("this chat was closed, so nothing was rewound")
	// Appended to a refused revert whose target carries no agent-side id: a turn from
	// before the id was recorded, one whose assignment frame never arrived, and one whose
	// id was dropped when the chat retired the session that minted it. One sentence serves
	// all three — the remedy is identical and marotte cannot tell which it was.
	errRewindNoAgentID = errors.New("marotte has no id for this turn in the agent's current session, so the agent may not be able to locate it. Turns sent from now on can be rewound")
	// Prose like the rewind refusals: the client shows a branch refusal verbatim.
	errBranchTargetNotFound    = errors.New("this turn is not a message in this chat, so there is nothing to branch from")
	errBranchNoSession         = errors.New("this chat has no agent session yet, so there is nothing to branch from")
	errBranchSessionNotResumed = errors.New("this chat's original session could not be resumed, so there is nothing to branch from")
	errBranchNoBridge          = errors.New("this chat's agent session could not be started, so the branch was not attempted")
	errBranchNotReturned       = errors.New("the agent did not return the branched conversation, so no chat was opened")
	// Appended to KAS's refusal of a branch point.
	errBranchRefused = errors.New("the agent refused to branch from this turn, which can happen when the turn was rewound, ran on an earlier agent session, or has no id marotte recorded")
	// errAlreadyAnswered is the 409 for a decision another surface settled
	// first. A code rather than prose: the client keys off it.
	errAlreadyAnswered = errors.New("already_answered")
	// errAnswerNotDelivered is the 502 for an answer the agent never received: the ask is
	// pending again, so the client re-enables its card. A code, like errAlreadyAnswered.
	errAnswerNotDelivered = errors.New("answer_not_delivered")
	// errCancelNotDelivered is Stop's 502 when an open card could not be answered, so no cancel was sent.
	errCancelNotDelivered = errors.New("marotte could not close this reply's open card, so the reply was not stopped. Press Stop again")
	// errAskWithdrawn is the 410 for an answer that reached nobody because the ask settled
	// first; the client leaves the card to that settlement. A code, like errAlreadyAnswered.
	errAskWithdrawn = errors.New("ask_withdrawn")
	// errPermissionOptionNotOffered rejects a choice absent from the request, without
	// echoing either identifier.
	errPermissionOptionNotOffered = errors.New("option_not_offered")
	// errElicitationContentInvalid refuses a form answer the ask's schema forbids; the ask stays pending.
	errElicitationContentInvalid = errors.New("elicitation_content_invalid")
	// errRejectionReasonInvalid refuses a deny note over the cap or one paired
	// with turn-approval decisions, which KAS would ignore.
	errRejectionReasonInvalid = errors.New("rejection_reason_invalid")
	// errAlwaysResourceInvalid refuses an always answer with no pattern, a pattern the rule
	// format cannot hold, or a pattern on an answer that saves no rule.
	errAlwaysResourceInvalid = errors.New("always_resource_invalid")
	// errAlwaysReachInvalid refuses a reach the ask did not offer, an allow-only reach on a deny,
	// or a reach on an answer that saves no rule.
	errAlwaysReachInvalid = errors.New("always_reach_invalid")
	// errChatNotCreated is the 409 for a chat absent after a Mutate that
	// reported no error — a client-supplied id naming a tombstoned chat.
	errChatNotCreated = errors.New("chat could not be created")
	ErrChatNotFound   = errors.New("chat not found")
)

func validChatID(id marotte.ChatID) bool {
	return ids.ValidChatID(string(id))
}

// validMessageID reports whether id is safe to echo on SSE and store on disk.
func validMessageID(id string) bool {
	return ids.ValidMessageID(id)
}

// validIdent reports whether s is a safe agent or model identifier.
func validIdent(s string) bool {
	return ids.ValidIdent(s)
}
