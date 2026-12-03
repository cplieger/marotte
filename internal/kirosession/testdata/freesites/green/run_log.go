package green

import (
	"context"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
)

func liveDir(ctx context.Context, dir string, e *marotte.Entry) error {
	l, err := chat.OpenEntryLog(ctx, dir, chat.NoHeader())
	if err != nil {
		return err
	}
	return l.Append(ctx, e)
}
