package chat

// A sub-agent kiro-cli runs as its own session keeps its transcript in a log of its own inside the parent chat's
// directory, so deleting or reaping the chat removes it in the same operation (Store.remove).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
)

const subagentLogDir = "subagents"

// errInvalidSubagentID refuses a child session id that is not a bare directory name.
var errInvalidSubagentID = errors.New("chat: invalid sub-agent session id")

func subagentLogKey(chatID marotte.ChatID, session string) string {
	return string(chatID) + "/" + session
}

func (s *Store) subagentDir(chatID marotte.ChatID, session string) (string, error) {
	dir, err := s.pathFor(chatID)
	if err != nil {
		return "", err
	}
	if !ids.ValidChatID(session) || strings.Contains(session, "..") {
		return "", errInvalidSubagentID
	}
	return filepath.Join(dir, subagentLogDir, session), nil
}

// SubagentLog answers the log of chatID's sub-agent session, opening it on first use; a chat with no header has none.
func (s *Store) SubagentLog(ctx context.Context, chatID marotte.ChatID, session string) (*EntryLog, error) {
	dir, err := s.subagentDir(chatID, session)
	if err != nil {
		return nil, err
	}
	key := subagentLogKey(chatID, session)
	m := s.lock(chatID)
	m.Lock()
	defer m.Unlock()
	if v, ok := s.subLogs.Load(key); ok {
		if l, isLog := v.(*EntryLog); isLog {
			return l, nil
		}
	}
	if _, openErr := s.openedLog(ctx, chatID); openErr != nil {
		return nil, openErr
	}
	l, err := OpenEntryLog(ctx, dir, NoHeader(), withEntryFileCap(int64(s.fileCap)))
	if err != nil {
		return nil, err
	}
	s.subLogs.Store(key, l)
	return l, nil
}

// SubagentEntries answers every entry of chatID's sub-agent log; found is false when the log was never written.
func (s *Store) SubagentEntries(ctx context.Context, chatID marotte.ChatID, session string) (entries []marotte.Entry, found bool, err error) {
	dir, err := s.subagentDir(chatID, session)
	if err != nil {
		return nil, false, err
	}
	if _, statErr := os.Stat(filepath.Join(dir, EntriesFileName)); errors.Is(statErr, os.ErrNotExist) {
		return nil, false, nil
	}
	l, err := s.SubagentLog(ctx, chatID, session)
	if err != nil {
		return nil, false, err
	}
	entries, err = l.All()
	return entries, err == nil, err
}

// removeSubagentLogs tombstones chatID's open sub-agent logs, so a child still folding cannot recreate the directory
// remove unlinks. The caller holds the chat's lock.
func (s *Store) removeSubagentLogs(chatID marotte.ChatID) {
	prefix := string(chatID) + "/"
	s.subLogs.Range(func(k, v any) bool {
		if key, _ := k.(string); strings.HasPrefix(key, prefix) {
			if l, isLog := v.(*EntryLog); isLog {
				_ = l.Remove()
			}
			s.subLogs.Delete(k)
		}
		return true
	})
}
