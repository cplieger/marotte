package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
)

// The fixture mirrors ListenAndServe's mount shape: the real spaHandler at "/", a plain API
// route, a method-pattern route, an exact+subtree pair and a wildcard route.
const (
	indexBody = "<html>index</html>"
	assetBody = "console.log('asset')"
)

func requestPathFixtureFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":     {Data: []byte(indexBody)},
		"app.js":         {Data: []byte(assetBody)},
		"chunks/lazy.js": {Data: []byte(assetBody)},
	}
}

// requestPathMux returns the fixture mux plus a pointer that records which
// handler ran, so a refusal can be distinguished from a handler that answered
// 400 itself.
func requestPathMux() (*http.ServeMux, *string) {
	var reached string
	mark := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			reached = name
			if v := r.PathValue("name"); v != "" {
				reached = name + ":" + v
			}
			httpserver.WriteJSON(w, map[string]string{"status": "ok"})
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/", spaHandler(requestPathFixtureFS()))
	mux.HandleFunc("/api/version", mark("version"))
	mux.HandleFunc(healthzPath, mark("healthz"))
	mux.Handle("POST "+kiroRescanPath, mark("rescan"))
	mux.HandleFunc("/api/chats", mark("chats"))
	mux.HandleFunc("/api/chats/", mark("chat-one"))
	mux.HandleFunc("DELETE /api/knowledge/{name}", mark("knowledge"))
	return mux, &reached
}

func do(h http.Handler, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://example.com"+target, http.NoBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const nonCanonicalCode = `"code":"non_canonical_path"`

// TestCanonicalPaths pins canonicalPaths' wiring on marotte's mounts: a canonical path reaches its
// handler, and a non-canonical one is refused with 400 on the API and the SPA mount alike.
func TestCanonicalPaths(t *testing.T) {
	cases := []struct {
		name     string
		method   string
		target   string
		wantCode int
		// wantReached is the handler name the mux must have run ("" = none).
		wantReached string
		wantBody    string
	}{
		{
			name:   "canonical repair call reaches the mutating handler",
			method: http.MethodPost, target: kiroRescanPath,
			wantCode: http.StatusOK, wantReached: "rescan",
		},
		{
			name:   "static asset serves",
			method: http.MethodGet, target: "/app.js",
			wantCode: http.StatusOK, wantBody: assetBody,
		},
		{
			name:   "dotdot on the mutating repair call is refused",
			method: http.MethodPost, target: "/api/kiro-cli/../kiro-cli/rescan",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "doubled slash on an asset is refused, not redirected",
			method: http.MethodGet, target: "//app.js",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux, reached := requestPathMux()
			rec := do(canonicalPaths(mux), tc.method, tc.target)

			if rec.Code != tc.wantCode {
				t.Errorf("status = %d, want %d (body %q)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if *reached != tc.wantReached {
				t.Errorf("handler reached = %q, want %q", *reached, tc.wantReached)
			}
			if got := rec.Header().Get("Location"); got != "" {
				t.Errorf("Location = %q, want none", got)
			}
			if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("body = %q, want it to contain %q", rec.Body.String(), tc.wantBody)
			}
		})
	}
}

// TestCanonicalPaths_RefusalIsMarottesEnvelope pins marotte's error envelope and a status
// `curl -f` reads as failure.
func TestCanonicalPaths_RefusalIsMarottesEnvelope(t *testing.T) {
	mux, _ := requestPathMux()
	rec := do(canonicalPaths(mux), http.MethodPost, "/"+kiroRescanPath)

	if rec.Code < 400 {
		t.Errorf("status = %d, want >= 400 so a `curl -f` sender exits non-zero", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, httpreply.MIMETypeJSON) {
		t.Errorf("Content-Type = %q, want %s", got, httpreply.MIMETypeJSON)
	}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error == "" || body.Code != "non_canonical_path" {
		t.Errorf("body = %s (%v), want marotte's envelope with code non_canonical_path", rec.Body.String(), err)
	}
	// The refusal names the class, never the caller's bytes.
	if strings.Contains(rec.Body.String(), "rescan") {
		t.Errorf("body = %s, want no echo of the request path", rec.Body.String())
	}
}

// TestMiddlewareStack_GuardOrder pins the placement on the production stack: directly below the
// ALLOWED_HOSTS check (its 403 is not shadowed by a 400), above the CSRF check and the routes.
func TestMiddlewareStack_GuardOrder(t *testing.T) {
	policy, invalid := httpserver.ParseHostSetting("ALLOWED_HOSTS", []string{"marotte.example.com", "localhost"},
		httpserver.WithIPLiteralHosts(true),
		httpserver.WithHostResponder(httpreply.RefuseHost))
	if len(invalid.Setting) > 0 {
		t.Fatalf("test allowlist has invalid entries: %v", invalid.Setting)
	}
	mux, reached := requestPathMux()
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	s := New(WithHostPolicy(policy), WithAgent(&fakeEngine{}))
	h := httpserver.Chain(mux, s.middlewareStack(baseCSPPolicy, idem)...)

	post := func(host, origin string) *httptest.ResponseRecorder {
		// A non-canonical spelling of the repair route: the first gate to answer decides the status.
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/"+kiroRescanPath, strings.NewReader(""))
		req.RemoteAddr = "192.168.1.50:44444"
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("host allowlist wins over the path refusal", func(t *testing.T) {
		rec := post("attacker.evil", "http://attacker.evil")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (the host gate must stay outside the path guard)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "ALLOWED_HOSTS") {
			t.Errorf("403 body = %q, want the host-gate refusal", rec.Body.String())
		}
	})

	t.Run("the path refusal precedes the CSRF check", func(t *testing.T) {
		rec := post("marotte.example.com", "http://attacker.evil")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400 (the path check sits directly below the host gate)", rec.Code)
		}
	})

	t.Run("a canonical cross-origin write meets the CSRF check", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "http://marotte.example.com"+kiroRescanPath, strings.NewReader(""))
		req.RemoteAddr = "192.168.1.50:44444"
		req.Header.Set("Origin", "http://attacker.evil")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want 403 from the CSRF check", rec.Code)
		}
	})

	t.Run("past both gates the path guard refuses before any route", func(t *testing.T) {
		rec := post("marotte.example.com", "http://marotte.example.com")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), nonCanonicalCode) {
			t.Errorf("body = %q, want %s", rec.Body.String(), nonCanonicalCode)
		}
		if *reached != "" {
			t.Errorf("handler %q ran; the guard must refuse outside the routing", *reached)
		}
		// Baseline security headers still apply (the guard is inside SecurityHeaders).
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Error("the path refusal lost the baseline security headers")
		}
	})
}
