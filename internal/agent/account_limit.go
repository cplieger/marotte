package agent

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

const (
	// limitReadFirst is how long after the failure the account is first asked whether it has credits again, since its
	// numbers can lag behind; a limit that comes back with no completed turn between doubles it, up to limitReadMost.
	limitReadFirst = time.Hour
	limitReadMost  = 24 * time.Hour
	// limitUnread is how long a limit counts when no reading names the day it resets.
	limitUnread = 24 * time.Hour
)

// accountLimit is whether the account's usage limit is reached, so marotte starts no turn by itself that can only fail.
// It ends at the first of the credits' reset, another account, a completed turn, and a reading that shows credits.
// Its mutex is a leaf.
type accountLimit struct {
	now     func() time.Time
	account func() resendAccount
	usage   func() (*marotte.AccountUsage, error)
	spawn   func(func()) bool
	// ended hears that the limit ended before its day.
	ended func()

	until, readAt time.Time
	of            resendAccount
	wait          time.Duration
	// overage: the limit reached is the one for overages.
	overage bool
	mu      sync.Mutex
}

func newAccountLimit(h *Runtime) *accountLimit {
	return &accountLimit{
		now: time.Now, account: h.signin.account, spawn: h.lifecycle.goUnlessDraining,
		usage: func() (*marotte.AccountUsage, error) { return h.AccountUsage(context.Background()) },
		ended: func() {},
	}
}

// failed takes in a turn that failed on the limit.
func (l *accountLimit) failed(overage bool) {
	if l == nil || l.reached() {
		return
	}
	account := l.account()
	l.mu.Lock()
	now := l.now()
	l.wait = min(max(2*l.wait, limitReadFirst), limitReadMost)
	l.of, l.overage, l.until, l.readAt = account, overage, now.Add(limitUnread), now.Add(l.wait)
	l.mu.Unlock()
	slog.Warn("the account's usage limit is reached; wakes and the timed rules of Bots wait until there are credits")
	l.spawn(func() { l.read(false) })
}

// completed takes in a completed turn, which the limit would have failed.
func (l *accountLimit) completed() {
	if l == nil {
		return
	}
	l.mu.Lock()
	was := l.now().Before(l.until)
	l.until, l.wait = time.Time{}, 0
	l.mu.Unlock()
	if was {
		l.ended()
	}
}

// reached reports whether the limit still counts, and has the account asked again when that is due.
func (l *accountLimit) reached() bool {
	if l == nil {
		return false
	}
	account := l.account()
	l.mu.Lock()
	now := l.now()
	on := now.Before(l.until) && account == l.of
	due := on && !now.Before(l.readAt)
	if due {
		l.readAt = now.Add(l.wait)
	}
	l.mu.Unlock()
	if due {
		l.spawn(func() { l.read(true) })
	}
	return on
}

// read asks the account for the day of its reset, and with judge whether it has credits before.
func (l *accountLimit) read(judge bool) {
	usage, err := l.usage()
	if err != nil {
		slog.Info("the account's usage could not be read while its limit is reached", "error", err)
		return
	}
	account := l.account()
	l.mu.Lock()
	now := l.now()
	if !now.Before(l.until) || account != l.of {
		l.mu.Unlock()
		return
	}
	ended := judge && creditsLeft(usage, l.overage)
	if ended {
		l.until = time.Time{}
	} else if reset, err := time.Parse(time.DateOnly, usage.BillingCycleReset); err == nil {
		// The reset has a day and no hour, so it may still be ahead on its own day.
		l.until = later(reset, now.UTC().Truncate(24*time.Hour).Add(24*time.Hour))
	}
	l.mu.Unlock()
	if ended {
		l.ended()
	}
}

// creditsLeft reports whether a reading shows something a turn can use. Overages count only while the limit reached is
// not their own.
func creditsLeft(u *marotte.AccountUsage, overage bool) bool {
	if u.OveragesEnabled && !overage {
		return true
	}
	for i := range u.Breakdowns {
		if u.Breakdowns[i].Used < u.Breakdowns[i].Limit {
			return true
		}
	}
	for i := range u.Extras {
		if u.Extras[i].Used < u.Extras[i].Total {
			return true
		}
	}
	return false
}
