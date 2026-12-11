package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/toolbelt/v3"
)

type switchableTools struct {
	engine *toolbelt.Engine
	down   error
	mu     sync.Mutex
}

func (s *switchableTools) Engine() (*toolbelt.Engine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.engine == nil {
		return nil, s.down
	}
	return s.engine, nil
}

func (s *switchableTools) bringUp(e *toolbelt.Engine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.engine = e
}

func serveTools(t *testing.T, api http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, http.NoBody))
	return rec
}

func TestToolsAPI_SaysWhyWhileTheEngineIsDown(t *testing.T) {
	api := &toolsAPI{src: &switchableTools{down: errors.New("tools.json is invalid: manifest version 1, want 2")}}

	rec := serveTools(t, api, "/api/tools")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/tools with the engine down = %d, want 503", rec.Code)
	}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if body.Code != errCodeToolsUnavailable || body.Error != "tools.json is invalid: manifest version 1, want 2" {
		t.Errorf("GET /api/tools body = %+v, want code %q and the source's reason", body, errCodeToolsUnavailable)
	}
}

func TestToolsAPI_ServesAnEngineThatCameUpAfterTheRoutesWereMounted(t *testing.T) {
	src := &switchableTools{down: errors.New("down")}
	api := &toolsAPI{src: src}
	if rec := serveTools(t, api, "/api/tools"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("Setup: GET /api/tools with the engine down = %d, want 503", rec.Code)
	}
	dir := t.TempDir()
	engine, err := toolbelt.New(&toolbelt.Config{ConfigDir: dir, ToolsDir: filepath.Join(dir, "tools")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopEngine(t, engine) })

	src.bringUp(engine)
	rec := serveTools(t, api, "/api/tools")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/tools after the engine came up = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var inv toolbelt.Inventory
	if err := json.Unmarshal(rec.Body.Bytes(), &inv); err != nil {
		t.Errorf("GET /api/tools body %q is not an inventory: %v", rec.Body.String(), err)
	}
}

// The request id is read from the context Logging set, so a refusal writer on another httpserver
// major than the access log's would answer without it.
func TestToolsAPI_AnErrorBodyServedThroughTheMiddlewareStackCarriesTheRequestID(t *testing.T) {
	dir := t.TempDir()
	engine, err := toolbelt.New(&toolbelt.Config{ConfigDir: dir, ToolsDir: filepath.Join(dir, "tools")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopEngine(t, engine) })
	mux := http.NewServeMux()
	api := &toolsAPI{src: &switchableTools{engine: engine}}
	mux.Handle(toolsAPIPrefix+"/", api)
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	h := httpserver.Chain(mux, (&Server{agent: &fakeEngine{}}).middlewareStack(baseCSPPolicy, idem)...)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, toolsAPIPrefix+"/jobs/no-such-job/cancel", http.NoBody))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST cancel of an unknown job = %d %s, want 404", rec.Code, rec.Body.String())
	}
	var body toolsRefusal
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if body.Error != "no such job" || body.Code != "not_found" {
		t.Errorf("error body = %s, want marotte's envelope with error %q and code not_found", strings.TrimSpace(rec.Body.String()), "no such job")
	}
	logged := rec.Header().Get(httpserver.HeaderRequestID)
	if logged == "" {
		t.Fatalf("the response carries no %s header, so the access log minted no id", httpserver.HeaderRequestID)
	}
	if body.RequestID != logged {
		t.Errorf("error body request_id = %q, want the access log's %q (body %s)", body.RequestID, logged, strings.TrimSpace(rec.Body.String()))
	}
}

// toolbelt writes a refusal with detail through its own writer, so the request id must match there too.
func TestToolsAPI_ADependentsRefusalServedThroughTheMiddlewareStackCarriesTheRequestID(t *testing.T) {
	dir := t.TempDir()
	engine, err := toolbelt.New(&toolbelt.Config{ConfigDir: dir, ToolsDir: filepath.Join(dir, "tools")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopEngine(t, engine) })
	mux := http.NewServeMux()
	mux.Handle(toolsAPIPrefix+"/", &toolsAPI{src: &switchableTools{engine: engine}})
	mux.Handle(toolsAPIPrefix, &toolsAPI{src: &switchableTools{engine: engine}})
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	h := httpserver.Chain(mux, docServer(t.TempDir()).middlewareStack(baseCSPPolicy, idem)...)
	for _, add := range []string{
		`{"name":"base","source":"manual","install":"true","version":"1.0","pin":true}`,
		`{"name":"top","source":"manual","install":"true","version":"1.0","pin":true,"requires":["base"]}`,
	} {
		if rec := sendTools(h, http.MethodPost, toolsAPIPrefix, add); rec.Code != http.StatusAccepted {
			t.Fatalf("Setup: POST %s = %d %s, want 202", add, rec.Code, rec.Body.String())
		}
	}

	rec := sendTools(h, http.MethodDelete, toolsAPIPrefix+"/base", "")

	if rec.Code != http.StatusConflict {
		t.Fatalf("DELETE base, which the enabled top requires = %d %s, want 409", rec.Code, rec.Body.String())
	}
	var body struct {
		Code       string   `json:"code"`
		RequestID  string   `json:"request_id"`
		Dependents []string `json:"dependents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if body.Code != "tool_has_dependents" || !slices.Equal(body.Dependents, []string{"top"}) {
		t.Errorf("DELETE base body = %s, want code tool_has_dependents naming top", strings.TrimSpace(rec.Body.String()))
	}
	logged := rec.Header().Get(httpserver.HeaderRequestID)
	if logged == "" || body.RequestID != logged {
		t.Errorf("body request_id = %q, header %s = %q, want the same non-empty id", body.RequestID, httpserver.HeaderRequestID, logged)
	}
}

// toolsRefusal is marotte's error envelope, which the client reads a refusal's text from.
type toolsRefusal struct {
	Error     string `json:"error"`
	Code      string `json:"code"`
	RequestID string `json:"request_id"`
}

func sendTools(api http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	api.ServeHTTP(rec, req)
	return rec
}

func TestToolsAPI_APlainToolbeltRefusalAnswersInMarottesEnvelope(t *testing.T) {
	dir := t.TempDir()
	engine, err := toolbelt.New(&toolbelt.Config{ConfigDir: dir, ToolsDir: filepath.Join(dir, "tools")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopEngine(t, engine) })
	api := &toolsAPI{src: &switchableTools{engine: engine}}
	const add = `{"name":"hello","source":"manual","install":"true","disabled":true}`
	if rec := sendTools(api, http.MethodPost, toolsAPIPrefix, add); rec.Code != http.StatusAccepted {
		t.Fatalf("Setup: POST the hello template = %d %s, want 202", rec.Code, rec.Body.String())
	}

	rec := sendTools(api, http.MethodPost, toolsAPIPrefix, add)

	if rec.Code != http.StatusConflict {
		t.Fatalf("POST hello again = %d %s, want 409", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if text, _ := body["error"].(string); text == "" || body["code"] != "tool_exists" {
		t.Errorf("POST hello again body = %s, want error set and code tool_exists", strings.TrimSpace(rec.Body.String()))
	}
	if _, ok := body["message"]; ok {
		t.Errorf("POST hello again body = %s, want marotte's envelope, not httpserver's message", strings.TrimSpace(rec.Body.String()))
	}
}

// aptRefusalHere is the reason toolbelt gives an apt install on this host. It skips where apt can
// install, or where there is no apt-get.
func aptRefusalHere(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("apt-get"); err != nil {
		t.Skip("no apt-get here, so this is not a Debian-derived host")
	}
	reason := toolbelt.AptUnavailableReason()
	if reason == "" {
		t.Skip("root on a writable root filesystem, where apt can install")
	}
	return reason
}

func TestToolsAPI_AnAptRowWhereAptCannotInstallSaysWhy(t *testing.T) {
	want := aptRefusalHere(t)
	dir := t.TempDir()
	engine, err := toolbelt.New(&toolbelt.Config{ConfigDir: dir, ToolsDir: filepath.Join(dir, "tools")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopEngine(t, engine) })
	api := &toolsAPI{src: &switchableTools{engine: engine}}
	send := func(method, path, body string) *httptest.ResponseRecorder { return sendTools(api, method, path, body) }
	// A recorded version: toolbelt v3.16.0-dev.7 records no last_error when a versionless row's resolve fails.
	if rec := send(http.MethodPost, toolsAPIPrefix, `{"name":"sl","source":"apt:sl","version":"5.02-1","disabled":true}`); rec.Code != http.StatusAccepted {
		t.Fatalf("Setup: POST the apt:sl template = %d %s, want 202", rec.Code, rec.Body.String())
	}

	rec := send(http.MethodPatch, toolsAPIPrefix+"/sl", `{"disabled":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("PATCH sl enabled = %d %s, want 202", rec.Code, rec.Body.String())
	}
	var reply struct {
		Job *toolbelt.Job `json:"job"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Job == nil {
		t.Fatalf("PATCH sl reply %q carries no job (decode error %v)", rec.Body.String(), err)
	}
	if _, err := engine.Wait(t.Context(), reply.Job.ID); err != nil {
		t.Fatalf("wait for the install job: %v", err)
	}
	var inv toolbelt.Inventory
	if err := json.Unmarshal(serveTools(t, api, toolsAPIPrefix).Body.Bytes(), &inv); err != nil {
		t.Fatalf("decode the inventory: %v", err)
	}
	i := slices.IndexFunc(inv.Tools, func(r toolbelt.ToolInfo) bool { return r.Name == "sl" })
	if i < 0 {
		t.Fatalf("the inventory has no sl row: %+v", inv.Tools)
	}
	if got := inv.Tools[i].LastError; got != want {
		t.Errorf("sl row last_error = %q, want %q", got, want)
	}
}

// stopEngine shuts engine down and fails t if its cleanup did not finish.
func stopEngine(t *testing.T, engine *toolbelt.Engine) {
	t.Helper()
	if err := engine.Shutdown(context.Background()); err != nil {
		t.Errorf("engine Shutdown: %v", err)
	}
}
