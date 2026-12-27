package marotte

// Wire shapes for POST /api/command; routing lives in agent/command.go.

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// CommandType identifies the kind of client command posted to /api/command.
type CommandType string

// Command type constants; each is a key in agent/command.go's dispatch map.
const (
	CmdCreateChat          CommandType = "create_chat"
	CmdResumeSession       CommandType = "resume_session"
	CmdForkChat            CommandType = "fork_chat"
	CmdPrompt              CommandType = "prompt"
	CmdCancel              CommandType = "cancel"
	CmdDeleteChat          CommandType = "delete_chat"
	CmdSwitchModel         CommandType = "switch_model"
	CmdPermissionResponse  CommandType = "permission_response"
	CmdElicitationResponse CommandType = "elicitation_response"
	CmdUserInputResponse   CommandType = "user_input_response"
	CmdRewindChat          CommandType = "rewind_chat"
	CmdCompact             CommandType = "compact"
	CmdSetEffort           CommandType = "set_effort"
	CmdSetThinking         CommandType = "set_thinking"
	CmdSetDraft            CommandType = "set_draft"
	CmdSetAttachments      CommandType = "set_attachments"
	CmdSuggestDraft        CommandType = "suggest_draft"
	CmdSetMode             CommandType = "set_mode"
	CmdSetSupervisedMode   CommandType = "set_supervised_mode"
	CmdSetSecurityProfile  CommandType = "set_security_profile"
	CmdSetChatMessaging    CommandType = "set_chat_messaging"
	CmdSteer               CommandType = "steer"
	CmdSteerClear          CommandType = "steer_clear"
	CmdQueuePrompt         CommandType = "queue_prompt"
	CmdUnqueuePrompt       CommandType = "unqueue_prompt"
	CmdSendQueuedNow       CommandType = "send_queued_now"
	CmdResumeQueue         CommandType = "resume_queue"
	CmdRenameChat          CommandType = "rename_chat"
	// CmdSteerRemove drops ONE waiting steer: KAS has no per-steer verb, so the
	// server clears the buffer and resends the others together, in order.
	CmdSteerRemove CommandType = "steer_remove"
	// The tab commands. Membership is a mutation, so it rides this envelope
	// rather than a second REST surface with its own failure semantics.
	CmdOpenTab     CommandType = "open_tab"
	CmdCloseTab    CommandType = "close_tab"
	CmdReorderTabs CommandType = "reorder_tabs"
	CmdPinTab      CommandType = "pin_tab"
	CmdReparentTab CommandType = "reparent_tab"
	// CmdAckTab records that the reader has seen a chat or run tab up to a read position.
	// Payload: AckTabCommand.
	CmdAckTab CommandType = "ack_tab"
	// CmdApproveSpecPhase records a human sign-off on one phase of a spec. It is
	// a COMMAND rather than a REST POST because invariant 1 puts every mutation
	// through this envelope; its chat_id is EMPTY, because a spec is
	// workspace-global rather than a chat's.
	CmdApproveSpecPhase CommandType = "approve_spec_phase"
	// CmdMergeTangent summarizes a tangent (chat_id) and hands the summary to the chat it was
	// forked from. Payload: MergeTangentCommand.
	CmdMergeTangent CommandType = "merge_tangent"
	// The Bot commands, each refused 409 bot_not_found on a chat with no bot block.
	CmdBotSave        CommandType = "bot_save"
	CmdBotSetPaused   CommandType = "bot_set_paused"
	CmdBotClearMemory CommandType = "bot_clear_memory"
	// CmdBotRuleRunNow fires one of a Bot's rules now. Payload: BotRuleRunNowCommand.
	CmdBotRuleRunNow CommandType = "bot_rule_run_now"
	// CmdEditContext edits the chat session's context files. Payload: EditContextCommand; reply: EditContextResult.
	CmdEditContext CommandType = "edit_context"
	// CmdDismissCodeReview takes a review off the chat's Kiro reviewer list. Payload: DismissCodeReviewCommand.
	CmdDismissCodeReview CommandType = "dismiss_code_review"
)

// ClientCommand is the envelope for every command the browser posts. Type
// determines how Payload unmarshals; idempotency is the Idempotency-Key header
// (internal/server/idempotency.go), never a body field. A payload's own
// request_id means something else: the id of the ask being answered.
type ClientCommand struct {
	// From is set by the dispatcher on a command another program sent; nil on a page's. Server-only.
	From   *Caller     `json:"-"`
	Type   CommandType `json:"type"`
	ChatID ChatID      `json:"chat_id,omitempty"`
	// Caller is the optional name a program sending a prompt, steer or queued prompt gives itself (From.Label).
	Caller  string          `json:"caller,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// PromptCommand is the payload for type="prompt". Text or at least one attachment is required; Text
// is capped at 512 KiB (413), Attachments at MaxAttachments (413) of MaxAttachmentPathBytes each
// (400), each confined before it is read.
//
// DisplayText labels a message marotte wrote on the user's behalf (a spec Run, a deferral, a
// tangent merge): the transcript shows it with the text one click away, and KAS records it as the
// message's label. A typed message never carries one.
type PromptCommand struct {
	// Caller is the dispatcher's ClientCommand.From: an API caller's prompt. Server-only.
	Caller      *Caller `json:"-"`
	Text        string  `json:"text"`
	MessageID   string  `json:"message_id"`
	Model       string  `json:"model,omitempty"`
	DisplayText string  `json:"display_text,omitempty"`
	// InterruptMode is what the prompt does beside a running turn; empty leaves it to the interrupt_mode setting.
	InterruptMode InterruptMode `json:"interrupt_mode,omitempty"`
	Attachments   []Attachment  `json:"attachments,omitempty"`
	// ReviewDecisions answers a Kiro reviewer iteration: KAS replaces Text with its own instruction built from it.
	ReviewDecisions *ReviewDecisions `json:"review_decisions,omitempty"`
	// Parts is QueuedPrompt.Parts for the prompt's row. Server-only.
	Parts []PromptPart `json:"-"`
	// PromptOnly marks text only a prompt carries (a catalog command, a context reference): it is never steered.
	// A queued row is sent as its own prompt, so it may queue.
	PromptOnly bool `json:"prompt_only,omitempty"`
	// ForAgent marks a server-authored prompt whose answer an agent reads, so the user's output
	// style is withheld from it. Server-only: no client payload can set it.
	ForAgent bool `json:"-"`
	// Composer marks a prompt as sent from marotte's message box; typedAt reads it.
	Composer bool `json:"composer,omitempty"`
	// Typed is QueuedPrompt.Typed for the prompt's row. Server-only.
	Typed bool `json:"-"`
}

// ReviewChoice is what the reader decided for one Kiro reviewer finding.
type ReviewChoice string

// The choices KAS's codeReviewDecisions takes.
const (
	ReviewFix     ReviewChoice = "fix"
	ReviewAccept  ReviewChoice = "accept"
	ReviewRespond ReviewChoice = "respond"
)

// MaxReviewNoteUnits is KAS's cap on a decision's note, counted in UTF-16 units as zod's string max is.
const MaxReviewNoteUnits = 1000

var reviewIDRe = regexp.MustCompile(`^rev-[0-9a-f]{24}$`)

var findingIDRe = regexp.MustCompile(`^f-[0-9a-f]{16}$`)

// ValidReviewID is KAS's own review id check.
func ValidReviewID(id string) bool { return reviewIDRe.MatchString(id) }

// ReviewDecisions answers one iteration of a Kiro reviewer review, finding by finding; a finding it leaves out is
// left as it is.
type ReviewDecisions struct {
	ReviewID        string           `json:"review_id"`
	Decisions       []ReviewDecision `json:"decisions"`
	Iteration       int              `json:"iteration"`
	IterationBudget int              `json:"iteration_budget"`
}

// ReviewDecision is one finding's choice; Note is what a respond asks of the agent.
type ReviewDecision struct {
	FindingID string       `json:"finding_id"`
	Choice    ReviewChoice `json:"choice"`
	Note      string       `json:"note,omitempty"`
}

// Valid applies KAS's codeReviewDecisions rules, so KAS never refuses a set marotte took, and refuses a finding named
// twice, which KAS would list twice in its instruction.
func (d *ReviewDecisions) Valid() error {
	if !ValidReviewID(d.ReviewID) {
		return errors.New("review_decisions.review_id is not a Kiro reviewer review id")
	}
	if d.Iteration < 1 || d.IterationBudget < 1 {
		return errors.New("review_decisions needs an iteration and an iteration budget of at least 1")
	}
	if len(d.Decisions) == 0 {
		return errors.New("review_decisions holds no decision")
	}
	seen := make(map[string]struct{}, len(d.Decisions))
	for i := range d.Decisions {
		dec := &d.Decisions[i]
		if !findingIDRe.MatchString(dec.FindingID) {
			return errors.New("review_decisions names a finding id that is not a Kiro reviewer finding id")
		}
		if _, dup := seen[dec.FindingID]; dup {
			return fmt.Errorf("review_decisions names finding %s twice", dec.FindingID)
		}
		seen[dec.FindingID] = struct{}{}
		if dec.Choice != ReviewFix && dec.Choice != ReviewAccept && dec.Choice != ReviewRespond {
			return fmt.Errorf("review_decisions gives finding %s a choice other than fix, accept or respond", dec.FindingID)
		}
		if utf16Len(dec.Note) > MaxReviewNoteUnits {
			return fmt.Errorf("the note on finding %s is longer than %d characters", dec.FindingID, MaxReviewNoteUnits)
		}
		if dec.Choice == ReviewRespond && strings.TrimFunc(dec.Note, ecmaSpace) == "" {
			return fmt.Errorf("the reply on finding %s needs a note", dec.FindingID)
		}
	}
	return nil
}

// Equal reports whether d and o are the same decisions; nil equals only nil.
func (d *ReviewDecisions) Equal(o *ReviewDecisions) bool {
	if d == nil || o == nil {
		return d == o
	}
	return d.ReviewID == o.ReviewID && d.Iteration == o.Iteration && d.IterationBudget == o.IterationBudget &&
		slices.Equal(d.Decisions, o.Decisions)
}

// ecmaSpace is the set String.prototype.trim removes, which KAS's blank-note check uses: unicode.IsSpace differs
// on U+FEFF and U+0085.
func ecmaSpace(r rune) bool { return (unicode.IsSpace(r) || r == '\uFEFF') && r != '\u0085' }

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += max(1, utf16.RuneLen(r))
	}
	return n
}

// Attachment is a file staged beside a prompt; its extension decides whether it
// travels as a document content block or as a text path reference.
type Attachment struct {
	Path string `json:"path"` // workspace-relative
	Name string `json:"name"`
}

// CreateChatCommand is the payload for type="create_chat".
//
// Name is optional, capped at maxChatNameBytes, defaulting to "New
// conversation". Model is optional (validIdent). Invalid input returns HTTP 400.
type CreateChatCommand struct {
	Name  string `json:"name,omitempty"`
	Model string `json:"model,omitempty"`
	// OpID correlates every attempt of one create gesture, so a repeat resolves
	// to the chat the first attempt made. Optional; unlike Idempotency-Key it
	// covers the fall-through past that cache's TTL (command/create_ledger.go).
	OpID string `json:"op_id,omitempty"`
	// Bot creates a Bot draft: the record carries a bot block from creation, on the Bot role, named "New Bot".
	Bot bool `json:"bot,omitempty"`
}

// MergeTangentCommand is the payload for type="merge_tangent". OpID is required (an identifier,
// else 400), client-minted and echoed on the merge's terminal frame (tangent_merged, or its
// tangent_merge_failed error), so a device follows only the attempt it asked for. The reply and
// GET /api/chats/{id}/merges/{op_id} both answer the op's state (command/tangent_merge_record.go).
type MergeTangentCommand struct {
	OpID string `json:"op_id"`
}

// ResumeSessionCommand is the payload for type="resume_session": adopt a KAS
// session as a new chat, bound to SessionID at creation so the next bridge takes
// the session/load path and the replay projection supplies the transcript.
type ResumeSessionCommand struct {
	// SessionID is the KAS session to adopt. Validated with kirocli.ParseSessionID.
	SessionID string `json:"session_id"`
	// Name seeds the chat title, normally the session title KAS reported.
	Name string `json:"name,omitempty"`
	// OpID correlates every attempt of one resume. See CreateChatCommand.OpID.
	OpID string `json:"op_id,omitempty"`
}

// ForkChatCommand is the payload for type="fork_chat": a TANGENT that starts with the parent's
// conversation up to its head or up to a named turn, and diverges, nothing syncing the two
// afterwards. The new chat's id is minted server-side and returned.
type ForkChatCommand struct {
	ParentChatID ChatID `json:"parent_chat_id"`
	Title        string `json:"title,omitempty"`
	// MessageID, when set, is the user prompt whose turn the tangent ends after (Branch from
	// here); empty forks at the head.
	MessageID string `json:"message_id,omitempty"`
	// OpID correlates every attempt of one fork; without it a retry would fork
	// again, producing a second session and chat. See CreateChatCommand.OpID.
	OpID string `json:"op_id,omitempty"`
}

// ForkOutcomeFresh and ForkOutcomeForked are the two paths fork_chat can take.
// `forked` means KAS returned a session id carrying the parent's context;
// `fresh` means the tangent holds none of the parent's conversation: a head
// fork KAS refused, or a forked session retired before its history loaded.
const (
	ForkOutcomeForked = "forked"
	ForkOutcomeFresh  = "fresh"
)

// SwitchModelCommand is the payload for type="switch_model". A live session is
// switched in place; a chat with no live session records the pick, and its next
// session opens on it.
type SwitchModelCommand struct {
	// Empty names the model in force; "auto" is KAS's Auto model.
	Model string `json:"model,omitempty"`
	// Effort is the tier this pick sets: empty keeps a tier parked with Model, else the chat's
	// level; a level replaces it; SwitchEffortOff drops a parked one, turns no thinking on, and
	// turns the running session's thinking off at once. On the model in force a level is set in
	// place as set_effort sets it (refused when that model lacks it), and a level or
	// SwitchEffortOff there cancels a switch parked on another model, in the same request; empty
	// changes nothing.
	Effort EffortLevel `json:"effort,omitempty"`
}

// SwitchEffortOff is the switch Effort for the slider's Off stop. It fails Valid, so no tier
// can carry its name.
const SwitchEffortOff EffortLevel = "thinking:off"

// PermissionResponseCommand is the payload for type="permission_response".
type PermissionResponseCommand struct {
	// FileDecisions answers a TURN APPROVAL: action id → accept. KAS treats an
	// OMITTED id as a reject, so the client sends a decision per offered file.
	FileDecisions map[string]bool `json:"file_decisions,omitempty"`
	OptionID      string          `json:"option_id"`
	// RejectionReason is the user's note on a deny, at most
	// MaxRejectionReasonRunes once trimmed. Never paired with FileDecisions.
	RejectionReason string `json:"rejection_reason,omitempty"`
	// AlwaysResource is the pattern an allow_always or reject_always answer saves as a
	// rule, required with those options and refused with any other.
	AlwaysResource string `json:"always_resource,omitempty"`
	// AlwaysReach is what that rule covers: one of the ask's Consent.Reaches, AlwaysReachUser when
	// empty, and AlwaysReachUser alone on a reject_always answer. Refused with any other answer.
	AlwaysReach AlwaysReach `json:"always_reach,omitempty"`
	RequestID   int64       `json:"request_id"`
}

// MaxRejectionReasonRunes caps a deny note, matching the TUI's own cap.
const MaxRejectionReasonRunes = 1000

// ElicitationResponseCommand is the payload for type="elicitation_response".
// RequestID echoes the elicitation_needed event. Action is "accept" | "decline"
// | "cancel"; Content carries the filled form values on accept only. Content is
// decoded and re-encoded, never relayed as bytes: kiro-cli answers nothing to a
// line holding a lone surrogate escape or an invalid UTF-8 byte, and decoding
// turns both into U+FFFD.
type ElicitationResponseCommand struct {
	Content   map[string]any `json:"content,omitempty"`
	Action    string         `json:"action"`
	RequestID int64          `json:"request_id"`
}

// UserInputActionAnswered and UserInputActionDismissed are the accepted actions
// for type="user_input_response". Dismissed is the client's Skip, which the server
// answers KAS with as UserInputSkipped, never as a dismissed action.
const (
	UserInputActionAnswered  = "answered"
	UserInputActionDismissed = "dismissed"
)

// UserInputResponseCommand is the payload for type="user_input_response".
// RequestID echoes the user_input_needed event. Answer is the answer TEXT
// (kiro-cli's contract is a plain string): an option's title, "Title [Sub1,
// Sub2]" for sub-options, or the typed text. Required when Action is "answered".
type UserInputResponseCommand struct {
	Action    string `json:"action"`
	Answer    string `json:"answer,omitempty"`
	RequestID int64  `json:"request_id"`
}

// RewindChatCommand is the payload for type="rewind_chat": revert THIS chat to a past turn,
// dropping the addressed message and everything after it and rolling the files back. MessageID must
// name a USER message, which KAS's revert verb enforces.
type RewindChatCommand struct {
	MessageID string `json:"message_id"`
	// Confirmed says the reader was told which live runs the cut would stop and
	// chose to go on. Without it a cut holding a live run's launch answers 409
	// naming the runs, and nothing is reverted.
	Confirmed bool `json:"confirmed,omitempty"`
}

// SetEffortCommand is the payload for type="set_effort", applying a reasoning
// effort level to the active session.
type SetEffortCommand struct {
	// Level is a tier id from the model's own catalog, shape-validated only:
	// KAS owns the vocabulary.
	Level EffortLevel `json:"level"`
}

// SetDraftCommand is the payload for type="set_draft": this chat's unsent composer text, capped at
// MaxDraftBytes. Empty is a value (how a message clears); a no-op on a chat that is not a server
// record yet.
type SetDraftCommand struct {
	Text string `json:"text"`
}

// SuggestDraftCommand is the payload for type="suggest_draft": an MCP App view's suggested message, placed in the
// chat's draft only while that draft is empty, so it never replaces words another device saved. Source names the
// app's server, which the composer shows until the draft is edited, sent or cleared.
type SuggestDraftCommand struct {
	Text   string `json:"text"`
	Source string `json:"source"`
}

// SetAttachmentsCommand is the payload for type="set_attachments": the WHOLE list of paths staged
// beside the draft, every time, since a per-file delta would need an ordering the wire lacks. Empty
// is a value; a no-op like set_draft.
type SetAttachmentsCommand struct {
	Paths []string `json:"paths"`
}

// SetModeCommand is the payload for type="set_mode". ModeID names an entry in
// the workspace mode catalog — bundled workflow modes and workspace custom agents
// alike. Applied to a live session in place; for a chat whose bridge has not
// started the mode is persisted and applied at session/new (SessionOpts.Mode).
type SetModeCommand struct {
	ModeID string `json:"mode_id"`
}

// SetThinkingCommand is the payload for type="set_thinking": the effort slider's
// Off stop sends false; picking any effort tier turns thinking back on through
// set_effort itself.
type SetThinkingCommand struct {
	Enabled bool `json:"enabled"`
}

// SetChatMessagingCommand is the payload for type="set_chat_messaging": the chat's own messages-between-chats
// choice, which takes effect only while the Settings switch is on.
type SetChatMessagingCommand struct {
	Enabled bool `json:"enabled"`
}

// RenameChatCommand is the payload for type="rename_chat": the user's own name for
// the chat, at most MaxUserChatNameUnits UTF-16 code units after sanitizing.
type RenameChatCommand struct {
	Name string `json:"name"`
}

// BotSaveCommand is the payload for type="bot_save": the Bot's whole setup, written in one record write.
// Field order is fieldalignment's.
type BotSaveCommand struct {
	// Supervised is written through the supervised switch's path; nil leaves it as it is.
	Supervised *bool  `json:"supervised,omitempty"`
	Name       string `json:"name"`
	Goal       string `json:"goal"`
	Steering   string `json:"steering,omitempty"`
	// Model and Effort go through the model pill's switch when they differ from BotSetup's; empty keeps it.
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Rules is the Bot's whole rule list in the user's order; absent keeps the stored rules, empty deletes them.
	Rules []BotRuleSave `json:"rules,omitempty"`
	// BaseVersion is the Bot.SpecVersion the page loaded; another answers 409 bot_changed and saves nothing.
	// bot_supervised, whatever its status, leaves the base stale, and so does a refused model pick whose stop already
	// landed; the page reloads the setup after any refused save that is not 400 or 409 bot_changed.
	BaseVersion int  `json:"base_version"`
	Memory      bool `json:"memory"`
	// Start on a draft stamps started_at and sends the kickoff prompt; on a started Bot it is ignored.
	Start bool `json:"start,omitempty"`
}

// BotRuleSave is one rule of a bot_save: RuleID is the id the client minted, which names a kept rule or a new one.
// Spec is a rule.Spec, decoded strictly so an unknown or server-held field is refused at its path.
type BotRuleSave struct {
	RuleID string          `json:"rule_id"`
	Spec   json.RawMessage `json:"spec"`
}

// BotRuleRunNowCommand is the payload for type="bot_rule_run_now"; OpID makes the press its event id.
type BotRuleRunNowCommand struct {
	RuleID string `json:"rule_id"`
	OpID   string `json:"op_id"`
}

// BotSetPausedCommand is the payload for type="bot_set_paused". bot_clear_memory has no payload.
type BotSetPausedCommand struct {
	Paused bool `json:"paused"`
}

// EditContextCommand is the payload for type="edit_context". Subcommand is a SessionContext* value; add and remove
// take 1 to MaxContextPaths paths, each resolved against the workspace (a leading "~/" against the home directory),
// and show and clear take none. Force, on add only, pins a path that does not exist yet.
type EditContextCommand struct {
	Subcommand string   `json:"subcommand"`
	Paths      []string `json:"paths,omitempty"`
	Force      bool     `json:"force,omitempty"`
}

// MaxContextPaths caps one edit_context's paths; each is one engine call.
const MaxContextPaths = 40

// EditContextResult is the edit_context reply: one line per path, or one for show and clear, in the order sent.
type EditContextResult struct {
	Lines []ContextFileLine `json:"lines"`
	// Entries are the session's context files, filled by a show that succeeded.
	Entries []ContextFileEntry `json:"entries,omitempty"`
}

// ContextFileLine is one edit's outcome: KAS's message, or marotte's reason for a path it did not send.
type ContextFileLine struct {
	// Path is the resolved path the line is about; empty for show and clear.
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
	Success bool   `json:"success"`
}

// MaxUserChatNameUnits caps a user rename in UTF-16 code units, the unit an HTML
// input's maxlength counts.
const MaxUserChatNameUnits = 128

// kasTitleCap is KAS's own title cap, in JS string length (UTF-16 code units).
const kasTitleCap = 80

// KASStoredTitle is the title KAS keeps for a rename to name: trimmed, and past 80
// UTF-16 code units cut to 77 plus "...". A reconcile compares against this, never
// against name, or a long name would re-rename on every load.
func KASStoredTitle(name string) string {
	t := strings.TrimSpace(name)
	units := utf16.Encode([]rune(t))
	if len(units) <= kasTitleCap {
		return t
	}
	return string(utf16.Decode(units[:kasTitleCap-3])) + "..."
}

// EffortLevel is a typed enum for reasoning effort levels.
type EffortLevel string

// Well-known effort levels, used where marotte itself picks a tier. Not the
// valid set: the per-model catalog owns which tiers exist.
const (
	effortXHigh EffortLevel = "xhigh"
	EffortMax   EffortLevel = "max"
)

// Valid reports whether e is plausibly an effort-level id: a short lowercase token (letter first;
// letters, digits, hyphens; at most 32 bytes). A shape check, not a closed set: the vocabulary is
// per model and upstream-owned.
func (e EffortLevel) Valid() bool {
	if len(e) == 0 || len(e) > 32 {
		return false
	}
	for i := range len(e) {
		c := e[i]
		switch {
		case c >= 'a' && c <= 'z':
		case i > 0 && (c == '-' || (c >= '0' && c <= '9')):
		default:
			return false
		}
	}
	return true
}

// SetSupervisedModeCommand is the payload for type="set_supervised_mode".
// Records the chat's supervised choice and, on a running session, sets KAS's
// `autopilot` config option. It gates nothing itself: KAS holds the turn's writes
// and asks for one approval, so there is no marotte-side queue to drain.
type SetSupervisedModeCommand struct {
	Enabled bool `json:"enabled"`
}

// SetSecurityProfileCommand is the payload for type="set_security_profile": a policyfile profile id for this chat's
// session. A run's subject is refused.
type SetSecurityProfileCommand struct {
	Profile string `json:"profile"`
}

// SteerCommand is the payload for type="steer": a message that joins the RUNNING turn, merged by
// KAS at the next node boundary. Text is required, trimmed and capped at maxSteerBytes.
type SteerCommand struct {
	Text      string `json:"text"`
	MessageID string `json:"message_id"`
	// Composer is PromptCommand.Composer.
	Composer bool `json:"composer,omitempty"`
}

// SteerRemoveCommand is the payload for type="steer_remove". SteerID is the key of
// a dock row the user sent; the user's rows kept are resent together, in order.
// Queue moves the row to the chat's queue instead of deleting it.
type SteerRemoveCommand struct {
	SteerID string `json:"steer_id"`
	Queue   bool   `json:"queue,omitempty"`
}

// CancelCommand is the payload for type="cancel". Target is the run entry the stop is for (RunView.Cancel); a
// target that is not a live turn starting or running stops nothing, and an absent one stops what RunView.Cancel
// names. Lead is the key of the dock row the stop is for: the unread steers the stop resends go out with it first.
type CancelCommand struct {
	Target string `json:"target,omitempty"`
	Lead   string `json:"lead,omitempty"`
}

// QueuePromptCommand is the payload for type="queue_prompt": a message held for
// the end of the running turn. Text and MessageID follow PromptCommand's rules;
// Attachments are capped at MaxAttachments and read when the row is sent; DisplayText is
// PromptCommand's.
type QueuePromptCommand struct {
	Text        string       `json:"text"`
	MessageID   string       `json:"message_id"`
	DisplayText string       `json:"display_text,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	// Composer is PromptCommand.Composer.
	Composer bool `json:"composer,omitempty"`
}

// UnqueuePromptCommand is the payload for type="unqueue_prompt". An id no row
// carries is success: two devices can discard one row.
type UnqueuePromptCommand struct {
	MessageID string `json:"message_id"`
}

// DismissCodeReviewCommand is the payload for type="dismiss_code_review". A review the chat's list does not hold is
// success: two devices can dismiss one row.
type DismissCodeReviewCommand struct {
	ReviewID string `json:"review_id"`
}

// SendQueuedNowCommand is the payload for type="send_queued_now": the row goes next,
// ahead of the other queued rows, which keep their order. Stop is the run.cancel the
// row's arrow was drawn against: that turn is stopped while it is still the lone live
// turn, and a stop naming no live entry, or one no longer the lone live turn, stops
// nothing. An absent Stop names RunView.Cancel's target under the same rule. With
// nothing live the row is sent at once. An id no row carries, or a row already
// sending, stops nothing; a held row is a 409 held.
type SendQueuedNowCommand struct {
	MessageID string `json:"message_id"`
	Stop      string `json:"stop,omitempty"`
}

// OpenTabCommand is the payload for type="open_tab": open a tab for something that already exists.
// It never mints, so (Kind, Ref) is a key; an already-open (Kind, Ref) mutates nothing and emits no
// event.
type OpenTabCommand struct {
	// Kind must be one of the nine (TabKind.Valid).
	Kind TabKind `json:"kind"`
	// Ref is required for every kind but a singleton, where it must be empty. A
	// chat ref is checked against the chat store, which is what makes an open
	// racing a delete a refusal rather than a tab pointing at nothing.
	Ref string `json:"ref,omitempty"`
	// Parent names an already-open tab to hang this one under; one that is not
	// open promotes the new tab to top level rather than refusing it.
	Parent string `json:"parent,omitempty"`
	// OpID correlates the frame this open produces with the dispatch that asked
	// for it. See CreateChatCommand.OpID.
	OpID string `json:"op_id,omitempty"`
	// Owns means closing this tab tears down what it shows. The client decides,
	// because only the caller knows whether it launched the thing.
	Owns bool `json:"owns,omitempty"`
}

// CloseTabCommand is the payload for type="close_tab". Closing an id that is not open is not an
// error. For a CHAT tab it also runs the chat teardown and keeps the record under retention.
type CloseTabCommand struct {
	// Impact is what the page's confirmation named; when present the close commits only if it covers what the
	// close stops, else it answers 409 close_impact_changed with the server's impact. Absent is unchecked.
	Impact *CloseImpact `json:"impact,omitempty"`
	// Record and Bot, required on delete_chat, are the record and kind the press read: the chat is deleted only while
	// it is that record (Chat.Record) of that kind, at SpecVersion when it is set, else 409 chat_replaced or
	// bot_changed; no record at the id is 409 chat_not_found.
	SpecVersion *int      `json:"spec_version,omitempty"`
	Record      *RecordID `json:"record,omitempty"`
	Bot         *bool     `json:"bot,omitempty"`
	ID          string    `json:"id"`
	OpID        string    `json:"op_id,omitempty"`
}

// CloseImpact is the work a close stops, one entry per chat tab it takes. delete_chat carries it too, for the
// chats under the deleted chat's tabs.
type CloseImpact struct {
	Chats []ChatWork `json:"chats"`
}

// ChatWork names what closing one chat stops, every item by its id: a count could not tell the reply a dialog
// named from another device's new reply in the same chat.
type ChatWork struct {
	Ref string `json:"ref"`
	// Turns are open turn ids, prompt message ids, and "res:<n>" ids naming a prompt admitted with no turn yet.
	Turns  []string `json:"turns"`
	Asks   []string `json:"asks"`
	Runs   []string `json:"runs"`
	Steers []string `json:"steers"`
	Queued []string `json:"queued"`
	// Children are the sub-agent sessions still working, which closing the chat's session stops.
	Children []string `json:"children"`
}

// ReorderTabsCommand is the payload for type="reorder_tabs": the whole expanded order, every open
// tab once. No base-version precondition: the exact-set check is sufficient, and a version one
// would discard a valid drag.
type ReorderTabsCommand struct {
	OpID  string   `json:"op_id,omitempty"`
	Order []string `json:"order"`
}

// PinTabCommand is the payload for type="pin_tab". Idempotent in both
// directions: a tab already in that state bumps no version and emits nothing.
// Order, sent by a drop between sections, is the whole expanded order the tab lands
// in, held to ReorderTabsCommand's exact set; absent keeps the order.
type PinTabCommand struct {
	ID     string   `json:"id"`
	OpID   string   `json:"op_id,omitempty"`
	Order  []string `json:"order,omitempty"`
	Pinned bool     `json:"pinned"`
}

// AckTabCommand is the payload for type="ack_tab": the reader has seen a chat or run tab up to
// Seen, a read position the server sent. The server clamps Seen to the position the tab's state
// names now, and a value not past the stored one is a no-op; the reply's `seen` is what is stored.
type AckTabCommand struct {
	ID   string `json:"id"`
	OpID string `json:"op_id,omitempty"`
	Seen uint64 `json:"seen"`
}

// ReparentTabCommand is the payload for type="reparent_tab": hang an open tab
// under an open chat tab. Idempotent when the parent is unchanged; 404 for an
// id that is not open, 409 when Parent is not an open chat tab.
type ReparentTabCommand struct {
	ID     string `json:"id"`
	Parent string `json:"parent"`
	OpID   string `json:"op_id,omitempty"`
}

// ApproveSpecPhaseCommand is the payload for type="approve_spec_phase": a human approved Phase of
// the spec at Dir, as it was at Hash. Hash is a compare-and-swap precondition the handler
// re-checks, not a value it trusts.
type ApproveSpecPhaseCommand struct {
	Dir   string `json:"dir"`
	Phase string `json:"phase"`
	Hash  string `json:"hash"`
}
