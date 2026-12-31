package settings

import (
	"context"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/settingsapi"
)

// Past is what was there before this start.
type Past struct {
	// HasData says that something is older than the settings, or that nobody knows.
	HasData bool
	// Unasked says that chats came which nobody saw the settings beside, as a restore brings them.
	Unasked bool
}

// begin comes before any job: while nobody has confirmed the settings beside data that is older, marotte deletes nothing
// by age or number, trusts nothing, shares nothing and starts no agent (settingsapi.Set.Begin).
func (s *Store) begin(past Past) func(context.Context, *sqlitestore.Tx) error {
	return func(ctx context.Context, tx *sqlitestore.Tx) error {
		if past.Unasked {
			if err := settingsapi.AskAgain(ctx, tx); err != nil {
				return err
			}
		}
		return s.set.Begin(ctx, tx, past.HasData)
	}
}

// May reports whether marotte may do by its settings what nobody can take back.
func (s *Store) May(effect settingsapi.Effect) bool { return s.Known() && !s.now.Load().waits[effect] }

// Confirmed reports whether the settings are known and nothing waits for a person's yes to them.
func (s *Store) Confirmed() bool { return s.Known() && len(s.now.Load().waits) == 0 }

// WhenStarted is closed once the agent and the Bots may start, so never while the settings cannot be read.
func (s *Store) WhenStarted() <-chan struct{} { return s.started }

func (st *state) startable() bool {
	return !st.waits[settingsapi.Starts] && !st.waits[settingsapi.Trusts]
}

// StartsSupervised is whether a new chat begins supervised. It keeps what it begins with, so it does before the
// confirmation.
func (s *Store) StartsSupervised() bool {
	return !s.May(settingsapi.Trusts) || s.Now().SupervisedDefault
}

// Directories are the additional directories a person trusts agents with, for AgentDirs.Assess.
func (s *Store) Directories() []string {
	if !s.May(settingsapi.Trusts) {
		return nil
	}
	return s.Now().AdditionalDirectories
}

// loadWaits reads what waits for a person, and when Days kept was last made fewer.
func (st *state) loadWaits(ctx context.Context, tx *sqlitestore.Tx) error {
	for _, name := range settingsapi.Effect("").Values() {
		effect := settingsapi.Effect(name)
		ok, err := settingsapi.Confirmed(ctx, tx, effect)
		if err != nil {
			return err
		}
		if !ok {
			st.waits[effect] = true
		}
	}
	return st.loadShortened(ctx, tx)
}

func (st *state) loadShortened(ctx context.Context, tx *sqlitestore.Tx) (err error) {
	st.shortened, err = settingsapi.SparedBefore(ctx, tx, sectionChats)
	return err
}

// spares reports whether nothing goes by Days kept for now: whoever types 3 in place of 30 has a day to set it right.
func (st *state) spares() bool { return time.Since(st.shortened) < settingsapi.SpareTime }
