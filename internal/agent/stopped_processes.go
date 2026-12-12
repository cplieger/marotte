package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/runlease"
)

// The causes a bridge's end gives for the terminals it stopped; each completes "were stopped when ...".
const (
	stoppedOnEngineEnd  = "the agent engine restarted"
	stoppedOnSessionEnd = "the session was closed or reloaded"
)

const (
	stoppedLineRunes    = 200
	stoppedNoteIDPrefix = "stopped-processes-"
)

// stoppedNoteTimeout bounds the note's steer, so a stalled engine never holds the prompt or the step behind it.
var stoppedNoteTimeout = 10 * time.Second

// stoppedTerminal is one terminal a bridge's end unregistered: KAS never released it, so its agent still
// believes it runs.
type stoppedTerminal struct {
	id      string
	session string
	line    string
}

// commandLine is the line a terminal ran, cut to stoppedLineRunes runes on one line.
func commandLine(line string, args *[]string) string {
	if args != nil {
		line = strings.Join(append([]string{line}, *args...), " ")
	}
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > stoppedLineRunes {
		line = string(r[:stoppedLineRunes-1]) + "…"
	}
	return line
}

// stopNotes is who is owed the terminals a bridge's end stopped.
type stopNotes interface {
	owe(ctx context.Context, chatID marotte.ChatID, cause string, stopped []stoppedTerminal)
}

var _ stopNotes = stoppedProcesses{}

type stoppedNoteChats interface {
	Lookup(ctx context.Context, id marotte.ChatID) (c *marotte.Chat, found bool, err error)
	Mutate(ctx context.Context, id marotte.ChatID, mutate func(c *marotte.Chat, exists bool) bool) (string, error)
}

// stoppedProcesses holds the note each KAS session's agent is owed about the terminals its end stopped, until that
// session's next turn reads it. A chat's note rides its record and a run host session's step notes the run's lease,
// so each record's delete takes its notes. Persisted, because marotte's own restart stops every terminal.
type stoppedProcesses struct {
	chats  stoppedNoteChats
	leases func() *runlease.Store
}

func (rt *Runtime) stoppedProcesses() stoppedProcesses {
	return stoppedProcesses{chats: rt.chatStore, leases: rt.runs.leaseStore}
}

func (sp stoppedProcesses) owe(ctx context.Context, chatID marotte.ChatID, cause string, stopped []stoppedTerminal) {
	if len(stopped) == 0 {
		return
	}
	ctx = durable.Context(ctx)
	notes := map[string]*marotte.StoppedProcessNote{}
	for _, t := range stopped {
		n := notes[t.session]
		if n == nil {
			n = &marotte.StoppedProcessNote{Session: t.session, Cause: cause}
			notes[t.session] = n
		}
		n.Processes = append(n.Processes, marotte.StoppedProcess{TerminalID: t.id, Line: t.line})
	}
	if workflowID := marotte.RunHostWorkflowID(chatID); workflowID != "" {
		sp.oweRun(ctx, workflowID, notes)
		return
	}
	sp.oweChat(ctx, chatID, notes)
}

// oweChat keeps the note for the session the chat's record runs on; a terminal another session made is no turn's
// of this chat.
func (sp stoppedProcesses) oweChat(ctx context.Context, chatID marotte.ChatID, notes map[string]*marotte.StoppedProcessNote) {
	var owed *marotte.StoppedProcessNote
	if _, err := sp.chats.Mutate(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
		note, ok := notes[c.ACPSessionID]
		if !exists || !ok {
			return false
		}
		c.StoppedProcesses = c.StoppedProcesses.Merge(note)
		owed = c.StoppedProcesses
		return true
	}); err != nil {
		slog.Warn("stopped processes: the note for the agent was not recorded", "chat_id", chatID, "error", err)
		return
	}
	if owed == nil {
		slog.Debug("stopped processes: no note owed, the terminals belong to no session the chat runs on",
			"chat_id", chatID, "sessions", len(notes))
		return
	}
	slog.Info("stopped processes: the agent is owed a note", "chat_id", chatID, "session", owed.Session,
		"processes", len(owed.Processes)+owed.More)
}

func (sp stoppedProcesses) oweRun(ctx context.Context, workflowID string, notes map[string]*marotte.StoppedProcessNote) {
	err := sp.leases().UpdateStoppedProcesses(ctx, workflowID,
		func(held []marotte.StoppedProcessNote) ([]marotte.StoppedProcessNote, bool) {
			for _, session := range slices.Sorted(maps.Keys(notes)) {
				i := slices.IndexFunc(held, func(n marotte.StoppedProcessNote) bool { return n.Session == session })
				if i < 0 {
					held = append(held, *notes[session].Capped())
					continue
				}
				held[i] = *held[i].Merge(notes[session])
			}
			return held, true
		})
	switch {
	case errors.Is(err, runlease.ErrNotFound):
		slog.Debug("stopped processes: no note owed, the run holds no lease", "workflow_id", workflowID)
	case err != nil:
		slog.Warn("stopped processes: the steps' note was not recorded", "workflow_id", workflowID, "error", err)
	default:
		slog.Info("stopped processes: the run's steps are owed a note", "workflow_id", workflowID, "sessions", len(notes))
	}
}

// steerChat steers the chat's held note into caller's session before its prompt. A note held for another session
// is dropped: the chat has moved on from the session whose agent started those processes.
func (sp stoppedProcesses) steerChat(ctx context.Context, chatID marotte.ChatID, caller command.SessionCaller) {
	c, found, err := sp.chats.Lookup(ctx, chatID)
	if err != nil || !found || c.StoppedProcesses == nil {
		return
	}
	held := c.StoppedProcesses
	if held.Session != string(caller.SessionID()) {
		slog.Info("stopped processes: dropped the note, the chat runs on another session now",
			"chat_id", chatID, "session", held.Session)
	} else if !sendStoppedNote(ctx, caller, held) {
		return
	}
	if _, err := sp.chats.Mutate(durable.Context(ctx), chatID, func(c *marotte.Chat, exists bool) bool {
		if !exists || !c.StoppedProcesses.Equal(held) {
			return false
		}
		c.StoppedProcesses = nil
		return true
	}); err != nil {
		slog.Warn("stopped processes: the delivered note was not cleared", "chat_id", chatID, "error", err)
	}
}

func (sp stoppedProcesses) stepNote(workflowID, session string) (marotte.StoppedProcessNote, bool) {
	l, ok := sp.leases().Get(workflowID)
	if !ok {
		return marotte.StoppedProcessNote{}, false
	}
	i := slices.IndexFunc(l.StoppedProcesses, func(n marotte.StoppedProcessNote) bool { return n.Session == session })
	if i < 0 {
		return marotte.StoppedProcessNote{}, false
	}
	return l.StoppedProcesses[i], true
}

// steerStep steers a step session's held note through caller, the step's own steer target.
func (sp stoppedProcesses) steerStep(ctx context.Context, workflowID, session string, caller command.SessionCaller) {
	held, ok := sp.stepNote(workflowID, session)
	if !ok || !sendStoppedNote(ctx, caller, &held) {
		return
	}
	err := sp.leases().UpdateStoppedProcesses(durable.Context(ctx), workflowID,
		func(notes []marotte.StoppedProcessNote) ([]marotte.StoppedProcessNote, bool) {
			i := slices.IndexFunc(notes, func(n marotte.StoppedProcessNote) bool { return n.Equal(&held) })
			if i < 0 {
				return notes, false
			}
			return slices.Delete(notes, i, i+1), true
		})
	if err != nil && !errors.Is(err, runlease.ErrNotFound) {
		slog.Warn("stopped processes: the delivered step note was not cleared", "workflow_id", workflowID,
			"session", session, "error", err)
	}
}

// sendStoppedNote steers note into caller's session as a KAS system notification, and reports whether it is
// settled: queued, or refused by a UserPromptSubmit hook, which would refuse it again. Anything else keeps it
// for the session's next turn.
func sendStoppedNote(ctx context.Context, caller command.SessionCaller, note *marotte.StoppedProcessNote) bool {
	callCtx, cancel := context.WithTimeout(ctx, stoppedNoteTimeout)
	defer cancel()
	resp, err := caller.Call(callCtx, marotte.MethodSessionSteer, map[string]any{
		marotte.KeySessionID: caller.SessionID(),
		"message":            stoppedNoteText(note),
		"messageId":          stoppedNoteIDPrefix + newMessageID(),
	})
	attrs := []any{"session", note.Session, "processes", len(note.Processes) + note.More}
	switch {
	case rpcerr.PromptBlocked(err):
		slog.Info("stopped processes: a hook refused the note; it is not sent again", append(attrs, "error", err)...)
		return true
	case err != nil:
		slog.Warn("stopped processes: the note was not sent; kept for the next turn", append(attrs, "error", err)...)
		return false
	}
	var reply struct {
		Dropped string `json:"dropped"`
		Queued  bool   `json:"queued"`
	}
	if resp != nil && resp.Result != nil {
		_ = json.Unmarshal(resp.Result, &reply)
	}
	if !reply.Queued {
		slog.Warn("stopped processes: kiro-cli did not queue the note; kept for the next turn",
			append(attrs, "dropped", reply.Dropped)...)
		return false
	}
	slog.Info("stopped processes: the note reached the agent", attrs...)
	return true
}

func stoppedNoteText(note *marotte.StoppedProcessNote) string {
	n := note.Capped()
	listed := make([]string, 0, len(n.Processes)+1)
	for _, p := range n.Processes {
		listed = append(listed, "`"+commandLine(p.Line, nil)+"` (terminal "+p.TerminalID+")")
	}
	if n.More > 0 {
		listed = append(listed, "+"+strconv.Itoa(n.More)+" more")
	}
	return warningNoticePrefix + "The background processes you started were stopped when " + n.Cause + ": " +
		strings.Join(listed, ", ") + ". They will not report back and those terminal ids no longer exist, so do " +
		"not describe them as running; check what they left behind and start them again if they are still needed."
}
