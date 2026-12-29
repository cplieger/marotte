package chat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/subject"
)

// ErrRecordReplaced refuses a delete that names a record other than the one at the id, the empty identity included:
// what it was meant for is gone, so nothing is removed, fenced or announced.
var ErrRecordReplaced = errors.New("chat: another record holds the id")

// ErrInUse refuses a deletion by age: since it was decided somebody used the chat, or a tab or a run keeps it.
var ErrInUse = errors.New("chat: in use again")

// Edit is what one Save does to one chat: Mutate changes its record or makes one (see Store.Mutate), Delete removes
// it, and an edit with neither only counts as a use of the chat.
type Edit struct {
	Mutate func(c *marotte.Chat, exists bool) bool
	// Check is asked of the record a Delete removes, under its lock; its error ends the whole save.
	Check func(c *marotte.Chat) error
	// UnusedSince, when set, makes the deletion one by age: it only stands while nobody used the chat since then and
	// nothing keeps it (Judge), else ErrInUse.
	UnusedSince time.Time
	Chat        marotte.ChatID
	// Record is the record a deletion is meant for; another one at the id is ErrRecordReplaced.
	Record marotte.RecordID
	Delete bool
	// quiet leaves the announcement of a changed record to the caller.
	quiet bool
}

// Edited is what became of one Edit.
type Edited struct {
	// Version is the `chat` version a changed record minted, "" when Mutate declined.
	Version string
	// Chain is the sessions of a deleted chat and of its sub-agents, for its teardown.
	Chain   []string
	Deleted bool
	// saved is the record as it was saved, nil when it was not.
	saved *marotte.Chat
}

// plan is an Edit once it was held against the record.
type plan struct {
	*Edit
	c     *marotte.Chat
	head  []byte
	chain []string
	// name is the chat's name before.
	name   string
	exists bool
	save   bool
	remove bool
}

// Save makes edits, and what also does, in one save: all of it lands or nothing. It holds the locks of all its chats, in
// the order of their ids. What the pages hear of a chat comes after the save and before its lock is given back.
//
// A deleted chat is tombstoned and its id and sessions are fenced until EndTeardown. A chat that is not there answers
// ErrChatNotFound, ErrTombstoned or ErrInTeardown, unless Mutate makes it.
func (s *Store) Save(ctx context.Context, edits []Edit, also func(ctx context.Context, c *store.Change) error) ([]Edited, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ids := make([]marotte.ChatID, len(edits))
	for i := range edits {
		ids[i] = edits[i].Chat
	}
	defer s.lockAll(ids)()
	return s.saveEdits(ctx, edits, also)
}

// lockAll takes the locks of ids in their order and answers what gives them back.
func (s *Store) lockAll(ids []marotte.ChatID) (unlock func()) {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for _, id := range ids {
		s.lock(id).Lock()
	}
	return func() {
		for _, id := range ids {
			s.lock(id).Unlock()
		}
	}
}

// saveEdits is Save for a caller that holds the locks.
func (s *Store) saveEdits(ctx context.Context, edits []Edit, also func(ctx context.Context, c *store.Change) error) ([]Edited, error) {
	plans, something, err := s.planAll(ctx, edits)
	if err != nil {
		return nil, err
	}
	if !something && also == nil {
		return make([]Edited, len(edits)), nil
	}
	s.fence(plans)
	err = s.db.Save(ctx, func(ctx context.Context, c *store.Change) error {
		for i := range plans {
			if putErr := plans[i].put(ctx, c); putErr != nil {
				return putErr
			}
		}
		if also == nil {
			return nil
		}
		return also(ctx, c)
	})
	if err != nil {
		s.unfence(plans)
		return nil, err
	}
	out := make([]Edited, len(edits))
	for i := range plans {
		switch p := &plans[i]; {
		case p.save:
			out[i] = s.saved(ctx, p)
		case p.remove:
			s.removed(ctx, p)
			out[i] = Edited{Chain: p.chain, Deleted: true}
		}
	}
	return out, nil
}

// planAll holds every edit against its record and reports whether one of them has something to save.
func (s *Store) planAll(ctx context.Context, edits []Edit) (plans []plan, something bool, err error) {
	plans = make([]plan, len(edits))
	for i := range edits {
		p := &plans[i]
		p.Edit = &edits[i]
		if err := s.plan(ctx, p); err != nil {
			return nil, false, err
		}
		something = something || p.save || p.remove || p.uses()
	}
	return plans, something, nil
}

// fence marks what plans delete as in teardown, before the save, so nobody binds a session of it meanwhile.
func (s *Store) fence(plans []plan) {
	for i := range plans {
		if plans[i].remove {
			s.beginTeardown(plans[i].Chat, plans[i].chain)
		}
	}
}

func (s *Store) unfence(plans []plan) {
	for i := range plans {
		if plans[i].remove {
			s.EndTeardown(plans[i].Chat, plans[i].chain)
		}
	}
}

func (p *plan) uses() bool { return p.Mutate == nil && !p.Delete }

// plan holds p against its chat's record. The caller holds the chat's lock.
func (s *Store) plan(ctx context.Context, p *plan) error {
	c, err := s.load(ctx, p.Chat)
	p.exists = err == nil
	switch {
	case err != nil && !errors.Is(err, ErrChatNotFound):
		return err
	case p.Mutate != nil:
		return s.planMutate(p, c)
	case err != nil:
		return s.absentErr(p.Chat)
	case p.Delete:
		return s.planDelete(ctx, p, c)
	}
	return nil
}

// planDelete holds p's deletion against its chat's record c.
func (s *Store) planDelete(ctx context.Context, p *plan, c *marotte.Chat) error {
	switch {
	case p.Record == "" || c.Record != p.Record:
		return ErrRecordReplaced
	case !p.UnusedSince.IsZero() && keptBy(c) != "":
		return ErrInUse
	}
	if p.Check != nil {
		if err := p.Check(c); err != nil {
			return err
		}
	}
	chain, err := s.chainWithChildren(ctx, p.Chat, c.SessionChain())
	p.c, p.remove, p.chain = c, true, chain
	return err
}

// planMutate runs p's Mutate on c, or on a new record when c is nil.
func (s *Store) planMutate(p *plan, c *marotte.Chat) (err error) {
	var priorChain []string
	if p.exists {
		p.name, priorChain = c.Name, c.SessionChain()
	} else if c, err = s.newRecord(p.Chat); err != nil {
		return err
	}
	createdAt, record := c.CreatedAt, c.Record
	if !p.Mutate(c, p.exists) {
		return nil
	}
	// A reassigned id would save the record under a lock that is not its own.
	if c.ID != string(p.Chat) {
		slog.Error("chat mutate: mutator reassigned chat id",
			"expected", logsafe.Field(string(p.Chat)), "got", logsafe.Field(c.ID))
		return fmt.Errorf("chat mutate: mutator reassigned id %q → %q", p.Chat, c.ID)
	}
	c.CreatedAt, c.Record, c.UpdatedAt = createdAt, record, time.Now().UnixMilli()
	if s.bindsTornDownSession(priorChain, c.SessionChain()) {
		slog.Info("chat: refused to bind a session whose chat is being torn down", "chat_id", logsafe.Field(string(p.Chat)))
		return ErrInTeardown
	}
	if fault := cmp.Or(validateChatUTF8(c), headerWriteFault(p.Chat)); fault != nil {
		return fault
	}
	if p.head, err = json.Marshal(c); err != nil {
		return fmt.Errorf("chat: encode the record of %s: %w", p.Chat, err)
	}
	p.c, p.save = c, true
	return nil
}

// put is p's part of the save.
func (p *plan) put(ctx context.Context, c *store.Change) error {
	id := string(p.Chat)
	switch {
	case p.save:
		return c.PutHead(ctx, id, p.c.UpdatedAt, p.head)
	case p.uses():
		return c.UseChat(ctx, id, time.Now().UnixMilli())
	case !p.remove:
		return nil
	}
	if !p.UnusedSince.IsZero() {
		k, _, err := c.Keeper(ctx, id)
		if err != nil {
			return err
		}
		if k.By != "" || !time.UnixMilli(k.LastUse).Before(p.UnusedSince) {
			return ErrInUse
		}
	}
	if found, err := c.DropChat(ctx, id); err != nil {
		return err
	} else if !found {
		return ErrChatNotFound
	}
	return nil
}

// saved is what follows a saved record.
func (s *Store) saved(ctx context.Context, p *plan) Edited {
	if p.c.Bot != nil {
		s.syncBotFile(ctx, p.Chat, p.c)
	}
	if p.c.Name != p.name { // the filter of the search over all chats holds the name
		s.index.drop(p.Chat)
	}
	out := Edited{Version: s.versions.BumpCounter(subject.KindChat, string(p.Chat)), saved: p.c}
	slog.Debug("chat mutate", "chat_id", logsafe.Field(string(p.Chat)), "existed", p.exists)
	switch {
	case p.quiet:
	case p.exists:
		s.headers.Mark(p.Chat)
	default:
		s.announceCreated(ctx, p.Chat, p.c)
	}
	return out
}

// removed is what follows a deletion: a turn that is still folding finds its log refused, the id is tombstoned, a Bot's
// folder goes, and the pages hear of it. A create that waits for the lock is announced after it.
func (s *Store) removed(ctx context.Context, p *plan) {
	if v, ok := s.logs.LoadAndDelete(p.Chat); ok {
		if l, isLog := v.(*EntryLog); isLog {
			l.Remove()
		}
	}
	s.removeSubagentLogs(p.Chat)
	s.index.drop(p.Chat)
	s.botFiles.forget(p.Chat)
	if dir, err := s.pathFor(p.Chat); err == nil && p.c.Bot != nil {
		if err := os.RemoveAll(dir); err != nil { //nolint:gosec,nolintlint // G703: dir is pathFor's join over a validated chat id
			slog.Warn("chat delete: the Bot is gone, and its folder could not be removed", "chat_id", p.Chat, "error", err)
		}
	}
	s.markDeleted(p.Chat, p.c.Name)
	s.broadcastDeleted(ctx, p.Chat, s.versions.BumpCounter(subject.KindChats, ""))
	slog.Debug("chat delete", "chat_id", p.Chat, "record", p.Record)
}

// UseChat notes that chatID was used now, which keeps it from being deleted by age. ErrChatNotFound, ErrTombstoned or
// ErrInTeardown when it is not there. It takes no lock of the chat, so a turn can call it under its own.
func (s *Store) UseChat(ctx context.Context, chatID marotte.ChatID) error {
	if s.inTeardown(chatID) {
		return ErrInTeardown
	}
	err := s.db.Save(ctx, func(ctx context.Context, c *store.Change) error {
		return c.UseChat(ctx, string(chatID), time.Now().UnixMilli())
	})
	if errors.Is(err, store.ErrNoChat) {
		return s.absentErr(chatID)
	}
	return err
}

// EndTurn notes the end of a turn as a use of its chat, told to the pages (announce, for AnnounceHeader after the
// caller's lifecycle lock).
func (s *Store) EndTurn(ctx context.Context, chatID marotte.ChatID) (announce bool) {
	edited, err := s.Save(ctx, []Edit{{Chat: chatID, quiet: true, Mutate: func(_ *marotte.Chat, exists bool) bool { return exists }}}, nil)
	if err != nil {
		if !isAbsence(err) {
			slog.Warn("the end of a turn was not noted on its chat", "chat_id", chatID, "error", err)
		}
		return false
	}
	return edited[0].saved != nil
}

// AnnounceHeader mints the chat's versions and broadcasts its header, for a write that was not announced.
func (s *Store) AnnounceHeader(ctx context.Context, chatID marotte.ChatID) {
	s.bumpChatWindow(ctx, chatID)
}

// Delete removes record's chat and answers the sessions its teardown has to end.
//
//deadset:ignore DS1102 -- the chat store contract (testsupport.ChatStoreContract, RecordStore) holds every store to it; production deletes through Save
func (s *Store) Delete(ctx context.Context, chatID marotte.ChatID, record marotte.RecordID) (sessionChain []string, err error) {
	edited, err := s.Save(ctx, []Edit{{Chat: chatID, Record: record, Delete: true}}, nil)
	if err != nil {
		return nil, err
	}
	return edited[0].Chain, nil
}

// teardownMarks are the chats and sessions whose deletion still has its teardown to finish, how many each.
type teardownMarks struct {
	chats    map[marotte.ChatID]int
	sessions map[string]int
	mu       sync.Mutex
}
