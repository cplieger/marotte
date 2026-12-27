package forges

import (
	"sync"
	"time"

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

// deviceSweepGrace keeps a sign-in's connection past its grant's expiry as
// long as connect keeps its handle, so a last poll reads the expiry rather than
// an unknown handle.
const deviceSweepGrace = time.Minute

// deviceSignIns is the connection each device sign-in in progress saves, by
// the handle connect answered; connect holds the grant and polls it.
type deviceSignIns struct {
	held map[string]heldDevice
	now  func() time.Time
	mu   sync.Mutex
}

type heldDevice struct {
	expires time.Time
	spec    connectionSpec
}

func newDeviceSignIns() *deviceSignIns {
	return &deviceSignIns{held: map[string]heldDevice{}, now: time.Now}
}

// add holds spec under handle until its grant expires, dropping every
// sign-in past its own expiry and grace.
func (d *deviceSignIns) add(handle string, spec *connectionSpec, expires time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	for h := range d.held {
		if !now.Before(d.held[h].expires.Add(deviceSweepGrace)) {
			delete(d.held, h)
		}
	}
	d.held[handle] = heldDevice{spec: *spec, expires: expires}
}

func (d *deviceSignIns) get(handle string) (connectionSpec, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	held, ok := d.held[handle]
	return held.spec, ok
}

func (d *deviceSignIns) forget(handle string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.held, handle)
}
