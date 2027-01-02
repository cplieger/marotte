package conditions

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/marotte/internal/beat"
)

// Every is how often Run looks.
const Every = 10 * time.Second

// Look finds out what is wrong with one thing. unasked are the codes of which nobody can tell now, and why says why not,
// for the log.
type Look func(ctx context.Context) (wrong []health.Condition, unasked []string, why error)

// Watch looks at everything again and again, and keeps what it found last. Whoever asks gets that, so a disk that does not
// answer holds up neither /healthz nor a scrape.
type Watch struct {
	// changed is told when something began or ended.
	changed func(context.Context)
	said    *health.ConditionLog
	last    atomic.Pointer[seen]
	// why is the reason the log has for what could not be asked.
	why   string
	looks []Look
	known health.LastKnown
	// mu is held over a look, so two never tell the log in the wrong order.
	mu sync.Mutex
}

// seen is what a look found, and when.
type seen struct {
	at  time.Time
	all []health.Condition
}

// NewWatch makes one. It has seen nothing until the first Again.
func NewWatch(changed func(context.Context), looks ...Look) *Watch {
	said, err := health.NewConditionLog(Codes, health.ConditionLogOptions{Detail: Detail})
	if err != nil {
		panic(err) // the options above are not what health takes
	}
	return &Watch{changed: changed, said: said, looks: looks}
}

// Now is what the last look found, and when it was.
func (w *Watch) Now() (all []health.Condition, at time.Time) {
	if last := w.last.Load(); last != nil {
		return last.all, last.at
	}
	return nil, at
}

// Checks are those of /healthz. They read memory alone.
func (w *Watch) Checks() []health.Check { return w.said.Checks() }

// Run looks every Every until ctx ends.
func (w *Watch) Run(ctx context.Context) {
	tick := time.NewTicker(Every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			w.Again(ctx)
			beat.Turned(ctx)
		}
	}
}

// Again looks now, for whoever has just changed something and wants it seen.
func (w *Watch) Again(ctx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var all []health.Condition
	var unasked []string
	var closed []error
	for _, look := range w.looks {
		wrong, open, err := look(ctx)
		if ctx.Err() != nil {
			return // marotte stops, and nobody could say anything
		}
		all, unasked = append(all, wrong...), append(unasked, open...)
		closed = append(closed, err)
	}
	why := ""
	if err := errors.Join(closed...); err != nil {
		why = err.Error()
	}
	if why != w.why && why != "" {
		slog.Warn("something of what can be wrong cannot be asked now, so what was known of it stands", "codes", slices.Compact(slices.Sorted(slices.Values(unasked))), "error", why)
	}
	w.why = why
	all = w.known.Fill(all, unasked...)
	before, _ := w.Now()
	w.last.Store(&seen{at: time.Now(), all: all})
	w.said.Record(all)
	if w.changed != nil && !slices.EqualFunc(before, all, same) {
		w.changed(ctx)
	}
}

func same(a, b health.Condition) bool { return a.Code == b.Code && a.ID == b.ID }
