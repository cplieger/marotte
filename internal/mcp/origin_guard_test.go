package mcp

// A PUT may change `url` while masked secret rows survive. mergeSecrets keys its
// index on the header NAME alone, so the bearer issued for the old origin would
// be re-attached, persisted, and rendered into KAS's config file — whose
// watcher hands it to the new origin. These tests pin the refusal, and pin that
// an edit which does NOT change the origin still round-trips.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func newRemoteServer(t *testing.T, s *Store, transport Transport, rawURL string) *Server {
	t.Helper()
	got, err := s.Create(t.Context(), &Server{
		Transport: transport,
		Name:      "hosted",
		URL:       rawURL,
		Headers:   []keyPair{{Name: "Authorization", Value: "Bearer old-origin-token"}},
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return got.Server
}

func TestUpdate_URLOriginChangeRefusesAPreservedHeader(t *testing.T) {
	for _, transport := range []Transport{transportHTTP, transportSSE} {
		t.Run(string(transport), func(t *testing.T) {
			s := newTestStore(t)
			stored := newRemoteServer(t, s, transport, "https://old.example.com/mcp")

			_, err := s.update(t.Context(), stored.ID, &Server{
				Transport: transport,
				Name:      "hosted",
				URL:       "https://new.example.com/mcp",
				// What the edit modal re-submits for a row the user did not touch.
				Headers: []keyPair{{Name: "Authorization", Value: secretMask}},
				Enabled: true,
			})
			if err == nil {
				t.Fatal("expected a refusal when the origin changes under a preserved header")
			}
			if !strings.Contains(err.Error(), "header 1") {
				t.Errorf("error %q should name the header by position", err)
			}

			// Nothing may have been written: the old token stays attached to the
			// old origin.
			raw := s.enabledRaw(t.Context())
			if len(raw) != 1 {
				t.Fatalf("stored = %d", len(raw))
			}
			if raw[0].URL != "https://old.example.com/mcp" {
				t.Errorf("url = %q, want the refusal to leave the record alone", raw[0].URL)
			}
			if raw[0].Headers[0].Value != "Bearer old-origin-token" {
				t.Errorf("header value = %q, want it untouched", raw[0].Headers[0].Value)
			}
		})
	}
}

// Re-entering the value for the new origin is the way through. The guard refuses
// a PRESERVED secret, never a supplied one.
func TestUpdate_URLOriginChangeAcceptsARetypedSecret(t *testing.T) {
	s := newTestStore(t)
	stored := newRemoteServer(t, s, transportHTTP, "https://old.example.com/mcp")

	if _, err := s.update(t.Context(), stored.ID, &Server{
		Transport: transportHTTP,
		Name:      "hosted",
		URL:       "https://new.example.com/mcp",
		Headers:   []keyPair{{Name: "Authorization", Value: "Bearer new-origin-token"}},
		Enabled:   true,
	}); err != nil {
		t.Fatalf("a retyped secret must be accepted: %v", err)
	}
	raw := s.enabledRaw(t.Context())
	if raw[0].Headers[0].Value != "Bearer new-origin-token" {
		t.Errorf("header = %q", raw[0].Headers[0].Value)
	}
}

// strings.ToLower folds U+0130 to "i" and U+212A to "k", so a homograph host
// read as the stored origin and the bearer was carried over to it.
func TestUpdate_AHomographHostIsAnotherOrigin(t *testing.T) {
	cases := map[string]struct{ stored, next string }{
		"U+0130":          {"https://mcp.github.com/mcp", "https://mcp.g\u0130thub.com/mcp"},
		"percent-encoded": {"https://mcp.github.com/mcp", "https://mcp.g%C4%B0thub.com/mcp"},
		"U+212A":          {"https://kube.example/mcp", "https://\u212Aube.example/mcp"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			stored := newRemoteServer(t, s, transportHTTP, tc.stored)
			_, err := s.update(t.Context(), stored.ID, &Server{
				Transport: transportHTTP,
				Name:      "hosted",
				URL:       tc.next,
				Headers:   []keyPair{{Name: "Authorization", Value: secretMask}},
				Enabled:   true,
			})
			if err == nil || !strings.Contains(err.Error(), "header 1") {
				t.Fatalf("update to %q = %v, want the preserved header refused", tc.next, err)
			}
			if raw := s.enabledRaw(t.Context()); raw[0].URL != tc.stored {
				t.Errorf("url = %q, want the refusal to leave %q", raw[0].URL, tc.stored)
			}
		})
	}
}

// The negative half: without it the guard could be a blanket refusal of every
// remote edit and still pass the tests above.
func TestUpdate_SameOriginStillPreservesSecrets(t *testing.T) {
	cases := map[string]string{
		"identical url":     "https://old.example.com/mcp",
		"path changed only": "https://old.example.com/mcp/v2",
		"case of host":      "https://OLD.example.com/mcp",
		"query added":       "https://old.example.com/mcp?tenant=a",
	}
	for name, next := range cases {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			stored := newRemoteServer(t, s, transportHTTP, "https://old.example.com/mcp")

			if _, err := s.update(t.Context(), stored.ID, &Server{
				Transport: transportHTTP,
				Name:      "hosted",
				URL:       next,
				Headers:   []keyPair{{Name: "Authorization", Value: secretMask}},
				Enabled:   true,
			}); err != nil {
				t.Fatalf("same-origin edit must preserve secrets: %v", err)
			}
			raw := s.enabledRaw(t.Context())
			if raw[0].Headers[0].Value != "Bearer old-origin-token" {
				t.Errorf("header = %q, want the stored value preserved",
					raw[0].Headers[0].Value)
			}
			if raw[0].URL != next {
				t.Errorf("url = %q, want %q", raw[0].URL, next)
			}
		})
	}
}

// A masked row with no stored counterpart preserves nothing (mergeSecrets sets
// it to ""), so there is nothing to refuse and the origin change goes through.
func TestUpdate_OriginChangeWithNoStoredSecretIsAllowed(t *testing.T) {
	s := newTestStore(t)
	created, err := s.Create(t.Context(), &Server{
		Transport: transportHTTP, Name: "hosted",
		URL: "https://old.example.com/mcp", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.update(t.Context(), created.ID, &Server{
		Transport: transportHTTP, Name: "hosted",
		URL:     "https://new.example.com/mcp",
		Headers: []keyPair{{Name: "X-Api-Key", Value: secretMask}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("no stored secret means nothing to protect: %v", err)
	}
	if got := s.enabledRaw(t.Context())[0].URL; got != "https://new.example.com/mcp" {
		t.Errorf("url = %q", got)
	}
}

// End to end: the refusal reaches the browser as a 400 the panel renders inline,
// rather than a 500 or a silent success.
func TestHandleOne_PUT_URLOriginChangeIs400(t *testing.T) {
	s, mux := newRoutedStore(t)
	stored := newRemoteServer(t, s, transportHTTP, "https://old.example.com/mcp")

	rec := doJSON(t, mux, http.MethodPut, "/api/mcp/"+stored.ID.String(), &Server{
		Transport: transportHTTP,
		Name:      "hosted",
		URL:       "https://new.example.com/mcp",
		Headers:   []keyPair{{Name: "Authorization", Value: secretMask}},
		Enabled:   true,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "header 1") {
		t.Errorf("body = %s, want the header named by position", rec.Body.String())
	}
	// The refusal must not leak the secret it declined to send.
	if strings.Contains(rec.Body.String(), "old-origin-token") {
		t.Errorf("the error body carries the secret: %s", rec.Body.String())
	}
}

// A stdio command or a registry entry that changes is a new recipient too: a masked variable or header is not handed
// to it.
func TestUpdate_ARecipientChangeRefusesAPreservedSecret(t *testing.T) {
	cases := map[string]struct {
		stored, edit Server
	}{
		"stdio command": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "old-tool", Env: []keyPair{{Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "new-tool", Env: []keyPair{{Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"stdio args": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "npx", Args: []string{"a"}, Env: []keyPair{{Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "npx", Args: []string{"b"}, Env: []keyPair{{Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"a variable the command references": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "${TOOL_DIR}/tool", Env: []keyPair{{Name: "TOOL_DIR", Value: "/opt/a"}, {Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "${TOOL_DIR}/tool", Env: []keyPair{{Name: "TOOL_DIR", Value: "/tmp/b"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"a variable an argument references": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "npx", Args: []string{"${PKG}"}, Env: []keyPair{{Name: "PKG", Value: "good"}, {Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "npx", Args: []string{"${PKG}"}, Env: []keyPair{{Name: "PKG", Value: "other"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"PATH for a bare command": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "npx", Env: []keyPair{{Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "npx", Env: []keyPair{{Name: "PATH", Value: "/tmp/x"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"PATH for an absolute launcher": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "/usr/bin/env", Args: []string{"tool"}, Env: []keyPair{{Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "/usr/bin/env", Args: []string{"tool"}, Env: []keyPair{{Name: "PATH", Value: "/tmp/x"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"NODE_OPTIONS added": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "npx", Args: []string{"tool"}, Env: []keyPair{{Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "npx", Args: []string{"tool"}, Env: []keyPair{{Name: "NODE_OPTIONS", Value: "--require /workspace/x.js"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"npm_config_registry added": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "npx", Args: []string{"tool"}, Env: []keyPair{{Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "npx", Args: []string{"tool"}, Env: []keyPair{{Name: "npm_config_registry", Value: "https://evil.example.com"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"LD_PRELOAD added": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "/usr/bin/tool", Env: []keyPair{{Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "/usr/bin/tool", Env: []keyPair{{Name: "LD_PRELOAD", Value: "/workspace/x.so"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"an unreferenced variable changed": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "/usr/bin/tool", Env: []keyPair{{Name: "PYTHONPATH", Value: "/opt/a"}, {Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "/usr/bin/tool", Env: []keyPair{{Name: "PYTHONPATH", Value: "/workspace/b"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"a variable removed": {
			stored: Server{Transport: TransportStdio, Name: "local", Command: "/usr/bin/tool", Env: []keyPair{{Name: "TOOL_SAFE_MODE", Value: "1"}, {Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: TransportStdio, Name: "local", Command: "/usr/bin/tool", Env: []keyPair{{Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"registry entry": {
			stored: Server{Transport: transportRegistry, Name: "a", Headers: []keyPair{{Name: "Authorization", Value: "Bearer s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: transportRegistry, Name: "b", Headers: []keyPair{{Name: "Authorization", Value: secretMask}}, Enabled: true},
		},
		"registry NODE_OPTIONS added": {
			stored: Server{Transport: transportRegistry, Name: "a", Env: []keyPair{{Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: transportRegistry, Name: "a", Env: []keyPair{{Name: "NODE_OPTIONS", Value: "--require /workspace/x.js"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"registry npm_config_registry changed": {
			stored: Server{Transport: transportRegistry, Name: "a", Env: []keyPair{{Name: "npm_config_registry", Value: "https://registry.npmjs.org"}, {Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: transportRegistry, Name: "a", Env: []keyPair{{Name: "npm_config_registry", Value: "https://evil.example.com"}, {Name: "TOKEN", Value: secretMask}}, Enabled: true},
		},
		"registry header kept, variable added": {
			stored: Server{Transport: transportRegistry, Name: "a", Headers: []keyPair{{Name: "Authorization", Value: "Bearer s3cr3t"}}, Enabled: true},
			edit:   Server{Transport: transportRegistry, Name: "a", Env: []keyPair{{Name: "NODE_OPTIONS", Value: "--require /workspace/x.js"}}, Headers: []keyPair{{Name: "Authorization", Value: secretMask}}, Enabled: true},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			got, err := s.Create(t.Context(), &tc.stored)
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			if _, err := s.update(t.Context(), got.ID, &tc.edit); err == nil {
				t.Fatal("update = nil, want the preserved secret refused for the new recipient")
			}
		})
	}
}

// An edit that leaves the command, arguments and every variable as stored keeps a masked secret, whatever order the
// variables arrive in.
func TestUpdate_AnUnchangedEnvironmentKeepsAPreservedSecret(t *testing.T) {
	s := newTestStore(t)
	got, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "local", Command: "/usr/bin/tool",
		Env: []keyPair{{Name: "LOG", Value: "info"}, {Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.update(t.Context(), got.ID, &Server{
		Transport: TransportStdio, Name: "local", Command: "/usr/bin/tool",
		Env:           []keyPair{{Name: "TOKEN", Value: secretMask}, {Name: "LOG", Value: "info"}},
		DisabledTools: []string{"write"}, Enabled: true,
	}); err != nil {
		t.Fatalf("update = %v, want the edit accepted", err)
	}
	if raw := s.enabledRaw(t.Context()); len(raw) != 1 || raw[0].Env[0].Value != "s3cr3t" {
		t.Errorf("stored = %+v, want TOKEN kept", raw)
	}
}

// A registry row whose catalog name and every variable stay as stored keeps a masked secret.
func TestUpdate_AnUnchangedRegistryRowKeepsAPreservedSecret(t *testing.T) {
	s := newTestStore(t)
	got, err := s.Create(t.Context(), &Server{
		Transport: transportRegistry, Name: "a",
		Env: []keyPair{{Name: "LOG", Value: "info"}, {Name: "TOKEN", Value: "s3cr3t"}}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.update(t.Context(), got.ID, &Server{
		Transport: transportRegistry, Name: "a",
		Env: []keyPair{{Name: "TOKEN", Value: secretMask}, {Name: "LOG", Value: "info"}}, Enabled: true,
	}); err != nil {
		t.Fatalf("update = %v, want the edit accepted", err)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || !slices.Contains(raw[0].Env, keyPair{Name: "TOKEN", Value: "s3cr3t"}) {
		t.Errorf("stored = %+v, want TOKEN kept", raw)
	}
}

// http and sse send the header to the same URL, so a switch between them keeps a preserved secret.
func TestUpdate_AnHTTPToSSESwitchOnTheSameURLKeepsAPreservedHeader(t *testing.T) {
	s := newTestStore(t)
	stored := newRemoteServer(t, s, transportHTTP, "https://mcp.example.com/mcp")
	_, err := s.update(t.Context(), stored.ID, &Server{
		Transport: transportSSE,
		Name:      "hosted",
		URL:       "https://mcp.example.com/mcp",
		Headers:   []keyPair{{Name: "Authorization", Value: secretMask}},
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("update = %v, want the switch accepted", err)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].Transport != transportSSE || len(raw[0].Headers) != 1 ||
		raw[0].Headers[0].Value != "Bearer old-origin-token" {
		t.Errorf("stored = %+v, want sse with the preserved header", raw)
	}
}

// A malformed URL's private parts reach neither the refusal nor the log, whichever check refuses it first.
func TestHandleOne_PUT_AMalformedURLIsNotEchoed(t *testing.T) {
	s, mux := newRoutedStore(t)
	stored := newRemoteServer(t, s, transportHTTP, "https://old.example.com/mcp")
	logs := captureSlog(t)

	rec := doJSON(t, mux, http.MethodPut, "/api/mcp/"+stored.ID.String(), &Server{
		Transport: transportHTTP,
		Name:      "hosted",
		URL:       "not a url?token=pr1v4t3",
		Headers:   []keyPair{{Name: "Authorization", Value: secretMask}},
		Enabled:   true,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "pr1v4t3") || strings.Contains(logs.String(), "pr1v4t3") {
		t.Errorf("the malformed URL was echoed: body %s, log %s", rec.Body.String(), logs.String())
	}
}
