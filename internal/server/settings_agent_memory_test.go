package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/wirenum"
)

// The agent command memory limit reads this machine's default until a value is saved, keeps 0 (off) as its own value
// across a reread of config.json, and refuses a value outside its bounds without writing it.
func TestSettingsRoundTrip_AgentCommandMemory(t *testing.T) {
	dir := seedConfig(t, "")
	s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: dir}
	patch := func(body string) int {
		rec := httptest.NewRecorder()
		s.handleSettingsWrite(rec, httptest.NewRequest(http.MethodPatch, "/api/settings", bytes.NewReader([]byte(body))))
		return rec.Code
	}
	def := wirenum.Int(settings.DefaultAgentCommandMemoryMiB())
	if got := getEffective(t, dir); got.AgentCommandMemoryMiB != def || got.AgentCommandMemoryDefaultMiB != def {
		t.Fatalf("a fresh GET = %d (default %d), want this machine's default %d both times",
			got.AgentCommandMemoryMiB, got.AgentCommandMemoryDefaultMiB, def)
	}
	for _, mib := range []string{"4096", "0"} {
		if code := patch(`{"agent_command_memory_mib":` + mib + `}`); code != http.StatusOK {
			t.Fatalf("PATCH %s = %d, want 200", mib, code)
		}
		raw, err := os.ReadFile(filepath.Join(dir, settings.Filename))
		if err != nil {
			t.Fatal(err)
		}
		var onDisk map[string]json.RawMessage
		if err := json.Unmarshal(raw, &onDisk); err != nil {
			t.Fatal(err)
		}
		if got := string(onDisk[settings.KeyAgentCommandMemoryMiB]); got != mib {
			t.Errorf("config.json holds %q after PATCH %s", got, mib)
		}
		if got := getEffective(t, dir).AgentCommandMemoryMiB; mib == "0" && got != 0 || mib == "4096" && got != 4096 {
			t.Errorf("GET after PATCH %s = %d", mib, got)
		}
	}
	for _, bad := range []string{"512", "4194305", "-1", `"4096"`, "null"} {
		if code := patch(`{"agent_command_memory_mib":` + bad + `}`); code != http.StatusBadRequest {
			t.Errorf("PATCH %s = %d, want 400", bad, code)
		}
	}
	if got := getEffective(t, dir).AgentCommandMemoryMiB; got != 0 {
		t.Errorf("a refused PATCH changed the stored 0 to %d", got)
	}
}
