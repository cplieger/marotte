package forges

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitea"
	"github.com/cplieger/forgeapi/v3/github"
	"github.com/cplieger/forgeapi/v3/gitlab"
	"github.com/cplieger/go/core/masked"
)

// connReadCacheBytes bounds each connection's forgeapi read cache at the lower
// end of the cache author's 8 to 16 MiB per connection: marotte revalidates few
// REST reads per connection (the first repository pages, the merge settings of
// opened repositories, GitLab's per-scope merge-request lists), GitHub's
// pull-request reads are GraphQL, which is never cached, and forgeapi keeps no
// entry over a quarter of the bound, far above any projected page. An eviction
// costs one full read, never a wrong answer.
const connReadCacheBytes = 8 << 20

func connectionFor(spec *connectionSpec) forgeapi.Connection {
	return forgeapi.Connection{
		WebBaseURL: spec.webBase(),
		APIBaseURL: spec.APIBaseURL,
		CABytes:    []byte(spec.CAPEM),
		ClientCert: []byte(spec.ClientCertPEM),
		ClientKey:  masked.NewSecret(spec.ClientKeyPEM),
		Proxy:      spec.Proxy,
	}
}

// connOptions is the option set every forgeapi entry that opens an endpoint for
// spec takes. The credential source and the device grant read the address
// policy from their own options, so a set given to the client alone would let a
// private-range instance answer its API and refuse its refresh.
func connOptions(spec *connectionSpec) []forgeapi.Option {
	return []forgeapi.Option{
		forgeapi.WithLogger(slog.Default().With("component", "forges")),
		forgeapi.WithPrivateAddresses(spec.PrivateAddresses),
		forgeapi.WithPlaintextHTTP(spec.PlaintextHTTP),
	}
}

// The kind is the user's own statement at connect time, so nothing is spent detecting it.
func newFamilyClient(spec *connectionSpec, opts []forgeapi.Option) (forgeapi.Core, error) {
	conn := connectionFor(spec)
	switch spec.Kind.family() {
	case forgeapi.FamilyGitHub:
		return asCore(github.New(conn, opts...))
	case forgeapi.FamilyGitLab:
		return asCore(gitlab.New(conn, opts...))
	case forgeapi.FamilyGitea:
		return asCore(gitea.New(conn, opts...))
	default:
	}
	return nil, fmt.Errorf("forges: kind %q has no forgeapi family", spec.Kind)
}

// asCore keeps a failed constructor's nil pointer from becoming a non-nil Core.
func asCore[T forgeapi.Core](c T, err error) (forgeapi.Core, error) {
	if err != nil {
		return nil, err
	}
	return c, nil
}

type staticSource struct{ token masked.Secret }

func (s staticSource) Token(context.Context) (string, error) { return s.token.Reveal(), nil }
func (staticSource) Kind() forgeapi.CredKind                 { return forgeapi.CredKindStaticPAT }
func (staticSource) State() forgeapi.CredState               { return forgeapi.CredValid }

// storedToken is the credential source every reader's client reads through: the
// active slot's stored token, never refreshed, so every refresh runs in check
// under the connection's id lock. State and Kind are the refreshing source's,
// which read without sending.
type storedToken struct {
	src *creds.StoredSource
}

var _ forgeapi.CredentialSource = storedToken{}

func (t storedToken) Token(context.Context) (string, error) {
	token, state, err := t.src.StoredToken()
	switch {
	case err == nil:
		return token.Reveal(), nil
	case state == forgeapi.CredReconnectRequired:
		return "", &forgeapi.Error{Kind: forgeapi.KindUnauthorized, Code: forgeapi.CodeReconnectRequired, Message: reconnectReason}
	case state == forgeapi.CredUnknown:
		return "", &forgeapi.Error{
			Kind: forgeapi.KindTransient, Retryable: true,
			Message: "the credential store could not be read",
		}
	}
	// Source.StoredToken owns which tokens are handed over, a held rotated pair's
	// included; a token it refuses here waits for the check's src.Token.
	return "", &forgeapi.Error{
		Kind: forgeapi.KindTransient, Retryable: true,
		Message: "the token expired; it is renewed on the next check",
	}
}

func (t storedToken) Kind() forgeapi.CredKind   { return t.src.Kind() }
func (t storedToken) State() forgeapi.CredState { return t.src.State() }

// openConn builds the one client a loaded sign-in reads through, with its
// refreshing source and the stored-token source it reads by. Construction
// sends nothing; either constructor's refusal leaves nothing to close.
func openConn(store creds.Store, spec *connectionSpec, newCore coreFactory, extra []forgeapi.Option,
) (core forgeapi.Core, src *creds.StoredSource, cred storedToken, err error) {
	key := slotKey(spec.ID, spec.Slot)
	opts := slices.Concat(connOptions(spec), extra)
	src, err = creds.NewStoredSource(store, key, connectionFor(spec), opts...)
	if err != nil {
		return nil, nil, storedToken{}, err
	}
	cred = storedToken{src: src}
	core, err = newCore(spec, slices.Concat(opts, []forgeapi.Option{
		forgeapi.WithCredentialSource(cred),
		forgeapi.WithRotationCursor(forgeapi.RotationCursor(spec.RotationCursor)),
		forgeapi.WithMutations(true),
		forgeapi.WithReadCache(connReadCacheBytes),
	}))
	if err != nil {
		return nil, nil, storedToken{}, err
	}
	return core, src, cred, nil
}

// verifier is a throwaway client for spec holding token in memory, for the
// identity read a sign-in makes before anything is stored. The caller closes it.
func verifier(m *Manager, spec *connectionSpec, token masked.Secret) (forgeapi.Core, error) {
	return m.newCore(spec, slices.Concat(connOptions(spec), m.extraOpts, []forgeapi.Option{
		forgeapi.WithCredentialSource(staticSource{token}),
		forgeapi.WithReadCache(0),
	}))
}
