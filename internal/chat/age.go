package chat

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// What keeps a chat whatever its age, beside store.KeptByTab and store.KeptByRun.
const (
	keptByBot   = "bot"
	keptByWords = "words"
)

// Judge says whether chatID goes by age: nobody used it since cutoff, no tab shows it or a workflow it started, none of
// its workflows is unfinished, it holds no unsent words and it is no started Bot. unfinished are the sessions that
// started a workflow which kiro-cli's own files call unfinished. The save that deletes it asks again (Edit.UnusedSince)
// but for those files; a turn that runs is asked for where the chat's life is held (command.ChatHold.Idle), since the
// turns' lock is taken before a chat's.
func (s *Store) Judge(ctx context.Context, chatID marotte.ChatID, cutoff time.Time, unfinished map[string]struct{}) (archive.Verdict, error) {
	c, found, err := s.Lookup(ctx, chatID)
	if err != nil || !found {
		return archive.Verdict{}, err
	}
	k, found, err := s.db.Keeper(ctx, string(chatID))
	if err != nil || !found {
		return archive.Verdict{}, err
	}
	v := archive.Verdict{Record: c.Record, LastUse: time.UnixMilli(k.LastUse)}
	if !v.LastUse.Before(cutoff) {
		return v, nil
	}
	v.KeptBy = cmp.Or(keptBy(c), k.By)
	if v.KeptBy == "" && len(unfinished) > 0 {
		chain, err := s.chainWithChildren(ctx, chatID, c.SessionChain())
		if err != nil {
			return archive.Verdict{}, err
		}
		if slices.ContainsFunc(chain, func(id string) bool { _, ok := unfinished[id]; return ok }) {
			v.KeptBy = store.KeptByRun
		}
	}
	v.Goes = v.KeptBy == ""
	return v, nil
}

// keptBy names what in c's own record keeps it whatever its age.
func keptBy(c *marotte.Chat) string {
	switch {
	case c.Bot != nil && c.Bot.StartedAt != 0:
		return keptByBot
	case c.Draft != "" || len(marotte.RunRows(c.Run)) > 0:
		return keptByWords
	}
	return ""
}
