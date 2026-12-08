package red

import (
	"context"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
)

func openElsewhere(ctx context.Context, dir string) error {
	l, err := chat.OpenEntryLog(ctx, dir, chat.NoHeader())
	if err != nil {
		return err
	}
	return l.Rewrite(ctx, []marotte.Entry{})
}
