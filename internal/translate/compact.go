package translate

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/turnlog"
)

// KAS self-reorients, so no context-recovery prompt is injected. With no turn to file after (outcomeAfter), the entry
// seals every lane of the open turn first and sits where the compaction happened, or joins the newest turn after its
// close. A set one files it into that turn, where KAS stored the summary.
func (t *Translator) handleCompactionCompleted(ctx context.Context, chatID marotte.ChatID, summary, after string) {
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
	if after != "" {
		if !t.appendAfterTurn(ctx, chatID, after, marotte.EntryKindCompaction, id, payload) {
			return
		}
	} else if !t.appendLaneless(ctx, chatID, marotte.EntryKindCompaction, id, payload,
		func(ctx context.Context, turn *turnlog.Turn) ([]turnlog.Sealed, error) {
			return turn.Compaction(ctx, summary, empties+1)
		}) {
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

// openCompactions are the chats' running compactions, each with where it started, which is where its outcome
// belongs. KAS commits a summary that started at rest at the end of its store ahead of any prompt that arrived
// meanwhile, so a reload replays the separator into the anchor turn; filed anywhere else, the merge would keep two
// marks with one id. A turn that opened after the start (a workflow's wake during a press) holds neither outcome.
type openCompactions struct {
	byChat map[marotte.ChatID]compactionStart
	mu     sync.Mutex
}

// compactionStart is where compaction id started: in the chat's own turn, open then (turn), or with none open after
// the newest turn then (anchor); neither on a chat with no turn.
type compactionStart struct {
	id, turn, anchor string
}

func (r *openCompactions) start(chatID marotte.ChatID, c compactionStart) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byChat == nil {
		r.byChat = make(map[marotte.ChatID]compactionStart)
	}
	r.byChat[chatID] = c
}

func (r *openCompactions) forget(chatID marotte.ChatID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byChat, chatID)
}

// take ends chatID's compaction id and answers where it started; the zero start when id is not the one held.
func (r *openCompactions) take(chatID marotte.ChatID, id string) compactionStart {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byChat[chatID]
	if !ok || c.id != id {
		return compactionStart{}
	}
	delete(r.byChat, chatID)
	return c
}

// outcomeAfter is the turn a compaction's outcome is filed after, "" to file it through the open turn or between
// turns: the turn it started in, unless that turn is still the open one, else the turn it started from at rest.
func (t *Translator) outcomeAfter(chatID marotte.ChatID, start compactionStart) string {
	if start.turn == "" {
		return start.anchor
	}
	if turn, ok := t.turns.OwnTurn(chatID); ok && turn.ID() == start.turn {
		return ""
	}
	return start.turn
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

// handleCompactionFailed files a failed compaction where it started (outcomeAfter). Only the turn it started in, still
// open, reaches the host's bound.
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
	turnID := ""
	var filed bool
	if after := t.outcomeAfter(chatID, start); after != "" {
		filed = t.appendAfterTurn(durable.Context(ctx), chatID, after, marotte.EntryKindCompactionFailed, "", payload)
	} else {
		filed = t.appendLaneless(durable.Context(ctx), chatID, marotte.EntryKindCompactionFailed, "", payload,
			func(ctx context.Context, turn *turnlog.Turn) ([]turnlog.Sealed, error) {
				turnID = turn.ID()
				return turn.CompactionFailed(ctx, compactionFailedDetail)
			})
	}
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
