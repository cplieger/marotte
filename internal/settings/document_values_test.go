package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/cplieger/go/slogx/capture"
)

const tooBigForInt = "99999999999999999999999"

func TestLookup_UndecodableValueIsNotQuoted(t *testing.T) {
	d := Document{raw: map[string]json.RawMessage{KeyChatRetentionDays: json.RawMessage(tooBigForInt)}}
	_, found, err := Lookup[int](d, KeyChatRetentionDays)
	if found || !errors.Is(err, errKeyParse) {
		t.Fatalf("Lookup() = found %v, err %v; want not found and errKeyParse", found, err)
	}
	if got, want := err.Error(), "settings: parse chat_retention_days: the stored value does not fit its type"; got != want {
		t.Errorf("Lookup() error = %q, want %q", got, want)
	}
}

func TestInto_UndecodableValueIsNotLogged(t *testing.T) {
	var logs bytes.Buffer
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(&logs, nil)))
	d := Document{raw: map[string]json.RawMessage{KeyChatRetentionDays: json.RawMessage(tooBigForInt)}}
	var out int
	if d.Into(KeyChatRetentionDays, &out) {
		t.Fatalf("Into() = true (out %d), want false for a value that does not fit an int", out)
	}
	got := logs.String()
	if strings.Contains(got, tooBigForInt) {
		t.Errorf("logs = %q, must not quote the stored value", got)
	}
	for _, want := range []string{"settings: parse chat_retention_days", "the stored value does not fit its type"} {
		if !strings.Contains(got, want) {
			t.Errorf("logs = %q, want %q", got, want)
		}
	}
}
