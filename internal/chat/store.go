// Package chat implements per-chat persistence: one directory per chat under
// <dir>/<chat_id>/ holding chat.json, the header, and entries.jsonl, the turn log.
// The header is atomically replaced on every mutation; the log is appended one sealed
// entry at a time. The directory listing is the index, and the store is the single
// source of truth for chat state. A chat's ACP session id lives in the header so a
// container restart can resume via session/load.
package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/coalesce"
	"github.com/cplieger/marotte/internal/filemode"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
)

// errInvalidUTF8 marks content that cannot round-trip through JSON, the storage format.
var errInvalidUTF8 = errors.New("chat: content contains invalid UTF-8")

var errDraftTooLarge = errors.New("chat: draft exceeds the size cap")

// The two ways a staged attachment list is refused at the store: more entries than
// marotte.MaxAttachments, and a path empty, over the byte cap or not UTF-8.
var (
	errTooManyAttachments = errors.New("chat: too many attachments")
	errBadAttachmentPath  = errors.New("chat: attachment path is empty or too long")
)

type broadcaster interface {
	Broadcast(ctx context.Context, evt marotte.ServerEvent)
}

// Compile-time assertion: Store satisfies archive.StoreAccess.
var _ archive.StoreAccess = (*Store)(nil)

// fileMode is the on-disk mode for chat files. The parent dir uses 0o700 because
// chat content may contain secrets the user pasted into prompts.
const (
	fileMode = 0o600
	dirMode  = 0o700
)

// OpenTurnTail is one open turn of a chat as the runtime holds it: the turn id and
// the entries still coalescing, which the GET serves beside the log's window.
type OpenTurnTail struct {
	ID      string
	Entries []marotte.OpenEntry
}

// Store owns the chat directory. Each chat has its own mutex so different chats
// never block each other; same-chat mutations serialize, header writes and log
// appends alike. A short-TTL tombstone set closes the delete-during-turn race:
// without it, an append arriving after a concurrent Delete would re-create the chat
// directory as a ghost row.
type Store struct {
	// broadcast is atomic because the composition root wires it after construction, beside a header flush the
	// coalescer's timer may already run (publishHeader).
	broadcast atomic.Pointer[broadcaster]
	tombstone map[marotte.ChatID]tombstone
	versions  *subject.Versions
	epoch     func() string
	live      func(chatID marotte.ChatID) bool
	openTurns func(chatID marotte.ChatID) []OpenTurnTail
	// hookStatusShown is kiro-cli's hooks.showStatus; nil reads as its default, on.
	hookStatusShown func() bool
	locks           sync.Map
	logs            sync.Map
	keep            keepSets
	listScans       listFlight
	dir             string
	index           searchIndex
	// headers folds a chat's header saves into one chat_updated per window (publishHeader).
	headers *coalesce.Notifier[marotte.ChatID]
	// boot is minted once per process; a process-scope keep fact under another boot id is dead.
	boot    string
	bots    botSet
	fileCap chatFileCap
	tombMu  sync.Mutex
}

// tombstoneTTL is how long a deleted chat id blocks re-creation via Mutate: longer
// than any real prompt roundtrip, short enough not to blacklist a recycled id.
const tombstoneTTL = 10 * time.Minute

// headerPublishWindow is how long a chat's header saves coalesce before one chat_updated goes out.
// A prompt's open and its close each save the header three to five times within about 6 ms; 25 ms
// folds each burst into one frame and is below a visible delay. A var so the marotte_test fixture
// can widen it.
var headerPublishWindow = 25 * time.Millisecond

// tombstone keeps the display name a deleted chat had, because the record goes before
// its bridge's teardown and a notice that bridge raises meanwhile still names it.
type tombstone struct {
	at   time.Time
	name string
}

// NewStore opens (or creates) the chat directory at dir; an error means startup must fail. A mode
// that cannot be enforced only warns, because the running container is the operator's way in to
// repair /config.
func NewStore(dir string, opts ...StoreOption) (*Store, error) {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("chat store: mkdir %s: %w", dir, err)
	}
	// MkdirAll's mode is only a request (setgid parents, inheritable ACLs). EnforceDir re-stats the
	// descriptor it chmod'ed, so the mode logged below is what the filesystem stored, and it
	// refuses a symlink at the name.
	stored, err := filemode.EnforceDir(dir, dirMode)
	mode := stored.String()
	if err != nil {
		slog.Warn("chat store: chat dir is not 0700 and could not be made 0700; chat content may be readable by other users on this host",
			"dir", dir, "error", err)
		// The mode is genuinely UNKNOWN here (the open or the stat failed), so the
		// breadcrumb must not print a zero FileMode as an observation.
		mode = "unverified"
	}
	slog.Info("chat store: opened", "dir", dir, "mode", mode)
	s := &Store{
		dir:       dir,
		fileCap:   resolveChatFileCap(),
		tombstone: make(map[marotte.ChatID]tombstone),
		versions:  &subject.Versions{},
		keep:      newKeepSets(),
		bots:      newBotSet(),
		boot:      randomHex(16),
	}
	s.headers = coalesce.New(headerPublishWindow, s.publishHeader)
	// Options land AFTER the derivation so an option overrides it, and the
	// derivation's own log line still records what the container asked for.
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

// StoreOption configures optional dependencies on a Store at construction time.
type StoreOption func(*Store)

// WithBroadcaster sets the SSE broadcaster used by the store to emit
// chat_created / chat_updated / chat_deleted events.
func WithBroadcaster(b broadcaster) StoreOption {
	return func(s *Store) { s.broadcast.Store(&b) }
}

// WithVersions makes the store mint its `chat` and `chats` versions into the
// shared registry the digest resolver and the REST envelopes read. Without it
// the store mints into a private registry, which keeps every return honest but
// reaches no resolver.
func WithVersions(v *subject.Versions) StoreOption {
	return func(s *Store) { s.versions = v }
}

// WithEpoch supplies the hub epoch the two chat GET envelopes stamp beside their
// version. Without it the stamps carry no epoch, which a client's version map
// refuses, so composition always wires it.
func WithEpoch(fn func() string) StoreOption {
	return func(s *Store) { s.epoch = fn }
}

// WithLiveTurn registers the runtime's turn-in-flight predicate, so this package's
// HTTP surface can STATE whether the chat's own turn is live rather than infer it
// from the log. Injected post-construction because the agent runtime needs the
// store, so the store cannot import it.
func WithLiveTurn(fn func(chatID marotte.ChatID) bool) StoreOption {
	return func(s *Store) { s.live = fn }
}

// WithOpenTurns registers the runtime's reader of a chat's open turns and their
// still-coalescing entries, the content half of what WithLiveTurn states: the GET
// serves them as open_entries beside the log's window, and stamps one live_turn
// subject per open turn it serves.
func WithOpenTurns(fn func(chatID marotte.ChatID) []OpenTurnTail) StoreOption {
	return func(s *Store) { s.openTurns = fn }
}

// WithHookStatusShown registers the reader of kiro-cli's hooks.showStatus, so search skips the hooks the transcript
// draws nothing for while it is off. Injected post-construction for the reason WithLiveTurn states.
func WithHookStatusShown(fn func() bool) StoreOption {
	return func(s *Store) { s.hookStatusShown = fn }
}

// broadcaster is the wired broadcaster, or nil before WithBroadcaster.
func (s *Store) broadcaster() broadcaster {
	if b := s.broadcast.Load(); b != nil {
		return *b
	}
	return nil
}

// isLiveChat reports whether the chat's own turn is open, a prompt is admitted and
// awaiting its bracket, or the admission slot is held. False when no predicate was
// injected: an unwired Store reads the record as final, the safe direction.
func (s *Store) isLiveChat(chatID marotte.ChatID) bool {
	if s.live == nil {
		return false
	}
	return s.live(chatID)
}

func chatIDPattern(id marotte.ChatID) bool {
	return ids.ValidChatID(string(id))
}

// Get returns the chat's header at chatID, or false if it does not exist or could not be read.
func (s *Store) Get(ctx context.Context, chatID marotte.ChatID) (*marotte.Chat, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	c, found, err := s.Lookup(ctx, chatID)
	if err != nil {
		slog.Error("chat get", "chat_id", chatID, "error", err)
	}
	return c, found
}

// Lookup returns the chat's header at chatID and whether it was found: not found with a nil error
// only when no record exists; an error means the record could not be read, so it may still exist.
func (s *Store) Lookup(ctx context.Context, chatID marotte.ChatID) (*marotte.Chat, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	c, err := s.load(ctx, chatID)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return c, true, nil
}

// restStamp builds a REST envelope's stamp: the version with the hub epoch.
func (s *Store) restStamp(kind subject.Kind, ref, version string) *marotte.SubjectStamp {
	stamp := marotte.NewSubjectStamp(string(kind), ref, version)
	if s.epoch != nil {
		stamp.Epoch = s.epoch()
	}
	return stamp
}

// Mutate is the header's mutation primitive: load → apply → save under the per-chat mutex, on the
// current header or a fresh zero-value chat, then chat_created at once or one coalesced
// chat_updated (publishHeader). Returning false aborts without side effects; a write to a recently
// deleted id is refused with ErrTombstoned.
//
// A mutator must not overwrite c.ID (refused); c.CreatedAt and c.Record are restored. The returned version is the
// `chat:<id>` version this save minted, or "" when the mutator declined.
func (s *Store) Mutate(ctx context.Context, chatID marotte.ChatID, mutate func(c *marotte.Chat, exists bool) bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	return s.mutateLocked(ctx, chatID, mutate)
}

// mutateLocked is Mutate's body, for a caller already holding the chat's lock.
func (s *Store) mutateLocked(ctx context.Context, chatID marotte.ChatID, mutate func(c *marotte.Chat, exists bool) bool) (string, error) {
	version, c, exists, err := s.saveLocked(ctx, chatID, mutate)
	if err != nil || c == nil {
		return version, err
	}
	if exists {
		s.headers.Mark(chatID)
	} else {
		s.announceCreated(ctx, chatID, c)
	}
	return version, nil
}

// saveLocked is mutateLocked without the announce: it answers the saved header, nil when nothing
// was saved, and leaves the publish to the caller.
func (s *Store) saveLocked(ctx context.Context, chatID marotte.ChatID, mutate func(c *marotte.Chat, exists bool) bool) (version string, saved *marotte.Chat, exists bool, err error) {
	c, err := s.load(ctx, chatID)
	exists = err == nil
	var priorChain []string
	switch {
	case exists:
		priorChain = c.SessionChain()
	case !errors.Is(err, os.ErrNotExist):
		return "", nil, exists, err
	default:
		if c, err = s.newRecord(chatID); err != nil {
			return "", nil, exists, err
		}
	}
	originalCreatedAt, originalRecord := c.CreatedAt, c.Record
	if !mutate(c, exists) {
		return "", nil, exists, nil
	}
	// A reassigned id would let s.save write under a mismatched per-chat mutex.
	if c.ID != string(chatID) {
		slog.Error("chat mutate: mutator reassigned chat id",
			"expected", logsafe.Field(string(chatID)), "got", logsafe.Field(c.ID))
		return "", nil, exists, fmt.Errorf("chat mutate: mutator reassigned id %q → %q", chatID, c.ID)
	}
	c.CreatedAt, c.Record = originalCreatedAt, originalRecord
	if err := s.admitSave(chatID, c, exists, priorChain); err != nil {
		return "", nil, exists, err
	}
	if err := validateChatUTF8(c); err != nil {
		return "", nil, exists, err
	}
	if err := s.save(ctx, chatID, c); err != nil {
		return "", nil, exists, err
	}
	if !exists {
		s.markReconciled(chatID)
	}
	// The cross-chat filter indexes the title, so a header write invalidates it.
	s.index.drop(chatID)
	version = s.versions.BumpCounter(subject.KindChat, string(chatID))
	slog.Debug("chat mutate", "chat_id", logsafe.Field(string(chatID)), "existed", exists)
	return version, c, exists, nil
}

// newRecord is the zero record a create starts from. A late write must not resurrect a deleted chat as a ghost row:
// the refusal is named because a caller reading it as success would spawn a bridge for output discarded at persist.
func (s *Store) newRecord(chatID marotte.ChatID) (*marotte.Chat, error) {
	if s.inTeardown(chatID) {
		return nil, ErrInTeardown
	}
	if s.isTombstoned(chatID) {
		slog.Info("chat: refused to resurrect tombstoned id", "chat_id", logsafe.Field(string(chatID)))
		return nil, ErrTombstoned
	}
	return &marotte.Chat{ID: string(chatID), CreatedAt: time.Now().UnixMilli(), Record: newRecordID()}, nil
}

// newRecordID mints a record identity: "r-" and the hex of 12 bytes from crypto/rand, unique per record.
func newRecordID() string {
	var b [12]byte
	rand.Read(b[:])
	return "r-" + hex.EncodeToString(b[:])
}

// admitSave refuses a save that binds a session whose chat is being torn down, and starts a created record's keep
// state (startKeep).
func (s *Store) admitSave(chatID marotte.ChatID, c *marotte.Chat, exists bool, priorChain []string) error {
	if s.bindsTornDownSession(priorChain, c.SessionChain()) {
		slog.Info("chat: refused to bind a session whose chat is being torn down", "chat_id", logsafe.Field(string(chatID)))
		return ErrInTeardown
	}
	if !exists {
		startKeep(c)
	}
	return nil
}

// validateChatUTF8 returns errInvalidUTF8 when the chat name or the composer draft
// is not valid UTF-8 — content that would not round-trip through the JSON storage
// format.
func validateChatUTF8(c *marotte.Chat) error {
	if !utf8.ValidString(c.Name) {
		return errInvalidUTF8
	}
	if !utf8.ValidString(c.Draft) {
		return errInvalidUTF8
	}
	return nil
}

// announceCreated mints the `chats` version for a created record and emits chat_created stamped
// with it, at once: a create is never coalesced, so no later frame can reach a page before it.
func (s *Store) announceCreated(ctx context.Context, chatID marotte.ChatID, c *marotte.Chat) {
	chatsVersion := s.versions.BumpCounter(subject.KindChats, "")
	b := s.broadcaster()
	if b == nil {
		return
	}
	frame := marotte.NewEvent(marotte.EventChatCreated, chatID, s.wireHeader(chatID, c))
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindChats), "", chatsVersion)
	b.Broadcast(ctx, frame)
}

// publishHeader is the header coalescer's flush: it mints one `chats` version covering every save
// the window absorbed and emits one chat_updated carrying the header as it is now. It runs under the
// chat's lock, so a Delete either lands first, leaving no record and no frame, or lands after,
// its chat_deleted following this frame. A flush bumps `chats` unless the record is gone,
// broadcaster or not, because title, updated_at and sort order moved.
func (s *Store) publishHeader(chatID marotte.ChatID) {
	ctx := context.Background()
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	c, err := s.load(ctx, chatID)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	chatsVersion := s.versions.BumpCounter(subject.KindChats, "")
	if err != nil {
		slog.Warn("chat header publish: header unreadable, list version bumped without a frame",
			"chat_id", logsafe.Field(string(chatID)), "error", err)
		return
	}
	b := s.broadcaster()
	if b == nil {
		return
	}
	frame := marotte.NewEvent(marotte.EventChatUpdated, chatID, s.wireHeader(chatID, c))
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindChats), "", chatsVersion)
	b.Broadcast(ctx, frame)
}

// wireHeader is the header every chat producer in this package sends: c.Header() plus the read
// position of the chat's log when this process has it open. It never opens a log, so a chat whose
// log is closed carries 0, which no client counts as unread.
func (s *Store) wireHeader(chatID marotte.ChatID, c *marotte.Chat) marotte.ChatHeader {
	h := c.Header()
	h.ReadPosition = s.openReadPosition(chatID)
	return h
}

// openReadPosition is the read position of the chat's log if this process has it open, else 0.
func (s *Store) openReadPosition(chatID marotte.ChatID) uint64 {
	if v, ok := s.logs.Load(chatID); ok {
		if l, isLog := v.(*EntryLog); isLog {
			return l.readPosition()
		}
	}
	return 0
}

// SetDraft persists the chat's unsent composer text. Not a Mutate: it leaves UpdatedAt alone
// (retention ages from it) and broadcasts nothing; a missing chat is a no-op. Returns nil when
// nothing was written, else the whole composer state for the draft_changed broadcast.
func (s *Store) SetDraft(ctx context.Context, chatID marotte.ChatID, text string) (*marotte.ComposerState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The command boundary already refuses both, but the store owns what reaches the
	// file, and a draft that cannot round-trip through JSON is unloadable.
	if len(text) > marotte.MaxDraftBytes {
		return nil, errDraftTooLarge
	}
	if !utf8.ValidString(text) {
		return nil, errInvalidUTF8
	}
	return s.setComposer(ctx, chatID, "chat draft", func(c *marotte.Chat) bool {
		if c.Draft == text {
			return false
		}
		c.Draft = text
		return true
	})
}

// SetAttachments persists the paths staged beside the chat's draft, replacing
// whatever was there. The draft's twin: no Mutate, so UpdatedAt is untouched, and no
// record means no-op rather than a created chat. An empty slice clears the row.
func (s *Store) SetAttachments(ctx context.Context, chatID marotte.ChatID, paths []string) (*marotte.ComposerState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The store owns what reaches the file; see SetDraft.
	if len(paths) > marotte.MaxAttachments {
		return nil, errTooManyAttachments
	}
	for _, p := range paths {
		if p == "" || len(p) > marotte.MaxAttachmentPathBytes {
			return nil, errBadAttachmentPath
		}
		if !utf8.ValidString(p) {
			return nil, errInvalidUTF8
		}
	}
	next := slices.Clone(paths)
	if len(next) == 0 {
		// nil rather than empty: `omitempty` keeps the field out of the chat file.
		next = nil
	}
	return s.setComposer(ctx, chatID, "chat attachments", func(c *marotte.Chat) bool {
		if slices.Equal(c.Attachments, next) {
			return false
		}
		c.Attachments = next
		return true
	})
}

// setComposer is the shared body of the two composer writers: load under the chat's
// own lock, apply, write only when something moved, and report the state that
// landed. `what` names the caller in the mismatch log.
func (s *Store) setComposer(ctx context.Context, chatID marotte.ChatID, what string, apply func(*marotte.Chat) bool) (*marotte.ComposerState, error) {
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	c, err := s.load(ctx, chatID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	// This record claims to be a different chat, so nothing about it can be
	// persisted under this id's lock.
	if c.ID != string(chatID) {
		slog.Error(what+": chat header holds another chat's id",
			"chat_id", chatID, "stored_id", c.ID)
		return nil, errChatIDMismatch(chatID, c.ID)
	}
	if !apply(c) {
		return nil, nil
	}
	if err := s.writeHeader(ctx, chatID, c); err != nil {
		return nil, err
	}
	state := c.Composer()
	// The composer is part of the `chat` projection, so the write bumps `chat` even though it
	// bypasses save; the version rides the returned state.
	state.Version = s.versions.BumpCounter(subject.KindChat, string(chatID))
	return &state, nil
}

// Delete removes the chat directory, tombstones the id and broadcasts chat_deleted. It answers
// the session chain of the record it removed, read under the same lock as the removal, so a
// session a concurrent Mutate records is either in that chain or refused with ErrTombstoned.
// A missing chat is a no-op with a nil chain. A header that exists but cannot be read (a
// fault, a decode failure, a cancelled ctx) removes nothing and answers that error: the chain
// it holds is the caller's teardown input.
func (s *Store) Delete(ctx context.Context, chatID marotte.ChatID) (sessionChain []string, err error) {
	sessionChain, _, err = s.DeleteIf(ctx, chatID, nil)
	return sessionChain, err
}

// DeleteIf is Delete when doomed, run on the record under the chat's lock, answers true; a nil doomed always does.
// A record doomed spares is kept untouched, answering deleted false and a nil error. With a doomed set, a missing
// header removes nothing and answers os.ErrNotExist, since no record is there to judge; with a nil one it is
// Delete's no-op.
func (s *Store) DeleteIf(ctx context.Context, chatID marotte.ChatID, doomed func(*marotte.Chat) bool) (sessionChain []string, deleted bool, err error) {
	return s.deleteIf(ctx, chatID, doomed, false)
}

// DeleteDoomed is DeleteIf for a close that dooms a record: a missing header leaves no record to spare, so under the
// same lock that found it gone the header-less directory is swept, chat_deleted announced, and deleted answered. A
// record created at the id afterwards is a new one the close never removes, announced after the delete.
func (s *Store) DeleteDoomed(ctx context.Context, chatID marotte.ChatID, doomed func(*marotte.Chat) bool) (sessionChain []string, deleted bool, err error) {
	return s.deleteIf(ctx, chatID, doomed, true)
}

func (s *Store) deleteIf(ctx context.Context, chatID marotte.ChatID, doomed func(*marotte.Chat) bool, sweepMissing bool) (sessionChain []string, deleted bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	m := s.lock(chatID)
	m.Lock()
	c, loadErr := s.load(ctx, chatID)
	switch {
	case loadErr == nil && doomed != nil && !doomed(c):
		m.Unlock()
		return nil, false, nil
	case doomed != nil && !sweepMissing && errors.Is(loadErr, os.ErrNotExist):
		m.Unlock()
		return nil, false, loadErr
	case loadErr == nil:
		sessionChain = c.SessionChain()
	case !errors.Is(loadErr, os.ErrNotExist):
		m.Unlock()
		return nil, false, loadErr
	}
	chatsVersion, rmErr := s.remove(chatID)
	missing := errors.Is(rmErr, os.ErrNotExist)
	if rmErr != nil && !missing {
		m.Unlock()
		return nil, false, rmErr
	}
	// Announced before the lock drops, as Mutate announces a create under it: a create waiting on the lock is announced
	// after this delete, so no client drops the record it created.
	s.broadcastDeleted(ctx, chatID, chatsVersion)
	m.Unlock()
	switch {
	case errors.Is(rmErr, errSwept):
		slog.Info("chat delete: swept a header-less directory", "chat_id", chatID)
	case missing:
		slog.Info("chat delete: no-op on missing chat", "chat_id", chatID)
	default:
		// Read outside markDeleted's lock; a creep pattern needs no dedicated gauge.
		s.tombMu.Lock()
		tombCount := len(s.tombstone)
		s.tombMu.Unlock()
		slog.Debug("chat delete", "chat_id", chatID, "tombstones", tombCount)
	}
	return sessionChain, true, nil
}

// broadcastDeleted announces a removal stamped with the `chats` version remove minted. It reads the broadcaster at
// call time, so one wired after construction still reaches every delete.
func (s *Store) broadcastDeleted(ctx context.Context, chatID marotte.ChatID, chatsVersion string) {
	b := s.broadcaster()
	if b == nil {
		return
	}
	frame := marotte.NewEvent(marotte.EventChatDeleted, chatID, marotte.ChatDeletedPayload{ID: string(chatID)})
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindChats), "", chatsVersion)
	b.Broadcast(ctx, frame)
}
