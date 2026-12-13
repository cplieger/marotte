package chat

import (
	"context"
	"errors"
	"fmt"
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

// Dir returns the store's base directory.
func (s *Store) Dir() string { return s.dir }

// errSwept is remove's answer for a directory that held no header and was swept: no chat was there, so it is
// os.ErrNotExist to every caller, and the delete logs the sweep rather than a no-op.
var errSwept = fmt.Errorf("header-less chat directory swept: %w", os.ErrNotExist)

// remove deletes a chat's directory and tombstones the id (only a chat that existed). The log is
// closed and tombstoned first, so a folding turn cannot re-create entries.jsonl under the directory
// being unlinked. The caller must hold Lock for chatID. Returns the `chats` version minted, or ""
// when nothing was removed.
func (s *Store) remove(chatID marotte.ChatID) (string, error) {
	dir, err := s.pathFor(chatID)
	if err != nil {
		return "", err
	}
	if v, ok := s.logs.LoadAndDelete(chatID); ok {
		if l, isLog := v.(*EntryLog); isLog {
			_ = l.Remove()
		}
	}
	s.removeSubagentLogs(chatID)
	// The index entry and the Bot set's go whatever the remove reports: a chat that was already gone
	// has no business staying findable.
	s.index.drop(chatID)
	s.bots.drop(chatID)
	s.botFiles.forget(chatID)
	if err := headerStat(filepath.Join(dir, headerFileName)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// A directory with no header is not a chat; sweep whatever is there, and say so when the sweep fails.
			if _, dirErr := os.Lstat(dir); errors.Is(dirErr, os.ErrNotExist) { //nolint:gosec,nolintlint // G703: as above
				return "", os.ErrNotExist
			}
			if rmErr := removeDir(chatID, dir); rmErr != nil {
				return "", rmErr
			}
			return s.versions.BumpCounter(subject.KindChats, ""), errSwept
		}
		return "", err
	}
	var name string
	if c, err := s.header(chatID).Read(context.Background()); err == nil {
		name = c.Name
	}
	if err := removeDir(chatID, dir); err != nil {
		return "", err
	}
	s.markDeleted(chatID, name)
	s.forgetReconciled(chatID)
	return s.versions.BumpCounter(subject.KindChats, ""), nil
}

// removeDir removes a chat directory; the caller holds the chat's lock.
func removeDir(chatID marotte.ChatID, dir string) error {
	if err := removeDirFault(chatID); err != nil {
		return err
	}
	return os.RemoveAll(dir) //nolint:gosec,nolintlint // G703: dir is pathFor's join over a validated chat id
}

// removeDirFault is a test seam: a root-run test cannot make a directory unremovable with file modes.
var removeDirFault = func(marotte.ChatID) error { return nil }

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

// Presence is what PublishIfPresent's header load said about a chat id's record.
type Presence int

const (
	// PresenceAbsent is a record that does not exist: never written, removed, or deleted within
	// tombstoneTTL.
	PresenceAbsent Presence = iota
	// PresencePresent is a header that loads.
	PresencePresent
	// PresenceUnreadable is a header the store could not load: a storage fault, not an absence.
	PresenceUnreadable
)

// ChatGone reports whether chatID's record is proven absent: never written, removed, or deleted within
// tombstoneTTL. A header that stats answers false without the chat's lock, so the digest does not park
// behind a Mutate's fsync; absence is proven only under the lock, which a create holds from its mkdir to
// its first header rename. A header that cannot be stat'ed, or a cancelled ctx, is an error: unknown.
func (s *Store) ChatGone(ctx context.Context, chatID marotte.ChatID) (bool, error) {
	if _, err := s.pathFor(chatID); err != nil {
		return true, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if s.headerErr(chatID) == nil && !s.isTombstoned(chatID) {
		return false, nil
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if s.isTombstoned(chatID) {
		return true, nil
	}
	switch err := s.headerErr(chatID); {
	case err == nil:
		return false, nil
	case errors.Is(err, os.ErrNotExist):
		return true, nil
	default:
		return false, err
	}
}

// PublishIfPresent runs publish iff chatID's record loads, holding the chat's lock across the
// load and publish, so no Delete or purge lands between them; a header that exists but does not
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

// loadedPresence is Presence by a full header load rather than a stat. The caller holds the chat's lock.
func (s *Store) loadedPresence(ctx context.Context, chatID marotte.ChatID) Presence {
	if _, err := s.pathFor(chatID); err != nil || s.isTombstoned(chatID) {
		return PresenceAbsent
	}
	switch _, err := s.load(ctx, chatID); {
	case err == nil:
		return PresencePresent
	case errors.Is(err, os.ErrNotExist):
		return PresenceAbsent
	default:
		return PresenceUnreadable
	}
}

// headerErr is the header's stat: nil when present, os.ErrNotExist when absent, else the fault.
// No lock.
func (s *Store) headerErr(chatID marotte.ChatID) error {
	dir, err := s.pathFor(chatID)
	if err != nil {
		return err
	}
	return headerStat(filepath.Join(dir, headerFileName))
}

// errHeaderNotRegular is a chat.json that is a symlink, directory or device: the no-follow header read refuses it,
// so it is a fault here too, never an absence (a dangling symlink's ENOENT names its target, not the header).
var errHeaderNotRegular = errors.New("chat header is not a regular file")

// headerStat classifies the header at path without following a symlink, as openChatFile reads it: nil when a regular
// file, os.ErrNotExist only when nothing is at path, else the fault.
func headerStat(path string) error {
	//nolint:gosec,nolintlint // G703: the path is <root>/<id>/chat.json over an id a door already admitted
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is %s", errHeaderNotRegular, path, fi.Mode().Type())
	}
	return nil
}

// pathFor is the chat's DIRECTORY.
func (s *Store) pathFor(chatID marotte.ChatID) (string, error) {
	id := string(chatID)
	// The ".." test is already implied by chatIDPattern; it is the guard form
	// CodeQL's go/path-injection recognises, which a custom predicate is not.
	if !chatIDPattern(chatID) || strings.Contains(id, "..") {
		return "", errInvalidChatID(chatID)
	}
	return filepath.Join(s.dir, id), nil
}

// The id is validated by every caller's pathFor; this is the one place the two file names meet.
func (s *Store) header(chatID marotte.ChatID) EntryHeader {
	return NewEntryHeader(filepath.Join(s.dir, string(chatID)))
}

// load reads the chat's header; os.ErrNotExist when it has none. The caller holds the chat's lock. A header written
// before Record existed gets one here, persisted before any caller sees it (mintRecord).
func (s *Store) load(ctx context.Context, chatID marotte.ChatID) (*marotte.Chat, error) {
	if _, err := s.pathFor(chatID); err != nil {
		return nil, err
	}
	c, err := s.header(chatID).Read(ctx)
	if err != nil || c.Record != "" {
		return c, err
	}
	return s.mintRecord(ctx, chatID, c)
}

// mintRecord gives c, a legacy header read under the held lock, its identity, written through writeHeader so
// UpdatedAt, and with it History order and the retention clock, stays. No id is handed out unsaved. One process per
// data directory makes the lock enough.
func (s *Store) mintRecord(ctx context.Context, chatID marotte.ChatID, c *marotte.Chat) (*marotte.Chat, error) {
	c.Record = newRecordID()
	if err := s.writeHeader(ctx, chatID, c); err != nil {
		return nil, fmt.Errorf("chat: persist a legacy header's record: %w", err)
	}
	s.versions.BumpCounter(subject.KindChat, string(chatID))
	return c, nil
}

// Every mutation except a composer autosave goes through here, since every other mutation IS
// activity.
func (s *Store) save(ctx context.Context, chatID marotte.ChatID, chat *marotte.Chat) error {
	chat.UpdatedAt = time.Now().UnixMilli()
	return s.writeHeader(ctx, chatID, chat)
}

// writeHeader atomically replaces the chat's header, leaving UpdatedAt exactly as
// the caller left it — which is what SetDraft needs. The caller holds the per-chat
// mutex.
//
// THE DESTINATION IS THE ARGUMENT, and the object's own id is verified against it:
// a chat whose stored id is not its directory would otherwise overwrite the header
// that id names, under the requested id's lock.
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
	s.bots.note(chatID, chat.Bot != nil)
	if chat.Bot != nil {
		s.syncBotFile(ctx, chatID, chat)
	}
	return nil
}

// headerWriteFault is a test seam: a root-run test cannot make a header unwritable with file modes.
var headerWriteFault = func(marotte.ChatID) error { return nil }
