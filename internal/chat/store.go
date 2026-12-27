// Package chat implements per-chat persistence: one directory per chat under
// <dir>/<chat_id>/ holding chat.json, the header, and entries.jsonl, the turn log.
// The header is atomically replaced on every mutation; the log is appended one sealed
// entry at a time. The directory listing is the index, and the store is the single
// source of truth for chat state. A chat's ACP session id lives in the header so a
// container restart can resume via session/load.
package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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
	broadcast  atomic.Pointer[broadcaster]
	tombstone  map[marotte.ChatID]tombstone
	versions   *subject.Versions
	epoch      func() string
	live       func(chatID marotte.ChatID) (bool, marotte.LiveRev)
	openTurns  func(chatID marotte.ChatID) []OpenTurnTail
	takenDraft func(chatID marotte.ChatID) string
	// hookStatusShown is kiro-cli's hooks.showStatus; nil reads as its default, on.
	hookStatusShown func() bool
	locks           sync.Map
	logs            sync.Map
	// subLogs is each cached child log by subagentKey (store_subagent.go), guarded by the parent's lock.
	subLogs   sync.Map
	keep      keepSets
	listScans listFlight
	dir       string
	index     searchIndex
	// headers folds a chat's header saves into one chat_updated per window (publishHeader).
	headers *coalesce.Notifier[marotte.ChatID]
	// published is each chat's header as its last chat_created or chat_updated encoded it, so a flush
	// that would send the same row mints no `chats` version. Read and written under the chat's lock.
	published sync.Map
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

// WithLiveTurn registers the runtime's turn-in-flight predicate and the revision it answers at, so this package's
// HTTP surface can STATE whether the chat's own turn is live rather than infer it from the log. Injected
// post-construction because the agent runtime needs the store, so the store cannot import it.
func WithLiveTurn(fn func(chatID marotte.ChatID) (bool, marotte.LiveRev)) StoreOption {
	return func(s *Store) { s.live = fn }
}

// WithOpenTurns registers the runtime's reader of a chat's open turns and their
// still-coalescing entries, the content half of what WithLiveTurn states: the GET
// serves them as open_entries beside the log's window, and stamps one live_turn
// subject per open turn it serves.
func WithOpenTurns(fn func(chatID marotte.ChatID) []OpenTurnTail) StoreOption {
	return func(s *Store) { s.openTurns = fn }
}

// WithTakenDraft registers the runtime's reader of the words a resend took from a chat's message box: the GET serves
// them as `taken` beside the draft, so a device that missed the draft_changed frame drops them from its box.
// Injected post-construction for the reason WithLiveTurn states.
func WithTakenDraft(fn func(chatID marotte.ChatID) string) StoreOption {
	return func(s *Store) { s.takenDraft = fn }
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
// awaiting its bracket, or the admission slot is held, with the revision that says so.
// False at the zero revision when no predicate was injected: an unwired Store reads the
// record as final, the safe direction.
func (s *Store) isLiveChat(chatID marotte.ChatID) (bool, marotte.LiveRev) {
	if s.live == nil {
		return false, marotte.LiveRev{}
	}
	return s.live(chatID)
}

func chatIDPattern(id marotte.ChatID) bool {
	return ids.ValidChatID(string(id))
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
// `chat:<id>` version this save minted, or "" when the mutator declined or left an existing header as it was: an
// unchanged value is no activity, so it writes nothing, moves no UpdatedAt and publishes nothing.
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
	var before []byte
	if exists {
		before, _ = json.Marshal(c)
	}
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
	if before != nil {
		if after, err := json.Marshal(c); err == nil && bytes.Equal(before, after) {
			return "", nil, exists, nil
		}
	}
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
func newRecordID() marotte.RecordID {
	var b [12]byte
	rand.Read(b[:])
	return marotte.RecordID("r-" + hex.EncodeToString(b[:]))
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
	h := s.wireHeader(chatID, c)
	s.notePublished(chatID, &h)
	b := s.broadcaster()
	if b == nil {
		return
	}
	frame := marotte.NewEvent(marotte.EventChatCreated, chatID, h)
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindChats), "", chatsVersion)
	b.Broadcast(ctx, frame)
}

// publishHeader is the header coalescer's flush: it mints one `chats` version covering every save
// the window absorbed and emits one chat_updated carrying the header as it is now. It runs under the
// chat's lock, so a Delete either lands first, leaving no record and no frame, or lands after,
// its chat_deleted following this frame. A flush whose header encodes as the last one published
// mints nothing and sends nothing; any other bumps `chats` unless the record is gone, broadcaster
// or not, because title, updated_at and sort order moved.
func (s *Store) publishHeader(chatID marotte.ChatID) {
	ctx := context.Background()
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	c, err := s.load(ctx, chatID)
	if errors.Is(err, os.ErrNotExist) {
		s.published.Delete(chatID)
		return
	}
	if err != nil {
		s.published.Delete(chatID)
		s.versions.BumpCounter(subject.KindChats, "")
		slog.Warn("chat header publish: header unreadable, list version bumped without a frame",
			"chat_id", logsafe.Field(string(chatID)), "error", err)
		return
	}
	h := s.wireHeader(chatID, c)
	if !s.notePublished(chatID, &h) {
		return
	}
	chatsVersion := s.versions.BumpCounter(subject.KindChats, "")
	b := s.broadcaster()
	if b == nil {
		return
	}
	frame := marotte.NewEvent(marotte.EventChatUpdated, chatID, h)
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindChats), "", chatsVersion)
	b.Broadcast(ctx, frame)
}

// notePublished records h as the chat's published header and reports whether it differs from the
// one recorded before. A header that does not encode is reported changed and leaves no record.
// Caller holds the chat's lock.
func (s *Store) notePublished(chatID marotte.ChatID, h *marotte.ChatHeader) bool {
	enc, err := json.Marshal(h)
	if err != nil {
		s.published.Delete(chatID)
		return true
	}
	if prev, ok := s.published.Swap(chatID, enc); ok {
		if b, isBytes := prev.([]byte); isBytes && bytes.Equal(b, enc) {
			return false
		}
	}
	return true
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
		c.Draft, c.DraftSource = text, ""
		return true
	})
}

// SuggestDraft sets the draft to an MCP App's suggested text, labelled with its source, only while the stored draft
// is empty; placed reports whether it did. SetDraft's rules otherwise.
func (s *Store) SuggestDraft(ctx context.Context, chatID marotte.ChatID, text, source string) (state *marotte.ComposerState, placed bool, err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, false, ctxErr
	}
	if len(text) > marotte.MaxDraftBytes {
		return nil, false, errDraftTooLarge
	}
	if !utf8.ValidString(text) || !utf8.ValidString(source) {
		return nil, false, errInvalidUTF8
	}
	state, err = s.setComposer(ctx, chatID, "chat draft suggestion", func(c *marotte.Chat) bool {
		if c.Draft != "" {
			return false
		}
		c.Draft, c.DraftSource = text, source
		return true
	})
	return state, state != nil, err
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

// ErrRecordReplaced refuses a delete that names a record other than the one at the id, the empty identity included:
// what it was meant for is gone, so nothing is removed, fenced or announced.
var ErrRecordReplaced = errors.New("chat: another record holds the id")

// Delete removes record's chat directory, tombstones the id, fences it until EndTeardown and broadcasts chat_deleted.
// It answers the session chain of the record it removed, read under the same lock as the removal, so a session a
// concurrent Mutate records is either in that chain or refused. Another record at the id answers ErrRecordReplaced, no
// header os.ErrNotExist, and a header that cannot be read its error; each removes nothing.
//
//deadset:ignore DS1102 -- the chat store contract (testsupport.ChatStoreContract, RecordStore) holds every store to it; production deletes through DeleteIf and DeleteDoomed
func (s *Store) Delete(ctx context.Context, chatID marotte.ChatID, record marotte.RecordID) (sessionChain []string, err error) {
	sessionChain, _, err = s.DeleteIf(ctx, chatID, record, nil)
	return sessionChain, err
}

// DeleteIf is Delete when doomed, run on record under the chat's lock, answers true; a nil doomed always does. A
// record doomed spares is kept untouched, answering deleted false and a nil error.
func (s *Store) DeleteIf(ctx context.Context, chatID marotte.ChatID, record marotte.RecordID, doomed func(*marotte.Chat) bool) (sessionChain []string, deleted bool, err error) {
	outcome, chain, err := s.deleteIf(ctx, DoomedSample{Chat: chatID, Record: record}, doomed, false)
	switch {
	case err != nil:
		return nil, false, err
	case outcome == DoomedReplaced:
		return nil, false, ErrRecordReplaced
	}
	return chain, outcome == DoomedDeleted, nil
}

// DoomedSample is one record a close's doomed scan read: its id, its identity and its session chain, all from one
// locked Lookup.
type DoomedSample struct {
	Chat   marotte.ChatID
	Record marotte.RecordID
	Chain  []string
}

// DoomedOutcome is what DeleteDoomed did with a sample.
type DoomedOutcome int

const (
	// DoomedKept is the sampled record, still there and no longer doomed: nothing was removed.
	DoomedKept DoomedOutcome = iota
	// DoomedDeleted is the sampled record removed.
	DoomedDeleted
	// DoomedReplaced is another record at the id: nothing meant for the sample was done, and the new record is untouched.
	DoomedReplaced
	// DoomedSwept is the sampled record already gone: what its directory still held was swept.
	DoomedSwept
)

// DeleteDoomed is DeleteIf for a close's sample. A missing header means the sampled record went, so under the same lock
// that found it gone the header-less directory is swept, the id and the sample's chain fenced until EndTeardown, and
// chat_deleted announced with a `chats` stamp; the chain answered is then the sample's. A record created at the id
// afterwards is a new one, announced after the delete.
func (s *Store) DeleteDoomed(ctx context.Context, sample DoomedSample, doomed func(*marotte.Chat) bool) (DoomedOutcome, []string, error) {
	return s.deleteIf(ctx, sample, doomed, true)
}

func (s *Store) deleteIf(ctx context.Context, sample DoomedSample, doomed func(*marotte.Chat) bool, sweepMissing bool) (DoomedOutcome, []string, error) {
	if err := ctx.Err(); err != nil {
		return DoomedKept, nil, err
	}
	chatID := sample.Chat
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	chain, verdict, err := s.doomedChain(ctx, sample, doomed, sweepMissing)
	if verdict != DoomedDeleted {
		return verdict, nil, err
	}
	s.beginTeardown(chatID, chain)
	chatsVersion, rmErr := s.remove(chatID)
	missing := errors.Is(rmErr, os.ErrNotExist)
	if rmErr != nil && !missing {
		s.EndTeardown(chatID, chain)
		return DoomedKept, nil, rmErr
	}
	if chatsVersion == "" {
		// The sampled record went before this lock: its deletion still needs a subject a page can order.
		chatsVersion = s.versions.BumpCounter(subject.KindChats, "")
	}
	// Announced before the lock drops, as Mutate announces a create under it: a create waiting on the lock is announced
	// after this delete, so no client drops the record it created.
	s.broadcastDeleted(ctx, chatID, chatsVersion)
	switch {
	case errors.Is(rmErr, errSwept):
		slog.Info("chat delete: swept a header-less directory", "chat_id", chatID, "record", sample.Record)
		return DoomedSwept, chain, nil
	case missing:
		slog.Info("chat delete: the sampled record was already gone", "chat_id", chatID, "record", sample.Record)
		return DoomedSwept, chain, nil
	}
	slog.Debug("chat delete", "chat_id", chatID, "record", sample.Record)
	return DoomedDeleted, chain, nil
}

// doomedChain decides whether sample's record goes, answering DoomedDeleted and the session chain its teardown names
// when it does. Caller holds the record lock.
func (s *Store) doomedChain(ctx context.Context, sample DoomedSample, doomed func(*marotte.Chat) bool, sweepMissing bool) (chain []string, verdict DoomedOutcome, err error) {
	c, loadErr := s.load(ctx, sample.Chat)
	switch {
	case loadErr == nil && (sample.Record == "" || c.Record != sample.Record):
		return nil, DoomedReplaced, nil
	case loadErr == nil && doomed != nil && !doomed(c):
		return nil, DoomedKept, nil
	case loadErr == nil:
		return s.chainWithChildren(sample.Chat, c.SessionChain()), DoomedDeleted, nil
	case !errors.Is(loadErr, os.ErrNotExist), !sweepMissing, sample.Record == "":
		return nil, DoomedKept, loadErr
	}
	return s.chainWithChildren(sample.Chat, sample.Chain), DoomedDeleted, nil
}

// broadcastDeleted announces a removal stamped with the `chats` version remove minted. It reads the broadcaster at
// call time, so one wired after construction still reaches every delete. It runs under the record lock: a listener
// of chat_deleted must take no chat lock (the wired Runtime.Broadcast path takes none; other events may).
func (s *Store) broadcastDeleted(ctx context.Context, chatID marotte.ChatID, chatsVersion string) {
	b := s.broadcaster()
	if b == nil {
		return
	}
	frame := marotte.NewEvent(marotte.EventChatDeleted, chatID, marotte.ChatDeletedPayload{ID: string(chatID)})
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindChats), "", chatsVersion)
	b.Broadcast(ctx, frame)
}
