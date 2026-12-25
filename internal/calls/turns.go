package calls

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
)

func chatOf(h *marotte.ChatHeader) Chat {
	return Chat{
		ID: ChatID(h.ID), Name: h.Name, Model: h.Model, Mode: h.CurrentModeID, Turns: h.TurnCount, Last: string(h.LastTurnOutcome),
		Made: time.UnixMilli(h.CreatedAt), Changed: time.UnixMilli(h.UpdatedAt), Credits: h.Usage.Credits, Bot: h.Bot != nil,
		Waiting: waitingIn(&h.Run),
	}
}

func waitingIn(run *marotte.RunView) []WaitingMessage {
	out := []WaitingMessage{}
	for i := range run.Entries {
		e := &run.Entries[i]
		if e.Row == nil || e.State.Live() {
			continue
		}
		out = append(out, WaitingMessage{
			MessageID: e.Row.ID, Text: e.Row.Text, Held: e.State == marotte.RunPaused || e.State == marotte.RunHeld,
		})
	}
	return out
}

// turnsOf puts a page's entries together as turns. The text the agent is still writing comes last.
func turnsOf(page *chat.Page, entries bool) ([]ChatTurn, error) {
	b := turnBuilder{entries: entries, at: map[string]int{}, turns: []ChatTurn{}}
	for i := range page.Entries {
		if err := b.add(&page.Entries[i]); err != nil {
			return nil, err
		}
	}
	for i := range page.OpenEntries {
		b.addOpen(&page.OpenEntries[i])
	}
	return b.turns, nil
}

type turnBuilder struct {
	at      map[string]int
	turns   []ChatTurn
	entries bool // keep every entry, not the reply alone
}

func (b *turnBuilder) turn(id string) *ChatTurn {
	i, ok := b.at[id]
	if !ok {
		i = len(b.turns)
		b.at[id] = i
		b.turns = append(b.turns, ChatTurn{ID: id})
	}
	return &b.turns[i]
}

func (b *turnBuilder) add(e *marotte.Entry) error {
	t := b.turn(e.Turn)
	text, err := t.take(e)
	if err != nil {
		return fmt.Errorf("turn %s, entry %d: %w", e.Turn, e.Seq, err)
	}
	t.say(e.Kind, e.Lane, text)
	if b.entries {
		t.Entries = append(t.Entries, entryOf(e, text))
	}
	return nil
}

func (b *turnBuilder) addOpen(e *marotte.OpenEntry) {
	t := b.turn(e.Turn)
	t.say(e.Kind, e.Lane, e.Text)
	if b.entries {
		t.Entries = append(t.Entries, ChatEntry{Kind: string(e.Kind), At: time.Now(), By: e.Lane, Text: e.Text})
	}
}

// say adds a paragraph to the reply when the chat's own agent wrote it to the person.
func (t *ChatTurn) say(kind marotte.EntryKind, lane, text string) {
	if kind != marotte.EntryKindText || lane != "" || text == "" {
		return
	}
	if t.Reply != "" {
		t.Reply += "\n\n"
	}
	t.Reply += text
}

// take reads what e says about the turn itself, and gives the text of a text or a thought.
func (t *ChatTurn) take(e *marotte.Entry) (text string, err error) {
	switch e.Kind {
	case marotte.EntryKindTurnOpen:
		return "", t.opened(e)
	case marotte.EntryKindTurnClose:
		return "", t.closed(e)
	case marotte.EntryKindText, marotte.EntryKindThinking:
		var said marotte.EntryText
		err = json.Unmarshal(e.Payload, &said)
		return said.Text, err
	}
	return "", nil
}

func (t *ChatTurn) opened(e *marotte.Entry) error {
	var open marotte.EntryTurnOpen
	if err := json.Unmarshal(e.Payload, &open); err != nil {
		return err
	}
	t.Number, t.Started = int(open.N), time.UnixMilli(e.Ts) //nolint:gosec // G115: a chat's turns are far below an int's end
	if open.Prompt == nil {
		return nil
	}
	t.Message = open.Prompt.Text
	if open.Prompt.Caller != nil {
		t.From = open.Prompt.Caller.Label
	}
	return nil
}

func (t *ChatTurn) closed(e *marotte.Entry) error {
	var end marotte.EntryTurnClose
	if err := json.Unmarshal(e.Payload, &end); err != nil {
		return err
	}
	t.Ended, t.Failure = string(end.Outcome), end.FailureReason
	return nil
}

func entryOf(e *marotte.Entry, text string) ChatEntry {
	out := ChatEntry{Kind: string(e.Kind), At: time.UnixMilli(e.Ts), By: e.Lane, Text: text}
	if e.Kind != marotte.EntryKindText && e.Kind != marotte.EntryKindThinking {
		out.Detail = e.Payload
	}
	return out
}
