package chat

// A sub-agent kiro-cli runs as its own session is a member of its parent chat for the chat's whole life: its record
// (child.json) and its log (entries.jsonl) live under <chat>/subagents/<session>/, so the chat's one RemoveAll deletes
// them, and every read and write takes the parent's record lock.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

const (
	subagentDirName = "subagents"
	childRecordName = "child.json"
	maxChildBytes   = 64 << 10
)

// ErrInvalidSubagentSession refuses a child session id that is not a bare directory name.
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

func (s *Store) subagentDir(chatID marotte.ChatID, session string) (string, error) {
	dir, err := s.pathFor(chatID)
	if err != nil {
		return "", err
	}
	// The ".." test is pathFor's CodeQL guard form.
	if !ids.ValidChatID(session) || strings.Contains(session, "..") {
		return "", ErrInvalidSubagentSession
	}
	return filepath.Join(dir, subagentDirName, session), nil
}

// presentLocked is nil when chatID's header exists, else the absence (ErrChatNotFound, ErrTombstoned,
// ErrInTeardown) or the fault. Caller holds the chat's lock.
func (s *Store) presentLocked(chatID marotte.ChatID) error {
	err := s.headerErr(chatID)
	if errors.Is(err, os.ErrNotExist) {
		return s.absentErr(chatID)
	}
	return err
}

// errLinkedSubagentDir refuses a subagents or child directory that is a link: a chat's children are its own plain
// directories, so no link gives it another chat's records, logs or sessions.
var errLinkedSubagentDir = errors.New("chat: a sub-agent directory is a link")

// plainDir is nil for a directory that is no link, os.ErrNotExist for none, else errLinkedSubagentDir.
func plainDir(path string) error {
	//nolint:gosec,nolintlint // G703: the path is <root>/<chat>/subagents[/<session>] over ids subagentDir and pathFor admitted
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s", errLinkedSubagentDir, path)
	}
	return nil
}

func readChildRecord(dir string) (SubagentChild, error) {
	for _, d := range []string{filepath.Dir(dir), dir} {
		if err := plainDir(d); errors.Is(err, os.ErrNotExist) {
			return SubagentChild{}, ErrSubagentNotFound
		} else if err != nil {
			return SubagentChild{}, err
		}
	}
	f, info, err := openChatFile(filepath.Join(dir, childRecordName))
	if errors.Is(err, os.ErrNotExist) {
		return SubagentChild{}, ErrSubagentNotFound
	}
	if err != nil {
		return SubagentChild{}, err
	}
	defer func() { _ = f.Close() }()
	if info.Size() > maxChildBytes {
		return SubagentChild{}, errFileTooLarge("sub-agent record "+dir, info.Size(), maxChildBytes)
	}
	data, err := filesafe.ReadBoundedFile(context.Background(), f, maxChildBytes)
	if err != nil {
		return SubagentChild{}, fmt.Errorf("sub-agent record %s: %w", dir, err)
	}
	var c SubagentChild
	if err := json.Unmarshal(data, &c); err != nil {
		return SubagentChild{}, fmt.Errorf("parse sub-agent record %s: %w", dir, err)
	}
	if c.Session != filepath.Base(dir) {
		return SubagentChild{}, fmt.Errorf("sub-agent record %s names session %q", dir, c.Session)
	}
	return c, nil
}

// RecordSubagent writes chatID's record of child, merged over the one held: an empty field keeps its held value. It
// answers the record now on disk. A chat with no header is refused (ErrChatNotFound, ErrTombstoned), so a child of a
// deleted chat never recreates its directory.
func (s *Store) RecordSubagent(ctx context.Context, chatID marotte.ChatID, child *SubagentChild) (SubagentChild, error) {
	if err := ctx.Err(); err != nil {
		return SubagentChild{}, err
	}
	dir, err := s.subagentDir(chatID, child.Session)
	if err != nil {
		return SubagentChild{}, err
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if perr := s.presentLocked(chatID); perr != nil {
		return SubagentChild{}, perr
	}
	held, err := readChildRecord(dir)
	switch {
	case errors.Is(err, ErrSubagentNotFound):
		held = SubagentChild{Session: child.Session, CreatedAt: time.Now().UnixMilli()}
	case err != nil:
		return SubagentChild{}, err
	}
	next := held
	next.Agent = cmp.Or(child.Agent, held.Agent)
	next.Card = cmp.Or(child.Card, held.Card)
	next.Description = cmp.Or(child.Description, held.Description)
	next.State = cmp.Or(child.State, held.State)
	if next != held || errors.Is(err, ErrSubagentNotFound) {
		data, merr := json.Marshal(&next)
		if merr != nil {
			return SubagentChild{}, merr
		}
		if _, werr := filesafe.WriteFile(ctx, filepath.Join(dir, childRecordName), data,
			filesafe.WithMode(fileMode), filesafe.WithMkdirMode(dirMode), filesafe.WithMaxBytes(maxChildBytes)); werr != nil {
			return SubagentChild{}, fmt.Errorf("write sub-agent record %s: %w", dir, werr)
		}
	}
	return next, nil
}

// childSessions lists the session ids of the plain directories under chatID's subagents directory that hold a record,
// none when it has none; a linked subagents directory is an error. It takes no lock: a directory that vanishes
// mid-read is absence.
func (s *Store) childSessions(chatID marotte.ChatID) ([]string, error) {
	dir, err := s.pathFor(chatID)
	if err != nil {
		return nil, err
	}
	sub := filepath.Join(dir, subagentDirName)
	if perr := plainDir(sub); errors.Is(perr, os.ErrNotExist) {
		return nil, nil
	} else if perr != nil {
		return nil, perr
	}
	entries, err := os.ReadDir(sub)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || !ids.ValidChatID(e.Name()) {
			continue
		}
		//nolint:gosec,nolintlint // G703: e.Name() passed ids.ValidChatID above, under the chat's own subagents directory
		if info, lerr := os.Lstat(filepath.Join(sub, e.Name(), childRecordName)); lerr == nil && info.Mode().IsRegular() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// chainWithChildren is c's session chain with its recorded children first, so the current session stays last. An
// unreadable children directory leaves them out with a warning: once the chat is gone the orphan sweep removes them.
func (s *Store) chainWithChildren(chatID marotte.ChatID, chain []string) []string {
	children, err := s.childSessions(chatID)
	if err != nil {
		slog.Warn("chat delete: sub-agent sessions could not be listed; the orphan sweep removes them",
			"chat_id", logsafe.Field(string(chatID)), "error", logsafe.Field(err.Error()))
	}
	return slices.Concat(children, chain)
}

// childCardsLocked maps each card a child's record names to the child's session, for a read of the chat: kiro-cli
// names a child only on the card's move update, which reaches no entry until the result. An unreadable children
// directory or record leaves its cards out. Caller holds the chat's lock.
func (s *Store) childCardsLocked(chatID marotte.ChatID) map[string]string {
	sessions, err := s.childSessions(chatID)
	if err != nil {
		slog.Warn("chat read: sub-agent sessions could not be listed; their cards are served unnamed",
			"chat_id", logsafe.Field(string(chatID)), "error", logsafe.Field(err.Error()))
		return nil
	}
	cards := make(map[string]string, len(sessions))
	for _, session := range sessions {
		dir, derr := s.subagentDir(chatID, session)
		if derr != nil {
			continue
		}
		if rec, rerr := readChildRecord(dir); rerr == nil && rec.Card != "" {
			cards[rec.Card] = rec.Session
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

// withSubagentLog runs op on chatID's child log under the chat's lock, then closes and drops the log when no turn is
// open in it. A chat with no header, or no record of the child, is refused before anything opens.
func (s *Store) withSubagentLog(ctx context.Context, chatID marotte.ChatID, session string, op func(l *EntryLog) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := s.subagentDir(chatID, session)
	if err != nil {
		return err
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if perr := s.presentLocked(chatID); perr != nil {
		return perr
	}
	return s.withSubagentLogLocked(ctx, chatID, session, dir, op)
}

// withSubagentLogLocked is withSubagentLog for a caller that holds the chat's lock and has checked its header; dir is
// the child's directory.
func (s *Store) withSubagentLogLocked(ctx context.Context, chatID marotte.ChatID, session, dir string, op func(l *EntryLog) error) error {
	key := subagentKey{chatID, session}
	var l *EntryLog
	if v, ok := s.subLogs.Load(key); ok {
		l, _ = v.(*EntryLog)
	} else {
		if _, rerr := readChildRecord(dir); rerr != nil {
			return rerr
		}
		var oerr error
		if l, oerr = OpenEntryLog(ctx, dir, NoHeader(), withEntryFileCap(int64(s.fileCap))); oerr != nil {
			return oerr
		}
		s.subLogs.Store(key, l)
	}
	err := op(l)
	s.evictIdleLocked(key, l)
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
// the chat's lock and has checked its header. A child directory with no record yet is skipped; any other unreadable
// child fails the read, so a search never reports a miss for text it did not read.
func (s *Store) snapshotLogsLocked(ctx context.Context, chatID marotte.ChatID, l *EntryLog) (logsRead, error) {
	sessions, err := s.childSessions(chatID)
	if err != nil {
		return logsRead{}, err
	}
	read, err := l.snapshotAll()
	if err != nil {
		return logsRead{}, err
	}
	snap := logsRead{read: read, children: make([]subagentRead, 0, len(sessions))}
	for _, session := range sessions {
		r, ok, cerr := s.snapshotChildLocked(ctx, chatID, session)
		if cerr != nil {
			snap.close()
			return logsRead{}, cerr
		}
		if ok {
			snap.children = append(snap.children, r)
		}
	}
	slices.SortFunc(snap.children, func(a, b subagentRead) int { return cmp.Compare(a.child.CreatedAt, b.child.CreatedAt) })
	return snap, nil
}

// snapshotChildLocked is one child's record, drawn turns and log snapshot; false for a child with no record yet.
func (s *Store) snapshotChildLocked(ctx context.Context, chatID marotte.ChatID, session string) (subagentRead, bool, error) {
	dir, err := s.subagentDir(chatID, session)
	if err != nil {
		return subagentRead{}, false, err
	}
	rec, err := readChildRecord(dir)
	if errors.Is(err, ErrSubagentNotFound) {
		return subagentRead{}, false, nil
	}
	if err != nil {
		return subagentRead{}, false, err
	}
	r := subagentRead{child: rec}
	if lerr := s.withSubagentLogLocked(ctx, chatID, session, dir, func(l *EntryLog) error {
		var aerr error
		r.read, aerr = l.snapshotAll()
		r.drawn = drawnSet(l.RailRows())
		return aerr
	}); lerr != nil {
		return subagentRead{}, false, fmt.Errorf("sub-agent log %s: %w", logsafe.Field(session), lerr)
	}
	return r, true, nil
}

// decode decodes the chat's log and each child's, closing every snapshot.
func (snap logsRead) decode() ([]marotte.Entry, []subagentRead, error) {
	defer snap.close()
	entries, err := snap.read.Entries()
	if err != nil {
		return nil, nil, err
	}
	for i := range snap.children {
		c := &snap.children[i]
		if c.entries, err = c.read.Entries(); err != nil {
			return nil, nil, fmt.Errorf("sub-agent log %s: %w", logsafe.Field(c.child.Session), err)
		}
	}
	return entries, snap.children, nil
}

// close releases every snapshot; Entries already closed a decoded one, whose second close does nothing.
func (snap logsRead) close() {
	snap.read.close()
	for i := range snap.children {
		snap.children[i].read.close()
	}
}

// evictIdleLocked closes and drops a child log with no open turn; the next use reopens it. Caller holds the chat's
// lock.
func (s *Store) evictIdleLocked(key subagentKey, l *EntryLog) {
	if l.hasOpenTurn() {
		return
	}
	s.subLogs.Delete(key)
	if err := l.Close(); err != nil {
		slog.Warn("sub-agent log: closing an idle log", "chat_id", logsafe.Field(string(key.chat)),
			"session_id", logsafe.Field(key.session), "error", logsafe.Field(err.Error()))
	}
}

// removeSubagentLogs tombstones chatID's cached child logs, so a child still folding cannot recreate the directory
// remove unlinks. Caller holds the chat's lock.
func (s *Store) removeSubagentLogs(chatID marotte.ChatID) {
	s.subLogs.Range(func(k, v any) bool {
		if key, _ := k.(subagentKey); key.chat == chatID {
			if l, ok := v.(*EntryLog); ok {
				_ = l.Remove()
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
		var rerr error
		read, rerr = l.snapshotAll()
		return rerr
	})
	if err != nil {
		return nil, err
	}
	return read.Entries()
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
