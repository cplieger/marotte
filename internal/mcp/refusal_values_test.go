package mcp

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const refusalMarker = "review-marker"

// assertRefusalValueFree checks a 400's body and the captured log for a refused value and for what must name the
// refusal instead.
func assertRefusalValueFree(t *testing.T, rec *httptest.ResponseRecorder, logs string, bad []string, wants ...string) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, body)
	}
	for _, out := range []string{body, logs} {
		for _, b := range bad {
			if strings.Contains(out, b) {
				t.Errorf("the refusal quotes %q: %s", b, out)
			}
		}
	}
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("the response lacks %q: %s", w, body)
		}
	}
}

func TestCreate_AnOutOfRangeTimeoutIsRefusedWithoutItsValue(t *testing.T) {
	_, mux := newRoutedStore(t)
	logs := captureSlog(t)
	rec := doJSON(t, mux, http.MethodPost, "/api/mcp", map[string]any{
		"transport": "stdio", "name": "x", "command": "npx", "timeout_ms": 7654321,
	})
	assertRefusalValueFree(t, rec, logs.String(), []string{"7654321"}, "timeout_ms must be between 0 and 600000")
}

func TestCreate_AnUnknownTransportIsRefusedWithoutItsValue(t *testing.T) {
	_, mux := newRoutedStore(t)
	logs := captureSlog(t)
	req := httptest.NewRequest(http.MethodPost, "/api/mcp",
		bytes.NewReader([]byte(`{"transport":"`+refusalMarker+`","name":"x"}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	assertRefusalValueFree(t, rec, logs.String(), []string{refusalMarker}, "invalid json")
	if !strings.Contains(logs.String(), "decode invalid json") {
		t.Errorf("no Debug record of the refusal:\n%s", logs)
	}
}

func TestUpdate_AnOriginChangeNamesThePreservedHeaderByPosition(t *testing.T) {
	s, mux := newRoutedStore(t)
	stored, err := s.Create(t.Context(), &Server{
		Transport: transportHTTP, Name: "hosted", URL: "https://old.example.com/mcp",
		Headers: []keyPair{
			{Name: "X-Plain", Value: "v"},
			{Name: "X-" + refusalMarker, Value: "Bearer old-origin-token"},
		},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	logs := captureSlog(t)
	rec := doJSON(t, mux, http.MethodPut, "/api/mcp/"+stored.ID.String(), map[string]any{
		"transport": "http", "name": "hosted", "url": refusalMarker, "enabled": true,
		"headers": []map[string]string{
			{"name": "X-Plain", "value": "v"},
			{"name": "X-" + refusalMarker, "value": secretMask},
		},
	})
	assertRefusalValueFree(t, rec, logs.String(), []string{refusalMarker}, "header 2")
}
