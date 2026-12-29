package chat

// Cross-chat search for the History page: which conversation was it in, so it returns chats ranked by match quality,
// each with its best line. The index (search_index.go) names the turns, and the in-chat scan decides about the line, so
// a hit here is one Ctrl-F would find. This file owns the fan-out, the per-chat verdict (chatScan) and the ranking:
// matching items divided by the text of the chat, spread chats last.

import (
	"cmp"
	"context"
	"log/slog"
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
	// Best is the hit whose terms sit closest together among those that were read (the tightest window, earliest on a
	// tie), the row's line and jump target; absent on a title-only match.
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
	chats map[string]*store.ChatFound
	// counts says that a turn's number of items is taken for the number of its hits: nothing in the query is left to the
	// scan but a word too short for the index. It is one too high for a message that a later wake draws in its heading.
	counts bool
}

// askIndex answers nil when the index knows nothing about q: no word of it is long enough.
func (s *Store) askIndex(ctx context.Context, q *searchQuery) (*indexAnswer, error) {
	phrases := indexPhrases(q.terms)
	if len(phrases) == 0 {
		return nil, nil
	}
	view := store.HooksHidden
	if s.hooksShown() {
		view = store.HooksShown
	}
	chats, err := s.db.Search(ctx, phrases, view)
	if err != nil {
		return nil, err
	}
	return &indexAnswer{chats: chats, counts: q.file == "" && q.tool == "" && q.turn < 0}, nil
}

// readTurns is how many of the turns the index names are read first for the line to show, those with the words close
// together before the others.
const readTurns = 5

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
	found := ask.chats[chat]
	if found == nil {
		return itemScan{best: -1}, nil
	}
	fresh, err := s.scanTurns(ctx, chat, found, found.Stale, q)
	if err != nil {
		return itemScan{}, err
	}
	named, err := s.scanFirst(ctx, chat, found, q, ask.counts)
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
	case q.matcher.Terms() < 2:
		named = itemScan{best: -1}
	default:
		if named, err = s.scanTurns(ctx, chat, found, found.Apart, q); err != nil {
			return itemScan{}, err
		}
		named.res.Matched += fresh.res.Matched
		named.res.Matches = append(named.res.Matches, fresh.res.Matches...)
		if named.res.Matched > 0 {
			named.res.Spread, named.best = true, 0
		}
	}
	named.chars = freshChars + int(found.Bytes)
	return named, nil
}

// direct reports hits that hold every word in one item.
func (sc *itemScan) direct() bool { return sc.res.Matched > 0 && !sc.res.Spread }

// scanFirst scans turns the index names until one has a line to show, and counts by the index. When the scan has to
// count, it reads them all.
func (s *Store) scanFirst(ctx context.Context, chat string, found *store.ChatFound, q *searchQuery, counts bool) (itemScan, error) {
	hits := found.Hits
	if !counts {
		return s.scanTurns(ctx, chat, found, hits, q)
	}
	counted := 0
	for _, h := range hits {
		counted += h.Items
	}
	// Each round reads twice as many, since a short word can be in none of thousands.
	for n := readTurns; len(hits) > 0; n *= 2 {
		some := hits[:min(n, len(hits))]
		hits = hits[len(some):]
		sc, err := s.scanTurns(ctx, chat, found, some, q)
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

// scanTurns is the scan over some turns of a chat and of its sub-agents.
func (s *Store) scanTurns(ctx context.Context, chat string, found *store.ChatFound, turns []store.Hit, q *searchQuery) (itemScan, error) {
	if len(turns) == 0 {
		return itemScan{best: -1}, nil
	}
	want := map[string][]string{} // by session
	var cards []string
	for _, t := range turns {
		want[t.Session] = append(want[t.Session], t.Turn)
		if t.Card != "" {
			cards = append(cards, t.Card)
		}
	}
	own := slices.Concat(want[""], cards)
	items, err := s.itemsOf(ctx, store.LogKey{Kind: store.ChatLog, Owner: chat}, own, found.Hidden)
	if err != nil {
		return itemScan{}, err
	}
	if len(want) > 1 || want[""] == nil {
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
		under, err := s.itemsOf(ctx, store.LogKey{Kind: store.ChildLog, Owner: chat, Session: child.Session}, turns, nil)
		if err != nil {
			return nil, err
		}
		items, _ = withChildItems(items, child, under)
	}
	asked := setOf(want[""])
	return slices.DeleteFunc(items, func(it searchItem) bool { return it.under == nil && !asked[it.turn] }), nil
}

func setOf(turns []string) map[string]bool {
	set := make(map[string]bool, len(turns))
	for _, turn := range turns {
		set[turn] = true
	}
	return set
}

// drawnAmong is those of turns that their own lines draw, as the rail has them (turnState.drawn).
func drawnAmong(entries []marotte.Entry, turns []string) map[string]struct{} {
	drawn, plans := map[string]struct{}{}, map[string]int{}
	asked := setOf(turns)
	for i := range entries {
		e := &entries[i]
		if !asked[e.Turn] {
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

// itemsOf is what some turns of a log draw, with what its other turns say about them, but for the hidden ones.
func (s *Store) itemsOf(ctx context.Context, log store.LogKey, turns, hidden []string) ([]searchItem, error) {
	rows, err := s.db.Log(log).Turns(ctx, turns, hidden)
	if err != nil {
		return nil, err
	}
	entries, err := decodeRows(rows)
	if err != nil {
		return nil, err
	}
	// Before the view: a turn that only a hidden hook draws stands in the transcript all the same.
	drawn := drawnAmong(entries, turns)
	entries = s.searchView(entries)
	return searchItems(entries, indexSearchTurns(entries, drawn)), nil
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
