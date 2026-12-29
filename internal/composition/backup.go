package composition

import (
	"context"
	"io"
	"log/slog"

	"github.com/cplieger/go/sqlitestore/storecmd"
	"github.com/cplieger/marotte/internal/bot"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/version"
)

// StoreCommand is the subcommand a person uses on the server while marotte is stopped: it checks the chats, makes a
// backup and brings one back.
const StoreCommand = "store"

// RunStore runs it and answers the exit code.
func RunStore(ctx context.Context, args []string, out, errs io.Writer) int {
	return storecmd.Run(ctx, store.BackupConfig(ConfigFromEnv().ConfigDir, version.Build), args, out, errs)
}

// keepMemories copies what each Bot remembers into the store, for the backup that follows. Of a file that cannot be
// read the copy from before stays.
func keepMemories(ctx context.Context, db *store.DB, chats *chat.Store) error {
	ids, err := chats.BotIDs(ctx)
	if err != nil {
		return err
	}
	paths := bot.Paths{ChatsDir: chats.Dir()}
	all := make([]store.Memory, 0, len(ids))
	for _, id := range ids {
		text, found, readErr := bot.WholeMemory(id, paths)
		if readErr != nil {
			slog.Warn("backup: a Bot's memory could not be read; the backup holds it as it was before", "chat_id", id, "error", readErr)
		}
		if found && readErr == nil {
			all = append(all, store.Memory{Chat: string(id), Text: text})
		}
	}
	return db.PutMemories(ctx, all)
}

// restoreMemories writes what a restore brought back into the files of the Bots. One that cannot be written is tried
// again at the next start.
func restoreMemories(ctx context.Context, db *store.DB, chatsDir string) {
	all, err := db.RestoredMemories(ctx)
	if err != nil {
		slog.Warn("bots: whether a restore brought memories back is not known", "error", err)
		return
	}
	for _, m := range all {
		if err = bot.RestoreMemory(m.Chat, m.Text, bot.Paths{ChatsDir: chatsDir}); err == nil {
			err = db.MemoryWritten(ctx, m.Chat)
		}
		if err != nil {
			slog.Error("bots: a memory from the backup could not be written", "chat_id", logsafe.Field(m.Chat), "error", err)
			continue
		}
		slog.Info("bots: a memory was brought back from the backup", "chat_id", logsafe.Field(m.Chat))
	}
}
