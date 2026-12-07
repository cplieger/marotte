package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func environmentRequest(t *testing.T, h *Runtime, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.registerEnvironmentRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body)))
	return rec
}

func environmentsOf(t *testing.T, h *Runtime) marotte.EnvironmentsView {
	t.Helper()
	rec := environmentRequest(t, h, http.MethodGet, "/api/environments", "")
	var v marotte.EnvironmentsView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("GET /api/environments = %d %q: %v", rec.Code, rec.Body.String(), err)
	}
	return v
}

// A pushed list reaches the engine lane's workspace dispatch, GET /api/environments and one environments_changed.
func TestEnvironmentChanged_UpdatesSnapshotAndBroadcasts(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	if v := environmentsOf(t, h); v.Availability != marotte.EnvironmentsUnavailable || v.Reason != "loading" {
		t.Errorf("before any push = %+v, want unavailable, loading", v)
	}
	before := len(eventsOfType(h, marotte.EventEnvironmentsChanged))

	h.engineNotification(&marotte.RPCResponse{Method: methodKiroEnvironmentChanged, Params: json.RawMessage(`{"kind":"sandbox","availability":"available","sandboxes":[` +
		`{"executionEnvironmentId":"env-1","displayName":"dev box","status":"RUNNING","createdAt":"2026-12-01T10:00:00.000Z","idleTimeoutMinutes":60}]}`)})

	v := environmentsOf(t, h)
	want := marotte.EnvironmentSandbox{ID: "env-1", DisplayName: "dev box", Status: "RUNNING", CreatedAt: "2026-12-01T10:00:00.000Z", IdleTimeoutMinutes: 60}
	if v.Availability != marotte.EnvironmentsAvailable || len(v.Sandboxes) != 1 || v.Sandboxes[0] != want {
		t.Errorf("after the push = %+v, want available with %+v", v, want)
	}
	if got := eventsOfType(h, marotte.EventEnvironmentsChanged); len(got) != before+1 {
		t.Errorf("environments_changed events = %d, want %d", len(got), before+1)
	}
}

// An unavailable push replaces the held list with KAS's reason and message.
func TestEnvironmentChanged_UnavailableCarriesReason(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	h.engineNotification(&marotte.RPCResponse{Method: methodKiroEnvironmentChanged, Params: json.RawMessage(
		`{"kind":"sandbox","availability":"available","sandboxes":[{"executionEnvironmentId":"env-1","displayName":"a","status":"RUNNING","createdAt":"x"}]}`,
	)})
	h.engineNotification(&marotte.RPCResponse{Method: methodKiroEnvironmentChanged, Params: json.RawMessage(
		`{"kind":"sandbox","availability":"unavailable","reason":"signedOut","message":"No one is signed in to Kiro."}`,
	)})

	v := environmentsOf(t, h)
	if v.Availability != marotte.EnvironmentsUnavailable || v.Reason != "signedOut" || v.Message != "No one is signed in to Kiro." || len(v.Sandboxes) != 0 {
		t.Errorf("view = %+v, want unavailable, signedOut, KAS's message and no sandboxes", v)
	}
}

// Each KAS outcome answers its own status; a verb's call carries the path's id.
func TestEnvironmentOutcomeStatus(t *testing.T) {
	t.Parallel()
	for outcome, want := range map[string]int{
		"created": http.StatusCreated, "accepted": http.StatusOK, "notFound": http.StatusNotFound,
		"conflict": http.StatusConflict, "quotaExceeded": http.StatusTooManyRequests, "forbidden": http.StatusForbidden,
		"unavailable": http.StatusServiceUnavailable, "somethingNew": http.StatusBadGateway,
	} {
		if got := environmentOutcomeStatus(outcome); got != want {
			t.Errorf("environmentOutcomeStatus(%q) = %d, want %d", outcome, got, want)
		}
	}
	t.Run("a refusal answers KAS's message", func(t *testing.T) {
		h, _, br := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		br.setCallResult(methodKiroEnvironmentStop, json.RawMessage(`{"outcome":"conflict","message":"The sandbox is already stopping."}`))
		rec := environmentRequest(t, h, http.MethodPost, "/api/environments/env-1/stop", "")
		if rec.Code != http.StatusConflict || errorOf(t, rec) != "The sandbox is already stopping." {
			t.Errorf("stop = %d %s, want 409 with KAS's message", rec.Code, rec.Body.String())
		}
		if got := br.paramsFor(methodKiroEnvironmentStop)["executionEnvironmentId"]; got != "env-1" {
			t.Errorf("stop params id = %v, want env-1", got)
		}
	})
	t.Run("an engine with no sandbox service answers 503", func(t *testing.T) {
		h, _, br := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		br.mu.Lock()
		br.callRPCErrs = map[string]*marotte.RPCError{methodKiroEnvironmentResume: {
			Code: -32000, Message: "Persistent sandboxes are not available.", Data: json.RawMessage(`{"errorType":"PersistentSandboxesUnavailableError"}`),
		}}
		br.mu.Unlock()
		rec := environmentRequest(t, h, http.MethodPost, "/api/environments/env-1/resume", "")
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("resume = %d %s, want 503", rec.Code, rec.Body.String())
		}
	})
	t.Run("create passes the user's values through", func(t *testing.T) {
		h, _, br := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		br.setCallResult(methodKiroEnvironmentCreate, json.RawMessage(`{"outcome":"created","sandbox":{"executionEnvironmentId":"env-2"}}`))
		rec := environmentRequest(t, h, http.MethodPost, "/api/environments", `{"display_name":"box","idle_timeout_minutes":30}`)
		p := br.paramsFor(methodKiroEnvironmentCreate)
		if rec.Code != http.StatusCreated || p["displayName"] != "box" || fmt.Sprint(p["idleTimeoutMinutes"]) != "30" {
			t.Errorf("create = %d, params %v; want 201 with displayName box and 30 minutes", rec.Code, p)
		}
		if _, sent := p["extraVolumeSizeGiB"]; sent {
			t.Errorf("params %v carry an extra volume the user did not ask for", p)
		}
	})
}
