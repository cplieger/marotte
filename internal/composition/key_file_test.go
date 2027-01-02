package composition

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/secretstore"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/version"
)

const toolSecret = "kiro.mcp.2a0a3d1d4672ffaff77fcbe95f21be210e2e444f1b152fb537773dd72a3ddf3a.tokens"

// withSecret is an installation with the saved sign-in of an MCP server, an API key for Kiro and a key for notifications.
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
	if err == nil {
		lifetime, end := context.WithCancel(t.Context())
		vault := signin.Open(lifetime, db.Setup(), db.Keys(), signinBackends()...)
		err = vault.SaveAPIKey(t.Context(), engineBackend, "made-up-key")
		end()
		vault.Wait()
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
	return slices.ContainsFunc(health.Reasons, func(why string) bool { return strings.HasPrefix(why, string(fault)+": ") })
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
	if want := (marotte.KeyFile{Fault: marotte.KeyMissing, Path: key, APIKeys: 1, ToolSecrets: 1}); state != want {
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

// A program has to know that the same request can pass later.
func TestBuild_RefusesASaveWhoseStoreOrKeyIsAway(t *testing.T) {
	refused := func(app *runningApp, method, path, body, code string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, app.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", app.url)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		said, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(said), `"`+code+`"`) {
			t.Errorf("%s %s = %d %s, want 503 with %s", method, path, res.StatusCode, said, code)
		}
	}
	cfg, key := withSecret(t)
	remove(t, key)
	app := runApp(t, cfg)
	refused(app, http.MethodPut, "/api/login/key", `{"key":"made-up-key"}`, string(marotte.KeyMissing))

	live := filepath.Join(cfg.ConfigDir, store.DirName)
	if err := os.Rename(live, live+".away"); err != nil {
		t.Fatal(err)
	}
	refused(app, http.MethodPatch, "/api/settings", `{"chat_retention_days":31}`, sqlitestore.CondGone)
	refused(app, http.MethodPost, "/api/command", `{"type":"create_chat"}`, sqlitestore.CondGone)
	refused(app, http.MethodDelete, "/api/login/key", "", sqlitestore.CondGone)
	if err := os.Rename(live+".away", live); err != nil {
		t.Fatal(err)
	}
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
	remove(t, key)
	if code, said := admin("new-key"); code != 1 || !strings.Contains(said, "marotte does not run. Start it, it also starts without its key file.") {
		t.Errorf("of a stopped marotte = %d %s", code, said)
	}
	if _, err := os.Stat(key); !os.IsNotExist(err) {
		t.Errorf("a stopped marotte has a new key (%v)", err)
	}
	app := runApp(t, cfg)
	if code, said := admin("new-key"); code != 0 || app.unhealthyBy(t, marotte.KeyMissing) {
		t.Errorf("of a running one = %d %s", code, said)
	}
	if code, said := admin("new-key"); code != 1 || !strings.Contains(said, "nothing was changed") {
		t.Errorf("a second time = %d %s", code, said)
	}
}

func TestBuild_SaysWhatIsWrongWithAKeyFileThatIsThere(t *testing.T) {
	cfg, key := withSecret(t)
	remove(t, key)
	if err := os.WriteFile(key, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	app := runApp(t, cfg)
	var state marotte.KeyFile
	if !app.unhealthyBy(t, marotte.KeyUnusable) || app.read(t, "/api/key-file", &state) != http.StatusOK || !strings.Contains(state.Reason, "Not a key file") {
		t.Errorf("an empty key file: unhealthy %v, %+v", app.unhealthyBy(t, marotte.KeyUnusable), state)
	}
	if status, _ := app.ask(t, http.MethodPost, "/api/key-file/new", "", true); status != http.StatusInternalServerError {
		t.Errorf("a new key over it = %d, want it refused", status)
	}
}

// keyWorld is the key file of a store that does not run, of which secrets are sealed and the key is gone.
func keyWorld(t *testing.T) (k *keyFile, reads *int, fail *error, key string, was []byte) {
	t.Helper()
	cfg, key := withSecret(t)
	was = remove(t, key)
	db, err := store.Open(t.Context(), cfg.ConfigDir, version.Build, setupParts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	reads, fail = new(int), new(error)
	k = newKeyFile(t.Context(), db)
	k.changed = func(ctx context.Context) error {
		*reads++
		return errors.Join(*fail, ctx.Err())
	}
	return k, reads, fail, key, was
}

func TestKeyFile_LooksAgainUntilEverybodyHasRead(t *testing.T) {
	k, reads, fail, key, was := keyWorld(t)
	logs := captureSeamLogs(t)
	said := func() int {
		return logs.count("saved sign-ins and secrets cannot be used, and none can be saved; marotte looks again every ten seconds")
	}
	k.look(t.Context())
	k.look(t.Context())
	if *reads != 0 || said() != 0 {
		t.Errorf("%d reads, %d lines without a key; want none, as the start has said it", *reads, said())
	}
	if err := os.WriteFile(key, was, 0o600); err != nil {
		t.Fatal(err)
	}
	*fail = errors.New("a made-up fault of the disk")
	for range 3 {
		k.look(t.Context())
	}
	if *reads != 3 || said() != 1 {
		t.Errorf("%d reads, %d lines while one of them cannot read; want it tried each time and said once", *reads, said())
	}
	*fail = nil
	for range 3 {
		k.look(t.Context())
	}
	if *reads != 4 {
		t.Errorf("%d reads, want none once everybody has read", *reads)
	}
}

// One of them can have met a busy store at the start, with a key file that fits.
func TestKeyFile_TheFirstLookHasEverybodyReadOnceMore(t *testing.T) {
	cfg, _ := withSecret(t)
	db, err := store.Open(t.Context(), cfg.ConfigDir, version.Build, setupParts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	k, reads := newKeyFile(t.Context(), db), 0
	k.changed = func(context.Context) error { reads++; return nil }
	for range 3 {
		k.look(t.Context())
	}
	if reads != 1 {
		t.Errorf("%d reads, want one", reads)
	}
}

func TestBuild_TellsAKeyFileFromBefore(t *testing.T) {
	cfg, key := withSecret(t)
	was := remove(t, key)
	app := runApp(t, cfg)
	if status, _ := app.ask(t, http.MethodPost, "/api/key-file/new", "", true); status != http.StatusNoContent {
		t.Fatalf("a new key = %d", status)
	}
	app.stop()
	later := remove(t, key)
	put := func(data []byte) {
		t.Helper()
		if err := errors.Join(os.WriteFile(key+".new", data, 0o600), os.Rename(key+".new", key)); err != nil {
			t.Fatal(err)
		}
	}
	put(was)
	every := keyLook
	keyLook = 50 * time.Millisecond
	t.Cleanup(func() { keyLook = every })
	app = runApp(t, cfg)
	var state marotte.KeyFile
	app.read(t, "/api/key-file", &state)
	if !app.unhealthyBy(t, marotte.KeyOlder) || state.Fault != marotte.KeyOlder || time.Since(time.UnixMilli(state.LaterKeyAt)) > time.Hour {
		t.Errorf("an old key file: %+v", state)
	}
	put(later)
	waitFor(t, "the later key", func() bool { return !app.unhealthyBy(t, marotte.KeyOlder) })
	app.stop()

	put(was)
	app = runApp(t, cfg)
	t.Setenv(configDirVar, cfg.ConfigDir)
	var said strings.Builder
	if code := RunAdmin(t.Context(), []string{"new-key"}, &said, &said); code != 0 || app.unhealthyBy(t, marotte.KeyOlder) {
		t.Errorf("admin new-key over it = %d %s", code, &said)
	}
	var push struct{ PublicKey string }
	if status := app.read(t, "/api/push/vapid-key", &push); status != http.StatusOK {
		t.Errorf("notifications under it = %d", status)
	}
}

func TestKeyFile_BeginAnewIsDoneToItsEnd(t *testing.T) {
	k, reads, _, _, _ := keyWorld(t)
	ctx, leave := context.WithCancel(t.Context())
	leave()
	if err := k.BeginAnew(ctx); err != nil || *reads != 1 || !k.done {
		t.Errorf("BeginAnew for a page that was closed = %v, %d reads, done %v", err, *reads, k.done)
	}
}
