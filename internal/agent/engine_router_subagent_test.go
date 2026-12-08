package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// The ids and heads of internal/translate/testdata/kas/subagent_session.jsonl, as bridge's headOf reads them
// (TestHeadOf_NamesTheSubagentJobOfRecordedFrames).
const (
	recParent marotte.SessionID = "sess_ac017629-1652-4100-9846-2d0da4429b06"
	recChild  marotte.SessionID = "sess_c2fbb7e1-047b-486f-a77e-98ecc730d6c7"
)

var (
	recJobRunning = bridge.FrameHead{Method: methodKiroJobUpdate, SessionID: recParent, JobID: string(recChild), JobKind: "subagent"}
	recMove       = bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: recParent, JobID: string(recChild), JobKind: "subagent"}
)

func TestRouter_ChildFramesRouteToTheParentsLane(t *testing.T) {
	t.Parallel()
	for name, learn := range map[string]bridge.FrameHead{"job update": recJobRunning, "move update": recMove} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEngineRouter()
			if got := r.route(&learn, 1); got != "" {
				t.Errorf("the parent's own %s routed to %q, want its own lane (no router answer)", learn.Method, got)
			}
			for _, h := range []*bridge.FrameHead{
				{Method: marotte.MethodSessionUpdate, SessionID: recChild},
				{Method: marotte.MethodRequestPermission, SessionID: recChild},
				{Method: "_kiro/mcp/status", SessionID: recChild},
			} {
				if got := r.route(h, 1); got != recParent {
					t.Errorf("the child's %s routed to %q, want the parent's lane %q", h.Method, got, recParent)
				}
			}
		})
	}
}

func TestRouter_AJobOfAnotherKindLearnsNoChild(t *testing.T) {
	t.Parallel()
	r := newEngineRouter()
	r.route(&bridge.FrameHead{Method: methodKiroJobUpdate, SessionID: recParent, JobID: "job_shell", JobKind: "shell"}, 1)
	if got := r.route(&bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: "job_shell"}, 1); got != "" {
		t.Errorf("a frame naming a shell job's id routed to %q, want the engine lane", got)
	}
}

// A child keeps running a redirected turn after its job ended, so the job's end retires nothing; only the chat's
// delete does.
func TestRouter_ChildRowSurvivesTheJobEndUntilTheChatIsDeleted(t *testing.T) {
	t.Parallel()
	r := newEngineRouter()
	r.route(&recJobRunning, 1)
	r.route(&recMove, 1)
	r.route(&bridge.FrameHead{Method: methodKiroJobUpdate, SessionID: recParent, JobID: string(recChild), JobKind: "subagent"}, 1)
	child := &bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: recChild}
	if got := r.route(child, 2); got != recParent {
		t.Errorf("a child frame after the terminal job update, on the next generation, routed to %q, want %q", got, recParent)
	}
	r.forgetChildren([]string{string(recChild), string(recParent)})
	if got := r.route(child, 2); got != "" {
		t.Errorf("a child frame after its chat's delete routed to %q, want the engine lane", got)
	}
	if parent, ok := r.childParent(recChild); ok {
		t.Errorf("childParent after the delete = %q, want no row", parent)
	}
}

// A grandchild's frames go where its parent child's go: the chat's lane.
func TestRouter_ANestedChildRoutesToTheChatsLane(t *testing.T) {
	t.Parallel()
	r := newEngineRouter()
	r.route(&recJobRunning, 1)
	r.route(&bridge.FrameHead{Method: methodKiroJobUpdate, SessionID: recChild, JobID: "sess_grandchild", JobKind: "subagent"}, 1)
	if got := r.route(&bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: "sess_grandchild"}, 1); got != recParent {
		t.Errorf("a grandchild frame routed to %q, want the chat's lane %q", got, recParent)
	}
}

// After a restart, the recorded children are routed before KAS re-sends a single job update: a fresh runtime over a
// store holding a child routes the child's frame to its chat's session from the engine's first frame.
func TestRouter_SeedsRecordedChildrenAtEngineStart(t *testing.T) {
	t.Parallel()
	cs := newTestChatStore()
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.ACPSessionID = "A", string(recParent)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.RecordSubagent(t.Context(), "c1", chat.SubagentChild{Session: string(recChild), State: marotte.BackgroundJobRunning}); err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	h := newRuntimeOn(context.Background(), "/tmp/work", fakeEngineOf(func() engineSession { return br }, br), cs)
	cs.wire(h)
	awaitBoot(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	if got := h.router.route(&bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: recChild}, 1); got != recParent {
		t.Errorf("a recorded child's frame routed to %q, want its chat's session %q", got, recParent)
	}
}

// A session frame nothing owns (a child whose job update marotte could not learn from, say) is counted, not
// dropped silently.
func TestEngineLane_AnUnownedSessionFrameIsCounted(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	src := fakeSourceOf(t, h)
	params, _ := json.Marshal(map[string]any{"sessionId": "sess_unlearned", "update": map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "hi"},
	}})
	before := testsupport.MetricValue(t, "marotte_unowned_session_frames_total")
	h.engineFrame(src.current(), &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: params})
	id := int64(7)
	h.engineFrame(src.current(), &marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: &id, Params: params})
	if got := testsupport.MetricValue(t, "marotte_unowned_session_frames_total") - before; got < 2 {
		t.Errorf("unowned session frames counted = %v, want the notification and the request", got)
	}
}
