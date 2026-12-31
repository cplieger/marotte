package agent

import (
	"errors"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// limitRig is an accountLimit on a clock and an account the test moves, whose readings run at once.
type limitRig struct {
	*accountLimit
	clk     *attnClock
	err     error
	usage   *marotte.AccountUsage
	account uint64
	stale   bool
	reads   int
	ends    int
}

func newLimitRig() *limitRig {
	r := &limitRig{
		clk:     &attnClock{t: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)},
		usage:   &marotte.AccountUsage{BillingCycleReset: "2027-01-01", Breakdowns: []marotte.AccountUsageBreakdown{{Used: 1000, Limit: 1000}}},
		account: 1,
	}
	r.accountLimit = &accountLimit{
		now: r.clk.now, account: func() (uint64, bool) { return r.account, !r.stale },
		usage: func() (*marotte.AccountUsage, error) { r.reads++; return r.usage, r.err },
		spawn: func(f func()) bool { f(); return true },
		ended: func() { r.ends++ },
	}
	return r
}

// endsAfter is how long the limit counts from now, asked once a minute as the wakes ask, up to most.
func (r *limitRig) endsAfter(most time.Duration) time.Duration {
	for d := time.Duration(0); d < most; d += time.Minute {
		if !r.reached() {
			return d
		}
		r.clk.advance(time.Minute)
	}
	return most
}

func TestAccountLimit_EndsAtTheFirstOf(t *testing.T) {
	t.Parallel()
	const untilReset = 60 * time.Hour // from noon on the 29th to the 1st
	for name, tc := range map[string]struct {
		change  func(u *marotte.AccountUsage)
		overage bool
		want    time.Duration
	}{
		"the reset day":                    {func(*marotte.AccountUsage) {}, false, untilReset},
		"a larger plan":                    {func(u *marotte.AccountUsage) { u.Breakdowns[0].Limit = 2000 }, false, time.Hour + time.Minute},
		"overages switched on":             {func(u *marotte.AccountUsage) { u.OveragesEnabled = true }, false, time.Hour + time.Minute},
		"the overages' own limit":          {func(u *marotte.AccountUsage) { u.OveragesEnabled = true }, true, untilReset},
		"a bought pack":                    {func(u *marotte.AccountUsage) { u.Extras = []marotte.AccountExtra{{Used: 1, Total: 500}} }, true, time.Hour + time.Minute},
		"a pack that is used up":           {func(u *marotte.AccountUsage) { u.Extras = []marotte.AccountExtra{{Used: 500, Total: 500}} }, false, untilReset},
		"a pack whose day is over":         {func(u *marotte.AccountUsage) { u.Extras = []marotte.AccountExtra{{Used: 1, Total: 500, Ended: true}} }, false, untilReset},
		"a reset day that has begun":       {func(u *marotte.AccountUsage) { u.BillingCycleReset = "2026-12-29" }, false, 12 * time.Hour},
		"a day, with no reset day to read": {func(u *marotte.AccountUsage) { u.BillingCycleReset = "" }, false, 24 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newLimitRig()
			tc.change(r.usage)
			r.failed(tc.overage)
			if got := r.endsAfter(30 * 24 * time.Hour); got != tc.want {
				t.Errorf("the limit counted for %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAccountLimit_ACompletedTurnEndsIt(t *testing.T) {
	t.Parallel()
	r := newLimitRig()
	r.completed()
	if r.ends != 0 {
		t.Errorf("a completed turn with no limit reached was told %d times, want 0", r.ends)
	}
	r.failed(false)
	r.completed()
	if r.reached() || r.ends != 1 {
		t.Errorf("after a completed turn: reached = %v, told %d times; want false, 1", r.reached(), r.ends)
	}
}

func TestAccountLimit_IsOneAccounts(t *testing.T) {
	t.Parallel()
	r := newLimitRig()
	r.failed(false)
	r.account = 2
	if r.reached() {
		t.Error("the first account's limit holds the second one")
	}
	r.account = 1
	if !r.reached() {
		t.Error("back on the first account its limit no longer counts")
	}

	r.account, r.stale = 2, true
	r.failed(false)
	r.stale = false
	if r.reached() {
		t.Error("a turn that failed on the first account after the second signed in holds the second one")
	}
	r.failed(false)
	if got := r.endsAfter(48 * time.Hour); got != 48*time.Hour {
		t.Errorf("the second account's limit counted for %v, want until its reset", got)
	}
}

// A reading that began on one account says nothing about the limit another reached meanwhile.
func TestAccountLimit_AReadingOfTheAccountBefore(t *testing.T) {
	t.Parallel()
	r := newLimitRig()
	r.failed(false)
	r.clk.advance(time.Hour)
	usage := r.accountLimit.usage
	r.accountLimit.usage = func() (*marotte.AccountUsage, error) {
		r.accountLimit.usage = usage
		r.account = 2
		r.failed(false)
		return &marotte.AccountUsage{Breakdowns: []marotte.AccountUsageBreakdown{{Used: 1, Limit: 1000}}}, nil
	}
	r.read(true)
	if !r.reached() || r.ends != 0 {
		t.Errorf("the first account's credits ended the second one's limit: reached = %v, told %d times", r.reached(), r.ends)
	}
}

// A limit of a week looks like credits left in every reading, so each return waits longer before marotte tries again.
func TestAccountLimit_WaitsLongerEachTimeItComesBack(t *testing.T) {
	t.Parallel()
	r := newLimitRig()
	r.usage.Breakdowns[0].Used, r.usage.BillingCycleReset = 10, "2027-03-01"
	for i, want := range []int{1, 2, 4, 8, 16, 24, 24} {
		r.failed(false)
		if got := r.endsAfter(48 * time.Hour).Hours(); int(got) != want {
			t.Errorf("return %d: the limit counted for %v hours, want %d", i, got, want)
		}
	}
	r.completed()
	r.failed(false)
	if got := r.endsAfter(48 * time.Hour); got != time.Hour+time.Minute {
		t.Errorf("after a completed turn the limit counted for %v, want an hour again", got)
	}
}

// While the account cannot be read, the limit counts for a day, and is asked no more than once an hour.
func TestAccountLimit_Unread(t *testing.T) {
	t.Parallel()
	r := newLimitRig()
	r.err = errors.New("no engine")
	r.failed(false)
	r.failed(false)
	if got := r.endsAfter(48 * time.Hour); got != 24*time.Hour || r.reads != 24 {
		t.Errorf("the limit counted for %v with %d readings, want 24h and 24", got, r.reads)
	}
}
