package chat

import (
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/textsearch"
)

// The cross-chat candidate index: one Bloom filter per chat over the rune trigrams of what the scan searches (the
// title, every entry's entrySegments and each message's text as appendProse joins it, via textsearch.FoldText, its sub-agents' logs
// included). It prunes, never decides: no false negatives, and a saturated filter admits all. In memory: the first reading query builds
// it, appends extend it under the chat lock, and a rewind, rewrite, run_named, header write, remove or sub-agent log append drops it.

const (
	// filterBytes is one chat's bits, and with its open turns' tails and tool calls the index's cost per chat.
	filterBytes = 64 << 10
	filterWords = filterBytes / 8
	filterBits  = filterBytes * 8
	// filterHashes is the positions per trigram, double-hashed from one 64-bit hash's halves.
	filterHashes = 3
	trigramRunes = 3
)

// chatFilter is one chat's Bloom filter, complete on entry and grown by every append while queries read it unlocked.
// Bits are set by atomic OR and read by atomic load, and only ever added, so a query before an append's OR sees the
// pre-append log.
type chatFilter struct {
	// tails is each open (turn, lane)'s last message text runes a trigram across the next text entry takes
	// (indexEntry). Written under the chat's lock, or the index's before endBuild publishes the filter; never read
	// by a query.
	tails map[toolRunKey]string
	// turns is each open turn's unsettled calls, held only for a turn with one, so an appended result's title reads
	// its call; the result, else the turn's close, drops each. Same lock as tails.
	turns map[string]*searchTurn
	// words is its own allocation: beside the map it would round the filter up to the next 8 KiB page.
	words *[filterWords]uint64
}

func newChatFilter() *chatFilter {
	return &chatFilter{words: new([filterWords]uint64)}
}

// buildChatFilter indexes one chat's title, every entry and every entry of its sub-agents' logs, folded as the scan
// folds. Undrawn turns are indexed too: drawn flips later, and the filter must stay a superset. A child log's state
// is not kept: a child's append drops the filter (Store.writeSubagentLog).
func buildChatFilter(name string, entries []marotte.Entry, children ...subagentRead) *chatFilter {
	f := newChatFilter()
	f.addText(name)
	for i := range children {
		child := &chatFilter{words: f.words}
		child.indexLog(children[i].entries)
	}
	f.indexLog(entries)
	return f
}

// indexLog indexes one log's entries into f, keeping the open turns' unsettled calls for the appends after it.
func (f *chatFilter) indexLog(entries []marotte.Entry) {
	turns := indexSearchTurns(entries, nil)
	names := wakeFactsOf(entries).names
	closed := make(map[string]struct{})
	for i := range entries {
		f.indexEntry(&entries[i], turns[entries[i].Turn], names)
		if entries[i].Kind == marotte.EntryKindTurnClose {
			closed[entries[i].Turn] = struct{}{}
		}
	}
	// Copied into a fresh map, which holds only the open turns' unsettled calls, not a whole chat's buckets.
	for id, t := range turns {
		if _, done := closed[id]; done || len(t.calls) == 0 {
			continue
		}
		if f.turns == nil {
			f.turns = make(map[string]*searchTurn, len(turns))
		}
		f.turns[id] = t
	}
}

// addEntry records one appended entry into its open turn, so a tool_call's input is indexed whole before its
// result's diff drops a leaf at query time. A filter may hold more than the scan reads, never less.
func (f *chatFilter) addEntry(e *marotte.Entry) {
	t := newSearchTurn(false)
	if e.Kind == marotte.EntryKindToolCall || e.Kind == marotte.EntryKindToolResult {
		t = f.toolTurn(e.Turn)
	}
	t.observe(e)
	f.indexEntry(e, t, nil)
}

// toolTurn is turn's held calls, minted on its first tool entry; only a tool entry reads another entry's state.
func (f *chatFilter) toolTurn(turn string) *searchTurn {
	if f.turns == nil {
		f.turns = make(map[string]*searchTurn)
	}
	t := f.turns[turn]
	if t == nil {
		t = newSearchTurn(false)
		f.turns[turn] = t
	}
	return t
}

// indexEntry adds an entry's entrySegments, a text entry's through appendProse after its lane's tail, whatever a view
// drops between the two: every trigram across a message's join is held, and a few across a break the scan never
// joins, which a superset allows.
func (f *chatFilter) indexEntry(e *marotte.Entry, t *searchTurn, names map[string]string) {
	segs := entrySegments(e, t, names)
	if e.Kind != marotte.EntryKindText {
		for _, seg := range segs {
			f.addText(seg.text)
		}
		switch e.Kind {
		case marotte.EntryKindToolResult:
			f.settle(e, t)
		case marotte.EntryKindTurnClose:
			// No text or result follows its turn's close (only lane-less between-turns kinds do), so its state is dead.
			maps.DeleteFunc(f.tails, func(k toolRunKey, _ string) bool { return k.turn == e.Turn })
			delete(f.turns, e.Turn)
			if len(f.turns) == 0 {
				f.turns = nil
			}
		default:
		}
		return
	}
	if f.tails == nil {
		f.tails = make(map[toolRunKey]string)
	}
	k := toolRunKey{turn: e.Turn, lane: e.Lane}
	var b strings.Builder
	b.WriteString(f.tails[k])
	appendProse(&b, segs)
	text := b.String()
	f.addText(text)
	// A clone: the slice would keep the whole joined text alive.
	f.tails[k] = strings.Clone(trigramTail(text))
}

// settle indexes the title the scan files under a result's call, which was indexed before the result arrived, and
// drops the call: nothing reads a settled one again. A call not yet seen stays for its own entry to join.
func (f *chatFilter) settle(e *marotte.Entry, t *searchTurn) {
	id := marotte.ToolCallIDOfResult(e.ID)
	c := t.calls[id]
	if c == nil {
		return
	}
	f.addText(c.title())
	if c.call != nil {
		delete(t.calls, id)
	}
}

// trigramTail is the runes of s a trigram can still take from it: the last trigramRunes-1, or s when it has fewer.
func trigramTail(s string) string {
	at := len(s)
	for range trigramRunes - 1 {
		if at == 0 {
			break
		}
		_, size := utf8.DecodeLastRuneInString(s[:at])
		at -= size
	}
	return s[at:]
}

func (f *chatFilter) addText(s string) {
	var a, b rune
	seen := 0
	for _, r := range textsearch.FoldText(s) {
		seen++
		if seen >= trigramRunes {
			f.add(trigramKey(a, b, r))
		}
		a, b = b, r
	}
}

func (f *chatFilter) add(key uint64) {
	h1, h2 := splitHash(key)
	for i := range uint64(filterHashes) {
		pos := (h1 + i*h2) & (filterBits - 1)
		atomic.OrUint64(&f.words[pos>>6], 1<<(pos&63))
	}
}

// holdsAll reports whether every key's positions are set. No keys holds, so a query whose words are all under three
// runes matches every chat.
func (f *chatFilter) holdsAll(keys []uint64) bool {
	for _, key := range keys {
		h1, h2 := splitHash(key)
		for i := range uint64(filterHashes) {
			pos := (h1 + i*h2) & (filterBits - 1)
			if atomic.LoadUint64(&f.words[pos>>6])&(1<<(pos&63)) == 0 {
				return false
			}
		}
	}
	return true
}

// A rune is at most 21 bits, so three fit in one key.
const (
	runeBits = 21
	runeMask = 1<<runeBits - 1
)

// Distinct trigrams never share one.
func trigramKey(a, b, c rune) uint64 {
	return uint64(a&runeMask)<<(2*runeBits) | uint64(b&runeMask)<<runeBits | uint64(c&runeMask)
}

// The packed key goes through splitmix64's finalizer first, or the halves would carry rune
// structure. The step is forced odd so positions stay distinct.
func splitHash(key uint64) (h1, h2 uint64) {
	h := key
	h = (h ^ (h >> 30)) * 0xbf58476d1ce4e5b9
	h = (h ^ (h >> 27)) * 0x94d049bb133111eb
	h ^= h >> 31
	return h & (1<<32 - 1), h>>32 | 1
}

// queryTrigrams returns the trigram keys of every word the matcher scans, a phrase's words one by one since no
// trigram spans the whitespace between them; a word under three runes adds none. Prepared as the matcher folds, so
// no trigram is demanded the scan never looks for.
func queryTrigrams(terms []textsearch.Term) []uint64 {
	var keys []uint64
	for _, t := range terms {
		for _, w := range t.Words {
			runes := []rune(textsearch.FoldText(w))
			for i := 0; i+trigramRunes <= len(runes); i++ {
				keys = append(keys, trigramKey(runes[i], runes[i+1], runes[i+2]))
			}
		}
	}
	return keys
}

// searchIndex holds the filters by chat id, a count of each chat's writes that extend and drop bump, and the
// entries appended while a build of a chat with no filter decodes. The zero value is ready to use.
type searchIndex struct {
	filters map[marotte.ChatID]*chatFilter
	builds  map[marotte.ChatID]*filterBuild
	// writes and dropped never forget a chat: a read that started before a remove must not put a filter after it.
	writes map[marotte.ChatID]uint64
	// dropped is the write count of the chat's newest drop; a build begun before it lacks what that write changed.
	dropped map[marotte.ChatID]uint64
	mu      sync.Mutex
}

// filterBuild is one chat's builds in flight and every entry extend saw meanwhile, each at its write count.
type filterBuild struct {
	appended []countedEntry
	readers  int
}

type countedEntry struct {
	entry  marotte.Entry
	writes uint64
}

func (x *searchIndex) lookup(id marotte.ChatID) (*chatFilter, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	f, ok := x.filters[id]
	return f, ok
}

// beginBuild answers the chat's write count for a build's snapshot, taken under the chat's lock, and holds the
// entries appended from then on until endBuild.
func (x *searchIndex) beginBuild(id marotte.ChatID) uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.builds == nil {
		x.builds = make(map[marotte.ChatID]*filterBuild)
	}
	b := x.builds[id]
	if b == nil {
		b = &filterBuild{}
		x.builds[id] = b
	}
	b.readers++
	return x.writes[id]
}

// endBuild ends a build begun at write count writes, recording f, nil for a failed read, unless the chat has a
// filter or was dropped since. The entries appended since the snapshot go into f first, in write order, under the
// index's lock: extend found no filter to add them to, and the next extend adds to f only after this publishes it.
func (x *searchIndex) endBuild(id marotte.ChatID, writes uint64, f *chatFilter) {
	x.mu.Lock()
	defer x.mu.Unlock()
	b := x.builds[id]
	b.readers--
	if b.readers == 0 {
		delete(x.builds, id)
	}
	if _, indexed := x.filters[id]; f == nil || indexed || x.dropped[id] > writes {
		return
	}
	for i := range b.appended {
		if b.appended[i].writes > writes {
			f.addEntry(&b.appended[i].entry)
		}
	}
	if x.filters == nil {
		x.filters = make(map[marotte.ChatID]*chatFilter)
	}
	x.filters[id] = f
}

func (x *searchIndex) drop(id marotte.ChatID) {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.filters, id)
	x.countLocked(id)
	if x.dropped == nil {
		x.dropped = make(map[marotte.ChatID]uint64)
	}
	x.dropped[id] = x.writes[id]
}

func (x *searchIndex) countLocked(id marotte.ChatID) {
	if x.writes == nil {
		x.writes = make(map[marotte.ChatID]uint64)
	}
	x.writes[id]++
}

// Only a full read builds a filter. The caller holds the chat's lock, ordering this against other appends and, through
// the write count, against a build's snapshot (beginBuild). With no filter, a build in flight keeps a copy of e.
func (x *searchIndex) extend(id marotte.ChatID, e *marotte.Entry) {
	if e.Kind == marotte.EntryKindRunNamed {
		// A name changes the text of wakes filed before it, which only a rebuild indexes.
		x.drop(id)
		return
	}
	x.mu.Lock()
	x.countLocked(id)
	f, ok := x.filters[id]
	if b := x.builds[id]; !ok && b != nil {
		b.appended = append(b.appended, countedEntry{entry: *e, writes: x.writes[id]})
	}
	x.mu.Unlock()
	if ok {
		f.addEntry(e)
	}
}
