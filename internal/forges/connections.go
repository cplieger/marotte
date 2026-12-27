// Package forges integrates remote git forges (GitHub, GitLab, Gitea/Codeberg).
// Every connection is served by the forgeapi library: one record per
// connection in the library's sealed store, keyed by the connection's id, its
// configuration in the record's settings. No forge CLI is run, and no other
// program's configuration is read.
package forges

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// connectionSpec is what a connection is: how to reach the instance and which
// owners it reads. ID, Kind and Host are the record's key, the rest its
// settings.
type connectionSpec struct {
	ID            string `json:"-"`
	Kind          Kind   `json:"-"`
	Host          string `json:"-"`
	WebBaseURL    string `json:"web_base_url,omitempty"`
	APIBaseURL    string `json:"api_base_url,omitempty"`
	CAPEM         string `json:"ca_pem,omitempty"`
	ClientCertPEM string `json:"client_cert_pem,omitempty"`
	ClientKeyPEM  string `json:"client_key_pem,omitempty"`
	Proxy         string `json:"proxy,omitempty"`
	OAuthClientID string `json:"oauth_client_id,omitempty"`
	// OwnerScopes are the owners a present cycle reads beside the connection's
	// own pull requests.
	OwnerScopes      []string `json:"owner_scopes,omitempty"`
	PrivateAddresses bool     `json:"private_addresses,omitempty"`
	PlaintextHTTP    bool     `json:"plaintext_http,omitempty"`
}

// storedSettings is a connection's record settings: its configuration and
// marotte's own verdict on the account.
type storedSettings struct {
	Standing standing `json:"standing,omitempty"`
	connectionSpec
}

// standing is the persisted half of a status the store cannot hold, a closed
// vocabulary rather than a forgeapi code: forgeapi answers a plain 401 with
// KindUnauthorized and an empty code, so a code could not represent the
// commonest refusal.
type standing string

const (
	standingUsable    standing = ""
	standingRefused   standing = "refused"   // the forge refused the account, not the token: a Check revives it once fixed on the forge
	standingReconnect standing = "reconnect" // the forge refused the token: only a new sign-in revives it
)

// errSettingsTooLarge refuses a connection whose settings exceed what the
// store seals in one field.
var errSettingsTooLarge = errors.New("forges: the CA bundle, client certificate and client key together must fit in 64 KiB")

// settingsOf is spec and st as a record's settings.
func settingsOf(spec *connectionSpec, st standing) ([]byte, error) {
	data, err := json.Marshal(storedSettings{Standing: st, connectionSpec: *spec})
	if err != nil {
		return nil, err
	}
	if _, err := creds.NewSettings(data); err != nil {
		return nil, errSettingsTooLarge
	}
	return data, nil
}

// specOfRecord reads connection id's spec and standing from rec's settings,
// refused unless the sign-in boundary's rules admit them.
func specOfRecord(id string, rec *creds.Record) (storedSettings, error) {
	kind, host, ok := parseID(id)
	if !ok {
		return storedSettings{}, errors.New("the key is not a connection id")
	}
	var doc storedSettings
	if err := json.Unmarshal(rec.Settings.Reveal(), &doc); err != nil {
		return storedSettings{}, errors.New("its settings do not decode")
	}
	doc.ID, doc.Kind, doc.Host = id, kind, host
	if err := validSettings(&doc); err != nil {
		return storedSettings{}, err
	}
	return doc, nil
}

// maxOwnerScopes bounds a connection's owner scopes, each one list request
// every present cycle. A launch value.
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

// ownersKept is owners less every entry ownerScopes would refuse or drop, as
// written, and the one-based positions of the refused entries.
func ownersKept(kind Kind, login string, owners []string) (kept []string, refused []int) {
	kept, refused, _ = foldOwners(kind, login, owners, false)
	return kept, refused
}

// foldOwners is the one owner rule: strict refuses the first invalid owner, or
// a list past the cap, else an invalid owner and every one past the cap is set
// aside.
func foldOwners(kind Kind, login string, owners []string, strict bool) (kept []string, refused []int, err error) {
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
				return nil, nil, refuseOwner(i+1, o, verr)
			}
			refused = append(refused, i+1)
			continue
		}
		key := strings.ToLower(o)
		if seen[key] {
			continue
		}
		seen[key] = true
		if len(kept) == maxOwnerScopes {
			over = true
			refused = append(refused, i+1)
			continue
		}
		kept = append(kept, o)
	}
	if strict && over {
		return nil, nil, errTooManyOwners
	}
	return kept, refused, nil
}

// webBase is the instance's web base URL, https on the host when the spec
// names none.
func (s *connectionSpec) webBase() string {
	return cmp.Or(s.WebBaseURL, "https://"+s.Host)
}

// Kind identifies a forge backend.
type Kind string

// KindGitHub and the following constants define the valid Kind values.
const (
	KindGitHub   Kind = "github"
	KindGitLab   Kind = "gitlab"
	KindGitea    Kind = "gitea"    // also covers Codeberg (codeberg.org is a Gitea instance)
	KindCodeberg Kind = "codeberg" // synonym for KindGitea, host=codeberg.org
)

type kindMetaEntry struct {
	DefaultHost string
}

// A kind is valid exactly when it has an entry.
var kindMeta = map[Kind]kindMetaEntry{
	KindGitHub:   {DefaultHost: "github.com"},
	KindGitLab:   {DefaultHost: "gitlab.com"},
	KindCodeberg: {DefaultHost: "codeberg.org"},
	KindGitea:    {DefaultHost: ""},
}

// valid reports whether k is a known forge kind.
func (k Kind) valid() bool {
	_, ok := kindMeta[k]
	return ok
}

// defaultHost returns the canonical hostname for the kind, or "" if
// no default exists (self-hosted Gitea/Forgejo).
func (k Kind) defaultHost() string {
	return kindMeta[k].DefaultHost
}

// allKinds returns every supported forge kind. Stable ordering for
// UI rendering.
func allKinds() []Kind {
	return []Kind{KindGitHub, KindGitLab, KindCodeberg, KindGitea}
}

// errNotLoggedIn signals a forge with no usable connection.
var errNotLoggedIn = errors.New("forges: not logged in")

// errNotSupported signals the forge has no mechanism for the requested
// operation: not a failure to reach it, but an absent capability. The HTTP
// layer answers 501 so the client can hide the control instead of offering one
// that always fails.
var errNotSupported = errors.New("forges: operation not supported by this forge")

// codeberg is a Gitea instance.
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

// validSettings is the persisted half of the sign-in boundary, sharing its
// rules, so a record is admitted at boot by the rules that admitted it at
// sign-in. The owner list is judged per row at load, against the stored
// account.
func validSettings(r *storedSettings) error {
	if r.Standing != standingUsable && r.Standing != standingRefused && r.Standing != standingReconnect {
		return errors.New("the standing is unknown")
	}
	if r.WebBaseURL != "" {
		canon, err := canonicalWebBase(r.WebBaseURL, r.Host)
		if err != nil {
			return err
		}
		if canon != r.WebBaseURL {
			return errors.New("the web base URL is not in its canonical form")
		}
	}
	fields := connectionFields{WebBaseURL: r.WebBaseURL, APIBaseURL: r.APIBaseURL, Proxy: r.Proxy}
	if _, err := fields.record(r.Kind, r.Host); err != nil {
		return fmt.Errorf("its settings are refused: %w", err)
	}
	return nil
}
