package command

// The retention-off close escalation: a close_tab leaving a chat tabless deletes its record in the
// same operation, and the teardown runs on state captured before the record went.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// escalationHost is everything a close-escalation case reads back: the
// coordinator, the two stores, the bus both stores broadcast on, the recording
// teardown, and the liveness of the context each delete-grade teardown ran
// under (the roll-forward cases assert it survived the request's cancellation).
type escalationHost struct {
	mem         *Membership
	st          *tabs.Store
	bus         *tabBus
	store       chatStore
	teardown    *recordingTeardown
	recordSeen  map[marotte.ChatID]bool
	teardownCtx []error
}

// newEscalationHost wires a coordinator with the escalation seams: the given
// retention read, a delete grade that records the captured chain plus whether
// the record still existed when it ran, and a close grade that records the id.
func newEscalationHost(t *testing.T, store chatStore, retention retentionRead) *escalationHost {
	t.Helper()
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("open tab store: %v", err)
	}
	return newEscalationHostOver(store, st, retention)
}

func newEscalationHostOver(store chatStore, tabSet TabSet, retention retentionRead) *escalationHost {
	bus := &tabBus{}
	h := &escalationHost{
		st:         nil,
		bus:        bus,
		store:      store,
		teardown:   &recordingTeardown{},
		recordSeen: make(map[marotte.ChatID]bool),
	}
	if realStore, ok := tabSet.(*tabs.Store); ok {
		h.st = realStore
	}
	h.mem = newMembership(&membershipDeps{
		Chats:    withKeep(store),
		Tabs:     tabSet,
		Bus:      bus,
		Runs:     &fakeRunOwner{},
		Teardown: h.teardown,
		CloseChat: func(ctx context.Context, chatID marotte.ChatID, stop *chat.Claim) {
			h.teardown.CloseChatState(ctx, chatID, stop)
		},
		DeleteChat: func(ctx context.Context, chatID marotte.ChatID, chain []string, _ RunStopCause) {
			_, exists, _ := store.Lookup(ctx, chatID)
			h.recordSeen[chatID] = exists
			h.teardownCtx = append(h.teardownCtx, ctx.Err())
			h.teardown.DeleteChatStateByChain(ctx, chatID, chain, RunStopTabClosed)
		},
		Retention: retention,
	})
	return h
}

// seedSessionedRecord seeds a chat whose record carries a session CHAIN — a
// retired session plus the live one — which is what the escalation must capture
// before the record goes.
func seedSessionedRecord(t *testing.T, store chatStore, id marotte.ChatID, chain ...string) {
	t.Helper()
	if _, err := store.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name = string(id)
		for _, sess := range chain {
			c.RecordSession(sess)
		}
		return true
	}); err != nil {
		t.Fatalf("seed %q: %v", id, err)
	}
}

func retentionOff(context.Context) bool { return false }
func retentionOn(context.Context) bool  { return true }

func eventTypes(bus *tabBus) []marotte.EventType {
	bus.mu.Lock()
	defer bus.mu.Unlock()
	out := make([]marotte.EventType, 0, len(bus.events))
	for _, evt := range bus.events {
		out = append(out, evt.Type)
	}
	return out
}

// TestCloseTab_RetentionOffDeletesTheChatsTheCloseLeftTabless asserts that a parent chat tab and its tangent
// close as one mutation, and with retention off both records go.
func TestCloseTab_RetentionOffDeletesTheChatsTheCloseLeftTabless(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	h := newEscalationHost(t, store, retentionOff)
	store.Bus = h.bus
	seedSessionedRecord(t, store, "c-root", "sess-root-old", "sess-root-live")
	seedSessionedRecord(t, store, "c-tangent", "sess-tangent")

	root, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-root"}, "op-r")
	if err != nil {
		t.Fatalf("open root: %v", err)
	}
	if _, err = h.mem.OpenTab(t.Context(),
		marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-tangent", Parent: root.Subject.ID}, "op-t"); err != nil {
		t.Fatalf("open tangent: %v", err)
	}

	closed, _, err := h.mem.closeTab(t.Context(), root.Subject.ID, "op-close", true, nil)
	if err != nil {
		t.Fatalf("CloseTab = %v", err)
	}
	if len(closed) != 2 {
		t.Fatalf("closed %d tabs, want 2 (parent + child)", len(closed))
	}

	for _, id := range []marotte.ChatID{"c-root", "c-tangent"} {
		if _, ok, _ := store.Lookup(t.Context(), id); ok {
			t.Errorf("chat %q still has a record after a retention-off last-tab close", id)
		}
	}

	// Delete grade, with the chain captured BEFORE the delete, run after the record was gone; the
	// close grade ran for nobody.
	wantChains := map[marotte.ChatID][]string{
		"c-root":    {"sess-root-old", "sess-root-live"},
		"c-tangent": {"sess-tangent"},
	}
	for id, want := range wantChains {
		got, ok := h.teardown.deletedByChain[id]
		if !ok {
			t.Errorf("no delete-grade teardown ran for %q", id)
			continue
		}
		if !slices.Equal(got, want) {
			t.Errorf("captured chain for %q = %v, want %v", id, got, want)
		}
		if h.recordSeen[id] {
			t.Errorf("the delete-grade teardown for %q ran while the record still existed; the escalation must delete first and tear down from the capture", id)
		}
	}
	if len(h.teardown.closed) != 0 {
		t.Errorf("close-grade teardown ran for %v alongside the delete grade; a doomed chat gets exactly one grade", h.teardown.closed)
	}

	h.bus.mu.Lock()
	removalAt, deletedAt := -1, -1
	for i, evt := range h.bus.events {
		if p, ok := evt.Payload.(marotte.TabsChangedPayload); ok && len(p.RemovedIDs) > 0 && removalAt < 0 {
			removalAt = i
		}
		if evt.Type == marotte.EventChatDeleted && deletedAt < 0 {
			deletedAt = i
		}
	}
	h.bus.mu.Unlock()
	if removalAt < 0 || deletedAt < 0 || removalAt > deletedAt {
		t.Errorf("removal frame at %d, first chat_deleted at %d; want the tabs_changed removal before every chat_deleted", removalAt, deletedAt)
	}
	deletes := 0
	for _, typ := range eventTypes(h.bus) {
		if typ == marotte.EventChatDeleted {
			deletes++
		}
	}
	if deletes != 2 {
		t.Errorf("saw %d chat_deleted events, want 2 (root + tangent)", deletes)
	}
}

// fixedTabs is a minimal TabSet for the one case the REAL store cannot stage:
// two open tabs for one chat ref. The store's load-time sanitize enforces
// (kind, ref) uniqueness, so the remaining-refs arm of the doomed set — pure
// coordinator arithmetic — gets a stub whose answers the case declares.
type fixedTabs struct {
	open    []marotte.TabSubject
	subtree []marotte.TabSubject
	closed  []marotte.TabSubject
}

func (*fixedTabs) Open(context.Context, marotte.OpenTab) (marotte.TabSubject, bool, uint64, error) {
	return marotte.TabSubject{}, false, 0, errors.New("not staged")
}

func (f *fixedTabs) Close(context.Context, string, []string, map[string]tabs.RecentFacts) ([]marotte.TabSubject, []tabs.OwedRelease, uint64, error) {
	return f.closed, nil, 3, nil
}

func (*fixedTabs) Forget(context.Context, string) (uint64, error) { return 2, nil }

func (*fixedTabs) Relist(context.Context, []marotte.RecentClose) (uint64, error) { return 2, nil }

func (*fixedTabs) ExpireRecent(context.Context) (uint64, error) { return 2, nil }

func (*fixedTabs) SetRecentWindow(context.Context, time.Duration) (uint64, error) { return 2, nil }

func (*fixedTabs) RecentExpiry() (time.Time, bool) { return time.Time{}, false }

func (*fixedTabs) Recent() []marotte.RecentClose { return nil }

func (*fixedTabs) Owed() []tabs.OwedRelease { return nil }

func (*fixedTabs) Settle(context.Context, []string) error { return nil }

func (*fixedTabs) Unread() string { return "" }

func (*fixedTabs) SetLaunchChats(context.Context, string, []string, bool) error { return nil }

func (*fixedTabs) Reorder(context.Context, []string) (uint64, error) { return 0, nil }

func (*fixedTabs) SetPinned(context.Context, string, bool, []string) (uint64, error) { return 0, nil }

func (*fixedTabs) SetSeen(context.Context, string, uint64) (uint64, error) { return 0, nil }

func (*fixedTabs) Retarget(context.Context, string, string) (uint64, error) { return 0, nil }

func (*fixedTabs) Reparent(context.Context, string, string) (uint64, error) { return 0, nil }

func (f *fixedTabs) List() ([]marotte.TabSubject, uint64) { return f.open, 2 }

func (f *fixedTabs) Subtree(string) []marotte.TabSubject { return f.subtree }

// TestCloseTab_LeavesAChatWithARemainingTabAlone pins the remaining-refs half
// of the doomed set: a chat is doomed only when the close takes its LAST tab.
// The real store cannot hold two tabs for one ref (sanitize enforces
// uniqueness), so the arithmetic is pinned over a declared set: closing one of
// a chat's two tabs must delete nothing and run the ordinary close grade.
func TestCloseTab_LeavesAChatWithARemainingTabAlone(t *testing.T) {
	one := marotte.TabSubject{ID: "tb_one", Kind: marotte.TabKindChat, Ref: "c-x"}
	two := marotte.TabSubject{ID: "tb_two", Kind: marotte.TabKindChat, Ref: "c-x"}
	store := testsupport.NewInMemoryChatStore()
	h := newEscalationHostOver(store, &fixedTabs{
		open:    []marotte.TabSubject{one, two},
		subtree: []marotte.TabSubject{one},
		closed:  []marotte.TabSubject{one},
	}, retentionOff)
	store.Bus = h.bus
	seedSessionedRecord(t, store, "c-x", "sess-x")

	closed, _, err := h.mem.closeTab(t.Context(), "tb_one", "op-close", true, nil)
	if err != nil {
		t.Fatalf("CloseTab = %v", err)
	}
	if len(closed) != 1 {
		t.Fatalf("closed %d tabs, want 1", len(closed))
	}
	if _, ok, _ := store.Lookup(t.Context(), "c-x"); !ok {
		t.Error("closing one of a chat's two tabs deleted the record; only the LAST tab may")
	}
	if len(h.teardown.deletedByChain) != 0 {
		t.Errorf("delete-grade teardown ran for %v; the chat still has a tab", h.teardown.deletedByChain)
	}
	if !slices.Contains(h.teardown.closed, marotte.ChatID("c-x")) {
		t.Errorf("close-grade teardown ran for %v, want c-x", h.teardown.closed)
	}
}

// TestCloseTab_SubtreeWithoutTheChatsTabDeletesNothing is the ordinary non-last
// shape reachable without a hand-edited file: closing a non-chat child under a
// chat tab takes no chat tab with it, so nothing is doomed whatever retention
// says.
func TestCloseTab_SubtreeWithoutTheChatsTabDeletesNothing(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	h := newEscalationHost(t, store, retentionOff)
	seedSessionedRecord(t, store, "c-a", "sess-a")
	parent, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-a"}, "op-a")
	if err != nil {
		t.Fatalf("open chat: %v", err)
	}
	child, err := h.mem.OpenTab(t.Context(),
		marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1", Parent: parent.Subject.ID}, "op-run")
	if err != nil {
		t.Fatalf("open run child: %v", err)
	}

	if _, _, err = h.mem.closeTab(t.Context(), child.Subject.ID, "op-close", true, nil); err != nil {
		t.Fatalf("CloseTab = %v", err)
	}
	if _, ok, _ := store.Lookup(t.Context(), "c-a"); !ok {
		t.Error("closing a run child deleted the chat's record")
	}
	if len(h.teardown.deletedByChain) != 0 || len(h.teardown.closed) != 0 {
		t.Errorf("teardown ran (delete=%v close=%v) for a close that took no chat tab",
			h.teardown.deletedByChain, h.teardown.closed)
	}
}

// TestCloseTab_RetentionDecidesWhetherTheRecordSurvives asserts that retention ON, an absent config.json, a stored
// null and an unreadable one each delete nothing on a last-tab close.
func TestCloseTab_RetentionDecidesWhetherTheRecordSurvives(t *testing.T) {
	cases := []struct {
		name      string
		retention func(t *testing.T) retentionRead
	}{
		{name: "retention ON", retention: func(*testing.T) retentionRead { return retentionOn }},
		{name: "absent config.json", retention: func(t *testing.T) retentionRead {
			dir := t.TempDir()
			return func(ctx context.Context) bool { return settings.RetentionEnabled(ctx, dir) }
		}},
		{name: "stored null retention", retention: func(t *testing.T) retentionRead {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"chat_retention_days":null}`), 0o600); err != nil {
				t.Fatalf("write config.json: %v", err)
			}
			return func(ctx context.Context) bool { return settings.RetentionEnabled(ctx, dir) }
		}},
		{name: "unreadable config.json", retention: func(t *testing.T) retentionRead {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{ not json"), 0o600); err != nil {
				t.Fatalf("write config.json: %v", err)
			}
			return func(ctx context.Context) bool { return settings.RetentionEnabled(ctx, dir) }
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			h := newEscalationHost(t, store, tc.retention(t))
			store.Bus = h.bus
			seedSessionedRecord(t, store, "c-keep", "sess-keep")
			opened, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-keep"}, "op-o")
			if err != nil {
				t.Fatalf("open: %v", err)
			}

			closed, _, err := h.mem.closeTab(t.Context(), opened.Subject.ID, "op-close", true, nil)
			if err != nil {
				t.Fatalf("CloseTab = %v", err)
			}
			if len(closed) != 1 {
				t.Fatalf("closed %d tabs, want 1", len(closed))
			}
			if _, ok, _ := store.Lookup(t.Context(), "c-keep"); !ok {
				t.Error("a last-tab close deleted the record; this predicate must keep it")
			}
			if len(h.teardown.deletedByChain) != 0 {
				t.Errorf("delete-grade teardown ran for %v under a keeping predicate", h.teardown.deletedByChain)
			}
			if !slices.Contains(h.teardown.closed, marotte.ChatID("c-keep")) {
				t.Errorf("close-grade teardown ran for %v, want c-keep", h.teardown.closed)
			}
			if got := slices.Index(eventTypes(h.bus), marotte.EventChatDeleted); got >= 0 {
				t.Error("a chat_deleted frame went out for a record that must survive")
			}
		})
	}
}

// failingDeleteStore refuses every Delete, which is the post-commit failure the
// roll-forward contract is about: the tabs are gone, the record is not.
type failingDeleteStore struct {
	*testsupport.InMemoryChatStore
}

var errDeleteRefused = errors.New("simulated chat file removal failure")

func (*failingDeleteStore) Delete(context.Context, marotte.ChatID, marotte.RecordID) ([]string, error) {
	return nil, errDeleteRefused
}

// TestCloseTab_RecordDeleteFailureStillAnswersSuccess: after the commit point
// there is no rollback. A failed record delete logs and DEMOTES the chat to the
// close grade — its record and sessions survive together, so it stays
// reopenable — and the close still answers success with the closed ids.
func TestCloseTab_RecordDeleteFailureStillAnswersSuccess(t *testing.T) {
	store := &failingDeleteStore{InMemoryChatStore: testsupport.NewInMemoryChatStore()}
	h := newEscalationHost(t, store, retentionOff)
	seedSessionedRecord(t, store.InMemoryChatStore, "c-stuck", "sess-stuck")
	opened, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-stuck"}, "op-o")
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	closed, _, err := h.mem.closeTab(t.Context(), opened.Subject.ID, "op-close", true, nil)
	if err != nil {
		t.Fatalf("CloseTab = %v, want success — post-commit failures roll forward", err)
	}
	if len(closed) != 1 || closed[0].ID != opened.Subject.ID {
		t.Fatalf("closed = %v, want the closed tab's id", closed)
	}
	if _, ok, _ := store.Lookup(t.Context(), "c-stuck"); !ok {
		t.Error("the record is gone even though Delete failed")
	}
	if open, _ := h.st.List(); len(open) != 0 {
		t.Errorf("the tab survived: %v — the close committed and must stay committed", open)
	}
	if len(h.teardown.deletedByChain) != 0 {
		t.Errorf("delete-grade teardown ran for %v; a surviving record keeps its sessions (close grade)", h.teardown.deletedByChain)
	}
	if !slices.Contains(h.teardown.closed, marotte.ChatID("c-stuck")) {
		t.Errorf("close-grade teardown ran for %v, want c-stuck", h.teardown.closed)
	}
}

// ctxCheckingStore mirrors the real chat.Store's first line: Delete refuses a
// canceled context. It is what makes the roll-forward test below able to FAIL —
// the in-memory double ignores ctx, so without this the record would delete
// even off the dead request context.
type ctxCheckingStore struct {
	*testsupport.InMemoryChatStore
}

func (s *ctxCheckingStore) Delete(ctx context.Context, id marotte.ChatID, record marotte.RecordID) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.InMemoryChatStore.Delete(ctx, id, record)
}

// cancelOnCommitTabs cancels the request context at the exact moment the tab
// close commits — the client walked away with the response undeliverable —
// which is the window the detached roll-forward context exists for.
type cancelOnCommitTabs struct {
	*tabs.Store
	cancel context.CancelFunc
}

func (c *cancelOnCommitTabs) Close(ctx context.Context, id string, unlisted []string, facts map[string]tabs.RecentFacts) ([]marotte.TabSubject, []tabs.OwedRelease, uint64, error) {
	closed, owed, v, err := c.Store.Close(ctx, id, unlisted, facts)
	c.cancel()
	return closed, owed, v, err
}

// TestCloseTab_ClientAbandonedRequestStillRollsForward: a request context
// canceled after the commit point must not cancel the record delete or the
// teardown — both run under a context detached from the request.
func TestCloseTab_ClientAbandonedRequestStillRollsForward(t *testing.T) {
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("open tab store: %v", err)
	}
	reqCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := &ctxCheckingStore{InMemoryChatStore: testsupport.NewInMemoryChatStore()}
	h := newEscalationHostOver(store, &cancelOnCommitTabs{Store: st, cancel: cancel}, retentionOff)
	seedSessionedRecord(t, store.InMemoryChatStore, "c-gone", "sess-gone")
	opened, err := h.mem.OpenTab(reqCtx, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-gone"}, "op-o")
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	closed, _, err := h.mem.closeTab(reqCtx, opened.Subject.ID, "op-close", true, nil)
	if err != nil {
		t.Fatalf("CloseTab = %v, want success", err)
	}
	if len(closed) != 1 {
		t.Fatalf("closed %d tabs, want 1", len(closed))
	}
	if reqCtx.Err() == nil {
		t.Fatal("fixture: the request context was never canceled, so this case proves nothing")
	}
	if _, ok, _ := store.Lookup(t.Context(), "c-gone"); ok {
		t.Error("the record survived: the roll-forward was canceled with the request")
	}
	chain, ok := h.teardown.deletedByChain["c-gone"]
	if !ok || !slices.Equal(chain, []string{"sess-gone"}) {
		t.Errorf("delete-grade teardown chain = %v (ran %v), want [sess-gone]", chain, ok)
	}
	for _, ctxErr := range h.teardownCtx {
		if ctxErr != nil {
			t.Errorf("the delete-grade teardown ran under a dead context (%v); it must be detached from the request", ctxErr)
		}
	}
}

// TestCloseTab_RecordlessChatSkipped: a chat tab whose record does not exist —
// the crash residue between a delete's two writes — is closed and torn down
// like any chat tab, and the escalation SKIPS it: no chats.Delete and no
// chat_deleted for an id no device knows.
func TestCloseTab_RecordlessChatSkipped(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	h := newEscalationHost(t, store, retentionOff)
	store.Bus = h.bus
	seedRecord(t, store, "c-ghost")
	opened, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-ghost"}, "op-o")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := testsupport.DeleteCurrent(t.Context(), store, "c-ghost"); err != nil {
		t.Fatalf("remove the record: %v", err)
	}
	deletesBefore := 0
	for _, typ := range eventTypes(h.bus) {
		if typ == marotte.EventChatDeleted {
			deletesBefore++
		}
	}

	closed, _, err := h.mem.closeTab(t.Context(), opened.Subject.ID, "op-close", true, nil)
	if err != nil {
		t.Fatalf("CloseTab = %v", err)
	}
	if len(closed) != 1 {
		t.Fatalf("closed %d tabs, want 1", len(closed))
	}
	if len(h.teardown.deletedByChain) != 0 {
		t.Errorf("delete-grade teardown ran for %v; a recordless chat is skipped", h.teardown.deletedByChain)
	}
	if !slices.Contains(h.teardown.closed, marotte.ChatID("c-ghost")) {
		t.Errorf("close-grade teardown ran for %v, want c-ghost", h.teardown.closed)
	}
	deletesAfter := 0
	for _, typ := range eventTypes(h.bus) {
		if typ == marotte.EventChatDeleted {
			deletesAfter++
		}
	}
	if deletesAfter != deletesBefore {
		t.Errorf("a chat_deleted frame went out for a recordless chat (%d -> %d)", deletesBefore, deletesAfter)
	}
}

// TestCloseTab_TheDeleteGradeRunsPastTheAnswer pins that a retention-off close answers once the record is gone, as
// an explicit delete does: the delete grade's engine calls can outlast the browser's request budget.
func TestCloseTab_TheDeleteGradeRunsPastTheAnswer(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("open tab store: %v", err)
	}
	seedSessionedRecord(t, store, "c-root", "sess-root")
	life := &fakeLife{}
	t.Cleanup(life.wg.Wait)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	tornDown := make(chan []string, 1)
	mem := newMembership(&membershipDeps{
		Chats: withKeep(store), Tabs: st, Bus: &tabBus{}, Teardown: &recordingTeardown{},
		DeleteChat: func(_ context.Context, _ marotte.ChatID, chain []string, _ RunStopCause) {
			<-gate
			tornDown <- chain
		},
		Retention: retentionOff,
		Lifecycle: life,
	})
	root, err := mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-root"}, "op-r")
	if err != nil {
		t.Fatalf("open root: %v", err)
	}

	answered := make(chan error, 1)
	go func() {
		_, _, cErr := mem.closeTab(t.Context(), root.Subject.ID, "op-close", true, nil)
		answered <- cErr
	}()
	select {
	case err := <-answered:
		if err != nil {
			t.Fatalf("CloseTab = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CloseTab is still waiting on the delete grade, want it to answer once the record is gone")
	}
	release()
	select {
	case chain := <-tornDown:
		if !slices.Equal(chain, []string{"sess-root"}) {
			t.Errorf("delete grade chain = %v, want [sess-root]", chain)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the delete grade never finished after the close answered")
	}
}
