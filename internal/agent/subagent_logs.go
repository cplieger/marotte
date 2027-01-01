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

	"github.com/cplieger/go/core/keylock"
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
	SubagentOwner(ctx context.Context, session string) (chatID marotte.ChatID, found bool, err error)
	RecordSubagent(ctx context.Context, chatID marotte.ChatID, child *chat.SubagentChild) (chat.SubagentChild, error)
	OpenSubagentTurn(ctx context.Context, chatID marotte.ChatID, session string, spec *chat.TurnSpec) (*marotte.Entry, error)
	AppendSubagentLate(ctx context.Context, chatID marotte.ChatID, session string, late *chat.LateResult) ([]*marotte.Entry, error)
	SubagentSink(chatID marotte.ChatID, session string) chat.SubagentSink
}

type subagentKey struct {
	chat    marotte.ChatID
	session string
}

func compareSubagentKeys(a, b subagentKey) int {
	return cmp.Or(cmp.Compare(a.chat, b.chat), cmp.Compare(a.session, b.session))
}

// subagentRedirect is a redirect written to a child and not yet taken: kiro-cli takes it with the child's
// user_message_id_assigned (it echoes no redirect), and only then do its words become the next turn's prompt.
type subagentRedirect struct {
	accepted chan struct{}
	text     string
}

// subagentLogs' children lock orders one child's turn opens and closes with the log writes they make; mu guards only
// the maps, so no child's store write holds up another child or a read.
type subagentLogs struct {
	store     subagentStore
	bus       translate.Broadcaster
	children  *keylock.Set[subagentKey]
	open      map[subagentKey]*turnlog.Turn
	staged    map[subagentKey]*marotte.EntryPrompt
	redirects map[subagentKey]*subagentRedirect
	// running is each child whose job this engine generation reported running.
	running map[subagentKey]bool
	mu      sync.Mutex
}

func newSubagentLogs(store subagentStore, bus translate.Broadcaster) *subagentLogs {
	return &subagentLogs{
		store: store, bus: bus, children: keylock.New(compareSubagentKeys),
		open: make(map[subagentKey]*turnlog.Turn), staged: make(map[subagentKey]*marotte.EntryPrompt),
		redirects: make(map[subagentKey]*subagentRedirect), running: make(map[subagentKey]bool),
	}
}

// withChild runs fn holding k's child lock; nothing runs once ctx ended.
func (l *subagentLogs) withChild(ctx context.Context, k subagentKey, fn func()) {
	unlock, err := l.children.Lock(ctx, k)
	if err != nil {
		return
	}
	defer unlock()
	fn()
}

func (l *subagentLogs) moved(ctx context.Context, chatID marotte.ChatID, session string) {
	l.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventSubagentLog, chatID, marotte.SubagentLogPayload{Session: session}))
}

func (l *subagentLogs) SubagentRecord(ctx context.Context, chatID marotte.ChatID, child *chat.SubagentChild) error {
	if _, err := l.store.RecordSubagent(ctx, chatID, child); err != nil {
		return err
	}
	if child.State == "" {
		return nil
	}
	k := subagentKey{chatID, child.Session}
	running := child.State == marotte.BackgroundJobRunning
	l.mu.Lock()
	changed := l.running[k] != running
	if running {
		l.running[k] = true
	} else {
		delete(l.running, k)
	}
	l.mu.Unlock()
	// Whether the child works is part of its log's read.
	if changed {
		l.moved(ctx, chatID, child.Session)
	}
	return nil
}

func (l *subagentLogs) SubagentFoldTarget(ctx context.Context, chatID marotte.ChatID, session string) (t *turnlog.Turn, ok bool) {
	k := subagentKey{chatID, session}
	l.withChild(ctx, k, func() {
		if t, ok = l.openTurn(k); ok {
			return
		}
		l.mu.Lock()
		p := l.staged[k]
		delete(l.staged, k)
		l.mu.Unlock()
		t, ok = l.openChild(ctx, k, p, marotte.TurnOpenNameWireTurnStart)
	})
	return t, ok
}

// openChild opens k's next turn on p; the caller holds k's child lock.
func (l *subagentLogs) openChild(ctx context.Context, k subagentKey, p *marotte.EntryPrompt, source marotte.TurnOpenSourceName) (*turnlog.Turn, bool) {
	e, err := l.store.OpenSubagentTurn(ctx, k.chat, k.session, &chat.TurnSpec{Prompt: p, Source: source, SessionID: k.session})
	if err != nil {
		slog.Warn("sub-agent log: a turn could not be opened; the frame is dropped",
			"chat_id", logsafe.Field(string(k.chat)), "session_id", logsafe.Field(k.session), "error", logsafe.Field(err.Error()))
		return nil, false
	}
	t := turnlog.Open(e.ID, l.store.SubagentSink(k.chat, k.session))
	l.mu.Lock()
	l.open[k] = t
	l.mu.Unlock()
	l.moved(ctx, k.chat, k.session)
	return t, true
}

func (l *subagentLogs) openTurn(k subagentKey) (*turnlog.Turn, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.open[k]
	return t, t != nil
}

func (l *subagentLogs) SubagentOpenTurn(chatID marotte.ChatID, session string) (*turnlog.Turn, bool) {
	return l.openTurn(subagentKey{chatID, session})
}

func (l *subagentLogs) SubagentPrompt(ctx context.Context, chatID marotte.ChatID, session string, p *marotte.EntryPrompt) {
	k := subagentKey{chatID, session}
	l.withChild(ctx, k, func() { l.promptChild(ctx, k, p) })
}

// promptChild opens k's next turn on p, or holds p for it while a turn is open; the caller holds k's child lock.
func (l *subagentLogs) promptChild(ctx context.Context, k subagentKey, p *marotte.EntryPrompt) {
	l.mu.Lock()
	if l.open[k] != nil {
		l.staged[k] = p
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()
	l.openChild(ctx, k, p, marotte.TurnOpenNamePrompt)
}

// SubagentAccepted takes the child's redirect as kiro-cli accepted it, under the user message id it assigned: its
// words are the prompt of the child's next turn. accepted closes only once they are filed, because it releases the
// POST's 202 and a read after that must find them.
func (l *subagentLogs) SubagentAccepted(ctx context.Context, chatID marotte.ChatID, session, messageID string) {
	k := subagentKey{chatID, session}
	l.withChild(ctx, k, func() {
		l.mu.Lock()
		r := l.redirects[k]
		delete(l.redirects, k)
		l.mu.Unlock()
		if r == nil {
			return
		}
		l.promptChild(ctx, k, &marotte.EntryPrompt{ID: cmp.Or(messageID, ids.New(16, ids.StdLower)), Text: r.text})
		close(r.accepted)
	})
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
	k := subagentKey{chatID, session}
	l.withChild(ctx, k, func() {
		if pending {
			if _, open := l.openTurn(k); open {
				slog.Warn("sub-agent redirect: kiro-cli failed words it never took while the child's turn runs",
					"chat_id", logsafe.Field(string(chatID)), "session_id", logsafe.Field(session), "error", logsafe.Field(err.Error()))
				return
			}
			if _, ok := l.openChild(ctx, k, &marotte.EntryPrompt{ID: ids.New(16, ids.StdLower), Text: r.text}, marotte.TurnOpenNamePrompt); !ok {
				return
			}
		}
		l.closeChild(ctx, k, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeFailed, Reason: redirectFailure(err), Known: true})
	})
}

// redirectFailure is a failed redirect's account, in kiro-cli's words when it refused.
func redirectFailure(err error) string {
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok {
		return rpcerr.Text(rpc)
	}
	return "kiro-cli did not take the message: " + err.Error()
}

// working reports a child that can still act: its job runs, it has a turn open (a redirect's turn runs past its
// job's end), or a redirect is being sent to it.
func (l *subagentLogs) working(chatID marotte.ChatID, session string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.workingLocked(subagentKey{chatID, session})
}

func (l *subagentLogs) workingLocked(k subagentKey) bool {
	return l.running[k] || l.open[k] != nil || l.redirects[k] != nil
}

// workingChildren is every child of chatID that can still act, sorted.
func (l *subagentLogs) workingChildren(chatID marotte.ChatID) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	seen := make(map[string]bool)
	for _, keys := range [][]subagentKey{
		slices.Collect(maps.Keys(l.running)), slices.Collect(maps.Keys(l.open)), slices.Collect(maps.Keys(l.redirects)),
	} {
		for _, k := range keys {
			if k.chat == chatID && l.workingLocked(k) {
				seen[k.session] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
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

// endGeneration ends what an engine left at its end: its children's jobs and turns died with it, so each open turn
// closes interrupted, sealing the text it streamed, and each running child's record reads outcome_unknown until a
// new engine reports its job.
func (l *subagentLogs) endGeneration(ctx context.Context) {
	l.mu.Lock()
	running := slices.Collect(maps.Keys(l.running))
	clear(l.running)
	clear(l.staged)
	open := slices.Collect(maps.Keys(l.open))
	l.mu.Unlock()
	for _, k := range open {
		l.withChild(ctx, k, func() { l.closeChild(ctx, k, marotte.ConcludeStopReason(marotte.StopReasonInterrupted)) })
	}
	for _, k := range running {
		rec := chat.SubagentChild{Session: k.session, State: marotte.BackgroundJobOutcomeUnknown}
		if _, err := l.store.RecordSubagent(ctx, k.chat, &rec); err != nil &&
			!errors.Is(err, chat.ErrTombstoned) && !errors.Is(err, chat.ErrChatNotFound) {
			slog.Warn("sub-agent: the ended engine's child record could not be written",
				"chat_id", logsafe.Field(string(k.chat)), "session_id", logsafe.Field(k.session), "error", logsafe.Field(err.Error()))
		}
	}
}

func (l *subagentLogs) SubagentTurnEnd(ctx context.Context, chatID marotte.ChatID, session string, c marotte.TurnConclusion) {
	k := subagentKey{chatID, session}
	l.withChild(ctx, k, func() { l.closeChild(ctx, k, c) })
}

// closeChild closes k's open turn with c; the caller holds k's child lock.
func (l *subagentLogs) closeChild(ctx context.Context, k subagentKey, c marotte.TurnConclusion) {
	l.mu.Lock()
	t := l.open[k]
	delete(l.open, k)
	l.mu.Unlock()
	if t == nil {
		return
	}
	if _, err := t.Close(ctx, c); err != nil {
		slog.Warn("sub-agent log: closing a turn", "chat_id", logsafe.Field(string(k.chat)),
			"session_id", logsafe.Field(k.session), "error", logsafe.Field(err.Error()))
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
