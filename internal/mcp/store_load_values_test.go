package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	loadMarker = "ghp_s3cr3t"
	loadDigits = "99999999999999999999999"
)

func assertLoadLogValueFree(t *testing.T, logs string, wants ...string) {
	t.Helper()
	for _, bad := range []string{loadMarker, loadDigits} {
		if strings.Contains(logs, bad) {
			t.Errorf("load log quotes %q:\n%s", bad, logs)
		}
	}
	for _, w := range wants {
		if !strings.Contains(logs, w) {
			t.Errorf("load log lacks %q:\n%s", w, logs)
		}
	}
}

func TestLoad_AnUnreadableEntryIsLoggedByPositionOnly(t *testing.T) {
	record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"` + loadMarker + `","transport":"stdio","command":"cb","timeout_ms":` + loadDigits + `,"enabled":true}]}`
	dir, kas := seedStoreDir(t, record, "")
	logs := captureSlog(t)
	openSeeded(t, dir, kas)
	assertLoadLogValueFree(t, logs.String(), "position=2", "an mcp.json entry is unreadable")
}

func TestLoad_AnAllBadRecordMovedAsideLogsNoValue(t *testing.T) {
	record := `{"version":1,"servers":[{"id":"bbbb","name":"x","transport":"stdio","command":"cb","timeout_ms":` + loadDigits + `}]}`
	dir, kas := seedStoreDir(t, record, "")
	logs := captureSlog(t)
	openSeeded(t, dir, kas)
	assertLoadLogValueFree(t, logs.String(), "moved aside", "position 1")
}

func TestLoad_AnInvalidStoredIssuerLogsNoValue(t *testing.T) {
	record := `{"version":1,"servers":[],"identity_provider":{"issuer":"` + loadMarker + `","client_id":"c"}}`
	dir, kas := seedStoreDir(t, record, "")
	logs := captureSlog(t)
	openSeeded(t, dir, kas)
	assertLoadLogValueFree(t, logs.String(), "identity provider is unreadable", "issuer")
}

// An import refused for a name conflict names the pasted server by its paste position and a held entry by its
// mcp.json position, never by the name.
func TestImport_ANameConflictIsReportedByPositionOnly(t *testing.T) {
	paste := json.RawMessage(`{"mcpServers":{"ok":{"command":"c-ok"},"` + loadMarker + `":{"command":"different"}}}`)
	t.Run("stored", func(t *testing.T) {
		s, mux := newRoutedStore(t)
		if _, err := s.Create(t.Context(), &Server{Name: loadMarker, Transport: TransportStdio, Command: "c1", Enabled: true}); err != nil {
			t.Fatal(err)
		}
		logs := captureSlog(t)
		rec := doJSON(t, mux, http.MethodPost, "/api/mcp/import", paste)
		assertConflictValueFree(t, rec, logs.String(), "server 2")
	})
	t.Run("held", func(t *testing.T) {
		record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"` + loadMarker + `","transport":"stdio","command":"cb","args":"x","enabled":true}]}`
		dir, kas := seedStoreDir(t, record, "")
		s := openSeeded(t, dir, kas)
		mux := http.NewServeMux()
		s.RegisterRoutes(mux)
		logs := captureSlog(t)
		rec := doJSON(t, mux, http.MethodPost, "/api/mcp/import", paste)
		assertConflictValueFree(t, rec, logs.String(), "server 2", "entry 2 of marotte's mcp.json")
	})
	// An entry whose name does not read holds KAS's other keys too; the named entry keeps its own position.
	t.Run("held beside an unnamed entry", func(t *testing.T) {
		record := `{"version":1,"servers":[
{"id":"aaaa","name":"one","transport":"stdio","command":"c1","enabled":true},
{"id":"bbbb","name":"` + loadMarker + `","transport":"stdio","command":"cb","args":"x","enabled":true},
{"id":"cccc","name":5,"transport":"stdio","command":"cc","enabled":true}]}`
		dir, kas := seedStoreDir(t, record, `{"mcpServers":{"one":{"command":"c1"},"`+strings.ToUpper(loadMarker)+`":{"command":"cb"}}}`)
		s := openSeeded(t, dir, kas)
		mux := http.NewServeMux()
		s.RegisterRoutes(mux)
		logs := captureSlog(t)
		rec := doJSON(t, mux, http.MethodPost, "/api/mcp/import", paste)
		assertConflictValueFree(t, rec, logs.String(), "server 2", "entry 2 of marotte's mcp.json")
	})
}

func assertConflictValueFree(t *testing.T, rec *httptest.ResponseRecorder, logs string, wants ...string) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body %s)", rec.Code, body)
	}
	if !strings.Contains(logs, "name conflict") {
		t.Errorf("no Debug record of the conflict:\n%s", logs)
	}
	for _, out := range []string{body, logs} {
		if strings.Contains(out, loadMarker) {
			t.Errorf("the conflict quotes the server name: %s", out)
		}
		for _, w := range wants {
			if !strings.Contains(out, w) {
				t.Errorf("the conflict lacks %q: %s", w, out)
			}
		}
	}
}

// Servers are taken in name order; a refusal still names the one it is about by its place in the paste.
func TestImport_ARefusalNamesThePastePositionNotTheNameOrder(t *testing.T) {
	_, mux := newRoutedStore(t)
	rec := doJSON(t, mux, http.MethodPost, "/api/mcp/import",
		json.RawMessage(`{"mcpServers":{"zeta":{"command":"c"},"alpha":{"url":"ftp://example.test/mcp"}}}`))
	if body := rec.Body.String(); rec.Code != http.StatusBadRequest || !strings.Contains(body, "server 2:") {
		t.Errorf("import = %d %s, want a 400 naming server 2", rec.Code, body)
	}
}
