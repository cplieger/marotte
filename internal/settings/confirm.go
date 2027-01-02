package settings

import (
	"context"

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
func (s *Store) begin(ctx context.Context, tx *sqlitestore.Tx) error {
	if s.past.Unasked {
		if err := settingsapi.AskAgain(ctx, tx); err != nil {
			return err
		}
	}
	return s.set.Begin(ctx, tx, s.past.HasData)
}

// WhenStarted is closed once the agent and the Bots may start, so never while the settings cannot be read.
func (s *Store) WhenStarted() <-chan struct{} { return s.started }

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

// loadShortened reads whether nothing goes for now: whoever types 3 in place of 30, or says yes to a number, has a day to
// set it right.
func (st *state) loadShortened(ctx context.Context, tx *sqlitestore.Tx) error {
	st.spares = false
	for _, name := range []string{sectionChats, sectionBackups} {
		since, err := settingsapi.SparedBefore(ctx, tx, name)
		if err != nil {
			return err
		}
		st.spares = st.spares || !since.IsZero()
	}
	return nil
}
