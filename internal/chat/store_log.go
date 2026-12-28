package chat

// Every EntryLog call the agent and command packages make goes through the Store, under the chat's
// per-chat mutex, so a header write and a log append never race.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/subject"
)

// ErrChatNotFound reports an operation on a chat with no header and no init to
// write one.
var ErrChatNotFound = errors.New("chat: not found")

// logFor answers the chat's entry log, opening it on first use with the header's hooks and the store's log cap. The
// caller holds the chat's lock, so the open's store-open closer writes the header under it.
func (s *Store) logFor(ctx context.Context, chatID marotte.ChatID) (*EntryLog, error) {
	if v, ok := s.logs.Load(chatID); ok {
		if l, isLog := v.(*EntryLog); isLog {
			return l, nil
		}
	}
	rows := s.db.Log(store.LogKey{Kind: store.ChatLog, Owner: string(chatID)})
	l, err := OpenEntryLog(ctx, rows, s.header(chatID), withLogCap(s.logCap))
	if err != nil {
		return nil, err
	}
	// The log is published only once the queue is settled: a cached log is never
	// held again, so an unsettled one would leave a previous process's rows
	// sendable for this process's life.
	c, settled, err := s.holdQueuedLocked(ctx, chatID, l)
	if err != nil {
		return nil, fmt.Errorf("chat open: settle queued rows: %w", err)
	}
	s.logs.Store(chatID, l)
	// The first open is when a client can first learn the read position, and any reader may be
	// first; the settle's save announces nothing, so this one frame carries both. The `chat`
	// version stays: the transcript did not move.
	if c != nil && (settled || l.readPosition() != 0) {
		s.headers.Mark(chatID)
	}
	return l, nil
}

// holdQueuedLocked settles the run list a previous process left, at the log's first open in this one and after the
// store-open closer. A row whose id a turn_open already carries was sent and only lost its removal, so it goes; every
// other row is held, shown and never sent automatically, because nothing in this process saw it queued, and every
// entry that is not a row (a head, a retry) goes with the process that ran it (marotte.SanitizeRun), as does a
// compaction's Chat.Compacting. It answers the header, nil for a chat with no header, which has nothing to settle,
// and whether it saved one, which it does not announce. Caller holds the chat's mutex.
func (s *Store) holdQueuedLocked(ctx context.Context, chatID marotte.ChatID, l *EntryLog) (*marotte.Chat, bool, error) {
	c, err := s.load(ctx, chatID)
	switch {
	case errors.Is(err, ErrChatNotFound):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	case !c.Compacting && !slices.ContainsFunc(c.Run, func(e marotte.RunEntry) bool { return e.State != marotte.RunHeld }):
		return c, false, nil
	}
	entries, err := l.All(ctx)
	if err != nil {
		return nil, false, err
	}
	sent, steered := recordedSends(entries)
	if rerr := s.recordHandedSteersLocked(ctx, chatID, l, c.Run, steered); rerr != nil {
		return nil, false, rerr
	}
	edited, err := s.saveEdits(ctx, []Edit{{Chat: chatID, quiet: true, Mutate: func(c *marotte.Chat, exists bool) bool {
		if !exists {
			return false
		}
		run := slices.DeleteFunc(slices.Clone(c.Run), func(e marotte.RunEntry) bool { return sent[e.ID] })
		c.Run = marotte.SanitizeRun(run, true)
		c.RunVersion++
		c.Compacting = false
		return true
	}}}, nil)
	if err != nil {
		return nil, false, err
	}
	return edited[0].saved, edited[0].saved != nil, nil
}

// recordedSends is the message ids the log holds a prompt for, and the steer keys it holds a steer entry for. A
// batch read entry sits under its probe's id and names its rows' keys in Resends, so those keys count too.
func recordedSends(entries []marotte.Entry) (sent, steered map[string]bool) {
	sent, steered = make(map[string]bool), make(map[string]bool)
	for i := range entries {
		if open, ok := promptOf(&entries[i]); ok {
			sent[open.Prompt.ID] = true
		}
		if entries[i].Kind != marotte.EntryKindSteer {
			continue
		}
		steered[entries[i].ID] = true
		var steer marotte.EntrySteer
		if json.Unmarshal(entries[i].Payload, &steer) == nil {
			for _, key := range steer.Resends {
				steered[key] = true
			}
		}
	}
	return sent, steered
}

// recordHandedSteersLocked writes a dropped/restart steer entry for each row the previous process handed kiro-cli as
// a steer (offered or in its buffer) that the log holds no steer entry for: the process ended before the transcript's
// read entry or the orderly shutdown note. SanitizeRun forgets those rows, so this entry is the only record of the
// row's id, words, sender and typed bit; it carries the words because a replay may not hold them, and the merge pairs
// a replayed copy with it by id. It runs before the run list is saved, so a failed write keeps the rows for the next
// open. Caller holds the chat's mutex.
func (s *Store) recordHandedSteersLocked(
	ctx context.Context, chatID marotte.ChatID, l *EntryLog, run []marotte.RunEntry, steered map[string]bool,
) error {
	for i := range run {
		e := &run[i]
		id := marotte.SteerIDFor(e.ID)
		if e.Kind != marotte.RunKindRow || e.Row == nil || e.Turn != "" || steered[id] ||
			(e.State != marotte.RunOffered && e.State != marotte.RunInKAS) {
			continue
		}
		payload, err := json.Marshal(marotte.EntrySteer{
			Text: e.Row.Text, Origin: marotte.SteerOriginUser, State: marotte.SteerStateDropped,
			Reason: marotte.SteerReasonRestart, Caller: e.Row.Caller, Typed: e.Row.Typed,
		})
		if err != nil {
			return err
		}
		entry := &marotte.Entry{ID: id, Kind: marotte.EntryKindSteer, Payload: payload}
		minted, err := l.appendBetweenTurns(ctx, entry)
		if err != nil {
			return fmt.Errorf("record a steer the previous process handed kiro-cli: %w", err)
		}
		for _, m := range minted {
			s.index.extend(chatID, m)
		}
		s.index.extend(chatID, entry)
	}
	return nil
}

// OpenTurn appends a turn_open to the chat's log and answers the entry, whose ID is
// the turn id every later entry carries. init writes the header for a chat that has
// none yet, so the record exists before the log's first line; a chat with no header
// and no init is ErrChatNotFound, a recently deleted id is ErrTombstoned, and one whose purge teardown still runs is
// ErrInTeardown. The open is a use of the chat; one that cannot be noted is a Warn and does not fail the open.
func (s *Store) OpenTurn(ctx context.Context, chatID marotte.ChatID, spec *TurnSpec, init func(c *marotte.Chat)) (*marotte.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if err := s.headerErr(ctx, chatID); err != nil {
		if !errors.Is(err, ErrChatNotFound) {
			return nil, err
		}
		if absent := s.absentErr(chatID); init == nil || !errors.Is(absent, ErrChatNotFound) {
			return nil, absent
		}
		if _, err := s.mutateLocked(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
			if exists {
				return false
			}
			init(c)
			return true
		}); err != nil {
			return nil, err
		}
	}
	l, err := s.logFor(ctx, chatID)
	if err != nil {
		return nil, err
	}
	opened, err := l.OpenTurn(ctx, spec)
	if err != nil {
		return nil, err
	}
	if _, err := s.saveEdits(ctx, []Edit{{Chat: chatID, quiet: true, Mutate: func(_ *marotte.Chat, exists bool) bool { return exists }}}, nil); err != nil {
		slog.Warn("the start of a turn was not noted on its chat", "chat_id", chatID, "error", err)
	}
	s.index.extend(chatID, opened)
	return opened, nil
}

// EntrySink is a chat's log as turnlog's Sink: one value per chat, handed to every
// turnlog.Turn opened on it.
type EntrySink struct {
	store  *Store
	chatID marotte.ChatID
}

// Sink answers the chat's EntrySink.
func (s *Store) Sink(chatID marotte.ChatID) EntrySink {
	return EntrySink{store: s, chatID: chatID}
}

// Append persists one sealed entry into the chat's log.
func (k EntrySink) Append(ctx context.Context, e *marotte.Entry) error {
	return k.store.Append(ctx, k.chatID, e)
}

// NoteRan files execution evidence for a call of the chat's turn (EntryLog.NoteRan), folded into the search filter.
func (k EntrySink) NoteRan(ctx context.Context, turn, callID, terminalID string) (e *marotte.Entry, err error) {
	err = k.store.withLog(ctx, k.chatID, func(l *EntryLog) error {
		if e, err = l.NoteRan(ctx, turn, callID, terminalID); e != nil {
			k.store.index.extend(k.chatID, e)
		}
		return err
	})
	return e, err
}

// Ran reports execution evidence for a call of the chat's turn (EntryLog.Ran).
func (k EntrySink) Ran(turn, callID string) (ran bool) {
	_ = k.store.withLog(context.Background(), k.chatID, func(l *EntryLog) error {
		ran = l.Ran(turn, callID)
		return nil
	})
	return ran
}

// Owner is the chat's turn a frame for callID belongs to (EntryLog.Owner).
func (k EntrySink) Owner(callID string) (turn string, final, ok bool) {
	_ = k.store.withLog(context.Background(), k.chatID, func(l *EntryLog) error {
		turn, final, ok = l.Owner(callID)
		return nil
	})
	return turn, final, ok
}

// AppendLate files a call's late result in the chat's log (EntryLog.AppendLate), each filed entry folded into the
// search filter.
func (s *Store) AppendLate(ctx context.Context, chatID marotte.ChatID, late *LateResult) (filed []*marotte.Entry, err error) {
	err = s.withLog(ctx, chatID, func(l *EntryLog) error {
		filed, err = l.AppendLate(ctx, nil, late.Turn, late)
		for _, e := range filed {
			s.index.extend(chatID, e)
		}
		return err
	})
	return filed, err
}

// Append persists one sealed entry: seq assigned, ts stamped, written and synced,
// then folded into the chat's search filter; a refused append extends nothing.
func (s *Store) Append(ctx context.Context, chatID marotte.ChatID, e *marotte.Entry) error {
	return s.withLog(ctx, chatID, func(l *EntryLog) error {
		if err := l.Append(ctx, e); err != nil {
			return err
		}
		s.index.extend(chatID, e)
		return nil
	})
}

// AppendBetweenTurns files a lane-less entry belonging to no open turn after the
// newest turn's close, or mints a closed event carrier on an empty log to land it in
// (EntryLog.appendBetweenTurns).
func (s *Store) AppendBetweenTurns(ctx context.Context, chatID marotte.ChatID, e *marotte.Entry) (minted []*marotte.Entry, err error) {
	err = s.withLog(ctx, chatID, func(l *EntryLog) error {
		minted, err = l.appendBetweenTurns(ctx, e)
		if err != nil {
			return err
		}
		for _, m := range minted {
			s.index.extend(chatID, m)
		}
		s.index.extend(chatID, e)
		return nil
	})
	return minted, err
}

// NewestTurn is the chat log's newest surviving turn (EntryLog.NewestTurn); false for a log with none.
func (s *Store) NewestTurn(ctx context.Context, chatID marotte.ChatID) (turn string, held bool, err error) {
	err = s.readLog(ctx, chatID, func(l *EntryLog) error {
		turn, held = l.newestTurn()
		return nil
	})
	return turn, held, err
}

// AppendAfterTurn files a lane-less entry into the chat's named turn, after what it holds, and folds it into the
// search filter (EntryLog.appendAfterTurn).
func (s *Store) AppendAfterTurn(ctx context.Context, chatID marotte.ChatID, turn string, e *marotte.Entry) error {
	return s.withLog(ctx, chatID, func(l *EntryLog) error {
		if err := l.appendAfterTurn(ctx, turn, e); err != nil {
			return err
		}
		s.index.extend(chatID, e)
		return nil
	})
}

// withLog runs op on the chat's log under its lock. A chat with no header is
// ErrChatNotFound: nothing appends to a record that does not exist, and a removed
// chat's log answers ErrTombstoned from inside. A log that is open already asks for no header: a deletion takes it
// out under this lock, and a line must not wait for a reader of the database.
func (s *Store) withLog(ctx context.Context, chatID marotte.ChatID, op func(l *EntryLog) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if v, ok := s.logs.Load(chatID); ok {
		if l, isLog := v.(*EntryLog); isLog {
			return op(l)
		}
	}
	l, err := s.openedLog(ctx, chatID)
	if err != nil {
		return err
	}
	return op(l)
}

// openedLog is logFor behind the header check: a chat with no header has no log to open.
func (s *Store) openedLog(ctx context.Context, chatID marotte.ChatID) (*EntryLog, error) {
	if err := s.headerErr(ctx, chatID); err != nil {
		if !errors.Is(err, ErrChatNotFound) {
			return nil, err
		}
		if s.isTombstoned(chatID) {
			return nil, ErrTombstoned
		}
		return nil, fmt.Errorf("%w: %s", ErrChatNotFound, chatID)
	}
	return s.logFor(ctx, chatID)
}

// All answers every entry of the chat's log in file order, decoded after the chat's lock. Empty for a chat whose log
// does not exist.
func (s *Store) All(ctx context.Context, chatID marotte.ChatID) ([]marotte.Entry, error) {
	var read *TurnRead
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		read = l.snapshotAll()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return read.Entries(ctx)
}

// turnEntries answers one turn's surviving entries in file order, decoded after the chat's lock.
// errTurnNotInLog when the log does not hold the turn or a rewind took it.
func (s *Store) turnEntries(ctx context.Context, chatID marotte.ChatID, turn string) ([]marotte.Entry, error) {
	var read *TurnRead
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		var err error
		read, err = l.snapshotTurn(turn, 0)
		return err
	})
	if err != nil {
		return nil, err
	}
	return read.Entries(ctx)
}

// UnsettledWorkflowMessages answers the chat's workflow messages nothing has settled, oldest first.
func (s *Store) UnsettledWorkflowMessages(ctx context.Context, chatID marotte.ChatID) ([]marotte.WorkflowMessage, error) {
	var out []marotte.WorkflowMessage
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		out = l.UnsettledWorkflowMessages()
		return nil
	})
	return out, err
}

// WakeCauses is the chat log's EntryLog.wakeCauses for session.
func (s *Store) WakeCauses(ctx context.Context, chatID marotte.ChatID, session string) (marotte.WakeCauses, error) {
	var out marotte.WakeCauses
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		out = l.wakeCauses(session)
		return nil
	})
	return out, err
}

// ResentKeys is the chat log's EntryLog.resentKeys.
func (s *Store) ResentKeys(ctx context.Context, chatID marotte.ChatID) (map[string]bool, error) {
	var out map[string]bool
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		out = l.resentKeys()
		return nil
	})
	return out, err
}

// HoldsTurnsOf is the chat log's EntryLog.holdsTurnsOf for session.
func (s *Store) HoldsTurnsOf(ctx context.Context, chatID marotte.ChatID, session string) (bool, error) {
	var out bool
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		out = l.holdsTurnsOf(session)
		return nil
	})
	return out, err
}

// AwaitsRunName is the chat log's EntryLog.awaitsRunName for run.
func (s *Store) AwaitsRunName(ctx context.Context, chatID marotte.ChatID, run string) (bool, error) {
	var out bool
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		out = l.awaitsRunName(run)
		return nil
	})
	return out, err
}

// logPage is GET /api/chats/{id}'s answer: the header, one window of whole turns,
// the open tails of the open turns inside it, the registry's liveness verdict
// and the stamps, one per list they certify: the `chat` stamp certifies Entries,
// each `live_turn` stamp its turn's newest sealed seq. Nothing certifies
// OpenEntries or Live; a turn opened between the registry read and the window
// read is in Entries with no stamp and no tail, and the client learns it from
// its own turn_opened frame.
type logPage struct {
	Draft string
	// Taken is the words a resend took from the message box (WithTakenDraft), on the newest page only.
	Taken string
	// DraftSource is the MCP App server whose suggestion Draft is, "" for the reader's own words.
	DraftSource string
	Entries     []marotte.Entry
	OpenEntries []marotte.OpenEntry
	Subject     []*marotte.SubjectStamp
	LiveRev     marotte.LiveRev
	Chat        marotte.ChatHeader
	HasMore     bool
	Live        bool
}

// runtimeTails is what the runtime holds beside the newest page's log: the open turns' tails and the words a resend
// took from the message box.
func (s *Store) runtimeTails(chatID marotte.ChatID) (tails []OpenTurnTail, taken string) {
	if s.openTurns != nil {
		tails = s.openTurns(chatID)
	}
	if s.takenDraft != nil {
		taken = s.takenDraft(chatID)
	}
	return tails, taken
}

// pageBytes caps the log bytes of a page's turns after its newest, which is served whole however large; a page never
// splits a turn.
// 1 MiB keeps a page near the cost of the 11 to 545 KB pages (11 to 100 ms server, one short client task), where 20
// tool-heavy turns reached 5.7 MB and a 178 to 343 ms client ingest.
const pageBytes = 1 << 20

// page reads the window (EntryLog.window) of at most `turns` whole turns, every turn after the newest within pageBytes
// of log, newest or below `before`, with everything the transcript GET serves beside them. False only for a chat with no header: a header
// that exists but could not be read is an error, so a caller never answers "gone" for it. A `before` the log does not hold is an error the
// handler answers 400.
// The registry (Live and the open tails) is read BEFORE the chat's lock: its writers take the store
// lock inside their own, so the reverse order deadlocks. The stamps are read under the lock with
// the window's snapshot, so each certifies exactly the entries served; a tail sealed in between is reconciled
// by id (openTail). An older page carries the `chat` stamp alone and no tails.
func (s *Store) page(ctx context.Context, chatID marotte.ChatID, turns int, before string) (*logPage, bool, error) {
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	live, liveRev := s.isLiveChat(chatID)
	var (
		tails []OpenTurnTail
		taken string
	)
	if before == "" {
		tails, taken = s.runtimeTails(chatID)
	}
	snap, err := s.pageSnapshot(ctx, chatID, turns, before, tails)
	if snap == nil || err != nil {
		return nil, false, err
	}
	entries, err := snap.win.Entries(ctx)
	if errors.Is(err, store.ErrRewritten) {
		return s.page(ctx, chatID, turns, before)
	}
	if err != nil {
		return nil, false, err
	}
	nameChildCards(snap.cards, entries)
	page := snap.page
	page.Entries, page.Live, page.LiveRev, page.Taken = entries, live, liveRev, taken
	for _, tail := range tails {
		seq, inWindow := snap.tailSeqs[tail.ID]
		if !inWindow {
			continue
		}
		open, ok := openTail(tail, entries)
		if !ok {
			continue
		}
		page.OpenEntries = append(page.OpenEntries, open...)
		page.Subject = append(page.Subject,
			s.restStamp(subject.KindLiveTurn, tail.ID, liveTurnVersion(tail.ID, seq)))
	}
	return page, true, nil
}

// pageRead is what page takes in one hold of the chat's lock: the page without its entries, the window's snapshot,
// the cards to name and the newest seq of each tail's turn the window holds.
type pageRead struct {
	page     *logPage
	cards    map[string]string
	tailSeqs map[string]uint64
	win      window
}

// pageSnapshot is page's read under the chat's lock, nil for a chat with no header.
func (s *Store) pageSnapshot(ctx context.Context, chatID marotte.ChatID, turns int, before string, tails []OpenTurnTail) (*pageRead, error) {
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if _, err := s.load(ctx, chatID); errors.Is(err, ErrChatNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	l, err := s.logFor(ctx, chatID)
	if err != nil {
		return nil, err
	}
	// Read again: a first open can rewrite the queue (holdQueuedLocked), and the
	// page must not serve the header from before it.
	c, err := s.load(ctx, chatID)
	if err != nil {
		return nil, err
	}
	win, err := l.window(turns, before, pageBytes)
	if err != nil {
		return nil, err
	}
	version, _ := s.versions.Current(subject.KindChat, string(chatID))
	snap := &pageRead{
		page: &logPage{
			Chat:        s.wireHeader(chatID, c),
			Draft:       c.Draft,
			DraftSource: c.DraftSource,
			OpenEntries: []marotte.OpenEntry{},
			HasMore:     win.HasMore,
			Subject:     []*marotte.SubjectStamp{s.restStamp(subject.KindChat, string(chatID), version)},
		},
		cards:    s.childCards(ctx, chatID),
		tailSeqs: make(map[string]uint64, len(tails)),
		win:      win,
	}
	for _, tail := range tails {
		if win.holds(tail.ID) {
			snap.tailSeqs[tail.ID], _ = l.newestSeq(tail.ID)
		}
	}
	return snap, nil
}

// openTail reconciles a tail read before the store lock against the entries read
// under it: an open entry the window already holds sealed in between and is
// dropped (the client replaces an open entry by id on entry_sealed, so serving
// both would be the same shape), and a tail whose turn_close the window holds
// closed in between and is no tail at all, so false.
func openTail(tail OpenTurnTail, sealed []marotte.Entry) ([]marotte.OpenEntry, bool) {
	sealedIDs := make(map[string]struct{}, len(tail.Entries))
	for i := range sealed {
		e := &sealed[i]
		if e.Turn != tail.ID {
			continue
		}
		if e.Kind == marotte.EntryKindTurnClose {
			return nil, false
		}
		sealedIDs[e.ID] = struct{}{}
	}
	open := make([]marotte.OpenEntry, 0, len(tail.Entries))
	for _, oe := range tail.Entries {
		if _, done := sealedIDs[oe.ID]; done {
			continue
		}
		open = append(open, oe)
	}
	return open, true
}

// TurnPage is GET /api/chats/{id}/turns/{turn}'s answer: one turn's entries past
// `after`, its open tails, and its live_turn stamp when the registry holds it open.
type TurnPage struct {
	Entries     []marotte.Entry
	OpenEntries []marotte.OpenEntry
	Subject     []*marotte.SubjectStamp
	// calls are the turn's tool_calls before `after` that a result in Entries may join.
	calls []marotte.Entry
}

// TurnPage reads one turn from seq from INCLUSIVE: the repair read a client runs
// when a seq it holds is behind the log's, and from == 0 the whole turn with its
// turn_open. A turn the log does not hold is an error the handler answers 404
// with; a chat with no header is ErrChatNotFound. The registry is read before the
// chat's lock for Page's reason, and the tail is reconciled the same way.
func (s *Store) TurnPage(ctx context.Context, chatID marotte.ChatID, turn string, from uint64) (*TurnPage, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var tails []OpenTurnTail
	if s.openTurns != nil {
		tails = s.openTurns(chatID)
	}
	read, cards, err := s.turnSnapshot(ctx, chatID, turn, from)
	if err != nil {
		return nil, err
	}
	entries, calls, err := read.Range(ctx)
	if err != nil {
		return nil, err
	}
	newestSeq := pageNewestSeq(entries, from)
	nameChildCards(cards, entries)
	page := &TurnPage{
		Entries:     entries,
		OpenEntries: []marotte.OpenEntry{},
		Subject:     []*marotte.SubjectStamp{},
		calls:       calls,
	}
	for _, tail := range tails {
		if tail.ID != turn {
			continue
		}
		open, ok := openTail(tail, entries)
		if !ok {
			continue
		}
		page.OpenEntries = append(page.OpenEntries, open...)
		page.Subject = append(page.Subject,
			s.restStamp(subject.KindLiveTurn, turn, liveTurnVersion(turn, newestSeq)))
	}
	return page, nil
}

// turnSnapshot is TurnPage's read under the chat's lock: the turn from seq from, and the cards to name.
func (s *Store) turnSnapshot(ctx context.Context, chatID marotte.ChatID, turn string, from uint64) (*TurnRead, map[string]string, error) {
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	l, err := s.openedLog(ctx, chatID)
	if err != nil {
		return nil, nil, err
	}
	read, err := l.snapshotTurn(turn, from)
	if err != nil {
		return nil, nil, err
	}
	return read, s.childCards(ctx, chatID), nil
}

// pageNewestSeq is the seq a page of a turn from seq from speaks for: its newest entry, or from - 1 for an empty page,
// never the log's counter, which a concurrent seal could advance past the page. A held turn always has its turn_open,
// so from == 0 is never an empty page.
func pageNewestSeq(page []marotte.Entry, from uint64) uint64 {
	if n := len(page); n > 0 {
		return page[n-1].Seq
	}
	return from - 1
}

// liveTurnVersion is the live_turn subject's version, `<turn>:<seq>`: the one
// spelling the page, the digest resolver and the entry frames share.
func liveTurnVersion(turn string, seq uint64) string {
	return turn + ":" + strconv.FormatUint(seq, 10)
}

// searchable is the in-chat search's read: every sealed entry beside the set of
// turn ids the rail draws, and each sub-agent's log, snapshotted under one lock so they
// describe one state.
func (s *Store) searchable(ctx context.Context, chatID marotte.ChatID) (entries []marotte.Entry, drawn map[string]struct{}, children []subagentRead, err error) {
	var snap logsRead
	err = s.readLog(ctx, chatID, func(l *EntryLog) error {
		var rerr error
		snap, rerr = s.snapshotLogsLocked(ctx, chatID, l)
		drawn = drawnSet(l.RailRows())
		return rerr
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if entries, children, err = snap.decode(ctx); err != nil {
		return nil, nil, nil, err
	}
	return s.searchView(entries), drawn, s.searchViews(children), nil
}

// transcript is the export's read: every entry of the chat's log and each
// sub-agent's log, snapshotted under one lock.
func (s *Store) transcript(ctx context.Context, chatID marotte.ChatID) (entries []marotte.Entry, children []subagentRead, err error) {
	var snap logsRead
	err = s.readLog(ctx, chatID, func(l *EntryLog) error {
		var rerr error
		snap, rerr = s.snapshotLogsLocked(ctx, chatID, l)
		return rerr
	})
	if err != nil {
		return nil, nil, err
	}
	return snap.decode(ctx)
}

func drawnSet(rows []marotte.TurnSummary) map[string]struct{} {
	drawn := make(map[string]struct{}, len(rows))
	for i := range rows {
		drawn[rows[i].ID] = struct{}{}
	}
	return drawn
}

// railRows answers one row per drawn turn, oldest first; empty for a chat whose
// log does not exist.
func (s *Store) railRows(ctx context.Context, chatID marotte.ChatID) ([]marotte.TurnSummary, error) {
	var out []marotte.TurnSummary
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		out = l.RailRows()
		return nil
	})
	return out, err
}

// readLog runs a read over the chat's log under its lock. A chat with a header and
// no log yet is the normal state of a fresh chat, so the log is opened (empty) rather
// than refused; a chat with no header is ErrChatNotFound.
func (s *Store) readLog(ctx context.Context, chatID marotte.ChatID, op func(l *EntryLog) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	l, err := s.openedLog(ctx, chatID)
	if err != nil {
		return err
	}
	return op(l)
}

// Revert is the rewind's store half: ONE appended turn_revert, nothing cut or re-closed. It answers
// the record for the caller's entry_appended and, when the log had to mint a carrier, the carrier's
// turn_open and turn_close, which the caller announces ahead of the record.
// The header counters are a cache rebuilt from the log, so a failed counter write is a Warn and
// never fails a durable revert. The caller holds the lifecycle mutex across the registry check and
// this call.
func (s *Store) Revert(ctx context.Context, chatID marotte.ChatID, turn, kasMessageID string) (record *marotte.Entry, minted []*marotte.Entry, err error) {
	err = s.withLog(ctx, chatID, func(l *EntryLog) error {
		s.index.drop(chatID)
		var rerr error
		record, minted, rerr = l.Revert(ctx, turn, marotte.TurnRevertCauseRewind, kasMessageID)
		return rerr
	})
	if err != nil {
		return nil, nil, err
	}
	if cerr := s.WriteCounters(ctx, chatID); cerr != nil {
		slog.Warn("chat store: counters not cached after a revert",
			"chat", chatID, "turn", turn, "error", cerr)
	}
	s.bumpChatWindow(ctx, chatID)
	return record, minted, nil
}

// Reconcile runs the resume's merge swap over the chat's log and header under the
// chat lock; swap answers whether it rewrote the log. On a rewrite the `chat`
// version is minted and the header is marked for publishing (bumpChatWindow), and
// the minted version comes back for the subject_changed stamp. The caller holds the
// lifecycle mutex across this call, so the swap's gates and its rewrite see one
// log.
func (s *Store) Reconcile(ctx context.Context, chatID marotte.ChatID, swap func(l *EntryLog, h EntryHeader) (bool, error)) (version string, changed bool, err error) {
	err = s.withLog(ctx, chatID, func(l *EntryLog) error {
		// The swap rewrites the log through l.Rewrite, which this store cannot
		// observe, so the search filter is dropped for the whole call.
		s.index.drop(chatID)
		var serr error
		if changed, serr = swap(l, s.header(chatID)); errors.Is(serr, errHalfRead) {
			s.logs.Delete(chatID)
		}
		return serr
	})
	if err != nil || !changed {
		return "", changed, err
	}
	return s.bumpChatWindow(ctx, chatID), true, nil
}

// bumpChatWindow mints the `chat` version after an operation that changed which turns the window
// holds (a revert's append, the merge swap), and marks the header for publishing, so a
// disconnected client's digest sees the record move. A chat with no readable header answers "".
func (s *Store) bumpChatWindow(ctx context.Context, chatID marotte.ChatID) string {
	m := s.lock(chatID)
	m.Lock()
	_, err := s.load(ctx, chatID)
	m.Unlock()
	if err != nil {
		return ""
	}
	version := s.versions.BumpCounter(subject.KindChat, string(chatID))
	s.headers.Mark(chatID)
	return version
}

// WriteCounters caches the log's turn_count and last_turn_outcome on the header
// and marks the header for publishing: the write the closer and the turn open run
// after releasing the lifecycle mutex. It marks even when the counters held,
// because the read position moves at a close that leaves both unchanged.
func (s *Store) WriteCounters(ctx context.Context, chatID marotte.ChatID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m := s.lock(chatID)
	m.Lock()
	l, err := s.openedLog(ctx, chatID)
	if err != nil {
		m.Unlock()
		return err
	}
	err = l.writeCounters(ctx)
	m.Unlock()
	if err != nil {
		return err
	}
	s.versions.BumpCounter(subject.KindChat, string(chatID))
	s.headers.Mark(chatID)
	return nil
}

// Warm opens the chat's log so its read position is projected; a no-op once open.
func (s *Store) Warm(ctx context.Context, chatID marotte.ChatID) error {
	return s.withLog(ctx, chatID, func(*EntryLog) error { return nil })
}

// ReadBound is the chat's read position now, the largest acknowledgement a client can have been
// shown, opening the log when it is not open.
func (s *Store) ReadBound(ctx context.Context, chatID marotte.ChatID) (uint64, error) {
	var bound uint64
	err := s.withLog(ctx, chatID, func(l *EntryLog) error {
		bound = l.readPosition()
		return nil
	})
	return bound, err
}

// NewestRevert answers the id of the LAST turn_revert in the chat's log in file order, false when
// none: the provenance a resume's projection snapshots at open and its swap re-reads.
// EntryLog.NewestRevert owns the definition.
func (s *Store) NewestRevert(ctx context.Context, chatID marotte.ChatID) (string, bool) {
	var id string
	var held bool
	err := s.readLog(ctx, chatID, func(l *EntryLog) error {
		id, held = l.NewestRevert()
		return nil
	})
	if err != nil {
		return "", false
	}
	return id, held
}

// TurnSeq answers a turn's newest sealed seq, false with a nil error for a turn the log does not
// hold: the live_turn stamp's version half. An error is an unread log, never the turn's absence;
// ErrChatNotFound and ErrTombstoned prove the chat's.
func (s *Store) TurnSeq(ctx context.Context, chatID marotte.ChatID, turn string) (seq uint64, held bool, err error) {
	err = s.readLog(ctx, chatID, func(l *EntryLog) error {
		seq, held = l.newestSeq(turn)
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return seq, held, nil
}
