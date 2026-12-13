package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// LaunchedRuns is the workflow ids of the live runs chatID launched (chatLiveRuns over the run leases).
func (rs *Runs) LaunchedRuns(chatID marotte.ChatID) []string {
	return chatLiveRuns(rs.leaseStore().List(), chatID)
}

// HoldRun is Pause Bot's pause of one run the Bot launched, as a person's pause: held reports the run paused by it. A
// run that waits on someone (its ask cell holds published asks, or KAS paused it on a step's question), is already
// paused, gone or ended answers false and nil; any other refusal is the error. The ask read and the pause take separate
// locks, so a question a step publishes between them is paused with its run.
func (rs *Runs) HoldRun(ctx context.Context, workflowID string) (held bool, err error) {
	if rs.publishedAsks(workflowID) {
		return false, nil
	}
	err = rs.pause(ctx, workflowID, callerPage)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, errRunAlreadyPaused), errors.Is(err, errRunGone), runEndedRefusal(err):
		return false, nil
	}
	return false, err
}

// ResumeHeldRun is Resume Bot's resume of one run its pause paused, as a person's resume: resumed reports the run
// resumed by it. A run already running (the user resumed it), gone, ended or waiting on a step's answer answers false
// and nil, since there is nothing to resume; an unread state and any other refusal is the error.
func (rs *Runs) ResumeHeldRun(ctx context.Context, workflowID string) (resumed bool, err error) {
	err = rs.resume(ctx, workflowID, callerPage)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, errRunAlreadyRunning), errors.Is(err, errRunGone), errors.Is(err, errRunAwaitingAnswer),
		runEndedRefusal(err):
		return false, nil
	}
	return false, err
}

// leaveBotPause drops workflowID from its launching Bot's pause_hold.runs once a person's resume of it landed: the run
// is the person's again, so Resume Bot leaves it as they last left it.
func (rs *Runs) leaveBotPause(ctx context.Context, workflowID string) {
	l, held := rs.lease(workflowID)
	if !held || l.ChatID == "" || rs.coord == nil {
		return
	}
	if _, err := rs.coord.chatStore.Mutate(ctx, marotte.ChatID(l.ChatID), func(c *marotte.Chat, exists bool) bool {
		if !exists || c.Bot == nil || c.Bot.PauseHold == nil || !slices.Contains(c.Bot.PauseHold.Runs, workflowID) {
			return false
		}
		runs := slices.DeleteFunc(slices.Clone(c.Bot.PauseHold.Runs), func(id string) bool { return id == workflowID })
		b := *c.Bot
		b.PauseHold = &marotte.BotPauseHold{CarryOn: c.Bot.PauseHold.CarryOn, Runs: runs}
		c.Bot = &b
		return true
	}); err != nil {
		slog.Warn("a resumed run stays on its Bot's pause, so Resume Bot may resume it again", "chat_id", l.ChatID,
			"workflow_id", workflowID, "error", err)
	}
}

// publishedAsks reports a run whose ask cell holds published asks: a step waits on someone.
func (rs *Runs) publishedAsks(workflowID string) bool {
	c := rs.asks.get(workflowID)
	if c == nil {
		return false
	}
	rs.asks.mu.Lock()
	defer rs.asks.mu.Unlock()
	return len(c.last.Asks) > 0
}

// runEndedRefusal reports transitionRefusal's answer for an ended run: a 409 with no reason.
func runEndedRefusal(err error) bool {
	status, reason, ok := command.StatusOf(err)
	return ok && status == http.StatusConflict && reason == ""
}
