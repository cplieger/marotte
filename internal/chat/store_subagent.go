package chat

// A sub-agent kiro-cli runs as its own session is a member of its parent chat for the chat's whole life: its record and
// its log go with the chat, and every read and write takes the parent's record lock.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// ErrInvalidSubagentSession refuses a child session id that is no plain name.
var ErrInvalidSubagentSession = errors.New("chat: invalid sub-agent session id")

// ErrSubagentNotFound is a chat that exists with no record of the named child.
var ErrSubagentNotFound = errors.New("chat: no such sub-agent session")

// SubagentChild is a child session's record: the agent it runs, the parent's tool card that delegated to it, the task
// KAS gave its job, and the job's state.
type SubagentChild struct {
	Session     string                     `json:"session"`
	Agent       string                     `json:"agent,omitempty"`
	Card        string                     `json:"card,omitempty"`
	Description string                     `json:"description,omitempty"`
	State       marotte.BackgroundJobState `json:"state,omitempty"`
	CreatedAt   int64                      `json:"created_at"`
}

// Ended reports a job KAS has finished; the child can still run a redirected turn after it.
func (c *SubagentChild) Ended() bool {
	return c.State != "" && c.State != marotte.BackgroundJobRunning
}

type subagentKey struct {
	chat    marotte.ChatID
	session string
}

// presentLocked is nil when chatID has a record, else the absence (ErrChatNotFound, ErrTombstoned, ErrInTeardown) or the
// fault. Caller holds the chat's lock.
func (s *Store) presentLocked(ctx context.Context, chatID marotte.ChatID) error {
	err := s.headerErr(ctx, chatID)
	if errors.Is(err, os.ErrNotExist) {
		return s.absentErr(chatID)
	}
	return err
}

func decodeChild(session string, record []byte) (SubagentChild, error) {
	var c SubagentChild
	if err := json.Unmarshal(record, &c); err != nil {
		return SubagentChild{}, fmt.Errorf("parse the record of sub-agent %s: %w", session, err)
	}
	if c.Session != session {
		return SubagentChild{}, fmt.Errorf("the record of sub-agent %s names session %q", session, c.Session)
	}
	return c, nil
}

// child answers the record of one child, ErrSubagentNotFound when there is none.
func (s *Store) child(ctx context.Context, chatID marotte.ChatID, session string) (SubagentChild, error) {
	record, found, err := s.db.Child(ctx, string(chatID), session)
	if err != nil {
		return SubagentChild{}, err
	}
	if !found {
		return SubagentChild{}, ErrSubagentNotFound
	}
	return decodeChild(session, record)
}

// RecordSubagent saves chatID's record of child, merged over the one held: an empty field keeps its held value. It
// answers the record as it is now. A chat with no record is refused (ErrChatNotFound, ErrTombstoned).
func (s *Store) RecordSubagent(ctx context.Context, chatID marotte.ChatID, child *SubagentChild) (SubagentChild, error) {
	if err := ctx.Err(); err != nil {
		return SubagentChild{}, err
	}
	if !ids.ValidChatID(child.Session) {
		return SubagentChild{}, ErrInvalidSubagentSession
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if err := s.presentLocked(ctx, chatID); err != nil {
		return SubagentChild{}, err
	}
	held, err := s.child(ctx, chatID, child.Session)
	made := errors.Is(err, ErrSubagentNotFound)
	switch {
	case made:
		held = SubagentChild{Session: child.Session, CreatedAt: time.Now().UnixMilli()}
	case err != nil:
		return SubagentChild{}, err
	}
	next := held
	next.Agent = cmp.Or(child.Agent, held.Agent)
	next.Card = cmp.Or(child.Card, held.Card)
	next.Description = cmp.Or(child.Description, held.Description)
	next.State = cmp.Or(child.State, held.State)
	if next == held && !made {
		return next, nil
	}
	data, err := json.Marshal(&next)
	if err != nil {
		return SubagentChild{}, err
	}
	if err := s.db.PutChild(ctx, string(chatID), next.Session, data); err != nil {
		return SubagentChild{}, fmt.Errorf("save the record of sub-agent %s: %w", next.Session, err)
	}
	return next, nil
}

// children answers chatID's recorded children, the oldest first.
func (s *Store) children(ctx context.Context, chatID marotte.ChatID) ([]SubagentChild, error) {
	rows, err := s.db.Children(ctx, string(chatID))
	if err != nil {
		return nil, err
	}
	out := make([]SubagentChild, len(rows))
	for i, r := range rows {
		if out[i], err = decodeChild(r.Session, r.Record); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(out, func(a, b SubagentChild) int { return cmp.Compare(a.CreatedAt, b.CreatedAt) })
	return out, nil
}

// chainWithChildren is c's session chain with its recorded children first, so the current session stays last. Children
// that cannot be read are left out with a warning: once the chat is gone the orphan sweep removes them.
func (s *Store) chainWithChildren(ctx context.Context, chatID marotte.ChatID, chain []string) []string {
	children, err := s.children(ctx, chatID)
	if err != nil {
		slog.Warn("chat delete: sub-agent sessions could not be listed; the orphan sweep removes them",
			"chat_id", logsafe.Field(string(chatID)), "error", logsafe.Field(err.Error()))
	}
	out := make([]string, 0, len(children)+len(chain))
	for i := range children {
		out = append(out, children[i].Session)
	}
	return append(out, chain...)
}

// childCards maps each card a child's record names to the child's session, for a read of the chat: kiro-cli names a
// child only on the card's move update, which reaches no entry until the result. Children that cannot be read leave
// their cards unnamed.
func (s *Store) childCards(ctx context.Context, chatID marotte.ChatID) map[string]string {
	children, err := s.children(ctx, chatID)
	if err != nil {
		slog.Warn("chat read: sub-agent sessions could not be listed; their cards are served unnamed",
			"chat_id", logsafe.Field(string(chatID)), "error", logsafe.Field(err.Error()))
		return nil
	}
	cards := make(map[string]string, len(children))
	for i := range children {
		if children[i].Card != "" {
			cards[children[i].Card] = children[i].Session
		}
	}
	return cards
}

// nameChildCards stamps each tool_call cards names with its child's session and job.
func nameChildCards(cards map[string]string, entries []marotte.Entry) {
	for i := range entries {
		if session, ok := cards[entries[i].ID]; ok && entries[i].Kind == marotte.EntryKindToolCall {
			nameChildCard(&entries[i], session)
		}
	}
}

// nameChildCard stamps the tool_call e with session and its job, unless the call names a delegate already.
func nameChildCard(e *marotte.Entry, session string) {
	var c marotte.EntryToolCall
	if json.Unmarshal(e.Payload, &c) != nil || c.AgentSubtaskID != "" {
		return
	}
	c.AgentSubtaskID = session
	c.Job = &marotte.BackgroundJob{ID: session}
	if raw, err := json.Marshal(&c); err == nil {
		e.Payload = raw
	}
}

// withSubagentLog runs op on chatID's child log under the chat's lock, then drops the log's picture when no turn is open
// in it. A chat with no record, or no record of the child, is refused before anything opens.
func (s *Store) withSubagentLog(ctx context.Context, chatID marotte.ChatID, session string, op func(l *EntryLog) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !ids.ValidChatID(session) {
		return ErrInvalidSubagentSession
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if err := s.presentLocked(ctx, chatID); err != nil {
		return err
	}
	if _, open := s.subLogs.Load(subagentKey{chatID, session}); !open {
		if _, err := s.child(ctx, chatID, session); err != nil {
			return err
		}
	}
	return s.withSubagentLogLocked(ctx, chatID, session, op)
}

// withSubagentLogLocked is withSubagentLog for a caller that holds the chat's lock and has seen both records.
func (s *Store) withSubagentLogLocked(ctx context.Context, chatID marotte.ChatID, session string, op func(l *EntryLog) error) error {
	key := subagentKey{chatID, session}
	var l *EntryLog
	if v, ok := s.subLogs.Load(key); ok {
		l, _ = v.(*EntryLog)
	} else {
		var err error
		rows := s.db.Log(store.LogKey{Kind: store.ChildLog, Owner: string(chatID), Session: session})
		if l, err = OpenEntryLog(ctx, rows, NoHeader(), withLogCap(s.logCap)); err != nil {
			return err
		}
		s.subLogs.Store(key, l)
	}
	err := op(l)
	if !l.hasOpenTurn() {
		s.subLogs.Delete(key)
	}
	return err
}

// writeSubagentLog is withSubagentLog for an op that appends: the chat's search filter is dropped, since it indexes
// the child logs with the chat's and only a full read rebuilds it.
func (s *Store) writeSubagentLog(ctx context.Context, chatID marotte.ChatID, session string, op func(l *EntryLog) error) error {
	return s.withSubagentLog(ctx, chatID, session, func(l *EntryLog) error {
		s.index.drop(chatID)
		return op(l)
	})
}

// subagentRead is one child's record and log as search and export read them, drawn being its drawn turns.
type subagentRead struct {
	// read is the child log's snapshot, which logsRead.decode turns into entries.
	read    *TurnRead
	entries []marotte.Entry
	drawn   map[string]struct{}
	child   SubagentChild
}

// logsRead is a chat's log and each sub-agent's log, snapshotted under the chat's lock and decoded after it.
type logsRead struct {
	read     *TurnRead
	children []subagentRead
}

// snapshotLogsLocked snapshots l, the chat's log, and every recorded child's log, oldest child first. The caller holds
// the chat's lock and has checked its record. A child that cannot be read fails the read, so a search never reports a
// miss for text it did not read.
func (s *Store) snapshotLogsLocked(ctx context.Context, chatID marotte.ChatID, l *EntryLog) (logsRead, error) {
	children, err := s.children(ctx, chatID)
	if err != nil {
		return logsRead{}, err
	}
	snap := logsRead{read: l.snapshotAll(), children: make([]subagentRead, len(children))}
	for i := range children {
		r := &snap.children[i]
		r.child = children[i]
		if err := s.withSubagentLogLocked(ctx, chatID, r.child.Session, func(l *EntryLog) error {
			r.read = l.snapshotAll()
			r.drawn = drawnSet(l.RailRows())
			return nil
		}); err != nil {
			return logsRead{}, fmt.Errorf("sub-agent log %s: %w", logsafe.Field(r.child.Session), err)
		}
	}
	return snap, nil
}

// decode makes the read of the chat's log and of each child's.
func (snap logsRead) decode(ctx context.Context) ([]marotte.Entry, []subagentRead, error) {
	entries, err := snap.read.Entries(ctx)
	if err != nil {
		return nil, nil, err
	}
	for i := range snap.children {
		c := &snap.children[i]
		if c.entries, err = c.read.Entries(ctx); err != nil {
			return nil, nil, fmt.Errorf("sub-agent log %s: %w", logsafe.Field(c.child.Session), err)
		}
	}
	return entries, snap.children, nil
}

// removeSubagentLogs tombstones chatID's cached child logs, so a child still folding finds its log refused. Caller holds
// the chat's lock.
func (s *Store) removeSubagentLogs(chatID marotte.ChatID) {
	s.subLogs.Range(func(k, v any) bool {
		if key, _ := k.(subagentKey); key.chat == chatID {
			if l, ok := v.(*EntryLog); ok {
				l.Remove()
			}
			s.subLogs.Delete(k)
		}
		return true
	})
}

// SubagentEntries answers every entry of chatID's child log, snapshotted under the chat's lock and decoded after it: a
// chat with no header is ErrChatNotFound or ErrTombstoned, a chat with no record of the child ErrSubagentNotFound.
func (s *Store) SubagentEntries(ctx context.Context, chatID marotte.ChatID, session string) ([]marotte.Entry, error) {
	var read *TurnRead
	err := s.withSubagentLog(ctx, chatID, session, func(l *EntryLog) error {
		read = l.snapshotAll()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return read.Entries(ctx)
}

// OpenSubagentTurn appends a turn_open to chatID's child log and answers it.
func (s *Store) OpenSubagentTurn(ctx context.Context, chatID marotte.ChatID, session string, spec *TurnSpec) (opened *marotte.Entry, err error) {
	err = s.writeSubagentLog(ctx, chatID, session, func(l *EntryLog) error {
		opened, err = l.OpenTurn(ctx, spec)
		return err
	})
	return opened, err
}

// AppendSubagentLate files a call's late result in chatID's child log (EntryLog.AppendLate).
func (s *Store) AppendSubagentLate(ctx context.Context, chatID marotte.ChatID, session string, late *LateResult) (filed []*marotte.Entry, err error) {
	err = s.writeSubagentLog(ctx, chatID, session, func(l *EntryLog) error {
		filed, err = l.AppendLate(ctx, nil, late.Turn, late)
		return err
	})
	return filed, err
}

// SubagentSink is a child log as turnlog's Sink.
type SubagentSink struct {
	store   *Store
	chatID  marotte.ChatID
	session string
}

// SubagentSink answers chatID's child log as a SubagentSink.
func (s *Store) SubagentSink(chatID marotte.ChatID, session string) SubagentSink {
	return SubagentSink{store: s, chatID: chatID, session: session}
}

// Append persists one sealed entry into the child log.
func (k SubagentSink) Append(ctx context.Context, e *marotte.Entry) error {
	return k.store.writeSubagentLog(ctx, k.chatID, k.session, func(l *EntryLog) error { return l.Append(ctx, e) })
}

// NoteRan files execution evidence for a call of the child's turn (EntryLog.NoteRan).
func (k SubagentSink) NoteRan(ctx context.Context, turn, callID, terminalID string) (e *marotte.Entry, err error) {
	err = k.store.writeSubagentLog(ctx, k.chatID, k.session, func(l *EntryLog) error {
		e, err = l.NoteRan(ctx, turn, callID, terminalID)
		return err
	})
	return e, err
}

// Ran reports execution evidence for a call of the child's turn (EntryLog.Ran).
func (k SubagentSink) Ran(turn, callID string) (ran bool) {
	_ = k.store.withSubagentLog(context.Background(), k.chatID, k.session, func(l *EntryLog) error {
		ran = l.Ran(turn, callID)
		return nil
	})
	return ran
}

// Owner is the child's turn a frame for callID belongs to (EntryLog.Owner).
func (k SubagentSink) Owner(callID string) (turn string, final, ok bool) {
	_ = k.store.withSubagentLog(context.Background(), k.chatID, k.session, func(l *EntryLog) error {
		turn, final, ok = l.Owner(callID)
		return nil
	})
	return turn, final, ok
}
