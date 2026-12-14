package agent

import (
	"slices"
	"strconv"
	"testing"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

func listIDs(t *testing.T, evts []marotte.ServerEvent) []int64 {
	t.Helper()
	ids := make([]int64, 0, len(evts))
	for _, evt := range evts {
		p, ok := evt.Payload.(marotte.PermissionNeededPayload)
		if !ok {
			t.Fatalf("replayed event carries payload %T, want marotte.PermissionNeededPayload", evt.Payload)
		}
		ids = append(ids, int64(p.RequestID))
	}
	return ids
}

// titlesOf reads each replayed permission card's title, the tests' handle on which ask it is.
func titlesOf(t *testing.T, evts []marotte.ServerEvent) []string {
	t.Helper()
	out := make([]string, 0, len(evts))
	for _, evt := range evts {
		p, ok := evt.Payload.(marotte.PermissionNeededPayload)
		if !ok {
			t.Fatalf("replayed event carries payload %T, want marotte.PermissionNeededPayload", evt.Payload)
		}
		out = append(out, p.Title)
	}
	return out
}

// TestPendingPermsTracker_List_OrdersByAskOrder pins replay in the order the asks arrived, whatever
// their ACP ids, each under an ascending ask id.
func TestPendingPermsTracker_List_OrdersByAskOrder(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	for _, acpID := range []int64{7, 2, 9, 1, 5} {
		tracker.add(acpID, "", marotte.NewEvent(marotte.EventPermissionNeeded, "chat-1",
			marotte.PermissionNeededPayload{Title: "acp " + strconv.FormatInt(acpID, 10)}), nil)
	}

	want := []string{"acp 7", "acp 2", "acp 9", "acp 1", "acp 5"}
	// Per-pass subtests, so one unlucky pass reports without hiding the rest.
	for pass := range 8 {
		t.Run("pass_"+strconv.Itoa(pass), func(t *testing.T) {
			got := tracker.list("")
			if titles := titlesOf(t, got); !slices.Equal(titles, want) {
				t.Errorf("List order = %v, want %v", titles, want)
			}
			if ids := listIDs(t, got); !slices.IsSorted(ids) {
				t.Errorf("List ask ids = %v, want ascending", ids)
			}
		})
	}
}

// TestPendingPermsTracker_List_OrdersAcrossKinds pins the queue's order across kinds.
func TestPendingPermsTracker_List_OrdersAcrossKinds(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	kinds := []marotte.EventType{marotte.EventElicitationNeeded, marotte.EventUserInputNeeded, marotte.EventPermissionNeeded}
	for i, kind := range kinds {
		tracker.add(int64(30-i), "", marotte.NewEvent(kind, "chat-1", marotte.PermissionNeededPayload{}), nil)
	}

	got := tracker.list("chat-1")
	// Fatal: the subtests below index got.
	if len(got) != len(kinds) {
		t.Fatalf("List returned %d events, want %d", len(got), len(kinds))
	}
	for i, kind := range kinds {
		t.Run(string(kind), func(t *testing.T) {
			if got[i].Type != kind {
				t.Errorf("ask %d replayed as %q, want %q", i, got[i].Type, kind)
			}
		})
	}
}

// TestPendingPermsTracker_List_FiltersByChatAndStaysOrdered pins that filtering never re-sorts.
func TestPendingPermsTracker_List_FiltersByChatAndStaysOrdered(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	for _, a := range []struct {
		chat  marotte.ChatID
		title string
	}{{"chat-1", "a"}, {"chat-2", "b"}, {"chat-1", "c"}, {"chat-2", "d"}, {"chat-1", "e"}} {
		tracker.add(1, "", marotte.NewEvent(marotte.EventPermissionNeeded, a.chat,
			marotte.PermissionNeededPayload{Title: a.title}), nil)
	}

	for chatID, want := range map[marotte.ChatID][]string{
		"chat-1": {"a", "c", "e"},
		"chat-2": {"b", "d"},
	} {
		t.Run(string(chatID), func(t *testing.T) {
			if got := titlesOf(t, tracker.list(chatID)); !slices.Equal(got, want) {
				t.Errorf("List(%q) order = %v, want %v", chatID, got, want)
			}
		})
	}
}

// A Stop's cancel lists the chat's own unclaimed asks of every kind, in ask order; ScopeChatAndRuns adds its runs'
// step asks. Another chat's ask and a claimed one are never listed.
func TestPendingPermsTracker_AskRefs_ListsTheScopesUnclaimedAsksInAskOrder(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	add := func(chatID marotte.ChatID, typ marotte.EventType, payload any) int64 {
		return requestIDOf(t, tracker.add(0, "", marotte.NewEvent(typ, chatID, payload), nil))
	}
	elicitation := add("chat-1", marotte.EventElicitationNeeded, marotte.ElicitationNeededPayload{})
	permission := add("chat-1", marotte.EventPermissionNeeded, marotte.PermissionNeededPayload{})
	step := add("chat-1", marotte.EventUserInputNeeded, marotte.UserInputNeededPayload{RunID: "wf-1"})
	add("chat-2", marotte.EventElicitationNeeded, marotte.ElicitationNeededPayload{})
	claimed := add("chat-1", marotte.EventUserInputNeeded, marotte.UserInputNeededPayload{})
	if _, ok := tracker.takeIfPresent("chat-1", claimed, marotte.DecisionKindUserInput); !ok {
		t.Fatal("Setup: the take lost on a fresh ask")
	}

	for name, tc := range map[string]struct {
		scope command.CancelScope
		want  []askRef
	}{
		"chat session": {scope: command.ScopeChatSession, want: []askRef{
			{kind: marotte.DecisionKindElicitation, id: elicitation},
			{kind: marotte.DecisionKindPermission, id: permission},
		}},
		"chat and runs": {scope: command.ScopeChatAndRuns, want: []askRef{
			{kind: marotte.DecisionKindElicitation, id: elicitation},
			{kind: marotte.DecisionKindPermission, id: permission},
			{kind: marotte.DecisionKindUserInput, id: step},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tracker.askRefs("chat-1", tc.scope); !slices.Equal(got, tc.want) {
				t.Errorf("askRefs = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// An empty chat id is not a wildcard.
func TestPendingPermsTracker_AskRefs_EmptyChatIDListsNothing(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	for _, id := range []int64{1, 2} {
		tracker.add(id, "", marotte.NewEvent(marotte.EventElicitationNeeded, "chat-1",
			marotte.ElicitationNeededPayload{}), nil)
	}

	if got := tracker.askRefs("", command.ScopeChatAndRuns); len(got) != 0 {
		t.Errorf("askRefs(\"\") = %+v, want none", got)
	}
}

// TestPendingPermsTracker_ReusedACPIDsAreSeparateAsks pins identity by ask id, never by ACP id:
// every engine generation mints ACP ids from zero, so an old generation's session and its successor's
// send the same one. Each stays listed, answerable and retired by its own origin.
func TestPendingPermsTracker_ReusedACPIDsAreSeparateAsks(t *testing.T) {
	t.Parallel()
	const reused = int64(7)
	for _, tc := range []struct {
		name              string
		oldChat, succChat marotte.ChatID
		oldKind, succKind marotte.EventType
	}{
		{"successor, same kind", "chat-1", "chat-1", marotte.EventPermissionNeeded, marotte.EventPermissionNeeded},
		{"successor, other kind", "chat-1", "chat-1", marotte.EventPermissionNeeded, marotte.EventElicitationNeeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracker := newPendingPermsTracker()
			old, succ := newFakeBridge(), newFakeBridge()
			oldID := requestIDOf(t, tracker.add(reused, "", marotte.NewEvent(tc.oldKind, tc.oldChat, marotte.PermissionNeededPayload{}), old))
			succID := requestIDOf(t, tracker.add(reused, "", marotte.NewEvent(tc.succKind, tc.succChat, marotte.PermissionNeededPayload{}), succ))
			if oldID == succID {
				t.Fatalf("two asks sent as ACP id %d share ask id %d", reused, oldID)
			}
			if got := len(tracker.list("")); got != 2 {
				t.Fatalf("List holds %d asks, want both", got)
			}
			ended := tracker.endOrigin(old)
			if len(ended) != 1 || ended[0].id != oldID || ended[0].evt.Type != tc.oldKind {
				t.Errorf("EndOrigin(old) = %+v, want only the old session's ask %d", ended, oldID)
			}
			succKind, _ := marotte.DecisionKindForEvent(tc.succKind)
			ask, ok := tracker.takeIfPresent(tc.succChat, succID, succKind)
			if !ok {
				t.Fatalf("the successor's ask %d is no longer answerable after the old session ended", succID)
			}
			if ask.origin != acpResponder(succ) || ask.acpID != reused || ask.evt.Type != tc.succKind {
				t.Errorf("claim = {origin %p, acp %d, %q}, want the successor's {%p, %d, %q}",
					ask.origin, ask.acpID, ask.evt.Type, succ, reused, tc.succKind)
			}
		})
	}
}

// The unattended floor claims by session and ACP id: a successor's ask under the old session's id is
// not the floor's to answer.
func TestPendingPermsTracker_TakeOnOrigin_ClaimsOnlyThatSessionsAsk(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	old, succ := newFakeBridge(), newFakeBridge()
	oldID := requestIDOf(t, tracker.add(7, "", marotte.NewEvent(marotte.EventPermissionNeeded, "run:wf_1",
		marotte.PermissionNeededPayload{}), old))
	succID := requestIDOf(t, tracker.add(7, "", marotte.NewEvent(marotte.EventPermissionNeeded, "run:wf_1",
		marotte.PermissionNeededPayload{}), succ))

	id, ask, ok := tracker.takeOnOrigin(succ, 7)
	if !ok || id != succID || ask.origin != acpResponder(succ) {
		t.Fatalf("TakeOnOrigin(successor, 7) = (%d, origin %p, %t), want the successor's ask %d", id, ask.origin, ok, succID)
	}
	if got := listIDs(t, tracker.list("")); !slices.Equal(got, []int64{oldID}) {
		t.Errorf("asks pending = %v, want the old session's [%d] untouched", got, oldID)
	}
	if _, _, ok := tracker.takeOnOrigin(succ, 7); ok {
		t.Error("TakeOnOrigin claimed the successor's ask twice")
	}
}

// A claim naming the wrong chat resolves nothing.
func TestPendingPermsTracker_TakeIfPresent_RefusesAnotherChatsAsk(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	id := requestIDOf(t, tracker.add(7, "", marotte.NewEvent(marotte.EventPermissionNeeded, "chat-3",
		marotte.PermissionNeededPayload{}), nil))
	if _, ok := tracker.takeIfPresent("chat-4", id, marotte.DecisionKindPermission); ok {
		t.Errorf("TakeIfPresent(\"chat-4\", %d) succeeded against chat-3's ask", id)
	}
	if _, _, offered := tracker.takePermissionOption("chat-4", id, ""); offered {
		t.Errorf("TakePermissionOption(\"chat-4\", %d) succeeded against chat-3's ask", id)
	}
}

// A user-input or elicitation answer naming a permission ask's id claims nothing: its result
// would reach session/request_permission past the advertised-option check.
func TestPendingPermsTracker_TakeIfPresent_RefusesAnotherKindsAsk(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	id := requestIDOf(t, tracker.add(7, "", marotte.NewEvent(marotte.EventPermissionNeeded, "chat-3",
		marotte.PermissionNeededPayload{Options: []marotte.PermissionOption{{OptionID: "allow_once"}}}), nil))
	for _, kind := range []marotte.DecisionKind{marotte.DecisionKindUserInput, marotte.DecisionKindElicitation} {
		if _, ok := tracker.takeIfPresent("chat-3", id, kind); ok {
			t.Errorf("TakeIfPresent(%q) claimed a permission ask", kind)
		}
	}
	if _, _, offered := tracker.takePermissionOption("chat-3", id, "allow_once"); !offered {
		t.Error("the permission ask was not left pending for its own answer")
	}
}

// The elicitation answer is validated against the ask's schema before the claim, so the read
// must leave the ask claimable and must not hand back another kind's or a claimed ask.
func TestPendingElicitation_ReadsWithoutClaiming(t *testing.T) {
	t.Parallel()
	b := &bus{pendingPerms: newPendingPermsTracker()}
	schema := &marotte.ElicitationRequestSchema{Properties: map[string]marotte.ElicitationPropertySchema{"branch": {Type: "string"}}}
	elicit := requestIDOf(t, b.pendingPerms.add(1, "", marotte.NewEvent(marotte.EventElicitationNeeded, "chat-1",
		marotte.ElicitationNeededPayload{Mode: "form", RequestedSchema: schema}), nil))
	perm := requestIDOf(t, b.pendingPerms.add(2, "", marotte.NewEvent(marotte.EventPermissionNeeded, "chat-1",
		marotte.PermissionNeededPayload{}), nil))
	claimed := requestIDOf(t, b.pendingPerms.add(3, "", marotte.NewEvent(marotte.EventElicitationNeeded, "chat-1",
		marotte.ElicitationNeededPayload{Mode: "form"}), nil))
	if _, ok := b.pendingPerms.takeIfPresent("chat-1", claimed, marotte.DecisionKindElicitation); !ok {
		t.Fatal("setup: could not claim the third ask")
	}

	got, ok := b.PendingElicitation("chat-1", elicit)
	if !ok || got.RequestedSchema == nil || got.RequestedSchema.Properties["branch"].Type != "string" {
		t.Errorf("PendingElicitation(elicitation) = %+v, %v, want the ask with its schema", got, ok)
	}
	if _, ok := b.PendingElicitation("chat-2", elicit); ok {
		t.Error("PendingElicitation returned another chat's ask")
	}
	if _, ok := b.pendingPerms.takeIfPresent("chat-1", elicit, marotte.DecisionKindElicitation); !ok {
		t.Error("the read claimed the ask: TakePendingPerm on it failed")
	}
	if _, ok := b.PendingElicitation("chat-1", perm); ok {
		t.Error("PendingElicitation returned a permission ask")
	}
	if _, ok := b.PendingElicitation("chat-1", claimed); ok {
		t.Error("PendingElicitation returned a claimed ask")
	}
}

// requestIDOf reads a card's request id whatever its kind.
func requestIDOf(t *testing.T, evt marotte.ServerEvent) int64 {
	t.Helper()
	switch p := evt.Payload.(type) {
	case marotte.PermissionNeededPayload:
		return int64(p.RequestID)
	case marotte.ElicitationNeededPayload:
		return int64(p.RequestID)
	case marotte.UserInputNeededPayload:
		return int64(p.RequestID)
	default:
		t.Fatalf("replayed event carries payload %T, want one of the three *_needed payloads", evt.Payload)
		return 0
	}
}

// TestClearForRun_DropsOnlyTheNamedRunsDecisions pins the run read off the payload, across all three kinds a step raises.
func TestClearForRun_DropsOnlyTheNamedRunsDecisions(t *testing.T) {
	t.Parallel()
	const launching marotte.ChatID = "c-parent"
	entries := []struct {
		id      int64
		name    string
		payload any
		// survives says the entry must still replay after ClearForRun("wf_1").
		survives bool
	}{
		{1, "a step's question", marotte.UserInputNeededPayload{RequestID: 1, RunID: "wf_1"}, false},
		{2, "a step's permission", marotte.PermissionNeededPayload{RequestID: 2, RunID: "wf_1"}, false},
		{3, "a step's elicitation", marotte.ElicitationNeededPayload{RequestID: 3, RunID: "wf_1"}, false},
		// A sibling run shares the chat's entries, so the clear separates by run.
		{4, "a sibling run's question", marotte.UserInputNeededPayload{RequestID: 4, RunID: "wf_2"}, true},
		// An ordinary chat ask carries no run.
		{5, "the chat's own permission", marotte.PermissionNeededPayload{RequestID: 5}, true},
	}
	kindOf := map[int64]marotte.EventType{
		1: marotte.EventUserInputNeeded, 2: marotte.EventPermissionNeeded,
		3: marotte.EventElicitationNeeded, 4: marotte.EventUserInputNeeded,
		5: marotte.EventPermissionNeeded,
	}
	tracker := newPendingPermsTracker()
	askIDs := map[int64]int64{}
	for _, e := range entries {
		askIDs[e.id] = requestIDOf(t, tracker.add(e.id, "", marotte.NewEvent(kindOf[e.id], launching, e.payload), nil))
	}

	tracker.clearForRun("wf_1")

	left := map[int64]bool{}
	for _, evt := range tracker.list("") {
		left[requestIDOf(t, evt)] = true
	}
	for _, e := range entries {
		t.Run(e.name, func(t *testing.T) {
			if left[askIDs[e.id]] != e.survives {
				verb := "survived the run's end"
				if e.survives {
					verb = "was swept by another run's end"
				}
				t.Errorf("request %d (%s) %s", e.id, e.name, verb)
			}
		})
	}
}

// TestClearForRun_RefusesAnEmptyRunID pins that an empty id would match every ordinary chat ask.
func TestClearForRun_RefusesAnEmptyRunID(t *testing.T) {
	t.Parallel()
	tracker := newPendingPermsTracker()
	tracker.add(1, "", marotte.NewEvent(marotte.EventPermissionNeeded, "c1",
		marotte.PermissionNeededPayload{RequestID: 1}), nil)

	tracker.clearForRun("")

	if got := len(tracker.list("")); got != 1 {
		t.Errorf("an empty run id left %d cards, want the chat's own 1", got)
	}
}

// An app card's view ask is the card's, not the turn's: Stop and the chat's own-ask reads leave it, and only a
// teardown of the chat and its runs answers it.
func TestCancelPendingAsksSparesAppViewAsk(t *testing.T) {
	for name, tc := range map[string]struct {
		scope command.CancelScope
		want  []int64
	}{
		"chat session":  {scope: command.ScopeChatSession, want: []int64{1}},
		"chat and runs": {scope: command.ScopeChatAndRuns, want: []int64{1, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			h, sess := cancelFixture(t)
			addPermission(t, h, sess, 1, "")
			requestIDOf(t, h.bus.pendingPerms.add(2, "", marotte.NewEvent(marotte.EventElicitationNeeded, "c1",
				marotte.ElicitationNeededPayload{ToolCallID: "card-1", FromAppView: true}), sess))

			if err := h.bus.CancelPendingAsks(t.Context(), "c1", tc.scope); err != nil {
				t.Fatalf("CancelPendingAsks = %v", err)
			}

			if got := sess.answeredIDs(); !slices.Equal(got, tc.want) {
				t.Errorf("answered ACP ids = %v, want %v", got, tc.want)
			}
			if open := pendingAskIDs(t, h); len(open) != 2-len(tc.want) || h.coord.chatHasAsk("c1") {
				t.Errorf("pending %v, chatHasAsk %v; want %d open and no ask of the chat's own", open,
					h.coord.chatHasAsk("c1"), 2-len(tc.want))
			}
		})
	}
}
