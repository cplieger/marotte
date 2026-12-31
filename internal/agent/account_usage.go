package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// accountUsageCallTimeout bounds one _kiro/account/getUsage round-trip so a wedged RPC cannot pin its caller.
const accountUsageCallTimeout = 45 * time.Second

// AccountUsage fetches account usage with an engine call, so it works with no chat open. Uncached: the HTTP layer
// caches, keyed on UsageAccount.
func (rt *Runtime) AccountUsage(ctx context.Context) (*marotte.AccountUsage, error) {
	cctx, cancel := context.WithTimeout(ctx, accountUsageCallTimeout)
	defer cancel()
	raw, err := rt.engine.accountUsageRaw(cctx)
	if err != nil {
		return nil, err
	}
	return parseAccountUsage(raw)
}

// UsageAccount names the account an AccountUsage reading taken now describes; ok is false when no reading describes
// the signed-in account (signed out, or the engine still holds another account's credential).
func (rt *Runtime) UsageAccount() (key uint64, ok bool) { return rt.signin.readingAccount() }

// kasUsageUnknown is what KAS's transformUsageLimits sends as planName without a subscriptionTitle and as
// billingCycleReset without a nextDateReset; marotte.AccountUsage spells unknown "".
const kasUsageUnknown = "Unknown"

// kasUsageResult mirrors the KAS _kiro/account/getUsage reply ({success, message, data}).
type kasUsageResult struct {
	Data    *kasUsageData `json:"data"`
	Message string        `json:"message"`
	Success bool          `json:"success"`
}

type kasUsageData struct {
	PlanName          string              `json:"planName"`
	BillingCycleReset string              `json:"billingCycleReset"`
	UsageBreakdowns   []kasUsageBreakdown `json:"usageBreakdowns"`
	BonusCredits      []kasBonusCredits   `json:"bonusCredits"`
	AddOnCredits      []kasAddOnCredits   `json:"addOnCredits"`
	// OverageCapable is nil where KAS does not say it.
	OverageCapable  *bool `json:"overageCapable"`
	IsEnterprise    bool  `json:"isEnterprise"`
	OveragesEnabled bool  `json:"overagesEnabled"`
}

type kasUsageBreakdown struct {
	ResourceType    string  `json:"resourceType"`
	DisplayName     string  `json:"displayName"`
	Currency        string  `json:"currency"`
	Used            float64 `json:"used"`
	Limit           float64 `json:"limit"`
	CurrentOverages float64 `json:"currentOverages"`
	OverageCharges  float64 `json:"overageCharges"`
	Percentage      int     `json:"percentage"`
	HasLimit        bool    `json:"hasLimit"`
}

type kasBonusCredits struct {
	Name            string  `json:"name"`
	Used            float64 `json:"used"`
	Total           float64 `json:"total"`
	DaysUntilExpiry int     `json:"daysUntilExpiry"`
}

type kasAddOnCredits struct {
	// ExpiresAt is a day such as "Mar 05, 2027", null for a pack that does not expire.
	ExpiresAt string  `json:"expiresAt"`
	Used      float64 `json:"used"`
	Total     float64 `json:"total"`
}

// parseAccountUsage converts the KAS getUsage result. success=false is an error;
// success=true with nil data (admin-managed plan) yields only the note.
func parseAccountUsage(raw json.RawMessage) (*marotte.AccountUsage, error) {
	if len(raw) == 0 {
		return nil, errors.New("account usage: empty result")
	}
	var r kasUsageResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if !r.Success {
		msg := strings.TrimSpace(r.Message)
		if msg == "" {
			msg = "account usage unavailable"
		}
		return nil, errors.New(msg)
	}
	now := time.Now()
	out := &marotte.AccountUsage{FetchedAt: now.UTC().Format(time.RFC3339)}
	if r.Data == nil {
		out.Note = strings.TrimSpace(r.Message)
		out.Breakdowns = []marotte.AccountUsageBreakdown{}
		return out, nil
	}
	out.PlanName = knownOrEmpty(r.Data.PlanName)
	out.BillingCycleReset = knownOrEmpty(r.Data.BillingCycleReset)
	out.IsEnterprise = r.Data.IsEnterprise
	out.OveragesEnabled = r.Data.OveragesEnabled
	out.NoOverages = r.Data.OverageCapable != nil && !*r.Data.OverageCapable && !r.Data.OveragesEnabled
	out.Breakdowns = make([]marotte.AccountUsageBreakdown, 0, len(r.Data.UsageBreakdowns))
	for _, b := range r.Data.UsageBreakdowns {
		out.Breakdowns = append(out.Breakdowns, marotte.AccountUsageBreakdown{
			ResourceType:    b.ResourceType,
			DisplayName:     b.DisplayName,
			Currency:        b.Currency,
			Used:            b.Used,
			Limit:           b.Limit,
			CurrentOverages: b.CurrentOverages,
			OverageCharges:  b.OverageCharges,
			Percentage:      b.Percentage,
			HasLimit:        b.HasLimit,
		})
	}
	for _, b := range r.Data.BonusCredits {
		out.Extras = append(out.Extras, marotte.AccountExtra{Name: b.Name, Used: b.Used, Total: b.Total, Ends: inDays(b.DaysUntilExpiry)})
	}
	for _, b := range r.Data.AddOnCredits {
		out.Extras = append(out.Extras, marotte.AccountExtra{Used: b.Used, Total: b.Total, Ends: b.ExpiresAt, Ended: packEnded(b.ExpiresAt, now)})
	}
	return out, nil
}

// packEnded reports whether the day a bought pack expires on is over, everywhere on earth: KAS names no time zone and
// goes on listing such a pack. A day it cannot read ends nothing.
func packEnded(day string, now time.Time) bool {
	d, err := time.Parse("Jan 02, 2006", day)
	return err == nil && !now.Before(d.Add(36*time.Hour))
}

// inDays is a bonus's end. KAS sends 0 both for none and for less than a day (extractBonuses), so 0 says nothing.
func inDays(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "in 1 day"
	}
	return fmt.Sprintf("in %d days", n)
}

func knownOrEmpty(v string) string {
	if v == kasUsageUnknown {
		return ""
	}
	return v
}
