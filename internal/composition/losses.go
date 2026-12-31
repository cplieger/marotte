package composition

import (
	"context"
	"time"

	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/kirosession"
)

// countsLosses counts the closed chats and the finished workflows that go by age a day after a save of fewer days, by
// what the purge itself asks: runsThatGo for the workflows, nil where none goes by age.
func countsLosses(chats *chat.Store, runs *kirosession.Reaper, runsThatGo func(cutoff time.Time) ([]time.Time, error)) func(ctx context.Context, days int) (settingsapi.Loss, error) {
	return func(ctx context.Context, days int) (lost settingsapi.Loss, err error) {
		cutoff := time.Now().Add(settingsapi.SpareTime - time.Duration(days)*24*time.Hour)
		if runsThatGo != nil {
			var ends []time.Time
			ends, err = runsThatGo(cutoff)
			for _, at := range ends {
				lose(&lost, at)
			}
		}
		if err == nil && days > 0 { // with 0 a chat goes at its close, and none by age
			err = loseChats(ctx, chats, runs, cutoff, &lost)
		}
		return lost, err
	}
}

func loseChats(ctx context.Context, chats *chat.Store, runs *kirosession.Reaper, cutoff time.Time, lost *settingsapi.Loss) error {
	ids, err := chats.ChatIDs(ctx)
	if err != nil {
		return err
	}
	unfinished, err := runs.UnfinishedParents(cutoff)
	if err != nil {
		return err
	}
	for _, id := range ids {
		// The purge keeps a chat that it cannot judge.
		if v, err := chats.Judge(ctx, id, cutoff, unfinished); err == nil && v.Goes {
			lose(lost, v.LastUse)
		}
	}
	return nil
}

func lose(lost *settingsapi.Loss, lastUse time.Time) {
	lost.Count++
	if lost.OldestAt.IsZero() || lastUse.Before(lost.OldestAt) {
		lost.OldestAt = lastUse
	}
}
