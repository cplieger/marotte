package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestTemplateToResponse(t *testing.T) {
	t.Parallel()
	raw := `{
	  "modes": {
	    "currentModeId": "vibe",
	    "availableModes": [
	      {"id": "vibe", "name": "Default", "description": "General", "_meta": {"kiro": {"source": "bundled"}}},
	      {"id": "my-agent", "name": "My Agent", "_meta": {"kiro": {"source": "global"}}},
	      {"id": "", "name": "bogus"}
	    ]
	  },
	  "configOptions": [
	    {"id": "mode", "currentValue": "vibe", "options": []},
	    {"id": "model", "currentValue": "m-default", "options": [
	      {"value": "m-default", "name": "Default Model", "description": "Fast", "_meta": {"kiro": {"rateMultiplier": 1}}},
	      {"value": "m-big", "name": "Big Model", "_meta": {"kiro": {"rateMultiplier": 2.5, "effortLevels": ["low", "high"]}}},
	      {"value": "m-old", "name": "Old", "description": "[Deprecated] legacy"},
	      {"name": "Group", "options": [
	        {"value": "m-grouped", "name": "Grouped Model"}
	      ]}
	    ]}
	  ]
	}`
	var tpl kasConfigTemplate
	if err := json.Unmarshal([]byte(raw), &tpl); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	got := withCatalogVerdict(templateToResponse(&tpl))

	// The empty-id mode is dropped; sources flow through.
	if len(got.Modes) != 2 || got.Modes[0].ID != "vibe" || got.Modes[1].Source != "global" {
		t.Errorf("modes: %+v", got.Modes)
	}
	// Deprecated filtered, group flattened, meta mapped.
	ids := make([]string, 0, len(got.Models))
	for _, m := range got.Models {
		ids = append(ids, m.ID)
	}
	if len(got.Models) != 3 || ids[0] != "m-default" || ids[1] != "m-big" || ids[2] != "m-grouped" {
		t.Fatalf("models: %v", ids)
	}
	// The entitlement set keeps what the picker hides.
	if served := sessionModelIDs(templateToResponse(&tpl).advertised); !slices.Equal(served, []string{"m-default", "m-big", "m-old", "m-grouped"}) {
		t.Errorf("served ids = %v, want every offered id, the deprecated one included", served)
	}
	if got.Models[1].RateMultiplier != 2.5 || !slices.Equal(got.Models[1].EffortTiers, []string{"low", "high"}) {
		t.Errorf("model meta mapping: %+v", got.Models[1])
	}
	if got.Catalog != marotte.CatalogReady {
		t.Errorf("catalog = %q, want %q: a decoded `model` option is a catalog KAS answered with",
			got.Catalog, marotte.CatalogReady)
	}
}

// KAS omits the `model` option when its cache is empty, so presence is the only "no catalog" signal.
func TestTemplateToResponse_DistinguishesAnAbsentModelOptionFromAPopulatedOne(t *testing.T) {
	t.Parallel()
	const present = `{"configOptions": [
	  {"id": "model", "currentValue": "m-1", "options": [{"value": "m-1", "name": "One"}]}
	]}`
	// What KAS really sends for an unresolved cache: no `model` entry, never an empty one.
	const absent = `{"configOptions": [
	  {"id": "effortLevel", "currentValue": "high", "options": [{"value": "high", "name": "High"}]}
	]}`

	verdict := func(raw string) marotte.CatalogState {
		t.Helper()
		var tpl kasConfigTemplate
		if err := json.Unmarshal([]byte(raw), &tpl); err != nil {
			t.Fatalf("unmarshal fixture: %v", err)
		}
		return withCatalogVerdict(templateToResponse(&tpl)).Catalog
	}

	if got := verdict(present); got != marotte.CatalogReady {
		t.Errorf("a template carrying a model option: catalog = %q, want %q", got, marotte.CatalogReady)
	}
	if got := verdict(absent); got != marotte.CatalogEmpty {
		t.Errorf("a template with no model option: catalog = %q, want %q. The two outcomes must "+
			"differ, or a client cannot tell a cache that answered nothing from one that answered",
			got, marotte.CatalogEmpty)
	}
}

// The verdict is the option's presence, not len(Models), or an all-[Deprecated] catalog loops the client.
func TestTemplateToResponse_APresentOptionWhoseEntriesAllFilterOutIsStillReady(t *testing.T) {
	t.Parallel()
	const raw = `{"configOptions": [
	  {"id": "model", "currentValue": "m-old", "options": [
	    {"value": "m-old", "name": "Old", "description": "[Deprecated] gone"}
	  ]}
	]}`
	var tpl kasConfigTemplate
	if err := json.Unmarshal([]byte(raw), &tpl); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	got := withCatalogVerdict(templateToResponse(&tpl))
	if len(got.Models) != 0 {
		t.Fatalf("models = %+v, want the deprecated entry filtered out", got.Models)
	}
	if got.Catalog != marotte.CatalogReady {
		t.Errorf("catalog = %q, want %q", got.Catalog, marotte.CatalogReady)
	}
}

// The select as kiro-cli 2.37.0 builds it in the template (acp-server.js, the outputStyle
// configOption over its style table).
const outputStyleTemplate = `{"configOptions": [
  {"id": "outputStyle", "name": "Output Style", "category": "output_style",
   "_meta": {"kiro": {"promptScoped": true}}, "currentValue": "default", "options": [
    {"value": "default", "name": "Default", "description": "Use Kiro's standard response style."},
    {"value": "proactive", "name": "Proactive", "description": "Start work immediately and make reasonable assumptions about routine decisions."},
    {"value": "concise", "name": "Concise", "description": "Keep responses brief and conversational unless the task needs more structure."},
    {"value": "explanatory", "name": "Explanatory", "description": "Add brief Insight blocks that explain non-obvious code and implementation choices."},
    {"value": "learning", "name": "Learning", "description": "Explain choices and leave small, meaningful pieces of code for you to write."},
    {"value": "", "name": "No id"}
  ]}
]}`

func TestTemplateToResponse_ServesTheOutputStyleSelect(t *testing.T) {
	t.Parallel()
	var tpl kasConfigTemplate
	if err := json.Unmarshal([]byte(outputStyleTemplate), &tpl); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	got := templateToResponse(&tpl).response.OutputStyles
	want := []marotte.OutputStyle{
		{ID: "default", Name: "Default", Description: "Use Kiro's standard response style."},
		{ID: "proactive", Name: "Proactive", Description: "Start work immediately and make reasonable assumptions about routine decisions."},
		{ID: "concise", Name: "Concise", Description: "Keep responses brief and conversational unless the task needs more structure."},
		{ID: "explanatory", Name: "Explanatory", Description: "Add brief Insight blocks that explain non-obvious code and implementation choices."},
		{ID: "learning", Name: "Learning", Description: "Explain choices and leave small, meaningful pieces of code for you to write."},
	}
	if !slices.Equal(got, want) {
		t.Errorf("output_styles = %+v, want the five styles in the template's order, the empty id dropped", got)
	}
}

func TestHandleConfigTemplate_ServesTheTemplatesOutputStylesBesideALiveCatalog(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroConfigTemplate: json.RawMessage(outputStyleTemplate)}
	h.catalog.SetModels([]marotte.SessionModel{{ID: "m-live", Name: "Live"}})

	got := serveConfigTemplate(t, h)

	if len(got.OutputStyles) != 5 || got.OutputStyles[4].ID != "learning" {
		t.Errorf("output_styles = %+v, want the template's five styles", got.OutputStyles)
	}
}

func TestTemplateToResponse_IsDefaultRidesTheTemplateDoor(t *testing.T) {
	t.Parallel()
	const raw = `{"configOptions": [{"id": "model", "currentValue": "m-first", "options": [
	  {"value": "m-first", "name": "First"},
	  {"name": "Group", "options": [{"value": "m-kiro", "name": "Kiro's", "_meta": {"kiro": {"isDefaultModel": true}}}]}
	]}]}`
	var tpl kasConfigTemplate
	if err := json.Unmarshal([]byte(raw), &tpl); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	got := withCatalogVerdict(templateToResponse(&tpl)).Models
	if len(got) != 2 || got[0].IsDefault || !got[1].IsDefault {
		t.Errorf("models = %+v, want only m-kiro marked default, never the first arranged choice", got)
	}
}

func TestTemplateToResponseEmpty(t *testing.T) {
	t.Parallel()
	got := withCatalogVerdict(templateToResponse(&kasConfigTemplate{}))
	if len(got.Modes) != 0 || len(got.Models) != 0 {
		t.Errorf("empty template must yield empty catalog: %+v", got)
	}
	// Arrays stay non-null so the client can index without null checks.
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	if s != `{"catalog":"empty","modes":[],"models":[],"output_styles":[]}` {
		t.Errorf("empty response JSON: %s", s)
	}
}

// A degrade is invisible in the UI (static fallbacks), so the log line is the only evidence.
func TestHandleConfigTemplate_DegradesToEmptyListsAndSaysSo(t *testing.T) {
	const goodReply = `{
	  "modes": {"currentModeId": "vibe", "availableModes": [
	    {"id": "vibe", "name": "Default", "_meta": {"kiro": {"source": "bundled"}}}
	  ]},
	  "configOptions": [
	    {"id": "model", "currentValue": "m-default", "options": [
	      {"value": "m-default", "name": "Default Model"}
	    ]}
	  ]
	}`

	serve := func(t *testing.T, h *Runtime) marotte.ConfigTemplateResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/config-template", nil)
		rec := httptest.NewRecorder()
		h.handleConfigTemplate(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: the client has no error path here, it reads the body",
				rec.Code)
		}
		var got marotte.ConfigTemplateResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode reply %q: %v", rec.Body.String(), err)
		}
		return got
	}

	t.Run("a good template becomes the catalog", func(t *testing.T) {
		logs := captureLogs(t)
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{
			methodKiroConfigTemplate: json.RawMessage(goodReply),
		}

		got := serve(t, h)
		if len(got.Modes) != 1 || got.Modes[0].ID != "vibe" {
			t.Errorf("modes = %+v, want the template's one bundled mode", got.Modes)
		}
		if got.Catalog != marotte.CatalogReady || got.CatalogReason != "" {
			t.Errorf("catalog = %q/%q, want %q with no reason", got.Catalog, got.CatalogReason,
				marotte.CatalogReady)
		}
		out := logs.String()
		if strings.Contains(out, `"msg":"config template failed"`) ||
			strings.Contains(out, `"msg":"config template decode failed"`) {
			t.Errorf("a template that served fine reported a failure: %s", out)
		}
	})

	t.Run("an unreachable bridge degrades and is reported", func(t *testing.T) {
		logs := captureLogs(t)
		h, _, br := newTestHub()
		br.callErrs = map[string]error{methodKiroConfigTemplate: errors.New("kas gone")}

		got := serve(t, h)
		if len(got.Modes) != 0 || len(got.Models) != 0 {
			t.Errorf("got %+v, want empty lists so the client keeps its fallbacks", got)
		}
		if got.Catalog != marotte.CatalogUnavailable || got.CatalogReason != marotte.CatalogReasonRPC {
			t.Errorf("catalog = %q/%q, want %q/%q: a failed read is the one outcome retrying can fix",
				got.Catalog, got.CatalogReason, marotte.CatalogUnavailable, marotte.CatalogReasonRPC)
		}
		const wantLine = "config template failed"
		if out := logs.String(); !strings.Contains(out, `"msg":"`+wantLine+`"`) {
			t.Errorf("a catalog nobody could fetch said nothing; want a line reading %q. Got: %s",
				wantLine, out)
		}
	})

	t.Run("an undecodable template degrades and is reported", func(t *testing.T) {
		logs := captureLogs(t)
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{
			methodKiroConfigTemplate: json.RawMessage(`["not the template shape"]`),
		}

		got := serve(t, h)
		if len(got.Modes) != 0 || len(got.Models) != 0 {
			t.Errorf("got %+v, want empty lists so the client keeps its fallbacks", got)
		}
		if got.Catalog != marotte.CatalogUnavailable || got.CatalogReason != marotte.CatalogReasonDecode {
			t.Errorf("catalog = %q/%q, want %q/%q: a contract that moved is a different failure "+
				"from a bridge that died, and only one of them is worth retrying",
				got.Catalog, got.CatalogReason, marotte.CatalogUnavailable, marotte.CatalogReasonDecode)
		}
		const wantLine = "config template decode failed"
		if out := logs.String(); !strings.Contains(out, `"msg":"`+wantLine+`"`) {
			t.Errorf("a template marotte could not read said nothing; want a line reading %q. "+
				"Got: %s", wantLine, out)
		}
	})

	// A live session's report beats the session-less template, per list.
	t.Run("a live catalog wins over the template", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{
			methodKiroConfigTemplate: json.RawMessage(goodReply),
		}
		h.catalog.setModes([]marotte.SessionMode{
			{ID: "vibe", Name: "Default", Source: "bundled"},
			{ID: "reviewer", Name: "reviewer", Source: "workspace"},
		})

		got := serve(t, h)

		if len(got.Modes) != 2 || got.Modes[1].ID != "reviewer" {
			t.Errorf("modes = %+v, want the live catalog's two entries", got.Modes)
		}
		// The template still fills what no session has reported.
		if len(got.Models) != 1 || got.Models[0].ID != "m-default" {
			t.Errorf("models = %+v, want the template's, which the live catalog has not replaced",
				got.Models)
		}
	})

	// A template outage must not hide a catalog marotte already holds.
	t.Run("a live catalog survives a template outage", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callErrs = map[string]error{methodKiroConfigTemplate: errors.New("kas gone")}
		h.catalog.setModes([]marotte.SessionMode{{ID: "reviewer", Name: "reviewer", Source: "workspace"}})
		h.catalog.SetModels([]marotte.SessionModel{{ID: "m-live", Name: "Live"}})

		got := serve(t, h)

		if len(got.Modes) != 1 || got.Modes[0].ID != "reviewer" {
			t.Errorf("modes = %+v, want the live catalog's entry despite the template failing", got.Modes)
		}
		if len(got.Models) != 1 || got.Models[0].ID != "m-live" {
			t.Errorf("models = %+v, want the live catalog's entry", got.Models)
		}
		if got.Catalog != marotte.CatalogReady || got.CatalogReason != marotte.CatalogReasonRPC {
			t.Errorf("handleConfigTemplate catalog = %q/%q, want %q/%q with live models",
				got.Catalog, got.CatalogReason, marotte.CatalogReady, marotte.CatalogReasonRPC)
		}
	})
}

// Asserted on raw bytes: decoding cannot see `null` versus `[]`.
func TestHandleConfigTemplate_EveryBodyKeepsItsArraysNonNull(t *testing.T) {
	cases := map[string]func(*fakeBridge){
		"an unreachable bridge": func(br *fakeBridge) {
			br.callErrs = map[string]error{methodKiroConfigTemplate: errors.New("kas gone")}
		},
		"an undecodable template": func(br *fakeBridge) {
			br.callResults = map[string]json.RawMessage{
				methodKiroConfigTemplate: json.RawMessage(`["not the template shape"]`),
			}
		},
		"an empty template": func(br *fakeBridge) {
			br.callResults = map[string]json.RawMessage{
				methodKiroConfigTemplate: json.RawMessage(`{}`),
			}
		},
	}
	for name, arm := range cases {
		t.Run(name, func(t *testing.T) {
			_ = captureLogs(t)
			h, _, br := newTestHub()
			arm(br)

			req := httptest.NewRequest(http.MethodGet, "/api/config-template", nil)
			rec := httptest.NewRecorder()
			h.handleConfigTemplate(rec, req)

			body := rec.Body.String()
			for _, key := range []string{"modes", "models", "output_styles"} {
				if !strings.Contains(body, `"`+key+`":[]`) {
					t.Errorf("body has no empty %s array: %s", key, body)
				}
			}
			if strings.Contains(body, "null") {
				t.Errorf("body carries a null: %s", body)
			}
		})
	}
}

const getStateReply = `{
  "layers": [{"id": "kiro-agent-defaults"}, {"id": "user-local"}, {"id": "workspace"}],
  "resources": [{"type": "agent", "items": [
    {"layer": "kiro-agent-defaults", "value": {"id": "wf-coder", "name": "wf-coder", "description": "step agent"}},
    {"layer": "workspace", "value": {"id": "reviewer", "name": "reviewer", "description": "Reviews the diff"}},
    {"layer": "workspace", "value": {"id": "semantic_reviewer", "name": "semantic_reviewer", "description": "ours"}}
  ]}]
}`

const templateWithReviewer = `{
  "modes": {"availableModes": [
    {"id": "vibe", "name": "Default", "_meta": {"kiro": {"source": "bundled"}}},
    {"id": "semantic_reviewer", "name": "Semantic Reviewer", "_meta": {"kiro": {"source": "bundled"}}}
  ]},
  "configOptions": [{"id": "model", "currentValue": "m", "options": [{"value": "m", "name": "M"}]}]
}`

func serveConfigTemplate(t *testing.T, h *Runtime) marotte.ConfigTemplateResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	h.handleConfigTemplate(rec, httptest.NewRequest(http.MethodGet, "/api/config-template", nil))
	var got marotte.ConfigTemplateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode reply %q: %v", rec.Body.String(), err)
	}
	return got
}

// Before any session reports a live list, Go reads a model's effort metadata from the template the picker serves.
func TestConfigTemplate_FeedsTheLookupsBeforeALiveList(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroConfigTemplate: json.RawMessage(`{"configOptions":[
		{"id":"model","currentValue":"m1","options":[
			{"value":"m1","name":"M1","_meta":{"kiro":{"effortLevels":["low","high"],"effortSchemaPath":"output_config"}}}]}]}`)}

	serveConfigTemplate(t, h)

	if got := h.catalog.tiersOf("m1"); got.known != tiersListed || !slices.Equal(got.levels, []string{"low", "high"}) {
		t.Errorf("tiersOf(m1) = %+v, want the template's low and high", got)
	}
	if got := h.catalog.effortSchemaPathOf("m1"); got != "output_config" {
		t.Errorf("effortSchemaPathOf(m1) = %q, want output_config", got)
	}
	h.catalog.SetModels([]marotte.SessionModel{{ID: "m1"}})
	if got := h.catalog.tiersOf("m1"); got.known != tiersNone {
		t.Errorf("tiersOf(m1) after a live list = %+v, want the live list's none", got)
	}
}

// The entitlement read a first chat makes, with no picker read before it, installs the template's metadata, a hidden
// model's included, so effort resolves against the listed tiers.
func TestServedModelIDs_FeedsTheLookupsOnAColdOpen(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroConfigTemplate: json.RawMessage(`{"configOptions":[
		{"id":"model","currentValue":"m1","options":[
			{"value":"m1","name":"M1","_meta":{"kiro":{"effortLevels":["low","high"],"effortSchemaPath":"output_config"}}},
			{"value":"m-old","name":"Old","description":"[Legacy] v1","_meta":{"kiro":{"effortLevels":["medium"]}}}]}]}`)}

	ids, ok := h.ServedModelIDs(t.Context())

	if !ok || !slices.Equal(ids, []string{"m1", "m-old"}) {
		t.Fatalf("ServedModelIDs = %v, %v; want both models", ids, ok)
	}
	if got := h.catalog.tiersOf("m1"); got.known != tiersListed || !slices.Equal(got.levels, []string{"low", "high"}) {
		t.Errorf("tiersOf(m1) = %+v, want the template's low and high", got)
	}
	if got := h.catalog.tiersOf("m-old"); got.known != tiersListed || !slices.Equal(got.levels, []string{"medium"}) {
		t.Errorf("tiersOf(m-old) = %+v, want the hidden model's medium", got)
	}
}

func TestConfigTemplate_CarriesWorkspaceAgentsBeforeAnySession(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroConfigTemplate:   json.RawMessage(templateWithReviewer),
		methodKiroConfigurationGet: json.RawMessage(getStateReply),
	}

	got := serveConfigTemplate(t, h)

	want := []marotte.SessionMode{
		{ID: "vibe", Name: "Default", Source: "bundled"},
		{ID: "semantic_reviewer", Name: "semantic_reviewer", Description: "ours", Source: "workspace", Shadows: "bundled"},
		{ID: "reviewer", Name: "reviewer", Description: "Reviews the diff", Source: "workspace"},
	}
	if !slices.Equal(got.Modes, want) {
		t.Errorf("modes = %+v, want %+v", got.Modes, want)
	}
	br.mu.Lock()
	params := br.lastParams[methodKiroConfigurationGet]
	br.mu.Unlock()
	if params["observer"] != "workspace" || !slices.Equal(params["roots"].([]string), []string{h.lifecycle.workDir}) {
		t.Errorf("getState params = %v, want a workspace observer of %q", params, h.lifecycle.workDir)
	}
}

func TestConfigTemplate_GetStateFailureServesBaseModes(t *testing.T) {
	logs := captureLogs(t)
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroConfigTemplate: json.RawMessage(templateWithReviewer)}
	br.callErrs = map[string]error{methodKiroConfigurationGet: errors.New("kas gone")}

	got := serveConfigTemplate(t, h)

	if len(got.Modes) != 2 || got.Modes[1].ID != "semantic_reviewer" || got.Modes[1].Shadows != "" {
		t.Errorf("modes = %+v, want the template's two modes unchanged", got.Modes)
	}
	if got.Catalog != marotte.CatalogReady {
		t.Errorf("catalog = %q, want %q: the agent list failing is not the catalog failing", got.Catalog, marotte.CatalogReady)
	}
	if out := logs.String(); !strings.Contains(out, `"msg":"workspace configuration failed"`) {
		t.Errorf("a failed getState said nothing: %s", out)
	}
}

// While KAS answers getState unreadable, the catalog serves its base modes once the agent read's own bound ends,
// not at the template's deadline.
func TestConfigTemplate_AnUnreadableGetStateServesBaseModesWithinTheAgentBound(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		br.setCallResult(methodKiroConfigTemplate, json.RawMessage(templateWithReviewer))
		br.setCallRPCErr(methodKiroConfigurationGet, configurationUnreadableRefusal)
		start := time.Now()

		got := serveConfigTemplate(t, h)

		if elapsed := time.Since(start); elapsed > workspaceAgentsTimeout {
			t.Errorf("served after %v, want within %v", elapsed, workspaceAgentsTimeout)
		}
		if len(got.Modes) != 2 || got.Catalog != marotte.CatalogReady {
			t.Errorf("modes = %+v, catalog %q; want the template's two modes, ready", got.Modes, got.Catalog)
		}
	})
}
