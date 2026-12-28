package composition

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cplieger/go/filesafe"
)

const (
	ageClockFile = "retention.json"
	// clockGap is the pause between two looks after which the clock is not trusted with a deletion at once: marotte looks
	// at least once an hour, so either it was off or the clock was moved.
	clockGap = 48 * time.Hour
	// clockWait is how long nothing goes by age then.
	clockWait = 24 * time.Hour
	// clockSave is how old the saved look may be.
	clockSave = time.Hour
)

// clockLook is when marotte last looked at the clock, and until when nothing goes by age.
type clockLook struct {
	Last  time.Time `json:"last_look"`
	Until time.Time `json:"wait_until,omitzero"`
}

// next is the look at now after l, which this process took itself when same. A wait that is over does not begin again at
// the next start, or a machine that is switched on every ten days would never delete anything; one that ends more than
// clockWait ahead was begun on a wrong clock.
func (l clockLook) next(now time.Time, same bool) clockLook {
	switch {
	case same && now.Sub(l.Last) > clockGap:
		return clockLook{Last: now, Until: now.Add(clockWait)}
	case now.Before(l.Until) && l.Until.Sub(now) <= clockWait:
		return clockLook{Last: now, Until: l.Until}
	case l.Until.IsZero() && now.Sub(l.Last) > clockGap:
		return clockLook{Last: now, Until: now.Add(clockWait)}
	}
	return clockLook{Last: now}
}

// ageClock keeps what goes by age from going early after a long pause or a jump of the server's clock.
type ageClock struct {
	path        string
	look, saved clockLook
	mu          sync.Mutex
	// looked is set once this process has looked itself.
	looked bool
}

// newAgeClock reads the last look from configDir; without one the first look begins a wait.
func newAgeClock(configDir string) *ageClock {
	c := &ageClock{path: filepath.Join(configDir, ageClockFile)}
	data, err := os.ReadFile(c.path)
	if err == nil {
		err = json.Unmarshal(data, &c.saved)
	}
	if err != nil && !os.IsNotExist(err) {
		slog.Warn("retention: the last look at the clock could not be read", "error", err)
		c.saved = clockLook{}
	}
	c.look = c.saved
	return c
}

// waits reports whether nothing may go by age at now.
func (c *ageClock) waits(ctx context.Context, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = now.Round(0)
	last := c.look
	c.look = last.next(now, c.looked)
	c.looked = true
	if !c.look.Until.Equal(last.Until) && !c.look.Until.IsZero() {
		slog.Info("retention: marotte was off for long or the clock was moved, so nothing is deleted by age for a day",
			"last_look", last.Last, "until", c.look.Until)
	}
	if !c.look.Until.Equal(c.saved.Until) || c.look.Last.Sub(c.saved.Last).Abs() >= clockSave {
		c.save(ctx)
	}
	return !c.look.Until.IsZero()
}

func (c *ageClock) save(ctx context.Context) {
	data, err := json.Marshal(c.look)
	if err == nil {
		_, err = filesafe.WriteFile(ctx, c.path, data, filesafe.WithMode(0o600))
	}
	if err != nil {
		slog.Warn("retention: the look at the clock could not be saved, so the next start waits a day", "error", err)
		return
	}
	c.saved = c.look
}
