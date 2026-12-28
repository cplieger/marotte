package chat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
)

// lock returns the per-chat mutex for chatID, creating it lazily. Entries
// are never removed from the map: removing an entry races with any
// caller that already fetched the *sync.Mutex pointer, letting two
// goroutines hold distinct mutexes for the same id.
func (s *Store) lock(chatID marotte.ChatID) *sync.Mutex {
	// Load first: LoadOrStore's new mutex escapes even when the id already has one.
	v, ok := s.locks.Load(chatID)
	if !ok {
		v, _ = s.locks.LoadOrStore(chatID, &sync.Mutex{})
	}
	//nolint:errcheck // LoadOrStore guarantees v is the stored *sync.Mutex.
	return v.(*sync.Mutex)
}

// Dir returns the folder that holds the Bots' folders.
func (s *Store) Dir() string { return s.dir }

// errSwept is remove's answer for a folder that no chat had and that was swept: no chat was there, so it is
// ErrChatNotFound to every caller, and the delete logs the sweep rather than a no-op.
var errSwept = fmt.Errorf("a folder no chat has was swept: %w", ErrChatNotFound)

// remove deletes a chat and tombstones the id (only a chat that existed), then its folder, which only a Bot has. A turn
// that is still folding finds its log refused. The caller must hold Lock for chatID. Returns the `chats` version minted,
// or "" when nothing was removed.
func (s *Store) remove(ctx context.Context, chatID marotte.ChatID) (string, error) {
	dir, err := s.pathFor(chatID)
	if err != nil {
		return "", err
	}
	var name string
	if c, readErr := s.header(chatID).Read(ctx); readErr == nil {
		name = c.Name
	}
	found, err := s.db.DropChat(ctx, string(chatID))
	if err != nil {
		return "", err
	}
	if v, ok := s.logs.LoadAndDelete(chatID); ok {
		if l, isLog := v.(*EntryLog); isLog {
			l.Remove()
		}
	}
	s.removeSubagentLogs(chatID)
	s.index.drop(chatID)
	s.botFiles.forget(chatID)
	_, dirErr := os.Lstat(dir) //nolint:gosec,nolintlint // G703: dir is pathFor's join over a validated chat id
	if dirErr == nil {
		dirErr = os.RemoveAll(dir) //nolint:gosec,nolintlint // G703: as above
	}
	if !found {
		if errors.Is(dirErr, os.ErrNotExist) {
			return "", ErrChatNotFound
		}
		if dirErr != nil {
			return "", dirErr
		}
		return s.versions.BumpCounter(subject.KindChats, ""), errSwept
	}
	if dirErr != nil && !errors.Is(dirErr, os.ErrNotExist) {
		slog.Warn("chat delete: the chat is gone, and its folder could not be removed", "chat_id", chatID, "error", dirErr)
	}
	s.markDeleted(chatID, name)
	s.forgetReconciled(chatID)
	return s.versions.BumpCounter(subject.KindChats, ""), nil
}

// Mutate calls for the same id within tombstoneTTL will refuse to auto-create.
func (s *Store) markDeleted(chatID marotte.ChatID, name string) {
	now := time.Now()
	s.tombMu.Lock()
	defer s.tombMu.Unlock()
	s.tombstone[chatID] = tombstone{at: now, name: name}
	cutoff := now.Add(-tombstoneTTL)
	for id, t := range s.tombstone {
		if t.at.Before(cutoff) {
			delete(s.tombstone, id)
		}
	}
}

func (s *Store) liveTombstone(chatID marotte.ChatID) (tombstone, bool) {
	s.tombMu.Lock()
	defer s.tombMu.Unlock()
	t, ok := s.tombstone[chatID]
	if !ok {
		return tombstone{}, false
	}
	if time.Since(t.at) > tombstoneTTL {
		delete(s.tombstone, chatID)
		return tombstone{}, false
	}
	return t, true
}

func (s *Store) isTombstoned(chatID marotte.ChatID) bool {
	_, ok := s.liveTombstone(chatID)
	return ok
}

// DepartedName is the display name chatID had when it was deleted, within
// tombstoneTTL; false for a chat this store has not deleted.
func (s *Store) DepartedName(chatID marotte.ChatID) (string, bool) {
	t, ok := s.liveTombstone(chatID)
	return t.name, ok
}

// Presence is what PublishIfPresent's load said about a chat id's record.
type Presence int

const (
	// PresenceAbsent is a record that does not exist: never written, removed, or deleted within
	// tombstoneTTL.
	PresenceAbsent Presence = iota
	// PresencePresent is a record that loads.
	PresencePresent
	// PresenceUnreadable is a record the store could not load: a fault, not an absence.
	PresenceUnreadable
)

// ChatGone reports whether chatID's record is proven absent: never written, removed, or deleted within tombstoneTTL. It
// takes no lock, so the digest does not park behind a save; a store that cannot be read is an error: unknown.
func (s *Store) ChatGone(ctx context.Context, chatID marotte.ChatID) (bool, error) {
	if _, err := s.pathFor(chatID); err != nil || s.isTombstoned(chatID) {
		return true, nil
	}
	err := s.headerErr(ctx, chatID)
	if errors.Is(err, ErrChatNotFound) {
		return true, nil
	}
	return false, err
}

// PublishIfPresent runs publish iff chatID's record loads, holding the chat's lock across the
// load and publish, so no Delete or purge lands between them; a record that exists but does not
// decode is PresenceUnreadable. publish must not call the store: the lock is not reentrant.
func (s *Store) PublishIfPresent(ctx context.Context, chatID marotte.ChatID, publish func()) Presence {
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	p := s.loadedPresence(ctx, chatID)
	if p == PresencePresent {
		publish()
	}
	return p
}

// loadedPresence is Presence by a full load. The caller holds the chat's lock.
func (s *Store) loadedPresence(ctx context.Context, chatID marotte.ChatID) Presence {
	if _, err := s.pathFor(chatID); err != nil || s.isTombstoned(chatID) {
		return PresenceAbsent
	}
	switch _, err := s.load(ctx, chatID); {
	case err == nil:
		return PresencePresent
	case errors.Is(err, ErrChatNotFound):
		return PresenceAbsent
	default:
		return PresenceUnreadable
	}
}

// headerErr is nil when chatID has a record, ErrChatNotFound when it has none, else the fault. No lock.
func (s *Store) headerErr(ctx context.Context, chatID marotte.ChatID) error {
	if _, err := s.pathFor(chatID); err != nil {
		return err
	}
	there, err := s.db.HasChat(ctx, string(chatID))
	if err == nil && !there {
		err = ErrChatNotFound
	}
	return err
}

// pathFor is the folder of the Bot chatID, and refuses an id that is no chat id.
func (s *Store) pathFor(chatID marotte.ChatID) (string, error) {
	id := string(chatID)
	// The ".." test is already implied by chatIDPattern; it is the guard form
	// CodeQL's go/path-injection recognises, which a custom predicate is not.
	if !chatIDPattern(chatID) || strings.Contains(id, "..") {
		return "", errInvalidChatID(chatID)
	}
	return filepath.Join(s.dir, id), nil
}

func (s *Store) header(chatID marotte.ChatID) EntryHeader { return NewEntryHeader(s.db, chatID) }

// load reads the chat's record; ErrChatNotFound when it has none. The caller holds the chat's lock.
func (s *Store) load(ctx context.Context, chatID marotte.ChatID) (*marotte.Chat, error) {
	if _, err := s.pathFor(chatID); err != nil {
		return nil, err
	}
	return s.header(chatID).Read(ctx)
}

// Every mutation except a composer autosave goes through here, since every other mutation IS
// activity.
func (s *Store) save(ctx context.Context, chatID marotte.ChatID, chat *marotte.Chat) error {
	chat.UpdatedAt = time.Now().UnixMilli()
	return s.writeHeader(ctx, chatID, chat)
}

// writeHeader saves the chat's record, leaving UpdatedAt exactly as the caller left it, which is what SetDraft needs. The
// caller holds the per-chat mutex. The chat's own id is held against the one it is saved under, or it would replace the
// record that id names, under the requested id's lock.
func (s *Store) writeHeader(ctx context.Context, chatID marotte.ChatID, chat *marotte.Chat) error {
	if _, err := s.pathFor(chatID); err != nil {
		return err
	}
	if chat.ID != string(chatID) {
		return errChatIDMismatch(chatID, chat.ID)
	}
	if err := headerWriteFault(chatID); err != nil {
		return err
	}
	if err := s.header(chatID).write(ctx, chat); err != nil {
		return err
	}
	if chat.Bot != nil {
		s.syncBotFile(ctx, chatID, chat)
	}
	return nil
}

// headerWriteFault is a test seam for one chat's record that cannot be saved.
var headerWriteFault = func(marotte.ChatID) error { return nil }
