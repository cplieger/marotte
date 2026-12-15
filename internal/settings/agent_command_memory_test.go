package settings

import (
	"encoding/json"
	"testing"
)

func TestDefaultAgentCommandMemoryMiB_IsHalfTheMemoryUpTo16GiB(t *testing.T) {
	for memory, want := range map[uint64]int{
		0:         16384, // unknown memory
		1 << 30:   1024,  // never below the setting's own floor
		8 << 30:   4096,
		32 << 30:  16384,
		128 << 30: 16384,
	} {
		if got := defaultAgentCommandMemoryMiB(memory); got != want {
			t.Errorf("defaultAgentCommandMemoryMiB(%d GiB) = %d, want %d", memory>>30, got, want)
		}
	}
}

func TestAgentCommandMemoryMiBIn_DefaultsWhatTheSettingRefuses(t *testing.T) {
	def := DefaultAgentCommandMemoryMiB()
	if got := AgentCommandMemoryMiBIn(Document{}); got != def {
		t.Errorf("AgentCommandMemoryMiBIn(absent) = %d, want the default %d", got, def)
	}
	for stored, want := range map[string]int{"0": 0, "2048": 2048, "100": def, `"x"`: def} {
		d := Document{raw: map[string]json.RawMessage{KeyAgentCommandMemoryMiB: json.RawMessage(stored)}}
		if got := AgentCommandMemoryMiBIn(d); got != want {
			t.Errorf("AgentCommandMemoryMiBIn(%s) = %d, want %d", stored, got, want)
		}
	}
}
