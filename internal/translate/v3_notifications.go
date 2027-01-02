package translate

// v3 _kiro/* notification handlers whose payloads are reshaped from their v2 _kiro.dev/*
// counterparts. Shape-compatible ones reuse the v2 handlers through the dispatch table.

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
)

// unstatedFailureReason stands in for an errorMessage KAS left empty: every surface
// appends the reason to a lead, so an empty one renders a bare colon.
const unstatedFailureReason = "the server did not report a reason"

// v3MCPStatus is the _kiro/mcp/status payload: one list keyed by a status enum, replacing
// v2's per-server notifications.
type v3MCPStatus struct {
	SessionID marotte.SessionID `json:"sessionId"`
	// Present only while the organization sets an MCP registry; "registry" mode drops every
	// server that is not a registry entry.
	AccessMode string `json:"accessMode"`
	// IdentityProvider is absent while KAS has no organization provider configured.
	IdentityProvider *v3IdentityProvider `json:"identityProvider"`
	Servers          []v3MCPServer       `json:"servers"`
	Filtered         []string            `json:"accessModeFilteredServers"`
	Unresolved       []string            `json:"unresolvedRegistryServers"`
	RegistryServers  []v3RegistryServer  `json:"registryServers"`
}

// v3IdentityProvider is the frame's organization sign-in: {state, issuer, displayName, account?}, or
// {state: "invalid-config", errorMessage}.
type v3IdentityProvider struct {
	State        string `json:"state"`
	Issuer       string `json:"issuer"`
	DisplayName  string `json:"displayName"`
	Account      string `json:"account"`
	ErrorMessage string `json:"errorMessage"`
}

// status is the provider block through the display-text door; nil for an absent block or one with no state.
func (p *v3IdentityProvider) status() *marotte.MCPIdentityProviderStatus {
	if p == nil || p.State == "" {
		return nil
	}
	return &marotte.MCPIdentityProviderStatus{
		State:       marotte.MCPIdentityProviderState(displayText(p.State)),
		Issuer:      displayText(p.Issuer),
		DisplayName: displayText(p.DisplayName),
		Account:     displayText(p.Account),
		Error:       unshown(idpInvalidConfigReason, p.ErrorMessage),
	}
}

// Enabled reports whether it is running.
type v3RegistryServer struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// mcpAccessModeRegistry is the access mode under which KAS runs registry entries only.
const mcpAccessModeRegistry = "registry"

// nil outside registry mode.
func (s *v3MCPStatus) registry() *marotte.GovernanceMCPRegistry {
	if s.AccessMode != mcpAccessModeRegistry {
		return nil
	}
	r := &marotte.GovernanceMCPRegistry{
		Servers:    make([]marotte.GovernanceRegistryServer, 0, len(s.RegistryServers)),
		Filtered:   nonNilStrings(s.Filtered),
		Unresolved: nonNilStrings(s.Unresolved),
	}
	for _, rs := range s.RegistryServers {
		if rs.Name == "" {
			continue
		}
		r.Servers = append(r.Servers, marotte.GovernanceRegistryServer{
			Name:        rs.Name,
			Version:     displayText(rs.Version),
			Description: displayText(rs.Description),
			Enabled:     rs.Enabled,
		})
	}
	return r
}

func nonNilStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// The failure classes a report carries in place of KAS's errorMessage, which is the server's or KAS's own text and can
// echo a header or token it was sent.
const (
	// credentialsRejectedReason is a server KAS marks failedAuthorization with no authorization URL: the remedy is
	// editing its headers or token, not signing in.
	credentialsRejectedReason = "the server rejected its credentials (check its headers or token)" //nolint:gosec // G101: a failure sentence, not a credential
	clientRefusedReason       = "the authorization server refused the OAuth client (if it is a confidential client, store its client secret and retry)"
	refreshFailedReason       = "the saved sign-in could not be refreshed"
	oauthCodeReason           = "the authorization server answered "
	configRefusedReason       = "kiro-cli refused the server's configuration"
	failedReason              = "kiro-cli could not connect the server"
	idpInvalidConfigReason    = "kiro-cli refused the organization provider's configuration"
	skillsListFailedReason    = "the server's skills could not be listed"
)

// enterpriseReasons are the classes of KAS's reasons for a failed server that signs in through the organization
// provider; any other reason is orgSignInFailedReason.
var enterpriseReasons = map[string]string{
	"idp-not-configured":   "no organization sign-in is configured for this server",
	"idp-sign-in-required": "sign in to your organization to use this server",
	"idp-session-expired":  "your organization sign-in expired",
	"denied":               "your organization did not grant access to this server",
	"unsupported":          "this server cannot sign in through your organization",
}

const orgSignInFailedReason = "the organization sign-in failed for this server"

// oauthErrorCodes are the registered OAuth error codes (RFC 6749 sections 4.1.2.1 and 5.2, RFC 6750 section 3.1),
// shown as they are: a bare one is the whole errorMessage, and the list holds no other text.
var oauthErrorCodes = []string{
	"invalid_request", "invalid_client", "invalid_grant", "unauthorized_client", "unsupported_grant_type",
	"invalid_scope", "access_denied", "unsupported_response_type", "server_error", "temporarily_unavailable",
	"invalid_token", "insufficient_scope",
}

// unshown is the class with the size of the message it stands for, "" for no message.
func unshown(class, msg string) string {
	if strings.TrimSpace(msg) == "" {
		return ""
	}
	return fmt.Sprintf("%s (kiro-cli's message, %d bytes, is not shown)", class, len(msg))
}

// v3MCPServer is one entry in the _kiro/mcp/status servers list. connected carries the
// tool, prompt and resource lists; failed carries errorMessage, failedAuthorization and,
// for OAuth sign-in, authorizationUrl. KAS reports its internal "unavailable" as failed.
// Every state may carry ignoredFields, the config keys KAS read and did not use, and
// authType, "oauth" on a server KAS signs in through OAuth.
type v3MCPServer struct {
	// EnterpriseAuthorization is present on a server signing in through the organization provider: empty when
	// connected, {reason, serverDescription?} when failed.
	EnterpriseAuthorization *v3EnterpriseAuthorization `json:"enterpriseAuthorization"`
	Meta                    v3MCPServerMeta            `json:"_meta"`
	// AuthorizationServer is the issuer a failed row names on client_secret_required and on a refused stored client
	// secret; it classifies the row and is never shown. OAuthClientSecret is "stored" when the sign-in used a stored
	// client secret.
	AuthorizationServer string                  `json:"authorizationServer"`
	Status              string                  `json:"status"`
	ErrorMessage        string                  `json:"errorMessage"`
	ErrorCode           string                  `json:"errorCode"`
	AuthorizationURL    string                  `json:"authorizationUrl"`
	AuthType            string                  `json:"authType"`
	Name                string                  `json:"name"`
	OAuthClientSecret   string                  `json:"oauthClientSecret"`
	SkillsListError     string                  `json:"skillsListError"`
	IgnoredFields       []string                `json:"ignoredFields"`
	Prompts             []v3MCPPrompt           `json:"prompts"`
	Resources           []v3MCPResource         `json:"resources"`
	ResourceTemplates   []v3MCPResourceTemplate `json:"resourceTemplates"`
	Skills              []v3MCPSkill            `json:"skills"`
	SkippedSkills       []v3MCPSkippedSkill     `json:"skippedSkills"`
	Tools               []struct {
		Name string `json:"name"`
	} `json:"tools"`
	FailedAuthorization bool `json:"failedAuthorization"`
}

type v3MCPSkill struct {
	Handle      string `json:"handle"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type v3MCPSkippedSkill struct {
	Reason string `json:"reason"`
	Name   string `json:"name"`
	URI    string `json:"uri"`
}

type v3EnterpriseAuthorization struct {
	Reason            string `json:"reason"`
	ServerDescription string `json:"serverDescription"`
}

// needsOrgSignIn reports whether the organization sign-in, not the server, is the remedy: KAS's two reasons for a
// provider with no session or an expired one.
func (e *v3EnterpriseAuthorization) needsOrgSignIn() bool {
	return e != nil && (e.Reason == "idp-sign-in-required" || e.Reason == "idp-session-expired")
}

func (e *v3EnterpriseAuthorization) auth() *marotte.MCPEnterpriseAuth {
	if e == nil {
		return nil
	}
	return &marotte.MCPEnterpriseAuth{Reason: e.Reason, ServerDescription: displayText(e.ServerDescription)}
}

// v3MCPServerMeta is an entry's _meta.kiro.resource.source provenance stamp.
type v3MCPServerMeta struct {
	Kiro struct {
		Resource struct {
			Source struct {
				Origin string `json:"origin"`
				Root   string `json:"root"`
				Power  struct {
					Name string `json:"name"`
				} `json:"power"`
			} `json:"source"`
		} `json:"resource"`
	} `json:"kiro"`
}

func (s *v3MCPServer) source() marotte.MCPSource {
	src := s.Meta.Kiro.Resource.Source
	return marotte.MCPSource{Origin: src.Origin, Root: src.Root, Power: src.Power.Name}
}

// entraCodeRe is the error code Microsoft Entra ID puts into its error description, which KAS passes on.
var entraCodeRe = regexp.MustCompile(`\bAADSTS\d+\b`)

// entraReasons says what to repair for each Entra code KAS has guidance for (kiro-cli 3.14.0 acp-server.js
// entraSignInGuidance).
var entraReasons = map[string]string{
	"AADSTS9010010": "Microsoft Entra ID accepts only the API that the requested scope belongs to. Set oauthScopes in the server's configuration to that API's scope, such as api://<app-id>/.default, and oauth.resource, if it is there, to api://<app-id> (AADSTS9010010)",
	"AADSTS90009":   "the OAuth client is the API's own application in Microsoft Entra ID. Register a separate client application that may use the API, and enter its application (client) ID as the server's OAuth client ID (AADSTS90009)",
	"AADSTS65001":   "nobody has allowed this OAuth client to use the API. Grant the client application consent to the API's scope in Microsoft Entra ID, which an administrator can do for everybody, then sign in again (AADSTS65001)",
	"AADSTS9002327": "Microsoft Entra ID has Kiro's redirect URIs under the wrong platform. Register them under \"Mobile and desktop applications\", not \"Single-page application\" (AADSTS9002327)",
	"AADSTS7000218": "Microsoft Entra ID asks this OAuth client for a secret. Turn on \"Allow public client flows\" for the client application in Entra ID, or store its client secret for this server (AADSTS7000218)",
}

// entraReason is the sentence for the Entra code the errorMessage names, "" for none marotte knows and for a server
// that signs in through the organization, whose registration is not the person's to repair.
func (s *v3MCPServer) entraReason() string {
	if s.EnterpriseAuthorization != nil {
		return ""
	}
	return entraReasons[entraCodeRe.FindString(s.ErrorMessage)]
}

// failureReason is the failed server's class; the errorMessage is read here only to classify it.
func (s *v3MCPServer) failureReason() string {
	msg := strings.TrimSpace(s.ErrorMessage)
	switch {
	case s.ErrorCode == "client_secret_required" || s.AuthorizationServer != "":
		return clientRefusedReason
	case s.EnterpriseAuthorization != nil && s.EnterpriseAuthorization.Reason != "":
		if r, ok := enterpriseReasons[s.EnterpriseAuthorization.Reason]; ok {
			return r
		}
		if msg == "" {
			return orgSignInFailedReason
		}
		return unshown(orgSignInFailedReason, s.ErrorMessage)
	case s.FailedAuthorization:
		if msg == "" || strings.EqualFold(msg, "unauthorized") {
			return credentialsRejectedReason
		}
		return unshown(credentialsRejectedReason, s.ErrorMessage)
	case msg == "":
		return unstatedFailureReason
	case slices.Contains(oauthErrorCodes, msg):
		return oauthCodeReason + msg
	}
	if m := refreshFailedRe.FindStringSubmatch(msg); m != nil {
		if m[1] == "" {
			return refreshFailedReason + " (token endpoint could not be reached)"
		}
		return refreshFailedReason + " (token endpoint answered " + m[1] + ")"
	}
	if strings.HasPrefix(msg, "Invalid MCP server configuration") {
		return unshown(configRefusedReason, s.ErrorMessage)
	}
	return unshown(failedReason, s.ErrorMessage)
}

// mcpAuthTypeOAuth is the authType of a server KAS signs in through OAuth.
const mcpAuthTypeOAuth = "oauth"

// refreshFailedRe is a saved sign-in KAS could not refresh and keeps, since a later try can succeed: the token
// endpoint's status, or no group for "could not be reached". From kiro-cli 3.12.0 the sentence says only that. A
// refused refresh becomes invalid_grant, and KAS then asks for a new sign-in itself. The kascap refresh census pins
// both.
var refreshFailedRe = regexp.MustCompile(`could not be refreshed \(token endpoint (?:answered (\d{3})|could not be reached)`)

// goneTokenEndpoint are the answers of a token endpoint that is no longer there. KAS keeps the saved sign-in over them,
// but no retry brings the endpoint back, and a new sign-in reads the provider's addresses again.
var goneTokenEndpoint = []string{"404", "410"}

// savedSignInRefusals are the bare OAuth error codes that refuse the saved sign-in itself, which only signing in again
// cures: a refused or expired grant (RFC 6749 section 5.2 invalid_grant), a rejected token (RFC 6750 section 3.1
// invalid_token) and a denied authorization (RFC 6749 section 4.1.2.1 access_denied). Any other code names the
// configuration or a passing outage, so the server stays failed with it as the reason.
var savedSignInRefusals = []string{"invalid_grant", "invalid_token", "access_denied"}

// waitsForSignIn reports whether KAS wants this failed server signed in again: it sent an authorization URL, or it
// refused the saved sign-in of a server it signs in through OAuth, which no retry cures.
func (s *v3MCPServer) waitsForSignIn() bool {
	return s.AuthorizationURL != "" || (s.AuthType == mcpAuthTypeOAuth && s.refusedSavedSignIn())
}

func (s *v3MCPServer) refusedSavedSignIn() bool {
	msg := strings.TrimSpace(s.ErrorMessage)
	if m := refreshFailedRe.FindStringSubmatch(msg); m != nil {
		return slices.Contains(goneTokenEndpoint, m[1])
	}
	return slices.Contains(savedSignInRefusals, msg)
}

// v3MCPPrompt mirrors one prompt entry in a connected server's status. promptName is the MCP
// prompt's own name; name is the display title.
type v3MCPPrompt struct {
	Name        string `json:"name"`
	PromptName  string `json:"promptName"`
	Description string `json:"description"`
}

type v3MCPResource struct {
	Name        string `json:"name"`
	URI         string `json:"uri"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

type v3MCPResourceTemplate struct {
	Name        string `json:"name"`
	URITemplate string `json:"uriTemplate"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

// MCPReportState is how one server stands in its session's _kiro/mcp/status frame.
type MCPReportState uint8

const (
	// MCPReportConnecting is transient: the session's previous entry for the server stands.
	MCPReportConnecting MCPReportState = iota
	// MCPReportConnected is a running server, reported with the four lists it offers.
	MCPReportConnected
	// MCPReportNeedsAuth is a failed server KAS wants signed in again: it sent an authorization URL, or it refused
	// the server's saved sign-in.
	MCPReportNeedsAuth
	// MCPReportFailed is a server that failed for any other reason, carried in Error.
	MCPReportFailed
	// MCPReportDisabled is a server KAS reports switched off.
	MCPReportDisabled
	// MCPReportNeedsOrgSignIn is a failed server waiting on the organization sign-in, its reason in Error.
	MCPReportNeedsOrgSignIn
)

// MCPServerReport is one server as its session's frame reports it. Error is set for
// MCPReportFailed and MCPReportNeedsOrgSignIn, and for MCPReportNeedsAuth when the last sign-in failed for a reason a
// new one alone does not cure; the four lists for MCPReportConnected.
// Enterprise is set on a server signing in through the organization provider, empty when connected.
// IgnoredFields, in any state, names the config keys KAS reported it did not use.
type MCPServerReport struct {
	Enterprise        *marotte.MCPEnterpriseAuth
	Source            marotte.MCPSource
	SkillsError       string
	Error             string
	Name              string
	IgnoredFields     []string
	Prompts           []marotte.MCPPromptInfo
	Resources         []marotte.MCPResourceInfo
	ResourceTemplates []marotte.MCPResourceTemplateInfo
	Skills            []marotte.MCPSkillInfo
	SkippedSkills     []marotte.MCPSkippedSkill
	Tools             []string
	State             MCPReportState
	// ClientSecretRequired marks a failure whose remedy is storing the OAuth client's secret, not a sign-in: the authorization server refused the client or its stored secret.
	ClientSecretRequired bool
	ClientSecretStored   bool
}

// MCPSessionStatus is one session's whole _kiro/mcp/status frame: every server the session
// binds, so a server it omits is no longer the session's.
type MCPSessionStatus struct {
	// Registry is nil outside registry mode.
	Registry *marotte.GovernanceMCPRegistry
	// IdentityProvider is the engine's organization sign-in, nil when KAS has no provider.
	IdentityProvider *marotte.MCPIdentityProviderStatus
	Servers          []MCPServerReport
}

// DecodeMCPIdentityProvider reads a _kiro/mcp/status frame's organization sign-in, for a frame no session view
// records (an observer pass's); ok is false for a frame that does not decode.
func DecodeMCPIdentityProvider(msg *marotte.RPCResponse) (status *marotte.MCPIdentityProviderStatus, ok bool) {
	p, ok := unmarshalParams[v3MCPStatus](msg, "mcp/status")
	if !ok {
		return nil, false
	}
	return p.IdentityProvider.status(), true
}

// HandleMCPStatus hands a session's _kiro/mcp/status frame to the recorder whole. Under
// sessionScopedMcpStatus every frame names its session; one that does not is dropped.
func (t *Translator) HandleMCPStatus(ctx context.Context, _ marotte.ChatID, msg *marotte.RPCResponse) {
	p, ok := unmarshalParams[v3MCPStatus](msg, "mcp/status")
	if !ok {
		return
	}
	if p.SessionID == "" {
		slog.Debug("mcp/status with no sessionId, dropped")
		return
	}
	status := MCPSessionStatus{
		Registry: p.registry(), IdentityProvider: p.IdentityProvider.status(),
		Servers: make([]MCPServerReport, 0, len(p.Servers)),
	}
	for i := range p.Servers {
		if r, ok := p.Servers[i].report(); ok {
			status.Servers = append(status.Servers, r)
		}
	}
	t.mcp.RecordSessionStatus(ctx, p.SessionID, status)
}

func (s *v3MCPServer) report() (MCPServerReport, bool) {
	if s.Name == "" {
		return MCPServerReport{}, false
	}
	r := MCPServerReport{
		Name: s.Name, Source: s.source(), Enterprise: s.EnterpriseAuthorization.auth(), IgnoredFields: displayNames(s.IgnoredFields),
		ClientSecretStored: s.OAuthClientSecret == "stored",
	}
	switch s.Status {
	case "connected":
		r.State = MCPReportConnected
		r.Tools, r.Prompts = mcpToolNames(s.Tools), mcpPrompts(s.Prompts)
		r.Resources, r.ResourceTemplates = mcpResources(s.Resources), mcpResourceTemplates(s.ResourceTemplates)
		r.Skills, r.SkippedSkills, r.SkillsError = mcpSkills(s.Skills), mcpSkippedSkills(s.SkippedSkills), unshown(skillsListFailedReason, s.SkillsListError)
	case "failed":
		// Sign-in outranks failedAuthorization: an OAuth server needing sign-in carries both. A refused client or
		// stored secret outranks sign-in, since a sign-in fails the same way until its secret is stored again.
		switch {
		case s.ErrorCode == "client_secret_required" || s.AuthorizationServer != "":
			// A refused stored secret can carry failedAuthorization; its remedy is the secret, not headers or a token.
			r.State, r.Error, r.ClientSecretRequired = MCPReportFailed, cmp.Or(s.entraReason(), s.failureReason()), true
		case s.waitsForSignIn():
			r.State, r.Error = MCPReportNeedsAuth, s.entraReason()
		case s.EnterpriseAuthorization.needsOrgSignIn():
			r.State, r.Error = MCPReportNeedsOrgSignIn, s.failureReason()
		default:
			r.State, r.Error = MCPReportFailed, cmp.Or(s.entraReason(), s.failureReason())
		}
	case "disabled":
		r.State = MCPReportDisabled
	default:
		r.State = MCPReportConnecting
	}
	return r, true
}

// displayNames runs each name through displayText, dropping the ones left blank. KAS bounds
// ignoredFields at 20 names of 64 characters, so no cap is added here.
func displayNames(in []string) []string {
	var out []string
	for _, n := range in {
		if n = strings.TrimSpace(displayText(n)); n != "" {
			out = append(out, n)
		}
	}
	return out
}

func mcpToolNames(tools []struct {
	Name string `json:"name"`
},
) []string {
	if len(tools) == 0 {
		return nil
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool.Name != "" {
			names = append(names, tool.Name)
		}
	}
	return names
}

// mcpPrompts maps the wire prompt entries to the marotte discovery type, dropping entries
// with no promptName, which no MCP server can serve.
func mcpPrompts(in []v3MCPPrompt) []marotte.MCPPromptInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]marotte.MCPPromptInfo, 0, len(in))
	for _, p := range in {
		if p.PromptName == "" {
			continue
		}
		out = append(out, marotte.MCPPromptInfo{Name: p.Name, Description: p.Description})
	}
	return out
}

// mcpResources maps the wire resource entries to the marotte discovery type,
// dropping entries with no uri (unaddressable).
func mcpResources(in []v3MCPResource) []marotte.MCPResourceInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]marotte.MCPResourceInfo, 0, len(in))
	for _, res := range in {
		if res.URI == "" {
			continue
		}
		out = append(out, marotte.MCPResourceInfo{Name: res.Name, URI: res.URI, Description: res.Description, MimeType: res.MimeType})
	}
	return out
}

// mcpSkills maps the served skills, dropping one with no handle, which the agent cannot load.
func mcpSkills(in []v3MCPSkill) []marotte.MCPSkillInfo {
	var out []marotte.MCPSkillInfo
	for _, sk := range in {
		if sk.Handle == "" {
			continue
		}
		out = append(out, marotte.MCPSkillInfo{Handle: displayText(sk.Handle), Name: displayText(sk.Name), Description: displayText(sk.Description)})
	}
	return out
}

func mcpSkippedSkills(in []v3MCPSkippedSkill) []marotte.MCPSkippedSkill {
	if len(in) == 0 {
		return nil
	}
	out := make([]marotte.MCPSkippedSkill, 0, len(in))
	for _, sk := range in {
		out = append(out, marotte.MCPSkippedSkill{Reason: displayText(sk.Reason), Name: displayText(sk.Name), URI: displayText(sk.URI)})
	}
	return out
}

func mcpResourceTemplates(in []v3MCPResourceTemplate) []marotte.MCPResourceTemplateInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]marotte.MCPResourceTemplateInfo, 0, len(in))
	for _, res := range in {
		if res.URITemplate == "" {
			continue
		}
		out = append(out, marotte.MCPResourceTemplateInfo{Name: res.Name, URITemplate: res.URITemplate, Description: res.Description, MimeType: res.MimeType})
	}
	return out
}

// _kiro/sessions/changed has no consumer: on v3 subagents are tool calls, not sessions.
// The runtime dispatch noops it.
