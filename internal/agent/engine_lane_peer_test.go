package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/secretstore"
	"github.com/cplieger/marotte/internal/testsupport"
)

const peerTarget = "sess_owned"

// peerNotifyTo is KAS's notify for another chat's send_message to target.
func peerNotifyTo(target string) *marotte.RPCResponse {
	return runNotif(methodKiroSessionNotify, map[string]any{
		"sessionId": target, "callerSessionId": "sess_sender", "message": "the schema moved",
		"severity": "info", "sender": "peer", "notifyId": "notify-p1", "deliveryCount": 1,
	})
}

// peerWakeFrames is what the engine lane receives for a peer message to target's closed chat: the notify, then the
// turn KAS woke, with an ask in it.
func peerWakeFrames(t *testing.T, h *Runtime, target string, askID int64) {
	t.Helper()
	src := fakeSourceOf(t, h)
	h.engineFrame(src.current(), peerNotifyTo(target))
	h.engineFrame(src.current(), withSessionID(t, newTurnStartMsg(), target))
	h.engineFrame(src.current(), withSessionID(t, newChunkMsg("Picking it up."), target))
	params, _ := json.Marshal(map[string]any{"sessionId": target, "toolCall": map[string]any{"toolCallId": "t-peer"}})
	h.engineFrame(src.current(), &marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: &askID, Params: params})
}

// A peer message to a chat with no resident session makes that chat resident on its own session and hands it the
// notify and the woken turn's frames, so the turn is the chat's and its ask waits for the reader.
func TestEngineLane_APeerMessageMakesItsClosedChatResident(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession(peerTarget)
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}

	peerWakeFrames(t, h, peerTarget, 91)
	// The ask waits for the reader on a tracked goroutine, so the hand-off is awaited by its effect.
	deadline := time.Now().Add(5 * time.Second)
	for len(h.bus.pendingPerms.idsForChat("c1")) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	if opts := br.lastSessionOpts(); opts == nil || opts.SessionID != peerTarget || opts.Role != marotte.SessionRoleChat {
		t.Fatalf("the door was %+v, want the chat's own session loaded through its chat", opts)
	}
	if sb := h.bridge.mgr.get("c1"); sb == nil || !sb.session().Open() {
		t.Fatal("the messaged chat was not made resident")
	}
	var rows int
	for _, e := range logOf(t, cs, "c1") {
		if e.Kind == marotte.EntryKindSteer && strings.Contains(string(e.Payload), `"origin":"peer"`) {
			rows++
		}
	}
	if rows != 1 {
		t.Errorf("the chat's log holds %d peer message rows, want the notify's one", rows)
	}
	if _, ok := h.coord.turns.lookup("c1"); !ok {
		t.Error("the woken turn's frames minted no lifecycle for the chat")
	}
	if _, answered := fakeSourceOf(t, h).lane.responseTo(91); answered {
		t.Error("the woken turn's ask was answered on the engine lane, want it held for the chat")
	}
	if ids := h.bus.pendingPerms.idsForChat("c1"); len(ids) != 1 {
		t.Errorf("pending asks for the chat = %v, want the woken turn's one", ids)
	}
}

// A peer message to a session no chat records is dropped: its turn's ask is answered cancelled on the engine lane,
// and no chat opens.
func TestEngineLane_APeerMessageToAnUnknownSessionAnswersItsAsks(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	h.localChildren.wait = time.Millisecond

	peerWakeFrames(t, h, "sess_nobody", 92)
	joinInflight(h)

	if r, ok := fakeSourceOf(t, h).lane.responseTo(92); !ok || !isCancelledOutcome(r.result) {
		t.Errorf("the ask = %+v (answered %v), want answered cancelled on the engine lane", r, ok)
	}
	if opts := br.lastSessionOpts(); opts != nil {
		t.Errorf("a session door opened (%+v) for a session no chat records", opts)
	}
	if !h.peerHolds.empty() {
		t.Error("the dropped message left its hold open")
	}
}

// endedEngine is the handle of an engine generation that has ended, recording what is answered on it.
type endedEngine struct {
	*fakeEngine
	gen      uint64
	mu       sync.Mutex
	answered map[int64]fakeResponse
}

func (e *endedEngine) Generation() uint64 { return e.gen }

func (e *endedEngine) Respond(_ context.Context, id int64, result any, err error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.answered == nil {
		e.answered = map[int64]fakeResponse{}
	}
	e.answered[id] = fakeResponse{result: result, err: err}
	return nil
}

func (e *endedEngine) responseTo(id int64) (fakeResponse, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.answered[id]
	return r, ok
}

// A request an ended engine generation sent for a session a peer hold covers is answered on that engine, never by
// the chat the hold makes resident on the next generation: its secret write cannot replace the live generation's
// credential, and its ask cannot settle a request of the chat's session.
func TestEngineLane_APeerHoldAnswersAnEndedGenerationsRequestsOnItsEngine(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t, WithConfigDir(t.TempDir()), WithStore(testsupport.SetupDB(t, secretstore.Part)))
	t.Cleanup(func() { shutdownHub(t, h) })
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession(peerTarget)
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}
	src := fakeSourceOf(t, h)
	live := src.current()
	before := len(src.lane.answeredIDs())
	h.engineFrame(live, secretRequest(t, 1, methodKiroSecretStore, map[string]string{"key": probeKey, "value": "grant"}))
	awaitAnswers(t, src, before, 1)
	ended := &endedEngine{fakeEngine: live, gen: live.Generation() - 1}

	h.engineFrame(live, peerNotifyTo(peerTarget))
	h.engineFrame(ended, secretRequest(t, 2, methodKiroSecretStore,
		map[string]string{"sessionId": peerTarget, "key": probeKey, "value": "stale"}))
	askID := int64(3)
	params, _ := json.Marshal(map[string]any{"sessionId": peerTarget, "toolCall": map[string]any{"toolCallId": "t-ended"}})
	h.engineFrame(ended, &marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: &askID, Params: params})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, stored := ended.responseTo(2)
		_, asked := ended.responseTo(3)
		if stored && asked {
			break
		}
		time.Sleep(time.Millisecond)
	}

	if r, ok := ended.responseTo(2); !ok || r.err == nil {
		t.Errorf("the ended generation's secret write = %+v (answered on its engine %v), want refused there", r, ok)
	}
	if r, ok := ended.responseTo(3); !ok || !isCancelledOutcome(r.result) {
		t.Errorf("the ended generation's ask = %+v (answered on its engine %v), want cancelled there", r, ok)
	}
	for _, id := range []int64{2, 3} {
		if _, ok := src.lane.responseTo(id); ok {
			t.Errorf("request %d of the ended generation was answered on the live engine's connection", id)
		}
	}
	if ids := h.bus.pendingPerms.idsForChat("c1"); len(ids) != 0 {
		t.Errorf("pending asks for the chat = %v, want none: the ask was another engine's", ids)
	}
	before = len(src.lane.answeredIDs())
	h.engineFrame(live, secretRequest(t, 4, methodKiroSecretGet, map[string]string{"key": probeKey}))
	awaitAnswers(t, src, before, 4)
	if v := gotSecret(t, src, 4); v == nil || *v != "grant" {
		t.Errorf("the live generation's credential = %v, want %q", v, "grant")
	}
}

// A turn_end an ended engine generation sent for a session a peer hold covers never reaches the chat the hold makes
// resident on the next generation: it would close the turn that generation opened.
func TestEngineLane_APeerHoldDropsAnEndedGenerationsTurnEnd(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession(peerTarget)
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}
	src := fakeSourceOf(t, h)
	live := src.current()
	ended := &endedEngine{fakeEngine: live, gen: live.Generation() - 1}

	h.engineFrame(live, peerNotifyTo(peerTarget))
	h.engineFrame(live, withSessionID(t, newTurnStartMsg(), peerTarget))
	h.engineFrame(live, withSessionID(t, newChunkMsg("Picking it up."), peerTarget))
	h.engineFrame(ended, withSessionID(t, newTurnEndMsg("end_turn"), peerTarget))
	awaitHoldSettled(t, h, peerTarget)

	if _, open := h.coord.OwnTurn("c1"); !open {
		t.Error("the live generation's woken turn is not open, want it left to its own generation's close")
	}
	var woken string
	closed := map[string]bool{}
	for _, e := range logOf(t, cs, "c1") {
		switch {
		case e.Kind == marotte.EntryKindTurnOpen && strings.Contains(string(e.Payload), `"source":"wire_turn_start"`):
			woken = e.ID
		case e.Kind == marotte.EntryKindTurnClose:
			closed[strings.TrimSuffix(e.ID, ":close")] = true
		}
	}
	if woken == "" || closed[woken] {
		t.Errorf("the woken turn %q is closed in the chat's log, want it open: the end was an ended generation's", woken)
	}
}

// awaitHoldSettled waits until session's hold has handed every frame it kept to the resident chat: the chat's lane
// stays in the in-flight group while it is resident, so joinInflight would not return.
func awaitHoldSettled(t *testing.T, h *Runtime, session marotte.SessionID) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.peerHolds.mu.Lock()
		hold := h.peerHolds.by[session]
		settled := hold != nil && hold.chat != ""
		h.peerHolds.mu.Unlock()
		if settled {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the hold for %s never handed its frames to the chat", session)
}

// peerChatReattached settles a peer hold for c1 on the first engine, crashes it, and reopens c1 on the same session
// on the next engine. It returns the first engine and the second engine's session of c1.
func peerChatReattached(t *testing.T) (h *Runtime, first *fakeEngine, again *fakeBridge) {
	t.Helper()
	h, cs, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession(peerTarget)
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}
	src := fakeSourceOf(t, h)
	src.setFactory(func() engineSession { return newFakeBridge() })
	first = src.current()
	h.engineFrame(first, peerNotifyTo(peerTarget))
	awaitHoldSettled(t, h, peerTarget)
	crash(t, h)
	waitGenerations(t, src, 2)
	waitReady(t, h.engine, 2)
	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("Setup: reopening the chat on the next engine: %v", err)
	}
	if got := sb.SessionID(); got != peerTarget {
		t.Fatalf("Setup: the chat reopened on %s, want %s", got, peerTarget)
	}
	return h, first, fakeOf(sb)
}

// A turn_end the first engine queued for a session its settled peer hold covers never closes the turn the chat's
// next attachment, on the next engine, opened on that session.
func TestEngineLane_ASettledPeerHoldDropsTheFirstEnginesEndAfterTheChatReattaches(t *testing.T) {
	t.Parallel()
	h, first, again := peerChatReattached(t)
	again.deliver(withSessionID(t, newTurnStartMsg(), peerTarget))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, open := h.coord.OwnTurn("c1"); open {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, open := h.coord.OwnTurn("c1"); !open {
		t.Fatal("Setup: the next engine's turn never opened")
	}

	h.engineFrame(first, withSessionID(t, newTurnEndMsg("end_turn"), peerTarget))

	if _, open := h.coord.OwnTurn("c1"); !open {
		t.Error("the next engine's turn was closed by the first engine's queued turn_end")
	}
}

// A frame the next engine sent on its engine lane for a session a settled peer hold covers reaches the chat once
// the chat is attached on that engine, never dropped as the first engine's.
func TestEngineLane_ASettledPeerHoldDeliversTheNextEnginesFrameToTheChat(t *testing.T) {
	t.Parallel()
	h, _, _ := peerChatReattached(t)

	h.engineFrame(fakeSourceOf(t, h).current(), withSessionID(t, newTurnStartMsg(), peerTarget))

	if _, open := h.coord.OwnTurn("c1"); !open {
		t.Error("the next engine's turn_start never reached the chat attached on that engine")
	}
}

// A step's request held while its run's host became resident is answered on the engine it came from when the host
// is resident on another engine generation: the host's answer would settle a request of the host's numbering.
func TestEngineLane_AHeldStepRequestFromAnEndedEngineIsAnsweredOnIt(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	leaseOnChat(t, h, "wf_1")
	br.setCallResult(methodKiroWorkflowInspect, inspectPaused(t, "wf_1", ""))
	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("Setup: resuming the run: %v", err)
	}
	h.router.seedSteps("wf_1", []string{"sess_step"})
	live := fakeSourceOf(t, h).current()
	ended := &endedEngine{fakeEngine: live, gen: live.Generation() - 1}

	askID := int64(7)
	params, _ := json.Marshal(map[string]any{"sessionId": "sess_step", "toolCall": map[string]any{"toolCallId": "t-step"}})
	h.engineFrame(ended, &marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: &askID, Params: params})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := ended.responseTo(askID); ok {
			break
		}
		time.Sleep(time.Millisecond)
	}

	if r, ok := ended.responseTo(askID); !ok || !isCancelledOutcome(r.result) {
		t.Errorf("the ended engine's step ask = %+v (answered on its engine %v), want cancelled there", r, ok)
	}
	if ids := h.bus.pendingPerms.idsForChat(runChatOf("wf_1")); len(ids) != 0 {
		t.Errorf("pending asks for the run's host = %v, want none: the ask was another engine's", ids)
	}
}
