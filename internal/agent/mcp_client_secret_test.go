package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp"
)

const testClientSecret = "s3cr3t-value-never-shown"

type fakeOAuthClients map[string]mcp.OAuthClient

func (f fakeOAuthClients) OAuthClient(name string) (mcp.OAuthClient, bool) {
	c, ok := f[name]
	return c, ok
}

// clientSecretHub is a hub holding a credential store, with one remote server "linear" whose client is pre-registered.
func clientSecretHub(t *testing.T) (*Runtime, *fakeBridge) {
	t.Helper()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	joinInflight(h)
	h.mcpRegistry.clientSecrets = true
	h.SetMCPOAuthClients(fakeOAuthClients{
		"linear": {URL: "https://mcp.linear.example/mcp", ClientID: "marotte-client"},
		"issued": {URL: "https://mcp.issued.example/mcp", ClientID: "svc", Issuer: "https://auth.issued.example"},
		"templated": {
			URL: "https://mcp.templated.example/mcp", ClientID: "svc", Issuer: "https://login.example.com/${TENANT}/v2.0",
		},
		"local": {},
	})
	return h, fakeSourceOf(t, h).lane
}

func sendClientSecret(h *Runtime, method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/mcp/client-secret", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.mcpRegistry.handleClientSecret(rec, req)
	return rec
}

func TestClientSecret_PutSendsURLAndClientIDToTheEngine(t *testing.T) {
	h, lane := clientSecretHub(t)

	rec := sendClientSecret(h, http.MethodPut, `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":" `+testClientSecret+` "}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("PUT = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
	p := lane.paramsFor(methodKiroMCPSetClientSecret)
	if p["url"] != "https://mcp.linear.example/mcp" || p["clientId"] != "marotte-client" || p["clientSecret"] != " "+testClientSecret+" " {
		t.Errorf("setClientSecret params = %v, want the stored url and client id with the secret as sent", p)
	}
	if _, ok := p["serverName"]; ok {
		t.Errorf("setClientSecret params = %v, want no serverName: a server no session runs yet must still take it", p)
	}
	if code := sendClientSecret(h, http.MethodPut, `{"server":"ghost","secret":"x"}`).Code; code != http.StatusNotFound {
		t.Errorf("unknown server = %d, want 404", code)
	}
	if code := sendClientSecret(h, http.MethodPut, `{"server":"local","secret":"x"}`).Code; code != http.StatusBadRequest {
		t.Errorf("server with no OAuth client = %d, want 400", code)
	}
	if code := sendClientSecret(h, http.MethodPut, `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":"  "}`).Code; code != http.StatusBadRequest {
		t.Errorf("blank secret = %d, want 400", code)
	}
	h.mcpRegistry.clientSecrets = false
	if code := sendClientSecret(h, http.MethodPut, `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":"x"}`).Code; code != http.StatusConflict {
		t.Errorf("no credential store = %d, want 409", code)
	}
}

func TestClientSecret_DeleteSendsClear(t *testing.T) {
	h, lane := clientSecretHub(t)

	rec := sendClientSecret(h, http.MethodDelete, `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client"}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
	if n := countCalls(lane, methodKiroMCPClearClientSecret); n != 1 {
		t.Fatalf("clearClientSecret calls = %d, want 1", n)
	}
	p := lane.paramsFor(methodKiroMCPClearClientSecret)
	if p["url"] != "https://mcp.linear.example/mcp" || p["clientId"] != "marotte-client" {
		t.Errorf("clearClientSecret params = %v, want the stored url and client id", p)
	}
	if _, ok := p["clientSecret"]; ok {
		t.Errorf("clearClientSecret params = %v, want no secret", p)
	}
	if n := countCalls(lane, methodKiroMCPSetClientSecret); n != 0 {
		t.Errorf("setClientSecret calls = %d, want 0", n)
	}
}

func TestClientSecret_MismatchAnswers409WithTheIssuer(t *testing.T) {
	h, lane := clientSecretHub(t)
	lane.setCallRPCErr(methodKiroMCPSetClientSecret, &marotte.RPCError{
		Code:    -32602,
		Message: "the client secret would be sent to authorization server https://auth.linear.example, not the one named. Nothing was stored.",
		Data:    []byte(`{"errorType":"McpAuthorizationServerMismatchError","errorCode":"authorization_server_mismatch","authorizationServer":"https://auth.linear.example"}`),
	})

	rec := sendClientSecret(h, http.MethodPut, `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":"`+testClientSecret+`"}`)

	if rec.Code != http.StatusConflict {
		t.Fatalf("mismatch = %d, want 409; body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "https://auth.linear.example") {
		t.Errorf("body = %s, want the recorded issuer", rec.Body.String())
	}

	lane.setCallRPCErr(methodKiroMCPSetClientSecret, &marotte.RPCError{Code: -32603, Message: "boom"})
	if code := sendClientSecret(h, http.MethodPut, `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":"x"}`).Code; code != http.StatusBadGateway {
		t.Errorf("other refusal = %d, want 502", code)
	}
}

// A set names the record's issuer as kiro-cli's authorizationServer pin, except a ${VAR} issuer, which kiro-cli
// compares unexpanded against the running config's expanded one; a clear names only the url and client id.
func TestClientSecret_SetPinsTheRecordsIssuer(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{
			"issuer", `{"server":"issued","url":"https://mcp.issued.example/mcp","clientId":"svc","issuer":"https://auth.issued.example","secret":"x"}`,
			"https://auth.issued.example",
		},
		{"no issuer", `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":"x"}`, ""},
		{
			"placeholder issuer",
			`{"server":"templated","url":"https://mcp.templated.example/mcp","clientId":"svc","issuer":"https://login.example.com/${TENANT}/v2.0","secret":"x"}`,
			"",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, lane := clientSecretHub(t)

			if rec := sendClientSecret(h, http.MethodPut, tc.body); rec.Code != http.StatusNoContent {
				t.Fatalf("PUT = %d, want 204; body %s", rec.Code, rec.Body.String())
			}
			got, ok := lane.paramsFor(methodKiroMCPSetClientSecret)["authorizationServer"]
			if tc.want == "" && ok {
				t.Errorf("authorizationServer = %v, want none", got)
			}
			if tc.want != "" && got != tc.want {
				t.Errorf("authorizationServer = %v, want %q", got, tc.want)
			}
		})
	}
	h, lane := clientSecretHub(t)
	rec := sendClientSecret(h, http.MethodDelete, `{"server":"issued","url":"https://mcp.issued.example/mcp","clientId":"svc","issuer":"https://auth.issued.example"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
	if p := lane.paramsFor(methodKiroMCPClearClientSecret); len(p) != 2 {
		t.Errorf("clearClientSecret params = %v, want url and clientId only", p)
	}
}

// The secret reaches kiro-cli and nothing else: no log line, response body or status row carries it.
func TestClientSecret_NeverLogged(t *testing.T) {
	logs := captureLogs(t)
	h, lane := clientSecretHub(t)

	ok := sendClientSecret(h, http.MethodPut, `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":"`+testClientSecret+`"}`)
	lane.setCallRPCErr(methodKiroMCPSetClientSecret, &marotte.RPCError{Code: -32603, Message: "boom"})
	refused := sendClientSecret(h, http.MethodPut, `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":"`+testClientSecret+`"}`)
	status := httptest.NewRecorder()
	h.mcpRegistry.handleStatus(status, httptest.NewRequest(http.MethodGet, "/api/mcp/status", nil))

	for name, got := range map[string]string{
		"logs": logs.String(), "accepted body": ok.Body.String(), "refused body": refused.Body.String(), "status": status.Body.String(),
	} {
		if strings.Contains(got, testClientSecret) {
			t.Errorf("%s carry the secret: %s", name, got)
		}
	}
	if !strings.Contains(status.Body.String(), `"client_secrets":true`) {
		t.Errorf("status = %s, want client_secrets true while a store is held", status.Body.String())
	}
}

// A form that opened or saved one client sends its secret for that client and authorization server only: after
// another device repoints the name, neither set nor clear reaches kiro-cli.
func TestClientSecret_RepointedServerAnswers409(t *testing.T) {
	for _, tc := range []struct{ name, method, body string }{
		{
			"set for the old url", http.MethodPut,
			`{"server":"linear","url":"https://old.linear.example/mcp","clientId":"marotte-client","secret":"x"}`,
		},
		{
			"set for the old client", http.MethodPut,
			`{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"old-client","secret":"x"}`,
		},
		{"set naming no client", http.MethodPut, `{"server":"linear","secret":"x"}`},
		{
			"set for the old issuer", http.MethodPut,
			`{"server":"issued","url":"https://mcp.issued.example/mcp","clientId":"svc","issuer":"https://old.issued.example","secret":"x"}`,
		},
		{
			"set naming no issuer", http.MethodPut,
			`{"server":"issued","url":"https://mcp.issued.example/mcp","clientId":"svc","secret":"x"}`,
		},
		{
			"clear for the old url", http.MethodDelete,
			`{"server":"linear","url":"https://old.linear.example/mcp","clientId":"marotte-client"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, lane := clientSecretHub(t)

			rec := sendClientSecret(h, tc.method, tc.body)

			if rec.Code != http.StatusConflict {
				t.Errorf("%s = %d, want 409; body %s", tc.method, rec.Code, rec.Body.String())
			}
			if n := countCalls(lane, methodKiroMCPSetClientSecret) + countCalls(lane, methodKiroMCPClearClientSecret); n != 0 {
				t.Errorf("kiro-cli calls = %d, want 0", n)
			}
		})
	}
}

// A refusal that echoes the secret, in its message or its details, carries it to no log line, response body or
// returned reason (the paste import's note).
func TestClientSecret_ReflectingRefusalNeverCarriesTheSecret(t *testing.T) {
	logs := captureLogs(t)
	h, lane := clientSecretHub(t)
	put := `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client","secret":"` + testClientSecret + `"}`
	out := map[string]string{}
	for name, refusal := range map[string]*marotte.RPCError{
		"mismatch": {
			Code: -32602, Message: "secret " + testClientSecret + " is pinned elsewhere",
			Data: []byte(`{"errorType":"McpAuthorizationServerMismatchError","errorCode":"authorization_server_mismatch"}`),
		},
		"details": {Code: -32603, Message: "failed", Data: []byte(`{"details":"clientSecret=` + testClientSecret + `"}`)},
		"message": {Code: -32603, Message: "refused " + testClientSecret},
	} {
		lane.setCallRPCErr(methodKiroMCPSetClientSecret, refusal)
		out[name+" body"] = sendClientSecret(h, http.MethodPut, put).Body.String()
		err := h.SetMCPClientSecret(t.Context(), mcp.OAuthClient{URL: "https://mcp.linear.example/mcp", ClientID: "marotte-client"}, testClientSecret)
		if err == nil {
			t.Fatalf("%s: SetMCPClientSecret = nil, want the refusal", name)
		}
		out[name+" reason"] = err.Error()
	}
	out["logs"] = logs.String()
	for name, got := range out {
		if strings.Contains(got, testClientSecret) {
			t.Errorf("%s carry the secret: %s", name, got)
		}
	}
}
