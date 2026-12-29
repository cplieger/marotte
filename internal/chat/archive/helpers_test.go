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

// fakeChat is what the fake store knows of one chat.
type fakeChat struct {
	lastUse time.Time
	err     error
	keptBy  string
	// usedSince is a use between the verdict and the deletion.
	usedSince bool
}

// fakeChats follows chat.Store.Judge's contract, and its delete refuses a chat that was used since.
type fakeChats struct {
	chats    map[marotte.ChatID]fakeChat
	unlisted error
	unread   error
	// resumed is a chat whose workflow somebody resumes once the pass has begun.
	resumed marotte.ChatID
	asked   int
	deleted chan marotte.ChatID
	calls   int
	mu      sync.Mutex
}

func (f *fakeChats) has(id marotte.ChatID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.chats[id]
	return ok
}

func (f *fakeChats) ChatIDs(context.Context) ([]marotte.ChatID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.chats)), f.unlisted
}

func (f *fakeChats) unfinished(time.Time) (map[string]struct{}, error) {
	if f.asked++; f.asked == 1 || f.resumed == "" {
		return nil, f.unread
	}
	return map[string]struct{}{string(f.resumed): {}}, f.unread
}

func recordOf(id marotte.ChatID) marotte.RecordID { return marotte.RecordID("r-" + id) }

func (f *fakeChats) Judge(_ context.Context, id marotte.ChatID, cutoff time.Time, unfinished map[string]struct{}) (Verdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	c, ok := f.chats[id]
	if !ok || c.err != nil {
		return Verdict{}, c.err
	}
	v := Verdict{Record: recordOf(id), LastUse: c.lastUse}
	if c.lastUse.Before(cutoff) {
		v.KeptBy = c.keptBy
		if _, runs := unfinished[string(id)]; runs {
			v.KeptBy = "run"
		}
		v.Goes = v.KeptBy == ""
	}
	return v, nil
}

func (f *fakeChats) delete(_ context.Context, id marotte.ChatID, record marotte.RecordID, cutoff time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.chats[id]
	if !ok || c.usedSince || record != recordOf(id) || !c.lastUse.Before(cutoff) {
		return false, nil
	}
	delete(f.chats, id)
	f.deleted <- id
	return true, nil
}

func (f *fakeChats) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeChats) set(id marotte.ChatID, c fakeChat) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chats[id] = c
}

// aged adds a chat last used age ago.
func (f *fakeChats) aged(id marotte.ChatID, age time.Duration) {
	f.set(id, fakeChat{lastUse: time.Now().Add(-age)})
}

func newTestScheduler(retention time.Duration, sidePasses ...func(context.Context) PurgeResult) (*PurgeScheduler, *fakeChats) {
	f := &fakeChats{chats: map[marotte.ChatID]fakeChat{}, deleted: make(chan marotte.ChatID, 8)}
	return NewPurgeScheduler(&Config{
		Chats: f, Retention: func() time.Duration { return retention }, Unfinished: f.unfinished, Delete: f.delete, SidePasses: sidePasses,
	}), f
}

func recvWithin(t *testing.T, ch <-chan marotte.ChatID, d time.Duration) marotte.ChatID {
	t.Helper()
	select {
	case id := <-ch:
		return id
	case <-time.After(d):
		t.Fatal("no chat was deleted in time")
		return ""
	}
}
