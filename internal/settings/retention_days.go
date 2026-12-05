package settings

import (
	"context"
	"encoding/json"
	"fmt"
)

// retentionDaysMax is a century. A time.Duration holds at most 106,751 days, so a larger count
// would wrap to a negative window, which every age cutoff reads as already expired.
const retentionDaysMax = 36500

var errRetentionDays = fmt.Errorf("%s must be a whole number of days from -1 to %d", KeyChatRetentionDays, retentionDaysMax)

// RetentionDays decodes a stored chat_retention_days. ok is false for anything but a whole
// number from -1 to retentionDaysMax (null, a fraction, a string, under -1, over the cap); every
// reader fails safe in its own direction on false.
func RetentionDays(raw json.RawMessage) (days int, ok bool) {
	var n int
	if decodeInto(&n, raw) != nil || n < -1 || n > retentionDaysMax {
		return 0, false
	}
	return n, true
}

// ReadRetentionDays answers the stored Days kept, DefaultChatRetentionDays when the key is
// absent. refused is the stored text when RetentionDays refuses it (days is then 0), and err a
// config.json that cannot be read.
func ReadRetentionDays(ctx context.Context, configDir string) (days int, refused string, err error) {
	d, _, err := Read(ctx, configDir)
	if err != nil {
		return 0, "", err
	}
	days, refused = retentionDaysOf(d)
	return days, refused, nil
}

func retentionDaysOf(d Document) (days int, refused string) {
	raw, found := d.raw[KeyChatRetentionDays]
	if !found {
		return DefaultChatRetentionDays, ""
	}
	if days, ok := RetentionDays(raw); ok {
		return days, ""
	}
	return 0, string(raw)
}

func validateRetentionDaysPatch(patch map[string]json.RawMessage) error {
	raw, ok := patch[KeyChatRetentionDays]
	if !ok {
		return nil
	}
	if _, valid := RetentionDays(raw); !valid {
		return errRetentionDays
	}
	return nil
}

// rejectedValueRunes bounds the stored text Settings quotes for a rejected key, so a corrupt
// file cannot flood the page.
const rejectedValueRunes = 40

func rejectedValueText(raw json.RawMessage) string {
	if r := []rune(string(raw)); len(r) > rejectedValueRunes {
		return string(r[:rejectedValueRunes]) + "…"
	}
	return string(raw)
}
