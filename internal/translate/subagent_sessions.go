package translate

// The sub-agent sessions kiro-cli opens for a client declaring subagentSessions: each runs as a background job of
// its parent's session, under a session id equal to the job id. The parent's _kiro/job/update of kind subagent and
// the moved card's job mark name the child; the chat store's record (SubagentAppender.SubagentRecord) is the durable
// copy. A child stays its chat's until the chat is deleted: it can run a redirected turn after its job ended.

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

// subagentSessions is each known child session's chat, and whether its record names its card yet.
type subagentSessions struct {
	by map[string]childEntry
	mu sync.RWMutex
}

type childEntry struct {
	chat   marotte.ChatID
	carded bool
}

func (s *subagentSessions) learn(session string, chatID marotte.ChatID, carded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.by == nil {
		s.by = make(map[string]childEntry)
	}
	e := s.by[session]
	if e.chat != chatID {
		e = childEntry{chat: chatID}
	}
	e.carded = e.carded || carded
	s.by[session] = e
}

func (s *subagentSessions) entry(session string) (childEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.by[session]
	return e, ok
}

func (s *subagentSessions) owns(chatID marotte.ChatID, session string) bool {
	e, ok := s.entry(session)
	return ok && e.chat == chatID
}

func (s *subagentSessions) forgetChat(chatID marotte.ChatID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, e := range s.by {
		if e.chat == chatID {
			delete(s.by, id)
		}
	}
}

// IsSubagent reports whether session is a sub-agent session of chatID.
func (t *Translator) IsSubagent(chatID marotte.ChatID, session string) bool {
	return t.children.owns(chatID, session)
}

// SubagentChat is the chat a sub-agent session belongs to.
func (t *Translator) SubagentChat(session string) (marotte.ChatID, bool) {
	e, ok := t.children.entry(session)
	return e.chat, ok
}

// ForgetSubagents drops a deleted chat's children; a close keeps them, whose logs stay readable.
func (t *Translator) ForgetSubagents(chatID marotte.ChatID) {
	t.children.forgetChat(chatID)
}

// noteSubagentJob records the child a job update of kind subagent names, and closes the child's open turn from the
// job's outcome when the job ended.
func (t *Translator) noteSubagentJob(ctx context.Context, chatID marotte.ChatID, p *kasJobUpdate) {
	state := JobState(p.Status)
	t.recordChild(ctx, chatID, &chat.SubagentChild{Session: p.ID, Description: displayText(p.Description), State: state})
	if state != marotte.BackgroundJobRunning {
		t.subagentLogs.SubagentTurnEnd(ctx, chatID, p.ID, jobEndConclusion(state))
	}
}

// noteSubagentCard records the child a moved card's job mark names with the card and the agent its call runs, once
// per child; the job update is the other source.
func (t *Translator) noteSubagentCard(ctx context.Context, chatID marotte.ChatID, tc *marotte.ToolCall, job *acpJobMeta) {
	id := subagentJobID(job)
	if id == "" {
		return
	}
	e, known := t.children.entry(id)
	if known && e.chat == chatID && e.carded {
		return
	}
	rec := chat.SubagentChild{Session: id, Card: tc.ID, Agent: subagentAgent(tc.Input)}
	if !known || e.chat != chatID {
		rec.State = marotte.BackgroundJobRunning
		if job.End != nil {
			rec.State = JobState(job.End.Status)
		}
	}
	t.recordChild(ctx, chatID, &rec)
}

// subagentAgent is the agent a delegation's input names (rawInput.name).
func subagentAgent(input json.RawMessage) string {
	var in struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	return displayText(in.Name)
}

// recordChild writes the child's record before the index names it, so nothing is filed for a child the store does
// not hold.
func (t *Translator) recordChild(ctx context.Context, chatID marotte.ChatID, rec *chat.SubagentChild) {
	if err := t.subagentLogs.SubagentRecord(ctx, chatID, rec); err != nil {
		if !errors.Is(err, chat.ErrTombstoned) && !errors.Is(err, chat.ErrChatNotFound) && ctx.Err() == nil {
			slog.Warn("sub-agent: the child's record could not be written; its frames are dropped",
				"chat_id", logsafe.Field(string(chatID)), "session_id", logsafe.Field(rec.Session), "error", logsafe.Field(err.Error()))
		}
		return
	}
	t.children.learn(rec.Session, chatID, rec.Card != "")
}

// jobEndConclusion is the outcome a child's turn closes with when its job ended before its turn_end.
func jobEndConclusion(state marotte.BackgroundJobState) marotte.TurnConclusion {
	switch state {
	case marotte.BackgroundJobCompleted:
		return marotte.ConcludeStopReason(marotte.StopReasonEndTurn)
	case marotte.BackgroundJobCancelled:
		return marotte.ConcludeStopReason(marotte.StopReasonCancelled)
	case marotte.BackgroundJobRunning, marotte.BackgroundJobFailed, marotte.BackgroundJobTimedOut,
		marotte.BackgroundJobOutcomeUnknown, marotte.BackgroundJobDetached:
	}
	return marotte.ConcludeStopReason(marotte.StopReasonInterrupted)
}

// HandleSubagentInfoUpdate is a child's session_info_update: a withdrawal first, whatever else the frame says, then
// the child's asks and answers, kiro-cli taking a redirect, its turn bracket, hooks and metering, each on the child's
// own turn. Nothing reaches the parent chat's record or turn except the credits, which the chat is billed for, and a
// model fallback, which the child's card shows.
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
	case isModelFallbackKind(k.Kind):
		t.childModelFallback(ctx, chatID, session, k)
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
