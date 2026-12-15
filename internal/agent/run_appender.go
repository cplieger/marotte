package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
	"github.com/cplieger/marotte/internal/wirenum"
	"github.com/cplieger/marotte/internal/workflow"
)

var _ translate.RunAppender = (*Runs)(nil)

// RunNodeStart opens the step path's turn and announces its turn_open under the
// run scope; a path already open appends nothing.
func (rs *Runs) RunNodeStart(ctx context.Context, step *translate.RunStep, chatID marotte.ChatID) {
	rs.signals.nodeStarted(step.RunID, step.NodePath, step.Path)
	if rs.log == nil {
		return
	}
	turn, opened, err := rs.log.open(ctx, step, chatID)
	if err != nil {
		slog.Warn("run log: open step turn", "run", step.RunID, "node_path", step.NodePath, "error", err)
		return
	}
	if opened != nil {
		translate.PublishAppended(ctx, rs.bus, "", step.RunID, opened)
	}
	if rs.steers.bind(step.RunID, step.NodePath, step.SessionID, hostFor(step.RunID, chatID), turn.ID()) {
		rs.steerStepStoppedProcesses(step.RunID, step.SessionID)
	}
}

// RunNodeComplete closes the step path's turn with KAS's status and announces what
// the close sealed.
func (rs *Runs) RunNodeComplete(ctx context.Context, runID string, path []string, status, reason string) {
	nodePath := workflow.PathKey(path)
	rs.signals.nodeStopped(runID, nodePath)
	if rs.log == nil {
		return
	}
	// Read before the close: a run read can grade the close once closeNode releases runLog.mu, and run_complete's
	// forgetBounds releases the lease right after a run's last node_complete.
	note := rs.noteLease(runID)
	// One gated step with the close, so no message binds the turn between them. Before the close: the
	// unread steers' notes belong inside the step's turn.
	unlock := rs.steers.lockEnd(ctx, runID)
	rs.steers.endLocked(runID, nodePath, true)
	sealed, closed, err := rs.log.closeNode(ctx, runID, nodePath, status, reason, note)
	unlock()
	if err != nil {
		slog.Warn("run log: close step turn", "run", runID, "node_path", nodePath, "error", err)
	}
	if !closed {
		slog.Debug("run log: node_complete for a path with no open turn", "run", runID, "node_path", nodePath)
	}
	translate.PublishSealed(ctx, rs.bus, "", runID, sealed)
	rs.gradeStepEnd(runID, nodePath, sealed, status, note)
	if closed {
		rs.quietEdge()
	}
}

// stepNoteRefused and stepNoteModelCallLimit name why a step left the launching chat a note, in its steer id.
const (
	stepNoteRefused        = "refused"
	stepNoteModelCallLimit = "model-call-limit"
)

// The prefix decides nothing. Keyed on the node path, which names one step instance (iterations
// carry iter-N).
func stepNoteID(workflowID, cause, nodePath string) string {
	return "notify-" + workflowID + ":" + cause + ":" + nodePath
}

// noteLease is the run's lease when it names a launching chat, the one a step note goes to; nil otherwise.
func (rs *Runs) noteLease(workflowID string) *runlease.Lease {
	if l, held := rs.lease(workflowID); held && l.ChatID != "" {
		return &l
	}
	return nil
}

// gradeStepEnd leaves what a step's node_complete calls for. Under a status other than completed the sealed close is
// the step's end (stepClose.graded is the identity there), so its note, under note, needs no read of KAS's record.
// Under completed the run's due grades are recorded (goGradeRun): this close's, and any an earlier step end's failed
// read left. Each is noted only from the grade recorded, under the lease closeNode held for it (stepGrade.note).
// The notes are the user's (a line in the chat's log, or a push); the launching agent is woken by the run-attention
// ledger (gradeAttention).
func (rs *Runs) gradeStepEnd(workflowID, nodePath string, sealed []turnlog.Sealed, status string, note *runlease.Lease) {
	if rs.lifecycle == nil {
		return
	}
	if marotte.RunStatus(status) != marotte.RunStatusCompleted {
		tc, turn, ok := turnCloseOf(sealed)
		if !ok {
			return
		}
		c := stepCloseOf(&tc, turn)
		if !c.mayNote() || note == nil || rs.coord == nil {
			return
		}
		rs.gradeAttention(note, nodePath, &c, "", false)
		rs.lifecycle.goUnlessDraining(func() {
			ctx, cancel := rs.lifecycle.derivedContext()
			defer cancel()
			rs.noteGradedStepEnd(ctx, note, nodePath, &c)
		})
		return
	}
	rs.goGradeRun(workflowID, gradeMidRun)
}

// gradeTrigger says whether a run's grade is its terminal run_complete's, the last read any close of the run is due
// (kasRead.last).
type gradeTrigger bool

const (
	gradeMidRun   gradeTrigger = false
	gradeAtRunEnd gradeTrigger = true
)

// goGradeRun runs gradeRun off the caller's goroutine: it may read KAS's record.
func (rs *Runs) goGradeRun(workflowID string, at gradeTrigger) {
	if rs.log == nil || rs.lifecycle == nil {
		return
	}
	rs.lifecycle.goUnlessDraining(func() {
		ctx, cancel := rs.lifecycle.derivedContext()
		defer cancel()
		rs.gradeRun(ctx, workflowID, at)
	})
}

// gradeRun records the run's due grades (runLog.gradeRun), reading KAS's record only when one is due, and announces
// and notes each (recordGrade).
func (rs *Runs) gradeRun(ctx context.Context, workflowID string, at gradeTrigger) {
	graded, err := rs.log.gradeRun(ctx, workflowID, func() (map[string]workflow.StepRecord, bool) {
		return rs.kasRunSteps(ctx, workflowID)
	}, at == gradeAtRunEnd)
	if err != nil {
		slog.Warn("run log: record a step's grade", "run", workflowID, "error", err)
	}
	for _, g := range graded {
		rs.recordGrade(ctx, workflowID, g, bool(at))
	}
}

// recordGrade announces a step's grade, hands the run-attention ledger an unfinished one and leaves the user the note
// it calls for. Every trigger of a grade calls it, so a close is noted once, by the trigger that recorded its grade,
// under the lease node_complete held for the close (stepGrade.note) and never the run's lease now: a close graded
// after a restart, which forgets that lease, is not noted. runEnded says the run is known to be terminal.
func (rs *Runs) recordGrade(ctx context.Context, workflowID string, g *stepGrade, runEnded bool) {
	translate.PublishAppended(ctx, rs.bus, "", workflowID, g.entry)
	l := g.note
	if l == nil || rs.coord == nil || rs.lifecycle == nil {
		return
	}
	rs.gradeAttention(l, g.nodePath, &g.grade, g.sessionID, runEnded)
	// Off the caller's context: a run read's request ending must not cut the note's write.
	rs.lifecycle.goUnlessDraining(func() {
		nctx, cancel := rs.lifecycle.derivedContext()
		defer cancel()
		rs.noteGradedStepEnd(nctx, l, g.nodePath, &g.grade)
	})
}

// stepEnds is runLog.stepEnds, announcing and noting each grade it recorded.
func (rs *Runs) stepEnds(ctx context.Context, workflowID string, kas map[string]workflow.StepRecord) (map[string]marotte.RunStepEnd, error) {
	ends, graded, err := rs.log.stepEnds(ctx, workflowID, kas)
	for _, g := range graded {
		rs.recordGrade(ctx, workflowID, g, false)
	}
	return ends, err
}

// gradeAttention hands the run-attention ledger an unfinished step end, synchronously, so the wake that names it is
// owed before the grade's caller returns. l is the lease node_complete held for the close; sessionID is the step
// session KAS's record names, "" when none was read; runEnded says the grade's trigger knows the run is terminal
// (runAttention.grade owns the lease check).
func (rs *Runs) gradeAttention(l *runlease.Lease, nodePath string, c *stepClose, sessionID string, runEnded bool) {
	var kind workflow.UnfinishedKind
	switch {
	case c.outcome == marotte.TurnOutcomeRefused:
		kind = workflow.UnfinishedRefused
	case c.kind == marotte.FailureKindModelCallLimit:
		kind = workflow.UnfinishedModelCallLimit
	case c.kind == marotte.FailureKindEmptyAnswer:
		kind = workflow.UnfinishedEmptyAnswer
	default:
		return
	}
	var launcher marotte.ChatID
	if c := marotte.ChatID(l.ChatID); c != "" && !marotte.IsRunHostChat(c) {
		launcher = c
	}
	in := &attnGradeOf{
		grade:    &attnGrade{kind: kind, turnID: c.turn, sessionID: sessionID, refusal: c.refusal},
		chat:     launcher,
		name:     rs.leasedRunName(l),
		nodePath: nodePath,
		ended:    runEnded,
	}
	if rs.log != nil {
		in.newest = rs.log.newestTurn(l.WorkflowID, nodePath)
	}
	rs.attention.grade(l.WorkflowID, in)
}

// noteGradedStepEnd leaves the user the note a graded step end calls for, if any: a push for an empty answer, else a
// line in the launching chat's log.
func (rs *Runs) noteGradedStepEnd(ctx context.Context, l *runlease.Lease, nodePath string, c *stepClose) {
	name := cmp.Or(rs.leasedRunName(l), "Workflow run")
	var cause, text string
	switch {
	case c.outcome == marotte.TurnOutcomeRefused:
		cause, text = stepNoteRefused, stepRefusalNoteText(name, nodePath, c.refusal)
	case c.kind == marotte.FailureKindModelCallLimit:
		cause, text = stepNoteModelCallLimit, stepModelCallLimitNoteText(name, nodePath)
	case c.kind == marotte.FailureKindEmptyAnswer:
		rs.notifyEmptyAnswer(ctx, l, nodePath)
		return
	default:
		return
	}
	workflowID := l.WorkflowID
	rs.coord.recordSteer(ctx, marotte.ChatID(l.ChatID), stepNoteID(workflowID, cause, nodePath), &marotte.EntrySteer{
		Text:       text,
		Origin:     marotte.SteerOriginAgent,
		State:      marotte.SteerStateRead,
		Severity:   steerSeverityWarning,
		OriginRun:  workflowID,
		ProducedTs: wirenum.Int64(time.Now().UnixMilli()),
	})
}

// turnCloseOf answers a close's turn_close and its turn; false when it sealed none or its payload does not decode.
func turnCloseOf(sealed []turnlog.Sealed) (tc marotte.EntryTurnClose, turn string, ok bool) {
	for _, s := range sealed {
		if s.Entry == nil || s.Entry.Kind != marotte.EntryKindTurnClose {
			continue
		}
		var c marotte.EntryTurnClose
		if json.Unmarshal(s.Entry.Payload, &c) != nil {
			return marotte.EntryTurnClose{}, "", false
		}
		return c, s.Entry.Turn, true
	}
	return marotte.EntryTurnClose{}, "", false
}

// stepModelCallLimitNoteText names the step by its workflow.PathKey, as an included node's id holds a '/'.
func stepModelCallLimitNoteText(run, nodePath string) string {
	return run + " step " + nodePath + " stopped early. " + marotte.ModelCallLimitStepReason
}

// notifyEmptyAnswer pushes the user a step graded FailureKindEmptyAnswer; the launching agent's wake is the
// run-attention ledger's (gradeAttention). KAS has already moved the run past the step and has no verb that re-runs a
// completed one, so marotte resumes and pauses nothing.
func (rs *Runs) notifyEmptyAnswer(ctx context.Context, l *runlease.Lease, nodePath string) {
	n := notice.StepEmptyAnswer(notice.RunTarget(l.WorkflowID, rs.leasedRunName(l)), nodePath)
	rs.coord.Notify(ctx, marotte.ChatID(l.ChatID), &n)
}

// stepEmptyAnswerNoteText is an empty-answer step's next move, as the health read serves it: the run by id for its
// workflow tools, the step by its workflow.PathKey, the session that holds the empty answer, and the retry it can
// call. KAS refuses update_workflow replace_remaining on a finished run, and a step in the run's last node is graded
// while its run_complete is still on the way, so a run not known to have ended is offered both retries.
func stepEmptyAnswerNoteText(workflowID, name, nodePath, sessionID string, runEnded bool) string {
	run := workflowID
	if name != "" {
		run = name + " (" + workflowID + ")"
	}
	session := ""
	if sessionID != "" {
		session = " (session " + sessionID + ")"
	}
	newRun := "start a new run with run_workflow whose workflowPrompt re-runs step " + nodePath + "'s work"
	retry := " The run has finished, so update_workflow can no longer replace its steps: to retry it, " + newRun + "."
	if !runEnded {
		retry = " To retry it while the run is running or paused, call update_workflow on " + workflowID +
			" with action replace_remaining and a workflowPrompt that re-runs step " + nodePath +
			" first; once the run has finished, " + newRun + "."
	}
	return "Workflow run " + run + " step " + nodePath + session + " failed. " + marotte.EmptyAnswerStepReason + retry +
		" marotte will not resume or re-run it on its own."
}

// stepRefusalNoteText names the step and does not invite a re-run: a refusal is deterministic.
// Category and explanation are optional. The total length is unbounded, accepted as in noteRunEnd.
func stepRefusalNoteText(run, nodePath string, r *marotte.RefusalInfo) string {
	var b strings.Builder
	b.WriteString(run)
	b.WriteString(" step ")
	b.WriteString(nodePath)
	b.WriteString(" was declined by the model")
	if r != nil && r.Category != "" {
		b.WriteString(" (")
		b.WriteString(r.Category)
		b.WriteString(")")
	}
	b.WriteString(". Re-running it unchanged will be declined again. Change the step's prompt or the model it runs on.")
	if r != nil && r.Explanation != "" {
		b.WriteString(" The model said: ")
		b.WriteString(r.Explanation)
	}
	return b.String()
}

// RunFoldTarget answers the step path's open turn, opening one when the path has neither an open nor a closed turn.
func (rs *Runs) RunFoldTarget(ctx context.Context, step *translate.RunStep, chatID marotte.ChatID) (*turnlog.Turn, bool) {
	if rs.log == nil {
		return nil, false
	}
	if t := rs.log.turn(step.RunID, step.NodePath); t != nil {
		return t, true
	}
	if rs.log.hasClosed(ctx, step.RunID, step.NodePath) {
		return nil, false
	}
	t, opened, err := rs.log.open(ctx, step, chatID)
	if err != nil {
		slog.Warn("run log: open step turn for a content frame", "run", step.RunID, "node_path", step.NodePath, "error", err)
		return nil, false
	}
	if opened != nil {
		translate.PublishAppended(ctx, rs.bus, "", step.RunID, opened)
	}
	return t, true
}

// RunOpenTurn answers the step path's open turn, never opening one.
func (rs *Runs) RunOpenTurn(runID, nodePath string) (*turnlog.Turn, bool) {
	if rs.log == nil {
		return nil, false
	}
	t := rs.log.turn(runID, nodePath)
	return t, t != nil
}

// RunAppendAfterClosed files an entry after the path's newest closed turn and announces it; a tool_result goes
// through RunAppendLate. No closed turn is an error.
func (rs *Runs) RunAppendAfterClosed(ctx context.Context, runID, nodePath string, e *marotte.Entry) error {
	if e.Kind == marotte.EntryKindToolResult {
		return rs.RunAppendLate(ctx, runID, nodePath, &chat.LateResult{Result: e})
	}
	if rs.log == nil {
		return errRunLogRemoved
	}
	filed, err := rs.log.appendAfterClosed(ctx, runID, nodePath, e)
	if err != nil {
		return err
	}
	if !filed {
		return errRunNoClosedTurn
	}
	translate.PublishSealed(ctx, rs.bus, "", runID, []turnlog.Sealed{{Entry: e}})
	return nil
}

// RunAppendLate files a step's late tool_result, with call for a hook-refused call kiro-cli never announced
// (runLog.appendLate), and announces what it filed; a path with no turn is an error.
func (rs *Runs) RunAppendLate(ctx context.Context, runID, nodePath string, late *chat.LateResult) error {
	if rs.log == nil {
		return errRunLogRemoved
	}
	sealed, ok, err := rs.log.appendLate(ctx, runID, nodePath, late)
	translate.PublishSealed(ctx, rs.bus, "", runID, sealed)
	if err != nil {
		return err
	}
	if !ok {
		return errRunNoClosedTurn
	}
	return nil
}

// RunMeter folds a step's turn_completion into its open turn's aggregate.
func (rs *Runs) RunMeter(runID, nodePath string, credits, elapsedMs float64) bool {
	return rs.log != nil && rs.log.meter(runID, nodePath, credits, elapsedMs)
}

// RunStopReason records a step's last turn_end stop reason on its open turn; a turn that ended on a model throttle
// holds the model gate's starts, and one that ended on a refused credential reaches the sign-in's health as a chat
// turn's broken close does.
func (rs *Runs) RunStopReason(runID, nodePath string, raw marotte.StopReason) bool {
	if rs.log == nil || !rs.log.stopReason(runID, nodePath, raw) {
		return false
	}
	if rs.coord != nil && rs.log.throttledStop(runID, nodePath) {
		rs.coord.turns.gate.sawThrottle()
	}
	if mark, ok := rs.log.refusedStop(runID, nodePath); ok {
		rs.signIn.noteStepRefusal(mark)
	}
	return true
}

// RunStepError records a model error KAS displayed for a step on its open turn.
func (rs *Runs) RunStepError(runID, nodePath string, e marotte.EngineError) bool {
	return rs.log != nil && rs.log.stepError(runID, nodePath, e)
}

// RunTurnStart records a step's turn_start on its open turn.
func (rs *Runs) RunTurnStart(runID, nodePath string) bool {
	return rs.log != nil && rs.log.turnStarted(runID, nodePath)
}

// closeRun closes every open turn of the run with the outcome KAS's status maps to and announces the sealed entries.
func (rs *Runs) closeRun(ctx context.Context, runID, status string) {
	if rs.log == nil {
		return
	}
	unlock := rs.steers.lockEnd(ctx, runID)
	rs.steers.endLocked(runID, "", true)
	sealed, err := rs.log.closeRunTurns(ctx, runID, runOutcome(status), true)
	unlock()
	if err != nil {
		slog.Warn("run log: close run", "run", runID, "error", err)
	}
	translate.PublishSealed(ctx, rs.bus, "", runID, sealed)
	rs.quietEdge()
	// Words KAS took but never opened a turn for still belong to the step's record.
	staged := rs.log.takeStaged(runID)
	for _, path := range slices.Sorted(maps.Keys(staged)) {
		p := staged[path]
		rs.RunSteer(ctx, runID, path, p.ID, &marotte.EntrySteer{
			Text: p.Text, Origin: marotte.SteerOriginUser, State: marotte.SteerStateRead, Caller: p.Caller,
		})
	}
}

// deleteRunLog is Delete's second step: open turns close cancelled and maps drop, so the death
// closer finds nothing to close interrupted.
func (rs *Runs) deleteRunLog(ctx context.Context, runID string) {
	unlock := rs.steers.lockEnd(ctx, runID)
	rs.unconfirmed.forget(runID)
	if rs.log == nil {
		unlock()
		return
	}
	rs.steers.endLocked(runID, "", true)
	sealed, err := rs.log.delete(ctx, runID)
	unlock()
	if err != nil {
		slog.Warn("run log: delete run", "run", runID, "error", err)
	}
	translate.PublishSealed(ctx, rs.bus, "", runID, sealed)
}

// The targets stay: the run's next message on a reloaded host session binds them.
func (rs *Runs) endHostedSteers(ctx context.Context, host marotte.ChatID) {
	for _, workflowID := range rs.steers.runsHostedBy(host) {
		rs.steers.end(ctx, workflowID, "", false)
	}
}

func (rs *Runs) openSeq(runID, turn string) (uint64, bool) {
	if rs.log == nil {
		return 0, false
	}
	seq, open := rs.log.openSeqs(runID)[turn]
	return seq, open
}
