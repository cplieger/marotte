package agent

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// The stop a person's tab close owes the runs its chat launched: cancel, retried with backoff, and a delete once the
// window is spent. Vars for tests.
var (
	runStopWindow     = 60 * time.Second
	runStopFirstRetry = 2 * time.Second
	runStopMaxRetry   = 15 * time.Second
)

// runStopJob is one run's stop, stepped on the runtime's lifetime so a shutdown abandons it between steps.
type runStopJob struct {
	deadline   time.Time
	chatID     marotte.ChatID
	workflowID string
	delay      time.Duration
	attempt    int
}

// stopChatRuns stops every run chatID launched that KAS lists as not terminal, and every leased run of it that the list
// omits or could not show: a person closed the chat's last tab. An unreadable record has no chain, so it stops only the
// leases that name the chat. Each run's first cancel is sent before it returns, while the chat's session is still
// resident; the read-backs, retries and the delete fallback run later on the runtime's lifetime.
func (rs *Runs) stopChatRuns(ctx context.Context, chatID marotte.ChatID) {
	rec, found, err := rs.chats.Lookup(ctx, chatID)
	if err == nil && !found {
		return
	}
	var chain []string
	if err != nil {
		slog.Warn("close: the chat could not be read; stopping only the runs its leases name",
			"chat_id", chatID, "error", err)
	} else {
		chain = rec.SessionChain()
	}
	deadline := time.Now().Add(runStopWindow)
	for wf := range rs.stopCandidates(ctx, chatID, chain) {
		slog.Info("close: stopping a run the closed chat launched", "workflow_id", wf, "chat_id", chatID)
		j := &runStopJob{deadline: deadline, chatID: chatID, workflowID: wf, delay: runStopFirstRetry}
		rs.attemptCancel(ctx, j)
		rs.scheduleStop(j)
	}
}

// stopCandidates is the runs chatID launched, by its leases and by the test the purge teardown deletes by (the run's
// parent session is in chain), less those KAS shows as ended. An inventory that cannot be read leaves the leased ones.
func (rs *Runs) stopCandidates(ctx context.Context, chatID marotte.ChatID, chain []string) map[string]struct{} {
	out := map[string]struct{}{}
	leases := rs.leaseStore().List()
	for i := range leases {
		l := &leases[i]
		if l.ChatID == string(chatID) || (l.ParentSessionID != "" && slices.Contains(chain, l.ParentSessionID)) {
			out[l.WorkflowID] = struct{}{}
		}
	}
	runs, err := rs.runInventory(ctx)
	if err != nil {
		slog.Warn("close: no run inventory could be read; stopping only the runs marotte leases",
			"chat_id", chatID, "error", err)
		return out
	}
	for i := range runs {
		switch r := &runs[i]; {
		case marotte.RunStatus(r.Status).Terminal():
			delete(out, r.WorkflowID)
		case r.WorkflowID != "" && r.ParentSessionID != "" && slices.Contains(chain, r.ParentSessionID):
			out[r.WorkflowID] = struct{}{}
		}
	}
	return out
}

func (rs *Runs) attemptCancel(ctx context.Context, j *runStopJob) {
	j.attempt++
	if err := rs.cancelAs(ctx, j.workflowID, userStop(stopWhyTabClosed)); err != nil {
		slog.Warn("close: a run's cancel failed; retrying until the stop window ends",
			"workflow_id", j.workflowID, "chat_id", j.chatID, "attempt", j.attempt, "error", err)
	}
}

// scheduleStop runs the stop's next step after its backoff, or at the window's end when that comes first.
func (rs *Runs) scheduleStop(j *runStopJob) {
	wait := min(j.delay, max(time.Until(j.deadline), 0))
	j.delay = min(j.delay*2, runStopMaxRetry)
	rs.lifecycle.afterUnlessDraining(wait, func() { rs.stepStop(j) })
}

// stepStop reads the run back: terminal is the stop confirmed; otherwise another cancel, or the delete once the
// window is spent. A chat reopened in the window drops the stop, so the reopened chat drives the run again.
func (rs *Runs) stepStop(j *runStopJob) {
	ctx, cancel := rs.lifecycle.derivedContext()
	defer cancel()
	if rs.coord != nil && rs.coord.chatHasTab != nil && rs.coord.chatHasTab(j.chatID) {
		slog.Info("close: the chat was reopened; its run's stop is dropped", "workflow_id", j.workflowID,
			"chat_id", j.chatID)
		return
	}
	if rs.runReadTerminal(ctx, j.workflowID) {
		slog.Info("close: stopped a run the closed chat launched", "workflow_id", j.workflowID, "chat_id", j.chatID,
			"attempts", j.attempt)
		return
	}
	if !time.Now().Before(j.deadline) {
		rs.deleteStoppedRun(ctx, j)
		return
	}
	rs.attemptCancel(ctx, j)
	rs.scheduleStop(j)
}

// deleteStoppedRun is the stop's last step: a run the window's cancels did not end is deleted, which ends it for
// good with its record: removed on disk if it ended since, else by the engine's delete (deleteSteps, viaStop). A run
// whose delete fails keeps its chat for as long as kiro-cli calls it unfinished.
func (rs *Runs) deleteStoppedRun(ctx context.Context, j *runStopJob) {
	slog.Warn("close: a run's cancel did not stop it within the stop window; deleting it",
		"workflow_id", j.workflowID, "chat_id", j.chatID, "attempts", j.attempt, "window", runStopWindow)
	err := rs.deleteAs(ctx, j.workflowID, userStop(stopWhyTabClosed), viaStop)
	if err != nil && !workflowNotFound(err) {
		slog.Error("close: a run the closed chat launched could not be stopped",
			"workflow_id", j.workflowID, "chat_id", j.chatID, "error", err)
		return
	}
	slog.Info("close: deleted a run the closed chat launched", "workflow_id", j.workflowID, "chat_id", j.chatID)
}

// runReadTerminal reports an inspect reply that names the run with a terminal status, or KAS's complete-search not
// found (workflowNotFound); anything else is not proof the run stopped.
func (rs *Runs) runReadTerminal(ctx context.Context, workflowID string) bool {
	r, err := rs.rawInspect(ctx, workflowID)
	if err != nil {
		return workflowNotFound(err)
	}
	var res inspectRunState
	return unmarshalKeepingReadable(r.raw, &res) && res.names(workflowID) && res.State.Status.Terminal()
}
