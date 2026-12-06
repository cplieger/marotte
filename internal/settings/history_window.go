package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// defaultHistoryWindowHours sits under every retention that keeps a chat (the least is one day), so
// the default never needs the Days kept cap.
const (
	defaultHistoryWindowHours = 24
	DefaultHistoryWindow      = defaultHistoryWindowHours * time.Hour
)

// The longest choice must not pass tabs.RecentHold, or a widen would reach closes the tab store
// already dropped.
var historyWindowChoices = []int{1, 6, 12, 24, 48, 72, 168}

func validHistoryWindowHours(h int) bool {
	return slices.Contains(historyWindowChoices, h)
}

// HistoryWindow answers how long a closed chat stays in the sidebar's History: the stored hours,
// capped at Days kept when that is above 0. A config.json that cannot be read, or an hours value
// off the choices, reads as DefaultHistoryWindow.
func HistoryWindow(ctx context.Context, configDir string) time.Duration {
	d, _, err := Read(ctx, configDir)
	if err != nil {
		return DefaultHistoryWindow
	}
	hours, found, err := Lookup[int](d, KeyHistoryWindowHours)
	if err != nil || !found || !validHistoryWindowHours(hours) {
		hours = defaultHistoryWindowHours
	}
	days, found, err := Lookup[int](d, KeyChatRetentionDays)
	if err != nil || !found {
		days = DefaultChatRetentionDays
	}
	return historyWindowFor(hours, days)
}

// historyWindowFor caps hours at days when days is above 0. Days 0 caps nothing, since the client
// hides the section there.
func historyWindowFor(hours, days int) time.Duration {
	if days > 0 && days <= MaxChatRetentionDays {
		hours = min(hours, days*24)
	}
	return time.Duration(hours) * time.Hour
}

// validateHistoryWindowPatch refuses a history_window_hours off the choices. A value above Days
// kept is accepted: it is stored and capped where it is used, so raising Days kept restores it.
func validateHistoryWindowPatch(patch map[string]json.RawMessage) error {
	raw, ok := patch[KeyHistoryWindowHours]
	if !ok {
		return nil
	}
	var h int
	if decodeChecked(&h, raw, KeyHistoryWindowHours, validHistoryWindowHours) != nil {
		return errHistoryWindowChoice
	}
	return nil
}

// validateRetentionPatch refuses a chat_retention_days that is not a whole number; a null would
// otherwise be stored and read by the effective view as the default but elsewhere as 0.
func validateRetentionPatch(patch map[string]json.RawMessage) error {
	raw, ok := patch[KeyChatRetentionDays]
	if !ok {
		return nil
	}
	var days int
	if decodeInto(&days, raw) != nil {
		return fmt.Errorf("%s must be a whole number of days", KeyChatRetentionDays)
	}
	if days > MaxChatRetentionDays {
		return fmt.Errorf("%s must be at most %d days", KeyChatRetentionDays, MaxChatRetentionDays)
	}
	return nil
}

// MaxChatRetentionDays is the largest chat_retention_days whose window fits a time.Duration.
const MaxChatRetentionDays = int(math.MaxInt64 / int64(24*time.Hour))

// RetentionWindow is days as a duration; ok is false for a negative (keep-forever) count, which has no window, and
// for a count past MaxChatRetentionDays, which would wrap.
func RetentionWindow(days int) (window time.Duration, ok bool) {
	if days < 0 || days > MaxChatRetentionDays {
		return 0, false
	}
	return time.Duration(days) * 24 * time.Hour, true
}

var errHistoryWindowChoice = fmt.Errorf("%s must be one of %s", KeyHistoryWindowHours, choiceList(historyWindowChoices))

// choiceList spells ns as "1, 6 or 12".
func choiceList(ns []int) string {
	words := make([]string, len(ns))
	for i, n := range ns {
		words[i] = strconv.Itoa(n)
	}
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}
