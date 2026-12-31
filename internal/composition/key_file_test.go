package composition

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/secretstore"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/version"
)

const toolSecret = "kiro.mcp.2a0a3d1d4672ffaff77fcbe95f21be210e2e444f1b152fb537773dd72a3ddf3a.tokens"

// withSecret is an installation with the saved sign-in of an MCP server and a key for notifications.
func withSecret(t *testing.T) (cfg *Config, key string) {
	t.Helper()
	cfg = stampConfig(t)
	runApp(t, cfg).stop()
	db, err := store.Open(t.Context(), cfg.ConfigDir, version.Build, setupParts...)
	if err != nil {
		t.Fatal(err)
	}
	s, err := secretstore.New(t.Context(), db.Setup(), db.Keys())
	if err == nil {
		s.BeginGeneration(1)
		err = s.Set(t.Context(), 1, toolSecret, "made-up")
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
	return cfg, filepath.Join(cfg.ConfigDir, "keys", "marotte.key")
}

func (r *runningApp) read(t *testing.T, path string, out any) (status int) {
	t.Helper()
	res, err := http.Get(r.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		t.Fatalf("GET %s = %d: %v", path, res.StatusCode, err)
	}
	return res.StatusCode
}

func (r *runningApp) unhealthyBy(t *testing.T, fault marotte.KeyFault) bool {
	t.Helper()
	var health struct{ Reasons []string }
	r.read(t, "/healthz", &health)
	return slices.Contains(health.Reasons, string(fault))
}

func remove(t *testing.T, path string) (was []byte) {
	t.Helper()
	was, err := os.ReadFile(path)
	if err == nil {
		err = os.Remove(path)
	}
	if err != nil {
		t.Fatal(err)
	}
	return was
}

func TestBuild_RunsOnWithoutItsKeyFile(t *testing.T) {
	cfg, key := withSecret(t)
	was := remove(t, key)
	every := keyLook
	keyLook = 50 * time.Millisecond
	t.Cleanup(func() { keyLook = every })
	app := runApp(t, cfg)
	var state marotte.KeyFile
	if !app.unhealthyBy(t, marotte.KeyMissing) || app.read(t, "/api/key-file", &state) != http.StatusOK {
		t.Error("marotte does not say that its key file is missing")
	}
	if want := (marotte.KeyFile{Fault: marotte.KeyMissing, Path: key, ToolSecrets: 1}); state != want {
		t.Errorf("GET /api/key-file = %+v, want %+v", state, want)
	}
	var changes struct{}
	if status := app.read(t, "/api/settings/changes?limit=5", &changes); status != http.StatusOK {
		t.Errorf("What changed = %d, want it without a key too", status)
	}
	if _, err := os.Stat(key); !os.IsNotExist(err) {
		t.Fatalf("a key was made (%v)", err)
	}

	if err := os.WriteFile(key, was, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the file that was put back", func() bool { return !app.unhealthyBy(t, marotte.KeyMissing) })
	var push struct{ PublicKey string }
	waitFor(t, "notifications", func() bool { return app.read(t, "/api/push/vapid-key", &push) == http.StatusOK })
}

func TestBuild_ANewKeyTakesAPerson(t *testing.T) {
	cfg, key := withSecret(t)
	remove(t, key)
	app := runApp(t, cfg)
	if status, _ := app.ask(t, http.MethodPost, "/api/key-file/new", "", false); status != http.StatusForbidden {
		t.Errorf("a program = %d, want 403", status)
	}
	if status, _ := app.ask(t, http.MethodPost, "/api/key-file/new", "", true); status != http.StatusNoContent {
		t.Fatalf("a person = %d", status)
	}
	if app.unhealthyBy(t, marotte.KeyMissing) {
		t.Error("still unhealthy with a new key")
	}
	var push struct{ PublicKey string }
	if status := app.read(t, "/api/push/vapid-key", &push); status != http.StatusOK {
		t.Errorf("notifications under the new key = %d", status)
	}
	var state marotte.KeyFile
	if app.read(t, "/api/key-file", &state); state.ToolSecrets != 1 {
		t.Errorf("GET /api/key-file = %+v, want what was saved kept", state)
	}
	app.stop()
	if app = runApp(t, cfg); app.unhealthyBy(t, marotte.KeyMissing) || app.unhealthyBy(t, marotte.KeyForeign) {
		t.Error("the next start does not take the new key")
	}
}

func TestRunAdmin_NewKey(t *testing.T) {
	cfg, key := withSecret(t)
	t.Setenv(configDirVar, cfg.ConfigDir)
	admin := func(args ...string) (code int, said string) {
		var out, errs strings.Builder
		code = RunAdmin(t.Context(), args, &out, &errs)
		return code, out.String() + errs.String()
	}
	if code, said := admin("newkey"); code != 2 || !strings.Contains(said, "marotte admin new-key") {
		t.Errorf("an unknown verb = %d %s", code, said)
	}
	was := remove(t, key)
	if code, said := admin("new-key"); code != 0 {
		t.Fatalf("on the stopped store = %d %s", code, said)
	}
	if code, said := admin("new-key"); code != 1 || !strings.Contains(said, "nothing was changed") {
		t.Errorf("a second time = %d %s", code, said)
	}

	if err := os.WriteFile(key, was, 0o600); err != nil {
		t.Fatal(err)
	}
	remove(t, key)
	app := runApp(t, cfg)
	if code, said := admin("new-key"); code != 0 || app.unhealthyBy(t, marotte.KeyMissing) {
		t.Errorf("over the socket = %d %s", code, said)
	}
}
