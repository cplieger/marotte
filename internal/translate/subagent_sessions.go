package translate

// The sub-agent sessions kiro-cli opens for a client declaring subagentSessions: each runs as a background job of
// its parent's session, under a session id equal to the job id. The parent's _kiro/job/update of kind subagent and
// the moved card's job mark name the child; the chat store's record (SubagentAppender.SubagentRecord) is the durable
// copy, which seeds this index at each engine start. A child stays its chat's until the chat is deleted: it can run a
// redirected turn after its job ended.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

// subagentSessions is each known child session's chat.
type subagentSessions struct {
	by map[string]marotte.ChatID
	mu sync.RWMutex
}

func (s *subagentSessions) learn(session string, chatID marotte.ChatID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.by == nil {
		s.by = make(map[string]marotte.ChatID)
	}
	s.by[session] = chatID
}

func (s *subagentSessions) owns(chatID marotte.ChatID, session string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.by[session]
	return ok && c == chatID
}

func (s *subagentSessions) forgetChat(chatID marotte.ChatID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.by {
		if c == chatID {
			delete(s.by, id)
		}
	}
}

// SeedSubagent records a child the chat store holds for chatID; the host calls it before an engine generation's
// first frame.
func (t *Translator) SeedSubagent(chatID marotte.ChatID, session string) {
	if chatID != "" && session != "" {
		t.children.learn(session, chatID)
	}
}

// IsSubagent reports whether session is a sub-agent session of chatID.
func (t *Translator) IsSubagent(chatID marotte.ChatID, session string) bool {
	return t.children.owns(chatID, session)
}

// ForgetSubagents drops a deleted chat's children. A close keeps them: KAS can still send a child's frames, which
// the parent's next attach takes.
func (t *Translator) ForgetSubagents(chatID marotte.ChatID) {
	t.children.forgetChat(chatID)
}

// noteSubagentJob records the child a job update of kind subagent names, and closes the child's open turn from the
// job's outcome when the job ended: by pipe order every frame the child sent before the end is already filed.
func (t *Translator) noteSubagentJob(ctx context.Context, chatID marotte.ChatID, p *kasJobUpdate) {
	state := JobState(p.Status)
	t.recordChild(ctx, chatID, p.ID, displayText(p.Description), state)
	if state != marotte.BackgroundJobRunning {
		t.subagentLogs.SubagentTurnEnd(ctx, chatID, p.ID, jobEndConclusion(state))
	}
}

// noteSubagentCard records the child a moved card's job mark names, the second source beside the job update.
func (t *Translator) noteSubagentCard(ctx context.Context, chatID marotte.ChatID, job *acpJobMeta) {
	id := subagentJobID(job)
	if id == "" || t.children.owns(chatID, id) {
		return
	}
	state := marotte.BackgroundJobRunning
	if job.End != nil {
		state = JobState(job.End.Status)
	}
	t.recordChild(ctx, chatID, id, "", state)
}

// recordChild writes the child's record before the index names it, so nothing is filed for a child the store does
// not hold.
func (t *Translator) recordChild(ctx context.Context, chatID marotte.ChatID, session, description string, state marotte.BackgroundJobState) {
	if err := t.subagentLogs.SubagentRecord(ctx, chatID, session, description, state); err != nil {
		if !errors.Is(err, chat.ErrTombstoned) && !errors.Is(err, chat.ErrChatNotFound) && ctx.Err() == nil {
			slog.Warn("sub-agent: the child's record could not be written; its frames are dropped",
				"chat_id", chatID, "session_id", logsafe.Field(session), "error", err)
		}
		return
	}
	t.children.learn(session, chatID)
}

// jobEndConclusion is the outcome a child's turn closes with when its job ended before its turn_end.
func jobEndConclusion(state marotte.BackgroundJobState) marotte.TurnConclusion {
	switch state {
	case marotte.BackgroundJobCompleted:
		return marotte.ConcludeStopReason(marotte.StopReasonEndTurn)
	case marotte.BackgroundJobCancelled:
		return marotte.ConcludeStopReason(marotte.StopReasonCancelled)
	}
	return marotte.ConcludeStopReason(marotte.StopReasonInterrupted)
}

// HandleSubagentInfoUpdate is a child's session_info_update: a withdrawal first, whatever else the frame says, then
// the child's asks and answers, kiro-cli taking a redirect, its turn bracket, hooks and metering, each on the child's
// own turn. Nothing reaches
// the parent chat's record or turn except the credits, which the chat is billed for.
func (t *Translator) HandleSubagentInfoUpdate(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr FrameAttribution) {
	var u sessionInfoUpdate
	if json.Unmarshal(raw, &u) != nil {
		return
	}
	k := &u.Meta.Kiro
	session := attr.SessionID
	if r := k.InteractionResolved; r != nil {
		t.handleInteractionResolved(chatID, r)
		if turn, ok := t.subagentLogs.SubagentOpenTurn(chatID, session); ok {
			turn.NoteAnswer(r.ToolCallID, r.Outcome, displayText(r.SelectedOption))
		}
		return
	}
	switch {
	case k.PendingInteraction != nil:
		if turn, ok := t.subagentLogs.SubagentOpenTurn(chatID, session); ok {
			p := k.PendingInteraction
			turn.NoteAsk(p.ToolCallID, p.InteractionType, p.askOptions())
		}
	case k.UserMessageID != "":
		t.subagentLogs.SubagentAccepted(ctx, chatID, session, k.UserMessageID)
	case k.TurnStart != nil:
		t.subagentLogs.SubagentFoldTarget(ctx, chatID, session)
	case k.TurnEnd != nil:
		if r := stopDetailsRefusal(k.TurnEnd.StopDetails); r != nil {
			if turn, ok := t.subagentLogs.SubagentOpenTurn(chatID, session); ok {
				turn.SetRefusal(r)
			}
		}
		t.subagentLogs.SubagentTurnEnd(ctx, chatID, session, marotte.ConcludeStopReason(marotte.StopReason(k.TurnEnd.StopReason)))
	case k.Hook != nil:
		t.handleHookUpdate(ctx, chatID, attr, k.Hook, k.subtask())
	case k.PromptTurnSummaries != nil:
		credits := creditsOf(k.PromptTurnSummaries)
		if turn, ok := t.subagentLogs.SubagentOpenTurn(chatID, session); ok {
			turn.Meter(credits, k.ElapsedTime)
		}
		t.metering.AccumulateSpend(ctx, chatID, credits)
	}
}

// HandleSubagentPrompt files the words KAS echoes on a child's session (its first task) as the prompt of the child's
// next turn. A row KAS wrote on something else's behalf (a notification) is not a prompt.
func (t *Translator) HandleSubagentPrompt(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr FrameAttribution) {
	var c acpChunkWire
	if json.Unmarshal(raw, &c) != nil || c.Meta.Kiro.Notification.Kind != "" ||
		c.Content.Type != marotte.ContentTypeText || c.Content.Text == "" {
		return
	}
	p := &marotte.EntryPrompt{ID: cmp.Or(c.Meta.Kiro.MessageID, attr.SessionID), Text: displayText(c.Content.Text)}
	t.subagentLogs.SubagentPrompt(ctx, chatID, attr.SessionID, p)
}
