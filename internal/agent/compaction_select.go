package agent

import (
	"log/slog"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// compactionSelectAnswer is _kiro/compaction/select's result, computed from the request alone so every lane answers
// it on its read path, inside KAS's 3 s wait for a critical compaction, without the turn lock.
func compactionSelectAnswer(msg *marotte.RPCResponse) translate.CompactionSelectAnswer {
	plan := translate.PlanCompactionSelect(msg.Params)
	slog.Debug("compaction select: answered", "compaction_id", plan.CompactionID, "mode", plan.Answer.Mode,
		"truncated", len(plan.Answer.Decisions), "saving_tokens", plan.Saving)
	return plan.Answer
}
