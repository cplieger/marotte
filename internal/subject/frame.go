package subject

import (
	"encoding/json"

	"github.com/cplieger/marotte/internal/marotte"
)

// FrameRowsBytes bounds a row change event's encoded payload. 64 KiB is 6% of the hub's 1 MiB
// MaxFrameBytes and above the largest measured single change (the whole git status at x10,
// 50,113 B).
const FrameRowsBytes = 64 << 10

// ChangeEvent stamps evt, a row subject's change event for c, with c's version. A payload that
// encodes past FrameRowsBytes is replaced by a subject_changed carrying the stamp alone on evt's
// topic, which its reader answers by reading `?since`.
func ChangeEvent[T any](c Change[T], evt marotte.ServerEvent) (marotte.ServerEvent, error) {
	stamp := c.Stamp()
	evt.Subject = &stamp
	data, err := json.Marshal(evt.Payload)
	if err != nil {
		return evt, err
	}
	if len(data) <= FrameRowsBytes {
		return evt, nil
	}
	out := marotte.NewEvent(marotte.EventSubjectChanged, evt.ChatID, marotte.SubjectChangedPayload{})
	out.Subject = evt.Subject
	out.Topic = evt.Topic
	return out, nil
}
