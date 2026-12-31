package settings

import (
	"context"
	"slices"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
)

// The settings of the section backups, by their names there.
const (
	backupsNightly = "nightly"
	backupsByHand  = "by_hand"
)

// AllBackups is a number of backups of which none may go.
const AllBackups = -1

// backupGroup is the section with the hour of the nightly backup and with how many stay. Marotte asks Backups, so nothing
// in it is held for a person.
type backupGroup struct{ group[backupapi.Settings] }

func newBackupGroup() section {
	def := backupapi.Section()
	// The chats have gigabytes. Nobody asks for a backup with a key yet.
	def.Default = func() backupapi.Settings { return backupapi.Settings{Hour: 2, Nightly: 2, ByHand: 2} }
	return backupGroup{group[backupapi.Settings]{
		Section: def, apart: true, in: func(v *Values) *backupapi.Settings { return &v.Backups },
		calls: settingsapi.Section[backupapi.Settings, settingsapi.NoSecrets]{
			Section: def, Title: "Backups", SaveRight: rightPerson, RemoveRight: rightPerson,
			Effects: []settingsapi.SectionEffect{{Effect: settingsapi.Deletes, Fields: []string{backupsNightly, backupsByHand}}},
			Removes: func(was, now backupapi.Settings) (fields []string) {
				if fewer(was.Nightly, now.Nightly) {
					fields = append(fields, backupsNightly)
				}
				if fewer(was.ByHand, now.ByHand) {
					fields = append(fields, backupsByHand)
				}
				return fields
			},
		},
	}}
}

// fewer says that the next backup removes old ones after this change. With 0 none is made, and so none goes.
func fewer(was, now backupapi.Kept) bool { return now > 0 && (now < was || was == 0) }

func (g backupGroup) hold(*Values) {}

func (g backupGroup) row(st *Store) settingsapi.Row {
	calls := g.calls
	calls.Losses = st.lostBackups
	return &calls
}

// CountsBackups names who counts the backups of a kind that are too many when keep stay.
func (s *Store) CountsBackups(count func(ctx context.Context, kind string, keep int) (settingsapi.Loss, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tooMany = count
}

func (s *Store) lostBackups(ctx context.Context, _ sqlitestore.Queryer, now backupapi.Settings, field string) (settingsapi.Loss, error) {
	s.mu.Lock()
	count := s.tooMany
	s.mu.Unlock()
	keep := now.Nightly
	if field == backupsByHand {
		keep = now.ByHand
	}
	if count == nil || keep == 0 {
		return settingsapi.Loss{}, nil
	}
	lost, err := count(ctx, field, int(keep))
	return s.orUncounted(lost, err)
}

// Backups are the hour of the nightly backup and how many backups of a kind stay: 0 when none is made, and AllBackups
// while none may go.
func (s *Store) Backups(ctx context.Context) (hour, nightly, byHand int) {
	st := s.now.Load()
	hour, nightly, byHand = st.backups(s.mayDelete(ctx, st))
	if !s.Now().NightlyBackup {
		nightly = 0
	}
	return hour, nightly, byHand
}

func (st *state) backups(mayGo bool) (hour, nightly, byHand int) {
	kept := func(field string, n backupapi.Kept) int {
		if n != 0 && (!mayGo || slices.Contains(st.invalid[sectionBackups], field)) {
			return AllBackups
		}
		return int(n)
	}
	b := st.Values.Backups
	return int(b.Hour), kept(backupsNightly, b.Nightly), kept(backupsByHand, b.ByHand)
}

// BackupsByHand is how many backups made with the command stay, read from f of a marotte that is stopped.
func BackupsByHand(ctx context.Context, f file) (n int, err error) {
	st := newState()
	if err := f.Read(ctx, st.load); err != nil {
		return AllBackups, err
	}
	_, _, n = st.backups(!st.waits[settingsapi.Deletes] && !st.spares)
	return n, nil
}
