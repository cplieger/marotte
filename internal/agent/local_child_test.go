package agent

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/tabs"
)

const (
	localChild   = "sess_child"
	localCreator = "sess_creator"
	localTask    = "Check the build\nthen report back"
)

// localChildHub is a runtime with a tab store and creator chat c1, its tab open and its posture set. c1 holds no session
// of its own, so any session/delete names the child's.
func localChildHub(t *testing.T, opts ...Option) (*Runtime, *testChatStore, *fakeBridge, marotte.TabSubject) {
	t.Helper()
	h, cs, br, tab := closeTabHub(t, opts...)
	t.Cleanup(func() { shutdownHub(t, h) })
	// The boot reconcile's read of runs/, which a session claim waits for.
	h.runs.recorded.set(map[string]string{})
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.SecurityProfile = "read-workspace"
		c.SupervisedMode = true
		c.MessagingOff = true
		return true
	}); err != nil {
		t.Fatalf("Setup: the creator chat: %v", err)
	}
	return h, cs, br, tab
}

// createdLocalChild is the creator's live create_session completion reaching the adopter.
func createdLocalChild(t *testing.T, h *Runtime, session string) {
	t.Helper()
	localChildAdopter{rt: h}.LocalSessionCreated(t.Context(), "c1", session, localTask)
}

// childChat is the chat whose record claims session, failing the test when none does.
func childChat(t *testing.T, h *Runtime, cs *testChatStore, session string) (marotte.ChatID, *marotte.Chat) {
	t.Helper()
	id, _ := h.runs.chatForSession(t.Context(), session)
	if id == "" {
		t.Fatalf("no chat claims %s", session)
	}
	c, ok, err := cs.Lookup(t.Context(), id)
	if err != nil || !ok {
		t.Fatalf("read chat %s: %v, %v", id, ok, err)
	}
	return id, c
}

// chatTab is chatID's open tab, false when it has none.
func chatTab(h *Runtime, chatID marotte.ChatID) (marotte.TabSubject, bool) {
	open, _ := h.tabs.List()
	for _, s := range open {
		if s.Kind == marotte.TabKindChat && s.Ref == string(chatID) {
			return s, true
		}
	}
	return marotte.TabSubject{}, false
}

// childWakeFrames is what the engine lane receives for a local child before its creator's completion: KAS's task
// notify, then the turn it woke, with an ask in it.
func childWakeFrames(t *testing.T, h *Runtime, session string, askID int64) {
	t.Helper()
	src := fakeSourceOf(t, h)
	h.engineFrame(src.current(), runNotif(methodKiroSessionNotify, map[string]any{
		"sessionId": session, "callerSessionId": localCreator, "message": localTask,
		"severity": "warning", "sender": "peer", "notifyId": "notify-task",
	}))
	h.engineFrame(src.current(), withSessionID(t, newTurnStartMsg(), session))
	params, _ := json.Marshal(map[string]any{"sessionId": session, "toolCall": map[string]any{"toolCallId": "t-child"}})
	h.engineFrame(src.current(), &marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: &askID, Params: params})
}

// awaitHoldWaiting waits until a peer hold waits for session's adoption, which it does only after its first miss.
func awaitHoldWaiting(t *testing.T, h *Runtime, session marotte.SessionID) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		h.localChildren.mu.Lock()
		n := len(h.localChildren.waiters[session])
		h.localChildren.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no peer hold waits for %s's adoption", session)
		}
	}
}

// A created session becomes a top-level chat named from its task, on the creator's posture: KAS never closes it with
// its creator, and its child inherits the creator's approvals and policy.
func TestLocalChild_AdoptedAsATopLevelChat(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := localChildHub(t)

	createdLocalChild(t, h, localChild)
	joinInflight(h)

	id, c := childChat(t, h, cs, localChild)
	if id == "c1" {
		t.Fatal("the creator's own chat claims the child's session")
	}
	if c.Name != "Check the build" || c.NameSetByUser {
		t.Errorf("Name = %q (set by user %v), want the task's first line, not the user's", c.Name, c.NameSetByUser)
	}
	if c.SecurityProfile != "read-workspace" || !c.SupervisedMode || !c.MessagingOff {
		t.Errorf("posture = profile %q, supervised %v, messaging off %v; want the creator's", c.SecurityProfile,
			c.SupervisedMode, c.MessagingOff)
	}
	if c.SessionForeign(localChild) {
		t.Error("a child of a session marotte minted is recorded as foreign")
	}
	tab, ok := chatTab(h, id)
	if !ok {
		t.Fatal("the child chat has no tab")
	}
	if tab.Parent != "" {
		t.Errorf("the child's tab hangs under %q, want a top-level tab", tab.Parent)
	}
}

// KAS's child inherits its creator's sandbox pin, so a resumed creator's child is foreign too.
func TestLocalChild_AResumedCreatorsChildIsForeign(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := localChildHub(t)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordForeignSession("sess_creator")
		return true
	}); err != nil {
		t.Fatalf("Setup: resume the creator's session: %v", err)
	}

	createdLocalChild(t, h, localChild)
	joinInflight(h)

	if _, c := childChat(t, h, cs, localChild); !c.SessionForeign(localChild) {
		t.Error("a child of a resumed session is recorded as marotte's own")
	}
}

// The completion and the task notify race: the notify's hold waits for the adoption, so the child's first ask
// reaches its chat instead of being answered cancelled on the engine lane.
func TestLocalChild_HeldAskReachesTheAdoptedChat(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := localChildHub(t)

	childWakeFrames(t, h, localChild, 93)
	awaitHoldWaiting(t, h, localChild)
	createdLocalChild(t, h, localChild)
	// The adopted chat stays resident, so its lane keeps inflight busy: the hand-off is awaited by its effect.
	var id marotte.ChatID
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if id, _ = h.runs.chatForSession(t.Context(), localChild); id != "" && len(h.bus.pendingPerms.idsForChat(id)) > 0 {
			break
		}
	}

	id, _ = childChat(t, h, cs, localChild)
	if r, answered := fakeSourceOf(t, h).lane.responseTo(93); answered {
		t.Errorf("the child's ask was answered on the engine lane (%+v), want it held for the child's chat", r)
	}
	if ids := h.bus.pendingPerms.idsForChat(id); len(ids) != 1 {
		t.Errorf("pending asks for the child's chat = %v, want its one ask", ids)
	}
}

// A hold whose target no chat ever adopts drops after the wait, answering what it held.
func TestLocalChild_UnknownPeerTargetDropsAfterTheWait(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	const wait = 50 * time.Millisecond
	h.localChildren.wait = wait

	start := time.Now()
	peerWakeFrames(t, h, "sess_nobody", 94)
	joinInflight(h)

	if elapsed := time.Since(start); elapsed < wait {
		t.Errorf("the hold dropped after %v, before the %v wait", elapsed, wait)
	}
	if r, ok := fakeSourceOf(t, h).lane.responseTo(94); !ok || !isCancelledOutcome(r.result) {
		t.Errorf("the ask = %+v (answered %v), want answered cancelled after the wait", r, ok)
	}
	if !h.peerHolds.empty() {
		t.Error("the dropped hold stayed open")
	}
}

// At MaxOpenTabs the child still gets its record, so its frames have a chat and History lists it, and the creator
// is told where it went.
func TestLocalChild_TabsFullStillRecordsTheChat(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := localChildHub(t)
	for i := range tabs.MaxOpenTabs - 1 {
		id := marotte.ChatID("c-fill-" + string(rune('a'+i/26)) + string(rune('a'+i%26)))
		seedChat(t, cs, id)
		if _, err := h.Membership().OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: string(id)}, "op-"+string(id)); err != nil {
			t.Fatalf("Setup: open tab %d: %v", i, err)
		}
	}
	since := h.bus.fanout.Position().Head

	createdLocalChild(t, h, localChild)
	joinInflight(h)

	id, _ := childChat(t, h, cs, localChild)
	if _, ok := chatTab(h, id); ok {
		t.Error("the child got a tab past MaxOpenTabs")
	}
	notices := 0
	for _, e := range h.bus.fanout.Snapshot() {
		var frame struct {
			Payload marotte.ErrorPayload `json:"payload"`
			Type    marotte.EventType    `json:"type"`
			ChatID  marotte.ChatID       `json:"chat_id"`
		}
		if e.Offset > since && json.Unmarshal(e.Event.Data, &frame) == nil && frame.Type == marotte.EventError &&
			frame.Payload.Code == marotte.ErrCodeLocalChildNoTab && frame.ChatID == "c1" {
			notices++
		}
	}
	if notices != 1 {
		t.Errorf("local_child_no_tab notices on the creator = %d, want 1", notices)
	}
}

// Closing the creator's tab, as a person, with retention off, leaves the child alone: its tab, its record, its
// resident session and its KAS session.
func TestLocalChild_CreatorCloseLeavesTheChild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeSetting(t, dir, settings.KeyChatRetentionDays, 0)
	h, cs, br, creatorTab := localChildHub(t, WithConfigDir(dir))
	createdLocalChild(t, h, localChild)
	joinInflight(h)
	child, _ := childChat(t, h, cs, localChild)
	sb, err := h.coord.openReleased(t.Context(), child, "")
	if err != nil {
		t.Fatalf("Setup: open the child chat: %v", err)
	}

	if code := postCloseTab(t, h, creatorTab); code != 200 {
		t.Fatalf("close_tab answered %d", code)
	}
	// The child's resident lane keeps inflight busy, so the teardown is awaited by its effect.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, ok, _ := cs.Lookup(t.Context(), "c1"); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Setup: retention off left the closed creator's record, so the close did not run its teardown")
		}
	}
	if _, ok := chatTab(h, child); !ok {
		t.Error("the creator's close closed the child's tab")
	}
	if _, ok, _ := cs.Lookup(t.Context(), child); !ok {
		t.Error("the creator's close deleted the child's chat")
	}
	if !sb.session().Open() {
		t.Error("the creator's close closed the child's session")
	}
	if slices.Contains(br.callLog(), marotte.MethodSessionDelete) {
		t.Errorf("calls = %v: the creator's close sent session/delete, and only the child holds a session", br.callLog())
	}
}

// claimCreatorSession records localCreator on the creator chat, the session KAS's link record names as the child's
// parent.
func claimCreatorSession(t *testing.T, cs *testChatStore) {
	t.Helper()
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession(localCreator)
		return true
	}); err != nil {
		t.Fatalf("Setup: the creator's session: %v", err)
	}
}

// listedRow is a session/list row as KAS's listSessions builder writes it, parent "" giving the record no link.
func listedRow(session, title, parent string, kiro map[string]any) map[string]any {
	meta := map[string]any{"status": "idle", "sessionRelationships": map[string]any{}}
	if parent != "" {
		meta["sessionRelationships"] = map[string]any{"parent": parent}
	}
	maps.Copy(meta, kiro)
	return map[string]any{"sessionId": session, "cwd": "/tmp/work", "title": title, "_meta": map[string]any{"kiro": meta}}
}

// listRows sets the engine's session/list answer to rows.
func listRows(t *testing.T, br *fakeBridge, rows ...map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"sessions": rows})
	if err != nil {
		t.Fatal(err)
	}
	br.setCallResult(marotte.MethodSessionList, raw)
}

// awaitHeldAsk waits until session's chat holds a pending ask, the effect of a hold's hand-off to a resident lane, and
// answers the chat ("" when none came).
func awaitHeldAsk(t *testing.T, h *Runtime, session string) marotte.ChatID {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if id, _ := h.runs.chatForSession(t.Context(), session); id != "" && len(h.bus.pendingPerms.idsForChat(id)) > 0 {
			return id
		}
	}
	return ""
}

const recordTitle = "Run the build and report back"

// The engine ended between KAS's link write and the creator's completion, so only the link record names the child's
// creator: the wake that reaches the child adopts it from the record, and its ask reaches its chat.
func TestLocalChild_RecordAdoptsAChildWhoseCompletionWasLost(t *testing.T) {
	t.Parallel()
	h, cs, br, _ := localChildHub(t)
	claimCreatorSession(t, cs)
	h.localChildren.wait = time.Millisecond
	listRows(t, br, listedRow(localCreator, "Creator", "", nil), listedRow(localChild, recordTitle, localCreator, nil))

	childWakeFrames(t, h, localChild, 95)

	id := awaitHeldAsk(t, h, localChild)
	if id == "" {
		t.Fatal("no chat holds the child's ask")
	}
	if r, answered := fakeSourceOf(t, h).lane.responseTo(95); answered {
		t.Errorf("the child's ask was answered on the engine lane (%+v), want it held for the child's chat", r)
	}
	_, c := childChat(t, h, cs, localChild)
	if c.Name != recordTitle || c.NameSetByUser {
		t.Errorf("Name = %q (set by user %v), want KAS's title for the child", c.Name, c.NameSetByUser)
	}
	if !c.SupervisedMode || c.SecurityProfile != "read-workspace" {
		t.Errorf("posture = supervised %v, profile %q; want the creator's", c.SupervisedMode, c.SecurityProfile)
	}
	if tab, ok := chatTab(h, id); !ok || tab.Parent != "" {
		t.Errorf("the child's tab = %+v (open %v), want a top-level tab", tab, ok)
	}
}

// recordDrops wakes session and checks the wake dropped: its ask answered cancelled on the engine lane, no chat
// claiming session, the hold closed.
func recordDrops(t *testing.T, h *Runtime, session string, askID int64) {
	t.Helper()
	childWakeFrames(t, h, session, askID)
	// Polled, not joinInflight: an adoption this test refuses would keep a resident lane on inflight.
	var r fakeResponse
	var ok bool
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if r, ok = fakeSourceOf(t, h).lane.responseTo(askID); ok && h.peerHolds.empty() {
			break
		}
	}
	if !ok || !isCancelledOutcome(r.result) {
		t.Errorf("the ask = %+v (answered %v), want answered cancelled", r, ok)
	}
	if id, _ := h.runs.chatForSession(t.Context(), session); id != "" {
		t.Errorf("chat %s claims %s, want none", id, session)
	}
	if !h.peerHolds.empty() {
		t.Error("the dropped hold stayed open")
	}
}

// A session whose record names no creator a chat claims is not a chat's child: a TUI session, a session another chat
// messaged, a child whose creator chat was deleted. The notify's callerSessionId names a claimed chat each time, and
// it alone adopts nothing.
func TestLocalChild_RecordWithoutAClaimedParentDrops(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		rows []map[string]any
	}{
		{"a row with no link", []map[string]any{listedRow(localChild, recordTitle, "", nil)}},
		{"a creator no chat claims", []map[string]any{listedRow(localChild, recordTitle, "sess_tui", nil), listedRow("sess_tui", "TUI", "", nil)}},
		{"a creator that is gone", []map[string]any{listedRow(localChild, recordTitle, "sess_deleted", nil)}},
		{"no row for the session", []map[string]any{listedRow(localCreator, "Creator", "", nil)}},
		{"an unsafe session id up the chain", []map[string]any{
			listedRow(localChild, recordTitle, "../sess_mid", nil), listedRow("../sess_mid", "Middle", localCreator, nil),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, cs, br, _ := localChildHub(t)
			claimCreatorSession(t, cs)
			h.localChildren.wait = time.Millisecond
			listRows(t, br, tc.rows...)
			recordDrops(t, h, localChild, 96)
		})
	}
}

// A grandchild whose own creator no chat claims is adopted with that creator, top-down, under the chat that claims
// the first creator up the chain; a cycle or a chain past maxRecordHops adopts nothing.
func TestLocalChild_RecordAdoptsTheChainTopDown(t *testing.T) {
	t.Parallel()
	t.Run("a grandchild", func(t *testing.T) {
		t.Parallel()
		h, cs, br, _ := localChildHub(t)
		claimCreatorSession(t, cs)
		h.localChildren.wait = time.Millisecond
		listRows(t, br, listedRow("sess_grand", "Grandchild task", "sess_mid", nil),
			listedRow("sess_mid", "Middle task", localCreator, nil))

		childWakeFrames(t, h, "sess_grand", 97)

		if awaitHeldAsk(t, h, "sess_grand") == "" {
			t.Fatal("no chat holds the grandchild's ask")
		}
		_, mid := childChat(t, h, cs, "sess_mid")
		_, grand := childChat(t, h, cs, "sess_grand")
		if mid.Name != "Middle task" || grand.Name != "Grandchild task" {
			t.Errorf("names = %q, %q; want each row's title", mid.Name, grand.Name)
		}
		if !mid.SupervisedMode || !grand.SupervisedMode {
			t.Errorf("supervised = %v, %v; want the creator's posture down the chain", mid.SupervisedMode, grand.SupervisedMode)
		}
	})
	t.Run("a cycle", func(t *testing.T) {
		t.Parallel()
		h, cs, br, _ := localChildHub(t)
		claimCreatorSession(t, cs)
		h.localChildren.wait = time.Millisecond
		listRows(t, br, listedRow(localChild, recordTitle, "sess_loop", nil), listedRow("sess_loop", "Loop", localChild, nil))
		recordDrops(t, h, localChild, 98)
	})
	t.Run("a chain past the hop bound", func(t *testing.T) {
		t.Parallel()
		h, cs, br, _ := localChildHub(t)
		claimCreatorSession(t, cs)
		h.localChildren.wait = time.Millisecond
		var rows []map[string]any
		parent := localCreator
		for i := range maxRecordHops + 1 {
			id := "sess_hop" + string(rune('a'+i))
			rows = append(rows, listedRow(id, "Hop", parent, nil))
			parent = id
		}
		listRows(t, br, rows...)
		recordDrops(t, h, parent, 99)
		if id, _ := h.runs.chatForSession(t.Context(), "sess_hopa"); id != "" {
			t.Errorf("chat %s claims the chain's first session, want nothing adopted", id)
		}
	})
}

// A workflow step's session and a sub-agent session belong to their run and their chat's log: a record naming a
// claimed creator still adopts neither, so no session sits on two owners.
func TestLocalChild_RecordNeverAdoptsAStepOrSubagentRow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kiro map[string]any
		name string
	}{
		{name: "a sub-agent session", kiro: map[string]any{"serverSession": map[string]any{"role": jobKindSubagent}}},
		{name: "a workflow step", kiro: map[string]any{"workflow": map[string]any{"workflowId": "wf_1", "nodeId": "n"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, cs, br, _ := localChildHub(t)
			claimCreatorSession(t, cs)
			h.localChildren.wait = time.Millisecond
			listRows(t, br, listedRow(localChild, recordTitle, localCreator, tc.kiro))
			recordDrops(t, h, localChild, 100)
		})
	}
}

// A completion that arrives after the record path adopted the child finds the session claimed and makes no second chat.
func TestLocalChild_LateCompletionResolvesToTheRecordChat(t *testing.T) {
	t.Parallel()
	h, cs, br, _ := localChildHub(t)
	claimCreatorSession(t, cs)
	h.localChildren.wait = time.Millisecond
	listRows(t, br, listedRow(localChild, recordTitle, localCreator, nil))
	childWakeFrames(t, h, localChild, 101)
	first := awaitHeldAsk(t, h, localChild)
	if first == "" {
		t.Fatal("Setup: the record path adopted no chat")
	}

	// The completion's adoption, run where its goroutine would run it.
	h.adoptLocalChild(t.Context(), "c1", localChild, localChildName(localTask))

	headers, err := cs.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var claimants []marotte.ChatID
	for _, hd := range headers {
		c, ok, _ := cs.Lookup(t.Context(), marotte.ChatID(hd.ID))
		if ok && slices.Contains(c.SessionChain(), localChild) {
			claimants = append(claimants, marotte.ChatID(hd.ID))
		}
	}
	if !slices.Equal(claimants, []marotte.ChatID{first}) {
		t.Errorf("chats claiming the child = %v, want only the record path's %s", claimants, first)
	}
}
