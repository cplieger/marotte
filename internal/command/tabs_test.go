package command

// The tab commands at their DOOR: what a payload may say and the status a refusal answers with;
// ordering, capacity and events are tested in membership_test.go.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

func tabCmd(t *testing.T, typ marotte.CommandType, payload any) *marotte.ClientCommand {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &marotte.ClientCommand{Type: typ, Payload: raw}
}

// A Fatalf rather than a skip: a response missing the field the client resolves on is the defect.
func bodyField(t *testing.T, body any, key string) any {
	t.Helper()
	m, ok := body.(map[string]any)
	if !ok {
		t.Fatalf("response is %T, want a map", body)
	}
	v, ok := m[key]
	if !ok {
		t.Fatalf("response has no %q: %+v", key, m)
	}
	return v
}

// TestCmdOpenTab_ReturnsTheSubjectAndTheCreatedFlag. `created` is the field that
// makes an idempotent open resolvable: it commits nothing, so it emits nothing,
// so a client waiting on the event would wait forever.
func TestCmdOpenTab_ReturnsTheSubjectAndTheCreatedFlag(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, _, _ := newTabbedMembership(t, store)
	seedRecord(t, store, "c-open")
	cmd := tabCmd(t, marotte.CmdOpenTab, marotte.OpenTabCommand{
		Kind: marotte.TabKindChat, Ref: "c-open", OpID: "op-1",
	})

	first, err := cmdOpenTab(t.Context(), mem, cmd)
	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", statusOf(err), errText(err))
	}
	second, err := cmdOpenTab(t.Context(), mem, cmd)
	if statusOf(err) != http.StatusOK {
		t.Fatalf("repeat: status = %d, want 200 (%s)", statusOf(err), errText(err))
	}

	if got := bodyField(t, first, "created"); got != true {
		t.Errorf("first open reported created = %v, want true", got)
	}
	if got := bodyField(t, second, "created"); got != false {
		t.Errorf("repeat open reported created = %v, want false: it commits nothing and emits nothing", got)
	}
	subject, ok := bodyField(t, first, "subject").(marotte.TabSubject)
	if !ok {
		t.Fatalf("subject is %T, want marotte.TabSubject", bodyField(t, first, "subject"))
	}
	if subject.Kind != marotte.TabKindChat || subject.Ref != "c-open" {
		t.Errorf("subject = %+v, want the (chat, c-open) tab", subject)
	}
}

// TestCmdOpenTab_PayloadRefusals is the door's own vocabulary. Each case is a
// 400: a kind the store cannot hold, a ref that is not a chat id, an id outside
// the identifier rule, and a singleton carrying a ref it has no meaning for.
func TestCmdOpenTab_PayloadRefusals(t *testing.T) {
	cases := []struct {
		desc    string
		payload marotte.OpenTabCommand
		want    int
	}{
		{
			desc:    "a kind that is not one of the eight",
			payload: marotte.OpenTabCommand{Kind: "plan", Ref: "c-a"},
			want:    http.StatusBadRequest,
		},
		{
			desc:    "a chat ref that is not a chat id",
			payload: marotte.OpenTabCommand{Kind: marotte.TabKindChat, Ref: "../etc/passwd"},
			want:    http.StatusBadRequest,
		},
		{
			desc:    "an op id with a path separator",
			payload: marotte.OpenTabCommand{Kind: marotte.TabKindSettings, OpID: "op/../x"},
			want:    http.StatusBadRequest,
		},
		{
			desc:    "a parent id outside the identifier rule",
			payload: marotte.OpenTabCommand{Kind: marotte.TabKindSettings, Parent: "a/b"},
			want:    http.StatusBadRequest,
		},
		{
			desc:    "a singleton carrying a ref",
			payload: marotte.OpenTabCommand{Kind: marotte.TabKindSettings, Ref: "/workspace/x.go"},
			want:    http.StatusBadRequest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			mem, st, bus := newTabbedMembership(t, store)

			_, err := cmdOpenTab(t.Context(), mem, tabCmd(t, marotte.CmdOpenTab, tc.payload))

			if statusOf(err) != tc.want {
				t.Errorf("status = %d, want %d (%s)", statusOf(err), tc.want, errText(err))
			}
			if open, _ := st.List(); len(open) != 0 {
				t.Errorf("a refused open left %d tabs behind, want none", len(open))
			}
			if got := len(bus.frames(t)); got != 0 {
				t.Errorf("a refused open emitted %d frames, want none", got)
			}
		})
	}
}

// TestCmdOpenTab_APayloadNamingBotSetsNothing pins that no client states the Bot fact: open_tab has no field for it,
// so a payload naming it opens a regular chat's tab as a regular tab.
func TestCmdOpenTab_APayloadNamingBotSetsNothing(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, st, _ := newTabbedMembership(t, store)
	seedRecord(t, store, "c-open")
	cmd := &marotte.ClientCommand{Type: marotte.CmdOpenTab, Payload: json.RawMessage(`{"kind":"chat","ref":"c-open","bot":true}`)}

	body, err := cmdOpenTab(t.Context(), mem, cmd)
	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", statusOf(err), errText(err))
	}

	subject, ok := bodyField(t, body, "subject").(marotte.TabSubject)
	if !ok {
		t.Fatalf("subject is %T, want marotte.TabSubject", bodyField(t, body, "subject"))
	}
	if subject.Bot {
		t.Errorf("subject = %+v, want bot false: the payload's bot is not the server's fact", subject)
	}
	if open, _ := st.List(); len(open) != 1 || open[0].Bot {
		t.Errorf("stored tabs = %+v, want one tab with bot false", open)
	}
}

// TestCmdOpenTab_ForAMissingChatIs404. The delete-ordering gate seen from the
// command boundary: a 404 is what tells the client to drop the row rather than
// retry it.
func TestCmdOpenTab_ForAMissingChatIs404(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, _, _ := newTabbedMembership(t, store)

	_, err := cmdOpenTab(t.Context(), mem, tabCmd(t, marotte.CmdOpenTab,
		marotte.OpenTabCommand{Kind: marotte.TabKindChat, Ref: "c-gone"}))

	if statusOf(err) != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (%s)", statusOf(err), errText(err))
	}
}

// TestCmdCloseTab_ReturnsEveryClosedID. The response is a LIST because a parent
// and its children go as one mutation, and it is empty rather than an error for
// an id that is not open.
func TestCmdCloseTab_ReturnsEveryClosedID(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, _, _ := newTabbedMembership(t, store)
	parent := createChat(t, mem, "op-parent")
	child := openChild(t, mem, store, "c-child", parent.Subject.ID)

	body, err := cmdCloseTab(t.Context(), mem, tabCmd(t, marotte.CmdCloseTab,
		marotte.CloseTabCommand{ID: parent.Subject.ID, OpID: "op-close"}))
	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", statusOf(err), errText(err))
	}

	closed, ok := bodyField(t, body, "closed").([]string)
	if !ok {
		t.Fatalf("closed is %T, want []string", bodyField(t, body, "closed"))
	}
	if len(closed) != 2 {
		t.Errorf("closed = %v, want both the parent %q and its child %q", closed, parent.Subject.ID, child.Subject.ID)
	}

	again, err := cmdCloseTab(t.Context(), mem, tabCmd(t, marotte.CmdCloseTab,
		marotte.CloseTabCommand{ID: parent.Subject.ID}))
	if statusOf(err) != http.StatusOK {
		t.Fatalf("closing twice: status = %d, want 200: two devices can close one tab (%s)",
			statusOf(err), errText(err))
	}
	if got, _ := bodyField(t, again, "closed").([]string); len(got) != 0 {
		t.Errorf("the second close reported %v closed, want nothing", got)
	}
}

// TestCmdReorderTabs_EveryRefusalShapeIs409 is the status half of the exact-set
// contract. One sentinel, one status, because the client's answer to all of them
// is the same: re-list, never re-send.
func TestCmdReorderTabs_EveryRefusalShapeIs409(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, st, _ := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	b := createChat(t, mem, "op-b")

	cases := []struct {
		desc  string
		order []string
	}{
		{desc: "a short list", order: []string{a.Subject.ID}},
		{desc: "an id that is not open", order: []string{a.Subject.ID, "ghost"}},
		{desc: "the same id twice", order: []string{a.Subject.ID, a.Subject.ID}},
		{desc: "a list longer than the open set", order: []string{a.Subject.ID, b.Subject.ID, "extra"}},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			_, err := cmdReorderTabs(t.Context(), mem, tabCmd(t, marotte.CmdReorderTabs,
				marotte.ReorderTabsCommand{Order: tc.order, OpID: "op-drag"}))

			if statusOf(err) != http.StatusConflict {
				t.Errorf("status = %d, want 409 (%s)", statusOf(err), errText(err))
			}
		})
	}

	t.Run("a valid order is accepted and reports its version", func(t *testing.T) {
		_, before := st.List()
		body, err := cmdReorderTabs(t.Context(), mem, tabCmd(t, marotte.CmdReorderTabs,
			marotte.ReorderTabsCommand{Order: []string{b.Subject.ID, a.Subject.ID}, OpID: "op-drag"}))
		if statusOf(err) != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", statusOf(err), errText(err))
		}
		if got := bodyField(t, body, "version"); got != before+1 {
			t.Errorf("version = %v, want %d", got, before+1)
		}
	})

	t.Run("an order longer than the decode bound is 413", func(t *testing.T) {
		order := make([]string, tabs.MaxTabs+1)
		for i := range order {
			order[i] = "x"
		}
		_, err := cmdReorderTabs(t.Context(), mem, tabCmd(t, marotte.CmdReorderTabs,
			marotte.ReorderTabsCommand{Order: order}))

		if statusOf(err) != http.StatusRequestEntityTooLarge {
			t.Errorf("status = %d, want 413 (%s)", statusOf(err), errText(err))
		}
	})
}

// TestCmdPinTab_RefusesAnAbsentTab. Unlike a close, a pin on a tab that is not
// open is a 404: a pin is a statement ABOUT a tab, so success would claim
// something that does not exist is pinned.
func TestCmdPinTab_RefusesAnAbsentTab(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, _, _ := newTabbedMembership(t, store)
	opened := createChat(t, mem, "op-a")

	cases := []struct {
		desc    string
		payload marotte.PinTabCommand
		want    int
	}{
		{desc: "the open tab", payload: marotte.PinTabCommand{ID: opened.Subject.ID, Pinned: true}, want: http.StatusOK},
		{desc: "a tab that is not open", payload: marotte.PinTabCommand{ID: "ghost", Pinned: true}, want: http.StatusNotFound},
		{desc: "an empty id", payload: marotte.PinTabCommand{Pinned: true}, want: http.StatusBadRequest},
		{desc: "an id outside the identifier rule", payload: marotte.PinTabCommand{ID: "a/b", Pinned: true}, want: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			_, err := cmdPinTab(t.Context(), mem, tabCmd(t, marotte.CmdPinTab, tc.payload))

			if statusOf(err) != tc.want {
				t.Errorf("status = %d, want %d (%s)", statusOf(err), tc.want, errText(err))
			}
		})
	}
}

// TestCmdPinTab_ValidatesTheOrderAsReorderDoes: a drop between sections sends its landing order
// on the pin, so the order meets reorder_tabs' door: every id the identifier rule, the decode
// bound 413, and a set the server does not hold 409.
func TestCmdPinTab_ValidatesTheOrderAsReorderDoes(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, st, _ := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	b := createChat(t, mem, "op-b")
	long := make([]string, tabs.MaxTabs+1)
	for i := range long {
		long[i] = "x"
	}

	cases := []struct {
		desc  string
		order []string
		want  int
	}{
		{desc: "an id outside the identifier rule", order: []string{b.Subject.ID, "a/b"}, want: http.StatusBadRequest},
		{desc: "an empty id", order: []string{b.Subject.ID, ""}, want: http.StatusBadRequest},
		{desc: "an order longer than the decode bound", order: long, want: http.StatusRequestEntityTooLarge},
		{desc: "a short list", order: []string{b.Subject.ID}, want: http.StatusConflict},
		{desc: "an id that is not open", order: []string{b.Subject.ID, "ghost"}, want: http.StatusConflict},
		{desc: "the open set", order: []string{b.Subject.ID, a.Subject.ID}, want: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			_, err := cmdPinTab(t.Context(), mem, tabCmd(t, marotte.CmdPinTab,
				marotte.PinTabCommand{ID: b.Subject.ID, Pinned: true, Order: tc.order, OpID: "op-drop"}))

			if statusOf(err) != tc.want {
				t.Errorf("status = %d, want %d (%s)", statusOf(err), tc.want, errText(err))
			}
		})
	}
	open, _ := st.List()
	if got := subjectIDs(open); !slices.Equal(got, []string{b.Subject.ID, a.Subject.ID}) || !open[0].Pinned {
		t.Errorf("after the accepted drop: order %v pinned %v, want b first and pinned", got, open[0].Pinned)
	}
}

// TestCmdReparentTab_ValidatesBothIDsAndReturnsTheSubject is the door's
// vocabulary for the fifth tab command: both ids go through the identifier rule,
// an absent tab is 404 like a pin, a parent that is not an open chat is 409, and
// the success body carries the subject with its new parent, because an
// unchanged parent emits nothing for the client to adopt from.
func TestCmdReparentTab_ValidatesBothIDsAndReturnsTheSubject(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, _, _ := newTabbedMembership(t, store)
	chat := createChat(t, mem, "op-chat")
	spec, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindSpec, Ref: ".kiro/specs/x"}, "op-spec")
	if err != nil {
		t.Fatalf("Setup: OpenTab(spec) = %v", err)
	}

	cases := []struct {
		desc    string
		payload marotte.ReparentTabCommand
		want    int
	}{
		{desc: "under an open chat", payload: marotte.ReparentTabCommand{ID: spec.Subject.ID, Parent: chat.Subject.ID, OpID: "op-1"}, want: http.StatusOK},
		{desc: "a tab that is not open", payload: marotte.ReparentTabCommand{ID: "ghost", Parent: chat.Subject.ID}, want: http.StatusNotFound},
		{desc: "a parent that is not open", payload: marotte.ReparentTabCommand{ID: spec.Subject.ID, Parent: "ghost"}, want: http.StatusConflict},
		{desc: "a parent that is not a chat", payload: marotte.ReparentTabCommand{ID: chat.Subject.ID, Parent: spec.Subject.ID}, want: http.StatusConflict},
		{desc: "an empty id", payload: marotte.ReparentTabCommand{Parent: chat.Subject.ID}, want: http.StatusBadRequest},
		{desc: "an empty parent", payload: marotte.ReparentTabCommand{ID: spec.Subject.ID}, want: http.StatusBadRequest},
		{desc: "a parent outside the identifier rule", payload: marotte.ReparentTabCommand{ID: spec.Subject.ID, Parent: "a/b"}, want: http.StatusBadRequest},
		{desc: "an op_id outside the identifier rule", payload: marotte.ReparentTabCommand{ID: spec.Subject.ID, Parent: chat.Subject.ID, OpID: "op/../x"}, want: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			body, err := cmdReparentTab(t.Context(), mem, tabCmd(t, marotte.CmdReparentTab, tc.payload))

			if statusOf(err) != tc.want {
				t.Fatalf("status = %d, want %d (%s)", statusOf(err), tc.want, errText(err))
			}
			if tc.want != http.StatusOK {
				return
			}
			subject, ok := bodyField(t, body, "subject").(marotte.TabSubject)
			if !ok {
				t.Fatalf("subject is %T, want marotte.TabSubject", bodyField(t, body, "subject"))
			}
			if subject.ID != spec.Subject.ID || subject.Parent != chat.Subject.ID {
				t.Errorf("CmdReparentTab returned subject %+v, want id %q under %q", subject, spec.Subject.ID, chat.Subject.ID)
			}
			if _, ok := bodyField(t, body, keyVersion).(uint64); !ok {
				t.Errorf("version is %T, want uint64", bodyField(t, body, keyVersion))
			}
		})
	}
}

// TestTabCommands_AnUnwiredStoreIs503 is the shape a build with no config dir
// has. Answered rather than swallowed: a command whose effect did not happen must
// not report success.
func TestTabCommands_AnUnwiredStoreIs503(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem := newTestMembership(t, store)
	seedRecord(t, store, "c-a")

	cases := []struct {
		desc string
		call func() (any, error)
	}{
		{desc: "open", call: func() (any, error) {
			return cmdOpenTab(t.Context(), mem, tabCmd(t, marotte.CmdOpenTab,
				marotte.OpenTabCommand{Kind: marotte.TabKindChat, Ref: "c-a"}))
		}},
		{desc: "close", call: func() (any, error) {
			return cmdCloseTab(t.Context(), mem, tabCmd(t, marotte.CmdCloseTab, marotte.CloseTabCommand{ID: "t1"}))
		}},
		{desc: "reorder", call: func() (any, error) {
			return cmdReorderTabs(t.Context(), mem, tabCmd(t, marotte.CmdReorderTabs,
				marotte.ReorderTabsCommand{Order: []string{"t1"}}))
		}},
		{desc: "pin", call: func() (any, error) {
			return cmdPinTab(t.Context(), mem, tabCmd(t, marotte.CmdPinTab, marotte.PinTabCommand{ID: "t1"}))
		}},
		{desc: "reparent", call: func() (any, error) {
			return cmdReparentTab(t.Context(), mem, tabCmd(t, marotte.CmdReparentTab,
				marotte.ReparentTabCommand{ID: "t1", Parent: "t2"}))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			_, err := tc.call()

			if statusOf(err) != http.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503 (%s)", statusOf(err), errText(err))
			}
		})
	}
}

// TestCmdCreateChat_RetryFinishesTheTabWrite asserts that one gesture, one chat, and the retry's RESPONSE
// carries the subject a client renders.
func TestCmdCreateChat_RetryFinishesTheTabWrite(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, flaky, _ := newFlakyMembership(t, store)
	flaky.openFails(1)
	req := func() *marotte.ClientCommand {
		return createReq(t, "", marotte.CreateChatCommand{OpID: "op-retry", Name: "Half made"})
	}

	if _, err := cmdCreateChat(t.Context(), mem, req()); err == nil {
		t.Fatal("the first attempt reported success, so the fixture injected nothing")
	}
	body, err := cmdCreateChat(t.Context(), mem, req())
	if statusOf(err) != http.StatusOK {
		t.Fatalf("the retry: status = %d, want 200 (%s)", statusOf(err), errText(err))
	}

	id := chatIDOfResponse(t, body)
	if got := storedChatIDs(t, store); len(got) != 1 || got[0] != id {
		t.Errorf("store holds %v, want exactly the returned chat %q", got, id)
	}
	subject, ok := bodyField(t, body, "subject").(marotte.TabSubject)
	if !ok {
		t.Fatalf("subject is %T, want marotte.TabSubject", bodyField(t, body, "subject"))
	}
	if subject.Ref != string(id) {
		t.Errorf("the retry's subject refers to %q, want the chat it answered with %q", subject.Ref, id)
	}
	if got := tabIDsFor(flaky.Store, id); len(got) != 1 || got[0] != subject.ID {
		t.Errorf("tabs for the chat = %v, want exactly the returned subject %q", got, subject.ID)
	}
}

// TestCmdCreateChat_AtTheLimitLeavesNoOrphan is the reservation seen through the
// command: the refusal is a 409 naming the remedy, and the chat store is
// untouched.
func TestCmdCreateChat_AtTheLimitLeavesNoOrphan(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, _, _ := newTabbedMembership(t, store)
	fillTabs(t, mem, tabs.MaxOpenTabs)
	before := storedChatIDs(t, store)

	_, err := cmdCreateChat(t.Context(), mem, createReq(t, "", marotte.CreateChatCommand{OpID: "op-full"}))

	if statusOf(err) != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", statusOf(err), errText(err))
	}
	if !strings.Contains(errText(err), "Close a tab first") {
		t.Errorf("the refusal reads %q, want it to name the remedy", errText(err))
	}
	if got := storedChatIDs(t, store); len(got) != len(before) {
		t.Errorf("store holds %d chats, want the %d it held: a refused create must leave no orphan", len(got), len(before))
	}
}
