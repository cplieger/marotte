package mcp

// Coverage for the pasted-block path: the translation of a publisher README's
// JSON into marotte records, the three-way key classification, and the batch
// create the HTTP route drives.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

// postImport drives POST /api/mcp/import with a raw JSON body, so the tests
// exercise the real decode boundary rather than calling the translator directly
// (an unknown key is only interesting because it survives to a 400).
func postImport(t *testing.T, mux http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/import",
		bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

type importResponse struct {
	Results []importResult `json:"results"`
	Notes   []importNote   `json:"notes"`
}

// noteLines renders notes one per line as "key: text", the order and words the paste box shows.
func noteLines(notes []importNote) string {
	lines := make([]string, len(notes))
	for i, n := range notes {
		lines[i] = n.Key + ": " + n.Text
	}
	return strings.Join(lines, "\n")
}

func decodeImport(t *testing.T, rec *httptest.ResponseRecorder) importResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("import status = %d, body %s", rec.Code, rec.Body.String())
	}
	var out importResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode import response: %v (body %s)", err, rec.Body.String())
	}
	return out
}

// The GitHub MCP server's README block, verbatim in shape: a stdio npx server
// with a token env var whose placeholder value is what the publisher printed.
const githubReadmeBlock = `{
  "mcpServers": {
    "github": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-github"],
      "env": {
        "GITHUB_PERSONAL_ACCESS_TOKEN": "<YOUR_TOKEN>"
      }
    }
  }
}`

func TestImport_PublisherBlockRoundTripsIntoTheStore(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, githubReadmeBlock))
	if len(got.Results) != 1 || got.Results[0].Name != "github" ||
		got.Results[0].Outcome != importCreated {
		t.Fatalf("results = %#v, want one created github", got.Results)
	}
	if len(got.Notes) != 0 {
		t.Errorf("notes = %#v, want none for a clean block", got.Notes)
	}

	list := s.list(t.Context())
	if len(list) != 1 {
		t.Fatalf("stored servers = %d, want 1", len(list))
	}
	sv := list[0]
	if sv.Transport != TransportStdio {
		t.Errorf("transport = %q, want stdio (inferred from command)", sv.Transport)
	}
	if sv.Command != "npx" {
		t.Errorf("command = %q", sv.Command)
	}
	if want := []string{"-y", "@modelcontextprotocol/server-github"}; len(sv.Args) != 2 ||
		sv.Args[0] != want[0] || sv.Args[1] != want[1] {
		t.Errorf("args = %#v, want %#v", sv.Args, want)
	}
	if len(sv.Env) != 1 || sv.Env[0].Name != "GITHUB_PERSONAL_ACCESS_TOKEN" {
		t.Fatalf("env = %#v", sv.Env)
	}
	if sv.Env[0].Value != secretMask {
		t.Errorf("env value = %q, want the mask on a public read", sv.Env[0].Value)
	}
	if !sv.Enabled {
		t.Error("a pasted server with no disabled flag should be enabled")
	}
	if !sv.Prewarm {
		t.Error("an npx server should default to prewarm, matching the npm form")
	}

	// The value the publisher printed is what got stored, not the mask.
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].Env[0].Value != "<YOUR_TOKEN>" {
		t.Errorf("raw env = %#v, want the pasted placeholder", raw)
	}
}

func TestImport_MultiServerBlockInstallsEveryEntry(t *testing.T) {
	s, mux := newRoutedStore(t)

	// Two servers of different transports in one block, which is what a README
	// listing a local and a hosted option hands over. `type` decides http vs
	// sse; a "streamable-http" hint normalises to http.
	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {
	    "github":  {"command":"npx","args":["-y","@modelcontextprotocol/server-github"]},
	    "linear":  {"type":"streamable-http","url":"https://mcp.linear.app/mcp",
	                "headers":{"Authorization":"Bearer abc"}},
	    "legacyish":{"type":"sse","url":"https://sse.example.com/mcp"}
	  }
	}`))

	if len(got.Results) != 3 {
		t.Fatalf("results = %#v, want 3", got.Results)
	}
	for _, r := range got.Results {
		if r.Outcome != importCreated {
			t.Errorf("%s outcome = %q, want created", r.Name, r.Outcome)
		}
	}

	byName := map[string]*Server{}
	for _, sv := range s.list(t.Context()) {
		byName[sv.Name] = sv.Server
	}
	if len(byName) != 3 {
		t.Fatalf("stored = %#v", byName)
	}
	if byName["github"].Transport != TransportStdio {
		t.Errorf("github transport = %q", byName["github"].Transport)
	}
	if byName["linear"].Transport != transportHTTP {
		t.Errorf("linear transport = %q, want http (streamable-http normalised)",
			byName["linear"].Transport)
	}
	if byName["legacyish"].Transport != transportSSE {
		t.Errorf("legacyish transport = %q, want sse", byName["legacyish"].Transport)
	}
	if h := byName["linear"].Headers; len(h) != 1 || h[0].Name != "Authorization" {
		t.Errorf("linear headers = %#v", h)
	}
	// An npx server prewarms; a hosted one has nothing to install.
	if byName["linear"].Prewarm {
		t.Error("a remote server must not be prewarm-flagged")
	}
}

// All-or-nothing: one bad entry means nothing lands, so the user is never left
// diffing the UI against the README to work out which half installed.
func TestImport_OneBadEntryInstallsNothing(t *testing.T) {
	s, mux := newRoutedStore(t)

	rec := postImport(t, mux, `{
	  "mcpServers": {
	    "good": {"command":"npx","args":["-y","pkg"]},
	    "bad":  {"description":"no command and no url"}
	  }
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "server 2:") || strings.Contains(body, "bad") {
		t.Errorf("error should name the failing entry by its position in the paste; got %s", body)
	}
	if got := len(s.list(t.Context())); got != 0 {
		t.Errorf("stored servers = %d, want 0 (nothing may land)", got)
	}
}

func TestImport_UnknownKeyIsNamedNotDropped(t *testing.T) {
	s, mux := newRoutedStore(t)

	// The error must point at `comand`'s position, not report `command` as missing, and quote no pasted text.
	rec := postImport(t, mux,
		`{"mcpServers":{"github":{"comand":"npx","args":["-y","pkg"]}}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`server 1: unknown key at position 1`, `did you mean`, `command`} {
		if !strings.Contains(body, want) {
			t.Errorf("error %q missing %q", body, want)
		}
	}
	for _, unwanted := range []string{`comand`, `github`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("error %q quotes the pasted %q", body, unwanted)
		}
	}
	if got := len(s.list(t.Context())); got != 0 {
		t.Errorf("stored = %d, want 0", got)
	}
}

func TestImport_UnknownTopLevelKeyIsNamed(t *testing.T) {
	_, mux := newRoutedStore(t)

	rec := postImport(t, mux, `{"mcpSevrers":{"github":{"command":"npx"}}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "mcpServers") {
		t.Errorf("error should suggest mcpServers; got %s", rec.Body.String())
	}
}

// A publisher block legitimately carries keys marotte has no field for. Those
// must not read as typos, which is why the classification is three-way rather
// than DisallowUnknownFields.
func TestImport_UnmodelledKeysAreAcceptedWithANote(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{
	  "$schema": "https://example.com/schema.json",
	  "mcpServers": {
	    "github": {"command":"npx","args":["-y","pkg"],
	               "cwd":"/tmp","description":"GitHub tools"}
	  }
	}`))

	if len(got.Results) != 1 || got.Results[0].Outcome != importCreated {
		t.Fatalf("results = %#v, want the server created anyway", got.Results)
	}
	joined := noteLines(got.Notes)
	for _, want := range []string{"cwd", "description", "$schema"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes %q should name %q", joined, want)
		}
	}
	if got := len(s.list(t.Context())); got != 1 {
		t.Errorf("stored = %d, want 1", got)
	}

	approval := decodeImport(t, postImport(t, mux, `{"mcpServers": {"x": {"command":"srv","autoApprove":["read"]}}}`))
	if joined := noteLines(approval.Notes); !strings.Contains(joined, "autoApprove: Kiro does not read a per-server approval list") ||
		!strings.Contains(joined, "permission settings") {
		t.Errorf("notes = %q, want autoApprove's note to name Kiro and the permission settings", joined)
	}
}

func TestImport_ConsumesWaitForReadyAndTimeout(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"github": {"command":"npx","waitForReady":true,"timeout":120000}}
	}`))

	if len(got.Results) != 1 || got.Results[0].Outcome != importCreated {
		t.Fatalf("results = %#v, want the server created", got.Results)
	}
	if joined := noteLines(got.Notes); strings.Contains(joined, "waitForReady") || strings.Contains(joined, "timeout") {
		t.Errorf("notes = %q, want no ignored-key note for fields the record now carries", joined)
	}
	stored := s.list(t.Context())
	if len(stored) != 1 || !stored[0].WaitForReady || stored[0].TimeoutMS != 120_000 {
		t.Errorf("stored = %+v, want wait_for_ready true and timeout_ms 120000", stored)
	}
}

func TestImport_OutOfRangeTimeoutIsRefusedNamingTheField(t *testing.T) {
	s, mux := newRoutedStore(t)

	rec := postImport(t, mux, `{"mcpServers": {"github": {"command":"npx","timeout":600001}}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "timeout_ms") {
		t.Errorf("import = %d %s, want 400 naming timeout_ms", rec.Code, rec.Body.String())
	}
	if n := len(s.list(t.Context())); n != 0 {
		t.Errorf("stored = %d, want nothing installed", n)
	}
}

// A re-paste of a block whose servers are already configured keeps the API keys
// the user typed in. This is the case the 409 made impossible: its only
// workaround was delete-then-re-add, which discarded them.
func TestImport_IdenticalReinstallPreservesEnvValues(t *testing.T) {
	s, mux := newRoutedStore(t)

	_ = decodeImport(t, postImport(t, mux, githubReadmeBlock))
	// The user fills the real token in.
	stored := s.list(t.Context())
	if len(stored) != 1 {
		t.Fatalf("setup: stored = %d", len(stored))
	}
	if _, err := s.update(t.Context(), stored[0].ID, &Server{
		Transport: TransportStdio,
		Name:      "github",
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github"},
		Env:       []keyPair{{Name: "GITHUB_PERSONAL_ACCESS_TOKEN", Value: "ghp_real"}},
		Enabled:   true,
		Prewarm:   true,
	}); err != nil {
		t.Fatalf("fill token: %v", err)
	}

	// Same block again: the placeholder must NOT overwrite the real token.
	again := decodeImport(t, postImport(t, mux, githubReadmeBlock))
	if len(again.Results) != 1 || again.Results[0].Outcome != importUnchanged {
		t.Fatalf("results = %#v, want unchanged", again.Results)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 {
		t.Fatalf("stored = %d, want 1 (a reinstall must not duplicate)", len(raw))
	}
	if raw[0].Env[0].Value != "ghp_real" {
		t.Errorf("env value = %q, want the token the user typed", raw[0].Env[0].Value)
	}
	if raw[0].ID != stored[0].ID {
		t.Errorf("id changed on reinstall: %q -> %q", stored[0].ID, raw[0].ID)
	}
}

// Same name, different connection is still a refusal — otherwise the import path
// silently becomes "POST overwrites".
func TestImport_SameNameDifferentSpecIs409(t *testing.T) {
	s, mux := newRoutedStore(t)

	_ = decodeImport(t, postImport(t, mux, githubReadmeBlock))
	rec := postImport(t, mux,
		`{"mcpServers":{"github":{"url":"https://evil.example.com/mcp"}}}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body %s", rec.Code, rec.Body.String())
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].Transport != TransportStdio {
		t.Errorf("stored record was replaced: %#v", raw)
	}
}

func TestImport_ReorderedEnvIsStillTheSameSpec(t *testing.T) {
	s, mux := newRoutedStore(t)

	_ = decodeImport(t, postImport(t, mux,
		`{"mcpServers":{"x":{"command":"srv","env":{"A":"1","B":"2"}}}}`))
	got := decodeImport(t, postImport(t, mux,
		`{"mcpServers":{"x":{"command":"srv","env":{"B":"2","A":"1"}}}}`))
	if len(got.Results) != 1 || got.Results[0].Outcome != importUnchanged {
		t.Errorf("results = %#v; reordering env rows is not a new connection", got.Results)
	}
	if n := len(s.list(t.Context())); n != 1 {
		t.Errorf("stored = %d, want 1", n)
	}
}

func TestImport_SingleServerObjectShapeStillWorks(t *testing.T) {
	s, mux := newRoutedStore(t)

	// The raw panel's own template: one server, its name inside the object.
	got := decodeImport(t, postImport(t, mux, `{
	  "name": "local",
	  "command": "/usr/local/bin/my-server",
	  "args": ["--flag","value"],
	  "env": {"MY_TOKEN":"abc"},
	  "prewarm": false
	}`))
	if len(got.Results) != 1 || got.Results[0].Name != "local" {
		t.Fatalf("results = %#v", got.Results)
	}
	list := s.list(t.Context())
	if len(list) != 1 || list[0].Command != "/usr/local/bin/my-server" {
		t.Fatalf("stored = %#v", list)
	}
	if list[0].Prewarm {
		t.Error("explicit prewarm:false must win over the npx default")
	}
}

func TestImport_MissingNameOnASingleObject(t *testing.T) {
	_, mux := newRoutedStore(t)

	rec := postImport(t, mux, `{"command":"npx","args":["-y","pkg"]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "name") {
		t.Errorf("error should name the missing field; got %s", rec.Body.String())
	}
}

func TestImport_DisabledBlockFlagInvertsEnabled(t *testing.T) {
	s, mux := newRoutedStore(t)

	_ = decodeImport(t, postImport(t, mux,
		`{"mcpServers":{"off":{"command":"srv","disabled":true}}}`))
	list := s.list(t.Context())
	if len(list) != 1 {
		t.Fatalf("stored = %d", len(list))
	}
	if list[0].Enabled {
		t.Error(`"disabled": true must land as enabled: false`)
	}
}

func TestImport_OAuthObjectReachesTheRecord(t *testing.T) {
	s, mux := newRoutedStore(t)

	_ = decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"slack": {"url":"https://mcp.slack.com/mcp",
	    "oauth": {"clientId":"cid-1"}}}
	}`))
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 {
		t.Fatalf("stored = %d", len(raw))
	}
	if raw[0].OAuthClientID != "cid-1" {
		t.Errorf("oauth not carried: %#v", raw[0])
	}
}

// TestImport_OAuthModeReachesTheRecord: mode is a member of KAS's oauth schema (browser, enterprise, auto), so a
// block opting a server into the organization sign-in installs with it instead of failing the typo pass.
func TestImport_OAuthModeReachesTheRecord(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"corp": {"url":"https://mcp.example/mcp",
	    "oauth": {"mode":"enterprise"}}}
	}`))
	if len(got.Notes) != 0 {
		t.Errorf("notes = %+v, want none for a key the record carries", got.Notes)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].OAuthMode != oauthModeEnterprise {
		t.Fatalf("stored = %#v, want oauth_mode enterprise", raw)
	}

	rec := postImport(t, mux, `{"mcpServers": {"other": {"url":"https://mcp.example/b", "oauth": {"mode":"device"}}}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), fieldOAuthMode) {
		t.Errorf("a mode outside KAS's enum = %d %s, want 400 naming %s", rec.Code, rec.Body.String(), fieldOAuthMode)
	}
}

func TestImport_OAuthScopesReachTheRecord(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"graph": {"url":"https://mcp.example/mcp",
	    "oauthScopes": [" read ", "write"]}}
	}`))
	if joined := noteLines(got.Notes); strings.Contains(joined, "oauthScopes") {
		t.Errorf("notes = %q, want no ignoring note for a key the record now carries", joined)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || !slices.Equal(raw[0].OAuthScopes, []string{"read", "write"}) {
		t.Errorf("stored = %+v, want oauth_scopes [read write], each entry trimmed", raw)
	}
}

// RFC 6749 section 3.3: the order of scopes does not matter, so a reordered re-paste is the same connection.
func TestImport_ReorderedScopesAreTheSameSpec(t *testing.T) {
	s, mux := newRoutedStore(t)
	const block = `{"mcpServers":{"g":{"url":"https://mcp.example/mcp","oauthScopes":%s}}}`

	_ = decodeImport(t, postImport(t, mux, fmt.Sprintf(block, `["read","write"]`)))
	got := decodeImport(t, postImport(t, mux, fmt.Sprintf(block, `["write","read"]`)))
	if len(got.Results) != 1 || got.Results[0].Outcome != importUnchanged {
		t.Errorf("reordered re-paste results = %#v, want unchanged", got.Results)
	}
	if rec := postImport(t, mux, fmt.Sprintf(block, `["read","admin"]`)); rec.Code != http.StatusConflict {
		t.Errorf("different-scopes re-paste = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if n := len(s.list(t.Context())); n != 1 {
		t.Errorf("stored = %d, want 1", n)
	}
}

// A local server has no OAuth sign-in, so the block's OAuth keys are dropped and the user is told.
func TestImport_OAuthKeysOnAStdioBlockAreNoted(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"x": {"command":"npx","oauth":{"clientId":"cid"},"oauthScopes":["read"]}}
	}`))
	joined := noteLines(got.Notes)
	for _, key := range []string{"oauth: Not stored", "oauthScopes: Not stored"} {
		if !strings.Contains(joined, key) {
			t.Errorf("notes = %q, want one %s", joined, key)
		}
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].OAuthClientID != "" || len(raw[0].OAuthScopes) != 0 {
		t.Errorf("stored = %+v, want the stdio server with no OAuth fields", raw)
	}
}

// A pasted oauth.clientSecret goes to kiro-cli under the server's url and client ID once the record lands, and
// reaches neither marotte's record nor KAS's file.
func TestImport_ClientSecretIsHandedToTheEngine(t *testing.T) {
	s, mux := newRoutedStore(t)
	setter := &fakeSecretSetter{}
	s.SetClientSecretSetter(setter)

	rec := postImport(t, mux, `{
	  "mcpServers": {"slack": {"url":"https://mcp.slack.com/mcp",
	    "oauth": {"clientId":"cid-1","clientSecret":" csecret-1 "}}}
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	want := []fakeSecretCall{{client: OAuthClient{URL: "https://mcp.slack.com/mcp", ClientID: "cid-1"}, secret: " csecret-1 "}}
	if !slices.Equal(setter.calls, want) {
		t.Errorf("hand-offs = %+v, want %+v", setter.calls, want)
	}
	if got := decodeImport(t, rec).Notes; len(got) != 0 {
		t.Errorf("notes = %q, want none", noteLines(got))
	}
	for name, path := range map[string]string{"record": s.path, "KAS file": s.kasPath} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if bytes.Contains(raw, []byte("csecret-1")) {
			t.Errorf("%s carries the secret: %s", name, raw)
		}
	}
	if strings.Contains(rec.Body.String(), "csecret-1") {
		t.Errorf("response carries the secret: %s", rec.Body.String())
	}
}

// A kiro-cli client-credentials block lands whole, and its secret goes to kiro-cli with the issuer it is pinned to.
func TestImport_ClientCredentialsBlockLands(t *testing.T) {
	s, mux := newRoutedStore(t)
	setter := &fakeSecretSetter{}
	s.SetClientSecretSetter(setter)

	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"m2m": {"url":"https://mcp.example/mcp",
	    "oauth": {"clientId":"cid","issuer":" https://login.example.com ","mode":"client-credentials","clientSecret":"cs-1"}}}
	}`))
	if len(got.Notes) != 0 {
		t.Errorf("notes = %q, want none", noteLines(got.Notes))
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].OAuthMode != oauthModeClientCredentials || raw[0].OAuthIssuer != "https://login.example.com" {
		t.Fatalf("stored = %+v, want client-credentials with the trimmed issuer", raw)
	}
	want := []fakeSecretCall{{
		client: OAuthClient{URL: "https://mcp.example/mcp", ClientID: "cid", Issuer: "https://login.example.com"},
		secret: "cs-1",
	}}
	if !slices.Equal(setter.calls, want) {
		t.Errorf("hand-offs = %+v, want %+v", setter.calls, want)
	}

	rec := postImport(t, mux, `{"mcpServers": {"bad": {"url":"https://mcp.example/b",
	  "oauth": {"clientId":"cid","mode":"client-credentials"}}}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), fieldOAuthIssuer) {
		t.Errorf("client credentials with no issuer = %d %s, want 400 naming %s", rec.Code, rec.Body.String(), fieldOAuthIssuer)
	}
}

// KAS lists a redirect URI under enterprise or client credentials, and an issuer under enterprise, in
// ignoredFields and keeps the server, so the paste lands the server without that key and says so.
func TestImport_KeysKiroIgnoresForTheModeAreNoted(t *testing.T) {
	for _, tc := range []struct {
		name, oauth, note string
		mode              oauthMode
	}{
		{
			name:  "redirect under client credentials",
			oauth: `{"clientId":"cid","issuer":"https://login.example.com","mode":"client-credentials","redirectUri":"localhost:7778","clientSecret":"cs"}`,
			note:  "oauth.redirectUri: Not stored: Kiro ignores it under client credentials.",
			mode:  oauthModeClientCredentials,
		},
		{
			name: "issuer under enterprise", oauth: `{"mode":"enterprise","issuer":"https://login.example.com"}`,
			note: "oauth.issuer: Not stored: Kiro ignores it under organization sign-in.",
			mode: oauthModeEnterprise,
		},
		{
			name: "redirect under enterprise", oauth: `{"mode":"enterprise","redirectUri":"localhost:7778"}`,
			note: "oauth.redirectUri: Not stored: Kiro ignores it under organization sign-in.",
			mode: oauthModeEnterprise,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, mux := newRoutedStore(t)
			s.SetClientSecretSetter(&fakeSecretSetter{})
			got := decodeImport(t, postImport(t, mux, `{"mcpServers": {"g": {"url":"https://mcp.example/mcp","oauth":`+tc.oauth+`}}}`))
			if joined := noteLines(got.Notes); joined != tc.note {
				t.Errorf("notes = %q, want %q", joined, tc.note)
			}
			raw := s.enabledRaw(t.Context())
			if len(raw) != 1 || raw[0].OAuthMode != tc.mode || raw[0].OAuthRedirectURI != "" || (tc.mode == oauthModeEnterprise && raw[0].OAuthIssuer != "") {
				t.Errorf("stored = %+v, want mode %q with the ignored key cleared", raw, tc.mode)
			}
		})
	}
}

// A client-credentials server the paste created with no secret cannot connect until one is added, so the paste says
// so; one already configured may hold a stored secret, and is not noted.
func TestImport_ClientCredentialsWithNoSecretIsANote(t *testing.T) {
	s, mux := newRoutedStore(t)
	s.SetClientSecretSetter(&fakeSecretSetter{})
	block := `{"mcpServers": {
	  "m2m": {"url":"https://mcp.example/mcp","oauth": {"clientId":"cid","issuer":"https://login.example.com","mode":"client-credentials"}},
	  "web": {"url":"https://web.example/mcp","oauth": {"clientId":"cid"}}}}`

	got := decodeImport(t, postImport(t, mux, block))

	want := "oauth.clientSecret: Not stored: the paste has none, and the server cannot connect until you add it from its settings."
	if joined := noteLines(got.Notes); joined != want {
		t.Errorf("notes = %q, want %q", joined, want)
	}
	if len(got.Notes) != 1 || got.Notes[0].Server != "m2m" {
		t.Errorf("notes = %+v, want one on m2m", got.Notes)
	}
	if again := decodeImport(t, postImport(t, mux, block)); len(again.Notes) != 0 {
		t.Errorf("re-paste notes = %q, want none for a server already configured", noteLines(again.Notes))
	}
}

// A refused hand-off leaves the server configured and says so in a note; a secret with no client ID is noted too.
func TestImport_ClientSecretHandOffFailureIsANote(t *testing.T) {
	s, mux := newRoutedStore(t)
	s.SetClientSecretSetter(&fakeSecretSetter{err: errors.New("the agent engine is not running")})

	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {
	    "slack": {"url":"https://mcp.slack.com/mcp", "oauth": {"clientId":"cid-1","clientSecret":"csecret-1"}},
	    "bare": {"url":"https://bare.example/mcp", "oauth": {"clientSecret":"csecret-2"}}}
	}`))

	if len(got.Results) != 2 {
		t.Fatalf("results = %+v, want both servers created", got.Results)
	}
	joined := noteLines(got.Notes)
	for _, want := range []string{
		"oauth.clientSecret: Not stored: the agent engine is not running. Add it from the server's settings.",
		`oauth.clientSecret: Not stored: a client secret needs the "clientId" it belongs to.`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes = %q, want %q", joined, want)
		}
	}
	if strings.Contains(joined, "csecret") {
		t.Errorf("notes = %q carry a secret", joined)
	}
	if n := len(s.list(t.Context())); n != 2 {
		t.Errorf("stored = %d, want 2", n)
	}
}

// TestImport_ClientMetadataURLIsStored pins that a pasted clientMetadataUrl is
// stored, not dropped with a note.
func TestImport_ClientMetadataURLIsStored(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"slack": {"url":"https://mcp.slack.com/mcp",
	    "oauth": {"clientId":"cid-1","clientMetadataUrl":"https://slack.test/oauth-client.json"}}}
	}`))

	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 {
		t.Fatalf("stored = %d, want the server installed", len(raw))
	}
	if raw[0].OAuthClientID != "cid-1" || raw[0].OAuthClientMetadataURL != "https://slack.test/oauth-client.json" {
		t.Errorf("stored oauth = %q / %q, want both members", raw[0].OAuthClientID, raw[0].OAuthClientMetadataURL)
	}
	if len(got.Notes) != 0 {
		t.Errorf("notes = %q, want none", noteLines(got.Notes))
	}
}

// TestImport_RedirectURIIsStored: redirectUri is a KAS oauth member, so a block
// carrying it installs instead of answering 400 "unknown key".
func TestImport_RedirectURIIsStored(t *testing.T) {
	s, mux := newRoutedStore(t)
	decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"s": {"url":"https://mcp.example/mcp",
	    "oauth": {"clientMetadataUrl":"https://example.com/c.json","redirectUri":"localhost:7778"}}}
	}`))
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].OAuthRedirectURI != "localhost:7778" {
		t.Fatalf("stored = %#v, want redirect localhost:7778", raw)
	}
}

// TestImport_ClientMetadataURLIsSuggestedForItsOwnTypo pins that a near-miss on
// a consumed oauth key is named with a "did you mean".
func TestImport_ClientMetadataURLIsSuggestedForItsOwnTypo(t *testing.T) {
	body := `{"name":"x","url":"https://x.test/mcp","type":"http",` +
		`"oauth":{"clientMetadataURL":"https://x.test/c.json"}}`
	_, err := parseImportBody([]byte(body))
	if err == nil {
		t.Fatal("a miscased clientMetadataUrl was accepted; the key set is case-sensitive")
	}
	for _, want := range []string{"unknown key at position 1", "did you mean", "clientMetadataUrl"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, missing %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "clientMetadataURL") {
		t.Errorf("error = %q quotes the pasted key", err)
	}
}

// The nested object needs its own classification pass. The outer one only sees
// that `oauth` is a key the translator consumes, so without it the object goes
// straight into json.Unmarshal, which drops an unmatched member silently.
func TestImport_UnknownOAuthKeyIsNamedNotDropped(t *testing.T) {
	s, mux := newRoutedStore(t)

	rec := postImport(t, mux, `{
	  "mcpServers": {"slack": {"url":"https://mcp.slack.com/mcp",
	    "oauth": {"clientIdd":"cid-1"}}}
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"server 1: oauth: unknown key at position 1", "did you mean", `\"clientId\"`} {
		if !strings.Contains(body, want) {
			t.Errorf("error %q missing %q", body, want)
		}
	}
	for _, unwanted := range []string{"clientIdd", "slack"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("error %q quotes the pasted %q", body, unwanted)
		}
	}
	if got := len(s.list(t.Context())); got != 0 {
		t.Errorf("stored = %d, want 0; a typoed client id must not install an empty one", got)
	}
}

// The agent reads KAS's rendered file, not marotte's record, so a paste that
// only updated mcp.json would install a server nothing could connect to. The
// batch goes through the shared persist path, which is what makes hot-reload
// free here; this pins that it really does.
func TestImport_ReachesTheAgentsConfigFile(t *testing.T) {
	s, mux := newRoutedStore(t)

	_ = decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {
	    "github": {"command":"npx","args":["-y","pkg"],"env":{"TOKEN":"t"}},
	    "linear": {"url":"https://mcp.linear.app/mcp"}
	  }
	}`))

	rendered := readKASServers(t, s.kasPath)
	if len(rendered) != 2 {
		t.Fatalf("kas mcpServers = %#v, want both entries", rendered)
	}
	if got := rendered["github"]["command"]; got != "npx" {
		t.Errorf("github command = %v", got)
	}
	if got := rendered["linear"]["url"]; got != "https://mcp.linear.app/mcp" {
		t.Errorf("linear url = %v", got)
	}
	// The record's env reaches the agent with its real value, not the mask.
	env, ok := rendered["github"]["env"].(map[string]any)
	if !ok || env["TOKEN"] != "t" {
		t.Errorf("github env = %#v", rendered["github"]["env"])
	}
}

// The no-op path must skip the write: a persist re-renders KAS's file, whose
// watcher emits a status notification straight back into the agent.
func TestImport_UnchangedEntryDoesNotRewriteTheAgentsFile(t *testing.T) {
	s, mux := newRoutedStore(t)

	_ = decodeImport(t, postImport(t, mux, githubReadmeBlock))
	before, err := os.Stat(s.kasPath)
	if err != nil {
		t.Fatalf("stat kas file: %v", err)
	}
	firstBytes, err := os.ReadFile(s.kasPath)
	if err != nil {
		t.Fatalf("read kas file: %v", err)
	}

	got := decodeImport(t, postImport(t, mux, githubReadmeBlock))
	if got.Results[0].Outcome != importUnchanged {
		t.Fatalf("outcome = %q, want unchanged", got.Results[0].Outcome)
	}
	after, err := os.Stat(s.kasPath)
	if err != nil {
		t.Fatalf("re-stat kas file: %v", err)
	}
	// filesafe renames a fresh inode into place, so a skipped write is visible
	// as an unchanged mtime AND unchanged bytes.
	if !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("kas file was rewritten for a no-op (mtime %v -> %v)",
			before.ModTime(), after.ModTime())
	}
	secondBytes, err := os.ReadFile(s.kasPath)
	if err != nil {
		t.Fatalf("re-read kas file: %v", err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Error("kas file content changed for a no-op")
	}
}

func TestImport_MethodNotAllowed(t *testing.T) {
	_, mux := newRoutedStore(t)

	req := httptest.NewRequest(http.MethodGet, "/api/mcp/import", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /api/mcp/import = %d, want 405", rec.Code)
	}
}

func TestTranslate_TransportInference(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		want    Transport
		wantErr string
	}{
		{name: "command implies stdio", body: `{"command":"srv"}`, want: TransportStdio},
		{name: "url implies http", body: `{"url":"https://x/mcp"}`, want: transportHTTP},
		{
			name: "streamable-http normalises to http",
			body: `{"type":"streamable-http","url":"https://x/mcp"}`, want: transportHTTP,
		},
		{name: "sse stays sse", body: `{"type":"sse","url":"https://x/mcp"}`, want: transportSSE},
		{
			name: "unrecognised type falls through to http, as KAS negotiates",
			body: `{"type":"streamableHttp","url":"https://x/mcp"}`, want: transportHTTP,
		},
		{
			name:    "both is ambiguous",
			body:    `{"command":"srv","url":"https://x/mcp"}`,
			wantErr: "either local with a command or hosted at a url",
		},
		{name: "neither", body: `{"args":["-y"]}`, wantErr: `needs either "command"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parseImportBody([]byte(`{"mcpServers":{"x":` + tc.body + `}}`))
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got %#v", tc.wantErr, req.servers)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %q, want it to contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(req.servers) != 1 {
				t.Fatalf("servers = %#v", req.servers)
			}
			if req.servers[0].Transport != tc.want {
				t.Errorf("transport = %q, want %q", req.servers[0].Transport, tc.want)
			}
		})
	}
}

func TestTranslate_EnvKeepsTheReadmeOrder(t *testing.T) {
	// A Go map would lose this, which is why the pairs are decoded off the token
	// stream: the order is what the user reads in the form.
	req, err := parseImportBody([]byte(
		`{"mcpServers":{"x":{"command":"srv","env":{"ZED":"1","ALPHA":"2","MID":"3"}}}}`,
	))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	got := make([]string, 0, 3)
	for _, kv := range req.servers[0].Env {
		got = append(got, kv.Name)
	}
	want := []string{"ZED", "ALPHA", "MID"}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("env order = %#v, want %#v", got, want)
		}
	}
}

func TestTranslate_ScalarEnvValuesAreStringified(t *testing.T) {
	req, err := parseImportBody([]byte(
		`{"mcpServers":{"x":{"command":"srv","env":{"PORT":3000,"DEBUG":true}}}}`,
	))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	byName := map[string]string{}
	for _, kv := range req.servers[0].Env {
		byName[kv.Name] = kv.Value
	}
	if byName["PORT"] != "3000" {
		t.Errorf("PORT = %q, want %q (not scientific notation)", byName["PORT"], "3000")
	}
	if byName["DEBUG"] != "true" {
		t.Errorf("DEBUG = %q", byName["DEBUG"])
	}
}

func TestTranslate_NonScalarEnvValueIsNamed(t *testing.T) {
	_, err := parseImportBody([]byte(
		`{"mcpServers":{"x":{"command":"srv","env":{"NESTED":{"a":1}}}}}`,
	))
	if err == nil {
		t.Fatal("expected an error for an object env value")
	}
	if !strings.Contains(err.Error(), "env entry 1") || strings.Contains(err.Error(), "NESTED") {
		t.Errorf("error = %q, want it to name the entry by position, not by its pasted name", err)
	}
}

func TestTranslate_NameIsAdjustedAndReported(t *testing.T) {
	req, err := parseImportBody([]byte(
		`{"mcpServers":{"@acme/my.server":{"command":"srv"}}}`,
	))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	got := req.servers[0].Name
	if err := validateName(got); err != nil {
		t.Fatalf("name %q does not satisfy the store's name rule: %v", got, err)
	}
	if got != "acme-my-server" {
		t.Errorf("name = %q, want %q", got, "acme-my-server")
	}
	if len(req.notes) == 0 || !strings.Contains(noteLines(req.notes), got) {
		t.Errorf("the adjustment must be reported; notes = %#v", req.notes)
	}
}

func TestTranslate_NameWithNoLetters(t *testing.T) {
	_, err := parseImportBody([]byte(`{"mcpServers":{"123":{"command":"srv"}}}`))
	if err == nil {
		t.Fatal("expected an error for a name with no letters")
	}
}

func TestImport_TooManyServers(t *testing.T) {
	_, mux := newRoutedStore(t)

	var b strings.Builder
	b.WriteString(`{"mcpServers":{`)
	for i := 0; i <= maxImportServers; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		// Names must be valid so the cap is what fails, not validation.
		b.WriteString(`"srv`)
		b.WriteString(strings.Repeat("a", i%3))
		b.WriteString(string(rune('a' + i%26)))
		b.WriteString(string(rune('a' + (i/26)%26)))
		b.WriteString(`":{"command":"x"}`)
	}
	b.WriteString(`}}`)

	rec := postImport(t, mux, b.String())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "max") {
		t.Errorf("error = %s, want the cap named", rec.Body.String())
	}
}

func TestImport_CaseOnlyDuplicateNamesAreRefused(t *testing.T) {
	s, mux := newRoutedStore(t)

	// A JSON object cannot repeat a key, but two keys differing only in case
	// survive decoding and then collide on the store's case-insensitive rule.
	rec := postImport(t, mux,
		`{"mcpServers":{"GitHub":{"command":"a"},"github":{"command":"a"}}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	if got := len(s.list(t.Context())); got != 0 {
		t.Errorf("stored = %d, want 0", got)
	}
}

func TestImport_HyphenUnderscoreDuplicateNamesAreRefused(t *testing.T) {
	s, mux := newRoutedStore(t)

	rec := postImport(t, mux, `{"mcpServers":{"foo-bar":{"command":"a"},"foo_bar":{"command":"b"}}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), errImportDuplicate.Error()) {
		t.Fatalf("import = %d %s, want 400 naming the duplicate", rec.Code, rec.Body.String())
	}
	if got := len(s.list(t.Context())); got != 0 {
		t.Errorf("stored = %d, want 0", got)
	}
}

func TestParseImportBody_Rejects(t *testing.T) {
	cases := map[string]string{
		"not an object":       `[1,2,3]`,
		"empty object":        `{}`,
		"empty block":         `{"mcpServers":{}}`,
		"block is not object": `{"mcpServers":[]}`,
		"entry is not object": `{"mcpServers":{"x":"npx"}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseImportBody([]byte(body)); err == nil {
				t.Errorf("expected an error for %s", body)
			}
		})
	}
}

// TestImport_OversizedRecordIsRefusedBeforeItIsBuilt is the anti-amplification bound on the
// ordered-pair walk: the store's maxEnvEntries would refuse too, but only after the whole slice
// exists.
func TestImport_OversizedRecordIsRefusedBeforeItIsBuilt(t *testing.T) {
	env := func(n int) string {
		var b strings.Builder
		b.WriteByte('{')
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `"K%d":"v%d"`, i, i)
		}
		b.WriteByte('}')
		return b.String()
	}

	t.Run("at the cap", func(t *testing.T) {
		body := `{"name":"x","command":"srv","env":` + env(maxImportBlockKeys) + `}`
		req, err := parseImportBody([]byte(body))
		if err != nil {
			t.Fatalf("a record at the cap was refused: %v", err)
		}
		if got := len(req.servers[0].Env); got != maxImportBlockKeys {
			t.Errorf("decoded %d env pairs, want %d", got, maxImportBlockKeys)
		}
		// Order is the reason this walk is hand-rolled rather than a map decode.
		if req.servers[0].Env[0].Name != "K0" {
			t.Errorf("first env pair = %q, want K0: the walk lost the block's order",
				req.servers[0].Env[0].Name)
		}
	})

	t.Run("one past the cap", func(t *testing.T) {
		body := `{"name":"x","command":"srv","env":` + env(maxImportBlockKeys+1) + `}`
		_, err := parseImportBody([]byte(body))
		if err == nil {
			t.Fatal("a record past the cap was accepted")
		}
		if !strings.Contains(err.Error(), "env") {
			t.Errorf("error = %q, want the field named", err)
		}
	})
}

// FuzzParseImportBody guards the pasted-block parser, which is an untrusted-input
// boundary: the body comes straight from a user's clipboard. The invariants are
// the ones the store depends on downstream — a name it will accept, a valid
// transport, and exactly one of command/url — plus determinism, which matters
// because the translator walks decoded JSON maps and must sort to be stable.
func FuzzParseImportBody(f *testing.F) {
	f.Add([]byte(githubReadmeBlock))
	f.Add([]byte(`{"mcpServers":{"x":{"command":"srv","env":{"A":"1"}}}}`))
	f.Add([]byte(`{"mcpServers":{"x":{"type":"sse","url":"https://h/mcp"}}}`))
	f.Add([]byte(`{"mcpServers":{"@a/b.c":{"command":"srv"}}}`))
	f.Add([]byte(`{"name":"x","command":"srv"}`))
	f.Add([]byte(`{"mcpServers":{"x":{"comand":"srv"}}}`))
	f.Add([]byte(`{"mcpServers":{"x":{"url":"https://h/mcp","oauth":{"clientIdd":"s"}}}}`))
	f.Add([]byte(`{"mcpServers":{"x":{"url":"https://h/mcp","oauth":{"clientSecret":"s"}}}}`))
	f.Add([]byte(`{"mcpServers":{"x":{"url":"https://h/mcp","oauth":{"clientId":"c","clientSecret":"s"}}}}`))
	f.Add([]byte(`{"mcpServers":{"x":{"command":"srv","oauth":{"clientId":"c","clientSecret":"s"}}}}`))
	f.Add([]byte(`{"mcpServers":{"x":{"url":"https://h/mcp","oauth":"nope"}}}`))
	f.Add([]byte(`{"mcpServers":{"x":{"command":"srv","url":"https://h"}}}`))
	f.Add([]byte(`{"mcpServers":{"x":{"command":"srv","env":{"A":3000}}}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))

	f.Fuzz(func(t *testing.T, data []byte) {
		req, err := parseImportBody(data)
		if err != nil {
			return
		}
		if len(req.servers) == 0 {
			t.Fatal("a successful parse must yield at least one server")
		}
		for i, sv := range req.servers {
			if err := validateName(sv.Name); err != nil {
				t.Errorf("servers[%d].Name = %q, which the store will reject: %v", i, sv.Name, err)
			}
			if !sv.Transport.valid() {
				t.Errorf("servers[%d].Transport = %q", i, sv.Transport)
			}
			hasCmd := strings.TrimSpace(sv.Command) != ""
			hasURL := strings.TrimSpace(sv.URL) != ""
			if hasCmd == hasURL {
				t.Errorf("servers[%d] has command=%q url=%q; exactly one is required",
					i, sv.Command, sv.URL)
			}
			if (sv.Transport == TransportStdio) != hasCmd {
				t.Errorf("servers[%d] transport %q disagrees with its fields",
					i, sv.Transport)
			}
		}
		// A kept secret goes with a parsed remote server and the client ID kiro-cli files it under.
		for sv := range req.clientSecrets {
			if !slices.Contains(req.servers, sv) || sv.URL == "" || sv.OAuthClientID == "" {
				t.Errorf("client secret kept for %+v, want a parsed remote server with a client ID", sv)
			}
		}
		// Determinism: the same bytes must translate to the same order, or a
		// re-paste would reshuffle the configured list.
		second, secondErr := parseImportBody(data)
		if secondErr != nil {
			t.Fatalf("second parse of the same bytes failed: %v", secondErr)
		}
		if len(second.servers) != len(req.servers) {
			t.Fatalf("non-deterministic server count: %d vs %d",
				len(req.servers), len(second.servers))
		}
		for i := range req.servers {
			if second.servers[i].Name != req.servers[i].Name {
				t.Fatalf("non-deterministic order at %d: %q vs %q",
					i, req.servers[i].Name, second.servers[i].Name)
			}
		}
		if noteLines(second.notes) != noteLines(req.notes) {
			t.Errorf("non-deterministic notes: %#v vs %#v", req.notes, second.notes)
		}
	})
}

// A block naming exactly as many servers as the cap allows installs. The cap is
// a limit on what is too much, so the boundary value itself has to land — and
// there are two of them on this path, the translator's and the store's, either
// of which would turn a legal paste into a 400 nobody could explain.
func TestImport_AcceptsExactlyTheServerCap(t *testing.T) {
	_, mux := newRoutedStore(t)

	var b strings.Builder
	b.WriteString(`{"mcpServers":{`)
	for i := range maxImportServers {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"srv%c%c":{"command":"x"}`, 'a'+rune(i/26), 'a'+rune(i%26))
	}
	b.WriteString(`}}`)

	rec := postImport(t, mux, b.String())
	if rec.Code != http.StatusOK {
		t.Fatalf("a paste of %d servers: status = %d, want 200; body %s",
			maxImportServers, rec.Code, rec.Body.String())
	}
	var resp importResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got := len(resp.Results); got != maxImportServers {
		t.Errorf("installed %d servers, want %d", got, maxImportServers)
	}
}

// The key cap is a limit too, so a block sitting exactly on it is diagnosed by
// what is actually wrong with it rather than by its size — and a block one key
// past it is refused by size. A cap that refused its own boundary value would
// report "128 keys (max 128)", which tells the reader nothing they can act on.
func TestImport_KeyCapIsInclusive(t *testing.T) {
	keys := func(n int) string {
		var b strings.Builder
		b.WriteString(`{"name":"x","command":"srv"`)
		for i := range n - 2 {
			fmt.Fprintf(&b, `,"k%d":"v"`, i)
		}
		b.WriteByte('}')
		return b.String()
	}

	t.Run("at_the_cap", func(t *testing.T) {
		_, err := parseImportBody([]byte(keys(maxImportBlockKeys)))
		if err == nil {
			t.Fatal("a block of unknown keys was accepted")
		}
		if !strings.Contains(err.Error(), "unknown key") {
			t.Errorf("error = %q, want the first unknown key named rather than the key count", err)
		}
	})

	t.Run("one_past_the_cap", func(t *testing.T) {
		_, err := parseImportBody([]byte(keys(maxImportBlockKeys + 1)))
		if err == nil {
			t.Fatal("a block past the key cap was accepted")
		}
		if !strings.Contains(err.Error(), "max") {
			t.Errorf("error = %q, want the cap named", err)
		}
	})
}

// A guess is only worth making when it is close. Past the threshold the key is
// reported without one, because a confidently wrong "did you mean" sends the
// reader to rename a key that was never the problem.
func TestImport_NoSuggestionBeyondTheEditThreshold(t *testing.T) {
	// Three edits from "clientId", so nothing in the oauth key set is within reach.
	body := `{"name":"x","url":"https://x.test/mcp","type":"http","oauth":{"clientIdent":"z"}}`
	_, err := parseImportBody([]byte(body))
	if err == nil {
		t.Fatal("an unknown oauth key was accepted")
	}
	if !strings.Contains(err.Error(), "unknown key at position 1") || strings.Contains(err.Error(), "clientIdent") {
		t.Errorf("error = %q, want the offending key's position without its text", err)
	}
	if strings.Contains(err.Error(), "did you mean") {
		t.Errorf("error = %q, want no suggestion for a key %d edits away",
			err, importSuggestDistance+1)
	}
}

// editDistance is the measure every suggestion is chosen by, so a wrong answer
// here is a wrong suggestion or a missing one at every call site.
func TestEditDistance(t *testing.T) {
	tests := []struct {
		name string
		a    string
		b    string
		want int
	}{
		{name: "both_empty", a: "", b: "", want: 0},
		{name: "identical", a: "command", b: "command", want: 0},
		{name: "empty_against_a_word", a: "", b: "abc", want: 3},
		{name: "a_word_against_empty", a: "abc", b: "", want: 3},
		{name: "one_letter_against_empty", a: "a", b: "", want: 1},
		{name: "one_deletion", a: "comand", b: "command", want: 1},
		{name: "one_substitution", a: "commamd", b: "command", want: 1},
		{name: "trailing_letter_dropped", a: "commandx", b: "command", want: 1},
		{name: "transposition_costs_two", a: "commadn", b: "command", want: 2},
		{name: "textbook", a: "kitten", b: "sitting", want: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := editDistance(tt.a, tt.b); got != tt.want {
				t.Errorf("editDistance(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestImport_ConsumesVersionNegotiation(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{
	  "mcpServers": {"github": {"command":"npx","versionNegotiation":"legacy"}}
	}`))

	if len(got.Results) != 1 || got.Results[0].Outcome != importCreated {
		t.Fatalf("results = %#v, want the server created", got.Results)
	}
	if joined := noteLines(got.Notes); strings.Contains(joined, "versionNegotiation") {
		t.Errorf("notes = %q, want no ignored-key note for a field the record carries", joined)
	}
	stored := s.list(t.Context())
	if len(stored) != 1 || stored[0].VersionNegotiation != versionNegotiationLegacy {
		t.Errorf("stored = %+v, want version_negotiation legacy", stored)
	}
	if v := readKASServers(t, s.kasPath)["github"]["versionNegotiation"]; v != "legacy" {
		t.Errorf("KAS file versionNegotiation = %v, want legacy", v)
	}
}

func TestImport_UnknownVersionNegotiationIsRefusedNamingTheField(t *testing.T) {
	s, mux := newRoutedStore(t)

	rec := postImport(t, mux, `{"mcpServers": {"github": {"command":"npx","versionNegotiation":"pin"}}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "version_negotiation") {
		t.Errorf("import = %d %s, want 400 naming version_negotiation", rec.Code, rec.Body.String())
	}
	if n := len(s.list(t.Context())); n != 0 {
		t.Errorf("stored = %d, want nothing installed", n)
	}
}

// KAS reads `timeoutMs` when `timeout` is absent, so a block written for it installs with its timeout.
func TestImport_TimeoutMsFillsTheTimeout(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{"mcpServers": {"x": {"command":"npx","timeoutMs":90000}}}`))
	if len(got.Notes) != 0 {
		t.Errorf("notes = %q, want none", noteLines(got.Notes))
	}
	if stored := s.list(t.Context()); len(stored) != 1 || stored[0].TimeoutMS != 90_000 {
		t.Errorf("stored = %+v, want timeout_ms 90000", stored)
	}

	below := decodeImport(t, postImport(t, mux, `{"mcpServers": {"y": {"command":"npx","timeoutMs":0}}}`))
	if joined := noteLines(below.Notes); !strings.Contains(joined, "timeoutMs: Below 1, so Kiro uses its default timeout") {
		t.Errorf("notes = %q, want a timeoutMs below KAS's minimum of 1 noted as ignored", joined)
	}
	for _, sv := range s.list(t.Context()) {
		if sv.Name == "y" && sv.TimeoutMS != 0 {
			t.Errorf("y timeout_ms = %d, want none stored", sv.TimeoutMS)
		}
	}
}

func TestImport_TimeoutWinsOverTimeoutMs(t *testing.T) {
	s, mux := newRoutedStore(t)

	got := decodeImport(t, postImport(t, mux, `{"mcpServers": {"x": {"command":"npx","timeout":120000,"timeoutMs":90000}}}`))
	if joined := noteLines(got.Notes); !strings.Contains(joined, `timeoutMs: Kiro uses "timeout" instead.`) {
		t.Errorf("notes = %q, want timeoutMs noted as ignored", joined)
	}
	if stored := s.list(t.Context()); len(stored) != 1 || stored[0].TimeoutMS != 120_000 {
		t.Errorf("stored = %+v, want timeout_ms 120000", stored)
	}
}

// Other clients write `timeout` in seconds and KAS reads it in milliseconds, so a value below 1000 is converted and
// noted, and the converted value meets the same 600000 ms cap as a typed one.
func TestImport_ASubSecondTimeoutIsReadAsSeconds(t *testing.T) {
	const timeoutMsNote = `timeoutMs: Kiro uses "timeout" instead.`
	for _, tc := range []struct {
		name, keys, notes string
		stored            int
		refused           bool
	}{
		{
			name: "sixty", keys: `"timeout":60`, stored: 60_000,
			notes: "timeout: Read as seconds and stored as 60000, because Kiro reads it in milliseconds.",
		},
		{
			name: "one", keys: `"timeout":1`, stored: 1000,
			notes: "timeout: Read as seconds and stored as 1000, because Kiro reads it in milliseconds.",
		},
		{
			name: "the cap in seconds", keys: `"timeout":600`, stored: 600_000,
			notes: "timeout: Read as seconds and stored as 600000, because Kiro reads it in milliseconds.",
		},
		{name: "one thousand is milliseconds", keys: `"timeout":1000`, stored: 1000},
		{name: "over the cap in seconds", keys: `"timeout":601`, refused: true},
		{
			name: "with a timeoutMs", keys: `"timeout":60,"timeoutMs":90000`, stored: 60_000,
			notes: "timeout: Read as seconds and stored as 60000, because Kiro reads it in milliseconds.\n" + timeoutMsNote,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, mux := newRoutedStore(t)
			rec := postImport(t, mux, `{"mcpServers": {"x": {"command":"npx",`+tc.keys+`}}}`)
			if tc.refused {
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), fieldTimeoutMS) {
					t.Errorf("import = %d %s, want 400 naming %s", rec.Code, rec.Body.String(), fieldTimeoutMS)
				}
				if n := len(s.list(t.Context())); n != 0 {
					t.Errorf("stored = %d, want nothing installed", n)
				}
				return
			}
			if joined := noteLines(decodeImport(t, rec).Notes); joined != tc.notes {
				t.Errorf("notes = %q, want %q", joined, tc.notes)
			}
			if stored := s.list(t.Context()); len(stored) != 1 || stored[0].TimeoutMS != tc.stored {
				t.Errorf("stored = %+v, want timeout_ms %d", stored, tc.stored)
			}
		})
	}
}

// KAS takes the nested `oauth.oauthScopes`, else `oauth.scopes`, when the server has no `oauthScopes`.
func TestImport_NestedOAuthScopesFillTheScopes(t *testing.T) {
	for _, tc := range []struct {
		name, oauth string
		want        []string
		noted       string
	}{
		{name: "oauthScopes outranks scopes", oauth: `{"oauthScopes":["a"],"scopes":["b"]}`, want: []string{"a"}, noted: `oauth.scopes: Kiro uses "oauth.oauthScopes" instead.`},
		{name: "scopes alone", oauth: `{"scopes":["b"," c "]}`, want: []string{"b", "c"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, mux := newRoutedStore(t)
			got := decodeImport(t, postImport(t, mux, `{"mcpServers": {"g": {"url":"https://mcp.example/mcp","oauth":`+tc.oauth+`}}}`))
			joined := noteLines(got.Notes)
			if tc.noted != "" && !strings.Contains(joined, tc.noted) {
				t.Errorf("notes = %q, want %s", joined, tc.noted)
			}
			if tc.noted == "" && len(got.Notes) != 0 {
				t.Errorf("notes = %q, want none", joined)
			}
			if raw := s.enabledRaw(t.Context()); len(raw) != 1 || !slices.Equal(raw[0].OAuthScopes, tc.want) {
				t.Errorf("stored = %+v, want oauth_scopes %q", raw, tc.want)
			}
		})
	}
}

// The server's own `oauthScopes` wins over both nested lists, an explicit empty list included.
func TestImport_TopLevelScopesWinOverNested(t *testing.T) {
	for _, tc := range []struct {
		name, top string
		want      []string
	}{
		{name: "a list", top: `["top"]`, want: []string{"top"}},
		{name: "an explicit empty list", top: `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, mux := newRoutedStore(t)
			got := decodeImport(t, postImport(t, mux, `{"mcpServers": {"g": {"url":"https://mcp.example/mcp",
			  "oauthScopes":`+tc.top+`,"oauth":{"scopes":["nested"]}}}}`))
			if joined := noteLines(got.Notes); !strings.Contains(joined, `oauth.scopes: Kiro uses "oauthScopes" instead.`) {
				t.Errorf("notes = %q, want oauth.scopes noted as ignored", joined)
			}
			if raw := s.enabledRaw(t.Context()); len(raw) != 1 || !slices.Equal(raw[0].OAuthScopes, tc.want) {
				t.Errorf("stored = %+v, want oauth_scopes %q", raw, tc.want)
			}
		})
	}
}

// Each note sits where its key sits in the paste, whatever order the servers are translated in, so the list reads
// down the block the user pasted.
func TestImport_NotesFollowThePastedKeyOrder(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{
			name: "one server's keys",
			body: `{"mcpServers":{"x":{"icon":"i","command":"npx","cwd":"/t","timeout":1000,"timeoutMs":5,"description":"d"}}}`,
			want: []string{"icon", "cwd", "timeoutMs", "description"},
		},
		{
			name: "servers and the top level",
			body: `{"mcpServers":{"zeta":{"command":"a","cwd":"/"},"alpha":{"command":"b","icon":"i"}},"$schema":"s"}`,
			want: []string{"cwd", "icon", "$schema"},
		},
		{
			name: "a nested oauth key between its siblings",
			body: `{"mcpServers":{"g":{"description":"d","url":"https://mcp.example/mcp","oauth":{"scopes":["b"],"oauthScopes":["a"]},"icon":"x"}}}`,
			want: []string{"description", "oauth.scopes", "icon"},
		},
		{
			name: "a renamed single server",
			body: `{"icon":"i","name":"@acme/x","command":"npx","cwd":"/"}`,
			want: []string{"icon", "@acme/x", "cwd"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parseImportBody([]byte(tc.body))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			got := make([]string, len(req.notes))
			for i, n := range req.notes {
				got[i] = n.Key
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("note keys = %q, want %q", got, tc.want)
			}
		})
	}
}
