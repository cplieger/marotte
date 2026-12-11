package mcp

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func remoteWith(metadataURL, redirect string) *Server {
	return &Server{
		Transport: transportHTTP, Name: "s", URL: "https://mcp.example/mcp",
		OAuthClientMetadataURL: metadataURL, OAuthRedirectURI: redirect,
	}
}

func TestValidate_OAuthClientMetadataURL(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "httpsWithPath", value: "https://slack.test/oauth-client.json"},
		{name: "plainHTTP", value: "http://x.test/c.json", wantErr: true},
		{name: "rootPath", value: "https://x.test/", wantErr: true},
		{name: "noPath", value: "https://x.test", wantErr: true},
		{name: "unparseable", value: "https://%zz/c.json", wantErr: true},
		{name: "controlChar", value: "https://x.test/c\x01.json", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validate(remoteWith(tc.value, ""))
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate(clientMetadataUrl=%q) err = %v, wantErr %v", tc.value, err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), fieldOAuthClientMetadataURL) {
				t.Errorf("Validate(clientMetadataUrl=%q) err = %q, want it to name %s", tc.value, err, fieldOAuthClientMetadataURL)
			}
		})
	}
}

func TestValidate_OAuthRedirectURI(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "hostPort", value: "localhost:7778"},
		{name: "portOnly", value: ":7778"},
		{name: "loopbackIP", value: "127.0.0.1:7778"},
		{name: "fullURL", value: "http://127.0.0.1:7778/oauth/callback"},
		{name: "foreignHost", value: "example.com:7778", wantErr: true},
		{name: "noPort", value: "localhost", wantErr: true},
		{name: "fullURLNoPort", value: "http://localhost/cb", wantErr: true},
		{name: "httpsScheme", value: "https://localhost:7778", wantErr: true},
		{name: "query", value: "http://localhost:7778/cb?x=1", wantErr: true},
		{name: "fragment", value: "http://localhost:7778/cb#f", wantErr: true},
		{name: "belowRelayFloor", value: ":80", wantErr: true},
		{name: "outOfRange", value: ":70000", wantErr: true},
		{name: "signedPort", value: ":+7778", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validate(remoteWith("", tc.value))
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate(redirectUri=%q) err = %v, wantErr %v", tc.value, err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), fieldOAuthRedirectURI) {
				t.Errorf("Validate(redirectUri=%q) err = %q, want it to name %s", tc.value, err, fieldOAuthRedirectURI)
			}
		})
	}
}

func TestValidate_StdioRejectsOAuthMetadataFields(t *testing.T) {
	err := validate(&Server{
		Transport: TransportStdio, Name: "s", Command: "npx",
		OAuthClientMetadataURL: "https://x.test/c.json", OAuthRedirectURI: ":7778", OAuthIssuer: "https://login.example.com",
	})
	if err == nil {
		t.Fatal("Validate(stdio with oauth metadata fields) = nil, want each rejected")
	}
	for _, field := range []string{fieldOAuthClientMetadataURL, fieldOAuthRedirectURI, fieldOAuthIssuer} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("Validate(stdio) err = %q, missing %s", err, field)
		}
	}
}

func TestUpdate_ReplacesOAuthMetadataFields(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), remoteWith("", ""))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	patch := remoteWith("https://x.test/c.json", ":7778")
	patch.OAuthIssuer = " https://login.example.com "
	if _, err := s.update(t.Context(), orig.ID, patch); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got := s.get(t.Context(), orig.ID)
	if got == nil || got.OAuthClientMetadataURL != "https://x.test/c.json" || got.OAuthRedirectURI != ":7778" ||
		got.OAuthIssuer != "https://login.example.com" {
		t.Errorf("after Update, record = %+v, want the oauth metadata fields set and the issuer trimmed", got)
	}
}

func TestSameSpec_OAuthMetadataFieldsDistinguish(t *testing.T) {
	base := remoteWith("https://x.test/a.json", ":7778")
	if !sameSpec(base, remoteWith("https://x.test/a.json", ":7778")) {
		t.Fatal("sameSpec(identical) = false")
	}
	if sameSpec(base, remoteWith("https://x.test/b.json", ":7778")) {
		t.Error("sameSpec ignored a changed oauth_client_metadata_url")
	}
	if sameSpec(base, remoteWith("https://x.test/a.json", ":7779")) {
		t.Error("sameSpec ignored a changed oauth_redirect_uri")
	}
	pinned := remoteWith("https://x.test/a.json", ":7778")
	pinned.OAuthIssuer = "https://login.example.com"
	if sameSpec(base, pinned) {
		t.Error("sameSpec ignored a changed oauth_issuer")
	}
}

func TestPersist_OAuthMetadataFieldsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	kas := filepath.Join(dir, "kas-mcp.json")
	s, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sv := remoteWith("https://x.test/c.json", "localhost:7778")
	sv.OAuthIssuer = "https://login.example.com"
	if _, err := s.Create(t.Context(), sv); err != nil {
		t.Fatalf("Create: %v", err)
	}
	reloaded, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("reload New: %v", err)
	}
	list := reloaded.list(t.Context())
	if len(list) != 1 || list[0].OAuthClientMetadataURL != "https://x.test/c.json" || list[0].OAuthRedirectURI != "localhost:7778" ||
		list[0].OAuthIssuer != "https://login.example.com" {
		t.Errorf("reloaded = %+v, want the oauth metadata fields and the issuer", list)
	}
}

func remoteWithScopes(scopes ...string) *Server {
	sv := remoteWith("", "")
	sv.OAuthScopes = scopes
	return sv
}

// KAS joins the list with a space, so each entry must be one RFC 6749 section 3.3 scope-token.
func TestValidate_OAuthScopes(t *testing.T) {
	tooMany := make([]string, maxOAuthScopes+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("s%d", i)
	}
	cases := []struct {
		name    string
		scopes  []string
		wantErr bool
	}{
		{name: "plainTokens", scopes: []string{"repo", "offline_access", "https://graph.example/.default"}},
		{name: "absent", scopes: nil},
		{name: "atTheLengthCap", scopes: []string{strings.Repeat("a", oauthScopeMax)}},
		{name: "innerSpace", scopes: []string{"read write"}, wantErr: true},
		{name: "doubleQuote", scopes: []string{`re"ad`}, wantErr: true},
		{name: "backslash", scopes: []string{`re\ad`}, wantErr: true},
		{name: "empty", scopes: []string{""}, wantErr: true},
		{name: "controlChar", scopes: []string{"re\x01ad"}, wantErr: true},
		{name: "nonASCII", scopes: []string{"lectüre"}, wantErr: true},
		{name: "overTheLengthCap", scopes: []string{strings.Repeat("a", oauthScopeMax+1)}, wantErr: true},
		{name: "overTheCountCap", scopes: tooMany, wantErr: true},
		{name: "duplicate", scopes: []string{"read", "read"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validate(remoteWithScopes(tc.scopes...))
			if (err != nil) != tc.wantErr {
				t.Fatalf("validate(oauth_scopes=%q) err = %v, wantErr %v", tc.scopes, err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), fieldOAuthScopes) {
				t.Errorf("validate(oauth_scopes=%q) err = %q, want it to name %s", tc.scopes, err, fieldOAuthScopes)
			}
		})
	}
}

func TestValidate_OAuthScopesRefusedOffRemote(t *testing.T) {
	for name, sv := range map[string]*Server{
		"stdio":    {Transport: TransportStdio, Name: "s", Command: "npx", OAuthScopes: []string{"read"}},
		"registry": {Transport: transportRegistry, Name: "s", OAuthScopes: []string{"read"}},
	} {
		t.Run(name, func(t *testing.T) {
			fields := fieldErrors(validate(sv))
			if !slices.ContainsFunc(fields, func(fe fieldError) bool { return fe.Field == fieldOAuthScopes }) {
				t.Errorf("validate(%s with oauth_scopes) fields = %+v, want one naming %s", name, fields, fieldOAuthScopes)
			}
		})
	}
}

func TestUpdate_OAuthScopesReplaceAndClear(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), remoteWithScopes("read"))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.update(t.Context(), orig.ID, remoteWithScopes("read", "write")); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := s.get(t.Context(), orig.ID); got == nil || !slices.Equal(got.OAuthScopes, []string{"read", "write"}) {
		t.Fatalf("after Update, record = %+v, want oauth_scopes [read write]", got)
	}
	if _, err := s.update(t.Context(), orig.ID, remoteWithScopes()); err != nil {
		t.Fatalf("clearing Update: %v", err)
	}
	if got := s.get(t.Context(), orig.ID); got == nil || len(got.OAuthScopes) != 0 {
		t.Errorf("after a clearing Update, record = %+v, want no oauth_scopes", got)
	}
}

// A refused redirect names what is wrong without echoing the value.
func TestValidateOAuthRedirectURI_DoesNotEchoTheValue(t *testing.T) {
	for _, v := range []string{"pr1v4t3.example:7778", "localhost:pr1v4t3"} {
		if err := validateOAuthRedirectURI(v); err == nil || strings.Contains(err.Error(), "pr1v4t3") {
			t.Errorf("validateOAuthRedirectURI(%q) = %v, want a refusal without the value", v, err)
		}
	}
}

// KAS's isHttpsOrHttpLoopbackUrl holds oauth.issuer on every mode; userinfo never matches a discovered issuer, and
// RFC 8414 section 2 gives an issuer no query or fragment.
func TestValidate_OAuthIssuer(t *testing.T) {
	withIssuer := func(issuer string) *Server {
		sv := remoteWith("", "")
		sv.OAuthIssuer = issuer
		return sv
	}
	for _, tc := range []struct {
		srv       *Server
		name      string
		wantField string
	}{
		{name: "https", srv: withIssuer("https://login.example.com/tenant/v2.0")},
		{name: "localhost", srv: withIssuer("http://localhost:8080/realms/dev")},
		{name: "ipv4Loopback", srv: withIssuer("http://127.0.0.1:9000")},
		{name: "ipv6Loopback", srv: withIssuer("http://[::1]:9000")},
		{name: "httpElsewhere", srv: withIssuer("http://login.example.com"), wantField: fieldOAuthIssuer},
		{name: "notAURL", srv: withIssuer("login.example.com"), wantField: fieldOAuthIssuer},
		{name: "oversize", srv: withIssuer("https://login.example.com/" + strings.Repeat("a", urlMax)), wantField: fieldOAuthIssuer},
		{name: "controlChar", srv: withIssuer("https://login.example.com/\x01"), wantField: fieldOAuthIssuer},
		{name: "userinfo", srv: withIssuer("https://user:pw@login.example.com"), wantField: fieldOAuthIssuer},
		{name: "query", srv: withIssuer("https://login.example.com/tenant/v2.0?p=signin"), wantField: fieldOAuthIssuer},
		{name: "emptyQuery", srv: withIssuer("https://login.example.com/?"), wantField: fieldOAuthIssuer},
		{name: "fragment", srv: withIssuer("https://login.example.com/tenant#top"), wantField: fieldOAuthIssuer},
		{name: "explicitPort", srv: withIssuer("https://login.example.com:8443/tenant")},
		{name: "portOutOfRange", srv: withIssuer("https://login.example.com:84430/tenant"), wantField: fieldOAuthIssuer},
		{name: "portZero", srv: withIssuer("https://login.example.com:0"), wantField: fieldOAuthIssuer},
		{name: "stdio", srv: &Server{Transport: TransportStdio, Name: "s", Command: "npx", OAuthIssuer: "https://login.example.com"}, wantField: fieldOAuthIssuer},
		{name: "registry", srv: &Server{Transport: transportRegistry, Name: "s", OAuthIssuer: "https://login.example.com"}, wantField: fieldOAuthIssuer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := fieldErrors(validate(tc.srv))
			if tc.wantField == "" {
				if len(got) != 0 {
					t.Errorf("validate(oauth_issuer %q) = %+v, want no error", tc.srv.OAuthIssuer, got)
				}
				return
			}
			if len(got) != 1 || got[0].Field != tc.wantField {
				t.Errorf("validate(oauth_issuer %q) = %+v, want one %q error", tc.srv.OAuthIssuer, got, tc.wantField)
			}
		})
	}
}

// KAS: `oauth.mode "client-credentials" needs oauth.clientId and oauth.issuer`, and it ignores a redirect URI there
// and an issuer beside enterprise.
func TestValidate_ClientCredentials(t *testing.T) {
	cc := func(clientID, issuer, redirect string) *Server {
		sv := remoteWith("", redirect)
		sv.OAuthMode, sv.OAuthClientID, sv.OAuthIssuer = oauthModeClientCredentials, clientID, issuer
		return sv
	}
	enterpriseWithIssuer := remoteWith("", "")
	enterpriseWithIssuer.OAuthMode, enterpriseWithIssuer.OAuthIssuer = oauthModeEnterprise, "https://login.example.com"
	for _, tc := range []struct {
		srv        *Server
		name       string
		wantFields []string
		wantText   string
	}{
		{name: "both", srv: cc("cid", "https://login.example.com", "")},
		{
			name: "noClientID", srv: cc("", "https://login.example.com", ""), wantFields: []string{fieldOAuthClientID},
			wantText: "oauth_client_id required with oauth_mode client-credentials",
		},
		{
			name: "noIssuer", srv: cc("cid", "", ""), wantFields: []string{fieldOAuthIssuer},
			wantText: "oauth_issuer required with oauth_mode client-credentials",
		},
		{name: "neither", srv: cc("", "", ""), wantFields: []string{fieldOAuthClientID, fieldOAuthIssuer}},
		{
			name: "redirect", srv: cc("cid", "https://login.example.com", "localhost:7778"), wantFields: []string{fieldOAuthRedirectURI},
			wantText: "oauth_redirect_uri cannot be set with oauth_mode client-credentials",
		},
		{
			name: "issuerBesideEnterprise", srv: enterpriseWithIssuer, wantFields: []string{fieldOAuthIssuer},
			wantText: "oauth_issuer cannot be set with oauth_mode enterprise",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := fieldErrors(validate(tc.srv))
			fields := make([]string, len(got))
			for i, fe := range got {
				fields[i] = fe.Field
			}
			if !slices.Equal(fields, tc.wantFields) {
				t.Errorf("validate fields = %+v, want %v", got, tc.wantFields)
			}
			if tc.wantText != "" && (len(got) != 1 || !strings.Contains(got[0].Msg, tc.wantText)) {
				t.Errorf("validate = %+v, want a message containing %q", got, tc.wantText)
			}
		})
	}
}

func TestCreate_TrimsTheOAuthIssuer(t *testing.T) {
	s := newTestStore(t)
	sv := remoteWith("", "")
	sv.OAuthIssuer = " https://login.example.com "
	got, err := s.Create(t.Context(), sv)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.OAuthIssuer != "https://login.example.com" {
		t.Errorf("stored oauth_issuer = %q, want it trimmed", got.OAuthIssuer)
	}
}
