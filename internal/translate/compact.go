package translate

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/turnlog"
)

// KAS self-reorients, so no context-recovery prompt is injected. The entry goes where the compaction started
// (appendOutcome), where KAS stored the summary: through its open turn, sealing every lane first, or into its turn.
func (t *Translator) handleCompactionCompleted(ctx context.Context, chatID marotte.ChatID, summary string, start compactionStart) {
	t.summaryFails.end(chatID)
	// One detached context: a watermark naming an entry the shutdown refused would be worse.
	ctx = durable.Context(ctx)
	empties, err := t.chats.EmptyCompactions(ctx, chatID)
	if errors.Is(err, chat.ErrTombstoned) || errors.Is(err, chat.ErrChatNotFound) {
		return
	}
	if err != nil {
		slog.Error("compaction: count", "chat_id", chatID, "error", err)
		return
	}
	id := marotte.CompactionEntryID([]byte(summary), empties+1)
	payload := marotte.EntryCompaction{Summary: summary}
	// A refused append filed no entry, so no watermark may name one.
	if _, ok := t.appendOutcome(ctx, chatID, start, marotte.EntryKindCompaction, id, payload,
		func(ctx context.Context, turn *turnlog.Turn) ([]turnlog.Sealed, error) {
			return turn.Compaction(ctx, summary, empties+1)
		}); !ok {
		return
	}
	_, err = t.chats.Mutate(ctx, chatID, func(c *marotte.Chat, ex bool) bool {
		if !ex {
			return false
		}
		c.CompactionWatermark = id
		return true
	})
	if errors.Is(err, chat.ErrTombstoned) {
		return
	}
	if err != nil {
		slog.Error("compaction: set watermark", "chat_id", chatID, "error", err)
	}
	t.compaction.ObserveCompactionCompleted(chatID)
}

// openCompactions are the chats' running compactions, each with where it started, which is where its outcome belongs,
// and a Compact press whose compaction has not started yet. KAS commits a summary that started at rest at the end of
// its store ahead of any prompt that arrived meanwhile, so a reload replays the separator into the anchor turn; filed
// anywhere else, the merge would keep two marks with one id. A turn that opened after the start (a workflow's wake
// during a press) holds neither outcome.
type openCompactions struct {
	byChat map[marotte.ChatID]*chatCompactions
	// presses numbers the presses, so a late outcome is told from a later press's.
	presses uint64
	mu      sync.Mutex
}

// chatCompactions is one chat's: its starts, newest last, and a pending press, by its number and anchor.
type chatCompactions struct {
	pressAnchor string
	starts      []compactionStart
	press       uint64
}

// maxOpenCompactions bounds a chat's starts. KAS runs one compaction per session, so the others are forwarded
// sub-agent starts (kirodotdev/Kiro#11899), which no terminal on the chat ends.
const maxOpenCompactions = 4

// compactionStart is where compaction id started: in the chat's own turn, open then (turn), or with none open after
// the newest turn then (anchor); neither on a chat with no turn. press is the number of the Compact press it is,
// 0 for none.
type compactionStart struct {
	id, turn, anchor string
	press            uint64
}

// chat answers chatID's compactions, creating them. Caller holds mu.
func (r *openCompactions) chat(chatID marotte.ChatID) *chatCompactions {
	if r.byChat == nil {
		r.byChat = make(map[marotte.ChatID]*chatCompactions)
	}
	c := r.byChat[chatID]
	if c == nil {
		c = &chatCompactions{}
		r.byChat[chatID] = c
	}
	return c
}

// tidy drops chatID's compactions once they hold nothing. Caller holds mu.
func (r *openCompactions) tidy(chatID marotte.ChatID, c *chatCompactions) {
	if len(c.starts) == 0 && c.press == 0 {
		delete(r.byChat, chatID)
	}
}

// press makes chatID's next compaction to start a Compact press's, filed after anchor, and answers the press's
// number.
func (r *openCompactions) press(chatID marotte.ChatID, anchor string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.presses++
	c := r.chat(chatID)
	c.pressAnchor, c.press = anchor, r.presses
	return r.presses
}

// endPress drops chatID's pending press n once its call returned.
func (r *openCompactions) endPress(chatID marotte.ChatID, n uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.byChat[chatID]; c != nil && c.press == n {
		c.pressAnchor, c.press = "", 0
		r.tidy(chatID, c)
	}
}

// start records s, taken over by the pending press when one waits, and answers what it recorded. Past
// maxOpenCompactions the oldest start that is no press's goes first.
func (r *openCompactions) start(chatID marotte.ChatID, s compactionStart) compactionStart {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.chat(chatID)
	if c.press != 0 {
		s = compactionStart{id: s.id, anchor: c.pressAnchor, press: c.press}
		c.pressAnchor, c.press = "", 0
	}
	c.starts = append(slices.DeleteFunc(c.starts, func(o compactionStart) bool { return o.id == s.id }), s)
	if len(c.starts) > maxOpenCompactions {
		i := slices.IndexFunc(c.starts, func(o compactionStart) bool { return o.press == 0 })
		c.starts = slices.Delete(c.starts, max(i, 0), max(i, 0)+1)
	}
	return s
}

// take ends compaction id on chatID and answers where it started: its start, else the pending press's when one
// waits (a terminal whose start was not heard), else the zero start.
func (r *openCompactions) take(chatID marotte.ChatID, id string) compactionStart {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.byChat[chatID]
	if c == nil {
		return compactionStart{}
	}
	defer r.tidy(chatID, c)
	if i := slices.IndexFunc(c.starts, func(o compactionStart) bool { return o.id == id }); i >= 0 {
		s := c.starts[i]
		c.starts = slices.Delete(c.starts, i, i+1)
		return s
	}
	if c.press == 0 {
		return compactionStart{}
	}
	s := compactionStart{id: id, anchor: c.pressAnchor, press: c.press}
	c.pressAnchor, c.press = "", 0
	return s
}

func (r *openCompactions) forget(chatID marotte.ChatID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byChat, chatID)
}

// BeginPressCompaction is a Compact press about to call kiro-cli on chatID: the chat's summary-failure streak ends, so
// the press's own failure is shown, and the next compaction to start is the press's, filed after the turn newest now
// whatever turn opens meanwhile. It answers the press's number, which the press's compaction carries to the observer,
// and the end that drops the expectation once the call returned.
func (t *Translator) BeginPressCompaction(ctx context.Context, chatID marotte.ChatID) (press uint64, end func()) {
	t.summaryFails.end(chatID)
	anchor, _ := t.turns.NewestTurn(ctx, chatID)
	n := t.openCompactions.press(chatID, anchor)
	return n, func() { t.openCompactions.endPress(chatID, n) }
}

// appendOutcome files a compaction's outcome where it started: through the turn it started in while that turn is the
// open one, after the turn it started in or from otherwise, and through the open turn or between turns when its start
// was not heard. It reads the open turn once and answers the turn the entry went through, "" for none; a turn that
// closed after that look takes the entry after its close.
func (t *Translator) appendOutcome(
	ctx context.Context, chatID marotte.ChatID, start compactionStart, kind marotte.EntryKind, id string, payload any,
	inTurn func(ctx context.Context, turn *turnlog.Turn) ([]turnlog.Sealed, error),
) (string, bool) {
	own, open := t.turns.OwnTurn(chatID)
	switch {
	case open && own.ID() == start.turn, open && start.turn == "" && start.anchor == "" && start.press == 0:
		sealed, err := inTurn(ctx, own)
		t.publishSealed(ctx, chatScope(chatID), sealed)
		if errors.Is(err, turnlog.ErrClosed) {
			return "", t.appendAfterTurn(ctx, chatID, own.ID(), kind, id, payload)
		}
		if err != nil {
			appendFailed(chatScope(chatID), string(kind), err)
			return "", false
		}
		return own.ID(), true
	case start.turn != "":
		return "", t.appendAfterTurn(ctx, chatID, start.turn, kind, id, payload)
	case start.anchor != "":
		return "", t.appendAfterTurn(ctx, chatID, start.anchor, kind, id, payload)
	}
	return "", t.appendBetweenTurns(ctx, chatID, kind, id, payload)
}

// ForgetCompaction drops chatID's running compaction, for a chat being deleted.
func (t *Translator) ForgetCompaction(chatID marotte.ChatID) {
	t.openCompactions.forget(chatID)
}

// compactionFailedDetail is a failed compaction's row and toast: compaction_update carries no reason.
const compactionFailedDetail = "compaction failed"

// summaryStreaks are the chats whose summary failed, shown, with none landed since. kiro-cli tries its summary again
// at each response at or above the threshold until one lands (its rearm guard arms only on a landed summary), across
// turns, so the reader is told of a streak once.
type summaryStreaks struct {
	failing map[marotte.ChatID]struct{}
	mu      sync.Mutex
}

// begin reports whether chatID's failure starts a streak, which the caller then shows.
func (s *summaryStreaks) begin(chatID marotte.ChatID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.failing[chatID]; ok {
		return false
	}
	if s.failing == nil {
		s.failing = make(map[marotte.ChatID]struct{})
	}
	s.failing[chatID] = struct{}{}
	return true
}

func (s *summaryStreaks) end(chatID marotte.ChatID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failing, chatID)
}

// EndSummaryStreak forgets chatID's shown summary failure, so its next one is shown.
func (t *Translator) EndSummaryStreak(chatID marotte.ChatID) {
	t.summaryFails.end(chatID)
}

// handleCompactionFailed files a failed compaction where it started (appendOutcome). Only the turn it started in,
// still open, reaches the host's bound.
func (t *Translator) handleCompactionFailed(ctx context.Context, chatID marotte.ChatID, start compactionStart) {
	if !t.summaryFails.begin(chatID) {
		slog.Warn("kiro-cli reported the summary failed again before one landed", "chat_id", chatID)
		if turn, ok := t.turns.OwnTurn(chatID); ok && start.turn == turn.ID() {
			t.turnInterrupt.CompactionFailed(chatID, turn.ID(), compactionFailedDetail)
		}
		return
	}
	slog.Warn("kiro-cli reported the summary failed", "chat_id", chatID)
	payload := marotte.EntryCompactionFailed{Reason: compactionFailedDetail}
	turnID, filed := t.appendOutcome(durable.Context(ctx), chatID, start, marotte.EntryKindCompactionFailed, "", payload,
		func(ctx context.Context, turn *turnlog.Turn) ([]turnlog.Sealed, error) {
			return turn.CompactionFailed(ctx, compactionFailedDetail)
		})
	// A refused append filed no row, so no banner either.
	if !filed {
		t.summaryFails.end(chatID)
		return
	}
	// TurnScoped though no turn ends here: the entry just appended shows the detail in its turn's card, which is all
	// the client's on-screen suppression needs.
	t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventError, chatID, marotte.ErrorPayload{
		Code: marotte.ErrCodeCompactionFailed, Message: compactionFailedDetail, TurnScoped: true,
	}))
	// A compaction failure does not prove the turn ended; CompactionFailed decides whether the host bounds it. Only
	// the turn the compaction started in is bounded: a turn opened since, or a row between turns, names none.
	if turnID != "" && turnID == start.turn {
		t.turnInterrupt.CompactionFailed(chatID, turnID, compactionFailedDetail)
	}
}
