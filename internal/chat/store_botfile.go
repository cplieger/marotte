package chat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/marotte/internal/botfile"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

// botFileName is a Bot's copy of its setup beside its header, in the Bot file format; nothing reads it as state.
const botFileName = "bot.json"

// botFileWriteFault is a test seam: a root-run test cannot make bot.json unwritable with file modes.
var botFileWriteFault = func(marotte.ChatID) error { return nil }

// botFilePassLoaded is a test seam between the boot pass's load of a record and its write of the copy.
var botFilePassLoaded = func(marotte.ChatID) {}

var errBotFilesIncomplete = errors.New("chat: the Bot file pass needs a complete chat scan")

// botFileSums holds, per Bot, the digest of the bot.json last written or found equal, and whether a failed write
// was logged this process.
type botFileSums struct {
	sums   map[marotte.ChatID][sha256.Size]byte
	warned map[marotte.ChatID]bool
	mu     sync.Mutex
}

func (b *botFileSums) held(chatID marotte.ChatID, sum [sha256.Size]byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	held, ok := b.sums[chatID]
	return ok && held == sum
}

func (b *botFileSums) hold(chatID marotte.ChatID, sum [sha256.Size]byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sums == nil {
		b.sums = map[marotte.ChatID][sha256.Size]byte{}
	}
	b.sums[chatID] = sum
}

func (b *botFileSums) forget(chatID marotte.ChatID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.sums, chatID)
}

// firstFailure reports whether chatID's failed write is its first this process.
func (b *botFileSums) firstFailure(chatID marotte.ChatID) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.warned == nil {
		b.warned = map[marotte.ChatID]bool{}
	}
	first := !b.warned[chatID]
	b.warned[chatID] = true
	return first
}

// syncBotFile writes c's Bot file as chats/<id>/bot.json unless the held digest says the file holds it already. A
// failed write leaves the record as written and the digest unchanged, so the next write tries again. The caller
// holds the chat's lock and passes its record as c.
func (s *Store) syncBotFile(ctx context.Context, chatID marotte.ChatID, c *marotte.Chat) {
	f := botfile.FromRecord(c)
	data := botfile.Encode(&f)
	sum := sha256.Sum256(data)
	if s.botFiles.held(chatID, sum) {
		return
	}
	path, err := s.botFilePath(chatID)
	if err == nil {
		err = botFileWriteFault(chatID)
	}
	if err == nil {
		err = writeBotFile(ctx, path, data)
	}
	if err != nil {
		if s.botFiles.firstFailure(chatID) {
			slog.Warn("bots: the Bot file copy could not be written",
				"chat_id", logsafe.Field(string(chatID)), "error", logsafe.Field(err.Error()))
		}
		return
	}
	s.botFiles.hold(chatID, sum)
}

func (s *Store) botFilePath(chatID marotte.ChatID) (string, error) {
	dir, err := s.pathFor(chatID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, botFileName), nil
}

// writeBotFile replaces the file at path with data. filesafe refuses to write through a link, and the name is the
// store's own copy, so a link there is removed, never followed.
func writeBotFile(ctx context.Context, path string, data []byte) error {
	write := func() error {
		_, err := filesafe.WriteFile(ctx, path, data, filesafe.WithMode(fileMode), filesafe.WithMaxBytes(botfile.MaxFileBytes))
		return err
	}
	err := write()
	if errors.Is(err, filesafe.ErrSymlinkTarget) {
		if err = os.Remove(path); err == nil { //nolint:gosec // G703: path is the store's join over a validated chat id
			err = write()
		}
	}
	return err
}

// SyncBotFiles is the boot pass: it writes every Bot's bot.json that is not its record's Bot file, and holds the
// digest of each that is. It refuses before a complete scan, which is what makes BotIDs every Bot.
func (s *Store) SyncBotFiles(ctx context.Context) error {
	ids, complete := s.BotIDs()
	if !complete {
		return errBotFilesIncomplete
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.syncBootBotFile(ctx, id)
	}
	return nil
}

// syncBootBotFile holds the chat's lock across the load and the write, so a save that lands meanwhile is either
// loaded here or writes its own copy after this one.
func (s *Store) syncBootBotFile(ctx context.Context, chatID marotte.ChatID) {
	mu := s.lock(chatID)
	mu.Lock()
	defer mu.Unlock()
	c, err := s.load(ctx, chatID)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return
	case err != nil:
		slog.Warn("bots: the boot pass could not read a Bot's record",
			"chat_id", logsafe.Field(string(chatID)), "error", logsafe.Field(err.Error()))
		return
	case c.Bot == nil:
		return
	}
	botFilePassLoaded(chatID)
	f := botfile.FromRecord(c)
	data := botfile.Encode(&f)
	if path, err := s.botFilePath(chatID); err == nil {
		if onDisk, ok := readBotFile(path); ok && bytes.Equal(onDisk, data) {
			s.botFiles.hold(chatID, sha256.Sum256(data))
			return
		}
	}
	s.botFiles.forget(chatID)
	s.syncBotFile(ctx, chatID, c)
}

// readBotFile reads a regular bot.json at path, not following a link, up to one byte past MaxFileBytes; false when
// there is no such file to compare.
func readBotFile(path string) ([]byte, bool) {
	f, _, err := openChatFile(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, botfile.MaxFileBytes+1))
	return data, err == nil
}
