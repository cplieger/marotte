package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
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

func TestLookup_StoredNullIsRefused(t *testing.T) {
	d := Document{raw: map[string]json.RawMessage{KeyChatRetentionDays: json.RawMessage("null")}}
	days, found, err := Lookup[int](d, KeyChatRetentionDays)
	if found || !errors.Is(err, errKeyParse) {
		t.Fatalf("Lookup() of a stored null = (%d, found %v, err %v); want not found and errKeyParse", days, found, err)
	}
	var out int
	if d.Into(KeyChatRetentionDays, &out) {
		t.Errorf("Into() of a stored null = true (out %d), want false", out)
	}
}

func TestRetentionEnabled_StoredNullKeepsTheRecord(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, Filename), []byte(`{"chat_retention_days":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !RetentionEnabled(t.Context(), dir) {
		t.Error("RetentionEnabled over a stored null = false, want true: Settings shows the 7-day default")
	}
	if got := HistoryWindow(t.Context(), dir); got != historyWindowFor(defaultHistoryWindowHours, DefaultChatRetentionDays) {
		t.Errorf("HistoryWindow over a stored null retention = %v, want the default window", got)
	}
}

func TestCheckPatch_NullRetentionAndIgnoreListAreRefused(t *testing.T) {
	dirs := AgentDirs{Workspace: t.TempDir(), Config: t.TempDir()}
	for _, key := range []string{KeyChatRetentionDays, KeyAgentIgnoreFiles} {
		if err := CheckPatch(dirs, map[string]json.RawMessage{}, map[string]json.RawMessage{key: json.RawMessage("null")}); err == nil {
			t.Errorf("CheckPatch(%s: null) = nil, want a refusal", key)
		}
	}
	if err := CheckPatch(dirs, map[string]json.RawMessage{}, map[string]json.RawMessage{KeyChatRetentionDays: json.RawMessage("-1")}); err != nil {
		t.Errorf("CheckPatch(chat_retention_days: -1) = %v, want nil", err)
	}
}

func TestParseObject_AJSONRefusalQuotesNoCharacter(t *testing.T) {
	_, err := parseObject([]byte(`{"debug_logs":ghp_s3cr3t}`))
	if err == nil {
		t.Fatal("parseObject() = nil, want a refusal")
	}
	if strings.Contains(err.Error(), "'g'") || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "at byte 15") {
		t.Errorf("parseObject() error = %q, want the byte offset without the offending character", err)
	}
}

// A day count past retentionDaysMax, one whose nanosecond duration overflows int64 included, is refused without
// echoing it; retentionDaysMax itself is accepted.
func TestCheckPatch_RetentionBeyondADurationIsRefused(t *testing.T) {
	dirs := AgentDirs{Workspace: t.TempDir(), Config: t.TempDir()}
	patch := func(days int64) map[string]json.RawMessage {
		return map[string]json.RawMessage{KeyChatRetentionDays: json.RawMessage(strconv.FormatInt(days, 10))}
	}
	for _, days := range []int64{retentionDaysMax + 1, math.MaxInt64/int64(24*time.Hour) + 1} {
		if err := CheckPatch(dirs, map[string]json.RawMessage{}, patch(days)); err == nil {
			t.Errorf("CheckPatch(chat_retention_days: %d) = nil, want a refusal", days)
		} else if strings.Contains(err.Error(), strconv.FormatInt(days, 10)) || !strings.Contains(err.Error(), KeyChatRetentionDays) {
			t.Errorf("CheckPatch() error = %q, want the key without the refused value", err)
		}
	}
	if err := CheckPatch(dirs, map[string]json.RawMessage{}, patch(retentionDaysMax)); err != nil {
		t.Errorf("CheckPatch(chat_retention_days: %d) = %v, want nil", retentionDaysMax, err)
	}
}

func TestHistoryWindow_AnUnrepresentableRetentionCapsNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, Filename), []byte(`{"chat_retention_days":384307168202282326}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := HistoryWindow(t.Context(), dir), time.Duration(defaultHistoryWindowHours)*time.Hour; got != want {
		t.Errorf("HistoryWindow over an unrepresentable retention = %v, want the uncapped %v", got, want)
	}
}
