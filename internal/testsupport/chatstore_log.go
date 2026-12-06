package testsupport

import (
	"context"
	"fmt"

	"github.com/cplieger/marotte/internal/marotte"
)

// Neither fake holds an entry log, so log reads answer as an empty log does.

// PromptTexts answers no prompts.
func (*RecordingChatStore) PromptTexts(context.Context, marotte.ChatID) ([]string, error) {
	return nil, nil
}

// EmptyCompactions answers zero.
func (*RecordingChatStore) EmptyCompactions(context.Context, marotte.ChatID) (int, error) {
	return 0, nil
}

// PromptTexts answers no prompts.
func (*InMemoryChatStore) PromptTexts(context.Context, marotte.ChatID) ([]string, error) {
	return nil, nil
}

// EmptyCompactions answers zero.
func (*InMemoryChatStore) EmptyCompactions(context.Context, marotte.ChatID) (int, error) {
	return 0, nil
}

// UnsettledWorkflowMessages answers none.
func (*RecordingChatStore) UnsettledWorkflowMessages(context.Context, marotte.ChatID) ([]marotte.WorkflowMessage, error) {
	return nil, nil
}

// UnsettledWorkflowMessages answers none.
func (*InMemoryChatStore) UnsettledWorkflowMessages(context.Context, marotte.ChatID) ([]marotte.WorkflowMessage, error) {
	return nil, nil
}

// AwaitsRunName answers false.
func (*RecordingChatStore) AwaitsRunName(context.Context, marotte.ChatID, string) (bool, error) {
	return false, nil
}

// AwaitsRunName answers false.
func (*InMemoryChatStore) AwaitsRunName(context.Context, marotte.ChatID, string) (bool, error) {
	return false, nil
}

// WakeCauses answers none.
func (*RecordingChatStore) WakeCauses(context.Context, marotte.ChatID, string) (marotte.WakeCauses, error) {
	return marotte.WakeCauses{}, nil
}

// WakeCauses answers none.
func (*InMemoryChatStore) WakeCauses(context.Context, marotte.ChatID, string) (marotte.WakeCauses, error) {
	return marotte.WakeCauses{}, nil
}

// DepartedName answers false: neither fake keeps a tombstone.
func (*InMemoryChatStore) DepartedName(marotte.ChatID) (string, bool) { return "", false }

// DepartedName answers false: neither fake keeps a tombstone.
func (*RecordingChatStore) DepartedName(marotte.ChatID) (string, bool) { return "", false }

// Revert refuses: an empty log holds no turn to revert to.
func (*InMemoryChatStore) Revert(_ context.Context, id marotte.ChatID, turn, _ string) (record *marotte.Entry, minted []*marotte.Entry, err error) {
	return nil, nil, fmt.Errorf("testsupport: chat %s holds no turn %q", id, turn)
}

// PromptTarget answers no prompt.
func (*InMemoryChatStore) PromptTarget(context.Context, marotte.ChatID, string) (marotte.PromptTarget, bool, error) {
	return marotte.PromptTarget{}, false, nil
}

// PromptReceipt answers a prompt the log never held.
func (*InMemoryChatStore) PromptReceipt(context.Context, marotte.ChatID, string) (marotte.PromptReceipt, error) {
	return marotte.PromptReceipt{}, nil
}

// ReadBound answers 0: this store holds no log, so no read position.
func (*InMemoryChatStore) ReadBound(context.Context, marotte.ChatID) (uint64, error) {
	return 0, nil
}

// PromptAttachmentPaths answers no paths.
func (*InMemoryChatStore) PromptAttachmentPaths(context.Context, marotte.ChatID, string) ([]string, error) {
	return nil, nil
}

// TurnCount is the header's turn_count, as the real store reads it.
func (s *InMemoryChatStore) TurnCount(ctx context.Context, id marotte.ChatID) (n uint64, found bool, err error) {
	c, found, err := s.Lookup(ctx, id)
	if !found || err != nil {
		return 0, found, err
	}
	return uint64(max(c.TurnCount, 0)), true, nil
}
