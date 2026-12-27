package trigger

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// The lists a feed reads, which tag a read's context and key its page counts and its GitLab pool.
const (
	listIssues = "issues"
	listPRs    = "prs"
	listRuns   = "runs"
)

// The pools a trigger read is counted in: GitHub keeps REST and graphql apart, and every other family has one counter.
const (
	poolCore    = "core"
	poolGraphQL = "graphql"
	poolAPI     = "api"
)

// readTag marks a call as the trigger poller's read of one list; pages counts its attempts the exchange read as
// success, so a retried 5xx, a throttle or a redirect hop is not an extra page.
type readTag struct {
	list  string
	pages atomic.Int32
}

type readTagKey struct{}

// withRead tags ctx as the trigger poller's read of list.
func withRead(ctx context.Context, list string) (context.Context, *readTag) {
	tag := &readTag{list: list}
	return context.WithValue(ctx, readTagKey{}, tag), tag
}

func tagOf(ctx context.Context) *readTag {
	tag, _ := ctx.Value(readTagKey{}).(*readTag)
	return tag
}

// Budget is the trigger poller's own spend and the forge's reported pools, per connection, in memory. One Budget
// serves every connection; its observers and the poller share it.
type Budget struct {
	now   func() time.Time
	conns map[string]*connBudget
	// pages is each feed list's page count on its last complete walk, keyed by feedListKey.
	pages map[string]int
	// backedOff is, per feed list being skipped (feedListKey), the pool its back-off line named, so the resume line
	// names the same pool even when the list's cap pool differs from it.
	backedOff map[string]string
	mu        sync.Mutex
}

// NewBudget returns an empty budget.
func NewBudget() *Budget {
	return &Budget{now: time.Now, conns: map[string]*connBudget{}, pages: map[string]int{}, backedOff: map[string]string{}}
}

type connBudget struct {
	spent map[string][]spend
	pools map[string]*poolState
	// listPools is, on GitLab, the pools the last response to each list named: its throttle and that throttle's parent.
	listPools map[string][]string
	// waits is, per waitKey, when a read may run again after the forge refused or deferred one.
	waits map[string]time.Time
}

type spend struct {
	at time.Time
	n  int
}

type poolState struct {
	reset     time.Time
	limit     int
	remaining int
}

func (b *Budget) conn(id string) *connBudget {
	cb := b.conns[id]
	if cb == nil {
		cb = &connBudget{
			spent: map[string][]spend{}, pools: map[string]*poolState{},
			listPools: map[string][]string{}, waits: map[string]time.Time{},
		}
		b.conns[id] = cb
	}
	return cb
}

// Observe is connection conn's forgeapi attempt hook. It refuses nothing: the poller skips a read before it calls,
// and the hook counts what each answered or possibly sent attempt spent.
func (b *Budget) Observe(conn string) forgeapi.AttemptHook {
	return forgeapi.AttemptHook{After: func(ctx context.Context, a forgeapi.Attempt, ans forgeapi.Answer) {
		if ans.Dispatch != forgeapi.DispatchUnsent {
			b.observe(conn, tagOf(ctx), &a, &ans)
		}
	}}
}

func (b *Budget) observe(conn string, tag *readTag, a *forgeapi.Attempt, ans *forgeapi.Answer) {
	family, _ := connectionParts(conn)
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	cb := b.conn(conn)
	if tag != nil && ans.Result == forgeapi.ResultOK {
		tag.pages.Add(1)
	}
	pool := poolAPI
	switch family {
	case kindGitHub:
		cb.recordPool(&ans.Limit)
		pool = poolCore
		if a.Pool == poolGraphQL {
			pool = poolGraphQL
		}
	case kindGitLab:
		cb.recordPool(&ans.Limit)
		if name := ans.Limit.Pool; name != "" && tag != nil {
			cb.listPools[tag.list] = append([]string{name}, gitlabParent(name)...)
		}
	default:
		cb.recordForgejo(&ans.Limit, now)
	}
	if tag == nil {
		return
	}
	// An answer that does not establish its cost (a lost one, a mutation) is charged what the attempt reserved.
	cost := a.Estimate
	if ans.CostKnown {
		cost = ans.Cost
	}
	if cost > 0 {
		cb.charge(pool, cost, now)
	}
}

func (cb *connBudget) charge(pool string, n int, now time.Time) {
	cb.spent[pool] = append(cb.spent[pool], spend{at: now, n: n})
}

// spentIn prunes pool's spends older than an hour and answers the rest's sum.
func (cb *connBudget) spentIn(pool string, now time.Time) int {
	ss := cb.spent[pool]
	i := 0
	for i < len(ss) && !ss[i].at.After(now.Add(-time.Hour)) {
		i++
	}
	ss = ss[i:]
	cb.spent[pool] = ss
	total := 0
	for _, s := range ss {
		total += s.n
	}
	return total
}

// capFreesAt is when enough of pool's spend ages out to bring it under budgetCap.
func (cb *connBudget) capFreesAt(pool string, total int) time.Time {
	for _, s := range cb.spent[pool] {
		total -= s.n
		if total < budgetCap {
			return s.at.Add(time.Hour)
		}
	}
	return time.Time{}
}

// recordPool keeps an answer's report of the pool it names.
func (cb *connBudget) recordPool(l *forgeapi.Limit) {
	if l.Pool != "" && l.Remaining != forgeapi.BudgetRemainingUnknown {
		cb.pools[l.Pool] = &poolState{limit: max(l.Limit, 0), remaining: l.Remaining, reset: l.Reset}
	}
}

// gitlabParent is the throttle a request answered under name also counted against, as forgeapi's gitlab parentPool
// reads it (https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/#response-headers).
func gitlabParent(name string) []string {
	switch name {
	case "throttle_authenticated_api", "throttle_authenticated_packages_api",
		"throttle_authenticated_files_api", "throttle_authenticated_deprecated_api":
		return nil
	}
	return []string{"throttle_authenticated_api"}
}

// recordForgejo keeps the Gitea family's one pool, which Forgejo's RateLimit header reports and Gitea never does.
// The header names no limit, so the limit is the highest remaining seen since the last reset, a lower bound on the
// quota.
func (cb *connBudget) recordForgejo(l *forgeapi.Limit, now time.Time) {
	if l.Remaining == forgeapi.BudgetRemainingUnknown {
		return
	}
	ps := cb.pools[poolAPI]
	if ps == nil || !now.Before(ps.reset) {
		ps = &poolState{}
		cb.pools[poolAPI] = ps
	}
	ps.remaining, ps.limit, ps.reset = l.Remaining, max(ps.limit, l.Remaining), l.Reset
}
