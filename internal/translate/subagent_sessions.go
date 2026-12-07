package translate

// The sub-agent sessions kiro-cli opens for a client declaring subagentSessions: each runs as a background job of
// its parent's session, under a session id equal to the job id. The parent's _kiro/job/update of kind subagent (KAS
// replays the running ones on attach and load) and the moved card's job mark name the child before or beside its
// first frame; the job's end forgets it. Nothing is persisted: a restart relearns the running children from the
// replay.

import (
	"cmp"
	"context"
	"sync"

	"github.com/cplieger/marotte/internal/marotte"
)

// SubagentChild is what marotte knows of one child session: the chat whose session owns it and the description
// KAS gave its job.
type SubagentChild struct {
	Chat        marotte.ChatID
	Description string
}

type subagentSessions struct {
	by map[string]SubagentChild
	mu sync.RWMutex
}

func (s *subagentSessions) learn(session string, c SubagentChild) {
	if session == "" || c.Chat == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.by == nil {
		s.by = make(map[string]SubagentChild)
	}
	if held, ok := s.by[session]; ok && c.Description == "" {
		c.Description = held.Description
	}
	s.by[session] = c
}

func (s *subagentSessions) forget(session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.by, session)
}

func (s *subagentSessions) forgetChat(chat marotte.ChatID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.by {
		if c.Chat == chat {
			delete(s.by, id)
		}
	}
}

func (s *subagentSessions) lookup(session string) (SubagentChild, bool) {
	if session == "" {
		return SubagentChild{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.by[session]
	return c, ok
}

// SubagentChildOf reports the running child session a frame names, with its parent chat.
func (t *Translator) SubagentChildOf(session marotte.SessionID) (SubagentChild, bool) {
	return t.children.lookup(string(session))
}

// noteSubagentJob registers or retires a child from its parent's job/update.
func (t *Translator) noteSubagentJob(chatID marotte.ChatID, p *kasJobUpdate) {
	if p.Kind != jobKindSubagent {
		return
	}
	if JobState(p.Status) == marotte.BackgroundJobRunning {
		t.children.learn(p.ID, SubagentChild{Chat: chatID, Description: displayText(p.Description)})
		return
	}
	t.children.forget(p.ID)
}

// noteSubagentCard registers the child a running card's job mark names.
func (t *Translator) noteSubagentCard(chatID marotte.ChatID, job *acpJobMeta) {
	if id := subagentJobID(job); id != "" && job.End == nil {
		t.children.learn(id, SubagentChild{Chat: chatID})
	}
}

// handleSubagentInfo takes a child's session_info_update: its turn bracket opens and closes the child log's turns,
// its turn_completion meters the open turn and bills the parent chat, and a hook card lands in the child's turn.
func (t *Translator) handleSubagentInfo(ctx context.Context, chatID marotte.ChatID, session string, k *sessionInfoKiroBlock) {
	attr := FrameAttribution{SessionID: session, Subagent: true}
	switch {
	case k.TurnStart != nil:
		t.subagentLogs.SubagentFoldTarget(ctx, chatID, session)
	case k.TurnEnd != nil:
		c := marotte.ConcludeStopReason(marotte.StopReason(k.TurnEnd.StopReason))
		if r := stopDetailsRefusal(k.TurnEnd.StopDetails); r != nil {
			if turn, ok := t.subagentLogs.SubagentOpenTurn(chatID, session); ok {
				turn.SetRefusal(r)
			}
		}
		t.subagentLogs.SubagentTurnEnd(ctx, chatID, session, c)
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

// stageSubagentTask holds the words a child's user_message_chunk carries (the task, or a redirect) for its next
// turn's turn_open.
func (t *Translator) stageSubagentTask(chatID marotte.ChatID, session string, c *acpChunkWire) {
	if c.Content.Type != marotte.ContentTypeText || c.Content.Text == "" {
		return
	}
	id := cmp.Or(c.Meta.Kiro.MessageID, session)
	t.subagentLogs.SubagentStage(chatID, session, &marotte.EntryPrompt{ID: id, Text: displayText(c.Content.Text)})
}
