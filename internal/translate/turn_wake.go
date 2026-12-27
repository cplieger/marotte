package translate

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/turnlog"
	"github.com/cplieger/marotte/internal/wirenum"
)

// recordWake files what started the chat's agent-initiated turn at its first agentInitiated frame,
// before the frame's own content and before the waker's settlement (settleWaker), so the waking row
// still reads unsettled. Later frames of the turn write nothing.
func (t *Translator) recordWake(ctx context.Context, chatID marotte.ChatID, turn *turnlog.Turn, kasTurn string, reason agentInitiatedReason) {
	if turn.Woken() {
		return
	}
	w := t.wakeOf(ctx, chatID, turn.ID(), kasTurn, reason.wakeReason())
	t.nameWake(chatID, &w)
	sealed, err := turn.TurnWake(ctx, &w)
	t.publishSealed(ctx, chatScope(chatID), sealed)
	if err != nil {
		appendFailed(chatScope(chatID), string(marotte.EntryKindTurnWake), err)
	}
}

// wakeOf pairs a wake with its cause. A turn after a reader's cancel that cleared workflow messages
// re-delivers them, whatever KAS calls it (rewakeWithInfo sends a step-message wake), unless a
// step-message wake also had a message filed after that cancel to wake for: rewakeWithInfo gives
// way to a wake already started, and the frames do not say which won, so that wake names nothing.
// A step message's is otherwise the oldest message still waiting that the chat received before the
// turn opened and KAS could wake for: KAS reserves the wake for the first one reaching the idle
// session and buffers the rest behind it. A finished run's is the run_complete this chat saw while
// idle (wakeMemory.takeFinished). A job's end names nothing.
func (t *Translator) wakeOf(ctx context.Context, chatID marotte.ChatID, local, kasTurn string, reason marotte.WakeReason) marotte.EntryTurnWake {
	w := marotte.EntryTurnWake{Reason: reason}
	switch reason {
	case marotte.WakeReasonRunFinished:
		if f, ok := t.wakeMem.takeFinished(chatID); ok {
			w.Run, w.RunName, w.RunStatus, w.Initiator, w.StopReason, w.StopNode = f.run, f.label, f.status, f.initiator, f.stopReason, f.stopNode
		}
		return w
	case marotte.WakeReasonStepMessage, marotte.WakeReasonRewake:
	case marotte.WakeReasonJobEnded:
		if t.wakeMem.takeCheckIn(chatID, kasTurn, local) {
			w.Reason = marotte.WakeReasonJobCheckIn
		}
		return w
	case marotte.WakeReasonJobCheckIn, marotte.WakeReasonUnknown:
		return w
	}
	causes, err := t.chats.WakeCauses(ctx, chatID, t.sessions.ParentACPSession(chatID))
	if err != nil {
		slog.Warn("turn wake: the chat's log is unreadable, so the wake names no message",
			"chat_id", chatID, "error", err)
		return w
	}
	if len(causes.Cleared) == 0 {
		if reason == marotte.WakeReasonStepMessage {
			if m := firstWaker(causes.Waiting); m != nil {
				w.Steers = []marotte.WakeSteer{wakeSteer(m)}
				n := t.wakeMem.takeNote(m.Steer.OriginRun, m.ID)
				w.Note, w.Loop, w.MaxIterations = n.note, n.loop, wirenum.Int(n.maxIterations)
			}
		}
		return w
	}
	if reason == marotte.WakeReasonStepMessage && firstWaker(causes.Racing) != nil {
		return w
	}
	w.Reason = marotte.WakeReasonRewake
	for i := range causes.Cleared {
		w.Steers = append(w.Steers, wakeSteer(&causes.Cleared[i]))
	}
	return w
}

func firstWaker(rows []marotte.WorkflowMessage) *marotte.WorkflowMessage {
	for i := range rows {
		if !alwaysBuffered(rows[i].Steer.Origin, rows[i].Steer.Severity) {
			return &rows[i]
		}
	}
	return nil
}

func wakeSteer(m *marotte.WorkflowMessage) marotte.WakeSteer {
	return marotte.WakeSteer{ID: m.ID, Run: m.Steer.OriginRun, Step: m.Steer.Step, Severity: m.Steer.Severity, Text: m.Steer.Text}
}

// observeRunEnd records what a wake run_complete can start: a terminal run reaching a real chat
// with no turn of its own running, which KAS wakes rather than buffers, and a repeat's cap pause,
// whose note follows the frame.
func (t *Translator) observeRunEnd(chatID marotte.ChatID, p *kasRunComplete) {
	if chatID == "" || strings.HasPrefix(string(chatID), marotte.RunSubjectPrefix) {
		return
	}
	status := marotte.RunStatus(p.Status)
	fs := &p.FinalState
	switch {
	case status.Terminal():
		if t.chatBusy(chatID) {
			return
		}
		t.wakeMem.runFinished(chatID, &runFinish{
			run: p.WorkflowID, label: marotte.RunDisplayName(fs.RunLabel, fs.WorkflowName), status: status, initiator: fs.StopInitiator, stopReason: fs.StopReason,
			stopNode: fs.StopNodeID,
		})
	case status == marotte.RunStatusPaused:
		t.wakeMem.runPaused(p.WorkflowID)
		if fs.Pause.Kind == pauseKindMaxIterations {
			t.wakeMem.capPaused(p.WorkflowID, fs.Pause.NodeID, fs.Pause.MaxIterations)
		}
	}
}

// pauseKindMaxIterations is KAS's `finalState.pause.kind` for a repeat paused at its cap.
const pauseKindMaxIterations = "maxIterations"

// chatBusy reports a chat turn open or awaiting its bracket, where KAS buffers a completion
// notice instead of waking (autoWakeParentOnComplete's hasRunningTurn).
func (t *Translator) chatBusy(chatID marotte.ChatID) bool {
	if _, ok := t.turns.OwnTurn(chatID); ok {
		return true
	}
	_, ok := t.turns.PromptTurn(chatID)
	return ok
}

// openTurnID is the chat's open turn chatBusy sees, "" for none.
func (t *Translator) openTurnID(chatID marotte.ChatID) string {
	if turn, ok := t.turns.OwnTurn(chatID); ok {
		return turn.ID()
	}
	if turn, ok := t.turns.PromptTurn(chatID); ok {
		return turn.ID()
	}
	return ""
}

// maxFinishedPerChat bounds a chat's queue against completions no wake ever claims.
const maxFinishedPerChat = 16

// maxNotes bounds the classified rows held for a wake, against notes no wake ever claims (a note
// taken up by a turn the chat was already running).
const maxNotes = 64

// wakeMemory is what the frames before a wake say about it that its turn's log cannot: process
// memory, so a restart between a cause and its wake leaves that wake naming less.
type wakeMemory struct {
	finished map[marotte.ChatID]*finishQueue
	caps     map[string]repeatCap
	// retryWait is each run's nodes inside a retry-wait, during which a note from the node is KAS's.
	retryWait map[string]map[string]struct{}
	// gaveUp is each run's nodes whose retries ended in a pause: KAS sends its give-up note after the
	// run's paused run_complete, so the next note from the node is that one.
	gaveUp   map[string]map[string]struct{}
	notes    map[string]map[string]stepNote
	checkIns map[marotte.ChatID]*checkInState
	// noteOrder is the classified rows oldest first, as run and row id, for the maxNotes bound.
	noteOrder [][2]string
	mu        sync.Mutex
}

// finishQueue holds the completions since the chat's newest turn_start (pending) and those before
// it (current), which only that turn can have been woken by.
type finishQueue struct {
	pending []runFinish
	current []runFinish
}

// checkInState is a chat's check-in rows still waiting for a wake and its current KAS turn, which takes the oldest
// at its first open (a bracket or any content) and holds it until its wake content or the turn's end. A turn of
// another id ends the current one; an id-less open turn takes the first id named in it. local is the chat's turn the
// KAS turn opened in: once marotte closes that turn with no turn_end (a hook-refused prompt), the next frame opens anew.
type checkInState struct {
	turn    string
	local   string
	pending checkInQueue
	open    bool
	held    bool
}

// checkInQueue is KAS's check-in rows waiting for a wake, by notice id oldest first, in both readers: KAS appends
// each row, then wakes once for it, so a row delivered twice waits once, even when its copy comes after a turn took
// it or a job end superseded it (done).
type checkInQueue struct {
	waiting []string
	done    []string
}

// maxDoneCheckIns bounds the rows a queue remembers as taken or superseded; a copy arrives within a wake or two.
const maxDoneCheckIns = 8

func (q *checkInQueue) add(id string) {
	if !slices.Contains(q.waiting, id) && !slices.Contains(q.done, id) {
		q.waiting = append(q.waiting, id)
	}
}

// take removes the oldest row, reporting whether there was one.
func (q *checkInQueue) take() bool {
	if len(q.waiting) == 0 {
		return false
	}
	q.retire(q.waiting[:1])
	q.waiting = q.waiting[1:]
	return true
}

// drop supersedes every waiting row.
func (q *checkInQueue) drop() {
	q.retire(q.waiting)
	q.waiting = nil
}

func (q *checkInQueue) retire(ids []string) {
	q.done = append(q.done, ids...)
	if len(q.done) > maxDoneCheckIns {
		q.done = slices.Clone(q.done[len(q.done)-maxDoneCheckIns:])
	}
}

type runFinish struct {
	run        string
	label      string
	initiator  string
	stopReason string
	stopNode   string
	status     marotte.RunStatus
}

type repeatCap struct {
	loop          string
	maxIterations int
}

type stepNote struct {
	note          marotte.WakeNote
	loop          string
	maxIterations int
}

func newWakeMemory() *wakeMemory {
	return &wakeMemory{
		finished:  map[marotte.ChatID]*finishQueue{},
		caps:      map[string]repeatCap{},
		retryWait: map[string]map[string]struct{}{},
		gaveUp:    map[string]map[string]struct{}{},
		notes:     map[string]map[string]stepNote{},
		checkIns:  map[marotte.ChatID]*checkInState{},
	}
}

func (w *wakeMemory) jobCheckedIn(chatID marotte.ChatID, noticeID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.checkInOf(chatID).pending.add(noticeID)
}

// checkInOf is the chat's check-in state, created empty; the caller holds mu.
func (w *wakeMemory) checkInOf(chatID marotte.ChatID) *checkInState {
	s := w.checkIns[chatID]
	if s == nil {
		s = &checkInState{}
		w.checkIns[chatID] = s
	}
	return s
}

// openCheckInTurn makes kasTurn the chat's current turn, binding the oldest waiting check-in when that opens it; a
// later frame of the open turn, or its late bracket, binds nothing. Content without an id is the open turn's; a
// bracket without one opens a turn. local is the chat's open turn, "" for none. The caller holds mu.
func (w *wakeMemory) openCheckInTurn(chatID marotte.ChatID, kasTurn, local string, bracket bool) *checkInState {
	s := w.checkInOf(chatID)
	if s.open && (s.local == "" || s.local == local) {
		s.local = cmp.Or(s.local, local)
		switch {
		case kasTurn == "" && !bracket, kasTurn != "" && s.turn == kasTurn:
			return s
		case kasTurn != "" && s.turn == "":
			s.turn = kasTurn
			return s
		}
	}
	s.turn, s.local, s.open = kasTurn, local, true
	s.held = s.pending.take()
	return s
}

// tidyCheckIn drops a chat's state once it holds nothing; the caller holds mu.
func (w *wakeMemory) tidyCheckIn(chatID marotte.ChatID) {
	if s := w.checkIns[chatID]; s != nil && len(s.pending.waiting) == 0 && len(s.pending.done) == 0 && !s.open {
		delete(w.checkIns, chatID)
	}
}

// forgetChat drops a deleted chat's check-in state.
func (w *wakeMemory) forgetChat(chatID marotte.ChatID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.checkIns, chatID)
}

// jobEndNoticed is a waking job end's row, which KAS appends before its own wake: a check-in whose wake
// never came names nothing after it. A buffered end (bufferOnly) wakes nothing, so it supersedes nothing.
func (w *wakeMemory) jobEndNoticed(chatID marotte.ChatID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := w.checkIns[chatID]; s != nil {
		s.pending.drop()
	}
	w.tidyCheckIn(chatID)
}

// takeCheckIn reports, once, that kasTurn's job-end-wake is a check-in's: KAS sends both under that reason. Only the
// check-in the turn bound at its first open counts; one filed after it waits for the wake KAS starts for it.
func (w *wakeMemory) takeCheckIn(chatID marotte.ChatID, kasTurn, local string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	defer w.tidyCheckIn(chatID)
	s := w.openCheckInTurn(chatID, kasTurn, local, false)
	held := s.held
	s.held = false
	return held
}

// contentOpened is a chat frame folded into the chat's turn local under kasTurn: content ahead of its turn's bracket
// opens that turn here as its turn_start would.
func (w *wakeMemory) contentOpened(chatID marotte.ChatID, kasTurn, local string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.openCheckInTurn(chatID, kasTurn, local, false)
	w.tidyCheckIn(chatID)
}

// turnEnded expires the check-in the chat's turn kasTurn held; an id-less end is the current turn's.
func (w *wakeMemory) turnEnded(chatID marotte.ChatID, kasTurn string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.checkIns[chatID]
	if s == nil || (kasTurn != "" && s.turn != "" && s.turn != kasTurn) {
		return
	}
	s.turn, s.local, s.open, s.held = "", "", false, false
	w.tidyCheckIn(chatID)
}

func (w *wakeMemory) runFinished(chatID marotte.ChatID, f *runFinish) {
	w.mu.Lock()
	defer w.mu.Unlock()
	q := w.finished[chatID]
	if q == nil {
		q = &finishQueue{}
		w.finished[chatID] = q
	}
	q.pending = append(q.pending, *f)
	if len(q.pending) > maxFinishedPerChat {
		q.pending = q.pending[len(q.pending)-maxFinishedPerChat:]
	}
}

// turnStarted makes the completions seen since the last turn_start, and the oldest waiting check-in, kasTurn's
// candidates; local is the chat's open turn, "" for none.
func (w *wakeMemory) turnStarted(chatID marotte.ChatID, kasTurn, local string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.openCheckInTurn(chatID, kasTurn, local, true)
	w.tidyCheckIn(chatID)
	q := w.finished[chatID]
	if q == nil {
		return
	}
	q.current, q.pending = q.pending, nil
	if len(q.current) == 0 {
		delete(w.finished, chatID)
	}
}

// takeFinished consumes the turn's waker, the oldest candidate: KAS serialises wakes, so a later one
// was buffered behind it.
func (w *wakeMemory) takeFinished(chatID marotte.ChatID) (runFinish, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	q := w.finished[chatID]
	if q == nil {
		return runFinish{}, false
	}
	if len(q.current) == 0 {
		// A completion processed after its own wake's turn_start.
		q.current, q.pending = q.pending, nil
	}
	if len(q.current) == 0 {
		return runFinish{}, false
	}
	f := q.current[0]
	q.current = nil
	if len(q.pending) == 0 {
		delete(w.finished, chatID)
	}
	return f, true
}

func (w *wakeMemory) capPaused(run, loop string, maxIterations int) {
	if run == "" || loop == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.caps[run] = repeatCap{loop: loop, maxIterations: maxIterations}
}

func (w *wakeMemory) retryWaited(run, node string) {
	if run == "" || node == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	addNode(w.retryWait, run, node)
	removeNode(w.gaveUp, run, node)
}

// nodePaused is a node's own pause: a node that was waiting out connection errors gave up.
func (w *wakeMemory) nodePaused(run, node string) {
	if run == "" || node == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if removeNode(w.retryWait, run, node) {
		addNode(w.gaveUp, run, node)
	}
}

// runPaused is the run's paused run_complete: no node of it is still retrying.
func (w *wakeMemory) runPaused(run string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for node := range w.retryWait[run] {
		addNode(w.gaveUp, run, node)
	}
	delete(w.retryWait, run)
}

// nodeRunning is a node's node_start or node_complete: it is no longer waiting, nor did it give up.
func (w *wakeMemory) nodeRunning(run, node string) {
	if run == "" || node == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	removeNode(w.retryWait, run, node)
	removeNode(w.gaveUp, run, node)
}

func addNode(m map[string]map[string]struct{}, run, node string) {
	if m[run] == nil {
		m[run] = map[string]struct{}{}
	}
	m[run][node] = struct{}{}
}

func removeNode(m map[string]map[string]struct{}, run, node string) bool {
	nodes := m[run]
	if _, ok := nodes[node]; !ok {
		return false
	}
	delete(nodes, node)
	if len(nodes) == 0 {
		delete(m, run)
	}
	return true
}

// classify marks a step's row filed to the chat as KAS's note when its frames say so: a step-less
// note from the repeat whose cap pause just arrived, a note from a node waiting out connection
// errors, which cannot be sending a message of its own, or the one note after its retries gave up.
func (w *wakeMemory) classify(run, node, rowID string, stepLess bool) {
	if run == "" || node == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var n stepNote
	if c, ok := w.caps[run]; ok && stepLess && c.loop == node {
		n = stepNote{note: marotte.WakeNoteRepeatCap, loop: c.loop, maxIterations: c.maxIterations}
		delete(w.caps, run)
	} else if _, ok := w.retryWait[run][node]; ok {
		n = stepNote{note: marotte.WakeNoteNetwork}
	} else if removeNode(w.gaveUp, run, node) {
		n = stepNote{note: marotte.WakeNoteNetworkLost}
	} else {
		return
	}
	if w.notes[run] == nil {
		w.notes[run] = map[string]stepNote{}
	}
	w.notes[run][rowID] = n
	w.noteOrder = append(w.noteOrder, [2]string{run, rowID})
	if len(w.noteOrder) > maxNotes {
		w.dropNote(w.noteOrder[0][0], w.noteOrder[0][1])
	}
}

func (w *wakeMemory) takeNote(run, rowID string) stepNote {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := w.notes[run][rowID]
	w.dropNote(run, rowID)
	return n
}

func (w *wakeMemory) dropNote(run, rowID string) {
	delete(w.notes[run], rowID)
	if len(w.notes[run]) == 0 {
		delete(w.notes, run)
	}
	w.noteOrder = slices.DeleteFunc(w.noteOrder, func(k [2]string) bool { return k == [2]string{run, rowID} })
}

// forgetRun drops an ended run's pause marks. Its classified rows stay for the wake they can still
// start (the run can end before that wake's first frame); takeNote and maxNotes bound them.
func (w *wakeMemory) forgetRun(run string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.caps, run)
	delete(w.retryWait, run)
	delete(w.gaveUp, run)
}
