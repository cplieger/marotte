package composition

import (
	"context"
	"time"

	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/kirosession"
)

// countsLosses counts the closed chats and the finished workflows that go by age a day after a save of fewer days, by
// the conditions of the purge itself. Without removes no workflow goes by age.
func countsLosses(chats *chat.Store, runs *kirosession.Reaper, removes bool) func(ctx context.Context, days int) (settingsapi.Loss, error) {
	return func(ctx context.Context, days int) (lost settingsapi.Loss, err error) {
		cutoff := time.Now().Add(settingsapi.SpareTime).AddDate(0, 0, -days)
		if removes {
			if err := loseRuns(runs, cutoff, &lost); err != nil {
				return lost, err
			}
		}
		if days > 0 { // with 0 a chat goes at its close, and none by age
			err = loseChats(ctx, chats, runs, cutoff, &lost)
		}
		return lost, err
	}
}

func loseRuns(runs *kirosession.Reaper, cutoff time.Time, lost *settingsapi.Loss) error {
	finished, err := runs.FinishedRuns()
	for i := range finished {
		if finished[i].EndedAt.Before(cutoff) {
			lose(lost, finished[i].EndedAt)
		}
	}
	return err
}

func loseChats(ctx context.Context, chats *chat.Store, runs *kirosession.Reaper, cutoff time.Time, lost *settingsapi.Loss) error {
	unfinished, err := runs.UnfinishedParents(cutoff)
	if err != nil {
		return err
	}
	ids, err := chats.ChatIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		v, err := chats.Judge(ctx, id, cutoff, unfinished)
		if err != nil {
			return err
		}
		if v.Goes {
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
