package chat

import (
	"encoding/json"
	"hash/fnv"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
)

// Held is what a chat's log holds of one message id (Store.HeldSubmission).
type Held uint8

const (
	// heldNone is an id no prompt or user steer of the log names.
	heldNone Held = iota
	// HeldSame is an id the log holds as this submission: a retry of it.
	HeldSame
	// HeldOther is an id that went out as another submission: other words, label, attachments or sender.
	HeldOther
)

// heldWords is what each message id went out as, read only from the row that recorded it: the prompt a turn opened
// with that id, or the user steer it became (marotte.SteerIDFor). An id two records hold as different submissions (a
// log written before one id named one submission) is contested, whatever their order in the file.
type heldWords map[string]heldSend

// heldSend is one recorded submission's fingerprint and its row's own sender ("" for a row recorded with none).
type heldSend struct {
	sender    string
	words     uint64
	contested bool
	carried   bool // read from the row that carried it, which a row of its own replaces
}

// submissionHash fingerprints what a submission carries: its trimmed words, its display label and its attachment
// paths, encoded as one JSON value so no two field splits hash alike.
func submissionHash(text, label string, attachments []marotte.Attachment) uint64 {
	paths := make([]string, 0, len(attachments))
	for _, a := range attachments {
		paths = append(paths, a.Path)
	}
	b, _ := json.Marshal([]any{strings.TrimSpace(text), label, paths})
	h := fnv.New64a()
	_, _ = h.Write(b)
	return h.Sum64()
}

// senderKey names c's sender as marotte.Caller.SameSender compares it; "" is a row recorded with no sender.
func senderKey(c *marotte.Caller) string {
	if c == nil {
		return ""
	}
	if c.Kind == marotte.CallerKindRule {
		return string(c.Kind) + "\x00" + c.Rule + "\x00" + c.Event
	}
	return string(c.Kind) + "\x00" + c.Label
}

func (w heldWords) note(e *marotte.Entry) {
	switch e.Kind {
	case marotte.EntryKindTurnOpen:
		if open, ok := promptOf(e); ok && open.Prompt.ID != "" {
			p := open.Prompt
			w.hold(p.ID, heldSend{words: submissionHash(p.Text, p.Label, p.Attachments), sender: senderKey(p.Caller)})
			w.carry(p.Text, p.Resends, p.Parts, p.Caller)
		}
	case marotte.EntryKindSteer:
		id, ok := strings.CutPrefix(e.ID, marotte.SteerIDPrefix)
		var s marotte.EntrySteer
		if ok && json.Unmarshal(e.Payload, &s) == nil && s.Origin == marotte.SteerOriginUser && s.Text != "" {
			w.hold(id, heldSend{words: submissionHash(s.Text, "", nil), sender: senderKey(s.Caller)})
			w.carry(s.Text, s.Resends, s.Parts, s.Caller)
		}
	default:
	}
}

// carry notes the messages a row carries under another id: a batch's parts, or the one message it sends again. Each
// went out with this row.
func (w heldWords) carry(text string, resends []string, parts []marotte.PromptPart, from *marotte.Caller) {
	if len(parts) == 0 && len(resends) == 1 {
		parts = []marotte.PromptPart{{ID: strings.TrimPrefix(resends[0], marotte.SteerIDPrefix), Text: text}}
	}
	for _, p := range parts {
		if _, ok := w[p.ID]; !ok && p.ID != "" {
			w[p.ID] = heldSend{words: submissionHash(p.Text, "", nil), sender: senderKey(from), carried: true}
		}
	}
}

func (w heldWords) hold(id string, s heldSend) {
	first, ok := w[id]
	switch {
	case !ok, first.carried:
		w[id] = s
	case first.words != s.words || first.sender != s.sender:
		first.contested = true
		w[id] = first
	}
}

// held is what row's id went out as, against the row that recorded it.
func (w heldWords) held(row *marotte.QueuedPrompt) Held {
	s, ok := w[row.ID]
	switch {
	case !ok:
		return heldNone
	case s.contested, s.words != submissionHash(row.Text, row.Label, row.Attachments) || s.sender != senderKey(row.Caller):
		return HeldOther
	}
	return HeldSame
}
