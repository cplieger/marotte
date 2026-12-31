package agent

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestParseAccountUsage(t *testing.T) {
	t.Parallel()
	// Real KAS getUsage shape captured from a live v3 probe.
	success := `{"success":true,"message":"Plan: KIRO POWER | 1 usage breakdowns",` +
		`"data":{"planName":"KIRO POWER","billingCycleReset":"2026-08-01",` +
		`"overagesEnabled":true,"isEnterprise":false,"usageBreakdowns":[` +
		`{"resourceType":"CREDIT","displayName":"Credits","used":133705.77,` +
		`"limit":10000,"percentage":1337,"currentOverages":123705.77,` +
		`"overageRate":0.04,"overageCharges":4948.23,"currency":"USD","hasLimit":true}]}}`

	t.Run("Success", func(t *testing.T) {
		u, err := parseAccountUsage(json.RawMessage(success))
		if err != nil {
			t.Fatalf("parseAccountUsage: %v", err)
		}
		if u.PlanName != "KIRO POWER" {
			t.Errorf("PlanName = %q", u.PlanName)
		}
		if u.BillingCycleReset != "2026-08-01" || !u.OveragesEnabled || u.IsEnterprise {
			t.Errorf("meta = %+v", u)
		}
		if len(u.Breakdowns) != 1 {
			t.Fatalf("breakdowns = %d, want 1", len(u.Breakdowns))
		}
		b := u.Breakdowns[0]
		if b.ResourceType != "CREDIT" || b.Used != 133705.77 || b.Limit != 10000 ||
			b.Percentage != 1337 || b.Currency != "USD" || !b.HasLimit {
			t.Errorf("breakdown = %+v", b)
		}
		if u.FetchedAt == "" {
			t.Error("FetchedAt should be set")
		}
	})

	// transformUsageLimits' extractBonuses and extractAddOnCredits.
	t.Run("Extras", func(t *testing.T) {
		u, err := parseAccountUsage(json.RawMessage(`{"success":true,"data":{"usageBreakdowns":[],` +
			`"bonusCredits":[{"name":"Welcome bonus","used":12.5,"total":500,"daysUntilExpiry":6},{"name":"Gift","used":0,"total":50,"daysUntilExpiry":0}],` +
			`"addOnCredits":[{"used":40,"total":1000,"expiresAt":"Mar 05, 2027","isActive":true},{"used":0,"total":1000,"expiresAt":null,"isActive":false}]}}`))
		if err != nil {
			t.Fatalf("parseAccountUsage: %v", err)
		}
		want := []marotte.AccountExtra{
			{Name: "Welcome bonus", Used: 12.5, Total: 500, Ends: "in 6 days"},
			{Name: "Gift", Total: 50},
			{Used: 40, Total: 1000, Ends: "Mar 05, 2027"},
			{Total: 1000},
		}
		if !slices.Equal(u.Extras, want) {
			t.Errorf("Extras = %+v, want %+v", u.Extras, want)
		}
	})

	t.Run("NoOverages", func(t *testing.T) {
		for fields, want := range map[string]bool{
			`"overageCapable":false,"overagesEnabled":false`: true,
			`"overageCapable":false,"overagesEnabled":true`:  false,
			`"overageCapable":true,"overagesEnabled":false`:  false,
			`"overagesEnabled":false`:                        false,
		} {
			u, err := parseAccountUsage(json.RawMessage(`{"success":true,"data":{"usageBreakdowns":[],` + fields + `}}`))
			if err != nil {
				t.Fatalf("parseAccountUsage: %v", err)
			}
			if u.NoOverages != want {
				t.Errorf("%s: NoOverages = %v, want %v", fields, u.NoOverages, want)
			}
		}
	})

	t.Run("KASUnknownIsEmpty", func(t *testing.T) {
		u, err := parseAccountUsage(json.RawMessage(`{"success":true,"message":"Plan: Unknown",` +
			`"data":{"planName":"Unknown","billingCycleReset":"Unknown","usageBreakdowns":[]}}`))
		if err != nil {
			t.Fatalf("parseAccountUsage: %v", err)
		}
		if u.PlanName != "" || u.BillingCycleReset != "" {
			t.Errorf("PlanName = %q, BillingCycleReset = %q, want both empty so the popup omits them",
				u.PlanName, u.BillingCycleReset)
		}
	})

	t.Run("ManagedByAdmin", func(t *testing.T) {
		u, err := parseAccountUsage(json.RawMessage(`{"success":true,"message":"Your plan is managed by admin"}`))
		if err != nil {
			t.Fatalf("parseAccountUsage: %v", err)
		}
		if u.Note != "Your plan is managed by admin" {
			t.Errorf("Note = %q", u.Note)
		}
		if len(u.Breakdowns) != 0 {
			t.Errorf("breakdowns = %v, want empty", u.Breakdowns)
		}
	})

	t.Run("InvalidProfileArn", func(t *testing.T) {
		// The exact error the wire returns without profileArn.
		_, err := parseAccountUsage(json.RawMessage(
			`{"success":false,"message":"Failed to retrieve usage information: Invalid profileArn."}`,
		))
		if err == nil {
			t.Fatal("expected error for success:false")
		}
		if err.Error() != "Failed to retrieve usage information: Invalid profileArn." {
			t.Errorf("err = %q", err.Error())
		}
	})

	t.Run("FailureNoMessage", func(t *testing.T) {
		_, err := parseAccountUsage(json.RawMessage(`{"success":false}`))
		if err == nil || err.Error() != "account usage unavailable" {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("Empty", func(t *testing.T) {
		if _, err := parseAccountUsage(nil); err == nil {
			t.Fatal("expected error for empty result")
		}
	})

	t.Run("Malformed", func(t *testing.T) {
		if _, err := parseAccountUsage(json.RawMessage(`{not json`)); err == nil {
			t.Fatal("expected error for malformed JSON")
		}
	})
}

// TestAccountUsage_HandsBackWhatTheBridgeReported pins that both fetch outcomes reach the
// caller: a nil snapshot with a nil error would silently empty the footer.
func TestAccountUsage_HandsBackWhatTheBridgeReported(t *testing.T) {
	t.Parallel()
	t.Run("a plan reply becomes the snapshot", func(t *testing.T) {
		h, _, br := newTestHub(t)
		br.callResults = map[string]json.RawMessage{
			methodKiroGetUsage: json.RawMessage(`{"success":true,"message":"Plan: KIRO POWER",` +
				`"data":{"planName":"KIRO POWER","billingCycleReset":"2026-09-01",` +
				`"usageBreakdowns":[{"resourceType":"CREDIT","displayName":"Credits",` +
				`"used":10,"limit":100,"percentage":10,"hasLimit":true}]}}`),
		}

		got, err := h.AccountUsage(t.Context())
		if err != nil {
			t.Fatalf("AccountUsage: %v", err)
		}
		if got == nil {
			t.Fatal("AccountUsage returned no snapshot and no error, so the footer shows nothing " +
				"and no failure is recorded anywhere")
		}
		if got.PlanName != "KIRO POWER" {
			t.Errorf("plan = %q, want %q", got.PlanName, "KIRO POWER")
		}
		if len(got.Breakdowns) != 1 || got.Breakdowns[0].ResourceType != "CREDIT" {
			t.Errorf("breakdowns = %+v, want the one CREDIT entry", got.Breakdowns)
		}
	})

	t.Run("an unreachable bridge is an error, not an empty snapshot", func(t *testing.T) {
		h, _, br := newTestHub(t)
		br.callErrs = map[string]error{methodKiroGetUsage: errors.New("kas gone")}

		got, err := h.AccountUsage(t.Context())
		if err == nil {
			t.Fatalf("AccountUsage reported success with %+v; the caller cannot tell a fetch that "+
				"failed from an account with nothing to report", got)
		}
		if got != nil {
			t.Errorf("AccountUsage returned %+v alongside an error, want no snapshot", got)
		}
	})
}

func TestPackEnded(t *testing.T) {
	t.Parallel()
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		day, now string
		want     bool
	}{
		{"Mar 05, 2027", "2027-03-05T23:59:00Z", false},
		{"Mar 05, 2027", "2027-03-05T23:59:00-12:00", false},
		{"Mar 05, 2027", "2027-03-06T00:01:00-12:00", true},
		{"", "2027-03-05T12:00:00Z", false},
		{"in two weeks", "2027-03-05T12:00:00Z", false},
	} {
		if got := packEnded(tc.day, at(tc.now)); got != tc.want {
			t.Errorf("packEnded(%q) at %s = %v, want %v", tc.day, tc.now, got, tc.want)
		}
	}
}
