package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

const (
	testGatewayURL = "https://gw.example.com/v1"
	testGatewayKey = "gw-k3y-never-shown"
)

// gatewayHub is a hub whose account is governed by a grace gateway at testGatewayURL with no key stored.
func gatewayHub(t *testing.T) (*Runtime, *fakeBridge) {
	t.Helper()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	joinInflight(h)
	reportAccount(t, h, marotte.GovernanceStatePayload{
		Known: true, IsEnterprise: true,
		Gateway: &marotte.GovernanceGateway{State: marotte.GatewayStateGrace, URL: testGatewayURL},
	})
	// An enterprise account moves the engine's spawn inputs, so the engine restarts once; a call before it lands
	// finds no engine.
	src := fakeSourceOf(t, h)
	eng := waitGenerations(t, src, 2)
	waitReady(t, h.engine, 2)
	// A generation reads ready before its spawn starts the ready hook's and the resume's work, and an inflight Add
	// from zero beside a caller's joinInflight is a WaitGroup misuse; the supervisor watches Done only after.
	<-eng.watched
	return h, src.lane
}

func sendGatewayKey(h *Runtime, method, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	h.config.registerGovernanceRoutes(mux)
	req := httptest.NewRequest(method, "/api/governance/gateway-key", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestGatewayKeySet_CallsSetKeyWithCachedURL(t *testing.T) {
	logs := captureLogs(t)
	h, lane := gatewayHub(t)

	rec := sendGatewayKey(h, http.MethodPut, `{"url":"`+testGatewayURL+`","key":"`+testGatewayKey+`"}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("PUT = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
	if p := lane.paramsFor(methodKiroGatewaySetKey); p["url"] != testGatewayURL || p["key"] != testGatewayKey {
		t.Errorf("setKey params = %v, want the gateway url and the key", p)
	}
	if g := h.config.governance.peek().Gateway; g == nil || !g.KeyStored || g.KeyUpdatedBy != "user" {
		t.Errorf("cached gateway = %+v, want the key stored by the user", g)
	}
	if code := sendGatewayKey(h, http.MethodPut, `{"url":"`+testGatewayURL+`","key":""}`).Code; code != http.StatusBadRequest {
		t.Errorf("empty key = %d, want 400", code)
	}
	if strings.Contains(logs.String(), testGatewayKey) || strings.Contains(rec.Body.String(), testGatewayKey) {
		t.Errorf("the key reached a log line or the reply: %s", logs.String())
	}
}

func TestGatewayKeySet_StaleURLIsConflict(t *testing.T) {
	t.Parallel()
	h, lane := gatewayHub(t)

	rec := sendGatewayKey(h, http.MethodPut, `{"url":"https://old-gw.example.com","key":"`+testGatewayKey+`"}`)

	if rec.Code != http.StatusConflict {
		t.Fatalf("stale url = %d, want 409; body %s", rec.Code, rec.Body.String())
	}
	if n := countCalls(lane, methodKiroGatewaySetKey); n != 0 {
		t.Errorf("setKey calls = %d, want 0: a key is never stored for a gateway the user did not see", n)
	}
	reportAccount(t, h, marotte.GovernanceStatePayload{Known: true, IsEnterprise: true})
	if code := sendGatewayKey(h, http.MethodDelete, `{"url":"`+testGatewayURL+`"}`).Code; code != http.StatusConflict {
		t.Errorf("no gateway in force = %d, want 409", code)
	}
}

func TestGatewayKeySet_InvalidKeyIs400AndUnwritableIs502(t *testing.T) {
	logs := captureLogs(t)
	h, lane := gatewayHub(t)
	put := `{"url":"` + testGatewayURL + `","key":"` + testGatewayKey + `"}`

	lane.setCallRPCErr(methodKiroGatewaySetKey, &marotte.RPCError{
		Code: rpcInvalidParams, Message: "Invalid params: key must hold no control character other than tab, and no character above U+00FF",
	})
	invalid := sendGatewayKey(h, http.MethodPut, put)
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), "Key must hold no control character") {
		t.Errorf("invalid key = %d %s, want 400 with kiro-cli's sentence", invalid.Code, invalid.Body.String())
	}

	lane.setCallRPCErr(methodKiroGatewaySetKey, &marotte.RPCError{
		Code: -32000, Message: "Kiro can’t save to your gateway key file: the folder is read-only.",
		Data: []byte(`{"errorType":"GatewayKeyFileUnwritableError","retryErrorType":"CLIENT_ERROR"}`),
	})
	unwritable := sendGatewayKey(h, http.MethodPut, put)
	if unwritable.Code != http.StatusBadGateway || !strings.Contains(unwritable.Body.String(), "gateway key file") {
		t.Errorf("unwritable file = %d %s, want 502 with kiro-cli's sentence", unwritable.Code, unwritable.Body.String())
	}

	lane.setCallRPCErr(methodKiroGatewaySetKey, &marotte.RPCError{Code: -32603, Message: "boom"})
	other := sendGatewayKey(h, http.MethodPut, put)
	if other.Code != http.StatusBadGateway {
		t.Errorf("other refusal = %d, want 502", other.Code)
	}
	for name, got := range map[string]string{
		"logs": logs.String(), "invalid": invalid.Body.String(), "unwritable": unwritable.Body.String(), "other": other.Body.String(),
	} {
		if strings.Contains(got, testGatewayKey) {
			t.Errorf("%s carry the key: %s", name, got)
		}
	}
}

func TestGatewayKeyRemove_CallsRemoveKey(t *testing.T) {
	t.Parallel()
	h, lane := gatewayHub(t)
	if rec := sendGatewayKey(h, http.MethodPut, `{"url":"`+testGatewayURL+`","key":"`+testGatewayKey+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("Setup: PUT = %d; body %s", rec.Code, rec.Body.String())
	}

	rec := sendGatewayKey(h, http.MethodDelete, `{"url":"`+testGatewayURL+`"}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
	p := lane.paramsFor(methodKiroGatewayRemoveKey)
	if p["url"] != testGatewayURL {
		t.Errorf("removeKey params = %v, want the gateway url", p)
	}
	if _, ok := p["key"]; ok {
		t.Errorf("removeKey params = %v, want no key", p)
	}
	if g := h.config.governance.peek().Gateway; g == nil || g.KeyStored || g.KeyUpdatedBy != "" {
		t.Errorf("cached gateway = %+v, want no key stored", g)
	}
}

// A refusal that echoes the key, in its message or its details, carries it to no log line or response body.
func TestGatewayKeySet_ReflectingRefusalNeverCarriesTheKey(t *testing.T) {
	logs := captureLogs(t)
	h, lane := gatewayHub(t)
	put := `{"url":"` + testGatewayURL + `","key":"` + testGatewayKey + `"}`
	bodies := map[string]string{}
	for name, refusal := range map[string]*marotte.RPCError{
		"invalid":    {Code: rpcInvalidParams, Message: "Invalid params: key " + testGatewayKey + " is malformed"},
		"unwritable": {Code: -32000, Message: "cannot write " + testGatewayKey, Data: []byte(`{"errorType":"GatewayKeyFileUnwritableError"}`)},
		"details":    {Code: -32603, Message: "failed", Data: []byte(`{"details":"key=` + testGatewayKey + `"}`)},
		"message":    {Code: -32603, Message: "refused " + testGatewayKey},
	} {
		lane.setCallRPCErr(methodKiroGatewaySetKey, refusal)
		bodies[name] = sendGatewayKey(h, http.MethodPut, put).Body.String()
	}
	bodies["logs"] = logs.String()
	for name, got := range bodies {
		if strings.Contains(got, testGatewayKey) {
			t.Errorf("%s carry the key: %s", name, got)
		}
	}
}

// A key the organization requires is never removed: kiro-cli refuses no state, so marotte refuses it first.
func TestGatewayKeyRemove_EnforcedIsConflict(t *testing.T) {
	t.Parallel()
	h, lane := gatewayHub(t)
	reportAccount(t, h, marotte.GovernanceStatePayload{
		Known: true, IsEnterprise: true,
		Gateway: &marotte.GovernanceGateway{State: marotte.GatewayStateEnforced, URL: testGatewayURL, KeyStored: true},
	})

	rec := sendGatewayKey(h, http.MethodDelete, `{"url":"`+testGatewayURL+`"}`)

	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Your organization requires a gateway key, so it can’t be removed.") {
		t.Fatalf("DELETE while enforced = %d %s, want 409 with the refusal", rec.Code, rec.Body.String())
	}
	if n := countCalls(lane, methodKiroGatewayRemoveKey); n != 0 {
		t.Errorf("removeKey calls = %d, want 0", n)
	}
}
