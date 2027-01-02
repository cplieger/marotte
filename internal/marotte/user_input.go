package marotte

// Agent user-input question types (kiro-cli 2.14+ _kiro/userInput). With
// `_meta.kiro.userInput:true` declared, KAS forwards the agent's structured question as a JSON-RPC
// request; the answer returns on the request id as {action:"answered", answer:"<text>"}. Mirrors
// elicitation.go.

// UserInputSubOption is one second-level choice under a UserInputOption.
// Sub-options render as a pre-checked multi-select (the TUI's behavior);
// the selected titles fold into the answer text as "Parent [Sub1, Sub2]".
type UserInputSubOption struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// UserInputOption is one selectable answer for a user-input question.
// Recommended marks the option the agent suggests (rendered as a badge).
type UserInputOption struct {
	Title           string               `json:"title"`
	Description     string               `json:"description,omitempty"`
	SubOptionsLabel string               `json:"sub_options_label,omitempty"`
	SubOptions      []UserInputSubOption `json:"sub_options,omitempty"`
	// RecommendationReason is the agent's one line on why it recommends the option.
	RecommendationReason string `json:"recommendation_reason,omitempty"`
	Recommended          bool   `json:"recommended,omitempty"`
}

// UserInputNeededPayload is the payload for type="user_input_needed": the
// agent asked a structured question and awaits an answer. An empty Options
// slice means a free-form question (the client renders a text field).
// RequestID is the user_input_response command's echo (PermissionNeededPayload.RequestID).
type UserInputNeededPayload struct {
	Subagent   *AskSubagent `json:"subagent,omitempty"`
	Question   string       `json:"question"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	// RunID/NodeID: as on PermissionNeededPayload — a workflow step's ask,
	// attributed to its run and node from the step-session registry.
	RunID  string `json:"run_id,omitempty"`
	NodeID string `json:"node_id,omitempty"`
	// SessionID: as on PermissionNeededPayload. Server-side only.
	SessionID string            `json:"-"`
	Options   []UserInputOption `json:"options,omitempty"`
	RequestID int64             `json:"request_id"`
}

// UserInputResult is the _kiro/userInput RESPONSE body, built only by UserInputAnswer,
// UserInputSkipped and UserInputUnanswered. KAS turns an answered action with an empty answer
// into "User is ready to move on to the next phase", which its user_input tool reads as a yes,
// and any other action into one generic no-choice text, so marotte answers every reply with
// its own text and the model can tell a skip from a question nobody saw.
type UserInputResult struct {
	Action string `json:"action"`
	Answer string `json:"answer"`
	// Context is the user's note to the choice in Answer, which KAS hands the model beside it and cuts past 4,000
	// characters.
	Context string `json:"context,omitempty"`
}

// The texts marotte answers a question with when nobody gave an answer, telling the model
// the difference between a person who declined and a question nobody was there to see.
const (
	UserInputSkippedAnswer    = "The user skipped this question without answering. This is not agreement: do not assume yes or choose an option for them."
	UserInputUnansweredAnswer = "This question closed with no answer from the user: the turn was stopped, its run ended, or the question could not be shown. This is not agreement: do not assume yes or choose an option for them."
)

// UserInputAnswer is the reply carrying the user's own answer text, which must be non-empty.
func UserInputAnswer(text string) UserInputResult {
	return UserInputResult{Action: UserInputActionAnswered, Answer: text}
}

// UserInputSkipped is the reply to a question the user saw and skipped.
func UserInputSkipped() UserInputResult { return UserInputAnswer(UserInputSkippedAnswer) }

// UserInputUnanswered is the reply to a question that closed with nobody answering it: a
// Stop, a chat closed or deleted, a run's end, or a question marotte could not show.
func UserInputUnanswered() UserInputResult { return UserInputAnswer(UserInputUnansweredAnswer) }

// IsUserInputNonAnswer reports whether text is one of marotte's not-an-answer texts.
func IsUserInputNonAnswer(text string) bool {
	return text == UserInputSkippedAnswer || text == UserInputUnansweredAnswer
}
