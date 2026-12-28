package command

// Driven over a REAL tabs.Store: a fake would let both halves agree while being wrong.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// recordingTeardown is the delete path's teardown seam: the escalation cases read
// back which grade ran and what chain travelled.
type recordingTeardown struct {
	// onByChain runs AT teardown time, so a test can prove the teardown ran before the tab close,
	// outside the operation lock.
	onByChain      func()
	deletedByChain map[marotte.ChatID][]string
	causes         map[marotte.ChatID]RunStopCause
	closed         []marotte.ChatID
	// closedByPerson are the closes that stop the chat's runs too.
	closedByPerson []marotte.ChatID
	mu             sync.Mutex
}

func (r *recordingTeardown) DeleteChatStateByChain(_ context.Context, id marotte.ChatID, chain []string, cause RunStopCause) {
	if r.onByChain != nil {
		r.onByChain()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deletedByChain == nil {
		r.deletedByChain = make(map[marotte.ChatID][]string)
	}
	r.deletedByChain[id] = slices.Clone(chain)
	if r.causes == nil {
		r.causes = make(map[marotte.ChatID]RunStopCause)
	}
	r.causes[id] = cause
}

func (r *recordingTeardown) CloseChatState(_ context.Context, id marotte.ChatID, stopRuns bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if stopRuns {
		r.closedByPerson = append(r.closedByPerson, id)
	}
	r.closed = append(r.closed, id)
}

func (*recordingTeardown) BeginChatTeardown(marotte.ChatID, bool)               {}
func (*recordingTeardown) HoldChat(marotte.ChatID) ChatHold                     { return nopHold{} }
func (*recordingTeardown) AwaitSessionLeases(context.Context, marotte.ChatID)   {}
func (*recordingTeardown) TeardownCancel(context.Context, marotte.ChatID) error { return nil }

func createChat(t *testing.T, mem *Membership, opID string) ChatOpened {
	t.Helper()
	opened, err := mem.CreateChatAndOpen(t.Context(), &ChatCreate{
		OpID: opID,
		Init: func(c *marotte.Chat) { c.Name = marotte.DefaultChatName },
	})
	if err != nil {
		t.Fatalf("CreateChatAndOpen(op %q) = %v, want it to succeed", opID, err)
	}
	return opened
}

func tabIDsFor(st *tabs.Store, chatID marotte.ChatID) []string {
	open, _ := st.List()
	var out []string
	for _, tab := range open {
		if tab.Kind == marotte.TabKindChat && tab.Ref == string(chatID) {
			out = append(out, tab.ID)
		}
	}
	return out
}

// The create half of the gate: both stores hold the new chat afterwards.
func TestCreateChatAndOpen_WritesTheChatThenItsTab(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)

	opened := createChat(t, mem, "op-1")

	if _, ok, _ := store.Lookup(t.Context(), marotte.ChatID(opened.Chat.ID)); !ok {
		t.Fatalf("the created chat %q is not in the chat store", opened.Chat.ID)
	}
	if got := tabIDsFor(st, marotte.ChatID(opened.Chat.ID)); len(got) != 1 || got[0] != opened.Subject.ID {
		t.Errorf("tabs for the new chat = %v, want exactly the returned subject %q", got, opened.Subject.ID)
	}
	if opened.Version != 1 {
		t.Errorf("version = %d, want 1: the first mutation of an empty collection", opened.Version)
	}
	frames := bus.frames(t)
	if len(frames) != 1 {
		t.Fatalf("bus saw %d tabs_changed frames, want exactly 1 for one committed mutation", len(frames))
	}
	if frames[0].Changed == nil || frames[0].Changed.ID != opened.Subject.ID {
		t.Errorf("frame's changed tab = %+v, want the subject %q", frames[0].Changed, opened.Subject.ID)
	}
	if frames[0].OpID != "op-1" {
		t.Errorf("frame carries op_id %q, want the op the caller sent", frames[0].OpID)
	}
	if !slices.Equal(frames[0].Order, []string{opened.Subject.ID}) {
		t.Errorf("frame's order = %v, want the one open tab", frames[0].Order)
	}
}

// A create whose save fails leaves nothing, not a chat without a tab, and a retry of the same gesture makes the chat.
func TestCreateChatAndOpen_AFailedSaveLeavesNothingAndARetryMakesTheChat(t *testing.T) {
	store := &failingSaves{Store: newChats(t)}
	mem, st, bus := newTabbedMembership(t, store)
	create := func() (ChatOpened, error) {
		return mem.CreateChatAndOpen(t.Context(), &ChatCreate{OpID: "op-retry", Init: func(c *marotte.Chat) { c.Name = "Mine" }})
	}
	store.fail.Store(true)

	if _, err := create(); statusOf(err) != http.StatusInternalServerError {
		t.Fatalf("a create that was not saved = %d %v, want 500", statusOf(err), err)
	}
	if got := storedChatIDs(t, store.Store); len(got) != 0 {
		t.Errorf("chats after a create that was not saved = %v, want none", got)
	}
	if open, _ := st.List(); len(open) != 0 || len(bus.frames(t)) != 0 {
		t.Errorf("a create that was not saved left tabs %v and sent %d frames, want neither", open, len(bus.frames(t)))
	}

	store.fail.Store(false)
	opened, err := create()
	if err != nil {
		t.Fatalf("the retry = %v", err)
	}
	if got := storedChatIDs(t, store.Store); !slices.Equal(got, []marotte.ChatID{marotte.ChatID(opened.Chat.ID)}) {
		t.Errorf("chats after the retry = %v, want the one it answers, %s", got, opened.Chat.ID)
	}
	if got := tabIDsFor(st, marotte.ChatID(opened.Chat.ID)); !slices.Equal(got, []string{opened.Subject.ID}) {
		t.Errorf("tabs of the chat = %v, want the one the retry answers, %s", got, opened.Subject.ID)
	}
}

func TestCreateChatAndOpen_RefusesWhenTheRequiredChatIsGone(t *testing.T) {
	store := newChats(t)
	seedRecord(t, store, "c-required")
	mem, st, bus := newTabbedMembership(t, store)
	if _, err := testsupport.DeleteCurrent(t.Context(), store, "c-required"); err != nil {
		t.Fatalf("Delete(%q) = %v, want nil", "c-required", err)
	}

	_, err := mem.CreateChatAndOpen(t.Context(), &ChatCreate{
		ChatID:      "c-tangent",
		RequireChat: "c-required",
		Init:        func(c *marotte.Chat) { c.Name = "Must not exist" },
	})

	if statusOf(err) != http.StatusNotFound {
		t.Errorf("CreateChatAndOpen status = %d, want 404 (error %v)", statusOf(err), err)
	}
	if !errors.Is(err, errOpenChatUnknown) {
		t.Errorf("CreateChatAndOpen error = %v, want errOpenChatUnknown", err)
	}
	if got := storedChatIDs(t, store); len(got) != 0 {
		t.Errorf("CreateChatAndOpen left chat records %v, want none", got)
	}
	if open, _ := st.List(); len(open) != 0 {
		t.Errorf("CreateChatAndOpen left %d tabs, want none", len(open))
	}
	if frames := bus.frames(t); len(frames) != 0 {
		t.Errorf("CreateChatAndOpen emitted %d tab frames, want none", len(frames))
	}
}

// The capacity reservation runs before the mint. Reversed, the refusal lands after
// the record is written and the gesture leaves a chat nothing can ever open.
func TestCreateChatAndOpen_AtTheLimitLeavesTheChatStoreUnchanged(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	fillTabs(t, mem, tabs.MaxOpenTabs)
	before := len(storedChatIDs(t, store))
	framesBefore := len(bus.frames(t))

	_, err := mem.CreateChatAndOpen(t.Context(), &ChatCreate{
		OpID: "op-full", Init: func(c *marotte.Chat) { c.Name = "Never made" },
	})

	if statusOf(err) != http.StatusConflict {
		t.Fatalf("status = %d, want 409 at the limit (%s)", statusOf(err), errText(err))
	}
	if !errors.Is(err, errTabsFull) {
		t.Errorf("error = %v, want errTabsFull", err)
	}
	if _, reason, _ := StatusOf(err); reason != "tabs_full" {
		t.Errorf("reason = %q, want %q: the client names the remedy only for the tab limit", reason, "tabs_full")
	}
	if got := storedChatIDs(t, store); len(got) != before {
		t.Errorf("store holds %d chats, want the %d it held before: a refused create must not leave an orphan", len(got), before)
	}
	if open, _ := st.List(); len(open) != tabs.MaxOpenTabs {
		t.Errorf("the set holds %d tabs, want %d unchanged", len(open), tabs.MaxOpenTabs)
	}
	if got := len(bus.frames(t)); got != framesBefore {
		t.Errorf("a refused create emitted %d new frames, want 0", got-framesBefore)
	}
}

// open_tab NEVER mints, so the chat store must be exactly as it was — the split
// this whole design rests on, so it is asserted rather than assumed.
func TestOpenTab_AtTheLimitIsRefusedAndTheChatStoreIsUntouched(t *testing.T) {
	store := newChats(t)
	mem, st, _ := newTabbedMembership(t, store)
	opened := createChat(t, mem, "op-seed")
	seedRecord(t, store, "c-waiting")
	fillTabs(t, mem, tabs.MaxOpenTabs)
	before := storedChatIDs(t, store)

	_, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-waiting"}, "op-open")

	if statusOf(err) != http.StatusConflict {
		t.Fatalf("status = %d, want 409 at the limit (%s)", statusOf(err), errText(err))
	}
	if _, reason, _ := StatusOf(err); reason != "tabs_full" {
		t.Errorf("reason = %q, want %q: the client names the remedy only for the tab limit", reason, "tabs_full")
	}
	if got := storedChatIDs(t, store); !slices.Equal(got, before) {
		t.Errorf("chat store went from %v to %v; open_tab must never write a chat", before, got)
	}
	if open, _ := st.List(); len(open) != tabs.MaxOpenTabs {
		t.Errorf("the set holds %d tabs, want %d: nothing was opened", len(open), tabs.MaxOpenTabs)
	}
	if got := tabIDsFor(st, marotte.ChatID(opened.Chat.ID)); len(got) != 1 {
		t.Errorf("the seeded chat's tab = %v, want it untouched", got)
	}
}

// Why `created` is on the response at all: a second open commits nothing, so it
// emits nothing, so a caller waiting for an event would wait forever.
func TestOpenTab_IsIdempotentAndSaysSo(t *testing.T) {
	store := newChats(t)
	mem, _, bus := newTabbedMembership(t, store)
	seedRecord(t, store, "c-open")

	first, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-open"}, "op-a")
	if err != nil {
		t.Fatalf("first open = %v", err)
	}
	second, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-open"}, "op-b")
	if err != nil {
		t.Fatalf("second open = %v", err)
	}

	if !first.Created {
		t.Error("the first open reported created:false")
	}
	if second.Created {
		t.Error("the second open reported created:true; one (kind, ref) is one tab")
	}
	if second.Subject.ID != first.Subject.ID {
		t.Errorf("the second open returned tab %q, want the open one %q", second.Subject.ID, first.Subject.ID)
	}
	if second.Version != first.Version {
		t.Errorf("version moved from %d to %d; an idempotent open commits nothing", first.Version, second.Version)
	}
	if got := len(bus.frames(t)); got != 1 {
		t.Errorf("bus saw %d frames, want 1: the idempotent open emits nothing", got)
	}
}

// The delete ordering seen from the open side: the record is the gate, so this is
// a 404 rather than a tab pointing at nothing.
func TestOpenTab_ForAChatThatIsGoneIsRefused(t *testing.T) {
	store := newChats(t)
	mem, st, _ := newTabbedMembership(t, store)

	_, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-never"}, "op-a")

	if statusOf(err) != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", statusOf(err), errText(err))
	}
	if !errors.Is(err, errOpenChatUnknown) {
		t.Errorf("error = %v, want errOpenChatUnknown", err)
	}
	if open, _ := st.List(); len(open) != 0 {
		t.Errorf("the refused open left %d tabs behind, want none", len(open))
	}
}

// goneAfterLookup is a chat store whose chat is deleted right after a read of it: a delete racing the open's save.
type goneAfterLookup struct {
	*chat.Store
	t *testing.T
}

func (g *goneAfterLookup) Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	c, found, err := g.Store.Lookup(ctx, id)
	if found {
		if _, dErr := g.Store.Delete(ctx, id, c.Record); dErr != nil {
			g.t.Fatalf("Setup: delete %s: %v", id, dErr)
		}
		g.Store.EndTeardown(id, nil)
	}
	return c, found, err
}

func TestOpenTab_AChatDeletedUnderTheOpenIsRefused(t *testing.T) {
	store := &goneAfterLookup{Store: newChats(t), t: t}
	seedRecord(t, store.Store, "c-raced")
	mem, st, bus := newTabbedMembership(t, store)

	_, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-raced"}, "op-a")

	if statusOf(err) != http.StatusNotFound || !errors.Is(err, errOpenChatUnknown) {
		t.Fatalf("OpenTab = %v (status %d), want the 404 errOpenChatUnknown", err, statusOf(err))
	}
	if open, _ := st.List(); len(open) != 0 {
		t.Errorf("the refused open left tabs %v, want none", open)
	}
	if got := len(bus.frames(t)); got != 0 {
		t.Errorf("bus saw %d frames, want none: nothing was committed", got)
	}
}

// A record that exists but cannot be read is not gone: the client reads a 404 as "deleted" and says
// so, so the gate answers a retryable 503 instead, for an open and for a create that requires it.
func TestRequireChat_AnUnreadableRecordIsA503(t *testing.T) {
	store := &unreadableChats{Store: newChats(t), unreadable: "c-unread"}
	seedRecord(t, store.Store, "c-unread")
	mem, st, _ := newTabbedMembership(t, store)

	_, openErr := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-unread"}, "op-a")
	_, createErr := mem.CreateChatAndOpen(t.Context(), &ChatCreate{
		ChatID:      "c-tangent",
		RequireChat: "c-unread",
		Init:        func(c *marotte.Chat) { c.Name = "Must not exist" },
	})

	for name, err := range map[string]error{"OpenTab": openErr, "CreateChatAndOpen": createErr} {
		if statusOf(err) != http.StatusServiceUnavailable || !errors.Is(err, errChatUnread) {
			t.Errorf("%s = %v (status %d), want the 503 unread chat", name, err, statusOf(err))
		}
	}
	if open, _ := st.List(); len(open) != 0 {
		t.Errorf("the refusals left tabs %v, want none", open)
	}
	if got := storedChatIDs(t, store.Store); len(got) != 1 {
		t.Errorf("chat records = %v, want only c-unread: the refused create minted nothing", got)
	}
}

// Why removed_ids is a LIST: a singular per-tab event would force either several
// frames sharing one version (the second reads as a duplicate) or several bumps
// for one mutation.
func TestCloseTab_AParentAndItsChildrenAreOneMutation(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	parent := createChat(t, mem, "op-parent")
	childA := openChild(t, mem, store, "c-child-a", parent.Subject.ID)
	childB := openChild(t, mem, store, "c-child-b", parent.Subject.ID)
	survivor := createChat(t, mem, "op-survivor")
	_, versionBefore := st.List()
	framesBefore := len(bus.frames(t))

	closed, version, err := mem.closeTab(t.Context(), parent.Subject.ID, "op-close", true, nil)
	if err != nil {
		t.Fatalf("CloseTab = %v", err)
	}

	want := []string{parent.Subject.ID, childA.Subject.ID, childB.Subject.ID}
	got := subjectIDs(closed)
	slices.Sort(got)
	wantSorted := slices.Clone(want)
	slices.Sort(wantSorted)
	if !slices.Equal(got, wantSorted) {
		t.Errorf("closed = %v, want the parent and both children %v", got, wantSorted)
	}
	if version != versionBefore+1 {
		t.Errorf("version went %d -> %d, want exactly one bump for one mutation", versionBefore, version)
	}
	frames := bus.frames(t)
	if len(frames)-framesBefore != 1 {
		t.Fatalf("the close emitted %d frames, want exactly 1", len(frames)-framesBefore)
	}
	last := frames[len(frames)-1]
	removed := slices.Clone(last.RemovedIDs)
	slices.Sort(removed)
	if !slices.Equal(removed, wantSorted) {
		t.Errorf("removed_ids = %v, want every id that went %v", last.RemovedIDs, wantSorted)
	}
	if last.Version != version {
		t.Errorf("frame version = %d, want the version the mutation committed (%d)", last.Version, version)
	}
	if !slices.Equal(last.Order, []string{survivor.Subject.ID}) {
		t.Errorf("frame order = %v, want the one surviving tab %q", last.Order, survivor.Subject.ID)
	}
}

// Two devices can close the same tab, and an empty closed list already says
// nothing happened.
func TestCloseTab_AnIdThatIsNotOpenIsNotAnError(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	createChat(t, mem, "op-a")
	_, before := st.List()

	closed, version, err := mem.closeTab(t.Context(), "not-open", "op-close", true, nil)
	if err != nil {
		t.Fatalf("closing an absent id = %v, want no error", err)
	}
	if len(closed) != 0 {
		t.Errorf("closed = %v, want nothing", subjectIDs(closed))
	}
	if version != before {
		t.Errorf("version went %d -> %d, want it unchanged", before, version)
	}
	if got := len(bus.frames(t)); got != 1 {
		t.Errorf("bus saw %d frames, want the 1 from the create only", got)
	}
}

// The × kills the work; the record survives, because a closed chat is a chat
// without a tab and reopening it loads everything back.
func TestCloseTab_AChatTabRunsTheTeardownAndKeepsTheRecord(t *testing.T) {
	store := newChats(t)
	st := openTabs(t, store)
	var tornDown []marotte.ChatID
	mem := newMembership(&membershipDeps{
		Teardown: &recordingTeardown{},
		Chats:    store, Tabs: st, Bus: &tabBus{},
		CloseChat: func(_ context.Context, id marotte.ChatID, _ bool) { tornDown = append(tornDown, id) },
	})
	opened := createChat(t, mem, "op-a")

	if _, _, err := mem.closeTab(t.Context(), opened.Subject.ID, "op-close", true, nil); err != nil {
		t.Fatalf("CloseTab = %v", err)
	}

	if !slices.Equal(tornDown, []marotte.ChatID{marotte.ChatID(opened.Chat.ID)}) {
		t.Errorf("teardown ran for %v, want exactly the closed chat %q", tornDown, opened.Chat.ID)
	}
	if _, ok, _ := store.Lookup(t.Context(), marotte.ChatID(opened.Chat.ID)); !ok {
		t.Error("closing the tab deleted the chat record; only delete_chat may do that")
	}
}

// Only the page's own close_tab is a person's close, the one that stops the chat's runs; an API caller's is not.
func TestCmdCloseTab_OnlyThePagesCloseIsAPersons(t *testing.T) {
	for _, tc := range []struct {
		from *marotte.Caller
		name string
		want bool
	}{
		{name: "page", want: true},
		{name: "api_caller", from: &marotte.Caller{Label: "script"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newChats(t)
			var byPerson []bool
			mem := newMembership(&membershipDeps{
				Teardown: &recordingTeardown{},
				Chats:    store, Tabs: openTabs(t, store), Bus: &tabBus{},
				CloseChat: func(_ context.Context, _ marotte.ChatID, stopRuns bool) { byPerson = append(byPerson, stopRuns) },
			})
			opened := createChat(t, mem, "op-a")
			payload, err := json.Marshal(marotte.CloseTabCommand{ID: opened.Subject.ID, OpID: "op-close"})
			if err != nil {
				t.Fatal(err)
			}

			if _, err := cmdCloseTab(t.Context(), mem, &marotte.ClientCommand{Payload: payload, From: tc.from}); err != nil {
				t.Fatalf("cmdCloseTab = %v", err)
			}

			if !slices.Equal(byPerson, []bool{tc.want}) {
				t.Errorf("the teardown saw byPerson %v, want [%v]", byPerson, tc.want)
			}
		})
	}
}

// A run tab keeps its run, and a kept run gives the purge no time to wake at, so the close of its tab wakes it.
func TestCloseTab_ARunTabCloseWakesRetention(t *testing.T) {
	store := newChats(t)
	mem := newMembership(&membershipDeps{Teardown: &recordingTeardown{}, Chats: store, Tabs: openTabs(t, store), Bus: &tabBus{}, Runs: &fakeRunOwner{}})
	wakes := 0
	mem.SetRetentionWake(func() { wakes++ })
	opened, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}, "op-run")
	if err != nil {
		t.Fatalf("OpenTab(run) = %v", err)
	}
	if _, err := mem.AdmitRunPurge(t.Context(), "wf_1", ""); err == nil {
		t.Fatal("AdmitRunPurge(wf_1) admitted with its tab open, want a refusal")
	}

	if _, _, err := mem.closeTab(t.Context(), opened.Subject.ID, "op-close", true, nil); err != nil {
		t.Fatalf("CloseTab = %v", err)
	}
	if wakes != 1 {
		t.Errorf("retention was woken %d times by a run-tab close, want 1", wakes)
	}
	done, err := mem.AdmitRunPurge(t.Context(), "wf_1", "")
	if err != nil {
		t.Fatalf("AdmitRunPurge(wf_1) refused after its tab closed: %v, want it admitted", err)
	}
	done()
}

// An admitted purge holds the run until its delete returns: a run-tab open in that
// window is refused, and the same open succeeds once the purge reports done.
func TestOpenTab_ARunBeingPurgedIsRefusedUntilThePurgeIsDone(t *testing.T) {
	store := newChats(t)
	mem := newMembership(&membershipDeps{Teardown: &recordingTeardown{}, Chats: store, Tabs: openTabs(t, store), Bus: &tabBus{}, Runs: &fakeRunOwner{}})
	spec := marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}
	done, err := mem.AdmitRunPurge(t.Context(), "wf_1", "")
	if err != nil {
		t.Fatalf("AdmitRunPurge(wf_1) refused with no tab open: %v, want it admitted", err)
	}

	_, err = mem.OpenTab(t.Context(), spec, "op-during")
	if !errors.Is(err, errRunPurging) {
		t.Errorf("OpenTab(run) during its purge = %v, want %v", err, errRunPurging)
	}
	if _, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_2"}, "op-other"); err != nil {
		t.Errorf("OpenTab(another run) during wf_1's purge = %v, want nil", err)
	}

	done()
	if _, err := mem.OpenTab(t.Context(), spec, "op-after"); err != nil {
		t.Errorf("OpenTab(run) after its purge reported done = %v, want nil", err)
	}
}

// resumeCreate is resume_session's create: a fresh chat bound to an existing session.
func resumeCreate(opID, sessionID string) *ChatCreate {
	return &ChatCreate{OpID: opID, Init: func(c *marotte.Chat) { c.RecordSession(sessionID) }}
}

func newClaimsMembership(t *testing.T, claims sessionClaims) *Membership {
	t.Helper()
	store := newChats(t)
	if claims == nil {
		claims = store
	}
	return newMembership(&membershipDeps{Teardown: &recordingTeardown{}, Chats: store, Tabs: openTabs(t, store), Bus: &tabBus{}, Sessions: claims})
}

// No chat keeps a finished run: one whose launching session a chat holds is admitted, and the run tab is still
// refused until the removal is done.
func TestAdmitRunPurge_AdmitsARunWhoseSessionAChatHolds(t *testing.T) {
	mem := newClaimsMembership(t, nil)
	if _, err := mem.CreateChatAndOpen(t.Context(), resumeCreate("op-resume", "sess_run")); err != nil {
		t.Fatalf("Setup: CreateChatAndOpen(resume sess_run) = %v", err)
	}

	done, err := mem.AdmitRunPurge(t.Context(), "wf_1", "sess_run")
	if err != nil {
		t.Fatalf("AdmitRunPurge(wf_1, sess_run) = %v, want it admitted: a chat's finished run ages out", err)
	}
	defer done()

	if _, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}, "op-tab"); !errors.Is(err, errRunPurging) {
		t.Errorf("OpenTab(wf_1) during its removal = %v, want %v", err, errRunPurging)
	}
}

// A removal never takes the run's launching session, so a chat binding that session while the run is removed is
// not refused.
func TestCreateChatAndOpen_BindsASessionWhoseRunIsBeingRemoved(t *testing.T) {
	mem := newClaimsMembership(t, nil)
	done, err := mem.AdmitRunPurge(t.Context(), "wf_1", "sess_run")
	if err != nil {
		t.Fatalf("Setup: AdmitRunPurge(wf_1, sess_run) = %v, want it admitted", err)
	}
	defer done()

	opened, err := mem.CreateChatAndOpen(t.Context(), resumeCreate("op-during", "sess_run"))
	if err != nil {
		t.Fatalf("CreateChatAndOpen(resume sess_run) during its run's removal = %v, want nil", err)
	}
	if got := opened.Chat.ACPSessionID; got != "sess_run" {
		t.Errorf("the resume bound %q, want sess_run", got)
	}
}

// The record is the delete's admission barrier: a bridge that opens after the teardown
// started would otherwise outlive the chat. The teardown is driven from the chain captured
// with the record and is attributed to the user's delete.
func TestDeleteChatAndCloseTabs_RemovesTheRecordBeforeTheTeardown(t *testing.T) {
	store := newChats(t)
	mem, _, _, td := newTornDownMembership(t, store)
	opened := createChat(t, mem, "op-a")
	chatID := marotte.ChatID(opened.Chat.ID)
	if _, err := store.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
		c.RecordSession("sess-old")
		c.RecordSession("sess-current")
		return true
	}); err != nil {
		t.Fatalf("Setup: seed the chain: %v", err)
	}
	recordAtTeardown := true
	td.onByChain = func() { _, recordAtTeardown, _ = store.Lookup(context.Background(), chatID) }

	if err := mem.DeleteChatAndCloseTabs(t.Context(), chatID, "op-del", nil, pressAt(t.Context(), mem, chatID)); err != nil {
		t.Fatalf("DeleteChatAndCloseTabs = %v", err)
	}

	td.mu.Lock()
	gotChain, ran := td.deletedByChain[chatID]
	cause := td.causes[chatID]
	td.mu.Unlock()
	if !ran {
		t.Fatalf("DeleteChatAndCloseTabs(%q) ran no by-chain teardown", chatID)
	}
	if recordAtTeardown {
		t.Error("the chat record still existed when the teardown ran; the record must go first")
	}
	if want := []string{"sess-old", "sess-current"}; !slices.Equal(gotChain, want) {
		t.Errorf("teardown chain = %v, want the record's %v", gotChain, want)
	}
	if cause != RunStopChatDeleted {
		t.Errorf("teardown cause = %v, want RunStopChatDeleted", cause)
	}
}

// A delete that cannot remove the record leaves the chat working: tearing its sessions
// down first would strand a record that points at nothing.
func TestDeleteChatAndCloseTabs_AFailedDeleteTearsNothingDown(t *testing.T) {
	store := &failingSaves{Store: newChats(t)}
	mem, st, _, td := newTornDownMembership(t, store)
	opened := createChat(t, mem, "op-a")
	chatID := marotte.ChatID(opened.Chat.ID)
	store.fail.Store(true)

	if err := mem.DeleteChatAndCloseTabs(t.Context(), chatID, "op-del", nil, pressAt(t.Context(), mem, chatID)); statusOf(err) != http.StatusInternalServerError {
		t.Fatalf("DeleteChatAndCloseTabs with a refused delete = status %d (%s), want 500", statusOf(err), errText(err))
	}

	td.mu.Lock()
	torn := len(td.deletedByChain) + len(td.closed)
	td.mu.Unlock()
	if torn != 0 {
		t.Errorf("teardowns after a refused delete = %d, want none", torn)
	}
	if got := tabIDsFor(st, chatID); !slices.Contains(got, opened.Subject.ID) {
		t.Errorf("tabs after a refused delete = %v, want the chat's tab %q kept", got, opened.Subject.ID)
	}
}

// A header that is present but undecodable holds the session chain the teardown needs, so
// removing it would strand the chat's runs and KAS sessions with nothing left to name them.
func TestDeleteChatAndCloseTabs_AnUndecodableRecordIsKept(t *testing.T) {
	dir := t.TempDir()
	store, err := chattest.Open(t, dir)
	if err != nil {
		t.Fatalf("Setup: chat.NewStore: %v", err)
	}
	mem, st, _, td := newTornDownMembership(t, store)
	opened := createChat(t, mem, "op-a")
	chatID := marotte.ChatID(opened.Chat.ID)
	if _, err := store.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
		c.RecordSession("sess-a")
		return true
	}); err != nil {
		t.Fatalf("Setup: seed the chain: %v", err)
	}
	testsupport.SpoilChatHead(t, dir, string(chatID))

	if err := mem.DeleteChatAndCloseTabs(t.Context(), chatID, "op-del", nil, pressAt(t.Context(), mem, chatID)); statusOf(err) != http.StatusInternalServerError {
		t.Fatalf("DeleteChatAndCloseTabs(%q) with an undecodable header = status %d (%s), want 500", chatID, statusOf(err), errText(err))
	}

	if testsupport.ChatHead(t, dir, string(chatID)) == "" {
		t.Error("the record is gone after the refused delete, want it kept")
	}
	td.mu.Lock()
	torn := len(td.deletedByChain) + len(td.closed)
	td.mu.Unlock()
	if torn != 0 {
		t.Errorf("teardowns after a refused delete = %d, want none", torn)
	}
	if got := tabIDsFor(st, chatID); !slices.Contains(got, opened.Subject.ID) {
		t.Errorf("tabs after a refused delete = %v, want the chat's tab %q kept", got, opened.Subject.ID)
	}
}

// The exact-set check is the whole precondition: a version precondition would refuse
// this drag, because a pin elsewhere bumps the version without changing the order.
func TestReorderTabs_AcceptedWhileAnUnrelatedPinBumpedTheVersion(t *testing.T) {
	store := newChats(t)
	mem, st, _ := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	b := createChat(t, mem, "op-b")
	c := createChat(t, mem, "op-c")

	dragged := []string{c.Subject.ID, a.Subject.ID, b.Subject.ID}
	pinnedVersion, err := mem.setPinned(t.Context(), b.Subject.ID, true, nil, "op-pin")
	if err != nil {
		t.Fatalf("SetPinned = %v", err)
	}

	version, err := mem.reorderTabs(t.Context(), dragged, "op-drag")
	if err != nil {
		t.Fatalf("ReorderTabs after an unrelated pin = %v, want it ACCEPTED (%s)", err, errText(err))
	}

	if version != pinnedVersion+1 {
		t.Errorf("version went %d -> %d, want one bump", pinnedVersion, version)
	}
	open, _ := st.List()
	if got := subjectIDs(open); !slices.Equal(got, dragged) {
		t.Errorf("order = %v, want the arrangement the drag committed %v", got, dragged)
	}
}

// All four refusals share one sentinel and one status, because the client's answer to
// every one of them is identical: re-list, never re-send.
func TestReorderTabs_RefusalShapes(t *testing.T) {
	store := newChats(t)
	mem, st, _ := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	b := createChat(t, mem, "op-b")
	c := createChat(t, mem, "op-c")
	want := []string{a.Subject.ID, b.Subject.ID, c.Subject.ID}
	_, versionBefore := st.List()

	cases := []struct {
		desc  string
		order []string
	}{
		{desc: "a short list, which is what a client that dropped a tab would send", order: []string{a.Subject.ID, b.Subject.ID}},
		{desc: "a long list naming a tab that is not open", order: []string{a.Subject.ID, b.Subject.ID, c.Subject.ID, "ghost"}},
		{desc: "an id that is not open", order: []string{a.Subject.ID, b.Subject.ID, "ghost"}},
		{desc: "the same id twice", order: []string{a.Subject.ID, b.Subject.ID, b.Subject.ID}},
		{desc: "an empty order against a non-empty set", order: nil},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			_, err := mem.reorderTabs(t.Context(), tc.order, "op-drag")

			if statusOf(err) != http.StatusConflict {
				t.Fatalf("status = %d, want 409 (%s)", statusOf(err), errText(err))
			}
			if !errors.Is(err, tabs.ErrOrderMismatch) {
				t.Errorf("error = %v, want tabs.ErrOrderMismatch", err)
			}
			open, version := st.List()
			if got := subjectIDs(open); !slices.Equal(got, want) {
				t.Errorf("a refused reorder changed the order to %v, want %v unchanged", got, want)
			}
			if version != versionBefore {
				t.Errorf("a refused reorder moved the version to %d, want %d", version, versionBefore)
			}
		})
	}
}

// A tab dragged back where it started is not news: no version bump, no frame.
func TestReorderTabs_AnIdenticalOrderCommitsNothing(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	b := createChat(t, mem, "op-b")
	_, before := st.List()
	framesBefore := len(bus.frames(t))

	version, err := mem.reorderTabs(t.Context(), []string{a.Subject.ID, b.Subject.ID}, "op-drag")
	if err != nil {
		t.Fatalf("ReorderTabs = %v", err)
	}

	if version != before {
		t.Errorf("version went %d -> %d for an unchanged order", before, version)
	}
	if got := len(bus.frames(t)) - framesBefore; got != 0 {
		t.Errorf("an unchanged order emitted %d frames, want 0", got)
	}
}

// A drop between sections is one command: one version bump and one frame carrying both the
// subject's new pin and the order it landed in.
func TestSetPinned_WithAnOrderEmitsOneFrameWithTheSubjectAndTheOrder(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	b := createChat(t, mem, "op-b")
	c := createChat(t, mem, "op-c")
	_, before := st.List()
	mark := len(bus.frames(t))

	order := []string{c.Subject.ID, a.Subject.ID, b.Subject.ID}
	version, err := mem.setPinned(t.Context(), c.Subject.ID, true, order, "op-drop")
	if err != nil {
		t.Fatalf("setPinned with an order = %v", err)
	}

	if version != before+1 {
		t.Errorf("version went %d -> %d, want one bump", before, version)
	}
	frames := bus.frames(t)[mark:]
	if len(frames) != 1 {
		t.Fatalf("emitted %d frames, want 1: %+v", len(frames), frames)
	}
	f := frames[0]
	if f.Changed == nil || f.Changed.ID != c.Subject.ID || !f.Changed.Pinned {
		t.Errorf("frame changed = %+v, want %q pinned", f.Changed, c.Subject.ID)
	}
	if !slices.Equal(f.Order, order) {
		t.Errorf("frame order = %v, want %v", f.Order, order)
	}
	if f.Version != version || f.OpID != "op-drop" {
		t.Errorf("frame version %d op %q, want %d op-drop", f.Version, f.OpID, version)
	}
}

// An order the server no longer holds is the reorder's 409, and the pin it rode with is not
// applied: the client rolls the drop back whole.
func TestSetPinned_WithAStaleOrderIs409AndPinsNothing(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	b := createChat(t, mem, "op-b")
	_, before := st.List()
	mark := len(bus.frames(t))

	_, err := mem.setPinned(t.Context(), b.Subject.ID, true, []string{b.Subject.ID, a.Subject.ID, "ghost"}, "op-drop")

	if statusOf(err) != http.StatusConflict || !errors.Is(err, tabs.ErrOrderMismatch) {
		t.Fatalf("status = %d err %v, want 409 ErrOrderMismatch", statusOf(err), err)
	}
	open, v := st.List()
	if v != before || open[1].Pinned {
		t.Errorf("version %d pinned %v, want %d and nothing pinned", v, open[1].Pinned, before)
	}
	if n := len(bus.frames(t)) - mark; n != 0 {
		t.Errorf("a refused drop emitted %d frames, want none", n)
	}
}

// An unopen id is refused here but not on close, because answering success would
// claim a tab that does not exist is pinned.
func TestSetPinned_IdempotentInBothDirections(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")

	first, err := mem.setPinned(t.Context(), a.Subject.ID, true, nil, "op-pin")
	if err != nil {
		t.Fatalf("SetPinned = %v", err)
	}
	again, err := mem.setPinned(t.Context(), a.Subject.ID, true, nil, "op-pin-again")
	if err != nil {
		t.Fatalf("repeat SetPinned = %v", err)
	}
	if again != first {
		t.Errorf("version went %d -> %d for a repeat pin, want it unchanged", first, again)
	}

	_, err = mem.setPinned(t.Context(), "not-open", true, nil, "op-pin-ghost")
	if statusOf(err) != http.StatusNotFound {
		t.Errorf("status = %d for a pin on an absent tab, want 404 (%s)", statusOf(err), errText(err))
	}

	frames := bus.frames(t)
	pins := 0
	for _, f := range frames {
		if f.Changed != nil && f.Changed.ID == a.Subject.ID && f.Changed.Pinned {
			pins++
		}
	}
	if pins != 1 {
		t.Errorf("saw %d pinned frames for %q, want exactly 1", pins, a.Subject.ID)
	}
	open, _ := st.List()
	if i := indexOfTab(open, a.Subject.ID); i < 0 || !open[i].Pinned {
		t.Errorf("the tab is not pinned in the store: %+v", open)
	}
}

// A reparent is the one mutation that reassigns Parent, and it lives here for the
// same reason a pin does: the emit must be serialized behind the commit. The
// frame carries Order beside Changed because the row moved; a repeat carries
// nothing, because nothing committed.
func TestReparent_EmitsOneFrameWithOrderAndIsSilentOnARepeat(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	b := createChat(t, mem, "op-b")
	spec, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindSpec, Ref: ".kiro/specs/x"}, "op-spec")
	if err != nil {
		t.Fatalf("Setup: OpenTab(spec) = %v", err)
	}
	framesBefore := len(bus.frames(t))

	moved, version, err := mem.reparent(t.Context(), spec.Subject.ID, a.Subject.ID, "op-move")
	if err != nil {
		t.Fatalf("Reparent = %v", err)
	}
	if moved.ID != spec.Subject.ID || moved.Parent != a.Subject.ID {
		t.Errorf("Reparent returned %+v, want %q under %q", moved, spec.Subject.ID, a.Subject.ID)
	}
	frames := bus.frames(t)
	if got := len(frames) - framesBefore; got != 1 {
		t.Fatalf("a reparent emitted %d frames, want exactly 1", got)
	}
	frame := frames[len(frames)-1]
	if frame.Changed == nil || frame.Changed.ID != spec.Subject.ID || frame.Changed.Parent != a.Subject.ID {
		t.Errorf("frame.Changed = %+v, want the spec tab under %q", frame.Changed, a.Subject.ID)
	}
	wantOrder := []string{a.Subject.ID, spec.Subject.ID, b.Subject.ID}
	if !slices.Equal(frame.Order, wantOrder) {
		t.Errorf("frame.Order = %v, want %v: the row moved behind its new parent", frame.Order, wantOrder)
	}
	if frame.Version != version || frame.OpID != "op-move" {
		t.Errorf("frame = (v%d, op %q), want (v%d, op %q)", frame.Version, frame.OpID, version, "op-move")
	}

	again, repeatVersion, err := mem.reparent(t.Context(), spec.Subject.ID, a.Subject.ID, "op-move-again")
	if err != nil {
		t.Fatalf("repeat Reparent = %v", err)
	}
	if repeatVersion != version || again.Parent != a.Subject.ID {
		t.Errorf("repeat Reparent = (v%d, parent %q), want (v%d, %q) unchanged", repeatVersion, again.Parent, version, a.Subject.ID)
	}
	if got := len(bus.frames(t)) - framesBefore; got != 1 {
		t.Errorf("a repeat reparent emitted %d more frames, want 0", got-1)
	}
	open, _ := st.List()
	if got := subjectIDs(open); !slices.Equal(got, wantOrder) {
		t.Errorf("store order = %v, want %v", got, wantOrder)
	}
}

// A rename moves every editor and web tab at or under the renamed path, one frame per tab, and
// leaves every other tab alone; a ref keeps its own spelling (with or without the leading slash).
func TestFollowRename_RetargetsEditorAndWebTabsAtOrUnderThePath(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	chatTab := createChat(t, mem, "op-chat")
	open := func(kind marotte.TabKind, ref string) string {
		t.Helper()
		got, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: kind, Ref: ref}, "")
		if err != nil {
			t.Fatalf("Setup: OpenTab(%s %s) = %v", kind, ref, err)
		}
		return got.Subject.ID
	}
	x := open(marotte.TabKindEditor, "/workspace/a/x.md")
	y := open(marotte.TabKindWeb, "workspace/a/y.html")
	z := open(marotte.TabKindEditor, "/workspace/a/sub/z.md")
	bx := open(marotte.TabKindEditor, "/workspace/b/x.md")
	near := open(marotte.TabKindEditor, "/workspace/a/x.md.bak")
	refOf := func(id string) string {
		t.Helper()
		tabsNow, _ := st.List()
		i := indexOfTab(tabsNow, id)
		if i < 0 {
			t.Fatalf("tab %q is not open", id)
		}
		return tabsNow[i].Ref
	}

	framesBefore := len(bus.frames(t))
	mem.FollowRename(t.Context(), "/workspace/a/x.md", "/workspace/a/w.md")
	frames := bus.frames(t)[framesBefore:]
	if len(frames) != 1 || frames[0].Changed == nil || frames[0].Changed.ID != x || frames[0].Changed.Ref != "/workspace/a/w.md" {
		t.Fatalf("a file rename emitted %+v, want one frame moving %q to /workspace/a/w.md", frames, x)
	}
	if refOf(near) != "/workspace/a/x.md.bak" {
		t.Errorf("a sibling sharing the name's prefix moved to %q", refOf(near))
	}

	_, before := st.List()
	framesBefore = len(bus.frames(t))
	mem.FollowRename(t.Context(), "workspace/a/", "/workspace/c")
	frames = bus.frames(t)[framesBefore:]
	want := map[string]string{
		x: "/workspace/c/w.md", y: "workspace/c/y.html", z: "/workspace/c/sub/z.md", near: "/workspace/c/x.md.bak",
	}
	if len(frames) != len(want) {
		t.Fatalf("a folder rename emitted %d frames, want %d: one per moved tab", len(frames), len(want))
	}
	for i, f := range frames {
		if f.Changed == nil || f.Version != before+uint64(i)+1 || len(f.RemovedIDs) != 0 {
			t.Errorf("frame %d = %+v, want Changed at v%d", i, f, before+uint64(i)+1)
		}
	}
	for id, ref := range want {
		if got := refOf(id); got != ref {
			t.Errorf("tab %q ref = %q, want %q", id, got, ref)
		}
	}
	if refOf(bx) != "/workspace/b/x.md" || refOf(chatTab.Subject.ID) != chatTab.Chat.ID {
		t.Errorf("an unrelated tab moved: %q, %q", refOf(bx), refOf(chatTab.Subject.ID))
	}
}

// A web tab already at the destination is closed first, in its own frame, so the moved tab takes its ref. An editor
// tab there is never closed, since that would drop its unsaved text (the rename refuses it beforehand,
// EditorTabAt): the moving editor tab is refused by Retarget and stays.
func TestFollowRename_ClosesAWebTabAtTheDestinationAndNeverAnEditorTab(t *testing.T) {
	store := newChats(t)
	mem, st, bus := newTabbedMembership(t, store)
	open := func(kind marotte.TabKind, ref string) string {
		t.Helper()
		got, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: kind, Ref: ref}, "")
		if err != nil {
			t.Fatalf("Setup: OpenTab(%s %s) = %v", kind, ref, err)
		}
		return got.Subject.ID
	}
	web := open(marotte.TabKindWeb, "/workspace/a.html")
	webHolder := open(marotte.TabKindWeb, "/workspace/b.html")
	editor := open(marotte.TabKindEditor, "/workspace/a.md")
	editorHolder := open(marotte.TabKindEditor, "/workspace/b.md")
	framesBefore := len(bus.frames(t))

	mem.FollowRename(t.Context(), "/workspace/a.html", "/workspace/b.html")

	frames := bus.frames(t)[framesBefore:]
	if len(frames) != 2 {
		t.Fatalf("emitted %d frames, want 2 (the close, then the retarget): %+v", len(frames), frames)
	}
	if !slices.Equal(frames[0].RemovedIDs, []string{webHolder}) {
		t.Errorf("first frame RemovedIDs = %v, want [%s]", frames[0].RemovedIDs, webHolder)
	}
	if frames[1].Changed == nil || frames[1].Changed.ID != web || frames[1].Changed.Ref != "/workspace/b.html" {
		t.Errorf("second frame Changed = %+v, want %q at /workspace/b.html", frames[1].Changed, web)
	}

	framesBefore = len(bus.frames(t))
	mem.FollowRename(t.Context(), "/workspace/a.md", "/workspace/b.md")
	if got := bus.frames(t)[framesBefore:]; len(got) != 0 {
		t.Errorf("a rename onto an editor tab's path emitted %+v, want nothing", got)
	}
	tabsNow, _ := st.List()
	refs := map[string]string{}
	for _, tb := range tabsNow {
		refs[tb.ID] = tb.Ref
	}
	if refs[editorHolder] != "/workspace/b.md" || refs[editor] != "/workspace/a.md" {
		t.Errorf("editor refs = %q, %q, want both left where they were", refs[editor], refs[editorHolder])
	}
	if _, ok := refs[webHolder]; ok || refs[web] != "/workspace/b.html" {
		t.Errorf("web tabs = %v, want the holder closed and the mover at /workspace/b.html", refs)
	}
}

// EditorTabAt is true for an editor tab at or under the path in either spelling, never for a web tab or a sibling
// sharing the name's prefix.
func TestEditorTabAt_MatchesAnEditorTabAtOrUnderThePath(t *testing.T) {
	store := newChats(t)
	mem, _, _ := newTabbedMembership(t, store)
	for _, spec := range []marotte.OpenTab{
		{Kind: marotte.TabKindEditor, Ref: "workspace/a/x.md"},
		{Kind: marotte.TabKindWeb, Ref: "/workspace/w.html"},
		{Kind: marotte.TabKindEditor, Ref: "/workspace/b.md.bak"},
	} {
		if _, err := mem.OpenTab(t.Context(), spec, ""); err != nil {
			t.Fatalf("Setup: OpenTab(%+v) = %v", spec, err)
		}
	}
	for p, want := range map[string]bool{
		"/workspace/a/x.md": true, "/workspace/a": true, "workspace/a/": true,
		"/workspace/w.html": false, "/workspace/b.md": false, "/workspace/a/y.md": false,
	} {
		if got := mem.EditorTabAt(p); got != want {
			t.Errorf("EditorTabAt(%q) = %v, want %v", p, got, want)
		}
	}
}

// The three refusals a reparent can answer, each with its own status: 404 for a
// tab that is not open (a statement about a tab, like a pin), 409 for a parent
// that is not an open chat tab, 409 for a parent inside the tab's own subtree.
// None of them commits or emits.
func TestReparent_RefusesAnAbsentTabANonChatParentAndACycle(t *testing.T) {
	store := newChats(t)
	mem, _, bus := newTabbedMembership(t, store)
	a := createChat(t, mem, "op-a")
	editor, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/workspace/a.go"}, "op-editor")
	if err != nil {
		t.Fatalf("Setup: OpenTab(editor) = %v", err)
	}
	tangent, err := mem.CreateChatAndOpen(t.Context(), &ChatCreate{
		OpID:       "op-tangent",
		ParentChat: marotte.ChatID(a.Chat.ID),
		Init:       func(c *marotte.Chat) { c.Name = marotte.DefaultChatName },
	})
	if err != nil {
		t.Fatalf("Setup: CreateChatAndOpen(tangent) = %v", err)
	}
	_, before := mem.tabs.List()
	framesBefore := len(bus.frames(t))

	cases := []struct {
		desc       string
		id, parent string
		want       int
	}{
		{desc: "an absent tab", id: "ghost", parent: a.Subject.ID, want: http.StatusNotFound},
		{desc: "a parent that is not open", id: editor.Subject.ID, parent: "ghost", want: http.StatusConflict},
		{desc: "a parent that is an editor", id: a.Subject.ID, parent: editor.Subject.ID, want: http.StatusConflict},
		{desc: "a chat under its own tangent", id: a.Subject.ID, parent: tangent.Subject.ID, want: http.StatusConflict},
		{desc: "a chat under itself", id: a.Subject.ID, parent: a.Subject.ID, want: http.StatusConflict},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			_, _, err := mem.reparent(t.Context(), tc.id, tc.parent, "op-"+tc.desc)

			if statusOf(err) != tc.want {
				t.Errorf("Reparent(%q, %q) status = %d, want %d (%s)", tc.id, tc.parent, statusOf(err), tc.want, errText(err))
			}
		})
	}
	if _, after := mem.tabs.List(); after != before {
		t.Errorf("version went %d -> %d across refusals, want it unchanged", before, after)
	}
	if got := len(bus.frames(t)) - framesBefore; got != 0 {
		t.Errorf("refused reparents emitted %d frames, want 0", got)
	}
}

// seedRecord puts a chat in the store without a tab, which is what every chat the
// user has closed looks like. Distinct from rewind_test.go's seedChat, which seeds a
// transcript a rewind can revert to.
func seedRecord(t *testing.T, store *chat.Store, id marotte.ChatID) {
	t.Helper()
	if _, err := store.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name = string(id)
		return true
	}); err != nil {
		t.Fatalf("seed %q: %v", id, err)
	}
}

func openChild(t *testing.T, mem *Membership, store *chat.Store, id marotte.ChatID, parentTab string) TabOpened {
	t.Helper()
	seedRecord(t, store, id)
	opened, err := mem.OpenTab(t.Context(),
		marotte.OpenTab{Kind: marotte.TabKindChat, Ref: string(id), Parent: parentTab}, "op-child")
	if err != nil {
		t.Fatalf("open child %q: %v", id, err)
	}
	return opened
}

// fillTabs opens n EDITOR tabs, which need no chat record, so a capacity test is
// about capacity.
func fillTabs(t *testing.T, mem *Membership, n int) {
	t.Helper()
	open, _ := mem.tabs.List()
	for i := len(open); i < n; i++ {
		if _, err := mem.OpenTab(t.Context(),
			marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: fmt.Sprintf("/workspace/f%d.go", i)}, ""); err != nil {
			t.Fatalf("fill tab %d: %v", i, err)
		}
	}
}

func storedChatIDs(t *testing.T, store *chat.Store) []marotte.ChatID {
	t.Helper()
	var out []marotte.ChatID
	headers, err := store.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, h := range headers {
		out = append(out, marotte.ChatID(h.ID))
	}
	slices.Sort(out)
	return out
}

// TestDeleteChatAndCloseTabs_AnswersBeforeTheTeardownEnds pins that the delete answers once the record is gone: its
// teardown's engine calls can outlast the browser's request budget while kiro-cli stalls, and must still finish.
func TestDeleteChatAndCloseTabs_AnswersBeforeTheTeardownEnds(t *testing.T) {
	store := newChats(t)
	st := openTabs(t, store)
	td := &recordingTeardown{}
	life := &fakeLife{}
	t.Cleanup(life.wg.Wait)
	mem := newMembership(&membershipDeps{Chats: store, Tabs: st, Bus: &tabBus{}, Teardown: td, Lifecycle: life})
	opened := createChat(t, mem, "op-a")
	chatID := marotte.ChatID(opened.Chat.ID)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	td.onByChain = func() { <-gate }

	answered := make(chan error, 1)
	go func() {
		answered <- mem.DeleteChatAndCloseTabs(t.Context(), chatID, "op-del", nil, pressAt(t.Context(), mem, chatID))
	}()
	select {
	case err := <-answered:
		if err != nil {
			t.Fatalf("DeleteChatAndCloseTabs = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("DeleteChatAndCloseTabs is still waiting on the teardown, want it to answer once the record is gone")
	}
	if _, ok, _ := store.Lookup(t.Context(), chatID); ok {
		t.Error("the delete answered with the record still there")
	}
	release()
	if !testsupport.Await(func() bool {
		td.mu.Lock()
		defer td.mu.Unlock()
		_, ran := td.deletedByChain[chatID]
		return ran
	}) {
		t.Fatal("the teardown never finished after the delete answered")
	}
}
