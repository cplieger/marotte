package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
)

const mcpAppDefaultPolicy = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
	"img-src data:; font-src data:; media-src data:; connect-src 'none'; frame-src 'none'; base-uri 'none'; " +
	"form-action 'none'; object-src 'none'; worker-src 'none'; frame-ancestors 'self'"

// documentRequest serves target through the mount routes under the global baseline headers, as the server does.
func documentRequest(t *testing.T, h *Runtime, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.registerMcpAppRoutes(mux)
	stack := httpserver.SecurityHeaders(httpserver.WithCSP("default-src 'self'; script-src 'self'"))(mux)
	rec := httptest.NewRecorder()
	stack.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, http.NoBody))
	return rec
}

func mountView(t *testing.T, html string) (*Runtime, string, string) {
	t.Helper()
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, viewResource(html))
	got, rec := mountApp(t, h, turn, "call-1")
	if rec.Code != http.StatusOK || got.Token == "" {
		t.Fatalf("mount = %d %s, want a mount", rec.Code, rec.Body.String())
	}
	return h, got.Token, got.Nonce
}

func TestMcpAppDocument_ServesTheViewOnceUnderItsOwnPolicy(t *testing.T) {
	h, tok, nonce := mountView(t, "<!doctype html><html><head><title>c</title></head><body>chart</body></html>")

	rec := documentRequest(t, h, http.MethodGet, "/mcp-app/"+tok)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Values("Content-Security-Policy"); len(got) != 1 || got[0] != mcpAppDefaultPolicy {
		t.Errorf("CSP headers = %q, want exactly the default view policy", got)
	}
	for name, want := range map[string]string{
		"X-Frame-Options":              "SAMEORIGIN",
		"Referrer-Policy":              "no-referrer",
		"Content-Type":                 "text/html; charset=utf-8",
		"Cache-Control":                "no-store",
		"X-Content-Type-Options":       "nosniff",
		"Cross-Origin-Resource-Policy": "same-origin",
	} {
		if got := rec.Header().Values(name); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want one %q", name, got, want)
		}
	}
	body := rec.Body.String()
	const head = "<!doctype html><html><head><script>"
	if !strings.HasPrefix(body, head) || !strings.HasSuffix(body, "</script><title>c</title></head><body>chart</body></html>") {
		t.Errorf("body = %q, want the bootstrap right after <head> and the view unchanged after it", body)
	}
	if !strings.Contains(body, `"`+nonce+`"`) || !strings.Contains(body, "ui/marotte-hello") || !strings.Contains(body, "MessageChannel") {
		t.Errorf("bootstrap = %q, want a MessageChannel hello carrying the mount's nonce", body)
	}

	if again := documentRequest(t, h, http.MethodGet, "/mcp-app/"+tok); again.Code != http.StatusNotFound {
		t.Errorf("second GET = %d, want 404: the token opens one document", again.Code)
	}
}

func TestMcpAppDocument_AHeadDoesNotSpendTheToken(t *testing.T) {
	h, tok, _ := mountView(t, "<p>chart</p>")

	head := documentRequest(t, h, http.MethodHead, "/mcp-app/"+tok)
	get := documentRequest(t, h, http.MethodGet, "/mcp-app/"+tok)

	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Security-Policy") != mcpAppDefaultPolicy {
		t.Errorf("HEAD = %d, %d body bytes, CSP %q, want 200 with the view's headers and no body",
			head.Code, head.Body.Len(), head.Header().Get("Content-Security-Policy"))
	}
	if get.Code != http.StatusOK || !strings.HasPrefix(get.Body.String(), "<script>") {
		t.Errorf("GET after HEAD = %d %q, want the document with the bootstrap first", get.Code, get.Body.String())
	}
}

func TestMcpAppDocument_TheBootstrapFollowsTheDoctypeOfAHeadlessView(t *testing.T) {
	h, tok, _ := mountView(t, "<!DOCTYPE html><p>chart</p>")

	rec := documentRequest(t, h, http.MethodGet, "/mcp-app/"+tok)

	if body := rec.Body.String(); !strings.HasPrefix(body, "<!DOCTYPE html><script>") || !strings.HasSuffix(body, "</script><p>chart</p>") {
		t.Errorf("body = %q, want the doctype first and the bootstrap right after it", body)
	}
}

func TestMcpAppDocument_RefusesAnExpiredDisposedOrUnknownToken(t *testing.T) {
	t.Run("expired", func(t *testing.T) {
		h, cs, br := mcpAppHub(t, true)
		h.mcpApps.tokenTTL = -1
		turn := seedAppTurn(t, cs, "call-1", chartApp())
		br.setCallResult(getResource, viewResource("<p>chart</p>"))
		got, _ := mountApp(t, h, turn, "call-1")
		if rec := documentRequest(t, h, http.MethodGet, "/mcp-app/"+got.Token); rec.Code != http.StatusNotFound {
			t.Errorf("GET of an expired token = %d, want 404", rec.Code)
		}
	})
	t.Run("disposed", func(t *testing.T) {
		h, cs, br := mcpAppHub(t, true)
		turn := seedAppTurn(t, cs, "call-1", chartApp())
		br.setCallResult(getResource, viewResource("<p>chart</p>"))
		got, _ := mountApp(t, h, turn, "call-1")
		if rec := mcpAppRequest(t, h, http.MethodDelete, "/api/mcp-apps/"+got.Mount, ""); rec.Code != http.StatusNoContent {
			t.Fatalf("DELETE = %d, want 204", rec.Code)
		}
		if rec := documentRequest(t, h, http.MethodHead, "/mcp-app/"+got.Token); rec.Code != http.StatusNotFound {
			t.Errorf("HEAD of a disposed mount's token = %d, want 404", rec.Code)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		h, _, _ := mcpAppHub(t, false)
		if rec := documentRequest(t, h, http.MethodGet, "/mcp-app/nope"); rec.Code != http.StatusNotFound {
			t.Errorf("GET of an unknown token = %d, want 404", rec.Code)
		}
	})
}

func TestMcpAppDocument_AnyOtherMethodIs405(t *testing.T) {
	h, tok, _ := mountView(t, "<p>chart</p>")

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := documentRequest(t, h, method, "/mcp-app/"+tok)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s = %d Allow %q, want 405 allowing GET, HEAD", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
	if rec := documentRequest(t, h, http.MethodGet, "/mcp-app/"+tok); rec.Code != http.StatusOK {
		t.Errorf("GET after refused methods = %d, want 200: a refused method spends nothing", rec.Code)
	}
}

func TestMcpAppDocument_TheServedViewIsNotHeldAfterwards(t *testing.T) {
	h, tok, _ := mountView(t, "<p>chart</p>")

	if rec := documentRequest(t, h, http.MethodGet, "/mcp-app/"+tok); rec.Code != http.StatusOK {
		t.Fatalf("GET = %d, want 200", rec.Code)
	}

	h.mcpApps.mu.Lock()
	defer h.mcpApps.mu.Unlock()
	for _, m := range h.mcpApps.byID {
		if m.html != nil {
			t.Errorf("mount %s still holds its %d-byte view after the one GET", m.id, len(m.html))
		}
	}
}
