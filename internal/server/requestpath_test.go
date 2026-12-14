package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// nonCanonicalCode is the code canonicalPaths refuses with.
const nonCanonicalCode = `"code":"non_canonical_path"`

// TestCanonicalPaths pins that a non-canonical spelling is REFUSED (400, handler not reached) on
// every mount, the SPA included, and a canonical one reaches its handler.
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
		// --- canonical reaches the handler ---
		{
			name:   "canonical read reaches the version handler",
			method: http.MethodGet, target: "/api/version",
			wantCode: http.StatusOK, wantReached: "version",
		},
		{
			name:   "canonical probe reaches the health handler",
			method: http.MethodGet, target: healthzPath,
			wantCode: http.StatusOK, wantReached: "healthz",
		},
		{
			name:   "canonical repair call reaches the mutating handler",
			method: http.MethodPost, target: kiroRescanPath,
			wantCode: http.StatusOK, wantReached: "rescan",
		},
		{
			name:   "a dot INSIDE a path segment is canonical and routes",
			method: http.MethodDelete, target: "/api/knowledge/my.base",
			wantCode: http.StatusOK, wantReached: "knowledge:my.base",
		},
		{
			name:   "a segment ENDING in dots is canonical and routes",
			method: http.MethodGet, target: "/api/chats/c-1..",
			wantCode: http.StatusOK, wantReached: "chat-one",
		},
		{
			name:   "static asset serves",
			method: http.MethodGet, target: "/app.js",
			wantCode: http.StatusOK, wantBody: assetBody,
		},
		{
			name:   "a directory path falls back to index.html",
			method: http.MethodGet, target: "/chunks/",
			wantCode: http.StatusOK, wantBody: indexBody,
		},
		{
			name:   "a client route falls back to index.html",
			method: http.MethodGet, target: "/chat/abc",
			wantCode: http.StatusOK, wantBody: indexBody,
		},
		{
			name:   "a canonical trailing slash on an API route is untouched",
			method: http.MethodGet, target: "/api/version/",
			wantCode: http.StatusOK, wantBody: indexBody,
		},

		// --- non-canonical is refused, not redirected ---
		{
			name:   "doubled slash on an API read is refused",
			method: http.MethodGet, target: "//api/version",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "dot segment on an API read is refused",
			method: http.MethodGet, target: "/api/./version",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "dotdot segment on an API read is refused",
			method: http.MethodGet, target: "/api/x/../version",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "doubled slash on the probe is refused",
			method: http.MethodGet, target: "/" + healthzPath,
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "dotdot below the probe is refused",
			method: http.MethodGet, target: healthzPath + "/..",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "dotdot on the mutating repair call is refused",
			method: http.MethodPost, target: "/api/kiro-cli/../kiro-cli/rescan",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		// The encoded spellings ServeMux does NOT redirect: the decoded dot segment refuses them.
		{
			name:   "encoded dotdot below the prefix is refused (would be 200 index.html)",
			method: http.MethodGet, target: "/api/%2e%2e/api/version",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "a path parameter that decodes to dotdot never reaches the handler",
			method: http.MethodDelete, target: "/api/knowledge/%2e%2e",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "doubled slash on an asset is refused, not redirected",
			method: http.MethodGet, target: "//app.js",
			wantCode: http.StatusBadRequest, wantBody: nonCanonicalCode,
		},
		{
			name:   "dot segment on an asset is refused, not redirected",
			method: http.MethodGet, target: "/./chunks/lazy.js",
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

// FuzzCanonicalPaths asserts, against the unguarded mux as oracle: the guarded chain is
// transparent or exactly the 400 refusal; a non-canonical path is never redirected; and a
// refusal implies a non-canonical path or an encoded dot segment.
func FuzzCanonicalPaths(f *testing.F) {
	for _, seed := range []string{
		"/api/version", "//api/version", "/api/./version", "/api/x/../version",
		"/api/%2e%2e/api/version", "/%2e%2e/api/version", "/api/version/",
		"/api/version/..", "/healthz", "//healthz", "/x/../healthz", "/healthz/..",
		"/api/kiro-cli/rescan", "//api/kiro-cli/rescan",
		"/api/chats/c-1", "/api/knowledge/my.base", "/api/knowledge/%2e%2e",
		"/api/chats//", "/app.js", "//app.js", "/./app.js", "/api/../app.js",
		"/chat/abc", "/", "//", "/.", "/..", "/api", "/api/", "/api//",
		"///api///version//", "/api/a%2fb", "/%2f/api/version", "/api/version%20",
		"/api/version?x=1", "/api/%2E./version",
	} {
		for method := range uint8(4) {
			f.Add(method, seed)
		}
	}

	// Methods from a fixed set so every input is a legal request line.
	methods := []string{http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodPut}
	guardedMux, _ := requestPathMux()
	bareMux, _ := requestPathMux()
	guarded := canonicalPaths(guardedMux)

	f.Fuzz(func(t *testing.T, methodIdx uint8, target string) {
		if !strings.HasPrefix(target, "/") {
			t.Skip("not an origin-form request target")
		}
		method := methods[int(methodIdx)%len(methods)]
		req, err := http.NewRequest(method, "http://example.com"+target, http.NoBody)
		if err != nil {
			t.Skip("unparseable target")
		}

		guardedRec := httptest.NewRecorder()
		guarded.ServeHTTP(guardedRec, req.Clone(req.Context()))
		bareRec := httptest.NewRecorder()
		bareMux.ServeHTTP(bareRec, req.Clone(req.Context()))

		escaped := req.URL.EscapedPath()
		_, canonical := httpserver.CanonicalRequestPath(escaped)
		refused := guardedRec.Code == http.StatusBadRequest &&
			strings.Contains(guardedRec.Body.String(), nonCanonicalCode)

		// (1) refusal or transparency, nothing else.
		if !refused {
			if guardedRec.Code != bareRec.Code {
				t.Fatalf("target %q: guarded status %d != unguarded %d and it is not the refusal",
					target, guardedRec.Code, bareRec.Code)
			}
			if got, want := guardedRec.Header().Get("Location"), bareRec.Header().Get("Location"); got != want {
				t.Fatalf("target %q: guarded Location %q != unguarded %q", target, got, want)
			}
		}

		// (2) the cleaning redirect is gone.
		if !canonical && !refused {
			t.Fatalf("target %q: a non-canonical path passed with %d", target, guardedRec.Code)
		}

		// (3) a canonical path with no encoded dot segment is never refused.
		if refused && canonical && !encodedDotSegment(escaped) {
			t.Fatalf("target %q: refused a CANONICAL path", target)
		}
	})
}

// encodedDotSegment reports a segment of escaped that percent-decodes to "." or "..".
func encodedDotSegment(escaped string) bool {
	for seg := range strings.SplitSeq(escaped, "/") {
		if strings.Contains(seg, "%") {
			if d, err := url.PathUnescape(seg); err == nil && (d == "." || d == "..") {
				return true
			}
		}
	}
	return false
}
