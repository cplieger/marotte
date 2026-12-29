package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func putModelPicker(h *Runtime, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.config.handleModelPicker(rec, httptest.NewRequest(http.MethodPut, "/api/model-picker", strings.NewReader(body)))
	return rec
}

func TestModelPickerPutWritesTheAccountLayer(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroConfigurationSet, json.RawMessage(`{"setting":{"krn":"krn:::setting/modelPickerHidden",
		"value":["model-b","model-c"],"compose":"replace","contributions":[{"layer":"user-synced","stated":{"value":["model-b","model-c"],"used":true}}]}}`))
	before := len(eventsOfType(h, marotte.EventSettingsUpdated))

	rec := putModelPicker(h, `{"hidden":["model-b","model-c"]}`)

	want := `{"hidden":["model-b","model-c"],"order":[]}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
		t.Fatalf("PUT = %d %s, want 200 %s", rec.Code, got, want)
	}
	p := br.paramsFor(methodKiroConfigurationSet)
	value, _ := json.Marshal(p["value"])
	if p["krn"] != "krn:::setting/modelPickerHidden" || string(value) != `["model-b","model-c"]` || p["layer"] != "user-synced" {
		t.Errorf("set params = %v (value %s), want modelPickerHidden = [model-b model-c] at user-synced", p, value)
	}
	if got := h.config.ModelPicker(); got == nil || !slices.Equal(got.Hidden, []string{"model-b", "model-c"}) {
		t.Errorf("ModelPicker() after the write = %+v, want the stored hidden list so GET /api/settings answers it", got)
	}
	awaitEventCount(t, h, marotte.EventSettingsUpdated, before+1)
}

func TestModelPickerPutRefusals(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"neither":  `{}`,
		"both":     `{"hidden":[],"order":["model-a"]}`,
		"blank id": `{"order":["model-a"," "]}`,
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub(t)
			t.Cleanup(func() { shutdownHub(t, h) })
			if rec := putModelPicker(h, body); rec.Code != http.StatusBadRequest {
				t.Errorf("PUT %s = %d %s, want 400", body, rec.Code, rec.Body.String())
			}
			if br.called(methodKiroConfigurationSet) {
				t.Errorf("PUT %s called %s, want no write", body, methodKiroConfigurationSet)
			}
		})
	}
	t.Run("throttled", func(t *testing.T) {
		h, _, br := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		const text = "Model picker preference not stored: too many requests, try again in a moment"
		br.setCallRPCErr(methodKiroConfigurationSet, &marotte.RPCError{
			Code: -32000, Message: text,
			Data: json.RawMessage(`{"errorType":"ModelPickerThrottledError","retryable":true,"reason":"Rate exceeded"}`),
		})
		before := len(eventsOfType(h, marotte.EventSettingsUpdated))

		rec := putModelPicker(h, `{"order":["model-a"]}`)

		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "too many requests") {
			t.Errorf("PUT = %d %s, want 409 carrying KAS's text", rec.Code, rec.Body.String())
		}
		joinInflight(h)
		if n := settingsUpdatedCount(t, h); n != before {
			t.Errorf("settings_updated broadcasts after a refusal = %d, want %d", n, before)
		}
	})
}

func TestConfigurationState_ModelPickerAnnouncesOnChange(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	view := func(hidden string) json.RawMessage {
		return json.RawMessage(`{"view":{"observer":"connection"},"settings":[
			{"krn":"krn:::setting/modelPickerHidden","value":` + hidden + `,"compose":"replace","contributions":[]},
			{"krn":"krn:::setting/modelPickerOrder","value":[],"compose":"replace","contributions":[]}]}`)
	}

	h.config.cacheConfigurationState(view(`[]`))
	if n := settingsUpdatedCount(t, h); n != 1 {
		t.Fatalf("settings_updated broadcasts after the first view = %d, want 1", n)
	}
	h.config.cacheConfigurationState(view(`[]`))
	if n := settingsUpdatedCount(t, h); n != 1 {
		t.Errorf("settings_updated broadcasts after an unchanged view = %d, want still 1", n)
	}
	h.config.cacheConfigurationState(view(`["model-b"]`))
	if got := h.config.ModelPicker(); got == nil || !slices.Equal(got.Hidden, []string{"model-b"}) {
		t.Errorf("ModelPicker() = %+v, want hidden [model-b]", got)
	}
	if n := settingsUpdatedCount(t, h); n != 2 {
		t.Errorf("settings_updated broadcasts after a hidden-list change = %d, want 2 so every tab repaints", n)
	}
}
