package chat

import (
	"errors"
	"fmt"
	"slices"

	"github.com/cplieger/marotte/internal/marotte"
)

// ErrInTeardown refuses a write for a chat whose teardown still runs, whatever the tombstone TTL says. It wraps
// ErrTombstoned, so every caller that refuses a tombstoned record refuses it too.
var ErrInTeardown = fmt.Errorf("%w: its teardown is still running", ErrTombstoned)

// absentErr is the answer for a record that does not exist: the teardown first, then the tombstone, then not found.
func (s *Store) absentErr(chatID marotte.ChatID) error {
	switch {
	case s.inTeardown(chatID):
		return ErrInTeardown
	case s.isTombstoned(chatID):
		return ErrTombstoned
	}
	return fmt.Errorf("%w: %s", ErrChatNotFound, chatID)
}

// isAbsence reports an answer that means the record is gone, as opposed to unreadable.
func isAbsence(err error) bool {
	return errors.Is(err, ErrTombstoned) || errors.Is(err, ErrChatNotFound)
}

// beginTeardown marks chatID and its chain as torn down. Called under the record lock before remove, so no writer can
// slip between the removal and the mark.
func (s *Store) beginTeardown(chatID marotte.ChatID, chain []string) {
	s.teardown.mu.Lock()
	defer s.teardown.mu.Unlock()
	s.teardown.chats[chatID]++
	for _, id := range chain {
		s.teardown.sessions[id]++
	}
}

// EndTeardown clears what PurgeIdle marked for chatID's teardown. Only the end of the teardown clears it, never time.
func (s *Store) EndTeardown(chatID marotte.ChatID, chain []string) {
	s.teardown.mu.Lock()
	defer s.teardown.mu.Unlock()
	s.teardown.chats[chatID]--
	if s.teardown.chats[chatID] <= 0 {
		delete(s.teardown.chats, chatID)
	}
	for _, id := range chain {
		s.teardown.sessions[id]--
		if s.teardown.sessions[id] <= 0 {
			delete(s.teardown.sessions, id)
		}
	}
}

// InTeardown reports whether a deletion of chatID still has its teardown to finish, so the id is not reused yet.
func (s *Store) InTeardown(chatID marotte.ChatID) bool { return s.inTeardown(chatID) }

func (s *Store) inTeardown(chatID marotte.ChatID) bool {
	s.teardown.mu.Lock()
	defer s.teardown.mu.Unlock()
	return s.teardown.chats[chatID] > 0
}

// SessionInTeardown reports whether sessionID is in the chain of a chat whose purge teardown still runs.
func (s *Store) SessionInTeardown(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	s.teardown.mu.Lock()
	defer s.teardown.mu.Unlock()
	return s.teardown.sessions[sessionID] > 0
}

// bindsTornDownSession reports a save whose chain gains a session in teardown that prior did not hold.
func (s *Store) bindsTornDownSession(prior, next []string) bool {
	s.teardown.mu.Lock()
	defer s.teardown.mu.Unlock()
	if len(s.teardown.sessions) == 0 {
		return false
	}
	for _, id := range next {
		if s.teardown.sessions[id] > 0 && !slices.Contains(prior, id) {
			return true
		}
	}
	return false
}
