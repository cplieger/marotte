package forges

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// Marotte's own OAuth applications on github.com and gitlab.com. Both ids are
// public: a device grant sends no client secret.
const (
	githubOAuthClientID = "Ov23li9ja8ak5hoZACXH"
	gitlabOAuthClientID = "55c83c54905fe86fc799b972eed5fe8c3af32f59bf7ac35d70b92240d45403ea"
	gitlabAPIScope      = "api"
)

var (
	githubOAuthScopes = []string{"repo", "read:org", "workflow"}
	gitlabOAuthScopes = []string{gitlabAPIScope}
)

// marotteApp is the grant request for Marotte's own application on family's
// public instance, and false for a family with no device grant. It is the one
// list of the families the device routes serve.
func marotteApp(family forgeapi.Family) (creds.GrantRequest, bool) {
	switch family {
	case forgeapi.FamilyGitHub:
		return creds.GrantRequest{ClientID: githubOAuthClientID, Scopes: grantScopes(family)}, true
	case forgeapi.FamilyGitLab:
		return creds.GrantRequest{ClientID: gitlabOAuthClientID, Scopes: grantScopes(family)}, true
	default:
	}
	return creds.GrantRequest{}, false
}

// grantScopes are what a device grant on family asks for, whichever
// application it signs in with.
func grantScopes(family forgeapi.Family) []string {
	if family == forgeapi.FamilyGitLab {
		return gitlabOAuthScopes
	}
	return githubOAuthScopes
}

// grants remembers, by its handle, which connection each device sign-in is for. The library polls the site and holds the
// grant itself, in memory alone: a restart ends it, and the person starts again.
type grants struct {
	of map[string]heldGrant
	mu sync.Mutex
}

type heldGrant struct {
	expires time.Time
	spec    spec
}

// grantGrace keeps an expired sign-in answerable for a while, so the page's last question reads the expiry.
const grantGrace = time.Minute

func (g *grants) add(handle string, s *spec, expires time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.of == nil {
		g.of = map[string]heldGrant{}
	}
	for id, h := range g.of {
		if time.Since(h.expires) > grantGrace {
			delete(g.of, id)
		}
	}
	g.of[handle] = heldGrant{spec: *s, expires: expires}
}

func (g *grants) lookup(handle string) (spec, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	h, ok := g.of[handle]
	return h.spec, ok
}

func (g *grants) drop(handle string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.of, handle)
}

// startGrant starts a device sign-in for s with the application req names.
func (m *Manager) startGrant(ctx context.Context, s *spec, req creds.GrantRequest) (forgewire.Device, error) {
	if _, err := m.current(s.ID); err != nil {
		return forgewire.Device{}, err
	}
	d, err := m.connector.StartDevice(ctx, caller, &forgewire.Draft{Key: s.ID, Connection: s.connection(), Reach: s.reach()}, req)
	if err == nil {
		m.grants.add(d.Handle, s, d.Expires)
	}
	return d, err
}

// pollGrant answers how far a device sign-in got, and saves the account once the person has approved it. It sends the
// site nothing before that: the library asks at the site's own pace.
func (m *Manager) pollGrant(base context.Context, deadline time.Time, handle string) (id string, done bool, err error) {
	s, ok := m.grants.lookup(handle)
	if !ok {
		return "", false, forgewire.ErrDeviceNotFound
	}
	d, err := m.connector.ReadDevice(caller, handle)
	if err != nil {
		return "", false, err
	}
	switch d.State {
	case forgewire.DevicePolling:
		return "", false, nil
	case forgewire.DeviceSaved:
		return s.ID, true, nil
	case forgewire.DeviceEnded:
		return "", false, d.Err
	case forgewire.DeviceGranted:
	}
	// The site has spent the code, so only the deadline may give the token up, never the browser leaving.
	id, err = m.signIn(context.WithoutCancel(base), deadline, &s, forgewire.Credential{Device: handle})
	if errors.Is(err, forgewire.ErrGrantConsumed) {
		return s.ID, true, nil // two pages asked at once
	}
	return id, err == nil, err
}

// cancelGrant ends a device sign-in, one that is gone included.
func (m *Manager) cancelGrant(handle string) {
	m.grants.drop(handle)
	_ = m.connector.CancelDevice(caller, handle) // its one refusal is that there is none
}
