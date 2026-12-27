package agent

// A local child is a session KAS created for a chat's create_session call (sessionToolsLocal): a persistent session
// in the same engine and folders that its user can prompt and that outlives its creator, so marotte hosts it as a
// chat of its own. The creator's live create_session completion names it (adoptLocalChild); a peer message that
// reaches it before that adoption lands waits for it (awaitLocalChild).

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// localChildAdoptWait bounds how long a peer hold waits for its target's adoption. KAS sends the child's task notify
// just before the creator's create_session completion, so the adoption lands well inside it; a target no chat ever
// adopts drops this much later.
const localChildAdoptWait = 10 * time.Second

// localChildren wakes the peer holds waiting for a local child's chat record. The zero value waits
// localChildAdoptWait.
type localChildren struct {
	waiters map[marotte.SessionID][]chan struct{}
	mu      sync.Mutex
	// wait replaces localChildAdoptWait when set.
	wait time.Duration
}

// await registers a waiter for session's adoption; stop unregisters it.
func (l *localChildren) await(session marotte.SessionID) (landed <-chan struct{}, stop func()) {
	ch := make(chan struct{})
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waiters == nil {
		l.waiters = make(map[marotte.SessionID][]chan struct{})
	}
	l.waiters[session] = append(l.waiters[session], ch)
	return ch, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		rest := l.waiters[session][:0]
		for _, w := range l.waiters[session] {
			if w != ch {
				rest = append(rest, w)
			}
		}
		if len(rest) == 0 {
			delete(l.waiters, session)
			return
		}
		l.waiters[session] = rest
	}
}

// landed wakes every waiter for session.
func (l *localChildren) landed(session marotte.SessionID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ch := range l.waiters[session] {
		close(ch)
	}
	delete(l.waiters, session)
}

func (l *localChildren) budget() time.Duration { return cmp.Or(l.wait, localChildAdoptWait) }

// localChildAdopter is the translator's localSessionAdopter.
type localChildAdopter struct{ rt *Runtime }

// LocalSessionCreated adopts session on a tracked goroutine; a draining runtime adopts nothing, and the next start
// finds no hold to serve.
func (a localChildAdopter) LocalSessionCreated(_ context.Context, creator marotte.ChatID, session, prompt string) {
	a.rt.lifecycle.goUnlessDraining(func() {
		ctx, cancel := a.rt.lifecycle.derivedContext()
		defer cancel()
		a.rt.adoptLocalChild(ctx, creator, marotte.SessionID(session), localChildName(prompt))
	})
}

// adoptLocalChild writes the chat that claims session, a session creator's agent created, and wakes the holds
// waiting for it. The chat is top-level, since KAS closes nothing with its creator, and inherits the creator's
// posture as KAS's child inherits its approvals and policy. With every tab slot taken it keeps no tab and the creator
// is told. A session some chat already claims, or one the same adoption already wrote (OpID), is left as it is.
func (rt *Runtime) adoptLocalChild(ctx context.Context, creator marotte.ChatID, session marotte.SessionID, name string) {
	if owner, _ := rt.runs.chatForSession(ctx, string(session)); owner != "" {
		rt.localChildren.landed(session)
		return
	}
	if rt.membership == nil {
		return
	}
	parent, found, err := rt.chatStore.Lookup(ctx, creator)
	if err != nil || !found {
		slog.Warn("a session this chat's agent started has no chat: the chat that started it could not be read",
			"chat_id", creator, "session_id", logsafe.Field(string(session)), "error", err)
		return
	}
	req := &command.ChatCreate{
		OpID:         localChildOpID(session),
		RequireChat:  creator,
		ClaimSession: string(session),
		Init: func(c *marotte.Chat) {
			c.Name = cmp.Or(name, marotte.DefaultChatName)
			// KAS's child inherits its creator's sandbox pin, so a foreign creator's child is foreign too.
			if parent.SessionForeign(parent.ACPSessionID) {
				c.RecordForeignSession(string(session))
			} else {
				c.RecordSession(string(session))
			}
			c.SupervisedMode = parent.SupervisedMode
			c.SecurityProfile = parent.SecurityProfile
			c.MessagingOff = parent.MessagingOff
		},
	}
	opened, err := rt.membership.CreateChatAndOpen(ctx, req)
	if command.IsTabsFull(err) {
		req.NoTab = true
		if opened, err = rt.membership.CreateChatAndOpen(ctx, req); err == nil {
			rt.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventError, creator, marotte.ErrorPayload{
				Code:    marotte.ErrCodeLocalChildNoTab,
				Message: "The agent started \"" + opened.Chat.Name + "\" in a new chat, which runs without a tab because too many tabs are open. Open it from History.",
			}))
		}
	}
	if err != nil {
		slog.Warn("a session this chat's agent started has no chat, so its turns and asks are not shown",
			"chat_id", creator, "session_id", logsafe.Field(string(session)), "error", err)
		return
	}
	rt.localChildren.landed(session)
	slog.Info("a session a chat's agent started opened as a chat",
		"chat_id", opened.Chat.ID, "creator_chat_id", creator, "session_id", logsafe.Field(string(session)))
}

// localChildOpID is the one create gesture of session's adoption, whichever trigger runs it.
func localChildOpID(session marotte.SessionID) string { return "local-child-" + string(session) }

// localChildName is the name KAS gives a created session from its task (normalizeSessionTitle over the first
// non-empty line), made safe for a chat name.
func localChildName(prompt string) string {
	var line string
	for l := range strings.Lines(prompt) {
		if line = strings.TrimSpace(l); line != "" {
			break
		}
	}
	name := translate.SanitizeTitle(line)
	if utf8.RuneCountInString(name) <= maxLocalChildNameRunes {
		return name
	}
	return string([]rune(name)[:maxLocalChildNameRunes-3]) + "..."
}

// maxLocalChildNameRunes is KAS's title cap, past which it keeps 77 runes and appends "...".
const maxLocalChildNameRunes = 80

// awaitLocalChild is peerTargetChat for a session no chat records yet: it waits up to the adoption budget for a local
// child's adoption to land and asks once more, then, the completion lost, adopts it from KAS's relationship record.
// The record comes last because session/list reads a link index KAS republishes after the link write.
func (rt *Runtime) awaitLocalChild(
	ctx context.Context, session marotte.SessionID,
) (chatID marotte.ChatID, sb *sharedBridge, release func(), err error) {
	landed, stop := rt.localChildren.await(session)
	defer stop()
	// The adoption may have landed between the caller's miss and the registration.
	if chatID, sb, release, err = rt.peerTargetChat(ctx, session); !errors.Is(err, errPeerTargetUnknown) {
		return chatID, sb, release, err
	}
	timer := time.NewTimer(rt.localChildren.budget())
	defer timer.Stop()
	select {
	case <-landed:
	case <-timer.C:
	case <-ctx.Done():
	}
	if ctx.Err() != nil {
		return "", nil, func() {}, ctx.Err()
	}
	chatID, sb, release, err = rt.peerTargetChat(ctx, session)
	if !errors.Is(err, errPeerTargetUnknown) || !rt.adoptFromRecord(ctx, session) {
		return chatID, sb, release, err
	}
	release()
	return rt.peerTargetChat(ctx, session)
}

// maxRecordHops bounds the walk up a chain of created sessions; KAS's own depth limit is at most this.
const maxRecordHops = 10

// adoptFromRecord adopts session, which no chat claims, from KAS's relationship record: each unclaimed session on
// its chain of creators, top-down, under the nearest creator a chat claims, so a child whose creator's completion
// marotte never saw (an engine end between the link and the completion) still gets a chat. It reports whether
// session is claimed now; a step's or sub-agent's row, a chain no chat claims, or an unread list adopts nothing.
func (rt *Runtime) adoptFromRecord(ctx context.Context, session marotte.SessionID) bool {
	rows, err := rt.workspaceSessionRows(ctx)
	if err != nil {
		slog.Warn("a session no chat holds woke, and KAS's session list could not be read to find who started it",
			"session_id", logsafe.Field(string(session)), "error", err)
		return false
	}
	byID := make(map[string]*kasSessionRow, len(rows))
	for i := range rows {
		byID[rows[i].SessionID] = &rows[i]
	}
	var chain []*kasSessionRow
	var creator marotte.ChatID
	for id := string(session); creator == "" && len(chain) < maxRecordHops; {
		r := byID[id]
		if _, err := kirocli.ParseSessionID(id); err != nil || r == nil || r.isChildRow() || slices.Contains(chain, r) {
			return false
		}
		chain = append(chain, r)
		id = r.Meta.Kiro.SessionRelationships.Parent
		creator, _ = rt.runs.chatForSession(ctx, id)
	}
	if creator == "" {
		return false
	}
	for _, r := range slices.Backward(chain) {
		rt.adoptLocalChild(ctx, creator, marotte.SessionID(r.SessionID), localChildName(r.Title))
	}
	slog.Info("a session a chat's agent started was adopted from KAS's relationship record",
		"creator_chat_id", creator, "session_id", logsafe.Field(string(session)), "hops", len(chain))
	adopted, _ := rt.runs.chatForSession(ctx, string(session))
	return adopted != ""
}
