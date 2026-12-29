package chat

// The text index of the search over all chats (store.DB.Search): one row for each item a turn can draw, whether the
// transcript draws it now or not, so nothing that is hidden today is missing when it shows again. What a hit is, and
// whether it shows, the scan decides (searchAll).

import (
	"cmp"
	"context"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/textsearch"
)

const (
	// indexRest is the pause after each turn, for the saves that wait.
	indexRest = 10 * time.Millisecond
	// indexGather is how long lines gather before the turns they belong to are looked at.
	indexGather = 2 * time.Second
	// indexRetry is when the index is tried again after a fault.
	indexRetry = time.Minute
	// indexRunes is the shortest text the index can look up.
	indexRunes = 3
)

// RunIndex keeps the index as the closed turns are until ctx ends, first with all that a start finds undone.
func (s *Store) RunIndex(ctx context.Context) {
	after := int64(0)
	for {
		id, err := s.indexNext(ctx, after)
		if ctx.Err() != nil {
			return
		}
		var changed <-chan struct{}
		rest := indexRest
		switch {
		case err != nil:
			slog.Warn("chat search: a turn could not be indexed yet; until then it is read for each search", "error", err)
			rest = indexRetry
		case id == 0:
			changed, rest = s.db.Changed(), 0
		}
		after = id
		if changed != nil {
			select {
			case <-ctx.Done():
				return
			case <-changed:
				rest = indexGather
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(rest):
		}
	}
}

// indexNext indexes the first stale turn after a number and answers its own, 0 when there is none. One that changed
// meanwhile stays stale for the next round.
func (s *Store) indexNext(ctx context.Context, after int64) (int64, error) {
	t, id, err := s.db.NextStale(ctx, after)
	if err != nil || t == nil {
		return 0, err
	}
	items, err := indexItems(t)
	if err != nil {
		// It stays stale, so each search reads it and says that it cannot.
		slog.Debug("chat search: a turn does not decode, so it is not indexed", "turn", t.Turn, "error", err)
		return id, nil
	}
	_, err = s.db.Index(ctx, t, items)
	return id, err
}

// indexItems is what t can draw, each text as the matcher folds it. An item that only one of the two views of quiet hooks
// has says so.
func indexItems(t *store.StaleTurn) ([]store.Item, error) {
	entries, err := decodeRows(t.Rows)
	if err != nil {
		return nil, err
	}
	shown := turnItems(entries, t)
	less := withoutQuietHooks(entries)
	if len(less) == len(entries) {
		return shown, nil
	}
	hidden := turnItems(less, t)
	both := map[store.Item]int{}
	for _, it := range hidden {
		both[it]++
	}
	for i := range shown {
		if both[shown[i]] > 0 {
			both[shown[i]]--
		} else {
			shown[i].View = store.HooksShown
		}
	}
	for it, n := range both {
		it.View = store.HooksHidden
		for range n {
			shown = append(shown, it)
		}
	}
	return shown, nil
}

func turnItems(entries []marotte.Entry, t *store.StaleTurn) []store.Item {
	items := searchItems(entries, indexSearchTurns(entries, map[string]struct{}{t.Turn: {}}))
	out := make([]store.Item, len(items))
	for i := range items {
		it := &items[i]
		out[i].Text = indexText(it.segs)
		for _, sg := range it.segs {
			out[i].Bytes += len(sg.text)
		}
		if it.call != nil {
			out[i].Child = cmp.Or(t.Cards[it.call.ID], it.call.AgentSubtaskID)
		}
		if out[i].Child == "" && it.result != nil {
			out[i].Child = it.result.AgentSubtaskID
		}
	}
	return out
}

// indexText is the text of an item for the index: folded, each stretch of white space one space, so a phrase stands
// there as indexPhrases asks for it. A line break parts the segments, and a unit separator stands for each NUL, which
// FTS5 cannot hold: no phrase crosses either.
func indexText(segs []segment) string {
	var b strings.Builder
	for i := range segs {
		b.WriteString(indexFold(segs[i].text))
		b.WriteByte('\n')
	}
	return b.String()
}

func indexFold(text string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(textsearch.FoldText(text), "\x00", " \x1f ")), " ")
}

// indexPhrases is each term as the index is asked for it. whole is false when it cannot be asked for all: one of fewer
// than three letters, or with a NUL in it.
func indexPhrases(terms []textsearch.Term) (phrases []string, whole bool) {
	whole = true
	for _, t := range terms {
		words := strings.Join(t.Words, " ")
		if text := indexFold(words); utf8.RuneCountInString(text) < indexRunes || strings.Contains(words, "\x00") {
			whole = false
		} else {
			phrases = append(phrases, `"`+strings.ReplaceAll(text, `"`, `""`)+`"`)
		}
	}
	return phrases, whole
}
