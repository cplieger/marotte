package marotte

// Agent user-input question types (kiro-cli 2.14+ _kiro/userInput). With
// `_meta.kiro.userInput:true` declared, KAS forwards the agent's structured question as a JSON-RPC
// request; the reply returns on the request id as a UserInputResult. Mirrors elicitation.go.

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
	Recommended     bool                 `json:"recommended,omitempty"`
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

// UserInputResult is the _kiro/userInput RESPONSE body, built only by UserInputAnswer and
// UserInputDismissed. KAS tells the model a dismissed question chose nothing and approved
// nothing, but an answered reply with no text still reaches it as "User is ready to move on
// to the next phase", which its user_input tool reads as a yes (kirodotdev/Kiro#12637).
type UserInputResult struct {
	Action string `json:"action"`
	Answer string `json:"answer,omitempty"`
}

// UserInputAnswer is the reply carrying the user's own answer text, which must be non-empty.
func UserInputAnswer(text string) UserInputResult {
	return UserInputResult{Action: UserInputActionAnswered, Answer: text}
}

// UserInputDismissed is the reply to a question closed without an answer: a Skip, a steer, a
// Stop, a chat closed or deleted, a run's end, or a question marotte could not show.
func UserInputDismissed() UserInputResult { return UserInputResult{Action: UserInputActionDismissed} }
