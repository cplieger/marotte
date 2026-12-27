package forges

import (
	"context"
	"log/slog"
	"slices"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

// connReadCacheBytes bounds each connection's forgeapi read cache at the lower
// end of the cache author's 8 to 16 MiB per connection: marotte revalidates few
// REST reads per connection (the first repository pages, the merge settings of
// opened repositories, GitLab's per-scope merge-request lists), GitHub's
// pull-request reads are GraphQL, which is never cached, and forgeapi keeps no
// entry over a quarter of the bound, far above any projected page. An eviction
// costs one full read, never a wrong answer.
const connReadCacheBytes = 8 << 20

// connectionFor is the connection spec's client and stored source are both
// built from: a source refuses a client whose destination differs, so every
// opener of spec calls this one function. The family is the user's own
// statement at connect time, so nothing is spent detecting it.
func connectionFor(spec *connectionSpec) forgeapi.Connection {
	return forgeapi.Connection{
		WebBaseURL: spec.webBase(),
		APIBaseURL: spec.APIBaseURL,
		CABytes:    []byte(spec.CAPEM),
		ClientCert: []byte(spec.ClientCertPEM),
		ClientKey:  masked.NewSecret(spec.ClientKeyPEM),
		Proxy:      spec.Proxy,
		Family:     spec.Kind.family(),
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

// personReads is how many reads a person's action makes past the mutation
// reserve beside its write: the one read-back of a merge or a check.
const personReads = 1

// personAction marks ctx as one person's request, which forgeapi passes through
// the reserve it holds every background read and write at.
func personAction(ctx context.Context) context.Context {
	return forgeapi.PersonAction(ctx, personReads)
}

// openConn builds the one client a loaded sign-in reads through, over the
// committed side of the record's stored source, and answers the source, whose
// Token is the one refresh path (check runs it under the connection's id lock).
// Open sends the family's first reads; a refusal leaves nothing to close.
func openConn(ctx context.Context, store creds.Store, spec *connectionSpec, binding uint64, cursor forgeapi.RotationCursor,
	open clientOpener, extra []forgeapi.Option,
) (*forgeapi.Client, *creds.StoredSource, error) {
	opts := slices.Concat(connOptions(spec), extra)
	conn := connectionFor(spec)
	src, err := creds.NewStoredSource(conn, store, spec.ID, binding, opts...)
	if err != nil {
		return nil, nil, err
	}
	conn.Credential = src.Committed()
	client, err := open(ctx, conn, slices.Concat(opts, []forgeapi.Option{
		forgeapi.WithRotationCursor(cursor),
		forgeapi.WithMutations(true),
		forgeapi.WithReadCache(connReadCacheBytes),
	})...)
	if err != nil {
		return nil, nil, err
	}
	return client, src, nil
}
