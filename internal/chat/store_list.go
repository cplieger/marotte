package chat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
)

// List returns every chat's header sorted by UpdatedAt desc, or errChatsUnread when one that exists could not be read:
// a list missing a chat would read as that chat's deletion. Never nil on success, so JSON encoders emit `[]` rather than
// the `null` the wire decoder rejects.
func (s *Store) List(ctx context.Context) ([]marotte.ChatHeader, error) {
	scan := s.scan(ctx)
	if err := scan.err(); err != nil {
		return nil, err
	}
	for i := range scan.headers {
		scan.headers[i].ReadPosition = s.openReadPosition(marotte.ChatID(scan.headers[i].ID))
	}
	return scan.headers, nil
}

// listStamped is List plus the `chats` stamp the REST envelope carries. The scan
// takes no lock, so the version is read FIRST: a Mutate landing during the scan
// puts its header in the list and its bump outside the stamp, and the client then
// holds a list at least as new as its version, which the next digest reads as one
// spurious changed and never as a false unchanged.
func (s *Store) listStamped(ctx context.Context) ([]marotte.ChatHeader, *marotte.SubjectStamp, error) {
	version, _ := s.versions.Current(subject.KindChats, "")
	headers, err := s.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	return headers, s.restStamp(subject.KindChats, "", version), nil
}

// ChatIDs answers every chat there is, one whose record does not decode included.
func (s *Store) ChatIDs(ctx context.Context) ([]marotte.ChatID, error) {
	heads, err := s.db.Heads(ctx)
	ids := make([]marotte.ChatID, len(heads))
	for i := range heads {
		ids[i] = marotte.ChatID(heads[i].ID)
	}
	return ids, err
}

var errChatsUnread = errors.New("chat: a chat that exists could not be read")

// HeldSessions returns every ACP session id in any kept chat's CHAIN, not just its current one, and every sub-agent
// session recorded under one, running or ended. It fails closed for the orphan session sweep: errChatsUnread when
// anything could not be read.
func (s *Store) HeldSessions(ctx context.Context) ([]string, error) {
	scan := s.scan(ctx)
	if err := scan.err(); err != nil {
		return nil, err
	}
	held, err := s.db.ChildSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errChatsUnread, err)
	}
	for i := range scan.headers {
		held = append(held, scan.headers[i].SessionChain()...)
	}
	return held, nil
}

// headerScan is one read of every chat's record at one moment, the one used last in front. fault is why there is none;
// skipped names each chat whose record does not decode.
type headerScan struct {
	fault   error
	headers []marotte.ChatHeader
	skipped []marotte.ChatID
}

func (h *headerScan) err() error {
	switch {
	case h.fault != nil:
		return fmt.Errorf("%w: %w", errChatsUnread, h.fault)
	case len(h.skipped) > 0:
		return errChatsUnread
	}
	return nil
}

func (s *Store) scan(ctx context.Context) headerScan {
	heads, err := s.db.Heads(ctx)
	if err != nil {
		slog.Error("chat list: the chats could not be read", "error", err)
		return headerScan{fault: err}
	}
	scan := headerScan{headers: make([]marotte.ChatHeader, 0, len(heads))}
	for _, h := range heads {
		c, err := decodeHead(h)
		if err != nil {
			slog.Warn("chat list: a chat's record does not decode", "chat_id", h.ID, "error", err)
			scan.skipped = append(scan.skipped, marotte.ChatID(h.ID))
			continue
		}
		scan.headers = append(scan.headers, c.Header())
	}
	return scan
}

// SessionOwners indexes, by session id, the chats whose session chain holds it. Of is the one ownership test: a run's
// keep fact goes to Of(its parent session), and the purge teardown deletes exactly the runs Of names the chat for.
type SessionOwners map[string][]marotte.ChatID

// Of answers the chats whose chain holds sessionID, sorted; nil for none.
func (o SessionOwners) Of(sessionID string) []marotte.ChatID {
	if sessionID == "" {
		return nil
	}
	return o[sessionID]
}

// OwnersOfChain is the index for one chat's chain.
func OwnersOfChain(chatID marotte.ChatID, chain []string) SessionOwners {
	o := make(SessionOwners, len(chain))
	for _, id := range chain {
		o.add(id, chatID)
	}
	return o
}

func (o SessionOwners) add(sessionID string, chatID marotte.ChatID) {
	if sessionID == "" || slices.Contains(o[sessionID], chatID) {
		return
	}
	o[sessionID] = append(o[sessionID], chatID)
	slices.Sort(o[sessionID])
}

// OwnerScan is one scan's SessionOwners with what it read. Read holds every chat id whose record was read, empty chains
// included; Skipped every id that exists and was not read; Listed is false only when nothing could be read, the one case
// where Skipped cannot name what exists. Complete is Listed with nothing skipped. Bots holds every read id whose record
// has a bot block, sorted.
type OwnerScan struct {
	Owners   SessionOwners
	Read     map[marotte.ChatID]struct{}
	Skipped  []marotte.ChatID
	Bots     []marotte.ChatID
	Listed   bool
	Complete bool
}

// BotIDs answers every chat with a bot block, sorted.
func (s *Store) BotIDs(ctx context.Context) ([]marotte.ChatID, error) {
	scan := s.SessionOwners(ctx)
	if !scan.Complete {
		return nil, errChatsUnread
	}
	return scan.Bots, nil
}

// SessionOwners scans every chat's record.
func (s *Store) SessionOwners(ctx context.Context) OwnerScan {
	scan := s.scan(ctx)
	out := OwnerScan{
		Owners:   make(SessionOwners),
		Read:     make(map[marotte.ChatID]struct{}, len(scan.headers)),
		Skipped:  scan.skipped,
		Listed:   scan.fault == nil,
		Complete: scan.err() == nil,
	}
	for i := range scan.headers {
		h := &scan.headers[i]
		id := marotte.ChatID(h.ID)
		out.Read[id] = struct{}{}
		if h.Bot != nil {
			out.Bots = append(out.Bots, id)
		}
		for _, sess := range h.SessionChain() {
			out.Owners.add(sess, id)
		}
	}
	slices.Sort(out.Bots)
	return out
}
