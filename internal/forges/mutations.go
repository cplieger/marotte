package forges

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/connect"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

const (
	// mutationDeadline ends a sign-in's, a sign-out's or an owners edit's
	// forge-facing and context-aware work before the browser stops waiting:
	// every forge action and the device poll go through @cplieger/reactive/fetch, whose
	// API_TIMEOUT_MS is 30 s from the request's start. The 5 s margin covers the
	// request's own transit.
	mutationDeadline = 25 * time.Second
	// durableReserve is held back from the forge-facing half for the durable
	// half: one record write, the revoke a removal asks, the cleartext scrub and
	// a few git config calls.
	durableReserve = 5 * time.Second
)

// mutationDeadlines is the deadline pair a mutation takes at its route's entry;
// a test shortens it.
type mutationDeadlines struct{ total, reserve time.Duration }

func (d mutationDeadlines) from(start time.Time) time.Time { return start.Add(d.total) }

var (
	errConnectionBusy = errors.New("another change to this account is still running. Try again")
	errSignInTimedOut = errors.New("the sign-in ran out of time before it was saved; nothing changed. Try again")
)

const (
	codeConnectionBusy = "connection_busy"
	codeSignInTimedOut = "sign_in_timed_out"
)

// windows is a mutation's two contexts: fctx for its forge-facing half, ending
// durableReserve before deadline, and dctx for its durable half, which the
// request's end cannot cancel.
func (m *Manager) windows(base context.Context, deadline time.Time) (fctx, dctx context.Context, cancel func()) {
	f, fcancel := context.WithDeadline(base, deadline.Add(-m.deadlines.reserve))
	d, dcancel := context.WithDeadline(context.WithoutCancel(base), deadline)
	return f, d, func() { fcancel(); dcancel() }
}

// connector is the Connector spec's sign-ins go through, and
// errConnectionUnusable while the store cannot be used.
func (m *Manager) connector(spec *connectionSpec) (*connect.Connector, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.health != "" || m.custody == nil {
		return nil, fmt.Errorf("%w: %s", errConnectionUnusable, m.health)
	}
	return m.custody.connectors.of(spec), nil
}

// begin takes id's lock on fctx and answers the row and store it holds: a
// deadline is errConnectionBusy, a base that ended its own error, and unusable
// persistence errConnectionUnusable with the lock released.
func (m *Manager) begin(base, fctx context.Context, id string) (cur *connection, store creds.Store, unlock func(), err error) {
	unlock, err = m.locks.Lock(fctx, id)
	if err != nil {
		if base.Err() != nil {
			return nil, nil, nil, base.Err()
		}
		return nil, nil, nil, errConnectionBusy
	}
	cur, health, store := m.current(id)
	if health != "" {
		unlock()
		return nil, nil, nil, fmt.Errorf("%w: %s", errConnectionUnusable, health)
	}
	return cur, store, unlock, nil
}

// retire ends old's account as connection id's once its record was replaced
// or removed: its client, its cached answers, the notify, and host's
// cleartext git-credentials line.
func (m *Manager) retire(ctx context.Context, id, host string, old *connection) {
	if old != nil && old.conn != nil {
		old.conn.Close()
	}
	m.lists.drop(id)
	m.notify(ctx, Change{ID: id, AccountChanged: true})
	scrubCleartext(ctx, host)
}

// signIn checks cred against the forge and saves it as spec's connection in
// one write, which switches git and every reader to it. base is the context
// only a browser that loses nothing may cancel, and deadline the route's. A
// failure before the write leaves the old account whole.
func (m *Manager) signIn(base context.Context, deadline time.Time, spec *connectionSpec, cred connect.Credential) (string, error) {
	fctx, dctx, cancel := m.windows(base, deadline)
	defer cancel()
	id := spec.ID
	cn, err := m.connector(spec)
	if err != nil {
		return "", err
	}
	draft := &connect.Draft{Key: id, Connection: connectionFor(spec), Credential: cred}
	checked, err := cn.Check(fctx, ownerCaller, draft)
	if err != nil {
		return "", m.forgeFacing(base, fctx, err)
	}
	cur, store, unlock, err := m.begin(base, fctx, id)
	if err != nil {
		return "", err
	}
	defer unlock()
	next := *spec
	var cursor forgeapi.RotationCursor
	if cur != nil {
		// The login is unknown until the save, so only the family's owner form
		// is kept here; the load at install drops the login itself.
		next.OwnerScopes, _ = ownersKept(spec.Kind, "", cur.spec.OwnerScopes)
		cursor = cur.cursor
	}
	settings, err := settingsOf(&next, standingUsable)
	if err != nil {
		return "", err
	}
	if _, err = cn.Save(fctx, ownerCaller, draft, checked.Ticket, settings); err != nil {
		return "", m.forgeFacing(base, fctx, err)
	}
	entry, err := store.Load(id)
	if err == nil && !entry.Present {
		err = errConnectionChanged
	}
	var installed *connection
	if err == nil {
		installed, err = m.connectionOf(dctx, store, id, &entry, cursor)
	}
	if err != nil {
		// The saved record replaced cur's, so no reader may keep cur's client;
		// the next start opens the saved one.
		m.mu.Lock()
		delete(m.conns, id)
		m.mu.Unlock()
		m.retire(context.WithoutCancel(base), id, spec.Host, cur)
		return "", fmt.Errorf("forges: read back the saved connection %s: %w", id, err)
	}
	m.install(id, installed)
	m.retire(context.WithoutCancel(base), id, spec.Host, cur)
	m.reconcileGit(dctx)
	return id, nil
}

// forgeFacing is a forge-facing step's error as a mutation reports it: a base
// that ended its own error, a deadline errSignInTimedOut.
func (*Manager) forgeFacing(base, fctx context.Context, err error) error {
	switch {
	case base.Err() != nil:
		return base.Err()
	case fctx.Err() != nil:
		return errSignInTimedOut
	}
	return err
}

// signOut removes connection id where its record still holds account, the
// sign-in the person saw, then revokes the removed token at the forge where it
// can end itself, answering whether it did. An id holding no record answers
// success, so a repeat after a lost answer completes.
func (m *Manager) signOut(base context.Context, deadline time.Time, id, account string) (revoked bool, err error) {
	fctx, dctx, cancel := m.windows(base, deadline)
	defer cancel()
	cur, store, unlock, err := m.begin(base, fctx, id)
	if err != nil {
		return false, err
	}
	defer unlock()
	entry, err := store.LoadSettled(id)
	if err != nil {
		return false, err
	}
	if entry.Present {
		if account != strconv.FormatUint(entry.Record.Binding, 10) {
			return false, errConnectionChanged
		}
		spec := connectionSpec{}
		if cur != nil {
			spec = cur.spec
		}
		cn, err := m.connector(&spec)
		if err != nil {
			return false, err
		}
		removed, err := cn.Remove(dctx, ownerCaller, id, cn.VersionOf(entry.Record))
		if err != nil {
			return false, err
		}
		revoked = removed.Revoked
	}
	// Only a row is retired: a crafted id with no row must not remove a
	// person's own git-credentials line.
	if cur != nil {
		m.mu.Lock()
		delete(m.conns, id)
		m.mu.Unlock()
		m.retire(context.WithoutCancel(base), id, cur.spec.Host, cur)
	}
	m.reconcileGit(dctx)
	return revoked, nil
}

// setOwners replaces connection id's owner scopes with owners as ownerScopes
// stores them, and answers what it stored.
func (m *Manager) setOwners(base context.Context, deadline time.Time, id string, owners []string) ([]string, error) {
	fctx, dctx, cancel := m.windows(base, deadline)
	defer cancel()
	cur, _, unlock, err := m.begin(base, fctx, id)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		unlock()
		return nil, fmt.Errorf("%w: %s", errNotLoggedIn, id)
	}
	scopes, err := ownerScopes(cur.spec.Kind, cur.login, owners)
	if err != nil {
		unlock()
		return nil, err
	}
	next := *cur
	next.spec.OwnerScopes = scopes
	if next.persisted() {
		m.install(id, &next)
	} else if err := m.commit(dctx, id, &next); err != nil {
		unlock()
		return nil, err
	}
	unlock()
	m.announce(context.WithoutCancel(base), cur, &next)
	return scopes, nil
}
