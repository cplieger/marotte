package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// Every engine door answers a request no engine was running to take with the code that tells the browser it reached
// nothing.
func TestEngineDoors_WithNoEngineAnswerEngineDown(t *testing.T) {
	t.Parallel()
	src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
	src.startGate = make(chan struct{})
	cs := newTestChatStore(t)
	h := newRuntimeUnbooted(context.Background(), "/tmp/work", src, cs, WithMCPConfig(enabledConfig("everything", "linear")))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	reportMCP(t, h, sessionOf("everything"), failedMCP("everything", marotte.MCPSource{}, "boom"))
	reportMCP(t, h, sessionOf("linear"), awaitingSignIn("linear", marotte.MCPSource{}))
	h.mcpRegistry.clientSecrets = func() bool { return true }
	h.SetMCPOAuthClients(fakeOAuthClients{"linear": {URL: "https://mcp.linear.example/mcp", ClientID: "marotte-client"}})
	h.config.SetGovernance(t.Context(), marotte.GovernanceStatePayload{
		Known: true, IsEnterprise: true,
		Gateway: &marotte.GovernanceGateway{State: marotte.GatewayStateGrace, URL: testGatewayURL},
	})
	secret := `{"server":"linear","url":"https://mcp.linear.example/mcp","clientId":"marotte-client"`
	gatewayMux := http.NewServeMux()
	h.config.registerGovernanceRoutes(gatewayMux)

	for _, c := range []struct {
		name    string
		handler http.Handler
		method  string
		body    string
	}{
		{"reconnect", http.HandlerFunc(h.mcpRegistry.handleReconnect), http.MethodPost, `{"server":"everything"}`},
		{"sign-in", http.HandlerFunc(h.mcpRegistry.handleSignIn), http.MethodPost, `{"server":"linear"}`},
		{"set client secret", http.HandlerFunc(h.mcpRegistry.handleClientSecret), http.MethodPut, secret + `,"secret":"s"}`},
		{"clear client secret", http.HandlerFunc(h.mcpRegistry.handleClientSecret), http.MethodDelete, secret + `}`},
		{"organization sign-in", http.HandlerFunc(h.mcpRegistry.handleIdentityProviderSignIn), http.MethodPost, `{}`},
		{"organization sign-out", http.HandlerFunc(h.mcpRegistry.handleIdentityProviderSignOut), http.MethodPost, `{}`},
		{"set gateway key", gatewayMux, http.MethodPut, `{"url":"` + testGatewayURL + `","key":"k"}`},
		{"remove gateway key", gatewayMux, http.MethodDelete, `{"url":"` + testGatewayURL + `"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, "/api/governance/gateway-key", strings.NewReader(c.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			c.handler.ServeHTTP(rec, req)
			var body struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusServiceUnavailable || err != nil ||
				body.Code != "engine_down" {
				t.Errorf("answer = %d %s (%v), want 503 code engine_down", rec.Code, rec.Body.String(), err)
			}
		})
	}
}
