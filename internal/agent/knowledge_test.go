package agent

// The fake session is seeded with one canned _kiro/knowledge result per method.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestParseKnowledgeResult(t *testing.T) {
	t.Parallel()
	t.Run("ShowEntries", func(t *testing.T) {
		raw := `{"success":true,"entries":[` +
			`{"name":"docs","id":"abc12345","description":"d","item_count":7,"path":"/w/docs"},` +
			`{"name":"big","id":"op1","description":"","item_count":0,"items_display":"42%","indexing":true,"path":"/w/big"}]}`
		res, err := parseKnowledgeResult(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("parseKnowledgeResult: %v", err)
		}
		if !res.Success || len(res.Entries) != 2 {
			t.Fatalf("res = %+v", res)
		}
		if res.Entries[1].Indexing != true || res.Entries[1].ItemsDisplay != "42%" {
			t.Errorf("active-op entry = %+v", res.Entries[1])
		}
	})

	t.Run("Message", func(t *testing.T) {
		res, err := parseKnowledgeResult(json.RawMessage(`{"success":true,"message":"Removed 'docs'"}`))
		if err != nil || !res.Success || res.Message != "Removed 'docs'" {
			t.Errorf("res = %+v err = %v", res, err)
		}
	})

	t.Run("Failure", func(t *testing.T) {
		res, err := parseKnowledgeResult(json.RawMessage(`{"success":false,"message":"Entry not found: x"}`))
		if err != nil || res.Success {
			t.Errorf("res = %+v err = %v", res, err)
		}
	})

	t.Run("Empty", func(t *testing.T) {
		if _, err := parseKnowledgeResult(nil); err == nil {
			t.Fatal("expected error for empty result")
		}
	})

	t.Run("Malformed", func(t *testing.T) {
		if _, err := parseKnowledgeResult(json.RawMessage(`{nope`)); err == nil {
			t.Fatal("expected error for malformed JSON")
		}
	})
}

// TestResolveKnowledgePath pins that an added base's path resolves as a /context path does (workspacePath).
func TestResolveKnowledgePath(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, typed, want string }{
		{"relative", "docs", "/tmp/work/docs"},
		{"relative cleaned", "a/../b", "/tmp/work/b"},
		{"absolute", "/abs/path", "/abs/path"},
		{"home", "~/docs", filepath.Join(home, "docs")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, _, br := newTestHub(t) // workDir = /tmp/work
			t.Cleanup(func() { shutdownHub(t, h) })
			seedKnowledge(br, `{"success":true,"message":"Indexing 'kb' in background"}`)

			body, _ := json.Marshal(knowledgeAddReq{Path: tc.typed, Name: "kb"})
			rec := postJSON(h.config.handleKnowledgeAdd, "/api/knowledge", string(body))
			if rec.Code != http.StatusOK {
				t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
			}
			if got := br.paramsFor(methodKiroKnowledge)["path"]; got != tc.want {
				t.Errorf("path = %v, want %s", got, tc.want)
			}
		})
	}
}

func seedKnowledge(br *fakeBridge, result string) {
	br.callResults = map[string]json.RawMessage{methodKiroKnowledge: json.RawMessage(result)}
}

func TestHandleKnowledgeList_OK(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"entries":[`+
		`{"name":"docs","id":"abc12345","item_count":7,"path":"/w/docs"},`+
		`{"name":"big","id":"op1","item_count":0,"items_display":"42%","indexing":true}]}`)

	rec := httptest.NewRecorder()
	h.config.handleKnowledgeList(rec, httptest.NewRequest(http.MethodGet, "/api/knowledge", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body knowledgeListResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Contexts) != 2 {
		t.Fatalf("contexts = %+v", body.Contexts)
	}
	if body.Contexts[0].Name != "docs" || body.Contexts[0].ItemCount != 7 {
		t.Errorf("context[0] = %+v", body.Contexts[0])
	}
	if !body.Contexts[1].Indexing || body.Contexts[1].ItemsDisplay != "42%" {
		t.Errorf("context[1] = %+v (indexing/progress not preserved)", body.Contexts[1])
	}
	// show must omit sessionId (global store).
	params := br.paramsFor(methodKiroKnowledge)
	if params["subcommand"] != "show" {
		t.Errorf("subcommand = %v, want show", params["subcommand"])
	}
	if _, hasSession := params["sessionId"]; hasSession {
		t.Error("knowledge show must NOT carry a sessionId (targets the global default store)")
	}
}

func TestHandleKnowledgeList_BridgeError(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":false,"message":"boom"}`)

	rec := httptest.NewRecorder()
	h.config.handleKnowledgeList(rec, httptest.NewRequest(http.MethodGet, "/api/knowledge", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("code = %d, want 502 (%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleKnowledgeAdd_MissingPath(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	rec := postJSON(h.config.handleKnowledgeAdd, "/api/knowledge", `{"path":""}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rec.Code)
	}
}

func TestHandleKnowledgeAdd_OK_ResolvesPathAndDerivesName(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"message":"Indexing 'docs' in background\nFiles: 3"}`)

	rec := postJSON(h.config.handleKnowledgeAdd, "/api/knowledge", `{"path":"docs"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	params := br.paramsFor(methodKiroKnowledge)
	if params["subcommand"] != "add" {
		t.Errorf("subcommand = %v, want add", params["subcommand"])
	}
	if params["name"] != "docs" {
		t.Errorf("name = %v, want docs (derived from base)", params["name"])
	}
	if params["path"] != "/tmp/work/docs" {
		t.Errorf("path = %v, want /tmp/work/docs (resolved against workDir)", params["path"])
	}
	if _, hasSession := params["sessionId"]; hasSession {
		t.Error("knowledge add must NOT carry a sessionId")
	}
}

func TestHandleKnowledgeAdd_ExplicitName(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"message":"Indexing 'Project docs' in background"}`)

	rec := postJSON(h.config.handleKnowledgeAdd, "/api/knowledge", `{"path":"/abs/docs","name":"Project docs"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	params := br.paramsFor(methodKiroKnowledge)
	if params["name"] != "Project docs" || params["path"] != "/abs/docs" {
		t.Errorf("params = %+v, want name='Project docs' path=/abs/docs", params)
	}
}

func TestHandleKnowledgeAdd_Failure(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":false,"message":"Usage: /knowledge add <name> <path>"}`)

	rec := postJSON(h.config.handleKnowledgeAdd, "/api/knowledge", `{"path":"docs"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleKnowledgeRemove_MissingName(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	req := httptest.NewRequest(http.MethodDelete, "/api/knowledge/", nil)
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeRemove(rec, req) // no path value set
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rec.Code)
	}
}

func TestHandleKnowledgeRemove_OK(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"message":"Removed 'docs'"}`)

	req := httptest.NewRequest(http.MethodDelete, "/api/knowledge/docs", nil)
	req.SetPathValue("name", "docs")
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeRemove(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	params := br.paramsFor(methodKiroKnowledge)
	if params["subcommand"] != "remove" || params["target"] != "docs" {
		t.Errorf("params = %+v, want subcommand=remove target=docs", params)
	}
	if _, hasSession := params["sessionId"]; hasSession {
		t.Error("knowledge remove must NOT carry a sessionId")
	}
}

func TestHandleKnowledgeRemove_NotFound(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":false,"message":"Entry not found: gone"}`)

	req := httptest.NewRequest(http.MethodDelete, "/api/knowledge/gone", nil)
	req.SetPathValue("name", "gone")
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeRemove(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
}

// TestCleanKnowledgeMsg pins KAS's own message whenever there is one, the sentinel only for an empty one.
func TestCleanKnowledgeMsg(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "an empty message falls back", in: "", want: "knowledge operation failed"},
		{name: "whitespace only falls back", in: "  \n\t ", want: "knowledge operation failed"},
		{name: "KAS's own message survives", in: "path does not exist", want: "path does not exist"},
		{name: "and is trimmed", in: "  already indexed\n", want: "already indexed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cleanKnowledgeMsg(c.in); got != c.want {
				t.Errorf("cleanKnowledgeMsg(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestRegisterKnowledgeRoutes_RefusedMethodsCarryAllow pins 405 + Allow under the /api/ subtree fallback stand-in.
func TestRegisterKnowledgeRoutes_RefusedMethodsCarryAllow(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	const fallbackStatus = 299 // a status no marotte handler produces

	mux := http.NewServeMux()
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(fallbackStatus)
	})
	h.config.registerKnowledgeRoutes(mux)

	tests := map[string]struct {
		method    string
		path      string
		wantAllow string
	}{
		"the collection refuses PUT":        {http.MethodPut, "/api/knowledge", "GET, POST, DELETE"},
		"the collection refuses HEAD":       {http.MethodHead, "/api/knowledge", "GET, POST, DELETE"},
		"one base refuses GET":              {http.MethodGet, "/api/knowledge/docs", "DELETE"},
		"the re-index route refuses GET":    {http.MethodGet, "/api/knowledge/docs/reindex", "POST"},
		"the re-index route refuses DELETE": {http.MethodDelete, "/api/knowledge/docs/reindex", "POST"},
		"the cancel route refuses GET":      {http.MethodGet, "/api/knowledge/docs/cancel", "POST"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
			if rec.Code == fallbackStatus {
				t.Fatalf("%s %s reached the /api/ fallback, want the route's own 405", tc.method, tc.path)
			}
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s = %d, want 405 (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Allow"); got != tc.wantAllow {
				t.Errorf("Allow = %q, want %q", got, tc.wantAllow)
			}
		})
	}
}

// TestRegisterKnowledgeRoutes_TheDispatchedMethodsReachTheirHandler is the control: a wall would 405 everything.
func TestRegisterKnowledgeRoutes_TheDispatchedMethodsReachTheirHandler(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"entries":[{"name":"docs","id":"a1","item_count":1,"path":"/w/docs"}]}`)

	tests := map[string]struct {
		method string
		path   string
	}{
		"GET lists the collection": {http.MethodGet, "/api/knowledge"},
		"DELETE removes one base":  {http.MethodDelete, "/api/knowledge/docs"},
		"POST re-indexes one base": {http.MethodPost, "/api/knowledge/docs/reindex"},
		"DELETE clears every base": {http.MethodDelete, "/api/knowledge"},
		"POST stops an index":      {http.MethodPost, "/api/knowledge/docs/cancel"},
	}
	mux := http.NewServeMux()
	h.config.registerKnowledgeRoutes(mux)
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
			if rec.Code == http.StatusMethodNotAllowed {
				t.Errorf("%s %s = 405, want its own handler to answer", tc.method, tc.path)
			}
		})
	}
}

// TestHandleKnowledgeReindex_ResolvesTheNameToItsPath pins that KAS's `update` matches on path, so the server looks it up.
func TestHandleKnowledgeReindex_ResolvesTheNameToItsPath(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"entries":[`+
		`{"name":"other","id":"b2","item_count":2,"path":"/w/other"},`+
		`{"name":"docs","id":"a1","item_count":7,"path":"/w/docs"}]}`)

	req := httptest.NewRequest(http.MethodPost, "/api/knowledge/docs/reindex", nil)
	req.SetPathValue("name", "docs")
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeReindex(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	// paramsFor keeps the latest call: the update the show fed.
	params := br.paramsFor(methodKiroKnowledge)
	if params["subcommand"] != "update" {
		t.Errorf("subcommand = %v, want update", params["subcommand"])
	}
	if params["path"] != "/w/docs" {
		t.Errorf("path = %v, want /w/docs (the entry's own sourcePath)", params["path"])
	}
	if _, hasName := params["name"]; hasName {
		t.Error("update carries no name: KAS keys it on the path alone")
	}
	if _, hasSession := params["sessionId"]; hasSession {
		t.Error("knowledge update must NOT carry a sessionId")
	}
}

// A name no settled base holds is 404; a name with an entry still indexing is 409, since a base may
// settle under it.
func TestHandleKnowledgeReindex_RefusesANameNoSettledBaseHolds(t *testing.T) {
	t.Parallel()
	const indexing = "a knowledge base of that name is still indexing"
	tests := map[string]struct {
		entries string
		name    string
		code    int
		reason  string
	}{
		"no entry carries the name": {
			`[{"name":"other","id":"b2","path":"/w/other"}]`, "docs",
			http.StatusNotFound, "no indexed knowledge base under that name",
		},
		"the entry is still indexing": {
			`[{"name":"docs","id":"a1","items_display":"42%","indexing":true,"path":"/w/docs"}]`, "docs",
			http.StatusConflict, indexing,
		},
		"an add's pathless placeholder beside its indexing entry": {
			`[{"name":"docs","id":"ctx"},{"name":"docs","id":"op","items_display":"12%","indexing":true}]`, "docs",
			http.StatusConflict, indexing,
		},
		"a settled folder listed before its re-index in flight": {
			`[{"name":"docs","id":"a1","path":"/w/docs"},` +
				`{"name":"docs","id":"op","items_display":"12%","indexing":true,"path":"/w/docs"}]`, "docs",
			http.StatusConflict, indexing,
		},
		"a settled folder listed after its re-index in flight": {
			`[{"name":"docs","id":"op","items_display":"12%","indexing":true,"path":"/w/docs"},` +
				`{"name":"docs","id":"a1","path":"/w/docs"}]`, "docs",
			http.StatusConflict, indexing,
		},
		"a settled folder beside a same-name add in flight": {
			`[{"name":"docs","id":"a1","path":"/w/docs"},` +
				`{"name":"docs","id":"op","items_display":"3%","indexing":true,"path":"/w/other-docs"}]`, "docs",
			http.StatusConflict, indexing,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assertReindexRefused(t, tc.entries, tc.name, tc.code, tc.reason)
		})
	}
}

func TestHandleKnowledgeReindex_RefusesATextEntry(t *testing.T) {
	t.Parallel()
	assertReindexRefused(t, `[{"name":"docs","id":"a1"}]`, "docs", http.StatusNotFound, "a text entry has no folder to re-index")
}

// assertReindexRefused asserts the RPC count, so the refusal is never KAS's.
func assertReindexRefused(t *testing.T, entries, name string, code int, reason string) {
	t.Helper()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"entries":`+entries+`}`)

	req := httptest.NewRequest(http.MethodPost, "/api/knowledge/"+name+"/reindex", nil)
	req.SetPathValue("name", name)
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeReindex(rec, req)
	if rec.Code != code {
		t.Fatalf("code = %d, want %d (%s)", rec.Code, code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), reason) {
		t.Errorf("body = %q, want it to say %q", rec.Body.String(), reason)
	}
	var knowledgeCalls int
	for _, m := range br.callLog() {
		if m == methodKiroKnowledge {
			knowledgeCalls++
		}
	}
	if knowledgeCalls != 1 {
		t.Errorf("_kiro/knowledge calls = %d, want 1 (the show only, no update)", knowledgeCalls)
	}
}

// TestHandleKnowledgeReindex_PrefersTheFolderOverASameNamedTextEntry seeds the text entry first, as
// KAS lets a folder and a text entry share a name.
func TestHandleKnowledgeReindex_PrefersTheFolderOverASameNamedTextEntry(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"entries":[`+
		`{"name":"docs","id":"t1","item_count":1},`+
		`{"name":"docs","id":"a1","item_count":7,"path":"/w/docs"}]}`)

	req := httptest.NewRequest(http.MethodPost, "/api/knowledge/docs/reindex", nil)
	req.SetPathValue("name", "docs")
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeReindex(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "a text entry has no folder to re-index") {
		t.Errorf("body = %q, want the folder re-indexed, not the text entry refused", rec.Body.String())
	}
	params := br.paramsFor(methodKiroKnowledge)
	if params["subcommand"] != "update" {
		t.Errorf("subcommand = %v, want update", params["subcommand"])
	}
	if params["path"] != "/w/docs" {
		t.Errorf("path = %v, want /w/docs (the folder's sourcePath)", params["path"])
	}
}

func TestHandleKnowledgeReindex_MissingName(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	rec := httptest.NewRecorder()
	// No path value, as a bare /api/knowledge//reindex produces.
	h.config.handleKnowledgeReindex(rec, httptest.NewRequest(http.MethodPost, "/api/knowledge//reindex", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rec.Code)
	}
}

func TestHandleKnowledgeReindex_BridgeError(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallErr(methodKiroKnowledge, errKnowledgeProbe)

	req := httptest.NewRequest(http.MethodPost, "/api/knowledge/docs/reindex", nil)
	req.SetPathValue("name", "docs")
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeReindex(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("code = %d, want 502 (%s)", rec.Code, rec.Body.String())
	}
}

// TestHandleKnowledgeCancel_SendsTheInFlightEntrysOperationID pins that a base and its re-index share a
// name, and only the in-flight id is cancellable.
func TestHandleKnowledgeCancel_SendsTheInFlightEntrysOperationID(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"message":"Cancelled","entries":[`+
		`{"name":"docs","id":"ctx12345","item_count":7,"path":"/w/docs"},`+
		`{"name":"docs","id":"op987654","items_display":"42%","indexing":true}]}`)

	req := httptest.NewRequest(http.MethodPost, "/api/knowledge/docs/cancel", nil)
	req.SetPathValue("name", "docs")
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeCancel(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	params := br.paramsFor(methodKiroKnowledge)
	if params["subcommand"] != "cancel" || params["operationId"] != "op987654" {
		t.Errorf("params = %+v, want subcommand=cancel operationId=op987654", params)
	}
	if _, hasName := params["name"]; hasName {
		t.Error("cancel carries no name: KAS keys it on the operation id alone")
	}
	if _, hasSession := params["sessionId"]; hasSession {
		t.Error("knowledge cancel must NOT carry a sessionId")
	}
}

// TestHandleKnowledgeCancel_RefusesANameWithNothingIndexing asserts the RPC count, so the 404 is never an empty-id cancel.
func TestHandleKnowledgeCancel_RefusesANameWithNothingIndexing(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"entries":[{"name":"docs","id":"ctx12345","item_count":7,"path":"/w/docs"}]}`)

	req := httptest.NewRequest(http.MethodPost, "/api/knowledge/docs/cancel", nil)
	req.SetPathValue("name", "docs")
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeCancel(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	var knowledgeCalls int
	for _, m := range br.callLog() {
		if m == methodKiroKnowledge {
			knowledgeCalls++
		}
	}
	if knowledgeCalls != 1 {
		t.Errorf("_kiro/knowledge calls = %d, want 1 (the show only, no cancel)", knowledgeCalls)
	}
}

// TestHandleKnowledgeCancel_KASRefusalIs404 covers the operation finishing between show and cancel.
func TestHandleKnowledgeCancel_KASRefusalIs404(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	br.onCall = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != methodKiroKnowledge {
			return nil, nil, false
		}
		if params["subcommand"] == "cancel" {
			return json.RawMessage(`{"success":false,"message":"Operation op987654 not found"}`), nil, true
		}
		return json.RawMessage(`{"success":true,"entries":[` +
			`{"name":"docs","id":"op987654","items_display":"42%","indexing":true}]}`), nil, true
	}

	req := httptest.NewRequest(http.MethodPost, "/api/knowledge/docs/cancel", nil)
	req.SetPathValue("name", "docs")
	rec := httptest.NewRecorder()
	h.config.handleKnowledgeCancel(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Operation op987654 not found") {
		t.Errorf("body = %s, want KAS's refusal", rec.Body.String())
	}
}

func TestHandleKnowledgeClear_SendsClearWithoutASession(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":true,"message":"Cleared 2 knowledge bases"}`)

	rec := httptest.NewRecorder()
	h.config.handleKnowledgeClear(rec, httptest.NewRequest(http.MethodDelete, "/api/knowledge", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	params := br.paramsFor(methodKiroKnowledge)
	if params["subcommand"] != "clear" {
		t.Errorf("subcommand = %v, want clear", params["subcommand"])
	}
	if _, hasSession := params["sessionId"]; hasSession {
		t.Error("knowledge clear must NOT carry a sessionId")
	}
}

func TestHandleKnowledgeClear_RefusalIsAServerError(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedKnowledge(br, `{"success":false,"message":"store locked"}`)

	rec := httptest.NewRecorder()
	h.config.handleKnowledgeClear(rec, httptest.NewRequest(http.MethodDelete, "/api/knowledge", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code = %d, want 500 (%s)", rec.Code, rec.Body.String())
	}
}

// errKnowledgeProbe stands in for a bridge fault, the one reindex failure reported as 502.
var errKnowledgeProbe = errors.New("bridge gone")

// TestKnowledgeNameUnaddressable pins the names no single path segment can carry; any other
// free-text name is legal.
func TestKnowledgeNameUnaddressable(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		name    string
		wantBad bool
	}{
		"a plain name":                 {"docs", false},
		"a dotted name":                {"my.base", false},
		"a name with a space":          {"Project docs", false},
		"a leading dot":                {".kiro", false},
		"three dots":                   {"...", false},
		"a name that is a dot":         {".", true},
		"a name that is two dots":      {"..", true},
		"a name holding a slash":       {"a/b", true},
		"a name holding a backslash":   {`a\b`, true},
		"a name that is just a slash":  {"/", true},
		"a name with a trailing slash": {"docs/", true},
		// The routes trim the name, so one that does not survive its own trim is unaddressable.
		"a name with a trailing space": {"docs ", true},
		"a name with a leading space":  {" docs", true},
		"a name that is only spaces":   {"   ", true},
	}
	for desc, tc := range tests {
		t.Run(desc, func(t *testing.T) {
			reason := knowledgeNameUnaddressable(tc.name)
			if bad := reason != ""; bad != tc.wantBad {
				t.Fatalf("knowledgeNameUnaddressable(%q) = %q, want unaddressable = %v", tc.name, reason, tc.wantBad)
			}
			if tc.wantBad && !strings.Contains(reason, "knowledge base") {
				t.Errorf("reason = %q, want it to name what it is refusing", reason)
			}
		})
	}
}

// TestHandleKnowledgeAdd_RefusesAnUnaddressableName pins the refusal at add time.
func TestHandleKnowledgeAdd_RefusesAnUnaddressableName(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"a supplied name holding a slash": `{"path":"/abs/docs","name":"a/b"}`,
		"a supplied name that is a dot":   `{"path":"/abs/docs","name":"."}`,
		"a name derived from the root":    `{"path":"/"}`,
		// A supplied name is trimmed first; only a derived one can carry whitespace.
		"a name derived with a trailing space": `{"path":"/abs/docs /"}`,
		"a name derived with a leading space":  `{"path":"/abs/ docs"}`,
	}
	for desc, body := range tests {
		t.Run(desc, func(t *testing.T) {
			h, _, br := newTestHub(t)
			t.Cleanup(func() { shutdownHub(t, h) })
			seedKnowledge(br, `{"success":true,"message":"Indexing in background"}`)

			rec := postJSON(h.config.handleKnowledgeAdd, "/api/knowledge", body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("code = %d, want 400 (%s)", rec.Code, rec.Body.String())
			}
			for _, m := range br.callLog() {
				if m == methodKiroKnowledge {
					t.Fatal("a refused name must not reach _kiro/knowledge")
				}
			}
		})
	}
}

// TestKnowledgeMutations_AStalledEngineAnswersStillApplying pins that a knowledge change the engine has not answered
// within the browser's budget is reported as still applying, never as failed, and that the late answer refreshes the
// list. Only the change's own subcommand is held: the show a reindex or cancel resolves its target with answers.
func TestKnowledgeMutations_AStalledEngineAnswersStillApplying(t *testing.T) {
	t.Parallel()
	const settled = `{"name":"docs","id":"a1","item_count":7,"path":"/w/docs"}`
	for _, tc := range []struct {
		name, subcommand string
		serve            func(h *Runtime, w http.ResponseWriter)
		// entries is show's list; a same-name indexing entry refuses a re-index before update is sent.
		entries string
	}{
		{"add", "add", func(h *Runtime, w http.ResponseWriter) {
			h.config.handleKnowledgeAdd(w, httptest.NewRequest(http.MethodPost, "/api/knowledge", strings.NewReader(`{"path":"docs"}`)))
		}, ""},
		{"remove", "remove", func(h *Runtime, w http.ResponseWriter) {
			req := httptest.NewRequest(http.MethodDelete, "/api/knowledge/docs", nil)
			req.SetPathValue("name", "docs")
			h.config.handleKnowledgeRemove(w, req)
		}, ""},
		{"reindex", "update", func(h *Runtime, w http.ResponseWriter) {
			req := httptest.NewRequest(http.MethodPost, "/api/knowledge/docs/reindex", nil)
			req.SetPathValue("name", "docs")
			h.config.handleKnowledgeReindex(w, req)
		}, settled},
		{"cancel", "cancel", func(h *Runtime, w http.ResponseWriter) {
			req := httptest.NewRequest(http.MethodPost, "/api/knowledge/docs/cancel", nil)
			req.SetPathValue("name", "docs")
			h.config.handleKnowledgeCancel(w, req)
		}, ""},
		{"clear", "clear", func(h *Runtime, w http.ResponseWriter) {
			h.config.handleKnowledgeClear(w, httptest.NewRequest(http.MethodDelete, "/api/knowledge", nil))
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, br := newTestHub(t, withAnswerBudget(50*time.Millisecond))
			t.Cleanup(func() { shutdownHub(t, h) })
			entries := tc.entries
			if entries == "" {
				entries = settled + `,{"name":"docs","id":"op1","items_display":"42%","indexing":true}`
			}
			seedKnowledge(br, `{"success":true,"message":"done","entries":[`+entries+`]}`)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(release)
			br.mu.Lock()
			br.onCall = func(_ string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
				if params[keySubcommand] == tc.subcommand {
					<-gate
				}
				return nil, nil, false
			}
			br.mu.Unlock()
			before := len(eventsOfType(h, marotte.EventKnowledgeChanged))

			rec := answeredWithin(t, func(w http.ResponseWriter) { tc.serve(h, w) })

			assertStillApplying(t, rec)
			release()
			awaitEventCount(t, h, marotte.EventKnowledgeChanged, before+1)
		})
	}
}
