package command

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/wirenum"
)

// refusedImpact is the impact a close_impact_changed refusal carries, failing the test for any other outcome.
func refusedImpact(t *testing.T, err error) *marotte.CloseImpact {
	t.Helper()
	status, reason, _ := StatusOf(err)
	if status != http.StatusConflict || reason != reasonCloseImpactChanged {
		t.Fatalf("outcome = %d %q (%v), want 409 %q", status, reason, err, reasonCloseImpactChanged)
	}
	se, _ := errors.AsType[*statusError](err)
	if se.impact == nil {
		t.Fatal("the refusal carries no impact")
	}
	return se.impact
}

func chatWork(impact *marotte.CloseImpact, ref marotte.ChatID) (marotte.ChatWork, bool) {
	for _, w := range impact.Chats {
		if w.Ref == string(ref) {
			return w, true
		}
	}
	return marotte.ChatWork{}, false
}

// A parent chat tab with one child chat tab under it, both idle on the server unless a row says otherwise.
func TestCloseTab_AnImpactTheDialogDidNotCoverClosesNothing(t *testing.T) {
	type row struct {
		name string
		// server and page are keyed "parent" and "child".
		server   map[string]CloseWork
		page     map[string]marotte.ChatWork
		wantTurn []string // the refusal's turn ids for the chat named in wantChat
		wantChat string
	}
	rows := []row{
		{name: "a chat attached under the tab", page: map[string]marotte.ChatWork{"parent": {}}},
		{
			name:   "an idle chat now with a turn",
			server: map[string]CloseWork{"child": {Turns: []CloseTurn{{ID: "t-1", Admission: "res:3"}}}},
			page:   map[string]marotte.ChatWork{"parent": {}, "child": {}}, wantChat: "child", wantTurn: []string{"t-1"},
		},
		{
			name:   "another device's prompt admitted with no turn yet",
			server: map[string]CloseWork{"parent": {Turns: []CloseTurn{{MessageID: "m-other", Admission: "res:7"}}}},
			page:   map[string]marotte.ChatWork{"parent": {}, "child": {}}, wantChat: "parent", wantTurn: []string{"res:7"},
		},
		{
			name:   "a wire turn kiro-cli started",
			server: map[string]CloseWork{"parent": {Turns: []CloseTurn{{ID: "t-wire"}}}},
			page:   map[string]marotte.ChatWork{"parent": {}, "child": {}}, wantChat: "parent", wantTurn: []string{"t-wire"},
		},
		{
			name:   "an ask",
			server: map[string]CloseWork{"parent": {Asks: []string{"5"}}},
			page:   map[string]marotte.ChatWork{"parent": {}, "child": {}},
		},
		{
			name:   "a new run",
			server: map[string]CloseWork{"parent": {Runs: []string{"wf-1", "wf-2"}}},
			page:   map[string]marotte.ChatWork{"parent": {Runs: []string{"wf-1"}}, "child": {}},
		},
		{
			name:   "a new unread steer",
			server: map[string]CloseWork{"child": {Steers: []string{"s-1"}}},
			page:   map[string]marotte.ChatWork{"parent": {}, "child": {}},
		},
		{
			name:   "a new queued follow-up",
			server: map[string]CloseWork{"child": {Queued: []string{"q-1"}}},
			page:   map[string]marotte.ChatWork{"parent": {}, "child": {}},
		},
		{
			name:     "a reply that ended and another device's new reply",
			server:   map[string]CloseWork{"parent": {Turns: []CloseTurn{{ID: "t-new", MessageID: "m-new", Admission: "res:9"}}}},
			page:     map[string]marotte.ChatWork{"parent": {Turns: []string{"t-old", "m-old"}}, "child": {}},
			wantChat: "parent", wantTurn: []string{"t-new"},
		},
		{
			name:   "a steer read and another added",
			server: map[string]CloseWork{"parent": {Steers: []string{"s-2"}}},
			page:   map[string]marotte.ChatWork{"parent": {Steers: []string{"s-1"}}, "child": {}},
		},
		{
			name:   "an ask answered and another raised",
			server: map[string]CloseWork{"parent": {Asks: []string{"2"}}},
			page:   map[string]marotte.ChatWork{"parent": {Asks: []string{"1"}}, "child": {}},
		},
		{
			name:   "a follow-up sent and another queued",
			server: map[string]CloseWork{"parent": {Queued: []string{"q-2"}}},
			page:   map[string]marotte.ChatWork{"parent": {Queued: []string{"q-1"}}, "child": {}},
		},
		{
			name:   "a drain resending more steers than the dialog named",
			server: map[string]CloseWork{"parent": {Turns: []CloseTurn{{ID: "t-d", MessageID: "m-d", Resends: []string{"s-1", "s-2"}}}}},
			page:   map[string]marotte.ChatWork{"parent": {Steers: []string{"s-1"}}, "child": {}},
		},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			h := newCloseHost(t)
			parent, parentTab := h.chatUnder(t, "op-p", "")
			child, _ := h.chatUnder(t, "op-c", parentTab)
			ids := map[string]marotte.ChatID{"parent": parent, "child": child}
			for k, w := range r.server {
				h.impact.work[ids[k]] = w
			}
			page := &marotte.CloseImpact{}
			for k, w := range r.page {
				w.Ref = string(ids[k])
				page.Chats = append(page.Chats, w)
			}
			framesBefore := len(h.bus.frames(t))

			_, _, err := h.mem.closeTab(t.Context(), parentTab, "op-close", true, page)

			impact := refusedImpact(t, err)
			for k, chatID := range ids {
				w, ok := chatWork(impact, chatID)
				if !ok {
					t.Errorf("the refusal's impact has no entry for the %s chat", k)
					continue
				}
				want := r.server[k]
				if !slices.Equal(w.Asks, nonNil(want.Asks)) || !slices.Equal(w.Runs, nonNil(want.Runs)) ||
					!slices.Equal(w.Steers, nonNil(want.Steers)) || !slices.Equal(w.Queued, nonNil(want.Queued)) {
					t.Errorf("the refusal's %s entry = %+v, want the server's %+v", k, w, want)
				}
				if k == r.wantChat && !slices.Equal(w.Turns, r.wantTurn) {
					t.Errorf("the refusal's %s turns = %v, want %v", k, w.Turns, r.wantTurn)
				}
			}
			if got := len(h.bus.frames(t)); got != framesBefore {
				t.Errorf("a refused close emitted %d tabs_changed frames, want none", got-framesBefore)
			}
			if !h.mem.tabOpen(parentTab) {
				t.Error("a refused close closed the tab")
			}
			if got := h.holds.chatsWith("commit"); len(got) != 0 {
				t.Errorf("a refused close committed holds %v, want none", got)
			}
			if got := len(h.holds.chatsWith("release")); got != 2 {
				t.Errorf("a refused close released %d holds, want both chats' (%v)", got, h.holds.snapshot())
			}
			if jobs := h.queue.snapshot(); len(jobs) != 0 {
				t.Errorf("a refused close enqueued %d teardown jobs, want none", len(jobs))
			}
		})
	}
}

func TestCloseTab_ARefusedCloseReleasesItsHoldsUncommitted(t *testing.T) {
	h := newCloseHost(t)
	chatID, tab := h.chatUnder(t, "op-a", "")
	h.impact.work[chatID] = CloseWork{Turns: []CloseTurn{{ID: "t-1"}}}

	_, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, &marotte.CloseImpact{Chats: []marotte.ChatWork{{Ref: string(chatID)}}})

	refusedImpact(t, err)
	want := []string{"hold " + string(chatID), "release " + string(chatID)}
	if got := h.holds.snapshot(); !slices.Equal(got, want) {
		t.Errorf("hold events = %v, want %v", got, want)
	}
}

func TestCloseTab_ACoveredImpactCloses(t *testing.T) {
	rows := []struct {
		name   string
		server CloseWork
		page   marotte.ChatWork
	}{
		{
			name: "exact", server: CloseWork{Turns: []CloseTurn{{ID: "t-1"}}, Asks: []string{"4"}, Runs: []string{"wf"}, Steers: []string{"s"}, Queued: []string{"q"}},
			page: marotte.ChatWork{Turns: []string{"t-1"}, Asks: []string{"4"}, Runs: []string{"wf"}, Steers: []string{"s"}, Queued: []string{"q"}},
		},
		{
			name: "over-named", server: CloseWork{},
			page: marotte.ChatWork{Turns: []string{"t-gone"}, Asks: []string{"1"}, Steers: []string{"s-read"}},
		},
		{
			name:   "a queued row the dialog named became the drain's turn",
			server: CloseWork{Turns: []CloseTurn{{ID: "t-d", MessageID: "q-1", Admission: "res:2"}}}, page: marotte.ChatWork{Queued: []string{"q-1"}},
		},
		{
			name:   "unread steers the dialog named became the drain's resend turn",
			server: CloseWork{Turns: []CloseTurn{{ID: "t-r", MessageID: "m-r", Resends: []string{"s-1", "s-2"}}}},
			page:   marotte.ChatWork{Steers: []string{"s-1", "s-2"}},
		},
		{
			name:   "the page's own send named by its message id before its turn opened",
			server: CloseWork{Turns: []CloseTurn{{MessageID: "m-1", Admission: "res:5"}}}, page: marotte.ChatWork{Turns: []string{"m-1"}},
		},
		{
			name:   "the page's own send named by its message id after its turn opened",
			server: CloseWork{Turns: []CloseTurn{{ID: "t-5", MessageID: "m-1", Admission: "res:5"}}}, page: marotte.ChatWork{Turns: []string{"m-1"}},
		},
		{
			name:   "an admission id an earlier refusal named whose turn has since opened",
			server: CloseWork{Turns: []CloseTurn{{ID: "t-6", Admission: "res:6"}}}, page: marotte.ChatWork{Turns: []string{"res:6"}},
		},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			h := newCloseHost(t)
			chatID, tab := h.chatUnder(t, "op-a", "")
			h.impact.work[chatID] = r.server
			r.page.Ref = string(chatID)

			closed, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, &marotte.CloseImpact{Chats: []marotte.ChatWork{r.page}})
			if err != nil {
				t.Fatalf("closeTab = %v, want the covered close to commit", err)
			}
			if !slices.Equal(subjectIDs(closed), []string{tab}) {
				t.Errorf("closed = %v, want [%s]", subjectIDs(closed), tab)
			}
			if got := h.holds.chatsWith("commit"); !slices.Equal(got, []string{string(chatID)}) {
				t.Errorf("committed holds = %v, want the chat's", got)
			}
			if jobs := h.queue.snapshot(); len(jobs) != 1 || jobs[0].chatID != chatID {
				t.Errorf("enqueued jobs = %+v, want one for %s", jobs, chatID)
			}
		})
	}
}

// An API caller sends no impact, and its close is not checked.
func TestCloseTab_NoImpactIsUnchecked(t *testing.T) {
	h := newCloseHost(t)
	chatID, tab := h.chatUnder(t, "op-a", "")
	h.impact.work[chatID] = CloseWork{Turns: []CloseTurn{{ID: "t-1"}}, Runs: []string{"wf"}}

	if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
		t.Fatalf("closeTab with no impact = %v, want it to close", err)
	}
	if n := h.impact.readCount(); n != 0 {
		t.Errorf("an unchecked close read the impact %d times, want none", n)
	}
	if h.mem.tabOpen(tab) {
		t.Error("the tab is still open")
	}
}

func closeTabCmd(t *testing.T, payload any) *marotte.ClientCommand {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return &marotte.ClientCommand{Type: marotte.CmdCloseTab, Payload: raw}
}

func workIDs(n int, prefix string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = prefix + "-" + strconv.Itoa(i)
	}
	return out
}

// invalidImpacts are the impacts the confirmation's validation refuses, shared by close_tab and delete_chat.
func invalidImpacts() map[string]*marotte.CloseImpact {
	tooManyChats := &marotte.CloseImpact{}
	for i := range tabs.MaxTabs + 1 {
		tooManyChats.Chats = append(tooManyChats.Chats, marotte.ChatWork{Ref: "c-" + strconv.Itoa(i)})
	}
	one := func(w marotte.ChatWork) *marotte.CloseImpact {
		w.Ref = "c-1"
		return &marotte.CloseImpact{Chats: []marotte.ChatWork{w}}
	}
	return map[string]*marotte.CloseImpact{
		"too many chats":        tooManyChats,
		"a bad ref":             {Chats: []marotte.ChatWork{{Ref: "../c"}}},
		"an empty ref":          {Chats: []marotte.ChatWork{{Ref: ""}}},
		"a duplicate ref":       {Chats: []marotte.ChatWork{{Ref: "c-1"}, {Ref: "c-1"}}},
		"too many turns":        one(marotte.ChatWork{Turns: workIDs(maxImpactTurns+1, "t")}),
		"too many asks":         one(marotte.ChatWork{Asks: workIDs(maxImpactAsks+1, "a")}),
		"too many runs":         one(marotte.ChatWork{Runs: workIDs(maxImpactRuns+1, "w")}),
		"too many steers":       one(marotte.ChatWork{Steers: workIDs(maxImpactSteers+1, "s")}),
		"too many queued":       one(marotte.ChatWork{Queued: workIDs(maxImpactQueued+1, "q")}),
		"a disallowed byte":     one(marotte.ChatWork{Turns: []string{"t 1"}}),
		"a non-ASCII byte":      one(marotte.ChatWork{Steers: []string{"sé"}}),
		"an empty entry":        one(marotte.ChatWork{Asks: []string{""}}),
		"a 129-byte entry":      one(marotte.ChatWork{Queued: []string{strings.Repeat("q", 129)}}),
		"a slash in an entry":   one(marotte.ChatWork{Runs: []string{"wf/1"}}),
		"a newline in an entry": one(marotte.ChatWork{Turns: []string{"t\n"}}),
	}
}

func TestCmdCloseTab_RefusesAnInvalidImpact(t *testing.T) {
	for name, impact := range invalidImpacts() {
		t.Run(name, func(t *testing.T) {
			h := newCloseHost(t)
			_, tab := h.chatUnder(t, "op-a", "")

			_, err := cmdCloseTab(t.Context(), h.mem, closeTabCmd(t, marotte.CloseTabCommand{ID: tab, Impact: impact}))

			if statusOf(err) != http.StatusBadRequest {
				t.Errorf("status = %d (%v), want 400", statusOf(err), err)
			}
			if !h.mem.tabOpen(tab) {
				t.Error("an invalid impact closed the tab")
			}
		})
	}
}

// TestValidCloseImpact_AcceptsAPageOverTheProductLimit pins the bound at the decode limit: the boot heal can leave more
// than 48 tabs open, and a close over them must still validate.
func TestValidCloseImpact_AcceptsAPageOverTheProductLimit(t *testing.T) {
	healed := &marotte.CloseImpact{}
	for i := range tabs.MaxOpenTabs + 1 {
		healed.Chats = append(healed.Chats, marotte.ChatWork{Ref: "c-" + strconv.Itoa(i)})
	}
	if !validCloseImpact(healed) {
		t.Errorf("validCloseImpact(%d chats) = false, want true", len(healed.Chats))
	}
}

// The limits themselves are accepted: an entry of 128 bytes, the list caps, ids with every allowed byte.
func TestCmdCloseTab_AcceptsAnImpactAtItsLimits(t *testing.T) {
	h := newCloseHost(t)
	chatID, tab := h.chatUnder(t, "op-a", "")
	impact := &marotte.CloseImpact{Chats: []marotte.ChatWork{{
		Ref:    string(chatID),
		Turns:  append(workIDs(maxImpactTurns-2, "t"), "res:12", "Az09-_.:"),
		Asks:   workIDs(maxImpactAsks, "a"),
		Runs:   workIDs(maxImpactRuns, "w"),
		Steers: workIDs(maxImpactSteers, "s"),
		Queued: append(workIDs(maxImpactQueued-1, "q"), strings.Repeat("q", maxImpactWorkIDLen)),
	}}}

	if _, err := cmdCloseTab(t.Context(), h.mem, closeTabCmd(t, marotte.CloseTabCommand{ID: tab, Impact: impact})); err != nil {
		t.Fatalf("cmdCloseTab at the limits = %v, want it to close", err)
	}
}

// C's tab holds D's chat tab; deleting C from History closes D's tab, so the delete's confirm names D's work.
func newDeleteHost(t *testing.T) (h *closeHost, c, d marotte.ChatID) {
	t.Helper()
	h = newCloseHost(t)
	c, cTab := h.chatUnder(t, "op-c", "")
	d, _ = h.chatUnder(t, "op-d", cTab)
	return h, c, d
}

func TestDeleteChatAndCloseTabs_AnUncoveredDescendantDeletesNothing(t *testing.T) {
	h, c, d := newDeleteHost(t)
	page := &marotte.CloseImpact{Chats: []marotte.ChatWork{{Ref: string(d)}}}
	h.impact.work[d] = CloseWork{Turns: []CloseTurn{{ID: "t-d"}}}
	framesBefore := len(h.bus.frames(t))

	err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", page, pressAt(t.Context(), h.mem, c))

	impact := refusedImpact(t, err)
	if w, ok := chatWork(impact, d); !ok || !slices.Equal(w.Turns, []string{"t-d"}) {
		t.Errorf("the refusal's impact = %+v, want D's new turn named", impact)
	}
	if _, ok := chatWork(impact, c); ok {
		t.Error("the refusal names the deleted chat's own work, which is never compared")
	}
	if _, ok, _ := h.store.Lookup(t.Context(), c); !ok {
		t.Error("a refused delete removed the record")
	}
	if got := len(h.bus.frames(t)); got != framesBefore {
		t.Errorf("a refused delete emitted %d tabs_changed frames, want none", got-framesBefore)
	}
	if got := h.holds.chatsWith("commit"); len(got) != 0 {
		t.Errorf("a refused delete committed holds %v, want none", got)
	}
	if got := h.holds.chatsWith("release"); len(got) != 2 {
		t.Errorf("a refused delete released holds %v, want C's and D's", got)
	}
	if jobs := h.queue.snapshot(); len(jobs) != 0 {
		t.Errorf("a refused delete enqueued %d jobs, want none", len(jobs))
	}
}

func TestDeleteChatAndCloseTabs_ACoveredDescendantDeletes(t *testing.T) {
	h, c, d := newDeleteHost(t)
	h.impact.work[d] = CloseWork{Turns: []CloseTurn{{ID: "t-d"}}}
	page := &marotte.CloseImpact{Chats: []marotte.ChatWork{{Ref: string(d), Turns: []string{"t-d"}}}}

	if err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", page, pressAt(t.Context(), h.mem, c)); err != nil {
		t.Fatalf("DeleteChatAndCloseTabs = %v, want the covered delete to proceed", err)
	}
	if _, ok, _ := h.store.Lookup(t.Context(), c); ok {
		t.Error("the record survived a covered delete")
	}
	var grades []string
	for _, j := range h.queue.snapshot() {
		grades = append(grades, string(j.chatID)+":"+j.grade.String())
	}
	if want := []string{string(c) + ":delete", string(d) + ":close"}; !slices.Equal(grades, want) {
		t.Errorf("enqueued = %v, want %v", grades, want)
	}
}

func TestDeleteChatAndCloseTabs_TheDeletedChatsOwnWorkIsNotCompared(t *testing.T) {
	h, c, d := newDeleteHost(t)
	h.impact.work[c] = CloseWork{Turns: []CloseTurn{{ID: "t-c"}}, Runs: []string{"wf-c"}}
	page := &marotte.CloseImpact{Chats: []marotte.ChatWork{{Ref: string(d)}, {Ref: string(c)}}}

	if err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", page, pressAt(t.Context(), h.mem, c)); err != nil {
		t.Fatalf("DeleteChatAndCloseTabs = %v, want the delete to ignore the deleted chat's own reply", err)
	}
	if _, ok, _ := h.store.Lookup(t.Context(), c); ok {
		t.Error("the record survived")
	}
}

func deleteChatCmd(t *testing.T, chatID marotte.ChatID, payload string) *marotte.ClientCommand {
	t.Helper()
	return &marotte.ClientCommand{Type: marotte.CmdDeleteChat, ChatID: chatID, Payload: json.RawMessage(payload)}
}

func TestCmdDeleteChat_RefusesAnInvalidImpact(t *testing.T) {
	for name, impact := range invalidImpacts() {
		t.Run(name, func(t *testing.T) {
			h, c, _ := newDeleteHost(t)
			raw, err := json.Marshal(marotte.CloseTabCommand{Impact: impact})
			if err != nil {
				t.Fatal(err)
			}

			_, err = cmdDeleteChat(t.Context(), h.mem, deleteChatCmd(t, c, string(raw)))

			if statusOf(err) != http.StatusBadRequest {
				t.Errorf("status = %d (%v), want 400", statusOf(err), err)
			}
			if _, ok, _ := h.store.Lookup(t.Context(), c); !ok {
				t.Error("an invalid impact deleted the chat")
			}
		})
	}
}

// A payload that does not decode is refused: a delete never runs on a request it could not read.
func TestCmdDeleteChat_RefusesAnUnreadablePayload(t *testing.T) {
	h, c, _ := newDeleteHost(t)

	_, err := cmdDeleteChat(t.Context(), h.mem, deleteChatCmd(t, c, `{"impact":"not an impact"}`))

	if statusOf(err) != http.StatusBadRequest {
		t.Fatalf("status = %d (%v), want 400", statusOf(err), err)
	}
	if _, ok, _ := h.store.Lookup(t.Context(), c); !ok {
		t.Error("an unreadable payload deleted the record")
	}
}

// botRecord is the record identity botAt gives a Bot's record; botCreatedAt its creation time.
const (
	botRecord    = "r-0123456789abcdef01234567"
	botCreatedAt = 1_700_000_000_000
)

// botAt makes c a Bot at spec version v with identity botRecord, as a Bot view write leaves it.
func botAt(t *testing.T, h *closeHost, c marotte.ChatID, v int) {
	t.Helper()
	recordAt(t, h, c, v, botRecord)
}

// recordAt makes c the Bot record identified by record, at spec version v, made at botCreatedAt.
func recordAt(t *testing.T, h *closeHost, c marotte.ChatID, v int, record marotte.RecordID) {
	t.Helper()
	if _, err := h.store.Mutate(t.Context(), c, func(rec *marotte.Chat, _ bool) bool {
		rec.Bot = &marotte.Bot{Goal: "Keep CI green.", SpecVersion: wirenum.Int(v)}
		rec.CreatedAt, rec.Record = botCreatedAt, record
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

// versionAt is the check of record identity at spec version v.
func versionAt(v int) DeleteCheck {
	return DeleteCheck{Record: botRecord, Bot: true, Version: &v}
}

// refusedDelete fails t unless err is a 409 with reason and the Bot c survived with no frame, hold or job.
func refusedDelete(t *testing.T, h *closeHost, c marotte.ChatID, framesBefore int, err error, reason string) {
	t.Helper()
	if statusOf(err) != http.StatusConflict || reasonOf(err) != reason {
		t.Fatalf("delete = %d %q (%v), want 409 %s", statusOf(err), reasonOf(err), err, reason)
	}
	if _, ok, _ := h.store.Lookup(t.Context(), c); !ok {
		t.Error("the Bot was deleted under a confirm that named another record or version")
	}
	if got := len(h.bus.frames(t)); got != framesBefore {
		t.Errorf("a refused delete emitted %d tabs_changed frames, want none", got-framesBefore)
	}
	if got := h.holds.chatsWith("commit"); len(got) != 0 {
		t.Errorf("a refused delete committed holds %v, want none", got)
	}
	if jobs := h.queue.snapshot(); len(jobs) != 0 {
		t.Errorf("a refused delete enqueued %d jobs, want none", len(jobs))
	}
}

func TestDeleteChatAndCloseTabs_ABotChangedSinceTheConfirmDeletesNothing(t *testing.T) {
	h, c, _ := newDeleteHost(t)
	botAt(t, h, c, 4)
	frames := len(h.bus.frames(t))

	err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, versionAt(3))

	refusedDelete(t, h, c, frames, err, reasonBotChanged)
}

// A version the Bot never reached names no confirm the page could have shown, so it deletes nothing either.
func TestDeleteChatAndCloseTabs_AVersionAheadOfTheBotDeletesNothing(t *testing.T) {
	h, c, _ := newDeleteHost(t)
	botAt(t, h, c, 4)
	frames := len(h.bus.frames(t))

	err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, versionAt(5))

	refusedDelete(t, h, c, frames, err, reasonBotChanged)
}

// A record made later at the same id, in the same millisecond and at the same spec version, is not the Bot the
// confirm read: the identity is the record's own, not a time.
func TestDeleteChatAndCloseTabs_AnotherRecordAtTheSameIDAndVersionDeletesNothing(t *testing.T) {
	h, c, _ := newDeleteHost(t)
	recordAt(t, h, c, 4, "r-ffffffffffffffffffffffff")
	frames := len(h.bus.frames(t))

	err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, versionAt(4))

	refusedDelete(t, h, c, frames, err, reasonChatReplaced)
}

// A confirm whose setup read failed names the record from the History inventory alone: another record at the id
// still deletes nothing, and the named one goes at whatever spec version it holds.
func TestDeleteChatAndCloseTabs_ARecordWithNoVersionGuardsTheIdentityAlone(t *testing.T) {
	h, c, _ := newDeleteHost(t)
	recordAt(t, h, c, 4, "r-ffffffffffffffffffffffff")
	frames := len(h.bus.frames(t))
	err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, DeleteCheck{Record: botRecord, Bot: true})
	refusedDelete(t, h, c, frames, err, reasonChatReplaced)

	recordAt(t, h, c, 7, botRecord)
	if err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, DeleteCheck{Record: botRecord, Bot: true}); err != nil {
		t.Fatalf("delete naming the record alone = %v, want it deleted", err)
	}
}

func TestDeleteChatAndCloseTabs_ABotAtTheNamedRecordAndVersionDeletes(t *testing.T) {
	h, c, _ := newDeleteHost(t)
	botAt(t, h, c, 4)

	if err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, versionAt(4)); err != nil {
		t.Fatalf("delete at the current record and version = %v, want it deleted", err)
	}
	if _, ok, _ := h.store.Lookup(t.Context(), c); ok {
		t.Error("the Bot survived a delete naming its own record and version")
	}
}

// The page sends the record and version it read; cmdDeleteChat carries both to the check.
func TestCmdDeleteChat_CarriesTheNamedRecordAndVersion(t *testing.T) {
	h, c, _ := newDeleteHost(t)
	botAt(t, h, c, 2)

	_, err := cmdDeleteChat(t.Context(), h.mem, deleteChatCmd(t, c, `{"spec_version":1,"record":"`+botRecord+`","bot":true}`))
	if statusOf(err) != http.StatusConflict || reasonOf(err) != reasonBotChanged {
		t.Errorf("cmdDeleteChat at a stale version = %d %q, want 409 %s", statusOf(err), reasonOf(err), reasonBotChanged)
	}
	_, err = cmdDeleteChat(t.Context(), h.mem, deleteChatCmd(t, c, `{"spec_version":2,"record":"r-other","bot":true}`))
	if statusOf(err) != http.StatusConflict || reasonOf(err) != reasonChatReplaced {
		t.Errorf("cmdDeleteChat naming another record = %d %q, want 409 %s", statusOf(err), reasonOf(err), reasonChatReplaced)
	}
	if _, err := cmdDeleteChat(t.Context(), h.mem, deleteChatCmd(t, c, `{"spec_version":2,"record":"`+botRecord+`","bot":true}`)); err != nil {
		t.Fatalf("cmdDeleteChat at the current record and version = %v", err)
	}
	if _, ok, _ := h.store.Lookup(t.Context(), c); ok {
		t.Error("the Bot survived")
	}
}

// A payload that names a Bot precondition is never dropped: one that does not decode, or names only half the
// check, is refused before anything is held, and the Bot and its tab stay.
func TestCmdDeleteChat_RefusesAPreconditionItCannotRead(t *testing.T) {
	for name, payload := range map[string]string{
		"a bad impact beside it":      `{"spec_version":3,"record":"r-a","impact":"invalid"}`,
		"a mistyped version":          `{"spec_version":"3","record":"r-a"}`,
		"a version with no record":    `{"spec_version":4}`,
		"a mistyped record beside it": `{"spec_version":4,"record":7}`,
		"a null version":              `{"spec_version":null}`,
		"a null record":               `{"record":null}`,
		"both null":                   `{"spec_version":null,"record":null}`,
		"another case, mistyped":      `{"Spec_Version":"nope"}`,
		"another case, null":          `{"RECORD":null,"spec_version":4}`,
		"another case, both null":     `{"Spec_Version":null,"Record":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			h, c, _ := newDeleteHost(t)
			botAt(t, h, c, 4)
			frames := len(h.bus.frames(t))

			_, err := cmdDeleteChat(t.Context(), h.mem, deleteChatCmd(t, c, payload))

			if statusOf(err) != http.StatusBadRequest {
				t.Fatalf("status = %d (%v), want 400", statusOf(err), err)
			}
			if _, ok, _ := h.store.Lookup(t.Context(), c); !ok {
				t.Error("the Bot was deleted")
			}
			if got := len(h.bus.frames(t)); got != frames {
				t.Errorf("a refused delete emitted %d tabs_changed frames, want none", got-frames)
			}
			if got := h.holds.chatsWith("commit"); len(got) != 0 {
				t.Errorf("a refused delete committed holds %v, want none", got)
			}
		})
	}
}

// A guarded delete names the record its confirm read; once no record is at the id (deleted elsewhere, a Retry after
// it), nothing of the id is torn down: no session chain, Bot folder or tab is touched under a confirm for a record
// that is gone.
func TestDeleteChatAndCloseTabs_AGuardedDeleteOfAnAbsentRecordTearsNothingDown(t *testing.T) {
	h, c, _ := newDeleteHost(t)
	botAt(t, h, c, 4)
	if _, err := testsupport.DeleteCurrent(t.Context(), h.store, c); err != nil {
		t.Fatal(err)
	}
	frames := len(h.bus.frames(t))

	err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, versionAt(4))

	// Gone, not replaced: the page tells the two apart.
	if statusOf(err) != http.StatusConflict || reasonOf(err) != reasonChatGone {
		t.Fatalf("delete = %d %q (%v), want 409 %s", statusOf(err), reasonOf(err), err, reasonChatGone)
	}
	if got := len(h.bus.frames(t)); got != frames {
		t.Errorf("emitted %d tabs_changed frames, want none", got-frames)
	}
	if got := h.holds.chatsWith("commit"); len(got) != 0 {
		t.Errorf("committed holds %v, want none", got)
	}
	if jobs := h.queue.snapshot(); len(jobs) != 0 {
		t.Errorf("enqueued %d teardown jobs, want none", len(jobs))
	}
}

// A chat whose only work is a sub-agent still working asks before it closes: a page that did not name the child is
// not covered, and the refusal names it.
func TestClose_AsksWhenOnlyAChildWorks(t *testing.T) {
	t.Parallel()
	server := map[marotte.ChatID]CloseWork{"c1": {Children: []string{"sess_child"}}}
	idle := impactCheck{page: &marotte.CloseImpact{Chats: []marotte.ChatWork{{Ref: "c1"}}}, chats: []marotte.ChatID{"c1"}, server: server}
	if idle.covered() {
		t.Error("a page naming no work covered a working sub-agent")
	}
	if got := idle.wire().Chats[0].Children; !slices.Equal(got, []string{"sess_child"}) {
		t.Errorf("the refusal's impact names children %v, want the working child", got)
	}
	named := impactCheck{
		page:  &marotte.CloseImpact{Chats: []marotte.ChatWork{{Ref: "c1", Children: []string{"sess_child"}}}},
		chats: []marotte.ChatID{"c1"}, server: server,
	}
	if !named.covered() {
		t.Error("a page naming the child was not covered")
	}
}
