// Package forges integrates remote git sites (GitHub, GitLab, Gitea and Forgejo, Codeberg included). The library
// forgeapi speaks to them and renews their tokens, forgewire checks and saves an account, and the rows with the accounts
// lie in marotte.db (Part). No program of a site is run, and no other program's configuration is read.
package forges

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// record is what a connection is and how it stands, all that its row says beside its secrets.
type record struct {
	ID             string `json:"id"`
	Kind           Kind   `json:"kind"`
	Host           string `json:"host"`
	WebBaseURL     string `json:"web_base_url,omitempty"`
	APIBaseURL     string `json:"api_base_url,omitempty"`
	CAPEM          string `json:"ca_pem,omitempty"`
	ClientCertPEM  string `json:"client_cert_pem,omitempty"`
	Proxy          string `json:"proxy,omitempty"`
	RotationCursor string `json:"rotation_cursor,omitempty"`
	// SignIn is minted at each sign-in and names the account every cache entry is read through.
	SignIn string `json:"sign_in"`
	Login  string `json:"login"`
	Email  string `json:"email,omitempty"`
	// Standing is what is left of a check's verdict after a restart.
	Standing standing `json:"standing,omitempty"`
	// OwnerScopes are the owners a present cycle reads beside the connection's own pull requests.
	OwnerScopes      []string `json:"owner_scopes,omitempty"`
	PrivateAddresses bool     `json:"private_addresses,omitempty"`
	PlaintextHTTP    bool     `json:"plaintext_http,omitempty"`
}

// standing is the saved half of a status, a vocabulary of its own rather than a forgeapi code: forgeapi answers a plain
// 401 with KindUnauthorized and an empty code, so a code could not say the commonest refusal.
type standing string

const (
	standingUsable    standing = ""
	standingRefused   standing = "refused"   // the site refused the account, not the token: a Check revives it once fixed there
	standingReconnect standing = "reconnect" // the token is dead: only a new sign-in revives it
)

// spec is a connection somebody signs in: its record and the one secret beside its credential.
type spec struct {
	record
	clientKey masked.Secret
}

// webBase is the site's web base URL, https on the host when the record names none.
func (r *record) webBase() string { return cmp.Or(r.WebBaseURL, "https://"+r.Host) }

func (s *spec) connection() forgeapi.Connection {
	return forgeapi.Connection{
		WebBaseURL: s.webBase(),
		APIBaseURL: s.APIBaseURL,
		CABytes:    []byte(s.CAPEM),
		ClientCert: []byte(s.ClientCertPEM),
		ClientKey:  s.clientKey,
		Proxy:      s.Proxy,
		Family:     s.Kind.family(),
	}
}

func (r *record) reach() forgewire.Reach {
	return forgewire.Reach{PrivateAddresses: r.PrivateAddresses, PlaintextHTTP: r.PlaintextHTTP}
}

// options are those of every client and source of r beside the ones all share. The source reads the policy on addresses
// from them too, or a site at home could answer its API and refuse to renew its token.
func (r *record) options() []forgeapi.Option {
	return []forgeapi.Option{
		forgeapi.WithPrivateAddresses(r.PrivateAddresses),
		forgeapi.WithPlaintextHTTP(r.PlaintextHTTP),
	}
}

// maxOwnerScopes bounds a connection's owner scopes, each one list request every present cycle. A launch value.
const maxOwnerScopes = 20

// errTooManyOwners refuses an owner list over maxOwnerScopes once deduplicated.
var errTooManyOwners = fmt.Errorf("forges: at most %d owners, each one more list request a cycle", maxOwnerScopes)

// ownerError is a refused owner by its one-based position and a reason in
// marotte's words: the owner may be a pasted credential. It unwraps to
// forgeapi's error, so the response keeps its structured code.
type ownerError struct {
	cause    error
	reason   string
	position int
}

func (e *ownerError) Error() string { return fmt.Sprintf("owners entry %d %s", e.position, e.reason) }
func (e *ownerError) Unwrap() error { return e.cause }

// refuseOwner words why ValidateOwner refused owner: GitLab's form admits a
// path, so an owner it admits was refused only for being one.
func refuseOwner(position int, owner string, cause error) error {
	reason := "is outside the owner form: segments of letters, digits, '-', '_' and '.' joined by '/', at most 255 bytes"
	if forgeapi.ValidateOwner(forgeapi.FamilyGitLab, owner) == nil {
		reason = "is not a single user or organization name"
	}
	return &ownerError{cause: cause, reason: reason, position: position}
}

// ownerScopes is owners as a connection of kind signed in as login stores them:
// each in the form WithOwner states for the family, the first spelling of an
// owner kept and later ones dropped case-insensitively, and at most
// maxOwnerScopes. Outside GitLab the owner scope already reads the login, so the
// login is dropped too.
func ownerScopes(kind Kind, login string, owners []string) ([]string, error) {
	kept, _, err := foldOwners(kind, login, owners, true)
	return kept, err
}

// ownersKept is owners less every entry ownerScopes would refuse or drop.
func ownersKept(kind Kind, login string, owners []string) []string {
	kept, refused, _ := foldOwners(kind, login, owners, false)
	if refused > 0 {
		slog.Warn("forges: some owners do not fit the account that signed in", "refused", refused, "kept", len(kept))
	}
	return kept
}

// foldOwners is the one owner rule: strict refuses the first invalid owner, or
// a list past the cap, else an invalid owner and every one past the cap is set
// aside.
func foldOwners(kind Kind, login string, owners []string, strict bool) (kept []string, refused int, err error) {
	family := kind.family()
	seen := make(map[string]bool, len(owners)+1)
	if family != forgeapi.FamilyGitLab && login != "" {
		seen[strings.ToLower(login)] = true
	}
	kept = make([]string, 0, len(owners))
	over := false
	for i, o := range owners {
		if verr := forgeapi.ValidateOwner(family, o); verr != nil {
			if strict {
				return nil, 0, refuseOwner(i+1, o, verr)
			}
			refused++
			continue
		}
		key := strings.ToLower(o)
		if seen[key] {
			continue
		}
		seen[key] = true
		if len(kept) == maxOwnerScopes {
			over = true
			refused++
			continue
		}
		kept = append(kept, o)
	}
	if strict && over {
		return nil, 0, errTooManyOwners
	}
	return kept, refused, nil
}

// Kind identifies a kind of git site.
type Kind string

// KindGitHub and the following constants define the valid Kind values.
const (
	KindGitHub   Kind = "github"
	KindGitLab   Kind = "gitlab"
	KindGitea    Kind = "gitea"    // Forgejo too
	KindCodeberg Kind = "codeberg" // a Gitea of its own host
)

// kindHost is each kind's own host, "" for one that has none. A kind is valid exactly when it stands here.
var kindHost = map[Kind]string{
	KindGitHub:   "github.com",
	KindGitLab:   "gitlab.com",
	KindCodeberg: "codeberg.org",
	KindGitea:    "",
}

func (k Kind) valid() bool {
	_, ok := kindHost[k]
	return ok
}

func (k Kind) defaultHost() string { return kindHost[k] }

// allKinds returns every supported kind in the order the page shows them.
func allKinds() []Kind {
	return []Kind{KindGitHub, KindGitLab, KindCodeberg, KindGitea}
}

func (k Kind) family() forgeapi.Family {
	switch k {
	case KindGitHub:
		return forgeapi.FamilyGitHub
	case KindGitLab:
		return forgeapi.FamilyGitLab
	case KindGitea, KindCodeberg:
		return forgeapi.FamilyGitea
	}
	return forgeapi.FamilyUnknown
}

// MakeID returns the id of the connection of a kind at a host, the kind's own host standing in for an empty one. There is
// one connection for each: git asks for an address, not for an account. The host stands in it as it is, since an id is a
// part of the routes' paths and the server refuses a path with an escape character in it; a kind has no colon.
func MakeID(kind Kind, host string) string {
	return string(kind) + ":" + cmp.Or(host, kind.defaultHost())
}

var (
	// errNotLoggedIn is a connection that is not there or serves no request.
	errNotLoggedIn = errors.New("forges: not logged in")
	// errNotSupported is something the site has no way for, so the page can hide the control instead of offering one that
	// always fails (501).
	errNotSupported = errors.New("forges: operation not supported by this forge")
)
