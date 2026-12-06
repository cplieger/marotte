package testsupport

import (
	"context"

	"github.com/cplieger/marotte/internal/marotte"
)

// RecordStore is the part of a chat store a test needs to name and delete the record at an id.
type RecordStore interface {
	Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error)
	Delete(ctx context.Context, id marotte.ChatID, record marotte.RecordID) ([]string, error)
}

// RecordAt is the record at id now, "" when there is none.
func RecordAt(ctx context.Context, s interface {
	Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error)
}, id marotte.ChatID,
) marotte.RecordID {
	if c, found, err := s.Lookup(ctx, id); err == nil && found {
		return c.Record
	}
	return ""
}

// DeleteCurrent deletes whatever record holds id now, as a press that read it would.
func DeleteCurrent(ctx context.Context, s RecordStore, id marotte.ChatID) ([]string, error) {
	return s.Delete(ctx, id, RecordAt(ctx, s, id))
}
