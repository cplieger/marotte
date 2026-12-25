package agent

import (
	"context"

	"github.com/cplieger/marotte/internal/runlease"
)

// grantLease leases workflowID as o with no keep facts.
func (rs *Runs) grantLease(ctx context.Context, workflowID, recipe string, o launchOrigin, host *runlease.HostSecurity) {
	rs.grantKeeping(ctx, workflowID, recipe, &o, host, &leaseKeep{})
}
