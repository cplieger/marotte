package command

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// newChats is an empty chat store.
func newChats(t testing.TB) *chat.Store {
	t.Helper()
	s, err := chattest.Open(t, t.TempDir())
	if err != nil {
		t.Fatalf("Setup: open a chat store: %v", err)
	}
	return s
}

// openTabs is the tabs of the database chats is in, as marotte keeps both.
func openTabs(t testing.TB, chats interface{ Dir() string }) *tabs.Store {
	t.Helper()
	return openTabsWithin(t, chats, settings.DefaultHistoryWindow)
}

// openTabsWithin is openTabs with a History window of its own.
func openTabsWithin(t testing.TB, chats interface{ Dir() string }, window time.Duration) *tabs.Store {
	t.Helper()
	st, err := tabs.NewStore(t.Context(), testsupport.ChatDB(t, chats.Dir()), window)
	if err != nil {
		t.Fatalf("Setup: open the tabs: %v", err)
	}
	return st
}

// testChats is a chat store of these tests: the real one, or one of theirs around it.
type testChats interface {
	membershipChats
	sessionClaims
	Dir() string
}

// newTestMembership builds a coordinator over a chat store and NO tab store, bus or teardown seams, for tests of the
// chat half.
func newTestMembership(t *testing.T, chats testChats) *Membership {
	t.Helper()
	return newMembership(&membershipDeps{Teardown: &recordingTeardown{}, Chats: chats, Sessions: chats, Runs: &fakeRunOwner{}})
}

// newTabbedMembership builds a coordinator over a chat store, its tabs and a recording bus.
func newTabbedMembership(t *testing.T, chats testChats) (*Membership, *tabs.Store, *tabBus) {
	t.Helper()
	st, bus := openTabs(t, chats), &tabBus{}
	return newMembership(&membershipDeps{Teardown: &recordingTeardown{}, Chats: chats, Tabs: st, Bus: bus, Runs: &fakeRunOwner{}}), st, bus
}

// A separate constructor rather than a wider signature on the helper above, whose many call sites want no teardown.
func newTornDownMembership(t *testing.T, chats testChats) (*Membership, *tabs.Store, *tabBus, *recordingTeardown) {
	t.Helper()
	st, bus, td := openTabs(t, chats), &tabBus{}, &recordingTeardown{}
	return newMembership(&membershipDeps{Chats: chats, Tabs: st, Bus: bus, Teardown: td}), st, bus, td
}

// failingSaves is the real chat store whose saves of a chat with its tab fail while fail is set, after all of it was
// written and before it is kept.
type failingSaves struct {
	*chat.Store
	fail atomic.Bool
}

var errDiskFull = errors.New("disk full")

func (f *failingSaves) Save(ctx context.Context, edits []chat.Edit, also func(context.Context, *store.Change) error) ([]chat.Edited, error) {
	if !f.fail.Load() {
		return f.Store.Save(ctx, edits, also)
	}
	return f.Store.Save(ctx, edits, func(ctx context.Context, c *store.Change) error {
		if also != nil {
			if err := also(ctx, c); err != nil {
				return err
			}
		}
		return errDiskFull
	})
}

// keeper is what keeps chat id from its deletion by age, and its last use.
func keeper(t *testing.T, chats interface{ Dir() string }, id marotte.ChatID) store.Keeper {
	t.Helper()
	k, found, err := testsupport.ChatDB(t, chats.Dir()).Keeper(t.Context(), string(id))
	if err != nil || !found {
		t.Fatalf("Keeper(%s) = found %v, %v", id, found, err)
	}
	return k
}

// tabBus records the tabs_changed frames a coordinator emitted, under its own mutex for the -race
// tests.
type tabBus struct {
	// onBroadcast runs with each frame, before it is recorded.
	onBroadcast func()
	events      []marotte.ServerEvent
	mu          sync.Mutex
}

func (b *tabBus) Broadcast(_ context.Context, evt marotte.ServerEvent) {
	if b.onBroadcast != nil {
		b.onBroadcast()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, evt)
}

// frames returns the tabs_changed payloads seen so far, in arrival order. The
// type assertion is a Fatalf rather than a skip: a frame of another shape on this
// event type is the bug, not a case to tolerate.
func (b *tabBus) frames(t *testing.T) []marotte.TabsChangedPayload {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []marotte.TabsChangedPayload
	for _, evt := range b.events {
		if evt.Type != marotte.EventTabsChanged {
			continue
		}
		p, ok := evt.Payload.(marotte.TabsChangedPayload)
		if !ok {
			t.Fatalf("tabs_changed payload = %T, want marotte.TabsChangedPayload", evt.Payload)
		}
		out = append(out, p)
	}
	return out
}

// removedIDs is every id the bus reported as closed, across every frame. The
// delete paths assert on the union rather than per frame, because a close of a
// parent with children is one frame while a retention sweep of two tabs is two.
func (b *tabBus) removedIDs(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, p := range b.frames(t) {
		out = append(out, p.RemovedIDs...)
	}
	return out
}

// pressAt is the check a delete press makes of whatever record holds id now: its identity and its kind.
func pressAt(ctx context.Context, m *Membership, id marotte.ChatID) DeleteCheck {
	c, found, err := m.chats.Lookup(ctx, id)
	if err != nil || !found {
		return DeleteCheck{}
	}
	return DeleteCheck{Record: c.Record, Bot: c.Bot != nil}
}

func tabsForChat(open []marotte.TabSubject, chatID marotte.ChatID) []marotte.TabSubject {
	return slices.DeleteFunc(slices.Clone(open), func(t marotte.TabSubject) bool {
		return t.Kind != marotte.TabKindChat || t.Ref != string(chatID)
	})
}
