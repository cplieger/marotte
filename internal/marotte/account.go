package marotte

// Account-level usage (quota and credits) from KAS's _kiro/account/getUsage, served at GET
// /api/account/usage for the sidebar footer; distinct from a chat's context ring. Fields mirror
// getUsage's `data`, snake_cased; parsing is agent/account_usage.go's.

// AccountUsage is the account/subscription usage snapshot for the
// signed-in identity.
type AccountUsage struct {
	// PlanName is the subscription title (e.g. "KIRO POWER").
	PlanName string `json:"plan_name,omitempty"`
	// BillingCycleReset is the YYYY-MM-DD reset date, or "" when unknown.
	BillingCycleReset string `json:"billing_cycle_reset,omitempty"`
	// FetchedAt is the RFC3339 timestamp of the fetch that produced this
	// snapshot, so the client can show freshness.
	FetchedAt string `json:"fetched_at,omitempty"`
	// Note carries a human-readable status for degraded states (e.g. an
	// admin-managed plan that returns no breakdowns).
	Note string `json:"note,omitempty"`
	// Breakdowns is the per-resource usage list (typically a single
	// CREDIT entry).
	Breakdowns []AccountUsageBreakdown `json:"breakdowns"`
	// Extras are the credits the account has beside the plan's.
	Extras []AccountExtra `json:"extras,omitempty"`
	// IsEnterprise reports whether the plan is an enterprise/managed plan.
	IsEnterprise bool `json:"is_enterprise,omitempty"`
	// OveragesEnabled reports whether overage billing is enabled. NEVER `omitempty`: the client
	// displays it, and an omitted false is indistinguishable from absent; without the tag wiregen
	// emits a required field.
	OveragesEnabled bool `json:"overages_enabled"`
	// NoOverages: the plan cannot have any.
	NoOverages bool `json:"no_overages,omitempty"`
	// Stale is true when this snapshot was served from the last-known
	// cache because a fresh fetch failed (the engine not running, rate limit).
	Stale bool `json:"stale,omitempty"`
}

// AccountUsageBreakdown is one resource line of an AccountUsage (e.g.
// credits). Used/Limit are precision floats as reported by KAS.
type AccountUsageBreakdown struct {
	// ResourceType is the KAS resource key (e.g. "CREDIT").
	ResourceType string `json:"resource_type,omitempty"`
	// DisplayName is the human label (e.g. "Credits").
	DisplayName string `json:"display_name,omitempty"`
	// Currency is the ISO currency for monetary fields (e.g. "USD").
	Currency string `json:"currency,omitempty"`
	// Used is the amount consumed this cycle.
	Used float64 `json:"used"`
	// Limit is the plan allowance; meaningful only when HasLimit is true.
	Limit float64 `json:"limit"`
	// CurrentOverages is the amount consumed beyond Limit.
	CurrentOverages float64 `json:"current_overages,omitempty"`
	// OverageCharges is the monetary overage charge in Currency.
	OverageCharges float64 `json:"overage_charges,omitempty"`
	// Percentage is floor(Used/Limit*100); can exceed 100 on overage.
	Percentage int `json:"percentage"`
	// HasLimit reports whether Limit is a real cap (false = unlimited).
	HasLimit bool `json:"has_limit,omitempty"`
}

// AccountExtra is one grant of credits beside the plan's.
type AccountExtra struct {
	// Name is what Kiro calls a bonus, "" for a bought pack.
	Name string `json:"name,omitempty"`
	// Ends is when it expires, in Kiro's words, "" for never.
	Ends  string  `json:"ends,omitempty"`
	Used  float64 `json:"used"`
	Total float64 `json:"total"`
	// Ended: Kiro still lists it, and none of it can be used.
	Ended bool `json:"ended,omitempty"`
}
