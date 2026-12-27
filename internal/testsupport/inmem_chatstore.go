package testsupport

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// InMemoryChatStore is an in-memory chat store with real Mutate/Lookup semantics and an optional
// Bus for lifecycle events.
type InMemoryChatStore struct {
	// Bus is the fan-out lifecycle events go to; see RecordingChatStore.Bus
	// for why the type is spelled out rather than named.
	Bus interface {
		Broadcast(ctx context.Context, evt marotte.ServerEvent)
	}
	chats    map[marotte.ChatID]*marotte.Chat
	versions chatVersions
	mu       sync.Mutex
}

// NewInMemoryChatStore returns a ready-to-use InMemoryChatStore.
func NewInMemoryChatStore() *InMemoryChatStore {
	return &InMemoryChatStore{chats: make(map[marotte.ChatID]*marotte.Chat)}
}

// Lookup returns a copy of the stored chat for id; an in-memory record is never unreadable.
func (s *InMemoryChatStore) Lookup(_ context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[id]
	if !ok {
		return nil, false, nil
	}
	return cloneChat(c), true, nil
}

// List returns headers for all stored chats.
func (s *InMemoryChatStore) List(_ context.Context) ([]marotte.ChatHeader, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hs := make([]marotte.ChatHeader, 0, len(s.chats))
	for _, c := range s.chats {
		hs = append(hs, c.Header())
	}
	return hs, nil
}

// Mutate applies the mutate function to the chat with the given id, creating it if needed.
func (s *InMemoryChatStore) Mutate(_ context.Context, id marotte.ChatID, mutate func(*marotte.Chat, bool) bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	orig, exists := s.chats[id]
	var c marotte.Chat
	if exists {
		c = *orig
	} else {
		c = marotte.Chat{ID: string(id), CreatedAt: time.Now().UnixMilli(), Record: marotte.RecordID("r-" + id)}
	}
	var before []byte
	if exists {
		before, _ = json.Marshal(orig)
	}
	if !mutate(&c, exists) || unchanged(before, &c) {
		return "", nil
	}
	c.UpdatedAt = time.Now().UnixMilli()
	s.chats[id] = &c
	version := s.versions.bump(id)
	if s.Bus != nil {
		evt := marotte.EventChatUpdated
		if !exists {
			evt = marotte.EventChatCreated
		}
		s.Bus.Broadcast(context.Background(), marotte.ServerEvent{Type: evt, ChatID: id, Payload: c.Header()})
	}
	return version, nil
}

// SetDraft stores the chat's draft without touching UpdatedAt and without broadcasting (see
// (*chat.Store).SetDraft). A no-op on an absent chat; reports the state that landed, or nil.
func (s *InMemoryChatStore) SetDraft(_ context.Context, id marotte.ChatID, text string) (*marotte.ComposerState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[id]
	if !ok || c.Draft == text {
		return nil, nil
	}
	c.Draft, c.DraftSource = text, ""
	state := c.Composer()
	state.Version = s.versions.bump(id)
	return &state, nil
}

// SuggestDraft stores an MCP App's suggestion only while the draft is empty (see (*chat.Store).SuggestDraft).
func (s *InMemoryChatStore) SuggestDraft(_ context.Context, id marotte.ChatID, text, source string) (*marotte.ComposerState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[id]
	if !ok || c.Draft != "" {
		return nil, false, nil
	}
	c.Draft, c.DraftSource = text, source
	state := c.Composer()
	state.Version = s.versions.bump(id)
	return &state, true, nil
}

// SetAttachments stores the paths staged beside the draft under the same
// contract: no UpdatedAt, no broadcast, no-op on an absent chat.
func (s *InMemoryChatStore) SetAttachments(_ context.Context, id marotte.ChatID, paths []string) (*marotte.ComposerState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[id]
	if !ok {
		return nil, nil
	}
	next := slices.Clone(paths)
	if len(next) == 0 {
		next = nil
	}
	if slices.Equal(c.Attachments, next) {
		return nil, nil
	}
	c.Attachments = next
	state := c.Composer()
	state.Version = s.versions.bump(id)
	return &state, nil
}

// ErrRecordReplaced is Delete naming a record other than the one at the id, as chat.ErrRecordReplaced.
var ErrRecordReplaced = errors.New("testsupport: another record holds the id")

// Delete removes record at id, broadcasts a chat_deleted event and answers the removed record's session chain;
// another record at id answers ErrRecordReplaced and removes nothing.
func (s *InMemoryChatStore) Delete(_ context.Context, id marotte.ChatID, record marotte.RecordID) ([]string, error) {
	s.mu.Lock()
	var chain []string
	if c, ok := s.chats[id]; ok {
		if record == "" || c.Record != record {
			s.mu.Unlock()
			return nil, ErrRecordReplaced
		}
		chain = c.SessionChain()
	}
	delete(s.chats, id)
	s.mu.Unlock()
	if s.Bus != nil {
		s.Bus.Broadcast(context.Background(), marotte.ServerEvent{Type: marotte.EventChatDeleted, ChatID: id, Payload: map[string]string{"id": string(id)}})
	}
	return chain, nil
}
