package agent

// The sub-agent sessions' logs: each child's turns live in its log under the parent chat (chat.Store), and this is
// the open turn of each and the prompt its next turn opens on. Every move announces subagent_log under the parent
// chat, which the child's page refetches on.

import (
	"context"
	"log/slog"
	"sync"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
)

var _ translate.SubagentAppender = (*subagentLogs)(nil)

// subagentStore is the chat store's child records and logs.
type subagentStore interface {
	RecordSubagent(ctx context.Context, chatID marotte.ChatID, child chat.SubagentChild) (chat.SubagentChild, error)
	OpenSubagentTurn(ctx context.Context, chatID marotte.ChatID, session string, spec *chat.TurnSpec) (*marotte.Entry, error)
	AppendSubagentLate(ctx context.Context, chatID marotte.ChatID, session string, late *chat.LateResult) ([]*marotte.Entry, error)
	SubagentSink(chatID marotte.ChatID, session string) chat.SubagentSink
}

type subagentKey struct {
	chat    marotte.ChatID
	session string
}

// subagentLogs' mutex serializes a child's turn opens and closes with the log writes they make.
type subagentLogs struct {
	store  subagentStore
	bus    translate.Broadcaster
	open   map[subagentKey]*turnlog.Turn
	staged map[subagentKey]*marotte.EntryPrompt
	mu     sync.Mutex
}

func newSubagentLogs(store subagentStore, bus translate.Broadcaster) *subagentLogs {
	return &subagentLogs{
		store: store, bus: bus,
		open: make(map[subagentKey]*turnlog.Turn), staged: make(map[subagentKey]*marotte.EntryPrompt),
	}
}

func (l *subagentLogs) moved(ctx context.Context, chatID marotte.ChatID, session string) {
	l.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventSubagentLog, chatID, marotte.SubagentLogPayload{Session: session}))
}

func (l *subagentLogs) SubagentRecord(ctx context.Context, chatID marotte.ChatID, session, description string, state marotte.BackgroundJobState) error {
	_, err := l.store.RecordSubagent(ctx, chatID, chat.SubagentChild{Session: session, Description: description, State: state})
	return err
}

func (l *subagentLogs) SubagentFoldTarget(ctx context.Context, chatID marotte.ChatID, session string) (*turnlog.Turn, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := subagentKey{chatID, session}
	if t := l.open[k]; t != nil {
		return t, true
	}
	p := l.staged[k]
	delete(l.staged, k)
	return l.openLocked(ctx, k, p, marotte.TurnOpenNameWireTurnStart)
}

func (l *subagentLogs) openLocked(ctx context.Context, k subagentKey, p *marotte.EntryPrompt, source marotte.TurnOpenSourceName) (*turnlog.Turn, bool) {
	e, err := l.store.OpenSubagentTurn(ctx, k.chat, k.session, &chat.TurnSpec{Prompt: p, Source: source, SessionID: k.session})
	if err != nil {
		slog.Warn("sub-agent log: a turn could not be opened; the frame is dropped",
			"chat_id", k.chat, "session_id", logsafe.Field(k.session), "error", err)
		return nil, false
	}
	t := turnlog.Open(e.ID, l.store.SubagentSink(k.chat, k.session))
	l.open[k] = t
	l.moved(ctx, k.chat, k.session)
	return t, true
}

func (l *subagentLogs) SubagentOpenTurn(chatID marotte.ChatID, session string) (*turnlog.Turn, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.open[subagentKey{chatID, session}]
	return t, t != nil
}

func (l *subagentLogs) SubagentPrompt(ctx context.Context, chatID marotte.ChatID, session string, p *marotte.EntryPrompt) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := subagentKey{chatID, session}
	if l.open[k] != nil {
		l.staged[k] = p
		return
	}
	l.openLocked(ctx, k, p, marotte.TurnOpenNamePrompt)
}

func (l *subagentLogs) SubagentTurnEnd(ctx context.Context, chatID marotte.ChatID, session string, c marotte.TurnConclusion) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := subagentKey{chatID, session}
	t := l.open[k]
	if t == nil {
		return
	}
	delete(l.open, k)
	if _, err := t.Close(ctx, c); err != nil {
		slog.Warn("sub-agent log: closing a turn", "chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
	}
	l.moved(ctx, chatID, session)
}

func (l *subagentLogs) SubagentAppendLate(ctx context.Context, chatID marotte.ChatID, session string, late *chat.LateResult) error {
	filed, err := l.store.AppendSubagentLate(ctx, chatID, session, late)
	if len(filed) > 0 {
		l.moved(ctx, chatID, session)
	}
	return err
}

// forgetChat drops a deleted chat's open child turns and held prompts; their logs went with the chat.
func (l *subagentLogs) forgetChat(chatID marotte.ChatID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range l.open {
		if k.chat == chatID {
			delete(l.open, k)
		}
	}
	for k := range l.staged {
		if k.chat == chatID {
			delete(l.staged, k)
		}
	}
}
