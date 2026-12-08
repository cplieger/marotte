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

// SubagentChild is a child session's record: the agent it runs, the task KAS gave its job, and the job's state.
type SubagentChild struct {
	Session     string                     `json:"session"`
	Agent       string                     `json:"agent,omitempty"`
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

// childLog is a cached child log with its record's job state. Both are read and written under the parent's lock.
type childLog struct {
	log   *EntryLog
	ended bool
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

func readChildRecord(dir string) (SubagentChild, error) {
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
func (s *Store) RecordSubagent(ctx context.Context, chatID marotte.ChatID, child SubagentChild) (SubagentChild, error) {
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
	key := subagentKey{chatID, child.Session}
	if v, ok := s.subLogs.Load(key); ok {
		cl, _ := v.(*childLog)
		cl.ended = next.Ended()
		s.evictIdleLocked(key, cl)
	}
	return next, nil
}

// Subagents answers chatID's child records, oldest first.
func (s *Store) Subagents(ctx context.Context, chatID marotte.ChatID) ([]SubagentChild, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if err := s.presentLocked(chatID); err != nil {
		return nil, err
	}
	sessions, err := s.childSessions(chatID)
	if err != nil {
		return nil, err
	}
	out := make([]SubagentChild, 0, len(sessions))
	for _, session := range sessions {
		dir, derr := s.subagentDir(chatID, session)
		if derr != nil {
			return nil, derr
		}
		c, rerr := readChildRecord(dir)
		if errors.Is(rerr, ErrSubagentNotFound) {
			continue
		}
		if rerr != nil {
			return nil, rerr
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b SubagentChild) int { return cmp.Compare(a.CreatedAt, b.CreatedAt) })
	return out, nil
}

// childSessions lists the session ids under chatID's subagents directory, none when it has none. It takes no lock:
// a directory that vanishes mid-read is absence.
func (s *Store) childSessions(chatID marotte.ChatID) ([]string, error) {
	dir, err := s.pathFor(chatID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, subagentDirName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && ids.ValidChatID(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// SubagentOwner is a recorded child session and the session of the chat it belongs to.
type SubagentOwner struct {
	Chat   marotte.ChatID
	Parent marotte.SessionID
	Child  marotte.SessionID
}

// SubagentOwners lists every recorded child of every chat that has a session. A chat whose children cannot be read
// is left out and named in the joined error; the rest are still returned.
func (s *Store) SubagentOwners(ctx context.Context) ([]SubagentOwner, error) {
	headers, complete := s.listWithCompleteness(ctx)
	var errs []error
	if !complete {
		errs = append(errs, errChatsUnread)
	}
	var out []SubagentOwner
	for i := range headers {
		h := &headers[i]
		if h.ACPSessionID == "" {
			continue
		}
		children, err := s.childSessions(marotte.ChatID(h.ID))
		if err != nil {
			errs = append(errs, fmt.Errorf("chat %s: %w", h.ID, err))
			continue
		}
		for _, c := range children {
			out = append(out, SubagentOwner{Chat: marotte.ChatID(h.ID), Parent: marotte.SessionID(h.ACPSessionID), Child: marotte.SessionID(c)})
		}
	}
	return out, errors.Join(errs...)
}

// chainWithChildren is c's session chain with its recorded children first, so the current session stays last. An
// unreadable children directory leaves them out with a warning: once the chat is gone the orphan sweep removes them.
func (s *Store) chainWithChildren(chatID marotte.ChatID, chain []string) []string {
	children, err := s.childSessions(chatID)
	if err != nil {
		slog.Warn("chat delete: sub-agent sessions could not be listed; the orphan sweep removes them",
			"chat_id", chatID, "error", err)
	}
	return slices.Concat(children, chain)
}

// withSubagentLog runs op on chatID's child log under the chat's lock, then closes and drops the log when the child's
// job ended and no turn is open. A chat with no header, or no record of the child, is refused before anything opens.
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
	var cl *childLog
	if v, ok := s.subLogs.Load(key); ok {
		cl, _ = v.(*childLog)
	} else {
		rec, rerr := readChildRecord(dir)
		if rerr != nil {
			return rerr
		}
		l, oerr := OpenEntryLog(ctx, dir, NoHeader(), withEntryFileCap(int64(s.fileCap)))
		if oerr != nil {
			return oerr
		}
		cl = &childLog{log: l, ended: rec.Ended()}
		s.subLogs.Store(key, cl)
	}
	err := op(cl.log)
	s.evictIdleLocked(key, cl)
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
	entries []marotte.Entry
	drawn   map[string]struct{}
	child   SubagentChild
}

// subagentReadsLocked reads every recorded child of chatID, oldest first. The caller holds the chat's lock and has
// checked its header. A child directory with no record yet is skipped, as Subagents skips it; any other unreadable
// child fails the read, so a search never reports a miss for text it did not read.
func (s *Store) subagentReadsLocked(ctx context.Context, chatID marotte.ChatID) ([]subagentRead, error) {
	sessions, err := s.childSessions(chatID)
	if err != nil {
		return nil, err
	}
	out := make([]subagentRead, 0, len(sessions))
	for _, session := range sessions {
		dir, derr := s.subagentDir(chatID, session)
		if derr != nil {
			return nil, derr
		}
		rec, rerr := readChildRecord(dir)
		if errors.Is(rerr, ErrSubagentNotFound) {
			continue
		}
		if rerr != nil {
			return nil, rerr
		}
		r := subagentRead{child: rec}
		if lerr := s.withSubagentLogLocked(ctx, chatID, session, dir, func(l *EntryLog) error {
			var aerr error
			if r.entries, aerr = l.All(); aerr != nil {
				return aerr
			}
			r.drawn = drawnSet(l.RailRows())
			return nil
		}); lerr != nil {
			return nil, fmt.Errorf("sub-agent log %s: %w", logsafe.Field(session), lerr)
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b subagentRead) int { return cmp.Compare(a.child.CreatedAt, b.child.CreatedAt) })
	return out, nil
}

// evictIdleLocked closes and drops an ended child's log with no open turn; the next use reopens it. Caller holds the
// chat's lock.
func (s *Store) evictIdleLocked(key subagentKey, cl *childLog) {
	if !cl.ended || cl.log.hasOpenTurn() {
		return
	}
	s.subLogs.Delete(key)
	if err := cl.log.Close(); err != nil {
		slog.Warn("sub-agent log: closing an idle log", "chat_id", key.chat, "session_id", logsafe.Field(key.session), "error", err)
	}
}

// removeSubagentLogs tombstones chatID's cached child logs, so a child still folding cannot recreate the directory
// remove unlinks. Caller holds the chat's lock.
func (s *Store) removeSubagentLogs(chatID marotte.ChatID) {
	s.subLogs.Range(func(k, v any) bool {
		if key, _ := k.(subagentKey); key.chat == chatID {
			if cl, ok := v.(*childLog); ok {
				_ = cl.log.Remove()
			}
			s.subLogs.Delete(k)
		}
		return true
	})
}

// SubagentEntries answers every entry of chatID's child log under the chat's lock: a chat with no header is
// ErrChatNotFound or ErrTombstoned, a chat with no record of the child ErrSubagentNotFound.
func (s *Store) SubagentEntries(ctx context.Context, chatID marotte.ChatID, session string) ([]marotte.Entry, error) {
	var out []marotte.Entry
	err := s.withSubagentLog(ctx, chatID, session, func(l *EntryLog) error {
		var rerr error
		out, rerr = l.All()
		return rerr
	})
	if err != nil {
		return nil, err
	}
	return out, nil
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
