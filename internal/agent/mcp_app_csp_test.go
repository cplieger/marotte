package agent

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestMcpAppPolicy_TheEmptyDeclarationIsTheExtensionDefault(t *testing.T) {
	got, ok := mcpAppPolicy(&mcpAppCSP{})
	want := "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
		"img-src data:; font-src data:; media-src data:; connect-src 'none'; frame-src 'none'; base-uri 'none'; " +
		"form-action 'none'; object-src 'none'; worker-src 'none'; frame-ancestors 'self'"
	if !ok || got != want {
		t.Errorf("policy = %q %v,\nwant %q", got, ok, want)
	}
}

func TestMcpAppPolicy_DeclaredHostsLandInTheirDirectives(t *testing.T) {
	got, ok := mcpAppPolicy(&mcpAppCSP{
		ResourceDomains: []string{"https://cdn.example.com", "https://cdn.example.com"},
		ConnectDomains:  []string{"https://api.example.com:8443", "wss://*.live.example.com"},
		FrameDomains:    []string{"https://embed.example.com"},
		BaseURIDomains:  []string{"https://base.example.com"},
	})
	want := "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline' https://cdn.example.com; " +
		"style-src 'unsafe-inline' https://cdn.example.com; img-src data: https://cdn.example.com; " +
		"font-src data: https://cdn.example.com; media-src data: https://cdn.example.com; " +
		"connect-src https://api.example.com:8443 wss://*.live.example.com; frame-src https://embed.example.com; " +
		"base-uri https://base.example.com; form-action 'none'; object-src 'none'; worker-src 'none'; frame-ancestors 'self'"
	if !ok || got != want {
		t.Errorf("policy = %q %v,\nwant %q", got, ok, want)
	}
}

func TestMcpAppPolicy_ASourceOutsideTheHostGrammarIsDropped(t *testing.T) {
	for _, src := range []string{
		"https://a.example.com; script-src *", "https://a.example.com b.example.com", "http://a.example.com",
		"https://a.example.com/path", "'unsafe-eval'", "*", "https://a.example.com,https://b.example.com",
		"https://*", "data:", "https://a.example.com:99999", "https://a..example.com",
	} {
		got, ok := mcpAppPolicy(&mcpAppCSP{ConnectDomains: []string{src}})
		if !ok || !strings.Contains(got, "connect-src 'none';") {
			t.Errorf("source %q: policy = %q %v, want it dropped", src, got, ok)
		}
	}
}

func TestMcpAppPolicy_ASourceKeepsAt253BytesAndDropsAt254(t *testing.T) {
	src := func(n int) string { return "https://" + strings.Repeat("a", n-len("https://.com")) + ".com" }
	if s := src(253); len(s) != 253 {
		t.Fatalf("setup: %d bytes", len(s))
	}
	if got, _ := mcpAppPolicy(&mcpAppCSP{ConnectDomains: []string{src(253)}}); !strings.Contains(got, "connect-src "+src(253)+";") {
		t.Errorf("253-byte source missing from %q", got)
	}
	if got, ok := mcpAppPolicy(&mcpAppCSP{ConnectDomains: []string{src(254)}}); !ok || !strings.Contains(got, "connect-src 'none';") {
		t.Errorf("254-byte source: policy = %q %v, want it dropped", got, ok)
	}
}

func TestMcpAppPolicy_TooManyHostsIsRefused(t *testing.T) {
	many := func(n, width int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "https://h" + strings.Repeat("x", width) + string(rune('a'+i)) + ".com"
		}
		return out
	}
	if _, ok := mcpAppPolicy(&mcpAppCSP{ConnectDomains: many(16, 1)}); !ok {
		t.Error("16 short sources refused, want kept")
	}
	if _, ok := mcpAppPolicy(&mcpAppCSP{ConnectDomains: many(17, 1)}); ok {
		t.Error("17 sources kept, want refused")
	}
	if _, ok := mcpAppPolicy(&mcpAppCSP{ResourceDomains: many(16, 60)}); ok {
		t.Error("16 long resource sources over 4 KiB kept, want refused")
	}
}

func TestMcpAppMount_AViewAskingForTooManyHostsFallsBack(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	hosts := make([]string, 17)
	for i := range hosts {
		hosts[i] = "https://h" + string(rune('a'+i)) + ".example.com"
	}
	raw, _ := json.Marshal(map[string]any{"contents": []any{map[string]any{
		"mimeType": "text/html;profile=mcp-app", "text": "<p>x</p>",
		"_meta": map[string]any{"ui": map[string]any{"csp": map[string]any{"connectDomains": hosts}}},
	}}})
	br.setCallResult(getResource, raw)

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Fallback != "too-many-hosts" || got.Reason != "The app view asks for too many hosts." || got.Mount != "" {
		t.Errorf("answer = %d %s, want the too-many-hosts fallback", rec.Code, rec.Body.String())
	}
}

func TestMcpAppMount_TheMountHoldsItsBuiltPolicy(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, json.RawMessage(`{"contents":[{"mimeType":"text/html;profile=mcp-app","text":"<p>x</p>",`+
		`"_meta":{"ui":{"csp":{"connectDomains":["https://api.example.com"]}}}}]}`))

	got, _ := mountApp(t, h, turn, "call-1")

	if m := mountOf(h, got.Mount); m == nil || !strings.Contains(m.policy, "connect-src https://api.example.com;") {
		t.Errorf("mount = %+v, want its policy built from the declared hosts", m)
	}
}

func TestMcpAppPolicy_RepeatsOfOneHostCountOnce(t *testing.T) {
	hosts := make([]string, 0, 10_016)
	for range 10_000 {
		hosts = append(hosts, "https://a.example")
	}
	for i := range 15 {
		hosts = append(hosts, "https://h"+strconv.Itoa(i)+".example")
	}
	if _, ok := mcpAppPolicy(&mcpAppCSP{ConnectDomains: hosts}); !ok {
		t.Error("16 distinct hosts among 10,015 entries should fit")
	}
	if _, ok := mcpAppPolicy(&mcpAppCSP{ConnectDomains: append(hosts, "https://h99.example")}); ok {
		t.Error("17 distinct hosts should be refused")
	}
}
