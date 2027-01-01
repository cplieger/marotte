package server

import (
	"context"
	"net/http"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
)

// The interfaces below are declared at their consumer, each naming only the methods this
// package invokes. Unexported unless the composition root has to name one.

// routeHandler is a component that wires its own routes under a sub-tree of /api/*. This
// package, the router, is its only consumer.
type routeHandler interface {
	RegisterRoutes(mux *http.ServeMux)
}

type gitHandler interface {
	routeHandler
	// Shutdown ends the actions that run on without their request and waits for them, bounded by ctx.
	Shutdown(ctx context.Context) error
}

type chatEngine interface {
	routeHandler

	// Broadcast fans one event out to every connected SSE client.
	Broadcast(ctx context.Context, evt marotte.ServerEvent)
	// Shutdown drains in-flight prompts and stops the agent engine, bounded by ctx,
	// and reports which wait ran out of budget.
	Shutdown(ctx context.Context) error
	// Epoch is the SSE hub's current epoch, stamped on the tabs envelope.
	Epoch() string
	// ReconcileSessionSettings carries a write to open chats: it reopens them when a setting a
	// session reads only at open moved, and pushes the engine each live setting it has not
	// confirmed. Call it once the write has landed.
	ReconcileSessionSettings(ctx context.Context)
	// SettingsWritten is the one after-write rule for a config.json write: keys are the keys it
	// changed, nil when any may have. Call it once the write has landed.
	SettingsWritten(ctx context.Context, keys []string)
	// SecurityProfileChoice is the Settings profile a new chat is pinned to, and whether one is saved.
	SecurityProfileChoice(ctx context.Context) (id string, saved bool)
}

// governanceLocks is the administrator's lock map as this package reads it, to
// refuse a write to a locked kiro-cli setting. *agent.Settings satisfies it.
type governanceLocks interface {
	GovernanceLocks() map[string]marotte.GovernanceLock
}

// kiroDefaultsReader answers what kiro-cli resolves each unset three-state setting to, keyed by
// the marotte setting key, its hooks.showStatus, its saved effort level per model, its fallback per model, the
// account's model picker lists (nil while KAS does not hold them) and its device Memory choice (nil until the engine
// reported a view). *agent.Settings satisfies it.
type kiroDefaultsReader interface {
	KiroDefaults() map[string]marotte.KiroDefault
	HookStatusShown() bool
	EffortDefaults() map[string]string
	ModelFallbacks() []marotte.ModelFallback
	ModelPicker() *marotte.ModelPicker
	DeviceMemory() *marotte.DeviceMemory
}

// defaultModelSource answers what a chat.defaultModel write is checked against. *agent.Runtime satisfies it.
type defaultModelSource interface {
	// DefaultModel is the model a new chat opens on ("" for Kiro's own default) and the workspace file pinning it,
	// relative to the workspace; file is "" when the workspace pins none.
	DefaultModel() (model, file string)
	// ServedModelIDs is every model id the account is advertised, hidden ones included, as the session door judges
	// a saved model; false when no list is known within the door's short wait.
	ServedModelIDs(ctx context.Context) ([]string, bool)
}

// SteeringGenerator generates steering files for kiro-cli. *steering.Generator satisfies it.
// Exported because the composition root names it in server.WithSteering.
type SteeringGenerator interface {
	CustomPath() string
	// BotGuide is what an agent of chatID reads before it sets up a Bot.
	BotGuide(ctx context.Context, chatID marotte.ChatID) string
}

// AccountUsageProvider fetches account usage (plan, credits, quota) via KAS's
// _kiro/account/getUsage for GET /api/account/usage. Exported for server.WithAccountUsage.
type AccountUsageProvider interface {
	AccountUsage(ctx context.Context) (*marotte.AccountUsage, error)
	// UsageAccount names the account a reading taken now describes; ok is false when no reading describes the
	// signed-in account.
	UsageAccount() (key uint64, ok bool)
}

// policyProvider READS kiro-cli's native Cedar policy, backing GET /api/permissions,
// POST /api/permissions/explain and the profile view's saved grants. Read-only: policy/check is
// never called (it can raise a consent prompt), and the rule writer is a file write KAS hot-reloads.
type policyProvider interface {
	PolicyList(ctx context.Context, scope string) ([]marotte.PolicyRule, error)
	// PolicyListing is PolicyList plus the rules KAS reported skipping at the same pass's door.
	PolicyListing(ctx context.Context, scope string) ([]marotte.PolicyRule, []marotte.PolicyErrorItem, error)
	PolicyExplain(ctx context.Context, req marotte.PolicyExplainRequest) (*marotte.PolicyExplainResult, error)
	// PresetStores is the sessionless read of which permission files a chat session reads and the presets each
	// applies.
	PresetStores(ctx context.Context) ([]policyfile.PresetStore, error)
}

// Separate from the read-only policyProvider because it mutates process state: it recycles the
// sessions whose presets a persisted change invalidated and tells every client.
type policyReloader interface {
	SecurityProfileChanged(ctx context.Context)
}
