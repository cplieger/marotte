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

// refusalOf reads the house {error, code} envelope.
func refusalOf(t *testing.T, rec *httptest.ResponseRecorder) (msg, code string) {
	t.Helper()
	var out struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return out.Error, out.Code
}

func pushEnvironments(h *Runtime, params string) {
	h.engineNotification(nil, &marotte.RPCResponse{Method: methodKiroEnvironmentChanged, Params: json.RawMessage(params)})
}

const oneSandboxPush = `{"kind":"sandbox","availability":"available","sandboxes":[` +
	`{"executionEnvironmentId":"env-1","displayName":"dev box","status":"RUNNING","createdAt":"2026-12-01T10:00:00.000Z","idleTimeoutMinutes":60}]}`

// A pushed list reaches the engine lane's workspace dispatch, GET /api/environments and one environments_changed.
func TestEnvironmentChanged_UpdatesSnapshotAndBroadcasts(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	if v := environmentsOf(t, h); v.Availability != marotte.EnvironmentsUnavailable || v.Reason != "loading" || v.Seq != 0 {
		t.Errorf("before any push = %+v, want unavailable, loading, seq 0", v)
	}
	before := len(eventsOfType(h, marotte.EventEnvironmentsChanged))

	pushEnvironments(h, oneSandboxPush)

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
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	pushEnvironments(h, oneSandboxPush)
	pushEnvironments(h, `{"kind":"sandbox","availability":"unavailable","reason":"signedOut","message":"No one is signed in to Kiro."}`)

	v := environmentsOf(t, h)
	if v.Availability != marotte.EnvironmentsUnavailable || v.Reason != "signedOut" || v.Message != "No one is signed in to Kiro." || len(v.Sandboxes) != 0 {
		t.Errorf("view = %+v, want unavailable, signedOut, KAS's message and no sandboxes", v)
	}
}

// GET and the SSE frame carry the same boot and seq; each push moves seq up by one under one boot.
func TestEnvironments_SeqMonotonic(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	initial := environmentsOf(t, h)
	if initial.Boot == "" {
		t.Fatal("the view before any push names no boot")
	}
	pushEnvironments(h, oneSandboxPush)
	pushEnvironments(h, oneSandboxPush)

	got := environmentsOf(t, h)
	if got.Boot != initial.Boot || got.Seq != 2 {
		t.Errorf("after two pushes boot %q seq %d, want boot %q seq 2", got.Boot, got.Seq, initial.Boot)
	}
	events := eventsOfType(h, marotte.EventEnvironmentsChanged)
	if len(events) == 0 {
		t.Fatal("no environments_changed frame")
	}
	var frame marotte.EnvironmentsView
	if err := json.Unmarshal(events[len(events)-1].Payload, &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Boot != got.Boot || frame.Seq != got.Seq {
		t.Errorf("frame boot %q seq %d, GET boot %q seq %d: want the same pair", frame.Boot, frame.Seq, got.Boot, got.Seq)
	}
	other, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, other) })
	if environmentsOf(t, other).Boot == initial.Boot {
		t.Error("two runtimes share one boot")
	}
}

// Each KAS outcome answers its own status and code; an outcome KAS adds later is a bad gateway.
func TestEnvironmentOutcomeStatus(t *testing.T) {
	t.Parallel()
	for outcome, want := range map[string]struct {
		code   string
		status int
	}{
		"created":             {"", http.StatusNoContent},
		"accepted":            {"", http.StatusNoContent},
		"ready":               {"", http.StatusNoContent},
		"notFound":            {"environment_not_found", http.StatusNotFound},
		"conflict":            {"environment_conflict", http.StatusConflict},
		"environmentNotReady": {"environment_not_ready", http.StatusConflict},
		"quotaExceeded":       {"quota_exceeded", http.StatusTooManyRequests},
		"forbidden":           {"forbidden", http.StatusForbidden},
		"unavailable":         {"environments_unavailable", http.StatusServiceUnavailable},
		"somethingNew":        {"engine_failed", http.StatusBadGateway},
	} {
		if status, code := environmentOutcome(outcome); status != want.status || code != want.code {
			t.Errorf("environmentOutcome(%q) = %d %q, want %d %q", outcome, status, code, want.status, want.code)
		}
	}
}

// Every refusal is the house {error, code} envelope, so a 409 not-ready and a 409 conflict differ only in code.
func TestEnvironmentRefusal_CarriesCode(t *testing.T) {
	t.Parallel()
	t.Run("a refusal answers KAS's message and its code", func(t *testing.T) {
		h, _, br := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		br.setCallResult(methodKiroEnvironmentStop, json.RawMessage(`{"outcome":"conflict","message":"The sandbox is already stopping."}`))
		rec := environmentRequest(t, h, http.MethodPost, "/api/environments/env-1/stop", "")
		if msg, code := refusalOf(t, rec); rec.Code != http.StatusConflict || msg != "The sandbox is already stopping." || code != "environment_conflict" {
			t.Errorf("stop = %d %s, want 409 environment_conflict with KAS's message", rec.Code, rec.Body.String())
		}
		if got := br.paramsFor(methodKiroEnvironmentStop)["executionEnvironmentId"]; got != "env-1" {
			t.Errorf("stop params id = %v, want env-1", got)
		}
	})
	t.Run("an engine with no sandbox service answers 503", func(t *testing.T) {
		h, _, br := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		br.mu.Lock()
		br.callRPCErrs = map[string]*marotte.RPCError{methodKiroEnvironmentResume: {
			Code: -32000, Message: "Persistent sandboxes are not available.", Data: json.RawMessage(`{"errorType":"PersistentSandboxesUnavailableError"}`),
		}}
		br.mu.Unlock()
		rec := environmentRequest(t, h, http.MethodPost, "/api/environments/env-1/resume", "")
		if _, code := refusalOf(t, rec); rec.Code != http.StatusServiceUnavailable || code != "environments_unavailable" {
			t.Errorf("resume = %d %s, want 503 environments_unavailable", rec.Code, rec.Body.String())
		}
	})
	t.Run("invalid params answer 400 with KAS's text", func(t *testing.T) {
		h, _, br := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		br.mu.Lock()
		br.callRPCErrs = map[string]*marotte.RPCError{methodKiroEnvironmentCreate: {Code: rpcInvalidParams, Message: "displayName must not be empty"}}
		br.mu.Unlock()
		rec := environmentRequest(t, h, http.MethodPost, "/api/environments", `{"display_name":""}`)
		if msg, code := refusalOf(t, rec); rec.Code != http.StatusBadRequest || msg != "displayName must not be empty" || code != "invalid_request" {
			t.Errorf("create = %d %s, want 400 invalid_request with KAS's text", rec.Code, rec.Body.String())
		}
	})
	t.Run("an unknown outcome answers 502", func(t *testing.T) {
		h, _, br := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		br.setCallResult(methodKiroEnvironmentDelete, json.RawMessage(`{"outcome":"somethingNew","message":"?"}`))
		rec := environmentRequest(t, h, http.MethodDelete, "/api/environments/env-1", "")
		if _, code := refusalOf(t, rec); rec.Code != http.StatusBadGateway || code != "engine_failed" {
			t.Errorf("delete = %d %s, want 502 engine_failed", rec.Code, rec.Body.String())
		}
	})
	t.Run("an id that cannot name a sandbox is refused before any call", func(t *testing.T) {
		h, _, br := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		for _, path := range []string{"/api/environments/local/stop", "/api/environments/a%20b/stop", "/api/environments/" + strings.Repeat("x", 129) + "/stop"} {
			rec := environmentRequest(t, h, http.MethodPost, path, "")
			if _, code := refusalOf(t, rec); rec.Code != http.StatusBadRequest || code != "invalid_request" {
				t.Errorf("POST %s = %d %s, want 400 invalid_request", path, rec.Code, rec.Body.String())
			}
		}
		if n := br.callCount(methodKiroEnvironmentStop); n != 0 {
			t.Errorf("stop calls = %d, want 0", n)
		}
	})
}

// Create passes the user's values through and leaves an absent one to KAS's default; its answer relays none of
// KAS's result, which the next environments_changed push carries.
func TestEnvironmentCreate_PassesValues(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroEnvironmentCreate, json.RawMessage(`{"outcome":"created","sandbox":{"executionEnvironmentId":"env-2"}}`))
	rec := environmentRequest(t, h, http.MethodPost, "/api/environments", `{"display_name":"box","idle_timeout_minutes":30}`)
	p := br.paramsFor(methodKiroEnvironmentCreate)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 || p["displayName"] != "box" || fmt.Sprint(p["idleTimeoutMinutes"]) != "30" {
		t.Errorf("create = %d %q, params %v; want 204 with no body, displayName box and 30 minutes", rec.Code, rec.Body.String(), p)
	}
	if _, sent := p["extraVolumeSizeGiB"]; sent {
		t.Errorf("params %v carry an extra volume the user did not ask for", p)
	}
}
