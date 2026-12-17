package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/cplieger/go/keylock"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

type stepSteerTarget struct {
	workflowID string
	nodePath   string
	// host is the chat whose session carries the run: the launching chat, or `run:<id>`.
	host marotte.ChatID
}

// A nil *stepSteers routes nothing.
//
// gate orders a step message's transition against the step's turn ends: the verb decision and its
// delivery, every step `_session/steer` and every step steering turn end take it, so nothing decided
// before an end reaches KAS after it. Its holders never wait on a host session's read loop or a steer op
// lock, because the ends run on that read loop.
type stepSteers struct {
	recs    *steerRecords
	queue   steerQueue
	ledger  command.SteerRecorder
	targets map[string]stepSteerTarget
	// engine carries every steer as an engine call naming the step's session.
	engine *engineOwner
	// retiredCh closes at the next target retirement; nil until retired asks for it.
	retiredCh chan struct{}
	gate      *keylock.Set[string]
	mu        sync.Mutex
}

func newStepSteers(recs *steerRecords, ledger command.SteerRecorder) *stepSteers {
	return &stepSteers{
		recs: recs, ledger: ledger, targets: make(map[string]stepSteerTarget), gate: keylock.New(cmp.Compare[string]),
	}
}

func (s *stepSteers) lock(ctx context.Context, workflowID string) (unlock func(), err error) {
	if s == nil {
		return func() {}, nil
	}
	return s.gate.Lock(ctx, workflowID)
}

func (s *stepSteers) target(key marotte.ChatID) (stepSteerTarget, bool) {
	if s == nil {
		return stepSteerTarget{}, false
	}
	session, ok := key.StepSession()
	if !ok {
		return stepSteerTarget{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.targets[session]
	return t, ok
}

func (s *stepSteers) sessionsAt(workflowID, nodePath string) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for session, t := range s.targets {
		if t.workflowID == workflowID && (nodePath == "" || t.nodePath == nodePath) {
			out = append(out, session)
		}
	}
	slices.Sort(out)
	return out
}

// bind binds session's steering turn to turnID, and reports whether it bound a new one.
func (s *stepSteers) bind(workflowID, nodePath, session string, host marotte.ChatID, turnID string) bool {
	if s == nil || session == "" || nodePath == "" {
		return false
	}
	want := stepSteerTarget{workflowID: workflowID, nodePath: nodePath, host: host}
	s.mu.Lock()
	prev, had := s.targets[session]
	s.targets[session] = want
	s.mu.Unlock()
	key := marotte.StepSteerKey(session)
	// KAS re-sends node_start for the execution already bound after a retry wait; a rebind would end
	// its open channel and retire the steers it still holds.
	if had && prev == want && s.recs.boundTo(key, turnID) {
		return false
	}
	s.recs.turnBound(key, turnID)
	return true
}

// steerStepStoppedProcesses steers session's held stopped-processes note into the step turn just bound, through the
// step's own steer target, so it rides the run's admission and gate. Off the read loop that bound the turn, whose
// turn end takes that gate.
func (rs *Runs) steerStepStoppedProcesses(workflowID, session string) {
	notes := stoppedProcesses{leases: rs.leaseStore}
	if rs.lifecycle == nil || rs.steers == nil {
		return
	}
	if _, owed := notes.stepNote(workflowID, session); !owed {
		return
	}
	rs.lifecycle.inflight.spawn(func() {
		ctx, cancel := rs.lifecycle.derivedContext()
		defer cancel()
		a, err := rs.admitRunWork(refuseClosed, workflowID, "")
		if err != nil {
			slog.Info("stopped processes: the step's note waits, the run is not admitted",
				"workflow_id", workflowID, "session", session, "error", err)
			return
		}
		defer a.settle(workflowID)
		t := rs.steers.steerTarget(runLease{}, a, session)
		if t.Caller == nil {
			return
		}
		unlock, err := t.Gate(ctx)
		if err != nil {
			slog.Debug("stopped processes: the step's turn ended before its note was sent",
				"workflow_id", workflowID, "session", session, "error", err)
			return
		}
		defer unlock()
		notes.steerStep(ctx, workflowID, session, t.Caller)
	})
}

// A cancelled ctx still ends, ungated: ending is the safe side.
func (s *stepSteers) lockEnd(ctx context.Context, workflowID string) (unlock func()) {
	unlock, err := s.lock(ctx, workflowID)
	if err != nil {
		return func() {}
	}
	return unlock
}

func (s *stepSteers) end(ctx context.Context, workflowID, nodePath string, forget bool) {
	unlock := s.lockEnd(ctx, workflowID)
	defer unlock()
	s.endLocked(workflowID, nodePath, forget)
}

// The caller holds the run's gate and ends before the step's run turn closes, so each unread row's
// "not read" note lands inside it.
func (s *stepSteers) endLocked(workflowID, nodePath string, forget bool) {
	if s == nil {
		return
	}
	for _, session := range s.sessionsAt(workflowID, nodePath) {
		key := marotte.StepSteerKey(session)
		s.recs.turnEnded(key, command.SteerTurnEnd{})
		if !forget {
			continue
		}
		s.recs.forgetStep(key)
		s.mu.Lock()
		delete(s.targets, session)
		if s.retiredCh != nil {
			close(s.retiredCh)
			s.retiredCh = nil
		}
		s.mu.Unlock()
	}
}

// retired closes at the next target's retirement, any step's; nil (never ready) on a nil *stepSteers.
func (s *stepSteers) retired() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retiredCh == nil {
		s.retiredCh = make(chan struct{})
	}
	return s.retiredCh
}

func (rs *Runs) noteStepSteer(ctx context.Context, key marotte.ChatID, steerID string, steer *marotte.EntrySteer) {
	t, ok := rs.steers.target(key)
	if !ok {
		slog.Debug("a step steer note has no step to land in", "key", key, "steer", steerID)
		return
	}
	rs.RunSteer(ctx, t.workflowID, t.nodePath, steerID, steer)
}

func (s *stepSteers) event(key marotte.ChatID, p *marotte.SteerQueuedPayload) (marotte.ServerEvent, bool) {
	t, ok := s.target(key)
	if !ok {
		return marotte.ServerEvent{}, false
	}
	q := *p
	q.WorkflowID, q.NodePath = t.workflowID, t.nodePath
	return marotte.NewEvent(marotte.EventSteerQueued, "", q), true
}

// steerTarget addresses a step's steers. Its lease is the run's admission of the whole operation, so
// a step's session is mutated only by a caller holding one; a admits its steers (admitRunWork), and a zero a sends
// none. The steer is an engine call naming the step's session.
func (s *stepSteers) steerTarget(_ runLease, a runAdmission, session string) command.SteerTarget {
	key := marotte.StepSteerKey(session)
	t := command.SteerTarget{Queue: s.queue, Ledger: s.ledger, Key: key, Gate: func(ctx context.Context) (func(), error) {
		return s.lockOpen(ctx, key)
	}}
	if s.engine != nil {
		t.Caller = stepCaller{via: engineCaller{o: s.engine}, session: marotte.SessionID(session), admission: a}
	}
	return t
}

var errStepSteerEnded = errors.New("the step's turn ended before the message was sent")

// lockOpen takes the gate of key's run while its steering turn is bound.
func (s *stepSteers) lockOpen(ctx context.Context, key marotte.ChatID) (unlock func(), err error) {
	t, ok := s.target(key)
	if !ok {
		return nil, errStepSteerEnded
	}
	unlock, err = s.lock(ctx, t.workflowID)
	if err != nil {
		return nil, err
	}
	if !s.recs.stepOpen(key) {
		unlock()
		return nil, errStepSteerEnded
	}
	return unlock, nil
}

// A `_session/steer` carries admission to the engine's run-work guard (guardRunWork).
type stepCaller struct {
	via       engineCaller
	admission runAdmission
	session   marotte.SessionID
}

var _ command.SessionCaller = stepCaller{}

func (c stepCaller) Call(ctx context.Context, method string, params any) (*marotte.RPCResponse, error) {
	if method == marotte.MethodSessionSteer {
		ctx = c.admission.bind(ctx)
	}
	return c.via.Call(ctx, method, params)
}

func (c stepCaller) CallAt(ctx context.Context, method string, params any) (*marotte.RPCResponse, uint64, error) {
	return c.via.CallAt(ctx, method, params)
}

func (c stepCaller) SessionID() marotte.SessionID { return c.session }

// RunSteer files a step steer's entry in the path's open run turn, else after its newest closed turn.
func (rs *Runs) RunSteer(ctx context.Context, runID, nodePath, steerID string, steer *marotte.EntrySteer) {
	if rs.log == nil {
		return
	}
	ctx = durable.Context(ctx)
	if t := rs.log.steerTurn(runID, nodePath, steer); t != nil {
		sealed, err := t.Steer(ctx, steerID, steer)
		translate.PublishSealed(ctx, rs.bus, "", runID, sealed)
		if err != nil {
			slog.Error("run log: a step steer was not recorded in its turn",
				"run", runID, "node_path", nodePath, "steer", steerID, "error", err)
		}
		return
	}
	raw, err := json.Marshal(steer)
	if err != nil {
		return
	}
	e := &marotte.Entry{Kind: marotte.EntryKindSteer, ID: steerID, Payload: raw}
	if err := rs.RunAppendAfterClosed(ctx, runID, nodePath, e); err != nil {
		slog.Error("run log: a step steer has no turn to land in",
			"run", runID, "node_path", nodePath, "steer", steerID, "error", err)
	}
}

// RunSteerDelivered files a workflow message's take-up in the path's open run turn, else after its newest closed
// turn, and reports whether it landed.
func (rs *Runs) RunSteerDelivered(ctx context.Context, runID, nodePath string, d *marotte.EntrySteerDelivered) bool {
	if rs.log == nil {
		return false
	}
	ctx = durable.Context(ctx)
	if t := rs.log.turn(runID, nodePath); t != nil {
		sealed, err := t.SteerDelivered(ctx, d)
		translate.PublishSealed(ctx, rs.bus, "", runID, sealed)
		if err != nil {
			slog.Error("run log: a workflow message's take-up was not recorded in its turn",
				"run", runID, "node_path", nodePath, "steer", d.SteerID, "error", err)
		}
		return err == nil
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return false
	}
	e := &marotte.Entry{Kind: marotte.EntryKindSteerDelivered, ID: marotte.SteerDeliveredID(d.SteerID), Payload: raw}
	if err := rs.RunAppendAfterClosed(ctx, runID, nodePath, e); err != nil {
		slog.Error("run log: a workflow message's take-up has no turn to land in",
			"run", runID, "node_path", nodePath, "steer", d.SteerID, "error", err)
		return false
	}
	return true
}

// RunSteerCleared files a step's steering clear under clearID in the path's open run turn, else
// after its newest closed turn, and reports whether it landed.
func (rs *Runs) RunSteerCleared(ctx context.Context, runID, nodePath, clearID string, c *marotte.EntrySteerCleared) bool {
	if rs.log == nil {
		return false
	}
	ctx = durable.Context(ctx)
	if t := rs.log.turn(runID, nodePath); t != nil {
		sealed, err := t.SteerCleared(ctx, clearID, c)
		translate.PublishSealed(ctx, rs.bus, "", runID, sealed)
		if err != nil {
			slog.Error("run log: a step's steering clear was not recorded in its turn",
				"run", runID, "node_path", nodePath, "clear", clearID, "error", err)
		}
		return err == nil
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return false
	}
	e := &marotte.Entry{Kind: marotte.EntryKindSteerCleared, ID: clearID, Payload: raw}
	if err := rs.RunAppendAfterClosed(ctx, runID, nodePath, e); err != nil {
		slog.Error("run log: a step's steering clear has no turn to land in",
			"run", runID, "node_path", nodePath, "clear", clearID, "error", err)
		return false
	}
	return true
}

// RunUnsettledWorkflowMessages answers the run log's workflow messages nothing has settled, oldest
// first; none for a run with no log.
func (rs *Runs) RunUnsettledWorkflowMessages(ctx context.Context, runID string) ([]marotte.WorkflowMessage, error) {
	if rs.log == nil {
		return nil, nil
	}
	l, err := rs.log.log(ctx, runID)
	if err != nil || l == nil {
		return nil, err
	}
	return l.UnsettledWorkflowMessages(), nil
}

// RunNodePaused ends the paused step's steering turn, the execution that read its buffer having stopped, and records
// the park on its run turn.
func (rs *Runs) RunNodePaused(ctx context.Context, runID string, path []string) {
	nodePath := workflow.PathKey(path)
	rs.signals.nodeStopped(runID, nodePath)
	rs.steers.end(ctx, runID, nodePath, false)
	if rs.log != nil {
		rs.log.paused(runID, nodePath)
	}
}

func (s *stepSteers) runsHostedBy(host marotte.ChatID) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	runs := map[string]struct{}{}
	for _, t := range s.targets {
		if t.host == host {
			runs[t.workflowID] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(runs))
}

// engineCaller is an engine-level caller, for a step session marotte holds no lane for: the reply comes back by id.
type engineCaller struct{ o *engineOwner }

func (c engineCaller) Call(ctx context.Context, method string, params any) (*marotte.RPCResponse, error) {
	resp, _, err := c.o.callAt(ctx, method, params)
	return resp, err
}

func (c engineCaller) CallAt(ctx context.Context, method string, params any) (*marotte.RPCResponse, uint64, error) {
	resp, at, err := c.o.callAt(ctx, method, params)
	return resp, at.seq, err
}
