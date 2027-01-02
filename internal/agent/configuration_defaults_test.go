package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

// configurationStateMsg is a _kiro/configuration/state notification over a captured kiro-cli 2.28.0
// view (internal/translate/testdata/configuration_state.json).
func configurationStateMsg(t *testing.T, view string) *marotte.RPCResponse {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "translate", "testdata", "configuration_state.json"))
	if err != nil {
		t.Fatalf("read the configuration_state fixture: %v", err)
	}
	var fx map[string]json.RawMessage
	if err := json.Unmarshal(data, &fx); err != nil {
		t.Fatalf("parse the configuration_state fixture: %v", err)
	}
	return &marotte.RPCResponse{Method: methodKiroConfigurationState, Params: fx[view]}
}

func settingsUpdatedCount(t *testing.T, h *Runtime) int {
	t.Helper()
	n := 0
	for _, typ := range extractTypes(t, bufferedSince(h, 0)) {
		if typ == string(marotte.EventSettingsUpdated) {
			n++
		}
	}
	return n
}

func TestConfigurationState_TheEngineViewResolvesWorkValidationsDefault(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	dispatch := func(msg *marotte.RPCResponse) bool { return h.dispatchWorkspace(t.Context(), "c1", nil, msg) }

	if got := h.config.KiroDefaults(); len(got) != 0 {
		t.Errorf("KiroDefaults() before any view = %v, want empty: nothing is known yet", got)
	}
	if !dispatch(configurationStateMsg(t, "env_connection")) {
		t.Fatal("the workspace table did not claim _kiro/configuration/state")
	}
	want := marotte.KiroDefault{Value: "on", Layer: "kiro-agent", LayerName: "Kiro Agent"}
	if got := h.config.KiroDefaults()[settings.KeyWorkValidation]; got != want {
		t.Errorf("work_validation default = %+v, want %+v", got, want)
	}
	if n := settingsUpdatedCount(t, h); n != 1 {
		t.Errorf("settings_updated broadcasts = %d, want 1 so every device re-reads the Default", n)
	}

	dispatch(configurationStateMsg(t, "env_session"))
	if got := h.config.KiroDefaults()[settings.KeyWorkValidation]; got != want {
		t.Errorf("work_validation default after a session view = %+v, want the connection view's %+v", got, want)
	}
	dispatch(configurationStateMsg(t, "env_connection"))
	if n := settingsUpdatedCount(t, h); n != 1 {
		t.Errorf("settings_updated broadcasts after an unchanged view = %d, want still 1", n)
	}

	dispatch(configurationStateMsg(t, "unallocated_connection"))
	if got, want := h.config.KiroDefaults()[settings.KeyWorkValidation], (marotte.KiroDefault{Value: "off"}); got != want {
		t.Errorf("work_validation default with nothing stated = %+v, want KAS's built-in %+v", got, want)
	}
	if _, present := h.config.KiroDefaults()[settings.KeyCloudFormationSafety]; present {
		t.Error("cloudformation_safety_check carries a Default; KAS's infraSafety reader does not read the store")
	}
}

// modelFallbackStateMsg is a _kiro/configuration/state notification over a view captured on kiro-cli 3.2.1
// (internal/translate/testdata/configuration_model_fallback.json).
func modelFallbackStateMsg(t *testing.T, view string) *marotte.RPCResponse {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "translate", "testdata", "configuration_model_fallback.json"))
	if err != nil {
		t.Fatalf("read the configuration_model_fallback fixture: %v", err)
	}
	var fx map[string]json.RawMessage
	if err := json.Unmarshal(data, &fx); err != nil {
		t.Fatalf("parse the configuration_model_fallback fixture: %v", err)
	}
	return &marotte.RPCResponse{Method: methodKiroConfigurationState, Params: fx[view]}
}

func TestConfigurationState_ModelFallbacksAnnounceOnChange(t *testing.T) {
	t.Parallel()
	// Off, so nothing is seeded, which would announce too.
	h, _, _ := newTestHub(t, WithSettings(testsupport.Settings(t, `{"model_fallback_enabled": false}`)))
	t.Cleanup(func() { shutdownHub(t, h) })
	dispatch := func(msg *marotte.RPCResponse) { h.dispatchWorkspace(t.Context(), "c1", nil, msg) }
	fallbackOf := func(model string) marotte.ModelFallback {
		for _, f := range h.config.ModelFallbacks() {
			if f.Model == model {
				return f
			}
		}
		return marotte.ModelFallback{}
	}

	if got := h.config.ModelFallbacks(); got == nil || len(got) != 0 {
		t.Errorf("ModelFallbacks() before any view = %#v, want an empty, non-nil list", got)
	}
	dispatch(modelFallbackStateMsg(t, "connection"))
	if got, want := fallbackOf("model-a"), (marotte.ModelFallback{Model: "model-a", VendorDefault: "model-k"}); got != want {
		t.Errorf("model-a = %+v, want %+v", got, want)
	}
	if n := settingsUpdatedCount(t, h); n != 1 {
		t.Fatalf("settings_updated broadcasts after the first view = %d, want 1", n)
	}
	dispatch(modelFallbackStateMsg(t, "connection"))
	if n := settingsUpdatedCount(t, h); n != 1 {
		t.Errorf("settings_updated broadcasts after an unchanged view = %d, want still 1", n)
	}
	// Only a fallback row differs between the two captured views; kiro_defaults is the same.
	dispatch(modelFallbackStateMsg(t, "connection_configured"))
	if got := fallbackOf("model-a").Configured; got != "model-b" {
		t.Errorf("model-a configured = %q, want model-b", got)
	}
	if n := settingsUpdatedCount(t, h); n != 2 {
		t.Errorf("settings_updated broadcasts after a fallback change = %d, want 2 so every tab repaints", n)
	}
}
