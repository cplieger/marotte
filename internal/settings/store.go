package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/marotte"
	botrule "github.com/cplieger/marotte/internal/rule"
)

// Parts are the tables of the settings in marotte.db. A step a released version has gone through is never edited.
var Parts = []sqlitestore.Part{all.Part(), settingsapi.Part(), {
	Name: "remembered",
	Steps: []sqlitestore.Step{{SQL: `
create table remembered (
  name  text primary key,
  value text not null
) strict, without rowid;
`}},
}}

// all are the sections as the library has them.
var all = func() *settings.Settings {
	defs := make([]settings.Definition, len(sections))
	for i, s := range sections {
		defs[i] = s
	}
	made, err := settings.New("marotte", nil, httpwire.FieldsRefused, defs...)
	if err != nil {
		panic(err)
	}
	return made
}()

// ByFile are the sections by the name of their file, for the command that ends a restore with what they say.
func ByFile() map[string]*settings.Settings { return map[string]*settings.Settings{"marotte": all} }

// file is marotte.db as the store has it.
type file interface {
	Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Err() error
	// DB is the open file itself, for a library that saves in it.
	DB() (*sqlitestore.DB, error)
}

// state is everything the store holds at one moment.
type state struct {
	remembered map[string]json.RawMessage
	// invalid are the settings whose stored value no longer passes, sorted, by section.
	invalid map[string][]string
	Values
	// waits are what marotte leaves alone until a person has confirmed the settings.
	waits map[settingsapi.Effect]bool
	// spares says that Days kept or a number of backups was made fewer, or confirmed, not long ago when this was read.
	spares   bool
	revision uint64
	// inForce are the settings that marotte goes by: Values, with what waits for a person held.
	inForce *Values
	// fault says why nobody knows what a person chose, "" while they can be read. The rest is then from before.
	fault marotte.SettingsFault
}

func newState() *state {
	to := &state{remembered: map[string]json.RawMessage{}, invalid: map[string][]string{}, waits: map[settingsapi.Effect]bool{}}
	for _, s := range sections {
		s.reset(to)
	}
	to.enforce()
	return to
}

// Store is the settings.
type Store struct {
	file file
	// rootOpens is CheckRootsWith's, nil without a file browser.
	rootOpens func(label, dir string) error
	// why the settings cannot be read or saved, nil when they can. begun says that begin is saved. Both are under mu.
	why     error
	publish func(context.Context, marotte.ServerEvent)
	// told is called when marotte could read the settings again by itself.
	told func(ctx context.Context, changed []string)
	now  atomic.Pointer[state]
	// set is what settingsapi serves of the settings, nil for InMemory.
	set *settingsapi.Set
	// losses counts what fewer days delete, nil while nobody can.
	losses func(ctx context.Context, days int) (settingsapi.Loss, error)
	// tooMany counts the backups that fewer of a kind delete, nil while nobody can.
	tooMany func(ctx context.Context, kind string, keep int) (settingsapi.Loss, error)
	// saved are the keys that the calls of Handler have changed, for TakeLanded, and anySaved whether one has landed.
	saved    []string
	anySaved bool
	begun    bool
	// readAgain says that a fault is over, and was the state before it ended, for keepReading to tell.
	readAgain bool
	was       *state
	// started is closed under mu once the agent and the Bots may start.
	started chan struct{}
	dirs    AgentDirs
	past    Past
	epoch   uint64
	// mu is held over a save, the swap after it and its event, so versions leave in their order.
	mu sync.Mutex
}

// readAgain is how often marotte tries to read settings that it could not read.
const readAgain = 10 * time.Second

// Open reads the settings in f, which has Parts. While it cannot, or cannot save that a person has to confirm them,
// everything that waits for a person is held, Known is false and nothing can be saved; it tries again until ctx ends.
// dirs is what a new additional directory is held against.
func Open(ctx context.Context, f file, dirs AgentDirs, past Past) *Store {
	return open(ctx, f, dirs, past, readAgain)
}

func open(ctx context.Context, f file, dirs AgentDirs, past Past, again time.Duration) *Store {
	s := &Store{file: f, dirs: dirs, past: past, epoch: uint64(max(time.Now().UnixMilli(), 0)), started: make(chan struct{})}
	s.set = s.newSet()
	s.now.Store(newState())
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settle(ctx) == nil {
		st := s.now.Load()
		if len(st.waits) > 0 {
			slog.Warn("nobody has confirmed the settings yet: until somebody does on marotte's page, nothing is deleted by age or number, no content is shared and no agent starts")
		}
		if bad := st.rejected(); len(bad) > 0 {
			slog.Warn("settings: stored values that are no longer accepted, so their defaults apply; choose them again", "keys", bad)
		}
	}
	s.now.Load().revision = 0 // nobody has it yet
	go s.keepReading(ctx, again)
	return s
}

// settle goes by what is stored, after begin. When it cannot, it holds everything until it can. It runs under mu.
func (s *Store) settle(ctx context.Context) error {
	next, was := newState(), s.now.Load()
	var err error
	fault := marotte.SettingsUnread
	if !s.begun {
		if err = s.file.Save(ctx, s.begin); err != nil {
			fault = marotte.SettingsUnsaved
		}
		s.begun = err == nil
	}
	if err == nil {
		err = s.file.Read(ctx, next.load)
	}
	s.why = err
	switch {
	case err == nil && was.fault != marotte.SettingsFine:
		slog.Info("the settings can be read and saved again")
		if !s.readAgain {
			s.readAgain, s.was = true, was
		}
	case err != nil:
		if s.file.Err() != nil {
			fault = marotte.SettingsShut
		}
		if fault == was.fault {
			return err // everybody knows
		}
		slog.Error("the settings cannot be read or saved: until they can, no agent starts, nothing is deleted by age, trusted or shared by them, and no setting is saved", "fault", fault, "error", err)
		held := *was
		next, held.fault = &held, fault
	}
	next.revision = was.revision + 1
	s.take(ctx, next)
	return err
}

// keepReading reads the settings again while they cannot be read, until ctx ends or their file is shut, which stays so
// until a restart. It tells how each fault ended.
func (s *Store) keepReading(ctx context.Context, again time.Duration) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(again):
		}
		s.mu.Lock()
		if s.why != nil {
			_ = s.settle(ctx)
		}
		var changed []string
		told, tell := s.told, s.readAgain && s.why == nil
		if tell {
			changed = differ(s.was, s.now.Load())
			s.readAgain, s.was = false, nil
		}
		shut := s.now.Load().fault == marotte.SettingsShut
		s.mu.Unlock()
		if tell && told != nil {
			told(ctx, changed)
		}
		if shut {
			return
		}
	}
}

// OnReadAgain names who hears which settings changed when marotte could read them again by itself.
func (s *Store) OnReadAgain(told func(ctx context.Context, changed []string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.told = told
}

func (st *state) load(ctx context.Context, tx *sqlitestore.Tx) error {
	if err := st.loadWaits(ctx, tx); err != nil {
		return err
	}
	for _, sec := range sections {
		if failed := sec.load(ctx, tx, st); failed != nil {
			return failed
		}
	}
	return st.loadRemembered(ctx, tx)
}

func (st *state) loadRemembered(ctx context.Context, tx *sqlitestore.Tx) error {
	type row struct{ name, value string }
	rows, err := sqlitestore.All(ctx, tx, func(rs *sql.Rows) (r row, err error) {
		err = rs.Scan(&r.name, &r.value)
		return r, err
	}, `select name, value from remembered`)
	for _, r := range rows {
		st.remembered[r.name] = json.RawMessage(r.value)
	}
	return err
}

// InMemory begins with the defaults and keeps a change until the process ends: what a test runs on, and what the agent and
// the server hold until they are given the settings.
func InMemory(dirs AgentDirs) *Store {
	s := &Store{dirs: dirs, started: make(chan struct{})}
	close(s.started)
	s.now.Store(newState())
	return s
}

// OnSave names who is told of each save and each Announce.
func (s *Store) OnSave(publish func(context.Context, marotte.ServerEvent)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publish = publish
}

// Now is the settings in force at this moment. What waits for a person has its value of held, so whoever goes by one
// answer never does what nobody has confirmed. Ask once for each piece of work.
func (s *Store) Now() *Values { return s.now.Load().inForce }

// Chosen is the settings as a person chose them, also what waits for the confirmation: for showing them alone.
func (s *Store) Chosen() *Values { return &s.now.Load().Values }

// Known is Values.Known of Now.
func (s *Store) Known() bool { return s.Now().Known() }

func (st *state) rejected() []string {
	return slices.Sorted(slices.Values(slices.Concat(slices.Collect(maps.Values(st.invalid))...)))
}

// DaysKept is Days kept for a deletion. ok is false, and nothing may be deleted, while nobody knows what the person chose:
// marotte.db is not open, the settings are not confirmed, the stored value does not pass, or it was made fewer, or
// confirmed, less than a day ago.
func (s *Store) DaysKept(ctx context.Context) (days int, ok bool) {
	st := s.now.Load()
	v := st.inForce
	return v.ChatRetentionDays, !v.Invalid(KeyChatRetentionDays) && s.mayDelete(ctx, st)
}

// MayDelete reports whether marotte may delete by its settings now: a person has confirmed them, and more than a day
// passed since that and since they last made it delete more. While it may not, everything stays.
func (s *Store) MayDelete(ctx context.Context) bool { return s.mayDelete(ctx, s.now.Load()) }

func (s *Store) mayDelete(ctx context.Context, st *state) bool {
	return st.inForce.May(settingsapi.Deletes) && s.isOpen() && (!st.spares || !s.sparesNow(ctx))
}

// sparesNow reports whether the day to think again is not over; in doubt it is not.
func (s *Store) sparesNow(ctx context.Context) bool {
	st := newState()
	err := s.file.Read(ctx, st.loadShortened)
	return err != nil || st.spares
}

// PrunesStepLogs reports whether the step logs may be pruned.
func (s *Store) PrunesStepLogs(ctx context.Context) bool {
	return s.Now().PruneStepLogs && s.MayDelete(ctx)
}

func (s *Store) isOpen() bool { return s.file == nil || s.file.Err() == nil }

// KeepsClosed reports whether a closed chat stays; in doubt it does. A day to think again is not for a person's close,
// whose button says that it deletes.
func (s *Store) KeepsClosed() bool { return s.Now().ChatRetentionDays != 0 || !s.isOpen() }

// RefusedError is a patch that cannot be saved, in the words the page shows.
type RefusedError struct{ error }

// CheckRootsWith has the file browser judge each new folder of KeyBrowseRoots, whose place in the list is label. It is
// called once, before the first Patch.
func (s *Store) CheckRootsWith(opens func(label, dir string) error) { s.rootOpens = opens }

// Patch saves the keys of patch, all of them or none, for who, and answers those whose value changed. A RefusedError says
// what is wrong with the patch, any other error that it could not be saved.
func (s *Store) Patch(ctx context.Context, who string, patch map[string]json.RawMessage) (changed []string, err error) {
	bySection, remember, err := sorted(patch)
	if err != nil {
		return nil, RefusedError{err}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Ahead of the save: a network folder that does not answer must not hold every other save to marotte.db.
	if raw, ok := patch[KeyAdditionalDirectories]; ok {
		if err = s.dirs.checkChange(s.Chosen().AdditionalDirectories, raw); err != nil {
			return nil, RefusedError{err}
		}
	}
	if raw, ok := patch[KeyBrowseRoots]; ok {
		if err = checkNewRoots(s.Chosen().BrowseRoots, raw, s.rootOpens); err != nil {
			return nil, RefusedError{err}
		}
	}
	err = s.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx, next *state) error {
		changed = nil
		for i, sec := range sections {
			if len(bySection[i]) == 0 {
				continue
			}
			c, failed := sec.change(ctx, tx, who, bySection[i], next)
			if failed != nil {
				return failed
			}
			changed = append(changed, c...)
		}
		return next.remember(ctx, tx, remember)
	})
	return changed, err
}

// sorted splits patch into what each section takes, by its place in sections, and what is no setting.
func sorted(patch map[string]json.RawMessage) (bySection []map[string]json.RawMessage, remember map[string]json.RawMessage, err error) {
	bySection, remember = make([]map[string]json.RawMessage, len(sections)), map[string]json.RawMessage{}
	for i := range bySection {
		bySection[i] = map[string]json.RawMessage{}
	}
	for _, key := range slices.Sorted(maps.Keys(patch)) {
		if refused := refuse(key, patch[key]); refused != nil {
			return nil, nil, refused
		}
		to := remember
		if i, isSetting := home[key]; isSetting {
			to = bySection[i]
		}
		to[key] = patch[key]
	}
	return bySection, remember, nil
}

// Recall reads what was remembered as name into v, and reports whether there is something that fits.
func (s *Store) Recall(name string, v any) bool { return s.now.Load().recall(name, v) }

func (st *state) recall(name string, v any) bool {
	raw, ok := st.remembered[name]
	return ok && json.Unmarshal(raw, v) == nil
}

// Remember saves v as name, one of the keys that are no setting.
func (s *Store) Remember(ctx context.Context, name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx, next *state) error {
		return next.remember(ctx, tx, map[string]json.RawMessage{name: raw})
	})
}

func (st *state) remember(ctx context.Context, tx *sqlitestore.Tx, all map[string]json.RawMessage) error {
	for name, raw := range all {
		st.remembered[name] = raw
		if tx == nil { // InMemory
			continue
		}
		if _, err := tx.ExecContext(ctx, `
insert into remembered(name, value) values(?, ?) on conflict(name) do update set value = excluded.value`, name, string(raw)); err != nil {
			return err
		}
	}
	return nil
}

// save makes one save out of do, which also changes next, what is stored now, and then lets next take the place of what
// was. do can run twice. It runs under mu.
func (s *Store) save(ctx context.Context, do func(ctx context.Context, tx *sqlitestore.Tx, next *state) error) error {
	if s.why != nil {
		if err := s.settle(ctx); err != nil {
			return err
		}
	}
	was := s.now.Load()
	var next *state
	var err error
	if s.file == nil {
		copied := *was
		copied.remembered, copied.invalid = maps.Clone(was.remembered), maps.Clone(was.invalid)
		next = &copied
		err = do(ctx, nil, next)
	} else {
		var unread error
		err = s.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
			next = newState()
			unread = next.load(ctx, tx)
			if unread != nil {
				return unread
			}
			return do(ctx, tx, next)
		})
		if unread != nil {
			_ = s.settle(context.WithoutCancel(ctx)) // what counts now may not be what is stored
		}
	}
	if err != nil {
		return err
	}
	next.revision = was.revision + 1
	s.take(ctx, next)
	return nil
}

// take goes by next from now on. It runs under mu.
func (s *Store) take(ctx context.Context, next *state) {
	next.enforce()
	s.now.Store(next)
	if v := next.inForce; v.May(settingsapi.Starts) && v.May(settingsapi.Trusts) {
		select {
		case <-s.started:
		default:
			close(s.started)
		}
	}
	s.announce(ctx)
}

// Announce tells every page to read the settings again after a change of what GET /api/settings answers beside them, such
// as a default of kiro-cli.
func (s *Store) Announce(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.announce(ctx)
}

// announce runs under mu.
func (s *Store) announce(ctx context.Context) {
	if s.publish != nil {
		s.publish(ctx, marotte.NewEvent(marotte.EventSettingsUpdated, "",
			marotte.SettingsUpdatedPayload{SettingsEpoch: s.epoch, SettingsRevision: s.now.Load().revision}))
	}
}

// Effective is what GET /api/settings answers of the settings; what comes from kiro-cli and from the disk is empty.
func (s *Store) Effective() marotte.EffectiveSettings {
	st := s.now.Load()
	e := marotte.EffectiveSettings{
		AgentSettings:                st.AgentSettings,
		KnowledgeSettings:            st.KnowledgeSettings,
		SecuritySettings:             st.SecuritySettings,
		ChatSettings:                 st.ChatSettings,
		GeneralSettings:              st.GeneralSettings,
		EngineSettings:               st.EngineSettings,
		NotificationSettings:         st.NotificationSettings,
		AgentCommandMemoryMiB:        st.CommandMemoryMiB(),
		AgentCommandMemoryDefaultMiB: defaultCommandMemoryMiB(),
		AutoCompactPctRange:          marotte.PctRange{Min: autoCompactPctMin, Max: autoCompactPctMax, Step: autoCompactPctStep},
		CompactionInstructionsMax:    marotte.MaxCompactInstructionUnits,
		HistoryWindowChoices:         slices.Clone(historyWindowChoices),
		SettingsEpoch:                s.epoch,
		SettingsRevision:             st.revision,
		RejectedKeys:                 append([]string{}, st.rejected()...),
		RejectedValues:               map[string]string{},
		Confirmed:                    st.fault == marotte.SettingsFine && len(st.waits) == 0,
		TimeZone:                     string(st.General.TimeZone),
		BackupHour:                   int(st.Backups.Hour),
		BackupsNightly:               int(st.Backups.Nightly),
		BackupsByHand:                int(st.Backups.ByHand),
		ServerTimeZone:               botrule.ZoneName(time.Now()),
		SettingsFault:                st.fault,
		// Never nil, which would be null on the wire.
		AdditionalDirectoriesRefused: map[string]string{},
		EffortDefaults:               map[string]string{},
		KiroDefaults:                 map[string]marotte.KiroDefault{},
		ModelFallbacks:               []marotte.ModelFallback{},
		HookStatusShown:              true,
	}
	st.recall(KeyTheme, &e.Theme)
	st.recall(KeyLastMergeMethod, &e.LastMergeMethod)
	for _, key := range e.RejectedKeys {
		e.RejectedValues[key] = rejectedReason(key)
	}
	return e
}

// UnknownKeys are those of keys that a PATCH does not take.
func UnknownKeys(keys []string) []string {
	return slices.DeleteFunc(slices.Clone(keys), func(key string) bool {
		_, isSetting := home[key]
		return isSetting || key == KeyTheme || key == KeyLastMergeMethod
	})
}

var ownerKeys = fieldsOf(Security{})

// OwnerKeys are those of keys that only marotte's page may write (Security).
func OwnerKeys(keys []string) []string {
	return slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return ownerKeys[key] == nil })
}
