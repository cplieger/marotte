package agent

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// The ids and heads of internal/translate/testdata/kas/subagent_session.jsonl, as bridge's headOf reads them
// (TestHeadOf_NamesTheSubagentJobOfRecordedFrames).
var recParent, recChild = recordedDelegation("subagent_session")

// recordedDelegation is the parent and child sessions of capture name's first sub-agent job update, read from the
// capture so a re-capture moves them with it.
func recordedDelegation(name string) (parent, child marotte.SessionID) {
	raw, err := os.ReadFile(filepath.Join(kasCorpusDir, name+".jsonl"))
	if err != nil {
		panic(err)
	}
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		var l struct {
			Dir   string `json:"dir"`
			Frame struct {
				Method string `json:"method"`
				Params struct {
					SessionID marotte.SessionID `json:"sessionId"`
					ID        marotte.SessionID `json:"id"`
					Kind      string            `json:"kind"`
				} `json:"params"`
			} `json:"frame"`
		}
		if json.Unmarshal(line, &l) == nil && l.Dir == "in" && l.Frame.Method == methodKiroJobUpdate && l.Frame.Params.Kind == "subagent" {
			return l.Frame.Params.SessionID, l.Frame.Params.ID
		}
	}
	panic(name + " holds no sub-agent job update")
}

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

// A tangent's history load replays the parent's delegation (subagent_session.jsonl's replayed move names the child),
// and a second session naming a learned child must not take its frames: the child's asks stay on its own chat.
func TestRouter_AReplayedOrConflictingMoveLeavesTheChildsChat(t *testing.T) {
	t.Parallel()
	const tangent marotte.SessionID = "sess_tangent"
	r := newEngineRouter()
	replayed := bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: tangent, JobID: string(recChild), JobKind: "subagent", Replay: true}
	r.route(&replayed, 1)
	if parent, ok := r.childParent(recChild); ok {
		t.Fatalf("a replayed move taught the router the child's chat %q, want nothing learned", parent)
	}
	r.route(&recJobRunning, 1)
	r.route(&replayed, 1)
	live := bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: tangent, JobID: string(recChild), JobKind: "subagent"}
	r.route(&live, 1)
	ask := &bridge.FrameHead{Method: marotte.MethodRequestPermission, SessionID: recChild}
	if got := r.route(ask, 1); got != recParent {
		t.Errorf("the child's ask after another session named it routed to %q, want its chat %q", got, recParent)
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
