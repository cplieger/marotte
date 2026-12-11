package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const (
	queryCanary    = "CANARY-query-token"
	metadataCanary = "CANARY-metadata-secret"
	userinfoCanary = "CANARY-userinfo"
)

// A stored URL's secret-named query values reach no served view, while every other byte of it does.
func TestServerViews_MaskSecretQueryValues(t *testing.T) {
	s, mux := newRoutedStore(t)
	created := doJSON(t, mux, http.MethodPost, "/api/mcp", &Server{
		Transport:              transportHTTP,
		Name:                   "hosted",
		URL:                    "https://mcp.example.com/x?access_token=" + queryCanary + "&a=1",
		OAuthClientID:          "client",
		OAuthClientMetadataURL: "https://meta.example.com/client.json?client_secret=" + metadataCanary,
		Enabled:                true,
	})
	if created.Code != http.StatusOK {
		t.Fatalf("POST = %d %s, want 200", created.Code, created.Body.String())
	}
	var got Server
	if err := json.Unmarshal(created.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode POST: %v", err)
	}
	for name, body := range map[string]string{
		"POST":     created.Body.String(),
		"GET list": doJSON(t, mux, http.MethodGet, "/api/mcp", nil).Body.String(),
		"GET one":  doJSON(t, mux, http.MethodGet, "/api/mcp/"+got.ID.String(), nil).Body.String(),
	} {
		if strings.Contains(body, "CANARY") {
			t.Errorf("%s body carries a stored query secret: %s", name, body)
		}
	}
	if got.URL != "https://mcp.example.com/x?access_token=***&a=1" ||
		got.OAuthClientMetadataURL != "https://meta.example.com/client.json?client_secret=***" {
		t.Errorf("served urls = %q, %q, want each secret value masked and the rest as stored", got.URL, got.OAuthClientMetadataURL)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || !strings.Contains(raw[0].URL, queryCanary) {
		t.Errorf("stored = %+v, want the url kept as typed", raw)
	}
}

// A PUT naming a URL in its served, masked form keeps the stored URL; any other URL is taken as typed.
func TestUpdate_AMaskedURLKeepsTheStoredOne(t *testing.T) {
	s := newTestStore(t)
	stored, err := s.Create(t.Context(), &Server{
		Transport:              transportHTTP,
		Name:                   "hosted",
		URL:                    "https://mcp.example.com/x?access_token=" + queryCanary,
		OAuthClientID:          "client",
		OAuthClientMetadataURL: "https://meta.example.com/client.json?client_secret=" + metadataCanary,
		Enabled:                true,
	})
	if err != nil {
		t.Fatal(err)
	}
	edit := *stored.Server
	edit.Enabled = false
	if _, err := s.update(t.Context(), stored.ID, &edit); err != nil {
		t.Fatalf("update with the served urls = %v", err)
	}
	got := s.storedServers(t)[0]
	if got.URL != "https://mcp.example.com/x?access_token="+queryCanary ||
		got.OAuthClientMetadataURL != "https://meta.example.com/client.json?client_secret="+metadataCanary {
		t.Errorf("stored urls = %q, %q, want the stored ones kept", got.URL, got.OAuthClientMetadataURL)
	}
	edit.URL = "https://mcp.example.com/x?access_token=retyped"
	edit.OAuthClientMetadataURL = "https://meta.example.com/other.json?client_secret=***"
	if _, err := s.update(t.Context(), stored.ID, &edit); err != nil {
		t.Fatalf("update with new urls = %v", err)
	}
	got = s.storedServers(t)[0]
	if got.URL != edit.URL || got.OAuthClientMetadataURL != edit.OAuthClientMetadataURL {
		t.Errorf("stored urls = %q, %q, want each taken as typed", got.URL, got.OAuthClientMetadataURL)
	}
}

// No server or provider URL holds userinfo, and the refusal does not echo it.
func TestValidate_RefusesUserinfoInEveryURL(t *testing.T) {
	withUser := func(rawURL string) string { return strings.Replace(rawURL, "://", "://u:"+userinfoCanary+"@", 1) }
	remote := func(edit func(*Server)) error {
		sv := &Server{Transport: transportHTTP, Name: "x", URL: "https://mcp.example.com/v1", OAuthClientID: "c"}
		edit(sv)
		return validate(sv)
	}
	provider := func(edit func(*IdentityProvider)) error {
		p := acme()
		edit(p)
		return validateIdentityProvider(p)
	}
	cases := map[string]struct {
		err   error
		field string
	}{
		"url": {remote(func(sv *Server) { sv.URL = withUser(sv.URL) }), fieldURL},
		"oauth_client_metadata_url": {remote(func(sv *Server) {
			sv.OAuthClientMetadataURL = withUser("https://meta.example.com/client.json")
		}), fieldOAuthClientMetadataURL},
		"oauth_redirect_uri": {remote(func(sv *Server) {
			sv.OAuthRedirectURI = withUser("http://localhost:7778/callback")
		}), fieldOAuthRedirectURI},
		"issuer":                 {provider(func(p *IdentityProvider) { p.Issuer = withUser(p.Issuer) }), fieldIDPIssuer},
		"authorization_endpoint": {provider(func(p *IdentityProvider) { p.AuthorizationEndpoint = withUser(p.AuthorizationEndpoint) }), fieldIDPAuthorizationEndpoint},
		"token_endpoint":         {provider(func(p *IdentityProvider) { p.TokenEndpoint = withUser(p.TokenEndpoint) }), fieldIDPTokenEndpoint},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fields := fieldErrors(tc.err)
			if len(fields) != 1 || fields[0].Field != tc.field {
				t.Fatalf("fields = %+v, want one refusal on %s", fields, tc.field)
			}
			if strings.Contains(fields[0].Msg, userinfoCanary) {
				t.Errorf("refusal %q echoes the userinfo", fields[0].Msg)
			}
		})
	}
}

// The provider's GET and PUT answers mask its endpoints' secret query values, and re-saving the served provider
// keeps the stored one with no sign-in reset.
func TestIdentityProviderViews_MaskSecretQueryValues(t *testing.T) {
	s, mux := newRoutedStore(t)
	logs := captureSlog(t)
	r := &recordingReset{}
	s.SetIdentityProviderChange(r.begin)
	stored := acme()
	stored.AuthorizationEndpoint = "https://login.acme.example/authorize?tenant_secret=" + queryCanary
	stored.TokenEndpoint = "https://login.acme.example/token?api_key=" + metadataCanary
	put := doJSON(t, mux, http.MethodPut, "/api/mcp/identity-provider", stored)
	if put.Code != http.StatusOK || strings.Contains(put.Body.String(), "CANARY") {
		t.Fatalf("PUT = %d %s, want 200 with no stored query secret", put.Code, put.Body.String())
	}
	get := doJSON(t, mux, http.MethodGet, "/api/mcp/identity-provider", nil)
	if strings.Contains(get.Body.String(), "CANARY") {
		t.Errorf("GET = %s, want no stored query secret", get.Body.String())
	}
	var view IdentityProviderResponse
	if err := json.Unmarshal(get.Body.Bytes(), &view); err != nil || view.Config == nil {
		t.Fatalf("decode GET %s: %v", get.Body.String(), err)
	}
	if view.Config.TokenEndpoint != "https://login.acme.example/token?api_key=***" {
		t.Errorf("served token endpoint = %q, want its secret value masked", view.Config.TokenEndpoint)
	}
	resets := r.n
	resave := doJSON(t, mux, http.MethodPut, "/api/mcp/identity-provider", view.Config)
	if resave.Code != http.StatusOK {
		t.Fatalf("re-save = %d %s, want 200", resave.Code, resave.Body.String())
	}
	if got, _ := s.getIdentityProvider(); got == nil || *got != *stored {
		t.Errorf("stored after re-saving the served provider = %+v, want %+v", got, stored)
	}
	if r.n != resets {
		t.Errorf("resets = %d, want %d: the served form names the stored recipient", r.n, resets)
	}
	if strings.Contains(logs.String(), "CANARY") {
		t.Errorf("log carries a stored query secret: %s", logs.String())
	}
}

// storedServers is the store's raw records.
func (s *Store) storedServers(t *testing.T) []*Server {
	t.Helper()
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Server, len(s.servers))
	for i, sv := range s.servers {
		out[i] = rawCopy(sv)
	}
	return out
}

// Userinfo in a URL reaches no served form, as stored or held behind a query value, and every other byte stays.
func TestMaskedURL_ReplacesUserinfo(t *testing.T) {
	for in, want := range map[string]string{
		"https://u:" + userinfoCanary + "@h.example.com/mcp":           "https://***@h.example.com/mcp",
		"https://" + userinfoCanary + "@h.example.com":                 "https://***@h.example.com",
		"https://a@b:" + userinfoCanary + "@h.example.com?api_key=k#f": "https://***@h.example.com?api_key=***#f",
		"http://localhost:7778/cb?x=a@b":                               "http://localhost:7778/cb?x=a@b",
		"https://h.example.com/p@q":                                    "https://h.example.com/p@q",
		"mailto:u@h.example.com":                                       "mailto:u@h.example.com",
	} {
		if got := MaskedURL(in); got != want {
			t.Errorf("MaskedURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// A record stored with userinfo, which no load re-checks, is served without it in every URL field, and saving the
// served form unchanged asks for the URL again rather than keeping the credential.
func TestServerViews_AStoredUserinfoIsNotServed(t *testing.T) {
	record := `{"version":1,"servers":[{"id":"aaaa","name":"hosted","transport":"http","enabled":true,` +
		`"url":"https://u:` + userinfoCanary + `@mcp.example.com/mcp","oauth_client_id":"c",` +
		`"oauth_client_metadata_url":"https://u:` + userinfoCanary + `@meta.example.com/client.json",` +
		`"oauth_redirect_uri":"http://u:` + userinfoCanary + `@localhost:7778/callback"}]}`
	dir, kas := seedStoreDir(t, record, "")
	s := openSeeded(t, dir, kas)
	mux := http.NewServeMux()
	s.RegisterRoutes(mux)

	list := doJSON(t, mux, http.MethodGet, "/api/mcp", nil)
	one := doJSON(t, mux, http.MethodGet, "/api/mcp/aaaa", nil)
	for name, body := range map[string]string{"GET list": list.Body.String(), "GET one": one.Body.String()} {
		if strings.Contains(body, userinfoCanary) {
			t.Errorf("%s body carries the stored userinfo: %s", name, body)
		}
	}
	var served Server
	if err := json.Unmarshal(one.Body.Bytes(), &served); err != nil {
		t.Fatalf("decode GET one %s: %v", one.Body.String(), err)
	}
	if served.OAuthRedirectURI != "http://***@localhost:7778/callback" {
		t.Errorf("served redirect = %q, want its userinfo masked", served.OAuthRedirectURI)
	}
	put := doJSON(t, mux, http.MethodPut, "/api/mcp/aaaa", &served)
	if put.Code != http.StatusBadRequest || !strings.Contains(put.Body.String(), "user name or password") ||
		strings.Contains(put.Body.String(), userinfoCanary) {
		t.Errorf("PUT served form = %d %s, want a 400 asking for the URL again", put.Code, put.Body.String())
	}
}
