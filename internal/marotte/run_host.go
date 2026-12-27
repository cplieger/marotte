package marotte

import "strings"

// runHostChatPrefix namespaces the synthetic chat id a parentless run's host session registers under, which has no
// chat file. Real ids are `c-*`, so the two never collide.
const runHostChatPrefix = "run:"

// RunHostAgentID is the mode id of the client agent every run host session runs on.
const RunHostAgentID = "marotte-run-host"

// RunHostAgent is the agent a run host session runs on. KAS wakes a run's parent in process for a step's note or
// question and for the run's end, and no ACP call stops it, so the host declares no tool, MCP config or power: a
// woken turn can only answer.
func RunHostAgent() ClientCustomAgent {
	return ClientCustomAgent{
		ID:          RunHostAgentID,
		Description: "Holds a workflow run marotte launched",
		Prompt:      "You hold a workflow run and have no tools. Whatever arrives, reply with the single word: noted.",
	}
}

// RunHostChatID is the chat id of the run host session holding workflowID.
func RunHostChatID(workflowID string) ChatID {
	return ChatID(runHostChatPrefix + workflowID)
}

// IsRunHostChat reports whether chatID is a run host session's rather than a chat's.
func IsRunHostChat(chatID ChatID) bool {
	return strings.HasPrefix(string(chatID), runHostChatPrefix)
}

// RunHostWorkflowID is the run a run host chat id names, "" for any other chat id.
func RunHostWorkflowID(chatID ChatID) string {
	id, ok := strings.CutPrefix(string(chatID), runHostChatPrefix)
	if !ok {
		return ""
	}
	return id
}
