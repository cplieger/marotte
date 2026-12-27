package forges

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"

	"github.com/cplieger/forgeapi/connect"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// ownerCaller is every request's caller: marotte has one owner, and the
// owner-only routes stay behind marotte's own gate.
var ownerCaller = connect.Caller{Principal: "owner"}

// addressPolicy is a connection's private-address and plaintext options.
type addressPolicy struct{ private, plaintext bool }

func policyOf(spec *connectionSpec) addressPolicy {
	return addressPolicy{private: spec.PrivateAddresses, plaintext: spec.PlaintextHTTP}
}

// connectors are the connect Connectors over one store, one per address
// policy: connect fixes its client options per Connector, and both options are
// part of a stored credential's destination (forgeapi v3.0.0-dev.67
// destination.go, Destination).
type connectors struct {
	byPolicy map[addressPolicy]*connect.Connector
}

// newConnectors builds the Connectors over store, each write committed under
// persist so a store write never interleaves with a Load's rebuild.
func newConnectors(store creds.Store, persist *sync.Mutex, extra []forgeapi.Option) (*connectors, error) {
	commit := func(ctx context.Context, fn func(context.Context) error) error {
		persist.Lock()
		defer persist.Unlock()
		return fn(ctx)
	}
	cs := &connectors{byPolicy: make(map[addressPolicy]*connect.Connector, 4)}
	for _, p := range []addressPolicy{{}, {private: true}, {plaintext: true}, {private: true, plaintext: true}} {
		spec := connectionSpec{PrivateAddresses: p.private, PlaintextHTTP: p.plaintext}
		c, err := connect.New(connect.Config{
			Store: store, Commit: commit, Connection: recordConnection,
			ClientOptions: slices.Concat(connOptions(&spec), extra),
			Logger:        slog.Default().With("component", "forges"),
		})
		if err != nil {
			cs.close()
			return nil, err
		}
		cs.byPolicy[p] = c
	}
	return cs, nil
}

// of is the Connector spec's sign-ins go through.
func (cs *connectors) of(spec *connectionSpec) *connect.Connector {
	return cs.byPolicy[policyOf(spec)]
}

// close ends every device sign-in each Connector holds.
func (cs *connectors) close() {
	for _, c := range cs.byPolicy {
		c.Close()
	}
}

// recordConnection is the connection a removed record was saved for, rebuilt
// from its settings so its token is revoked where it was used.
func recordConnection(_ context.Context, rec *creds.Record) (forgeapi.Connection, error) {
	var spec connectionSpec
	if err := json.Unmarshal(rec.Settings.Reveal(), &spec); err != nil {
		return forgeapi.Connection{}, errors.New("forges: the removed record's settings do not decode")
	}
	spec.WebBaseURL = rec.WebBaseURL
	conn := connectionFor(&spec)
	conn.Family = rec.Family
	return conn, nil
}
