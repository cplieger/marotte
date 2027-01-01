package composition

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/testsupport"
)

// looks asks one clock at each instant after start and answers what it said.
func looks(t *testing.T, f setupFile, start time.Time, after ...time.Duration) []bool {
	t.Helper()
	c := newAgeClock(t.Context(), f)
	out := make([]bool, len(after))
	for i, d := range after {
		out[i] = c.waits(t.Context(), start.Add(d))
	}
	return out
}

func TestAgeClock(t *testing.T) {
	const day = 24 * time.Hour
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		// boots are the instants each process looks at the clock, one slice for each start on the same folder.
		boots [][]time.Duration
		want  [][]bool
	}{
		"a first start waits a day, then goes on": {
			boots: [][]time.Duration{{0, time.Hour, day - time.Minute, day, day + time.Hour}},
			want:  [][]bool{{true, true, true, false, false}},
		},
		"a restart after a night goes on at once": {
			boots: [][]time.Duration{{0, day}, {day + 10*time.Hour}},
			want:  [][]bool{{true, false}, {false}},
		},
		"a wait goes on after a restart": {
			boots: [][]time.Duration{{0}, {time.Hour, day}},
			want:  [][]bool{{true}, {true, false}},
		},
		"a week switched off waits a day": {
			boots: [][]time.Duration{{0, day}, {8 * day, 8*day + time.Hour, 9 * day}},
			want:  [][]bool{{true, false}, {true, true, false}},
		},
		"a machine that is on for an hour every ten days deletes at every second start": {
			boots: [][]time.Duration{{0}, {10 * day}, {20 * day}, {30 * day}},
			want:  [][]bool{{true}, {false}, {true}, {false}},
		},
		"a machine that slept for 30 hours waits a day": {
			boots: [][]time.Duration{{0, day, day + 30*time.Hour, 2*day + 31*time.Hour}},
			want:  [][]bool{{true, false, true, false}},
		},
		"a clock that jumps ahead while marotte runs waits a day": {
			boots: [][]time.Duration{{0, day, 400 * day, 400*day + time.Hour}},
			want:  [][]bool{{true, false, true, true}},
		},
		"a machine that wakes every three days deletes at every second waking": {
			boots: [][]time.Duration{{0, 3 * day, 6 * day, 9 * day}},
			want:  [][]bool{{true, false, true, false}},
		},
		"a wait begun on a wrong clock ends when the clock is right again": {
			boots: [][]time.Duration{{0, day, 400 * day, day + time.Hour, day + 2*time.Hour}},
			want:  [][]bool{{true, false, true, false, false}},
		},
		"a clock set back waits for nothing": {
			boots: [][]time.Duration{{0, day, -30 * day}},
			want:  [][]bool{{true, false, false}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := testsupport.SetupFile(t, agePart)
			for i, at := range tc.boots {
				for j, got := range looks(t, f, start, at...) {
					if got != tc.want[i][j] {
						t.Errorf("start %d, %v in: waits = %v, want %v", i+1, at[j], got, tc.want[i][j])
					}
				}
			}
		})
	}
}

// deadFile refuses every call, as marotte.db does that did not open.
type deadFile struct{}

var errDead = errors.New("a made-up fault")

func (deadFile) Read(context.Context, func(context.Context, *sqlitestore.Tx) error) error {
	return errDead
}

func (deadFile) Save(context.Context, func(context.Context, *sqlitestore.Tx) error) error {
	return errDead
}

func TestAgeClock_WithoutItsRowItWaitsADay(t *testing.T) {
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	got := looks(t, deadFile{}, start, 0, 23*time.Hour, 25*time.Hour)
	if !got[0] || !got[1] || got[2] {
		t.Errorf("waits = %v, want a day from the first look on", got)
	}
}
