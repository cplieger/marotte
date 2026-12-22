package translate

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

// CompactionOutcome is a compaction's terminal compaction_update status.
type CompactionOutcome string

// The terminal statuses KAS sends; an unknown one is read as failed.
const (
	CompactionOutcomeCompleted CompactionOutcome = "completed"
	CompactionOutcomeFailed    CompactionOutcome = "failed"
	CompactionOutcomeCancelled CompactionOutcome = "cancelled"
)

const compactionInProgress = "in_progress"

// compactionUpdate is session/update compaction_update, which KAS sends only to a client declaring
// clientCapabilities.session.compaction.
type compactionUpdate struct {
	CompactionID string `json:"compactionId"`
	Status       string `json:"status"`
	Summary      []struct {
		Text string `json:"text"`
	} `json:"summary"`
}

func (u *compactionUpdate) summaryText() string {
	var b strings.Builder
	for _, block := range u.Summary {
		b.WriteString(block.Text)
	}
	return b.String()
}

// HandleCompactionUpdate is marotte's one compaction-lifecycle reader, for kiro-cli's in-turn compactions and the
// reader's Compact press alike. A workflow step's frame is the step's and is dropped here.
func (t *Translator) HandleCompactionUpdate(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr FrameAttribution) {
	var u compactionUpdate
	if attr.Step || json.Unmarshal(raw, &u) != nil {
		return
	}
	var outcome CompactionOutcome
	var start compactionStart
	if u.Status != compactionInProgress {
		start = t.openCompactions.take(chatID, u.CompactionID)
	}
	switch u.Status {
	case compactionInProgress:
		t.noteCompactionStart(ctx, chatID, u.CompactionID)
		t.compaction.ObserveCompactionRunning(ctx, chatID, u.CompactionID)
		t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventCompactionStarted, chatID, marotte.CompactionStartedPayload{}))
		return
	case string(CompactionOutcomeCompleted):
		outcome = CompactionOutcomeCompleted
		t.handleCompactionCompleted(ctx, chatID, u.summaryText(), t.outcomeAfter(chatID, start))
	case string(CompactionOutcomeCancelled):
		outcome = CompactionOutcomeCancelled
		slog.Debug("compaction cancelled", "chat_id", chatID)
	default:
		if u.Status != string(CompactionOutcomeFailed) {
			censusCompactionStatus(u.Status)
		}
		outcome = CompactionOutcomeFailed
		t.handleCompactionFailed(ctx, chatID, start)
	}
	t.compaction.ObserveCompactionEnded(ctx, chatID, u.CompactionID, outcome)
}

// noteCompactionStart records where compaction id started, replacing any earlier one: in the chat's own turn when one
// is open, else after the newest turn.
func (t *Translator) noteCompactionStart(ctx context.Context, chatID marotte.ChatID, id string) {
	if turn, open := t.turns.OwnTurn(chatID); open {
		t.openCompactions.start(chatID, compactionStart{id: id, turn: turn.ID()})
		return
	}
	anchor, _ := t.turns.NewestTurn(ctx, chatID)
	t.openCompactions.start(chatID, compactionStart{id: id, anchor: anchor})
}

// censusCompactionStatus reports, once per process, a compaction_update status outside KAS's four, which the reader
// reads as failed.
func censusCompactionStatus(status string) {
	if census.disabled() {
		return
	}
	safe := textsafe.SanitizeSingleLineBounded(status, maxCensusNameBytes)
	if !census.claimValue("compaction_update.status=" + safe) {
		return
	}
	slog.Warn("wire census: UNKNOWN compaction_update status, read as a failed compaction, "+
		"KAS may have added one", "status", safe)
}
