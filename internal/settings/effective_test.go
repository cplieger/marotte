package settings

import (
	"encoding/json"
	"testing"
)

// TestEffective_ChatLocalSessionsDefaultsOff pins Chats can start chats to kiro-cli's sessionToolsLocal default, off,
// and to a boolean the validator and the effective document both read.
// Trim tool output before summarizing defaults off, as kiro-cli's own client never declares compactionSelect.
func TestEffective_CompactionTrimDefaultsOff(t *testing.T) {
	if EffectiveDefaults().CompactionTrim {
		t.Error("EffectiveDefaults().CompactionTrim = true, want false")
	}
	for _, tc := range []struct {
		raw  string
		want bool
	}{{`true`, true}, {`false`, false}} {
		got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyCompactionTrim: json.RawMessage(tc.raw)})
		if got.CompactionTrim != tc.want || len(rejected) != 0 {
			t.Errorf("EffectiveFrom(%s: %s) = %v, rejected %v; want %v, none", KeyCompactionTrim, tc.raw, got.CompactionTrim, rejected, tc.want)
		}
	}
}

func TestEffective_ChatLocalSessionsDefaultsOff(t *testing.T) {
	if EffectiveDefaults().ChatLocalSessions {
		t.Error("EffectiveDefaults().ChatLocalSessions = true, want false (kiro-cli's sessionToolsLocal default)")
	}
	on := map[string]json.RawMessage{KeyChatLocalSessions: json.RawMessage(`true`)}
	if err := validateAgentPatch(on); err != nil {
		t.Errorf("validateAgentPatch(%s: true) = %v, want nil", KeyChatLocalSessions, err)
	}
	if err := validateAgentPatch(map[string]json.RawMessage{KeyChatLocalSessions: json.RawMessage(`"on"`)}); err == nil {
		t.Errorf("validateAgentPatch(%s: \"on\") = nil, want an error", KeyChatLocalSessions)
	}
	if got, rejected := EffectiveFrom(on); !got.ChatLocalSessions || len(rejected) != 0 {
		t.Errorf("EffectiveFrom(%s: true) = %v, rejected %v; want true, none", KeyChatLocalSessions, got.ChatLocalSessions, rejected)
	}
}
