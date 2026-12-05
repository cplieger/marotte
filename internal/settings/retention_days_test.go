package settings

import (
	"encoding/json"
	"strings"
	"testing"
)

// invalidDays are stored chat_retention_days values no reader may act on: null and a window
// time.Duration cannot hold both used to read as a delete-on-close zero.
var invalidDays = []string{`null`, `106752`, `36501`, `-2`, `3.5`, `1e2`, `"7"`, `true`}

func TestRetentionDays_DecodesOnlyAWholeDayCount(t *testing.T) {
	for raw, want := range map[string]int{`-1`: -1, `0`: 0, `7`: 7, `36500`: 36500} {
		if got, ok := RetentionDays(json.RawMessage(raw)); !ok || got != want {
			t.Errorf("RetentionDays(%s) = %d, %v, want %d, true", raw, got, ok, want)
		}
	}
	for _, raw := range invalidDays {
		if got, ok := RetentionDays(json.RawMessage(raw)); ok {
			t.Errorf("RetentionDays(%s) = %d, true, want refused", raw, got)
		}
	}
}

func TestRetentionDays_AnInvalidValueKeepsAClosedChat(t *testing.T) {
	for _, raw := range invalidDays {
		dir := t.TempDir()
		writeSettings(t, dir, []byte(`{"chat_retention_days":`+raw+`}`))
		if !RetentionEnabled(t.Context(), dir) {
			t.Errorf("RetentionEnabled(%s) = false, want true: closing a chat would delete it", raw)
		}
	}
	dir := t.TempDir()
	writeSettings(t, dir, []byte(`{"chat_retention_days":0}`))
	if RetentionEnabled(t.Context(), dir) {
		t.Error("RetentionEnabled(0) = true, want false: a genuine zero deletes on close")
	}
}

func TestEffectiveFrom_AnInvalidRetentionDaysIsRejectedWithItsText(t *testing.T) {
	for _, raw := range invalidDays {
		got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyChatRetentionDays: json.RawMessage(raw)})
		if len(rejected) != 1 || rejected[0] != KeyChatRetentionDays {
			t.Errorf("EffectiveFrom(%s) rejected %q, want [%s]", raw, rejected, KeyChatRetentionDays)
		}
		if got.ChatRetentionDays != DefaultChatRetentionDays {
			t.Errorf("EffectiveFrom(%s).ChatRetentionDays = %d, want the preset %d", raw, got.ChatRetentionDays, DefaultChatRetentionDays)
		}
		if got.RejectedValues[KeyChatRetentionDays] != raw {
			t.Errorf("EffectiveFrom(%s).RejectedValues = %q, want the stored text", raw, got.RejectedValues)
		}
	}
	got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyChatRetentionDays: json.RawMessage(`0`)})
	if len(rejected) != 0 || got.ChatRetentionDays != 0 || len(got.RejectedValues) != 0 {
		t.Errorf("EffectiveFrom(0) = %d, rejected %q, values %q; want 0 kept", got.ChatRetentionDays, rejected, got.RejectedValues)
	}
	if d := EffectiveDefaults(); d.RejectedValues == nil || len(d.RejectedValues) != 0 {
		t.Errorf("EffectiveDefaults().RejectedValues = %#v, want an empty map", d.RejectedValues)
	}
}

func TestEffectiveFrom_ALongRejectedValueIsCut(t *testing.T) {
	long := `"` + strings.Repeat("é", 60) + `"`
	got, _ := EffectiveFrom(map[string]json.RawMessage{KeyChatRetentionDays: json.RawMessage(long)})
	want := string([]rune(long)[:40]) + "…"
	if v := got.RejectedValues[KeyChatRetentionDays]; v != want {
		t.Errorf("RejectedValues = %q, want %q", v, want)
	}
}

func TestCheckPatch_RetentionDays(t *testing.T) {
	cases := map[string]bool{`-1`: true, `0`: true, `7`: true, `36500`: true}
	for _, raw := range invalidDays {
		cases[raw] = false
	}
	for raw, ok := range cases {
		err := CheckPatch(AgentDirs{}, map[string]json.RawMessage{}, map[string]json.RawMessage{
			KeyChatRetentionDays: json.RawMessage(raw),
		})
		if (err == nil) != ok {
			t.Errorf("CheckPatch(%s) = %v, want accepted %v", raw, err, ok)
		}
	}
}
