package forges

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/v3"
)

const (
	// mutationDeadline ends a sign-in's, a sign-out's or an owners edit's
	// forge-facing and context-aware work before the browser stops waiting:
	// every forge action and the device poll go through @cplieger/reactive/fetch, whose
	// API_TIMEOUT_MS is 30 s from the request's start. The 5 s margin covers the
	// request's own transit.
	mutationDeadline = 25 * time.Second
	// durableReserve is held back from the forge-facing half for the save, the
	// cleartext scrub and a few git config calls, all local.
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

// caller is who changes a connection: marotte has no accounts yet, so everybody is one.
var caller = forgewire.Caller{Principal: "marotte"}

// windows is a mutation's two contexts: fctx for its forge-facing half, ending
// durableReserve before deadline, and dctx for its durable half, which the
// request's end cannot cancel.
func (m *Manager) windows(base context.Context, deadline time.Time) (fctx, dctx context.Context, cancel func()) {
	f, fcancel := context.WithDeadline(base, deadline.Add(-m.deadlines.reserve))
	d, dcancel := context.WithDeadline(context.WithoutCancel(base), deadline)
	return f, d, func() { fcancel(); dcancel() }
}

// lock takes id's lock on fctx: a deadline is errConnectionBusy, a base that ended its own error.
func (m *Manager) lock(base, fctx context.Context, id string) (unlock func(), err error) {
	unlock, err = m.locks.Lock(fctx, id)
	switch {
	case err == nil:
		return unlock, nil
	case base.Err() != nil:
		return nil, base.Err()
	}
	return nil, errConnectionBusy
}

// retire ends old's account as connection id's once the row has another or none: its client, its cached answers, the
// notify, and host's cleartext git-credentials line.
func (m *Manager) retire(ctx context.Context, id, host string, old *connection) {
	if old != nil {
		old.close()
	}
	m.lists.drop(id)
	m.notify(ctx, Change{ID: id, AccountChanged: true})
	scrubCleartext(ctx, host)
}

// signIn asks the site who cred is and makes it s's connection, in place of whatever account it had. base is the context
// only a browser that loses nothing may cancel, and deadline the route's. A failure leaves the old account as it was.
func (m *Manager) signIn(base context.Context, deadline time.Time, s *spec, cred forgewire.Credential) (string, error) {
	fctx, dctx, cancel := m.windows(base, deadline)
	defer cancel()
	unlock, err := m.lock(base, fctx, s.ID)
	if err != nil {
		return "", err
	}
	next, old, err := m.connect(fctx, s, cred)
	if err != nil {
		unlock()
		return "", m.forgeFacing(base, fctx, err)
	}
	// The site has just answered, so what the client asks at first is a formality; without it the keeper connects.
	if next.src, next.site, err = m.open(fctx, &next.spec, next.binding); err == nil {
		if acct, err := next.site.Whoami(fctx); err == nil {
			next.Email = acct.Email
		}
	}
	if err := m.save(dctx, next); err != nil {
		m.install(next)
	}
	m.retire(context.WithoutCancel(base), s.ID, s.Host, old)
	unlock()
	m.reconcileGit(dctx)
	return s.ID, nil
}

// connect checks cred at the site and saves the row. The caller holds the id's lock.
func (m *Manager) connect(ctx context.Context, s *spec, cred forgewire.Credential) (next, old *connection, err error) {
	old, err = m.current(s.ID)
	if err != nil {
		return nil, nil, err
	}
	draft := &forgewire.Draft{Key: s.ID, Connection: s.connection(), Reach: s.reach(), Credential: cred}
	checked, err := m.connector.Check(ctx, caller, draft)
	if errors.Is(err, forgewire.ErrAccountChanged) {
		// The library holds a row to its account. Whoever signs in as another one here wants that one instead.
		defer m.table.setAside(s.ID)()
		checked, err = m.connector.Check(ctx, caller, draft)
	}
	if err != nil {
		return nil, nil, err
	}
	next = &connection{spec: *s}
	next.SignIn, next.Standing, next.Browser = rand.Text(), standingUsable, cred.Device != ""
	if old != nil {
		next.RotationCursor, next.OwnerScopes = old.RotationCursor, old.OwnerScopes
	}
	_, err = m.connector.Save(ctx, caller, draft, checked.Ticket, func(ctx context.Context, saving *forgewire.Saving) error {
		next.Login, next.binding = saving.Record.Account, saving.Record.Binding
		return m.table.connect(ctx, saving, &next.record)
	})
	if err != nil {
		return nil, nil, err
	}
	next.saved = next.record
	next.status = status{checkedAt: time.Now()}
	return next, old, nil
}

// forgeFacing is a forge-facing step's error as a mutation reports it: a base
// that ended its own error, a deadline, fctx's or the library's for one request, errSignInTimedOut.
func (*Manager) forgeFacing(base, fctx context.Context, err error) error {
	switch {
	case base.Err() != nil:
		return base.Err()
	case (fctx.Err() != nil || errors.Is(err, context.DeadlineExceeded)) && !errors.Is(err, forgewire.ErrOutcomeUnknown):
		return errSignInTimedOut
	}
	return err
}

// signOut removes connection id and asks its site to end the token. account, where it is given, is the sign-in the person
// meant. An id with no row is no error, so a repeat answers the same.
func (m *Manager) signOut(base context.Context, deadline time.Time, id, account string) (out SignedOut, err error) {
	fctx, dctx, cancel := m.windows(base, deadline)
	defer cancel()
	unlock, err := m.lock(base, fctx, id)
	if err != nil {
		return out, err
	}
	// A row goes too while the key file is missing: removing the accounts is the other way out.
	m.mu.RLock()
	old, fileErr, unusable := m.conns[id], m.table.file.Err(), m.health != ""
	m.mu.RUnlock()
	if fileErr != nil {
		unlock()
		return out, fmt.Errorf("%w: %w", errConnectionUnusable, fileErr)
	}
	version := forgewire.Version{}
	if old != nil {
		if account != "" && account != old.SignIn {
			unlock()
			return out, errAccountChanged
		}
		version, out.TokenPage = forgewire.VersionOf(old.binding), tokenPage(&old.record)
	}
	removed, err := m.connector.Remove(dctx, caller, id, version, func(ctx context.Context, r *forgewire.Removing) error {
		if old != nil {
			r.Connection, r.Reach = old.connection(), old.reach()
		}
		return m.table.remove(ctx, id, r.Expected)
	})
	if err != nil {
		unlock()
		return SignedOut{}, err
	}
	if out.TokenEnded = removed.Revoked; unusable {
		m.reload(dctx) // before the row goes from memory: a load under way may have read it when it was still there
	}
	m.mu.Lock()
	delete(m.conns, id)
	m.mu.Unlock()
	// Only a row is retired: a crafted id with no row must not remove a
	// person's own git-credentials line.
	if old != nil {
		m.retire(context.WithoutCancel(base), id, old.Host, old)
	}
	unlock()
	m.reconcileGit(dctx)
	return out, nil
}

// tokenPage is where a person ends the token of connection c themselves.
func tokenPage(c *record) string {
	page := "/user/settings/applications" // Gitea and Forgejo
	switch c.Kind {
	case KindGitHub:
		page = "/settings/tokens"
		if c.Browser {
			page = "/settings/applications"
		}
	case KindGitLab:
		page = "/-/user_settings/personal_access_tokens"
		if c.Browser {
			page = "/-/user_settings/applications"
		}
	}
	return strings.TrimSuffix(c.webBase(), "/") + page
}

// setOwners replaces connection id's owner scopes with owners as ownerScopes
// stores them, and answers what it stored.
func (m *Manager) setOwners(base context.Context, deadline time.Time, id string, owners []string) ([]string, error) {
	fctx, dctx, cancel := m.windows(base, deadline)
	defer cancel()
	unlock, err := m.lock(base, fctx, id)
	if err != nil {
		return nil, err
	}
	cur, err := m.current(id)
	if err == nil && cur == nil {
		err = fmt.Errorf("%w: %s", errNotLoggedIn, id)
	}
	if err != nil {
		unlock()
		return nil, err
	}
	scopes, err := ownerScopes(cur.Kind, cur.Login, owners)
	if err != nil {
		unlock()
		return nil, err
	}
	next := *cur
	next.OwnerScopes = scopes
	err = m.save(dctx, &next)
	unlock()
	if err != nil {
		return nil, err
	}
	m.announce(context.WithoutCancel(base), cur, &next)
	return scopes, nil
}

// GitHub answers the client of the usable github.com connection, nil when there is none. An Enterprise connection never
// answers: its token is not github.com's.
func (m *Manager) GitHub() *forgeapi.Client {
	h, ok := dotcomGitHub(m.readers())
	if !ok {
		return nil
	}
	c, _ := h.core.(client)
	return c.Client
}
