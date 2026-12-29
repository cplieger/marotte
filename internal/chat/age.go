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
	keptByTurn  = "turn"
	keptByWords = "words"
)

// Judge says whether chatID goes by age: nobody used it since cutoff, no tab shows it or a workflow it started, none of
// its workflows is unfinished, it holds no unsent words, it is no started Bot and no turn of it runs. unfinished are the
// sessions that started a workflow which kiro-cli's own files call unfinished. The save that deletes it asks again
// (Edit.UnusedSince) but for turns and workflows, whose beginning and end are uses of the chat: the turns' lock is taken
// before a chat's, so it is not to be asked for under one.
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
	running, _ := s.isLiveChat(chatID)
	switch v.KeptBy = cmp.Or(keptBy(c), k.By); {
	case v.KeptBy == "" && running:
		v.KeptBy = keptByTurn
	case v.KeptBy == "" && slices.ContainsFunc(c.SessionChain(), func(id string) bool { _, ok := unfinished[id]; return ok }):
		v.KeptBy = store.KeptByRun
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
