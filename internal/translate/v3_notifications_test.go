package translate

import (
	"maps"
	"reflect"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func statusFailures(t *testing.T, server map[string]any) []mcpFailure {
	t.Helper()
	deps, _ := newEventCaptureDeps()
	var failures []mcpFailure
	tr := New(rolesOf(&mcpCaptureDeps{baseDeps: deps, failures: &failures}))

	tr.HandleMCPStatus(t.Context(), "", &marotte.RPCResponse{
		Params: mustJSON(t, map[string]any{"sessionId": "s1", "servers": []map[string]any{server}}),
	})
	return failures
}

// KAS sends `failed` with no errorMessage when it cannot state a cause; an empty reason
// renders as a bare lead.
func TestHandleMCPStatus_SubstitutesAnUnstatedFailureReason(t *testing.T) {
	for _, tc := range []struct {
		name         string
		errorMessage any
	}{
		{name: "absent"},
		{name: "empty", errorMessage: ""},
		{name: "whitespace", errorMessage: "   \n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := map[string]any{"name": "broken", "status": "failed"}
			if tc.errorMessage != nil {
				server["errorMessage"] = tc.errorMessage
			}

			got := statusFailures(t, server)
			if len(got) != 1 {
				t.Fatalf("failures = %+v, want one", got)
			}
			if got[0].name != "broken" || got[0].reason != unstatedFailureReason {
				t.Errorf("failure = %+v, want {broken %q}", got[0], unstatedFailureReason)
			}
		})
	}
}

// A reason KAS did state travels verbatim: the substitution must not rewrite,
// truncate or prefix a real cause.
func TestHandleMCPStatus_CarriesAStatedFailureReasonVerbatim(t *testing.T) {
	got := statusFailures(t, map[string]any{
		"name":         "broken",
		"status":       "failed",
		"errorMessage": "connection refused",
	})

	if len(got) != 1 {
		t.Fatalf("failures = %+v, want one", got)
	}
	if got[0].reason != "connection refused" {
		t.Errorf("reason = %q, want %q", got[0].reason, "connection refused")
	}
}

// An OAuth failure is not an init failure: the authorizationUrl arm reports a sign-in
// prompt, so the reason substitution must not reach it.
func TestHandleMCPStatus_OAuthFailureRecordsNoInitFailure(t *testing.T) {
	got := statusFailures(t, map[string]any{
		"name":             "needs-auth",
		"status":           "failed",
		"authorizationUrl": "https://example.test/oauth",
	})

	if len(got) != 0 {
		t.Errorf("failures = %+v, want none for an OAuth prompt", got)
	}
}

// statusRecorder drives one _kiro/mcp/status frame and answers everything the
// recorder saw: the provenance per name, the OAuth prompts and the failures.
func statusRecorder(t *testing.T, servers ...map[string]any) (map[string]marotte.MCPSource, []string, []mcpFailure) {
	t.Helper()
	deps, _ := newEventCaptureDeps()
	sources := map[string]marotte.MCPSource{}
	var oauth []string
	var failures []mcpFailure
	tr := New(rolesOf(&mcpCaptureDeps{baseDeps: deps, sources: sources, oauth: &oauth, failures: &failures}))
	tr.HandleMCPStatus(t.Context(), "", &marotte.RPCResponse{
		Params: mustJSON(t, map[string]any{"sessionId": "s1", "servers": servers}),
	})
	return sources, oauth, failures
}

func resourceMeta(source map[string]any) map[string]any {
	return map[string]any{"kiro": map[string]any{"resource": map[string]any{
		"resourceType": "mcpServer", "source": source,
	}}}
}

// The _meta.kiro.resource.source stamp is the only statement of where KAS took the
// winning definition from.
func TestHandleMCPStatus_DecodesResourceSource(t *testing.T) {
	sources, _, _ := statusRecorder(t,
		map[string]any{"name": "ws", "status": "connected", "_meta": resourceMeta(map[string]any{
			"origin": "workspace", "root": "/workspace/app",
		})},
		map[string]any{"name": "pw", "status": "disabled", "_meta": resourceMeta(map[string]any{
			"origin": "power", "power": map[string]any{"name": "aws-docs", "source": "registry"},
		})},
		map[string]any{"name": "plain", "status": "failed", "errorMessage": "x"},
	)

	want := map[string]marotte.MCPSource{
		"ws":    {Origin: "workspace", Root: "/workspace/app"},
		"pw":    {Origin: "power", Power: "aws-docs"},
		"plain": {},
	}
	for name, w := range want {
		if got := sources[name]; got != w {
			t.Errorf("source[%s] = %+v, want %+v", name, got, w)
		}
	}
}

// failedAuthorization with no URL is a credentials refusal, so the reason names it rather
// than echoing KAS's bare "Unauthorized".
func TestHandleMCPStatus_FailedAuthorizationWithoutURL(t *testing.T) {
	for _, tc := range []struct {
		name, msg, want string
	}{
		{name: "bare unauthorized", msg: "Unauthorized", want: credentialsRejectedReason},
		{name: "no message", msg: "", want: credentialsRejectedReason},
		{name: "a stated detail is kept", msg: "token expired", want: credentialsRejectedReason + ": token expired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, oauth, failures := statusRecorder(t, map[string]any{
				"name": "api", "status": "failed", "failedAuthorization": true, "errorMessage": tc.msg,
			})
			if len(oauth) != 0 {
				t.Errorf("OAuth prompts = %v, want none without a URL", oauth)
			}
			if len(failures) != 1 || failures[0].reason != tc.want {
				t.Errorf("failures = %+v, want one with reason %q", failures, tc.want)
			}
		})
	}
}

// The authorization URL outranks failedAuthorization: an OAuth server needing
// sign-in carries both, and signing in is its remedy.
func TestHandleMCPStatus_FailedAuthorizationWithURLIsAnOAuthPrompt(t *testing.T) {
	_, oauth, failures := statusRecorder(t, map[string]any{
		"name": "api", "status": "failed", "failedAuthorization": true,
		"authorizationUrl": "https://example.test/oauth",
	})
	if len(oauth) != 1 || oauth[0] != "api" {
		t.Errorf("OAuth prompts = %v, want [api]", oauth)
	}
	if len(failures) != 0 {
		t.Errorf("failures = %+v, want none", failures)
	}
}

// KAS reports a definition it cannot connect as failed with failedAuthorization false, so
// it takes the ordinary failure path.
func TestHandleMCPStatus_ConfigInvalidArrivesAsFailed(t *testing.T) {
	_, oauth, failures := statusRecorder(t, map[string]any{
		"name": "bad", "status": "failed", "failedAuthorization": false,
		"errorMessage": "Invalid MCP server configuration: missing command",
	})
	if len(oauth) != 0 {
		t.Errorf("OAuth prompts = %v, want none", oauth)
	}
	if len(failures) != 1 || failures[0].reason != "Invalid MCP server configuration: missing command" {
		t.Errorf("failures = %+v, want the configuration reason verbatim", failures)
	}
}

// KAS reports a registry only while the organization runs registry entries alone; any other
// access mode clears it, whatever registry fields the frame still carries.
func TestHandleMCPStatus_CarriesTheRegistryOnlyInRegistryMode(t *testing.T) {
	frame := map[string]any{
		"sessionId":                 "s1",
		"servers":                   []map[string]any{},
		"accessModeFilteredServers": []string{"local-tool", ""},
		"unresolvedRegistryServers": []string{"gone"},
		"registryServers": []map[string]any{
			{"name": "docs", "version": "1.2.0", "description": "Docs search", "enabled": true},
			{"name": ""},
		},
	}
	for _, tc := range []struct {
		name, mode string
		want       *marotte.GovernanceMCPRegistry
	}{
		{name: "registry", mode: "registry", want: &marotte.GovernanceMCPRegistry{
			Servers: []marotte.GovernanceRegistryServer{
				{Name: "docs", Version: "1.2.0", Description: "Docs search", Enabled: true},
			},
			Filtered:   []string{"local-tool"},
			Unresolved: []string{"gone"},
		}},
		{name: "nonRegistry", mode: "nonRegistry"},
		{name: "absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, _ := newEventCaptureDeps()
			var got []capturedMCPFrame
			params := maps.Clone(frame)
			if tc.mode != "" {
				params["accessMode"] = tc.mode
			}

			New(rolesOf(&mcpCaptureDeps{baseDeps: deps, frames: &got})).HandleMCPStatus(t.Context(), "", &marotte.RPCResponse{Params: mustJSON(t, params)})

			if len(got) != 1 {
				t.Fatalf("RecordSessionStatus calls = %d, want one", len(got))
			}
			if !reflect.DeepEqual(got[0].status.Registry, tc.want) {
				t.Errorf("registry = %+v, want %+v", got[0].status.Registry, tc.want)
			}
		})
	}
}

// Under sessionScopedMcpStatus a frame is one session's whole view: it reaches the recorder in one call under its
// own sessionId, every named server in it, connecting ones included; a frame naming no session reaches nothing.
func TestHandleMCPStatus_RecordsTheWholeFrameUnderItsSession(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	var frames []capturedMCPFrame
	tr := New(rolesOf(&mcpCaptureDeps{baseDeps: deps, frames: &frames}))

	tr.HandleMCPStatus(t.Context(), "c-1", &marotte.RPCResponse{Params: mustJSON(t, map[string]any{
		"sessionId": "sess_a",
		"servers": []map[string]any{
			{"name": "github", "status": "connected", "tools": []map[string]any{{"name": "list_issues"}}},
			{"name": "linear", "status": "failed", "errorMessage": "spawn ENOENT"},
			{"name": "slow", "status": "connecting"},
			{"name": "", "status": "connected"},
		},
	})})
	tr.HandleMCPStatus(t.Context(), "c-1", &marotte.RPCResponse{Params: mustJSON(t, map[string]any{
		"servers": []map[string]any{{"name": "github", "status": "connected"}},
	})})

	if len(frames) != 1 {
		t.Fatalf("RecordSessionStatus calls = %d, want one (the frame with no sessionId dropped)", len(frames))
	}
	if frames[0].session != "sess_a" {
		t.Errorf("session = %q, want sess_a", frames[0].session)
	}
	want := []MCPServerReport{
		{Name: "github", State: MCPReportConnected, Tools: []string{"list_issues"}},
		{Name: "linear", State: MCPReportFailed, Error: "spawn ENOENT"},
		{Name: "slow", State: MCPReportConnecting},
	}
	if !reflect.DeepEqual(frames[0].status.Servers, want) {
		t.Errorf("servers = %+v, want %+v", frames[0].status.Servers, want)
	}
}

// recordedFrame hands params to HandleMCPStatus and returns the one frame the recorder got.
func recordedFrame(t *testing.T, params map[string]any) MCPSessionStatus {
	t.Helper()
	deps, _ := newEventCaptureDeps()
	var frames []capturedMCPFrame
	New(rolesOf(&mcpCaptureDeps{baseDeps: deps, frames: &frames})).HandleMCPStatus(t.Context(), "", &marotte.RPCResponse{Params: mustJSON(t, params)})
	if len(frames) != 1 {
		t.Fatalf("RecordSessionStatus calls = %d, want one", len(frames))
	}
	return frames[0].status
}

// KAS's mcpIdentityProviderStatus: {state, issuer, displayName, account?}, or {state: invalid-config, errorMessage},
// and no member while it has no provider.
func TestHandleMCPStatus_CarriesTheIdentityProvider(t *testing.T) {
	for _, tc := range []struct {
		name  string
		block map[string]any
		want  *marotte.MCPIdentityProviderStatus
	}{
		{
			name: "signed_in",
			block: map[string]any{
				"state": "signed-in", "issuer": "https://login.acme.example", "displayName": "Acme", "account": "ada@acme.example",
			},
			want: &marotte.MCPIdentityProviderStatus{
				State: marotte.MCPIdentityProviderState("signed-in"), Issuer: "https://login.acme.example", DisplayName: "Acme",
				Account: "ada@acme.example",
			},
		},
		{
			name:  "invalid_config",
			block: map[string]any{"state": "invalid-config", "errorMessage": "identityProvider.clientId: Too small"},
			want: &marotte.MCPIdentityProviderStatus{
				State: marotte.MCPIdentityProviderInvalidConfig, Error: "identityProvider.clientId: Too small",
			},
		},
		{name: "absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]any{"sessionId": "s1", "servers": []map[string]any{}}
			if tc.block != nil {
				params["identityProvider"] = tc.block
			}
			got := recordedFrame(t, params).IdentityProvider
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("identity provider = %+v, want %+v", got, tc.want)
			}
			observed, ok := DecodeMCPIdentityProvider(&marotte.RPCResponse{Params: mustJSON(t, params)})
			if !ok || !reflect.DeepEqual(observed, tc.want) {
				t.Errorf("DecodeMCPIdentityProvider = (%+v, %v), want (%+v, true)", observed, ok, tc.want)
			}
		})
	}
}

// KAS's boundStatus: a failed enterprise row carries its reason and the server's description, with
// failedAuthorization false and KAS's own sentence; a connected one an empty block. The two reasons the organization
// sign-in remedies (no provider session, an expired one) wait on it; any other enterprise failure stays failed.
func TestHandleMCPStatus_DecodesEnterpriseAuthorization(t *testing.T) {
	got := recordedFrame(t, map[string]any{"sessionId": "s1", "servers": []map[string]any{
		{
			"name": "docs", "status": "failed", "failedAuthorization": false,
			"errorMessage":            "Sign in to your organization to use this server.",
			"enterpriseAuthorization": map[string]any{"reason": "idp-sign-in-required", "serverDescription": "Acme docs"},
		},
		{
			"name": "expired", "status": "failed", "errorMessage": "Your organization sign-in expired.",
			"enterpriseAuthorization": map[string]any{"reason": "idp-session-expired"},
		},
		{
			"name": "refused", "status": "failed", "errorMessage": "Your organization did not grant access.",
			"enterpriseAuthorization": map[string]any{"reason": "denied"},
		},
		{"name": "wiki", "status": "connected", "enterpriseAuthorization": map[string]any{}},
		{"name": "plain", "status": "connected"},
	}}).Servers
	want := []MCPServerReport{
		{
			Name: "docs", State: MCPReportNeedsOrgSignIn, Error: "Sign in to your organization to use this server.",
			Enterprise: &marotte.MCPEnterpriseAuth{Reason: "idp-sign-in-required", ServerDescription: "Acme docs"},
		},
		{
			Name: "expired", State: MCPReportNeedsOrgSignIn, Error: "Your organization sign-in expired.",
			Enterprise: &marotte.MCPEnterpriseAuth{Reason: "idp-session-expired"},
		},
		{
			Name: "refused", State: MCPReportFailed, Error: "Your organization did not grant access.",
			Enterprise: &marotte.MCPEnterpriseAuth{Reason: "denied"},
		},
		{Name: "wiki", State: MCPReportConnected, Enterprise: &marotte.MCPEnterpriseAuth{}},
		{Name: "plain", State: MCPReportConnected},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("servers = %+v, want %+v", got, want)
	}
}

// KAS puts ignoredFields on every row kind it sends; each report carries the names as
// display text, a blank one dropped.
func TestHandleMCPStatus_CarriesIgnoredFieldsOnEveryRowKind(t *testing.T) {
	ignored := []string{"autoApprove", "disabled\x1bTool", " \x07 "}
	want := []string{"autoApprove", "disabled Tool"}
	rows := []map[string]any{
		{"name": "up", "status": "connected"},
		{"name": "down", "status": "failed", "errorMessage": "spawn ENOENT"},
		{"name": "auth", "status": "failed", "authorizationUrl": "https://example.test/oauth"},
		{"name": "off", "status": "disabled"},
		{"name": "slow", "status": "connecting"},
	}
	for _, row := range rows {
		row["ignoredFields"] = ignored
	}
	deps, _ := newEventCaptureDeps()
	var frames []capturedMCPFrame
	New(rolesOf(&mcpCaptureDeps{baseDeps: deps, frames: &frames})).HandleMCPStatus(t.Context(), "", &marotte.RPCResponse{
		Params: mustJSON(t, map[string]any{"sessionId": "s1", "servers": rows}),
	})

	if len(frames) != 1 || len(frames[0].status.Servers) != len(rows) {
		t.Fatalf("frames = %+v, want one frame of %d servers", frames, len(rows))
	}
	for _, r := range frames[0].status.Servers {
		if !reflect.DeepEqual(r.IgnoredFields, want) {
			t.Errorf("%s: IgnoredFields = %q, want %q", r.Name, r.IgnoredFields, want)
		}
	}
}

// KAS's describeConnectFailure for a refused OAuth client: errorCode client_secret_required with the client id and
// issuer, and the last authorization URL when one was shown; a row whose sign-in used a stored secret carries
// oauthClientSecret "stored".
func TestMCPStatus_ClientSecretRequiredAndStoredDecode(t *testing.T) {
	const refusal = `invalid_client. The authorization server https://auth.example refused OAuth client "marotte". If it is a confidential client, store its client secret in the MCP server's settings and retry; otherwise check that the client is allowed this sign-in flow.`
	got := recordedFrame(t, map[string]any{"sessionId": "s1", "servers": []map[string]any{
		{
			"name": "refused", "status": "failed", "failedAuthorization": false, "errorMessage": refusal,
			"authorizationUrl": "https://auth.example/authorize?state=x", "errorCode": "client_secret_required",
			"clientId": "marotte", "authorizationServer": "https://auth.example",
		},
		{"name": "stored", "status": "connected", "oauthClientSecret": "stored"},
		{"name": "plain", "status": "failed", "errorMessage": "spawn ENOENT", "errorCode": "timeout_too_low"},
	}}).Servers

	want := []MCPServerReport{
		{
			Name: "refused", State: MCPReportFailed, Error: refusal, ClientSecretRequired: true,
			AuthorizationServer: "https://auth.example",
		},
		{Name: "stored", State: MCPReportConnected, ClientSecretStored: true},
		{Name: "plain", State: MCPReportFailed, Error: "spawn ENOENT"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("servers = %+v, want %+v", got, want)
	}
}

// A connected row carries KAS's served skills, the ones it skipped and a list error; a skill with no handle is dropped.
func TestV3MCPStatusDecodesSkills(t *testing.T) {
	got := recordedFrame(t, map[string]any{"sessionId": "s1", "servers": []map[string]any{{
		"name": "docs", "status": "connected",
		"skills": []map[string]any{
			{"handle": "mcp/docs::write", "name": "write", "description": "Write docs", "uri": "skill://write"},
			{"handle": "", "name": "nameless"},
		},
		"skippedSkills":   []map[string]any{{"reason": "over-size-limit", "name": "huge", "uri": "skill://huge"}, {"reason": "invalid"}},
		"skillsListError": "timed out",
	}}}).Servers

	want := []MCPServerReport{{
		Name: "docs", State: MCPReportConnected,
		Skills:        []marotte.MCPSkillInfo{{Handle: "mcp/docs::write", Name: "write", Description: "Write docs"}},
		SkippedSkills: []marotte.MCPSkippedSkill{{Reason: "over-size-limit", Name: "huge", URI: "skill://huge"}, {Reason: "invalid"}},
		SkillsError:   "timed out",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("servers = %+v, want %+v", got, want)
	}
}
