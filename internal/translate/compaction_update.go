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
// reader's Compact press alike. A sub-agent's frame never reaches it (the agent's subagent handler table omits the
// kind); a workflow step's is the step's and is dropped here.
func (t *Translator) HandleCompactionUpdate(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr FrameAttribution) {
	var u compactionUpdate
	if attr.Step || json.Unmarshal(raw, &u) != nil {
		return
	}
	var outcome CompactionOutcome
	anchor := ""
	if u.Status != compactionInProgress {
		anchor = t.restCompactions.take(chatID, u.CompactionID)
	}
	switch u.Status {
	case compactionInProgress:
		t.noteCompactionStart(ctx, chatID, u.CompactionID)
		t.compaction.ObserveCompactionRunning(ctx, chatID, u.CompactionID)
		t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventCompactionStarted, chatID, marotte.CompactionStartedPayload{}))
		return
	case string(CompactionOutcomeCompleted):
		outcome = CompactionOutcomeCompleted
		t.handleCompactionCompleted(ctx, chatID, u.summaryText(), anchor)
	case string(CompactionOutcomeCancelled):
		outcome = CompactionOutcomeCancelled
		slog.Debug("compaction cancelled", "chat_id", chatID)
	default:
		if u.Status != string(CompactionOutcomeFailed) {
			censusCompactionStatus(u.Status)
		}
		outcome = CompactionOutcomeFailed
		t.handleCompactionFailed(ctx, chatID)
	}
	t.compaction.ObserveCompactionEnded(ctx, chatID, u.CompactionID, outcome)
}

// noteCompactionStart records a compaction that started with no turn of the chat open, anchored on the newest turn,
// and forgets any earlier one when the chat's own turn is open.
func (t *Translator) noteCompactionStart(ctx context.Context, chatID marotte.ChatID, id string) {
	if _, open := t.turns.OwnTurn(chatID); open {
		t.restCompactions.forget(chatID)
		return
	}
	if anchor, ok := t.turns.NewestTurn(ctx, chatID); ok {
		t.restCompactions.start(chatID, restCompaction{id: id, anchor: anchor})
		return
	}
	t.restCompactions.forget(chatID)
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
