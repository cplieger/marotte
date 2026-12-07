package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// newTestMembership builds a coordinator over a chat store and NO tab store, bus or teardown seams,
// for tests of the chat half.
func newTestMembership(t *testing.T, chats chatStore) *Membership {
	t.Helper()
	return newMembership(&membershipDeps{Teardown: &recordingTeardown{}, Chats: withKeep(chats), Sessions: claimsOf(chats), Runs: &fakeRunOwner{}})
}

// newTabbedMembership builds a coordinator over a chat store, a REAL tab store in a temp dir and a
// recording bus, because the version, order and frames asserted are the real store's.
func newTabbedMembership(t *testing.T, chats chatStore) (*Membership, *tabs.Store, *tabBus) {
	t.Helper()
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("open tab store: %v", err)
	}
	bus := &tabBus{}
	return newMembership(&membershipDeps{Teardown: &recordingTeardown{}, Chats: withKeep(chats), Tabs: st, Bus: bus, Runs: &fakeRunOwner{}}), st, bus
}

// A separate constructor rather than a wider signature on the helper above, which has 27 call sites
// that want no teardown.
func newTornDownMembership(t *testing.T, chats chatStore) (*Membership, *tabs.Store, *tabBus, *recordingTeardown) {
	t.Helper()
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("open tab store: %v", err)
	}
	bus := &tabBus{}
	td := &recordingTeardown{}
	mem := newMembership(&membershipDeps{Chats: withKeep(chats), Tabs: st, Bus: bus, Teardown: td})
	return mem, st, bus, td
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

// withKeep gives a test chat store the coordinator's keep-fact writes. A store that already has them (the real
// chat.Store) is returned as is; any other gets an in-memory stand-in over its own Lookup and Mutate, which is enough
// for the tests that do not assert on keep facts. Keep-fact behaviour is asserted against the real store.
func withKeep(c chatStore) membershipChats {
	if mc, ok := c.(membershipChats); ok {
		return mc
	}
	return &keepingStore{chatStore: c}
}

type keepingStore struct {
	chatStore
	fenced map[marotte.ChatID]bool
	tokens int
	mu     sync.Mutex
}

func (k *keepingStore) Hold(ctx context.Context, id marotte.ChatID, key string, _ chat.KeepScope) (chat.Claim, error) {
	if _, found, err := k.Lookup(ctx, id); err != nil {
		return chat.Claim{}, err
	} else if !found {
		return chat.Claim{}, chat.ErrChatNotFound
	}
	k.mu.Lock()
	k.tokens++
	token := fmt.Sprint(k.tokens)
	k.mu.Unlock()
	claim := chat.Claim{ChatID: id, Key: key, Token: token}
	_, err := k.Mutate(ctx, id, func(c *marotte.Chat, exists bool) bool {
		if !exists {
			return false
		}
		if prev, ok := c.Keep[key]; ok {
			claim.Prior, claim.PriorFact = chat.PriorThisBoot, prev
		}
		if c.Keep == nil {
			c.Keep = map[string]marotte.KeepFact{}
		}
		c.Keep[key] = marotte.KeepFact{Token: token}
		return true
	})
	return claim, err
}

// SwapTabForStop drops the tab fact and holds the stop key in one record write, as chat.Store does.
func (k *keepingStore) SwapTabForStop(ctx context.Context, id marotte.ChatID) (chat.Claim, bool) {
	k.mu.Lock()
	k.tokens++
	token := fmt.Sprint(k.tokens)
	k.mu.Unlock()
	claim := chat.Claim{ChatID: id, Key: marotte.KeyStop, Token: token}
	_, err := k.Mutate(ctx, id, func(c *marotte.Chat, exists bool) bool {
		if !exists {
			return false
		}
		delete(c.Keep, marotte.KeyTab)
		if c.Keep == nil {
			c.Keep = map[string]marotte.KeepFact{}
		}
		c.Keep[marotte.KeyStop] = marotte.KeepFact{Token: token}
		return true
	})
	return claim, err == nil
}

func (*keepingStore) SessionInTeardown(string) bool { return false }

func (*keepingStore) ReconcileKeep(context.Context, marotte.ChatID, func(*chat.KeepRecord)) error {
	return errors.New("keepingStore keeps no keep facts to reconcile")
}

func (k *keepingStore) Rollback(ctx context.Context, cl *chat.Claim) error {
	_, err := k.Mutate(ctx, cl.ChatID, func(c *marotte.Chat, exists bool) bool {
		if f, ok := c.Keep[cl.Key]; !exists || !ok || f.Token != cl.Token {
			return false
		}
		if cl.Prior == chat.PriorAbsent {
			delete(c.Keep, cl.Key)
		} else {
			c.Keep[cl.Key] = cl.PriorFact
		}
		return true
	})
	return err
}

func (k *keepingStore) Release(ctx context.Context, id marotte.ChatID, key string, _ chat.Evidence) error {
	_, err := k.Mutate(ctx, id, func(c *marotte.Chat, exists bool) bool {
		if _, ok := c.Keep[key]; !exists || !ok {
			return false
		}
		delete(c.Keep, key)
		return true
	})
	return err
}

type headerLister interface {
	List(ctx context.Context) ([]marotte.ChatHeader, error)
}

// claimsOf answers the owner scan from a test store's headers when it lists them, else nil.
func claimsOf(chats chatStore) sessionClaims {
	if l, ok := chats.(headerLister); ok {
		return headerClaims{chats: l}
	}
	return nil
}

// headerClaims answers the owner scan from a store's headers, every record read.
type headerClaims struct{ chats headerLister }

func (h headerClaims) SessionOwners(ctx context.Context) chat.OwnerScan {
	owners := chat.SessionOwners{}
	headers, err := h.chats.List(ctx)
	if err != nil {
		return chat.OwnerScan{Owners: owners}
	}
	for _, hd := range headers {
		for _, sess := range hd.SessionChain() {
			owners[sess] = append(owners[sess], marotte.ChatID(hd.ID))
		}
	}
	return chat.OwnerScan{Owners: owners, Listed: true, Complete: true}
}

// DeleteIf decides on the store's own record, then deletes it and fences the id until EndTeardown; the fakes it wraps
// run one test goroutine at a time.
func (k *keepingStore) DeleteIf(ctx context.Context, id marotte.ChatID, record marotte.RecordID, doomed func(*marotte.Chat) bool) ([]string, bool, error) {
	c, found, err := k.Lookup(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if !found {
		return nil, false, os.ErrNotExist
	}
	if record == "" || c.Record != record {
		return nil, false, chat.ErrRecordReplaced
	}
	if doomed != nil && !doomed(c) {
		return nil, false, nil
	}
	chain, err := k.Delete(ctx, id, record)
	return chain, err == nil, err
}

// Delete is the wrapped store's Delete, fencing the id until EndTeardown as chat.Store's does.
func (k *keepingStore) Delete(ctx context.Context, id marotte.ChatID, record marotte.RecordID) ([]string, error) {
	chain, err := k.chatStore.(testsupport.RecordStore).Delete(ctx, id, record)
	if err == nil {
		k.fence(id)
	}
	return chain, err
}

// DeleteDoomed is DeleteIf for a close's sample: a missing record is swept with the sample's chain, another record at
// the id is replaced.
func (k *keepingStore) DeleteDoomed(ctx context.Context, sample chat.DoomedSample, doomed func(*marotte.Chat) bool) (chat.DoomedOutcome, []string, error) {
	c, found, err := k.Lookup(ctx, sample.Chat)
	switch {
	case err != nil:
		return chat.DoomedKept, nil, err
	case !found:
		k.fence(sample.Chat)
		return chat.DoomedSwept, sample.Chain, nil
	case sample.Record == "" || c.Record != sample.Record:
		return chat.DoomedReplaced, nil, nil
	}
	chain, deleted, err := k.DeleteIf(ctx, sample.Chat, sample.Record, doomed)
	if err != nil || !deleted {
		return chat.DoomedKept, nil, err
	}
	return chat.DoomedDeleted, chain, nil
}

func (k *keepingStore) fence(id marotte.ChatID) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.fenced == nil {
		k.fenced = map[marotte.ChatID]bool{}
	}
	k.fenced[id] = true
}

func (k *keepingStore) InTeardown(id marotte.ChatID) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.fenced[id]
}

func (k *keepingStore) EndTeardown(id marotte.ChatID, _ []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.fenced, id)
}

// pressAt is the check a delete press makes of whatever record holds id now: its identity and its kind.
func pressAt(ctx context.Context, m *Membership, id marotte.ChatID) DeleteCheck {
	c, found, err := m.chats.Lookup(ctx, id)
	if err != nil || !found {
		return DeleteCheck{}
	}
	return DeleteCheck{Record: c.Record, Bot: c.Bot != nil}
}

// purgeAt removes whatever record holds id now through the coordinator's store, as the retention purge does, leaving
// the id fenced for RetentionClose; it answers the removed record and its session chain.
func purgeAt(ctx context.Context, m *Membership, id marotte.ChatID) (marotte.RecordID, []string, error) {
	record := testsupport.RecordAt(ctx, m.chats, id)
	chain, err := m.chats.(testsupport.RecordStore).Delete(ctx, id, record)
	return record, chain, err
}
