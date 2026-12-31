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

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/marotte"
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
	made, err := settings.New("marotte", nil, defs...)
	if err != nil {
		panic(err)
	}
	return made
}()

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
	// shortened is when Days kept was last made fewer.
	shortened time.Time
	revision  uint64
}

func newState() *state {
	to := &state{remembered: map[string]json.RawMessage{}, invalid: map[string][]string{}, waits: map[settingsapi.Effect]bool{}}
	for _, s := range sections {
		s.reset(to)
	}
	return to
}

// Store is the settings.
type Store struct {
	file file
	// why the settings could not be read, nil when they were.
	why     error
	publish func(context.Context, marotte.ServerEvent)
	now     atomic.Pointer[state]
	// set is what settingsapi serves of the settings, nil for InMemory.
	set *settingsapi.Set
	// losses counts what fewer days delete, nil while nobody can.
	losses func(ctx context.Context, days int) (settingsapi.Loss, error)
	// saved are the keys that the calls of Handler have changed, for TakeLanded, and anySaved whether one has landed.
	saved    []string
	anySaved bool
	// started is closed under mu once the agent and the Bots may start.
	started chan struct{}
	dirs    AgentDirs
	epoch   uint64
	// mu is held over a save, the swap after it and its event, so versions leave in their order.
	mu sync.Mutex
}

// Open reads the settings in f, which has Parts. When it cannot, they are the defaults, Known is false and nothing can
// be saved until a restart. dirs is what a new additional directory is held against.
func Open(ctx context.Context, f file, dirs AgentDirs, past Past) *Store {
	s := &Store{file: f, dirs: dirs, epoch: uint64(max(time.Now().UnixMilli(), 0)), started: make(chan struct{})}
	s.set = s.newSet()
	begun := f.Save(ctx, s.begin(past))
	next := newState()
	s.why = f.Read(ctx, next.load)
	if s.why == nil && past.Unasked {
		s.why = begun // else an old confirmation would count for the new chats
	}
	if s.why != nil {
		slog.Error("the settings could not be read: marotte runs on the defaults, the agent engine waits and nothing is deleted by age", "error", s.why)
		next = newState()
	} else if len(next.waits) > 0 {
		slog.Warn("nobody has confirmed the settings yet: until somebody does on marotte's page, nothing is deleted by age or number, no content is shared and no agent starts")
		if begun != nil {
			slog.Warn("settings: what was here before this start could not be saved", "error", begun)
		}
	}
	if s.why == nil && next.startable() {
		close(s.started)
	}
	if bad := next.rejected(); len(bad) > 0 {
		slog.Warn("settings: stored values that are no longer accepted, so their defaults apply; choose them again", "keys", bad)
	}
	s.now.Store(next)
	return s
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

// Now is the settings at this moment.
func (s *Store) Now() *Values { return &s.now.Load().Values }

// Known is false when the settings could not be read, so that Now says nothing of what a person chose.
func (s *Store) Known() bool { return s.why == nil }

// Invalid reports whether the stored value of key no longer passes its rule.
func (s *Store) Invalid(key string) bool { return slices.Contains(s.now.Load().rejected(), key) }

func (st *state) rejected() []string {
	return slices.Sorted(slices.Values(slices.Concat(slices.Collect(maps.Values(st.invalid))...)))
}

// DaysKept is Days kept for a deletion. ok is false, and nothing may be deleted, while nobody knows what the person chose:
// marotte.db is not open, the settings are not confirmed, the stored value does not pass, or it was shortened a moment ago.
func (s *Store) DaysKept() (days int, ok bool) {
	st := s.now.Load()
	return st.ChatRetentionDays, !st.spares() && s.mayDelete(st, KeyChatRetentionDays)
}

// PrunesStepLogs reports whether the step logs may be pruned.
func (s *Store) PrunesStepLogs() bool {
	st := s.now.Load()
	return st.PruneStepLogs && s.mayDelete(st, KeyPruneStepLogs)
}

func (s *Store) mayDelete(st *state, key string) bool {
	return s.Known() && !st.waits[settingsapi.Deletes] && (s.file == nil || s.file.Err() == nil) && !slices.Contains(st.rejected(), key)
}

// KeepsClosed reports whether a closed chat stays; in doubt it does. A day to think again is not for a person's close,
// whose button says that it deletes.
func (s *Store) KeepsClosed() bool {
	st := s.now.Load()
	return st.ChatRetentionDays != 0 || !s.mayDelete(st, KeyChatRetentionDays)
}

// RefusedError is a patch that cannot be saved, in the words the page shows.
type RefusedError struct{ error }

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
		if err = s.dirs.checkChange(s.Now().AdditionalDirectories, raw); err != nil {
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

// save makes one save out of do, which also changes next, and then lets next take the place of what was. do can run twice.
// It runs under mu.
func (s *Store) save(ctx context.Context, do func(ctx context.Context, tx *sqlitestore.Tx, next *state) error) error {
	if s.why != nil {
		return s.why
	}
	var next state
	one := func(ctx context.Context, tx *sqlitestore.Tx) error {
		next = *s.now.Load()
		next.remembered, next.invalid = maps.Clone(next.remembered), maps.Clone(next.invalid)
		next.revision++
		return do(ctx, tx, &next)
	}
	var err error
	if s.file == nil {
		err = one(ctx, nil)
	} else {
		err = s.file.Save(ctx, one)
	}
	if err != nil {
		return err
	}
	s.take(ctx, &next)
	return nil
}

// take goes by next from now on. It runs under mu.
func (s *Store) take(ctx context.Context, next *state) {
	s.now.Store(next)
	if next.startable() {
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
		Confirmed:                    s.Known() && len(st.waits) == 0,
		SettingsReadable:             s.Known(),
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
