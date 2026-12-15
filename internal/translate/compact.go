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

// KAS self-reorients, so no context-recovery prompt is injected. With no anchor the entry seals every lane of the open
// turn first and sits where the compaction happened, or joins the newest turn after its close. A set anchor files it
// into that turn, where KAS stored the summary (restCompactions).
func (t *Translator) handleCompactionCompleted(ctx context.Context, chatID marotte.ChatID, summary, anchor string) {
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
	// A refused append means the chat is gone, so the watermark could only be refused too.
	if anchor != "" {
		if !t.appendAfterTurn(ctx, chatID, anchor, marotte.EntryKindCompaction, id, payload) {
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

// restCompactions are the chats' compactions that started with no turn of the chat open, each with the turn newest
// then. KAS commits such a summary at the end of its store ahead of any prompt that arrived meanwhile, so a reload
// replays the separator into that turn; filed anywhere else, the merge would keep two marks with one id.
type restCompactions struct {
	byChat map[marotte.ChatID]restCompaction
	mu     sync.Mutex
}

type restCompaction struct {
	id, anchor string
}

func (r *restCompactions) start(chatID marotte.ChatID, c restCompaction) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byChat == nil {
		r.byChat = make(map[marotte.ChatID]restCompaction)
	}
	r.byChat[chatID] = c
}

func (r *restCompactions) forget(chatID marotte.ChatID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byChat, chatID)
}

// take ends chatID's at-rest compaction id and answers its anchor; "" when id is not the one held.
func (r *restCompactions) take(chatID marotte.ChatID, id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byChat[chatID]
	if !ok || c.id != id {
		return ""
	}
	delete(r.byChat, chatID)
	return c.anchor
}

// ForgetCompaction drops chatID's at-rest compaction, for a chat being deleted.
func (t *Translator) ForgetCompaction(chatID marotte.ChatID) {
	t.restCompactions.forget(chatID)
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

func (t *Translator) handleCompactionFailed(ctx context.Context, chatID marotte.ChatID) {
	if !t.summaryFails.begin(chatID) {
		slog.Warn("kiro-cli reported the summary failed again before one landed", "chat_id", chatID)
		if turn, ok := t.turns.OwnTurn(chatID); ok {
			t.turnInterrupt.CompactionFailed(chatID, turn.ID(), compactionFailedDetail)
		}
		return
	}
	slog.Warn("kiro-cli reported the summary failed", "chat_id", chatID)
	turnID := ""
	// A refused append means the chat is gone: no banner for a chat nobody holds.
	if !t.appendLaneless(durable.Context(ctx), chatID, marotte.EntryKindCompactionFailed,
		"", marotte.EntryCompactionFailed{Reason: compactionFailedDetail},
		func(ctx context.Context, turn *turnlog.Turn) ([]turnlog.Sealed, error) {
			turnID = turn.ID()
			return turn.CompactionFailed(ctx, compactionFailedDetail)
		}) {
		t.summaryFails.end(chatID)
		return
	}
	// TurnScoped though no turn ends here: the entry just appended shows the detail in its turn's card, which is all
	// the client's on-screen suppression needs.
	t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventError, chatID, marotte.ErrorPayload{
		Code: marotte.ErrCodeCompactionFailed, Message: compactionFailedDetail, TurnScoped: true,
	}))
	// A compaction failure does not prove the turn ended; CompactionFailed decides whether the host bounds it.
	// Recorded between turns, it names no turn to bound.
	if turnID != "" {
		t.turnInterrupt.CompactionFailed(chatID, turnID, compactionFailedDetail)
	}
}
