package agent

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

func enterpriseProfile() *marotte.GovernanceStatePayload {
	return &marotte.GovernanceStatePayload{
		Known:        true,
		IsEnterprise: true,
		Features: marotte.GovernanceFeatures{
			MCPEnabled:        true,
			WebToolsEnabled:   false,
			UsageAnalytics:    true,
			ContentCollection: false,
		},
	}
}

func adminRule(capability, effect string, match ...string) marotte.PolicyRule {
	return marotte.PolicyRule{Capability: capability, Effect: effect, Scope: "administration", Source: "/etc/kiro/managed-settings.json", Match: match}
}

func TestComposeLocks(t *testing.T) {
	t.Parallel()
	personal := sampleGovernance()
	tests := []struct {
		profile *marotte.GovernanceStatePayload
		want    map[string]marotte.GovernanceLock
		name    string
		envOff  string
		rules   []marotte.PolicyRule
	}{
		{name: "personal_account_pins_nothing", profile: &personal},
		{name: "unknown_profile_pins_nothing", profile: &marotte.GovernanceStatePayload{IsEnterprise: true}},
		{
			name:    "enterprise_profile",
			profile: enterpriseProfile(),
			want: map[string]marotte.GovernanceLock{
				marotte.LockContentCollection: {Value: false, Source: marotte.LockSourceOrganization, Reason: lockReasonSet},
				marotte.LockTelemetry:         {Value: true, Source: marotte.LockSourceOrganization, Reason: lockReasonSet},
				marotte.LockWebTools:          {Value: false, Source: marotte.LockSourceOrganization, Reason: lockReasonWebTools},
			},
		},
		{
			name:  "admin_denies_subagent",
			rules: []marotte.PolicyRule{adminRule("subagent", "deny")},
			want: map[string]marotte.GovernanceLock{
				marotte.LockWorkflows: {Source: marotte.LockSourceAdministrator, Reason: lockReasonSubagents},
			},
		},
		{
			name:  "admin_denies_builtin_group",
			rules: []marotte.PolicyRule{adminRule("builtin", "deny", "**")},
			want: map[string]marotte.GovernanceLock{
				marotte.LockWorkflows: {Source: marotte.LockSourceAdministrator, Reason: lockReasonSubagents},
				marotte.LockWebTools:  {Source: marotte.LockSourceAdministrator, Reason: lockReasonWebTools},
				marotte.LockPowers:    {Source: marotte.LockSourceAdministrator, Reason: lockReasonPowers},
			},
		},
		{
			name:  "admin_denies_mcp",
			rules: []marotte.PolicyRule{adminRule("mcp", "deny")},
			want: map[string]marotte.GovernanceLock{
				marotte.LockMCP: {Source: marotte.LockSourceAdministrator, Reason: lockReasonMCPBlocked},
			},
		},
		{
			name:  "one_web_tool_is_not_web_tools",
			rules: []marotte.PolicyRule{adminRule("web_fetch", "deny")},
		},
		{
			name:  "narrowed_deny_pins_nothing",
			rules: []marotte.PolicyRule{adminRule("subagent", "deny", "reviewer")},
		},
		{
			name:  "ask_pins_nothing",
			rules: []marotte.PolicyRule{adminRule("subagent", "ask")},
		},
		{
			name:  "user_scope_deny_pins_nothing",
			rules: []marotte.PolicyRule{{Capability: "subagent", Effect: "deny", Scope: "user"}},
		},
		{
			name:   "environment_off_locks_telemetry",
			envOff: "KIRO_DISABLE_TELEMETRY",
			want: map[string]marotte.GovernanceLock{
				marotte.LockTelemetry: {
					Value: false, Source: marotte.LockSourceEnvironment,
					Reason: "Turned off by KIRO_DISABLE_TELEMETRY in Marotte's environment",
				},
			},
		},
		{
			name:    "environment_off_beats_the_organization",
			profile: enterpriseProfile(),
			envOff:  "Q_DISABLE_TELEMETRY",
			want: map[string]marotte.GovernanceLock{
				marotte.LockContentCollection: {Value: false, Source: marotte.LockSourceOrganization, Reason: lockReasonSet},
				marotte.LockTelemetry: {
					Value: false, Source: marotte.LockSourceEnvironment,
					Reason: "Turned off by Q_DISABLE_TELEMETRY in Marotte's environment",
				},
				marotte.LockWebTools: {Value: false, Source: marotte.LockSourceOrganization, Reason: lockReasonWebTools},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := composeLocks(tc.profile, reduceAdminRules(tc.rules), tc.envOff)
			if !maps.Equal(got, tc.want) {
				t.Errorf("composeLocks() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReduceAdminRules_AnyRuleRestricts(t *testing.T) {
	t.Parallel()
	if p := reduceAdminRules([]marotte.PolicyRule{adminRule("shell", "ask", "rm *")}); !p.any {
		t.Error("an administration ask rule did not set any: the picker hint would not show")
	}
	if p := reduceAdminRules([]marotte.PolicyRule{{Capability: "shell", Effect: "deny", Scope: "workspace"}}); p.any {
		t.Error("a workspace rule set any: only administration rules restrict")
	}
}

type govRecorder struct {
	st     *Settings
	lc     *lifetime
	events []marotte.GovernanceStatePayload
	hooks  int
	mu     sync.Mutex
}

func newGovRecorder(t *testing.T) *govRecorder {
	t.Helper()
	r := &govRecorder{lc: watchSettle(&lifetime{shutdownCtx: t.Context()})}
	r.st = newSettings(r.lc, func(_ context.Context, evt marotte.ServerEvent) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.events = append(r.events, evt.Payload.(marotte.GovernanceStatePayload))
	})
	r.st.onLocksChanged = func(context.Context) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.hooks++
	}
	return r
}

func (r *govRecorder) settle() (events []marotte.GovernanceStatePayload, hooks int) {
	settleInflight(r.lc)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.events, r.hooks
}

func TestSettingsGovernance_PublishesComposedStateOnChangeOnly(t *testing.T) {
	t.Parallel()
	r := newGovRecorder(t)
	r.st.SetGovernance(t.Context(), *enterpriseProfile())
	r.st.SetGovernance(t.Context(), *enterpriseProfile())
	events, hooks := r.settle()
	if len(events) != 1 {
		t.Fatalf("SetGovernance twice with one profile broadcast %d events, want 1", len(events))
	}
	if l, ok := events[0].Locks[marotte.LockContentCollection]; !ok || l.Value {
		t.Errorf("broadcast locks = %+v, want content collection pinned off", events[0].Locks)
	}
	if hooks != 1 {
		t.Errorf("lock hook ran %d times, want 1", hooks)
	}

	r.st.publishGovernance(t.Context(), r.st.governance.setAdmin(reduceAdminRules([]marotte.PolicyRule{adminRule("subagent", "deny")})))
	events, hooks = r.settle()
	if len(events) != 2 || !events[1].AdminRestricted {
		t.Fatalf("admin rules: events = %+v, want a second event with admin_restricted", events)
	}
	if _, ok := events[1].Locks[marotte.LockWorkflows]; !ok {
		t.Errorf("admin deny subagent: locks = %+v, want workflows locked", events[1].Locks)
	}
	if hooks != 2 {
		t.Errorf("lock hook ran %d times after a lock change, want 2", hooks)
	}

	reg := &marotte.GovernanceMCPRegistry{Servers: []marotte.GovernanceRegistryServer{{Name: "github"}}}
	r.st.setMCPRegistry(t.Context(), reg)
	events, hooks = r.settle()
	if len(events) != 3 || events[2].MCPRegistry == nil || events[2].MCPRegistry.Servers[0].Name != "github" {
		t.Fatalf("setMCPRegistry: events = %+v, want a third event carrying the registry", events)
	}
	if hooks != 2 {
		t.Errorf("a registry change ran the lock hook (%d runs); it moves no lock", hooks)
	}
}

func TestGovernanceLocks_ColdCacheCarriesAdminLocks(t *testing.T) {
	t.Parallel()
	r := newGovRecorder(t)
	r.st.publishGovernance(t.Context(), r.st.governance.setAdmin(reduceAdminRules([]marotte.PolicyRule{adminRule("power", "deny")})))
	if _, ok := r.st.GovernanceLocks()[marotte.LockPowers]; !ok {
		t.Errorf("GovernanceLocks() = %+v before any profile, want the administrator's power lock", r.st.GovernanceLocks())
	}
	if p := r.st.governance.peek(); p.Known {
		t.Error("peek() Known = true with no profile observed")
	}
}

// Once the managed file fails to load, the lock map fails closed until a reload reports it healthy.
func TestPolicyChanged_FatalAdministrationErrorFailsClosed(t *testing.T) {
	t.Parallel()
	fatal := []marotte.PolicyErrorItem{{Scope: "administration", Message: "parse", Fatal: true}}
	allLocked := []string{marotte.LockWorkflows, marotte.LockWebTools, marotte.LockPowers, marotte.LockMCP}
	assertFailedClosed := func(t *testing.T, st *Settings) {
		t.Helper()
		locks := st.GovernanceLocks()
		for _, key := range allLocked {
			if l, ok := locks[key]; !ok || l.Reason != lockReasonPolicyFailed {
				t.Errorf("after a fatal administration error, lock %s = %+v (present %v), want the policy-failed lock", key, l, ok)
			}
		}
		if !st.governance.peek().AdminRestricted {
			t.Error("after a fatal administration error, AdminRestricted = false")
		}
	}

	t.Run("cold", func(t *testing.T) {
		r := newGovRecorder(t)
		r.st.PolicyChanged(t.Context(), fatal, false)
		r.settle()
		assertFailedClosed(t, r.st)
	})

	t.Run("previously_warm", func(t *testing.T) {
		r := newGovRecorder(t)
		r.st.publishGovernance(t.Context(), r.st.governance.setAdmin(reduceAdminRules([]marotte.PolicyRule{adminRule("power", "deny")})))
		r.st.PolicyChanged(t.Context(), fatal, false)
		r.settle()
		assertFailedClosed(t, r.st)

		r.st.publishGovernance(t.Context(), r.st.governance.setAdmin(reduceAdminRules(nil)))
		assertFailedClosed(t, r.st)

		r.st.PolicyChanged(t.Context(), []marotte.PolicyErrorItem{{Scope: "user", Message: "bad", Fatal: true}}, false)
		assertFailedClosed(t, r.st)

		r.st.publishGovernance(t.Context(), r.st.governance.setAdmin(reduceAdminRules([]marotte.PolicyRule{adminRule("power", "deny")})))
		r.st.PolicyChanged(t.Context(), nil, true)
		r.settle()
		locks := r.st.GovernanceLocks()
		if l, ok := locks[marotte.LockPowers]; !ok || l.Reason != lockReasonPowers {
			t.Errorf("after a healthy reload, power lock = %+v (present %v), want the rule's own lock", l, ok)
		}
		if _, ok := locks[marotte.LockMCP]; ok {
			t.Errorf("after a healthy reload, locks = %+v, want the fail-closed locks lifted", locks)
		}
	})
}

func writeSettings(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, settings.Filename), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestResolveContentCollection(t *testing.T) {
	t.Parallel()
	pinned := map[string]marotte.GovernanceLock{marotte.LockContentCollection: {Value: false}}
	allowed := map[string]marotte.GovernanceLock{marotte.LockContentCollection: {Value: true}}
	on := marotte.ContentCollection{Enabled: true, OptIn: true}
	tests := []struct {
		locks        map[string]marotte.GovernanceLock
		name         string
		body         string
		want         marotte.ContentCollection
		wantReadable bool
	}{
		{name: "absent_follows_kiro_cli_on", body: `{}`, want: on, wantReadable: true},
		{name: "lock_wins_over_the_default", body: `{}`, locks: pinned, wantReadable: true},
		{name: "stored_on", body: `{"content_collection_enabled":true}`, want: on, wantReadable: true},
		{name: "stored_off", body: `{"content_collection_enabled":false}`, wantReadable: true},
		{name: "mistyped_reads_the_default", body: `{"content_collection_enabled":"yes"}`, want: on, wantReadable: true},
		{name: "lock_wins_over_stored_on", body: `{"content_collection_enabled":true}`, locks: pinned, wantReadable: true},
		{
			name: "an_organization_that_allows_it_is_no_individual_opt_in", body: `{"content_collection_enabled":true}`,
			locks: allowed, want: marotte.ContentCollection{Enabled: true}, wantReadable: true,
		},
		{name: "lock_answers_over_an_unreadable_document", body: `{`, locks: pinned, wantReadable: true},
		{name: "unreadable_reads_the_default_and_no_answer", body: `{`, want: on},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var l lastReadable
			doc, src := l.read(t.Context(), writeSettings(t, tc.body), readConfigDocument)
			got, readable := resolveContentCollection(doc.engine.contentCollection, src == fromDocument, tc.locks)
			if got != tc.want || readable != tc.wantReadable {
				t.Errorf("resolveContentCollection(%s, %v) = (%+v, readable %v), want (%+v, readable %v)",
					tc.body, tc.locks, got, readable, tc.want, tc.wantReadable)
			}
		})
	}
}

func TestAgentFeatures_SubagentLockWins(t *testing.T) {
	t.Parallel()
	dir := writeSettings(t, `{"workflows_enabled":true}`)
	h := reopenFixtureIn(t, dir, nil)
	if got := h.readSessionSettings(t.Context()).Features; !got.Workflows {
		t.Error("a door's features (stored on, no lock) = workflows off, want on")
	}
	h.config.publishGovernance(t.Context(), h.config.governance.setAdmin(reduceAdminRules([]marotte.PolicyRule{adminRule("subagent", "deny")})))
	if got := h.readSessionSettings(t.Context()).Features; got.Workflows || got.WorkflowLaunch != "" {
		t.Errorf("a door's features (stored on, subagent denied) = workflows %v, workflow use %q; want off and none",
			got.Workflows, got.WorkflowLaunch)
	}
}
