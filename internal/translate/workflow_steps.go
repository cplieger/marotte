package translate

// The step-session registry and its classifier. A step runs as its own ACP session, and the
// engine's router puts a chat-parented run's step frames on the launching chat's lane. A
// `session/update` self-describes via
// `params.update._meta.kiro.workflow`; a host request or `_kiro/*` notification carries
// only a session id, which `node_start` alone announces. The run's `inspect` state is the
// durable copy, so nothing is persisted here.

import (
	"context"
	"sync"

	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/workflow"
)

// frameOwner is who a frame on a chat's lane belongs to.
type frameOwner uint8

// A chat's lane carries frames under its own session id, those of the steps of runs it owns, and those of the
// sub-agent sessions its session opened (the engine's router). A sub-agent kiro-cli runs inside the parent session is
// attributed by `agentSubtaskId` on the parent's own frames instead.
const (
	// ownerChat is the launching chat itself: no session id, or the chat's own.
	ownerChat frameOwner = iota
	// ownerStep is a workflow step session.
	ownerStep
	// ownerSubagent is a sub-agent session the chat's session opened.
	ownerSubagent
)

// FrameAttribution is who a `session/update` frame belongs to, in the form a per-kind
// handler acts on: the chat and a run step must not share one empty value.
type FrameAttribution struct {
	// SessionID is the frame's session id as it arrived, which a run turn's turn_open records.
	SessionID string
	// RunID and NodePath address a step's turn: the run selects the log and the node PATH the
	// turn (a parallel node is several open turns). Set with Step.
	RunID    string
	NodePath string
	// NodeID is the step's node id, which its asks name it by.
	NodeID string
	// Step reports a workflow STEP session owns the frame: its content is the run log's and
	// its metering never reaches the chat's own accounting.
	Step bool
	// Subagent reports a sub-agent session of the chat (SessionID) owns the frame: its content is that child's log.
	Subagent bool
}

// ChatOwned reports whether the chat's OWN session sent the frame.
func (a FrameAttribution) ChatOwned() bool {
	return !a.Step && !a.Subagent
}

// Attribute classifies a frame: the one derivation point for a `session/update`. wf is the
// frame's own workflow meta, which classifies a CONTENT frame even with a cold registry;
// without it the run and path come from the registry.
func (t *Translator) Attribute(chatID marotte.ChatID, sessionID string, wf *ACPWorkflowMeta) FrameAttribution {
	switch t.classifyFrame(chatID, sessionID) {
	case ownerStep:
		attr := FrameAttribution{Step: true, SessionID: sessionID, RunID: t.steps.refFor(sessionID).WorkflowID}
		if wf != nil && wf.WorkflowID != "" {
			attr.RunID = wf.WorkflowID
		}
		t.placeStep(&attr, wf)
		return attr
	case ownerSubagent:
		return FrameAttribution{SessionID: sessionID, Subagent: true}
	case ownerChat:
		return FrameAttribution{SessionID: sessionID}
	}
	return FrameAttribution{SessionID: sessionID}
}

// StepAttribution is the attribution a parentless run's host lane hands a step's content
// frame: Step set, the run from the lane's key, the path from the meta or the registry.
func (t *Translator) StepAttribution(runID, sessionID string, wf *ACPWorkflowMeta) FrameAttribution {
	attr := FrameAttribution{Step: true, SessionID: sessionID, RunID: runID}
	t.placeStep(&attr, wf)
	return attr
}

// placeStep sets a step frame's node path from its workflow meta, else from the registry, which
// is cold after a restart.
func (t *Translator) placeStep(attr *FrameAttribution, wf *ACPWorkflowMeta) {
	if wf != nil && wf.WorkflowID != "" {
		attr.NodePath, attr.NodeID = runNodePath(wf), wf.NodeID
		return
	}
	ref := t.steps.refFor(attr.SessionID)
	attr.NodePath, attr.NodeID = ref.NodePath, ref.NodeID
}

func runStepOf(attr *FrameAttribution) *RunStep {
	return &RunStep{RunID: attr.RunID, NodePath: attr.NodePath, SessionID: attr.SessionID, NodeID: attr.NodeID}
}

// runNodePath is the step's run-log turn key. The PATH, because a repeat's iterations share
// an id.
func runNodePath(w *ACPWorkflowMeta) string {
	if w == nil {
		return ""
	}
	return nodeKey(w.NodePath, w.NodeID)
}

// nodeKey is a frame's node path as workflow.PathKey spells it.
func nodeKey(path []string, nodeID string) string {
	return workflow.PathKey(nodePathOf(path, nodeID))
}

// nodePathOf is a frame's node path, falling back to the bare id: a misplaced row beats
// vanished content.
func nodePathOf(path []string, nodeID string) []string {
	if len(path) == 0 && nodeID != "" {
		return []string{nodeID}
	}
	return path
}

// One Translator serves many chats' forward goroutines, hence the mutex.
type stepRegistry struct {
	byID  map[string]stepRef
	byRun map[string]map[string]struct{}
	mu    sync.RWMutex
}

// stepRef names the run and node a step session is executing. NodePath, recorded at
// node_start, lets a frame with no workflow meta still find its turn.
type stepRef struct {
	WorkflowID string
	NodeID     string
	NodePath   string
}

func newStepRegistry() *stepRegistry {
	return &stepRegistry{
		byID:  make(map[string]stepRef),
		byRun: make(map[string]map[string]struct{}),
	}
}

func (s *stepRegistry) record(sessionID, workflowID, nodeID, nodePath string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[sessionID] = stepRef{WorkflowID: workflowID, NodeID: nodeID, NodePath: nodePath}
	ids, ok := s.byRun[workflowID]
	if !ok {
		ids = make(map[string]struct{})
		s.byRun[workflowID] = ids
	}
	ids[sessionID] = struct{}{}
}

func (s *stepRegistry) lookup(sessionID string) (stepRef, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ref, ok := s.byID[sessionID]
	return ref, ok
}

// The empty stepRef otherwise is harmless (omitempty), so an ask handler stamps unconditionally.
func (s *stepRegistry) refFor(sessionID string) stepRef {
	if sessionID == "" {
		return stepRef{}
	}
	ref, _ := s.lookup(sessionID)
	return ref
}

// forgetRun drops every step session of a terminated run. Only on a TERMINAL
// `run_complete` (the caller gates; see ForgetRunSteps): `paused` arrives on the same
// frame, and wiping then empties the registry MID-RUN, losing the resumed run's asks.
func (s *stepRegistry) forgetRun(workflowID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	forgot := make([]string, 0, len(s.byRun[workflowID]))
	for id := range s.byRun[workflowID] {
		delete(s.byID, id)
		forgot = append(forgot, id)
	}
	delete(s.byRun, workflowID)
	return forgot
}

// sessionAt answers the step session recorded at workflowID's nodePath, "" for none.
func (s *stepRegistry) sessionAt(workflowID, nodePath string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for id := range s.byRun[workflowID] {
		if s.byID[id].NodePath == nodePath {
			return id
		}
	}
	return ""
}

// ForgetRunSteps files the hook cards held for a run that has ENDED and drops its step sessions. Exported because the
// status gate is `internal/agent`'s, made in the same branch as `forgetBounds`. Both
// `record` doors refuse an empty id, so no guard is needed.
func (t *Translator) ForgetRunSteps(ctx context.Context, workflowID string) {
	t.fileHeld(durable.Context(ctx), func(h *steerHook) bool { return h.attr.Step && h.attr.RunID == workflowID })
	for _, session := range t.steps.forgetRun(workflowID) {
		t.wakes.forget(session)
	}
	t.wakeMem.forgetRun(workflowID)
}

// RecordStepSession notes a step session learned from an `inspect` read: the recovery path
// after a restart, when a resumed run's session ids were never announced here.
func (t *Translator) RecordStepSession(sessionID, workflowID, nodeID, nodePath string) {
	if sessionID == "" || workflowID == "" {
		return
	}
	t.steps.record(sessionID, workflowID, nodeID, nodePath)
}

// classifyFrame decides who a frame belongs to from its chat and session id; the single
// classifier. Any id other than the chat's own is a step's unless the chat owns it as a sub-agent session: the router
// routes nothing else to a chat's lane, so a cold step registry still classifies it. A known child is resolved first,
// since a closed chat has no session and its child's last frames still arrive.
func (t *Translator) classifyFrame(chatID marotte.ChatID, sessionID string) frameOwner {
	if sessionID != "" && t.children.owns(chatID, sessionID) {
		return ownerSubagent
	}
	parent := t.sessions.ParentACPSession(chatID)
	if sessionID == "" || parent == "" || sessionID == parent {
		return ownerChat
	}
	return ownerStep
}

// foreignSession reports whether a frame belongs to something OTHER than its chat. Dedup guards
// (code_references, governance, safety) drop such frames.
func (t *Translator) foreignSession(chatID marotte.ChatID, sessionID string) bool {
	return t.classifyFrame(chatID, sessionID) != ownerChat
}

// ReportStepProgress tells the host a run's step produced a frame, rolling its idle window
// forward. Any live frame of the step is progress, so it is called ahead of every handler:
// those make rendering decisions, and this is liveness.
func (t *Translator) ReportStepProgress(attr FrameAttribution) {
	if !attr.Step || attr.RunID == "" {
		return
	}
	t.runBounds.RunMadeProgress(attr.RunID)
}
