package chat

// Cross-chat search for the History page: which conversation was it in, so it returns chats ranked by match quality,
// each with its best line. The index (search_index.go) names the turns, and the in-chat scan decides about the line, so
// a hit here is one Ctrl-F would find. This file owns the fan-out, the per-chat verdict (chatScan) and the ranking:
// matching items divided by the text of the chat, spread chats last.

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/parallel"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/textsearch"
)

// The result cap and title boost are KiroCrew's `search_sessions(limit=50)` and `_TITLE_BOOST`, values included.
const (
	maxChatResults = 50
	// titleBoost weighs a title holding every term: titles are short and intentional, stronger evidence than a body
	// mention.
	titleBoost = 10.0
)

// searchWorkers is how many chats are searched at once.
const searchWorkers = 8

// Match is one chat that matched, with the evidence for showing it.
type Match struct {
	// Best is the hit whose terms sit closest together (the tightest window, earliest on a tie), the row's line and
	// jump target; absent on a title-only match.
	Best *Hit           `json:"best,omitempty"`
	Name string         `json:"name"`
	ID   marotte.ChatID `json:"id"`
	// Hits is every matching item (or spread turn) the chat holds, so a row can say "and 11 more".
	Hits int `json:"hits"`
	// Spread is true when no item of the chat holds every term, only a turn between its items.
	Spread bool `json:"spread"`
	// Score ranks the row (scoreChat).
	Score float64 `json:"score"`
	// UpdatedAt breaks ties toward the more recent conversation.
	UpdatedAt int64 `json:"updated_at"`
}

// SearchAllResult is GET /api/chats/search's reply: ranked chats capped at maxChatResults, with the tally over the
// chats covered.
type SearchAllResult struct {
	Matches []Match `json:"matches"`
	textsearch.Tally
}

// searchAll searches every chat: the index names the turns, and the scan reads those it has to decide about.
func (s *Store) searchAll(ctx context.Context, query string) SearchAllResult {
	if strings.TrimSpace(query) == "" {
		return SearchAllResult{Matches: []Match{}}
	}
	scan := s.scan(ctx)
	chats, truncated := scan.headers, scan.err() != nil
	if len(chats) == 0 {
		return SearchAllResult{Matches: []Match{}, Truncated: truncated}
	}
	q := parseSearchQuery(query, false)
	ask, err := s.askIndex(ctx, &q)
	if err != nil {
		slog.Warn("chat search: the index could not be read", "error", err)
		return SearchAllResult{Matches: []Match{}, Truncated: true}
	}
	res := s.searchChats(ctx, chats, &q, ask)
	res.Truncated = res.Truncated || truncated
	return res
}

// searchChats searches chats with what the index says, nil for nothing.
func (s *Store) searchChats(ctx context.Context, chats []marotte.ChatHeader, q *searchQuery, ask *indexAnswer) SearchAllResult {
	found := make([]chatScan, len(chats))
	ran := parallel.Bounded(ctx, chats, searchWorkers, func(idx int, h marotte.ChatHeader) {
		found[idx] = s.searchOneChat(ctx, &h, q, ask)
	})

	matches := make([]Match, 0, 16)
	unread := 0
	for i := range found {
		switch {
		case found[i].unread:
			unread++
		case found[i].match.ID != "":
			matches = append(matches, found[i].match)
		}
	}
	slices.SortStableFunc(matches, func(a, b Match) int {
		return cmp.Or(
			compareBool(a.Spread, b.Spread),
			cmp.Compare(b.Score, a.Score),
			cmp.Compare(b.UpdatedAt, a.UpdatedAt),
		)
	})
	matched := len(matches)
	if len(matches) > maxChatResults {
		matches = matches[:maxChatResults]
	}
	// `ran` is what the fan-out dispatched: a context dying after the scan is caught only here, since an unreached slot
	// is zero-valued.
	return SearchAllResult{
		Matches:   matches,
		Scanned:   ran - unread,
		Matched:   matched,
		Truncated: ran < len(chats) || unread > 0,
	}
}

// Whether a chat was read travels on the result, since Bounded reports only dispatches. The zero
// value is a scanned chat with no match.
type chatScan struct {
	match Match
	// unread marks an existing chat that could not be read: not scanned, and it truncates the reply.
	unread bool
}

// indexAnswer is what the index says to a query.
type indexAnswer struct {
	store.Found
	// hits, stale and spread are turns by chat: with an item that holds every phrase, not in the index as they are,
	// and with items that hold them all between them.
	hits, spread map[string][]store.Hit
	stale        map[string][]store.Hit
	// counts says that a turn's number of items is taken for the number of its hits: nothing in the query is left to the
	// scan but a word too short for the index. It is one too high for a message that a later wake draws in its heading.
	counts bool
}

// askIndex answers nil when the index knows nothing about q: no word of it is long enough.
func (s *Store) askIndex(ctx context.Context, q *searchQuery) (*indexAnswer, error) {
	phrases, whole := indexPhrases(q.terms)
	if len(phrases) == 0 {
		return nil, nil
	}
	view := store.HooksHidden
	if s.hooksShown() {
		view = store.HooksShown
	}
	found, err := s.db.Search(ctx, phrases, view)
	if err != nil {
		return nil, err
	}
	a := &indexAnswer{Found: found, counts: q.file == "" && q.tool == "" && q.turn < 0}
	stale := make([]store.Hit, len(found.Stale))
	for i, t := range found.Stale {
		stale[i].TurnName = t
	}
	// Only a card in a turn that is read as it is, an open one, can show these: they are read with it.
	lost := map[store.TurnName]bool{}
	shown := func(hits []store.Hit) map[string][]store.Hit {
		return byChat(slices.DeleteFunc(hits, func(h store.Hit) bool {
			if _, card := a.Cards[store.ChildName{Chat: h.Chat, Session: h.Session}]; card || h.Session == "" {
				return false
			}
			if !lost[h.TurnName] {
				lost[h.TurnName] = true
				stale = append(stale, h)
			}
			return true
		}))
	}
	a.hits, a.spread = shown(found.Hits), shown(found.Apart)
	a.stale = byChat(stale)
	if len(phrases) == 1 && !whole { // the word that is too short can lie in another item of the turn
		a.spread = a.hits
	}
	return a, nil
}

func byChat(hits []store.Hit) map[string][]store.Hit {
	out := map[string][]store.Hit{}
	for _, h := range hits {
		out[h.Chat] = append(out[h.Chat], h)
	}
	return out
}

// readTurns is how many of the turns the index names are read at once for the line to show.
const readTurns = 20

// searchOneChat finds q in one chat. With no answer of the index the whole chat is read.
func (s *Store) searchOneChat(ctx context.Context, h *marotte.ChatHeader, q *searchQuery, ask *indexAnswer) chatScan {
	var sc itemScan
	var err error
	if ask == nil {
		sc, err = s.scanChat(ctx, marotte.ChatID(h.ID), q)
	} else {
		sc, err = s.scanNamed(ctx, h.ID, q, ask)
	}
	if err != nil {
		// Deleted since the listing is a covered skip; anything else, a log fault after the header read included, is an
		// unread chat the answer must report.
		if isAbsence(err) {
			return chatScan{}
		}
		slog.Warn("chat search: skipping unreadable chat", "chat_id", h.ID, "error", err)
		return chatScan{unread: true}
	}
	res := sc.res
	// A title naming the subject is a result even if the body never repeats it, and a one-place match even when the
	// body only spreads the words.
	title := titleAll(h.Name, q)
	if res.Matched == 0 && title == 0 {
		return chatScan{}
	}
	m := Match{
		Name:      h.Name,
		ID:        marotte.ChatID(h.ID),
		Hits:      res.Matched,
		Spread:    res.Spread && title == 0,
		Score:     scoreChat(res.Matched, title, sc.chars),
		UpdatedAt: h.UpdatedAt,
	}
	// A title-only match has no line; the row shows the name.
	if sc.best >= 0 {
		best := res.Matches[sc.best]
		m.Best = &best
	}
	return chatScan{match: m}
}

// scanChat reads all of a chat.
func (s *Store) scanChat(ctx context.Context, id marotte.ChatID, q *searchQuery) (itemScan, error) {
	entries, drawn, children, err := s.searchable(ctx, id)
	if err != nil {
		return itemScan{}, err
	}
	return scanEntries(entries, drawn, q, children...), nil
}

// scanNamed reads the turns of a chat that the index does not hold as they are, and of those it names as many as it
// takes: all while the scan has to count them, else up to the first ones with a line to show.
func (s *Store) scanNamed(ctx context.Context, chat string, q *searchQuery, ask *indexAnswer) (itemScan, error) {
	hits, spread, err := s.shownTurns(ctx, chat, ask)
	if err != nil {
		return itemScan{}, err
	}
	fresh, err := s.scanTurns(ctx, chat, ask.stale[chat], q, ask)
	if err != nil {
		return itemScan{}, err
	}
	named, err := s.scanFirst(ctx, chat, hits, q, ask)
	if err != nil {
		return itemScan{}, err
	}
	freshChars := fresh.chars
	switch {
	case named.direct() && fresh.direct():
		fresh.res.Matched += named.res.Matched
		if named.width <= fresh.width {
			named.res.Matched = fresh.res.Matched
		} else {
			named = fresh
		}
	case named.direct():
	case fresh.direct():
		named = fresh
	default:
		if named, err = s.scanTurns(ctx, chat, spread, q, ask); err != nil {
			return itemScan{}, err
		}
		named.res.Matched += fresh.res.Matched
		named.res.Matches = append(named.res.Matches, fresh.res.Matches...)
		if named.res.Matched > 0 {
			named.res.Spread, named.best = true, 0
		}
	}
	named.chars = freshChars + int(ask.Bytes[chat])
	return named, nil
}

// direct reports hits that hold every word in one item.
func (sc *itemScan) direct() bool { return sc.res.Matched > 0 && !sc.res.Spread }

// scanFirst scans turns the index names until one has a line to show, and counts by the index. When the scan has to
// count, it reads them all.
func (s *Store) scanFirst(ctx context.Context, chat string, hits []store.Hit, q *searchQuery, ask *indexAnswer) (itemScan, error) {
	if !ask.counts {
		return s.scanTurns(ctx, chat, hits, q, ask)
	}
	counted := 0
	for _, h := range hits {
		counted += h.Items
	}
	for some := range slices.Chunk(hits, readTurns) {
		sc, err := s.scanTurns(ctx, chat, some, q, ask)
		if err != nil {
			return itemScan{}, err
		}
		if sc.direct() {
			sc.res.Matched = counted
			return sc, nil
		}
	}
	return itemScan{best: -1}, nil
}

// shownTurns is what the index names of a chat, without the turns a rewind hides.
func (s *Store) shownTurns(ctx context.Context, chat string, ask *indexAnswer) (hits, spread []store.Hit, err error) {
	hits, spread = ask.hits[chat], ask.spread[chat]
	if !ask.Rewound[chat] || len(hits)+len(spread) == 0 {
		return hits, spread, nil
	}
	rows, err := s.railRows(ctx, marotte.ChatID(chat))
	if err != nil {
		return nil, nil, err
	}
	drawn := drawnSet(rows)
	hidden := func(h store.Hit) bool {
		turn := h.Turn
		if h.Session != "" {
			turn = ask.Cards[store.ChildName{Chat: chat, Session: h.Session}]
		}
		_, shown := drawn[turn]
		return !shown
	}
	return slices.DeleteFunc(slices.Clone(hits), hidden), slices.DeleteFunc(slices.Clone(spread), hidden), nil
}

// scanTurns is the scan over some turns of a chat and of its sub-agents.
func (s *Store) scanTurns(ctx context.Context, chat string, turns []store.Hit, q *searchQuery, ask *indexAnswer) (itemScan, error) {
	if len(turns) == 0 {
		return itemScan{best: -1}, nil
	}
	want := map[string][]string{} // by session
	for _, t := range turns {
		want[t.Session] = append(want[t.Session], t.Turn)
	}
	own := slices.Clone(want[""])
	for session := range want {
		if card, ok := ask.Cards[store.ChildName{Chat: chat, Session: session}]; ok && !slices.Contains(own, card) {
			own = append(own, card)
		}
	}
	entries, err := s.turnsOf(ctx, store.LogKey{Kind: store.ChatLog, Owner: chat}, own)
	if err != nil {
		return itemScan{}, err
	}
	drawn := drawnAmong(entries, own)
	if ask.Rewound[chat] {
		rows, railErr := s.railRows(ctx, marotte.ChatID(chat))
		if railErr != nil {
			return itemScan{}, railErr
		}
		shown := drawnSet(rows)
		maps.DeleteFunc(drawn, func(turn string, _ struct{}) bool { _, ok := shown[turn]; return !ok })
	}
	items := searchItems(entries, indexSearchTurns(entries, drawn))
	if len(own) > len(want[""]) || len(want) > 1 {
		if items, err = s.withChildTurns(ctx, chat, items, want); err != nil {
			return itemScan{}, err
		}
	}
	return matchItems(items, q), nil
}

// withChildTurns puts the items of the turns that want names of chat's sub-agents behind their cards in items. A turn of
// the chat that is there for its card alone goes: it counts elsewhere.
func (s *Store) withChildTurns(ctx context.Context, chat string, items []searchItem, want map[string][]string) ([]searchItem, error) {
	children, err := s.children(ctx, marotte.ChatID(chat))
	if err != nil {
		return nil, err
	}
	for i := range children {
		child := &children[i]
		turns := want[child.Session]
		if turns == nil {
			continue
		}
		entries, err := s.turnsOf(ctx, store.LogKey{Kind: store.ChildLog, Owner: chat, Session: child.Session}, turns)
		if err != nil {
			return nil, err
		}
		items, _ = withChildItems(items, child, searchItems(entries, indexSearchTurns(entries, drawnAmong(entries, turns))))
	}
	return slices.DeleteFunc(items, func(it searchItem) bool { return it.under == nil && !slices.Contains(want[""], it.turn) }), nil
}

// drawnAmong is those of turns that their own lines draw, as the rail has them (turnState.drawn).
func drawnAmong(entries []marotte.Entry, turns []string) map[string]struct{} {
	drawn, plans := map[string]struct{}{}, map[string]int{}
	for i := range entries {
		e := &entries[i]
		if !slices.Contains(turns, e.Turn) {
			continue
		}
		draws := drawnBy(e, plans[e.Turn])
		switch e.Kind {
		case marotte.EntryKindTurnOpen:
			var open marotte.EntryTurnOpen
			draws = decodePayload(e, &open) && drawnSource(open.Source)
		case marotte.EntryKindPlan:
			plans[e.Turn]++
		default:
		}
		if draws {
			drawn[e.Turn] = struct{}{}
		}
	}
	return drawn
}

// turnsOf reads some turns of a log as the transcript shows them, with what its other turns say about them.
func (s *Store) turnsOf(ctx context.Context, log store.LogKey, turns []string) ([]marotte.Entry, error) {
	rows, err := s.db.Log(log).Turns(ctx, turns)
	if err != nil {
		return nil, err
	}
	entries, err := decodeRows(rows)
	if err != nil {
		return nil, err
	}
	return s.searchView(entries), nil
}

// compareBool orders false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// scoreChat ranks a matching chat with KiroCrew's formula:
//
//	score = title_all*titleBoost + items/sqrt(1 + docChars/1024)
//
// items counts matching items (or spread turns), title_all is 1 when the title holds every term, and docChars is the
// byte volume the scan read; the `1 +` keeps a tiny chat from dividing by nearly zero.
func scoreChat(items, title, docChars int) float64 {
	lengthNorm := math.Sqrt(1 + float64(docChars)/1024)
	return float64(title)*titleBoost + float64(items)/lengthNorm
}

// titleAll is 1 when the chat name holds every term of the query's free text, else 0: a filter-only query has no terms
// and matches no title.
func titleAll(name string, q *searchQuery) int {
	if q.matcher.Terms() == 0 {
		return 0
	}
	seen := make(map[int]bool)
	for _, sp := range q.matcher.Spans(name) {
		seen[sp.Term] = true
	}
	if len(seen) < q.matcher.Terms() {
		return 0
	}
	return 1
}
