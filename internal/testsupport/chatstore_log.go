package testsupport

import (
	"context"

	"github.com/cplieger/marotte/internal/marotte"
)

// The fake holds no entry log, so log reads answer as an empty log does.

// PromptTexts answers no prompts.
func (*RecordingChatStore) PromptTexts(context.Context, marotte.ChatID) ([]string, error) {
	return nil, nil
}

// EmptyCompactions answers zero.
func (*RecordingChatStore) EmptyCompactions(context.Context, marotte.ChatID) (int, error) {
	return 0, nil
}

// UnsettledWorkflowMessages answers none.
func (*RecordingChatStore) UnsettledWorkflowMessages(context.Context, marotte.ChatID) ([]marotte.WorkflowMessage, error) {
	return nil, nil
}

// AwaitsRunName answers false.
func (*RecordingChatStore) AwaitsRunName(context.Context, marotte.ChatID, string) (bool, error) {
	return false, nil
}

// WakeCauses answers none.
func (*RecordingChatStore) WakeCauses(context.Context, marotte.ChatID, string) (marotte.WakeCauses, error) {
	return marotte.WakeCauses{}, nil
}

// DepartedName answers false: the fake keeps no tombstone.
func (*RecordingChatStore) DepartedName(marotte.ChatID) (string, bool) { return "", false }
