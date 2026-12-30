package chat

// The text index of the search over all chats (store.DB.Search): one row for each item a turn can draw by its own lines,
// whatever other turns do to it, so nothing that is hidden now is missing when it shows again. What a hit is, and
// whether it shows, the scan decides (searchAll).

import (
	"context"
	"log/slog"
	"slices"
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

// IndexAll indexes every closed turn the index does not hold yet, without RunIndex's pauses.
func (s *Store) IndexAll(ctx context.Context) error {
	for after := int64(0); ; {
		id, err := s.indexNext(ctx, after)
		if err != nil || id == 0 {
			return err
		}
		after = id
	}
}

// indexNext indexes the first stale turn after a number and answers its own, 0 when there is none. One that changed
// meanwhile stays stale for the next round.
func (s *Store) indexNext(ctx context.Context, after int64) (int64, error) {
	t, id, err := s.db.NextStale(ctx, after)
	if err != nil || t == nil {
		return id, err
	}
	items, children, err := indexItems(t)
	if err != nil {
		// It stays stale, so each search reads it and says that it cannot.
		slog.Debug("chat search: a turn does not decode, so it is not indexed", "turn", t.Turn, "error", err)
		return id, nil
	}
	return id, s.db.Index(ctx, t, items, children)
}

// indexItems is what t can draw, each text as the matcher folds it, and the sessions of the sub-agents its cards open. An
// item that only one of the two views of quiet hooks has says so.
func indexItems(t *store.StaleTurn) (shown []store.Item, children []string, err error) {
	entries, err := decodeRows(t.Rows)
	if err != nil {
		return nil, nil, err
	}
	drawn := drawnAmong(entries, []string{t.Turn})
	items := searchItems(entries, indexSearchTurns(entries, drawn))
	shown, children = itemsForIndex(items, entries), childrenOf(items, t.Cards)
	less := withoutQuietHooks(entries)
	if len(less) == len(entries) {
		return shown, children, nil
	}
	hidden := itemsForIndex(searchItems(less, indexSearchTurns(less, drawn)), less)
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
	return shown, children, nil
}

func itemsForIndex(items []searchItem, entries []marotte.Entry) []store.Item {
	names := wokenRunNames(entries)
	out := make([]store.Item, len(items))
	for i := range items {
		it := &items[i]
		out[i].Text = indexText(it.segs)
		if it.kind == itemHeader {
			out[i].Text += names
		}
		for _, sg := range it.segs {
			out[i].Bytes += len(sg.text)
		}
	}
	return out
}

// wokenRunNames is every name that a workflow which wakes a turn of entries has had, as text for the index: the turn draws
// the newest, and a rewind can take that one back.
func wokenRunNames(entries []marotte.Entry) string {
	runs := map[string]bool{}
	for i := range entries {
		var w marotte.EntryTurnWake
		if entries[i].Kind == marotte.EntryKindTurnWake && decodePayload(&entries[i], &w) {
			runs[w.Run] = true
		}
	}
	var b strings.Builder
	for i := range entries {
		var n marotte.EntryRunNamed
		if entries[i].Kind == marotte.EntryKindRunNamed && decodePayload(&entries[i], &n) && runs[n.Run] {
			b.WriteString(indexFold(n.Name))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// childrenOf is the sessions of the sub-agents that the cards in items open: those whose record names the card (records,
// by call), and those the call and its result name.
func childrenOf(items []searchItem, records map[string][]string) (sessions []string) {
	for i := range items {
		it := &items[i]
		if it.call != nil {
			sessions = append(append(sessions, records[it.call.ID]...), it.call.AgentSubtaskID)
		}
		if it.result != nil {
			sessions = append(sessions, it.result.AgentSubtaskID)
		}
	}
	slices.Sort(sessions)
	return slices.DeleteFunc(slices.Compact(sessions), func(s string) bool { return s == "" })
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

// indexPhrases is each term as the index is asked for it, without those it cannot be asked for: one of fewer than three
// letters, or with a NUL in it.
func indexPhrases(terms []textsearch.Term) (phrases []string) {
	for _, t := range terms {
		words := strings.Join(t.Words, " ")
		if text := indexFold(words); utf8.RuneCountInString(text) >= indexRunes && !strings.Contains(words, "\x00") {
			phrases = append(phrases, `"`+strings.ReplaceAll(text, `"`, `""`)+`"`)
		}
	}
	return phrases
}
