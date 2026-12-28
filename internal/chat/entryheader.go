package chat

// The header of a chat's log is the chat's own record, the whole marotte.Chat; a workflow's log has none. Its
// turn_count, last_turn_outcome and last_turn_ended_at are caches: after a crash the log wins, applied through Counters.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// EntryHeader reads and saves one chat's record. A stateless value: the caller holds the per-chat lock across a read
// and its save.
type EntryHeader struct {
	db *store.DB
	id string
}

// NewEntryHeader names the record of chat id.
func NewEntryHeader(db *store.DB, id marotte.ChatID) EntryHeader {
	return EntryHeader{db: db, id: string(id)}
}

// errHeaderNotItsChat is a record whose own id is not the chat's (null and {} included), never the chat's record or its
// absence, since a foreign id would lend another chat's Bot block to this chat's checks.
var errHeaderNotItsChat = errors.New("chat record names another chat")

// decodeHead reads a saved record.
func decodeHead(h store.Head) (*marotte.Chat, error) {
	var c marotte.Chat
	if err := json.Unmarshal(h.JSON, &c); err != nil {
		return nil, fmt.Errorf("parse the record of chat %s: %w", h.ID, err)
	}
	if c.ID != h.ID {
		return nil, fmt.Errorf("%w: %s holds id %q", errHeaderNotItsChat, h.ID, c.ID)
	}
	return &c, nil
}

// Read answers the saved record, os.ErrNotExist when there is no such chat, or errHeaderNotItsChat.
func (h EntryHeader) Read(ctx context.Context) (*marotte.Chat, error) {
	raw, found, err := h.db.Head(ctx, h.id)
	if err != nil {
		return nil, fmt.Errorf("read the record of chat %s: %w", h.id, err)
	}
	if !found {
		return nil, os.ErrNotExist
	}
	return decodeHead(store.Head{ID: h.id, JSON: raw})
}

func (h EntryHeader) write(ctx context.Context, c *marotte.Chat) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := h.db.PutHead(ctx, h.id, c.UpdatedAt, data); err != nil {
		return fmt.Errorf("save the record of chat %s: %w", h.id, err)
	}
	return nil
}

// Update applies every change in one save and returns false when apply declines. A chat that has no record gets the
// bare one.
func (h EntryHeader) Update(ctx context.Context, apply func(c *marotte.Chat) bool) (bool, error) {
	c, err := h.Read(ctx)
	switch {
	case errors.Is(err, os.ErrNotExist):
		c = &marotte.Chat{ID: h.id}
	case err != nil:
		return false, err
	}
	if !apply(c) {
		return false, nil
	}
	return true, h.write(ctx, c)
}

var _ LogHeader = EntryHeader{}

// Counters caches the log's turn counters, saving only on disagreement, so the record catches up after a crash.
func (h EntryHeader) Counters(ctx context.Context, tc TurnCounters) error {
	_, err := h.Update(ctx, func(c *marotte.Chat) bool {
		n := ordinalAsInt(tc.N)
		if c.TurnCount == n && c.LastTurnOutcome == tc.Last && c.LastTurnEndedAt == tc.EndedAt {
			return false
		}
		c.TurnCount, c.LastTurnOutcome, c.LastTurnEndedAt = n, tc.Last, tc.EndedAt
		return true
	})
	return err
}

// CloserModel is the model a synthesized closer stamps; absent when the record cannot be read, so no guess.
func (h EntryHeader) CloserModel() string {
	c, err := h.Read(context.Background())
	if err != nil {
		return ""
	}
	return c.Model
}

// Reconcilable is true: a chat's record names the session whose history may be lost.
func (EntryHeader) Reconcilable() bool { return true }

// SessionID is the session the record names, condition (i) of the log's reconcile predicate against its turn_bind
// entries. Empty when the record cannot be read, making the condition false.
func (h EntryHeader) SessionID() string {
	c, err := h.Read(context.Background())
	if err != nil {
		return ""
	}
	return c.ACPSessionID
}
