package archive

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// fakeChat is what the fake store's PurgeIdle answers for one chat.
type fakeChat struct {
	lastUse time.Time
	err     error
	keptBy  string
	chain   []string
}

// fakeStore follows chat.Store.PurgeIdle's contract: a chat it does not hold is absent, an error stays, a keep reason
// keeps with no deadline, and otherwise the age decides.
type fakeStore struct {
	chats    map[marotte.ChatID]fakeChat
	unlisted error
	calls    int
	mu       sync.Mutex
}

func (f *fakeStore) has(id marotte.ChatID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.chats[id]
	return ok
}

func (f *fakeStore) ChatIDs(context.Context) ([]marotte.ChatID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.chats)), f.unlisted
}

// Lookup answers a record for every chat, named after its id.
func (f *fakeStore) Lookup(_ context.Context, chatID marotte.ChatID) (*marotte.Chat, bool, error) {
	if !f.has(chatID) {
		return nil, false, nil
	}
	return &marotte.Chat{ID: string(chatID), Record: marotte.RecordID("r-" + chatID)}, true, nil
}

func (f *fakeStore) PurgeIdle(_ context.Context, chatID marotte.ChatID, _ marotte.RecordID, cutoff time.Time) (PurgeVerdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	c, ok := f.chats[chatID]
	if !ok {
		return PurgeVerdict{Outcome: PurgeAbsent}, nil
	}
	if c.err != nil {
		return PurgeVerdict{Outcome: PurgeKept}, c.err
	}
	if c.keptBy != "" {
		v := PurgeVerdict{Outcome: PurgeKept}
		if c.lastUse.Before(cutoff) {
			v.KeptBy = c.keptBy
		}
		return v, nil
	}
	if !c.lastUse.Before(cutoff) {
		return PurgeVerdict{Outcome: PurgeKept, Deadline: c.lastUse.Add(time.Since(cutoff))}, nil
	}
	delete(f.chats, chatID)
	return PurgeVerdict{Outcome: PurgePurged, SessionChain: c.chain}, nil
}

func (f *fakeStore) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeStore) set(id marotte.ChatID, c fakeChat) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chats[id] = c
}

// aged adds a chat last used age ago.
func (f *fakeStore) aged(id marotte.ChatID, age time.Duration) {
	f.set(id, fakeChat{lastUse: time.Now().Add(-age)})
}

// Safe for concurrent use because Purge calls it from worker goroutines.
type purgeRecorder struct {
	mu     sync.Mutex
	ids    []marotte.ChatID
	chains map[marotte.ChatID][]string
}

func (r *purgeRecorder) recordPurge(id marotte.ChatID, _ marotte.RecordID, sessionChain []string) {
	r.mu.Lock()
	r.ids = append(r.ids, id)
	if r.chains == nil {
		r.chains = map[marotte.ChatID][]string{}
	}
	r.chains[id] = sessionChain
	r.mu.Unlock()
}

func (r *purgeRecorder) chainFor(id marotte.ChatID) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.chains[id]
}

func (r *purgeRecorder) sorted() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.ids))
	for i, id := range r.ids {
		out[i] = string(id)
	}
	slices.Sort(out)
	return out
}

func newPurgeTestService(t *testing.T, onPurge func(marotte.ChatID, marotte.RecordID, []string)) (*Service, *fakeStore) {
	t.Helper()
	if onPurge == nil {
		onPurge = func(marotte.ChatID, marotte.RecordID, []string) {}
	}
	store := &fakeStore{chats: map[marotte.ChatID]fakeChat{}}
	return New(store, onPurge), store
}
