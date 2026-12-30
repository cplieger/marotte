package forges

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

const (
	// checkBudget bounds one check, the id-lock wait and the save included, so a
	// Check route's answer arrives inside the client action's 30 s timeout.
	checkBudget = 20 * time.Second
	// checkSaveShare holds 1/checkSaveShare of a check's budget (5 s of
	// checkBudget) back from the lock wait and the forge calls, so a forge that
	// never answers still leaves its verdict's one save room.
	checkSaveShare = 4
)

var (
	errCheckBusy = errors.New(
		"a check of this account is already running; its result shows here when it ends",
	)
	errReconnectRequired = errors.New(
		"this account needs a new sign-in; a check cannot revive it",
	)
)

// check asks the site who connection id's credential is and installs the
// verdict, the one writer of status after Load. It connects first where nothing
// has yet, and a token that is due is renewed. It answers whether the row's view
// signature changed. A caller whose ctx ended, and a lock wait that ran out of
// budget, leave no verdict; a reconnect row is never sent anything.
func (m *Manager) check(ctx context.Context, id string, budget time.Duration) (changed bool, err error) {
	deadline := time.Now().Add(budget)
	wctx, wcancel := context.WithDeadline(ctx, deadline)
	defer wcancel()
	tctx, cancel := context.WithDeadline(wctx, deadline.Add(-budget/checkSaveShare))
	defer cancel()
	unlock, err := m.locks.Lock(tctx, id)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errCheckBusy
	}
	cur, next, err := m.verdict(ctx, tctx, id)
	if err != nil {
		unlock()
		return false, err
	}
	if err := m.save(wctx, next); err != nil {
		// The next pass asks and saves again, and so does a restart.
		slog.Warn("forges: a check's verdict could not be saved", "connection", id, "error", err)
		m.install(next)
	}
	if cur.status.kind != next.status.kind {
		m.lists.caps.evict(id)
	}
	unlock()
	return m.announce(ctx, cur, next), nil
}

// verdict answers connection id as it was and as its site sees it now. The caller holds the id's lock.
func (m *Manager) verdict(ctx, tctx context.Context, id string) (cur, next *connection, err error) {
	cur, err = m.current(id)
	switch {
	case err != nil:
		return nil, nil, err
	case cur == nil:
		return nil, nil, fmt.Errorf("%w: %s", errNotLoggedIn, id)
	case cur.status.kind == statusReconnect:
		return nil, nil, errReconnectRequired
	}
	after := *cur
	next = &after
	if next.site == nil {
		next.src, next.site, err = m.open(tctx, &next.spec, next.binding)
	}
	var acct forgeapi.Account
	if err == nil {
		// A site that is asked rarely would let its token end otherwise.
		if _, err = next.src.Token(tctx); err == nil {
			acct, err = next.site.Whoami(tctx)
		}
		next.RotationCursor = string(next.site.BudgetState().RotationCursor)
	}
	end := time.Now()
	switch {
	case ctx.Err() != nil:
		if cur.site == nil && next.site != nil {
			next.site.Close()
		}
		return nil, nil, ctx.Err()
	case err == nil:
		next.status = status{kind: statusOK, checkedAt: end}
		next.Login, next.Email = cmp.Or(acct.Login, cur.Login), cmp.Or(acct.Email, cur.Email)
	case tctx.Err() != nil:
		next.status = status{kind: statusRetrying, checkedAt: end, fault: &fault{
			message: "no answer from " + cur.Host + " in time", kind: forgeapi.KindTransient.String(),
		}}
	default:
		next.status = statusOf(err, end)
	}
	next.Standing = standingOf(&next.status)
	return cur, next, nil
}

// open builds the source of a saved credential and the client that reads through it. The site can be asked a few
// questions first.
func (m *Manager) open(ctx context.Context, s *spec, binding int64) (*creds.StoredSource, site, error) {
	opts := slices.Concat(m.shared, s.options())
	conn := s.connection()
	src, err := m.custody.Source(conn, s.ID, binding, opts...)
	if err != nil {
		return nil, nil, err
	}
	conn.Credential = src
	c, err := m.openSite(ctx, conn, slices.Concat(opts, []forgeapi.Option{
		forgeapi.WithRotationCursor(forgeapi.RotationCursor(s.RotationCursor)),
		forgeapi.WithMutations(true),
		forgeapi.WithReadCache(connReadCacheBytes),
	})...)
	if err != nil {
		return nil, nil, err
	}
	return src, c, nil
}

// announce follows a change to cur's row outside its id lock: git's helper
// registration when the row moved into or out of usable, then notify when the
// view signature changed, which it answers.
func (m *Manager) announce(ctx context.Context, cur, installed *connection) bool {
	if cur.status.kind.usable() != installed.status.kind.usable() {
		m.reconcileGit(ctx)
	}
	before, after := viewOf(cur, ""), viewOf(installed, "")
	if reflect.DeepEqual(signature(&before), signature(&after)) {
		return false
	}
	m.notify(ctx, Change{ID: cur.ID})
	return true
}
