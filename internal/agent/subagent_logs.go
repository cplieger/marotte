package agent

// The sub-agent sessions' logs: each child's turns live in its log under the parent chat (chat.Store), and this is
// the open turn of each, the prompt its next turn opens on, the redirect kiro-cli has not taken yet, and whether its
// job runs. Every move announces subagent_log under the parent chat, which the child's page refetches on.

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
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

// subagentRedirect is a redirect written to a child and not yet taken: kiro-cli takes it with the child's
// user_message_id_assigned (it echoes no redirect), and only then do its words become the next turn's prompt.
type subagentRedirect struct {
	accepted chan struct{}
	text     string
}

// subagentLogs' mutex serializes a child's turn opens and closes with the log writes they make.
type subagentLogs struct {
	store     subagentStore
	bus       translate.Broadcaster
	open      map[subagentKey]*turnlog.Turn
	staged    map[subagentKey]*marotte.EntryPrompt
	redirects map[subagentKey]*subagentRedirect
	// running is each child whose job this engine generation reported running.
	running map[subagentKey]bool
	mu      sync.Mutex
}

func newSubagentLogs(store subagentStore, bus translate.Broadcaster) *subagentLogs {
	return &subagentLogs{
		store: store, bus: bus,
		open: make(map[subagentKey]*turnlog.Turn), staged: make(map[subagentKey]*marotte.EntryPrompt),
		redirects: make(map[subagentKey]*subagentRedirect), running: make(map[subagentKey]bool),
	}
}

func (l *subagentLogs) moved(ctx context.Context, chatID marotte.ChatID, session string) {
	l.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventSubagentLog, chatID, marotte.SubagentLogPayload{Session: session}))
}

func (l *subagentLogs) SubagentRecord(ctx context.Context, chatID marotte.ChatID, session, description string, state marotte.BackgroundJobState) error {
	if _, err := l.store.RecordSubagent(ctx, chatID, chat.SubagentChild{Session: session, Description: description, State: state}); err != nil {
		return err
	}
	if state != "" {
		l.mu.Lock()
		defer l.mu.Unlock()
		k := subagentKey{chatID, session}
		if state == marotte.BackgroundJobRunning {
			l.running[k] = true
		} else {
			delete(l.running, k)
		}
	}
	return nil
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
	l.promptLocked(ctx, subagentKey{chatID, session}, p)
}

func (l *subagentLogs) promptLocked(ctx context.Context, k subagentKey, p *marotte.EntryPrompt) {
	if l.open[k] != nil {
		l.staged[k] = p
		return
	}
	l.openLocked(ctx, k, p, marotte.TurnOpenNamePrompt)
}

// SubagentAccepted takes the child's redirect as kiro-cli accepted it, under the user message id it assigned: its
// words are the prompt of the child's next turn. accepted closes only once they are filed, because it releases the
// POST's 202 and a read after that must find them.
func (l *subagentLogs) SubagentAccepted(ctx context.Context, chatID marotte.ChatID, session, messageID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := subagentKey{chatID, session}
	r := l.redirects[k]
	if r == nil {
		return
	}
	delete(l.redirects, k)
	l.promptLocked(ctx, k, &marotte.EntryPrompt{ID: cmp.Or(messageID, ids.New(16, ids.StdLower)), Text: r.text})
	close(r.accepted)
}

// beginRedirect records a redirect about to be written to the child; false while another is still being taken.
func (l *subagentLogs) beginRedirect(chatID marotte.ChatID, session, text string) (*subagentRedirect, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := subagentKey{chatID, session}
	if l.redirects[k] != nil {
		return nil, false
	}
	r := &subagentRedirect{text: text, accepted: make(chan struct{})}
	l.redirects[k] = r
	return r, true
}

// takeRedirect withdraws r once its prompt call returned, reporting whether kiro-cli had not taken it yet. It runs
// before the call's outcome is handed on, so a refused redirect's words can no longer open a turn.
func (l *subagentLogs) takeRedirect(chatID marotte.ChatID, session string, r *subagentRedirect) (pending bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := subagentKey{chatID, session}
	if l.redirects[k] != r {
		return false
	}
	delete(l.redirects, k)
	return true
}

// endRedirect files a redirect's failed call err. Words kiro-cli never took (pending) leave nothing in the log when
// the request answered the failure (shown false). A failure after kiro-cli took them closes the child's open turn,
// theirs, failed; one after the reader was told they were sent closes a turn opened on them failed.
func (l *subagentLogs) endRedirect(ctx context.Context, chatID marotte.ChatID, session string, r *subagentRedirect, err error, pending, shown bool) {
	if err == nil || pending && !shown {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	k := subagentKey{chatID, session}
	if pending {
		if l.open[k] != nil {
			slog.Warn("sub-agent redirect: kiro-cli failed words it never took while the child's turn runs",
				"chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
			return
		}
		if _, ok := l.openLocked(ctx, k, &marotte.EntryPrompt{ID: ids.New(16, ids.StdLower), Text: r.text}, marotte.TurnOpenNamePrompt); !ok {
			return
		}
	}
	l.closeLocked(ctx, k, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeFailed, Reason: redirectFailure(err), Known: true})
}

// redirectFailure is a failed redirect's account, in kiro-cli's words when it refused.
func redirectFailure(err error) string {
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok {
		return rpcerr.Text(rpc)
	}
	return "kiro-cli did not take the message: " + err.Error()
}

// working reports a child that can still act: its job runs, or it has a turn open (a redirect's turn runs past its
// job's end).
func (l *subagentLogs) working(chatID marotte.ChatID, session string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := subagentKey{chatID, session}
	return l.running[k] || l.open[k] != nil
}

// workingChildren is every child of chatID that can still act, sorted.
func (l *subagentLogs) workingChildren(chatID marotte.ChatID) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for k := range l.running {
		if k.chat == chatID {
			out = append(out, k.session)
		}
	}
	for k := range l.open {
		if k.chat == chatID && !l.running[k] {
			out = append(out, k.session)
		}
	}
	slices.Sort(out)
	return out
}

// openEntries is the in-memory tails of the child's open turn.
func (l *subagentLogs) openEntries(chatID marotte.ChatID, session string) []marotte.OpenEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.open[subagentKey{chatID, session}]; t != nil {
		return t.OpenEntries()
	}
	return nil
}

// newGeneration ends what the previous engine left: its children's jobs and turns died with it, so each open turn
// closes interrupted and no child is running until the new engine reports its job.
func (l *subagentLogs) newGeneration(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.running)
	clear(l.staged)
	for k := range l.open {
		l.closeLocked(ctx, k, marotte.ConcludeStopReason(marotte.StopReasonInterrupted))
	}
}

func (l *subagentLogs) SubagentTurnEnd(ctx context.Context, chatID marotte.ChatID, session string, c marotte.TurnConclusion) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closeLocked(ctx, subagentKey{chatID, session}, c)
}

func (l *subagentLogs) closeLocked(ctx context.Context, k subagentKey, c marotte.TurnConclusion) {
	t := l.open[k]
	if t == nil {
		return
	}
	delete(l.open, k)
	if _, err := t.Close(ctx, c); err != nil {
		slog.Warn("sub-agent log: closing a turn", "chat_id", k.chat, "session_id", logsafe.Field(k.session), "error", err)
	}
	l.moved(ctx, k.chat, k.session)
}

func (l *subagentLogs) SubagentAppendLate(ctx context.Context, chatID marotte.ChatID, session string, late *chat.LateResult) error {
	filed, err := l.store.AppendSubagentLate(ctx, chatID, session, late)
	if len(filed) > 0 {
		l.moved(ctx, chatID, session)
	}
	return err
}

// forgetChat drops a deleted chat's open child turns, held prompts, redirects and job states; their logs went with
// the chat.
func (l *subagentLogs) forgetChat(chatID marotte.ChatID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ofChat := func(k subagentKey) bool { return k.chat == chatID }
	maps.DeleteFunc(l.open, func(k subagentKey, _ *turnlog.Turn) bool { return ofChat(k) })
	maps.DeleteFunc(l.staged, func(k subagentKey, _ *marotte.EntryPrompt) bool { return ofChat(k) })
	maps.DeleteFunc(l.redirects, func(k subagentKey, _ *subagentRedirect) bool { return ofChat(k) })
	maps.DeleteFunc(l.running, func(k subagentKey, _ bool) bool { return ofChat(k) })
}
