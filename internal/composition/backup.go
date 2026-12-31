package composition

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"time"
	_ "time/tzdata" // for the time zone in the settings, whatever the image has

	"github.com/cplieger/go/core/envx"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/sqlitestore/storecmd"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/bot"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/push"
	"github.com/cplieger/marotte/internal/secretstore"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/specapproval"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/version"
)

// setupParts are the tables in marotte.db.
var setupParts = slices.Concat(settings.Parts, []sqlitestore.Part{forges.Part, specapproval.Part, agePart, signin.Part, secretstore.Part, push.Part})

// StoreCommand is the subcommand a person uses on the server while marotte is stopped: it checks the chats, makes a
// backup and brings one back.
const StoreCommand = "store"

// RunStore runs it and answers the exit code.
func RunStore(ctx context.Context, args []string, out, errs io.Writer) int {
	slog.SetLogLoggerLevel(slog.LevelWarn) // a person reads this
	configDir := resolveBootPaths(envx.Source{}).configDir
	byHand := settings.AllBackups
	if len(args) > 0 && slices.Contains([]string{"backup", "restore", "back", "reset"}, args[0]) {
		byHand = beforeStoreCommand(ctx, configDir)
	}
	if len(args) > 0 && slices.Contains([]string{"restore", "back", "reset"}, args[0]) {
		if err := store.Remade(ctx, configDir); err != nil {
			fmt.Fprintf(errs, "The chats stay as they are: the time of this change could not be saved (%v).\n", err)
			return 1
		}
	}
	c := store.BackupConfig(configDir, version.Build, setupParts...)
	if byHand == 0 { // whoever types the command wants a backup, and it takes no other away
		byHand = settings.AllBackups
	}
	c.Keep = store.BackupsKept(settings.AllBackups, byHand)
	return storecmd.Run(ctx, c, args, out, errs)
}

// beforeStoreCommand puts what the Bots remember into the database before the command copies it or sets it aside, so
// the backup, or going back, brings that too, and answers how many backups made with the command stay. One this version would update first is left alone, or the version from
// before could not go back to it. One that does not open is set aside as it is: then the files alone hold the memories,
// and a restore keeps those beside its own.
func beforeStoreCommand(ctx context.Context, configDir string) (byHand int) {
	all, err := sqlitestore.Examine(ctx, store.BackupConfig(configDir, version.Build, setupParts...).Store)
	if err != nil || slices.ContainsFunc(all, func(x sqlitestore.Examined) bool { return x.Err != nil || x.Behind }) {
		return settings.AllBackups // the command says what is wrong
	}
	db, err := store.Open(ctx, configDir, version.Build, setupParts...)
	if err != nil {
		return settings.AllBackups
	}
	defer func() { _ = db.Close(ctx) }()
	if err = db.Err(); err == nil {
		var chats *chat.Store
		if chats, err = chat.NewStore(db, chatsDir(configDir)); err == nil {
			err = keepMemories(ctx, db, chats)
		}
	}
	if err != nil {
		slog.Warn("the Bots' memories of today are not in the database; their files stay", "error", err)
	}
	byHand, err = settings.BackupsByHand(ctx, db.Setup())
	if err != nil {
		slog.Warn("how many backups stay is not known, so none goes", "error", err)
	}
	return byHand
}

func chatsDir(configDir string) string { return filepath.Join(configDir, "chats") }

// keepMemories copies what each Bot remembers into the store, before the store is copied or replaced. Of a file that
// cannot be read the copy from before stays.
func keepMemories(ctx context.Context, db *store.DB, chats *chat.Store) error {
	scan := chats.SessionOwners(ctx)
	if !scan.Complete && len(scan.Skipped) == 0 {
		return errors.New("the chats could not be read")
	}
	paths := bot.Paths{ChatsDir: chats.Dir()}
	var all []store.Memory
	var unread []string
	for _, id := range slices.Concat(scan.Bots, scan.Skipped) { // a chat that could not be read can be a Bot
		text, found, readErr := bot.WholeMemory(id, paths)
		switch {
		case readErr != nil:
			slog.Warn("backup: a Bot's memory could not be read; the backup holds the copy from before, if there is one",
				"chat_id", id, "error", readErr)
			unread = append(unread, string(id))
		case found:
			all = append(all, store.Memory{Chat: string(id), Text: text})
		case slices.Contains(scan.Skipped, id):
			unread = append(unread, string(id))
		}
	}
	return db.PutMemories(ctx, all, unread)
}

// chatBackups are the backups of the chats while marotte runs.
type chatBackups struct {
	*backup.Backups
	// kept is settings.Store.Backups.
	kept func(context.Context) (hour, nightly, byHand int)
	// zone is the time zone of the hour, nil for the clock of the container.
	zone func() *time.Location
}

func newChatBackups(db *store.DB, chats *chat.Store, kept func(context.Context) (hour, nightly, byHand int), zone func() *time.Location, keyID func() string) (*chatBackups, error) {
	c := &chatBackups{kept: kept, zone: zone}
	var err error
	c.Backups, err = db.Backups(func(ctx context.Context) error { return keepMemories(ctx, db, chats) }, keyID)
	return c, err
}

// run makes the nightly ones until ctx ends.
func (c *chatBackups) run(ctx context.Context) {
	c.Nights(ctx, func() (int, *time.Location) { return c.hour(ctx), c.zone() })
}

// hour is when the nightly one is due. run asks at least once an hour, and that alone takes the settings over.
func (c *chatBackups) hour(ctx context.Context) int {
	hour, nightly, byHand := c.kept(ctx)
	if err := c.SetKeep(store.BackupsKept(nightly, byHand)); err != nil {
		slog.Error("backup: the settings were not taken over", "error", err)
	}
	return hour
}

// tooMany counts the backups of the chats of a kind that go when keep stay.
func (c *chatBackups) tooMany(ctx context.Context, kind string, keep int) (lost settingsapi.Loss, err error) {
	folder, err := c.List(ctx)
	if err != nil {
		return lost, err
	}
	of := slices.DeleteFunc(folder.Backups, func(b backup.Backup) bool { return b.File != store.ChatsFile || string(b.Why) != kind })
	slices.SortFunc(of, func(a, b backup.Backup) int { return b.Made.Compare(a.Made) })
	for _, b := range of[min(keep, len(of)):] {
		lose(&lost, b.Made)
	}
	return lost, nil
}

// failing reports that the last night has no good backup.
func (c *chatBackups) failing() bool {
	return slices.ContainsFunc(c.stands(context.Background()).Conditions, func(c health.Condition) bool { return c.Code != backup.CondOldStay })
}

// stands is how the backups stand. Nothing is wrong once the switch is off, also before run has taken it over.
func (c *chatBackups) stands(ctx context.Context) backup.State {
	s := c.State(time.Now())
	if _, nightly, _ := c.kept(ctx); nightly == 0 {
		s.Conditions = nil
	}
	return s
}

// page is what the page says about them.
func (c *chatBackups) page(ctx context.Context) marotte.ChatBackups {
	state := c.stands(ctx)
	out := marotte.ChatBackups{Running: state.Running != nil}
	if len(state.Conditions) > 0 {
		out.Problem = state.Conditions[0].Code
	}
	folder, err := c.List(ctx)
	if err != nil {
		slog.Warn("backup: the folder could not be read", "error", err)
		out.Problem = cmp.Or(out.Problem, "backup_unreadable")
		return out
	}
	out.Folder = folder.Dir
	good := func(x backup.Backup) bool { return x.File == store.ChatsFile && x.Fits != backup.StoreDamaged }
	if i := slices.IndexFunc(folder.Backups, good); i >= 0 {
		out.Last = &marotte.ChatBackup{MadeAt: folder.Backups[i].Made.UnixMilli(), Bytes: folder.Backups[i].Bytes}
	}
	return out
}

// restoreMemories writes what a restore brought back into the files of the Bots. One that cannot be written is tried
// again at the next start, which keeps what the Bot wrote until then beside it.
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
