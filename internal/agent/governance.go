package agent

// Account and workspace governance: the account profile, the organization's MCP registry, the
// administrator's rules and kiro-cli's telemetry opt-out variable compose into
// GovernanceStatePayload.Locks. KAS enforces mcpEnabled, webToolsEnabled, usageAnalytics and
// codeReferenceTracker; autonomousAgents, promptLogging and contentCollection it only reports, so any
// lock on those is marotte's own.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// governanceWarmTimeout bounds the cold GET /api/governance: an observer pass's door plus the first push. A var so
// the package's cold-governance tests, whose fake engine pushes no profile, do not wait it out.
var governanceWarmTimeout = 12 * time.Second

// warm closes once, on the first profile.
type governanceCache struct {
	profile  *marotte.GovernanceStatePayload
	registry *marotte.GovernanceMCPRegistry
	snapshot *marotte.GovernanceStatePayload
	warm     chan struct{}
	// telemetryOffVar is the kiro-cli telemetry opt-out variable set in marotte's environment, "" for none.
	telemetryOffVar string
	admin           adminPolicy
	// adminFailed overrides admin with failClosedPolicy while the managed file fails to load; only a policy reload clears it.
	adminFailed bool
	// adminKnown is false until the administrator rules were read or failed closed; Powers' MCP servers stay suppressed until then.
	adminKnown bool
	// sandboxUnavailable is the last status reading unavailable about a lane's own session that marotte's session/new
	// minted or forked from one it minted (onSandboxStatus). Such a session carries no pin, so it means a requirement
	// binds the process and no sandbox runs; a resumed session's status is dropped.
	sandboxUnavailable bool
	// policyInForce is the last profile's policyState reading in-force.
	policyInForce bool
	mu            sync.RWMutex
	once          sync.Once
}

func newGovernanceCache() *governanceCache {
	return &governanceCache{warm: make(chan struct{})}
}

// governanceChange is one recomposition: the snapshot, the locks it replaced, and whether clients see a change.
type governanceChange struct {
	prevLocks map[string]marotte.GovernanceLock
	next      marotte.GovernanceStatePayload
	changed   bool
	// adminResolved is the first update that made the administrator rules known.
	adminResolved bool
}

// update applies one source change under the lock and recomposes.
func (c *governanceCache) update(apply func()) *governanceChange {
	c.mu.Lock()
	defer c.mu.Unlock()
	wasKnown := c.adminKnown
	apply()
	var prev marotte.GovernanceStatePayload
	if c.snapshot != nil {
		prev = *c.snapshot
	}
	next := c.composeLocked()
	c.snapshot = &next
	return &governanceChange{
		next: next, prevLocks: prev.Locks, changed: !reflect.DeepEqual(prev, next),
		adminResolved: !wasKnown && c.adminKnown,
	}
}

func (c *governanceCache) composeLocked() marotte.GovernanceStatePayload {
	var out marotte.GovernanceStatePayload
	if c.profile != nil {
		out = *c.profile
	}
	admin := c.admin
	if c.adminFailed {
		admin = failClosedPolicy()
	}
	out.Locks = composeLocks(c.profile, admin, c.telemetryOffVar)
	out.MCPRegistry = c.registry
	out.AdminRestricted = admin.any
	out.SandboxBlock = sandboxBlock(c.sandboxUnavailable, c.policyInForce)
	return out
}

// sandboxBlock names why KAS refuses commands while its sandbox is unavailable: the organization's own requirement
// when its policy is in force, else kiro-cli's fail-closed requirement while the policy is unread or undecided.
func sandboxBlock(unavailable, policyInForce bool) string {
	switch {
	case !unavailable:
		return ""
	case policyInForce:
		return marotte.SandboxBlockOrganization
	default:
		return marotte.SandboxBlockUnreadable
	}
}

// setProfile leaves warm open: the caller closes it with markWarm once the work the profile starts is in flight.
func (c *governanceCache) setProfile(p marotte.GovernanceStatePayload, policyInForce bool) *governanceChange {
	p.Locks, p.MCPRegistry, p.AdminRestricted = nil, nil, false
	return c.update(func() { c.profile, c.policyInForce = &p, policyInForce })
}

// setGatewayKey records a key kiro-cli stored (or removed) for url, as its key file now reads, so Settings shows it
// with no session open to carry kiro-cli's own push.
func (c *governanceCache) setGatewayKey(url string, stored bool) *governanceChange {
	return c.update(func() {
		if c.profile == nil || c.profile.Gateway == nil || c.profile.Gateway.URL != url {
			return
		}
		g := *c.profile.Gateway
		g.KeyStored, g.KeyUpdatedBy, g.KeyUpdatedAt = stored, "", ""
		if stored {
			g.KeyUpdatedBy, g.KeyUpdatedAt = "user", time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		}
		p := *c.profile
		p.Gateway = &g
		c.profile = &p
	})
}

func (c *governanceCache) markWarm() {
	c.once.Do(func() { close(c.warm) })
}

func (c *governanceCache) setRegistry(r *marotte.GovernanceMCPRegistry) *governanceChange {
	return c.update(func() { c.registry = r })
}

func (c *governanceCache) setSandboxUnavailable(unavailable bool) *governanceChange {
	return c.update(func() { c.sandboxUnavailable = unavailable })
}

func (c *governanceCache) setAdmin(a adminPolicy) *governanceChange {
	return c.update(func() { c.admin, c.adminKnown = a, true })
}

// setTelemetryOffVar publishes nothing: it runs as a Runtime option, before anything subscribes.
func (c *governanceCache) setTelemetryOffVar(name string) {
	c.update(func() { c.telemetryOffVar = name })
}

func (c *governanceCache) setAdminFailed(failed bool) *governanceChange {
	return c.update(func() {
		c.adminFailed = failed
		c.adminKnown = c.adminKnown || failed
	})
}

func (c *governanceCache) adminPolicyKnown() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.adminKnown
}

// Ok is false until the first profile arrived.
func (c *governanceCache) get() (marotte.GovernanceStatePayload, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.profile == nil || c.snapshot == nil {
		return marotte.GovernanceStatePayload{}, false
	}
	return *c.snapshot, true
}

// peek answers the composed payload, Known false before the first profile; a cold payload still carries the administrator's locks.
func (c *governanceCache) peek() marotte.GovernanceStatePayload {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.snapshot == nil {
		return marotte.GovernanceStatePayload{}
	}
	return *c.snapshot
}

// locks answers the lock map in force, warm or cold.
func (c *governanceCache) locks() map[string]marotte.GovernanceLock {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.snapshot == nil {
		return nil
	}
	return c.snapshot.Locks
}

// SetGovernance caches the account profile, with no organization policy in force. Satisfies
// translate.governanceAccess.
func (st *Settings) SetGovernance(ctx context.Context, p marotte.GovernanceStatePayload) {
	st.setProfile(ctx, p, false)
	st.governance.markWarm()
}

// setProfile caches and publishes a governance profile kiro-cli sent. A key it shows moved for the same gateway is
// the gateway key remedy's success: a key write whose reply never came, or one another kiro-cli client made.
func (st *Settings) setProfile(
	ctx context.Context, p marotte.GovernanceStatePayload, policyInForce bool,
) *governanceChange {
	prev := st.governance.peek().Gateway
	ch := st.governance.setProfile(p, policyInForce)
	st.publishGovernance(ctx, ch)
	if gatewayKeyMoved(prev, ch.next.Gateway) && st.onGatewayKeyChanged != nil && st.lifecycle != nil {
		// Off the caller's goroutine, as publishGovernance's lock hook: a chat's forward loop may be the caller.
		st.lifecycle.goUnlessDraining(st.onGatewayKeyChanged)
	}
	return ch
}

// setMCPRegistry caches the organization's MCP registry.
func (st *Settings) setMCPRegistry(ctx context.Context, r *marotte.GovernanceMCPRegistry) {
	st.publishGovernance(ctx, st.governance.setRegistry(r))
}

// setSandboxStatus records whether KAS reports the process's command sandbox unavailable.
func (st *Settings) setSandboxStatus(unavailable bool) {
	st.publishGovernance(st.lifecycle.shutdownCtx, st.governance.setSandboxUnavailable(unavailable))
}

// PolicyChanged re-reads the administrator rules after a policy notification. A fatal
// administration error fails every lock closed until a clean reload. Satisfies translate.governanceAccess.
func (st *Settings) PolicyChanged(ctx context.Context, errs []marotte.PolicyErrorItem, reloaded bool) {
	if failed := hasFatalAdminError(errs); failed || reloaded {
		st.publishGovernance(ctx, st.governance.setAdminFailed(failed))
	}
	st.refreshAdminPolicy()
}

// GovernanceLocks answers the lock map in force.
func (st *Settings) GovernanceLocks() map[string]marotte.GovernanceLock {
	return st.governance.locks()
}

// adminPolicyKnown reports whether the administrator rules were read or failed closed.
func (st *Settings) adminPolicyKnown() bool {
	return st.governance.adminPolicyKnown()
}

// publishGovernance broadcasts a changed snapshot and runs the lock hook when the locks moved.
func (st *Settings) publishGovernance(ctx context.Context, ch *governanceChange) {
	// Before the changed check: rules that lock nothing leave the snapshot unchanged.
	if ch.adminResolved && st.onAdminResolved != nil {
		st.onAdminResolved()
	}
	if !ch.changed {
		return
	}
	if st.broadcast != nil {
		st.broadcast(ctx, marotte.NewEvent(marotte.EventGovernanceState, "", ch.next))
	}
	if st.onLocksChanged == nil || locksEqual(ch.prevLocks, ch.next.Locks) || st.lifecycle == nil {
		return
	}
	// Off the caller's goroutine: a chat's forward loop may be the caller, and the hook calls that chat's bridge.
	st.lifecycle.goUnlessDraining(func() { st.onLocksChanged(st.lifecycle.shutdownCtx) })
}

// applyGovernance captures a session's governance profile, which KAS sends at every session door, and re-reads the
// administrator rules when it moved: KAS does not watch the managed file. A repeat copy re-reads nothing, so the
// observer pass that reads the rules cannot trigger another.
func (st *Settings) applyGovernance(raw json.RawMessage) {
	payload, policyInForce, ok := translate.DecodeGovernanceState(raw)
	if !ok {
		return
	}
	ch := st.setProfile(st.lifecycle.shutdownCtx, payload, policyInForce)
	if ch.changed {
		st.refreshAdminPolicy()
	}
	// Last: whoever waits on warm then finds the lock hook and the rule read started above already on inflight.
	st.governance.markWarm()
}

// gatewayKeyMoved reports a key stored, replaced or removed for the same gateway.
func gatewayKeyMoved(prev, next *marotte.GovernanceGateway) bool {
	return prev != nil && next != nil && prev.URL == next.URL &&
		(prev.KeyStored != next.KeyStored || prev.KeyUpdatedAt != next.KeyUpdatedAt)
}

// adminRefresh coalesces administrator-rule reads: one in flight, at most one queued.
type adminRefresh struct {
	mu      sync.Mutex
	running bool
	again   bool
}

// refreshAdminPolicy schedules an administrator-rule read off the caller's goroutine: a session's forward loop is a
// caller, and the read's observer pass must not wait on that loop.
func (st *Settings) refreshAdminPolicy() {
	if st.observe == nil || st.lifecycle == nil {
		return
	}
	st.adminRefresh.mu.Lock()
	if st.adminRefresh.running {
		st.adminRefresh.again = true
		st.adminRefresh.mu.Unlock()
		return
	}
	st.adminRefresh.running = true
	st.adminRefresh.mu.Unlock()
	if !st.lifecycle.goUnlessDraining(st.runAdminRefresh) {
		st.adminRefresh.mu.Lock()
		st.adminRefresh.running = false
		st.adminRefresh.mu.Unlock()
	}
}

func (st *Settings) runAdminRefresh() {
	ctx := st.lifecycle.shutdownCtx
	for {
		rules, err := st.PolicyList(ctx, "administration")
		if err != nil {
			slog.Warn("governance: reading the administrator rules failed; the previous locks stand", "error", err)
		} else {
			st.publishGovernance(ctx, st.governance.setAdmin(reduceAdminRules(rules)))
		}
		st.adminRefresh.mu.Lock()
		if !st.adminRefresh.again || ctx.Err() != nil {
			st.adminRefresh.running = false
			st.adminRefresh.mu.Unlock()
			return
		}
		st.adminRefresh.again = false
		st.adminRefresh.mu.Unlock()
	}
}

// governanceState returns the cached state, opening an observer pass and waiting up to governanceWarmTimeout when
// cold: KAS sends the profile only at a session door. A failed warm returns Known=false so clients stay permissive.
func (st *Settings) governanceState(ctx context.Context) marotte.GovernanceStatePayload {
	if p, ok := st.governance.get(); ok {
		return p
	}
	warmCtx, cancel := context.WithTimeout(ctx, governanceWarmTimeout)
	defer cancel()
	if err := st.warmGovernance(warmCtx); err != nil {
		slog.Warn("governance: the observer pass that reads it failed", "error", err)
		return st.governance.peek()
	}
	return st.governance.peek()
}

// warmGovernance holds an observer pass open until the governance profile arrived or ctx ends.
func (st *Settings) warmGovernance(ctx context.Context) error {
	if st.observe == nil {
		return errors.New("no engine")
	}
	return st.observe(ctx, func(ctx context.Context, _ engineSession) error {
		select {
		case <-st.governance.warm:
		case <-ctx.Done():
		}
		return nil
	})
}

func (st *Settings) handleGovernance(w http.ResponseWriter, r *http.Request) {
	httpserver.WriteJSON(w, st.governanceState(r.Context()))
}

func (st *Settings) registerGovernanceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/governance", st.handleGovernance)
	mux.HandleFunc("PUT /api/governance/gateway-key", st.handleGatewayKey)
	mux.HandleFunc("DELETE /api/governance/gateway-key", st.handleGatewayKey)
}
