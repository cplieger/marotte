package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

func getRoute(t *testing.T, rt *Runtime, path string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	rt.RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// seedSetupBot writes the Bot c1 with memory as given, on model-a at high effort, supervised.
func seedSetupBot(t *testing.T, cs *testChatStore, memory bool) {
	t.Helper()
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.NameSetByUser, c.CurrentModeID = "CI watcher", true, marotte.BotRoleID
		c.Model, c.Effort, c.SupervisedMode = "model-a", "high", true
		c.Bot = &marotte.Bot{Goal: "Keep CI green.", Steering: "Be brief.", StartedAt: 1_700_000_000_000, Memory: memory, SpecVersion: 3}
		return true
	}); err != nil {
		t.Fatalf("Setup: seed the Bot: %v", err)
	}
}

// writeBotNotes writes c1's memory file under the test's temp KIRO_HOME, stamped at.
func writeBotNotes(t *testing.T, notes string, at time.Time) {
	t.Helper()
	_, file := botMemoryHome(t)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(notes), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestBotSetupRoute_AnswersTheBotsSetup(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, true)
	at := time.UnixMilli(1_700_000_456_000)
	writeBotNotes(t, "- seven open\n", at)

	rec := getRoute(t, h, "/api/bots/c1/setup")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bots/c1/setup = %d %s, want 200", rec.Code, rec.Body)
	}
	got := decodeBody[marotte.BotSetup](t, rec)
	if got.Bot == nil || got.Bot.Goal != "Keep CI green." || got.Bot.Steering != "Be brief." || got.Bot.SpecVersion != 3 || !got.Bot.Memory {
		t.Errorf("bot = %+v, want the record's bot block", got.Bot)
	}
	if got.Name != "CI watcher" || got.Model != "model-a" || got.Effort != "high" || !got.Supervised {
		t.Errorf("setup = name %q model %q effort %q supervised %v, want the record's", got.Name, got.Model, got.Effort, got.Supervised)
	}
	if got.MemoryFile == nil || got.MemoryFile.Bytes != int64(len("- seven open\n")) || got.MemoryFile.UpdatedAt != at.UnixMilli() {
		t.Errorf("memory_file = %+v, want %d bytes at %d", got.MemoryFile, len("- seven open\n"), at.UnixMilli())
	}
}

// A Bot whose id is the literal of another route's segment still reads its own setup, and its record's creation time
// rides the answer, since a delete names the record by it.
func TestBotSetupRoute_AnswersABotNamedAfterAnotherRoute(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	if _, err := cs.Mutate(t.Context(), "rule-catalog", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.CurrentModeID = "Catalog", marotte.BotRoleID
		c.Bot = &marotte.Bot{Goal: "Keep CI green.", SpecVersion: 2}
		return true
	}); err != nil {
		t.Fatal(err)
	}

	rec := getRoute(t, h, "/api/bots/rule-catalog/setup")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bots/rule-catalog/setup = %d %s, want 200", rec.Code, rec.Body)
	}
	stored, _ := cs.Get(t.Context(), "rule-catalog")
	got := decodeBody[marotte.BotSetup](t, rec)
	if got.Name != "Catalog" || got.Bot == nil || got.Bot.SpecVersion != 2 || got.CreatedAt == 0 || got.CreatedAt != stored.CreatedAt {
		t.Errorf("setup = name %q bot %+v created %d, want the record's (created %d)", got.Name, got.Bot, got.CreatedAt, stored.CreatedAt)
	}
}

func TestBotSetupRoute_AnswersThePickTheNextTurnRunsOn(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, false)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.PendingModel, c.PendingEffort = "model-b", "max"
		return true
	}); err != nil {
		t.Fatal(err)
	}

	got := decodeBody[marotte.BotSetup](t, getRoute(t, h, "/api/bots/c1/setup"))

	if got.Model != "model-b" || got.Effort != "max" {
		t.Errorf("setup = model %q effort %q, want the parked model-b at max", got.Model, got.Effort)
	}
}

func TestBotSetupRoute_AnswersThinkingOffAsTheSwitchsOffStop(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, false)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Thinking = marotte.ThinkingOff
		return true
	}); err != nil {
		t.Fatal(err)
	}

	got := decodeBody[marotte.BotSetup](t, getRoute(t, h, "/api/bots/c1/setup"))

	if got.Effort != string(marotte.SwitchEffortOff) {
		t.Errorf("setup effort = %q, want %q", got.Effort, marotte.SwitchEffortOff)
	}
}

func TestBotSetupRoute_StatesNoMemoryBeforeTheFileExists(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, true)
	_, file := botMemoryHome(t)
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		t.Fatalf("Setup: %s exists (%v), want no memory file", file, err)
	}

	rec := getRoute(t, h, "/api/bots/c1/setup")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bots/c1/setup = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := decodeBody[map[string]json.RawMessage](t, rec); got["memory_file"] != nil {
		t.Errorf("memory_file = %s, want absent before the file exists", got["memory_file"])
	}
}

// The confirm for deleting a Bot names its memory file from this read, and the delete removes the notes whatever
// the switch says, so the read states a file left from before memory was turned off.
func TestBotSetupRoute_StatesTheMemoryFileWhileMemoryIsOff(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, false)
	at := time.UnixMilli(1_700_000_789_000)
	writeBotNotes(t, "- left from before\n", at)

	rec := getRoute(t, h, "/api/bots/c1/setup")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bots/c1/setup = %d %s, want 200", rec.Code, rec.Body)
	}
	got := decodeBody[marotte.BotSetup](t, rec)
	if got.Bot == nil || got.Bot.Memory {
		t.Errorf("bot = %+v, want memory off", got.Bot)
	}
	if got.MemoryFile == nil || got.MemoryFile.Bytes != int64(len("- left from before\n")) || got.MemoryFile.UpdatedAt != at.UnixMilli() {
		t.Errorf("memory_file = %+v, want %d bytes at %d", got.MemoryFile, len("- left from before\n"), at.UnixMilli())
	}
}

// An empty memory file is still a file a delete removes, so the read states it at 0 bytes.
func TestBotSetupRoute_StatesAnEmptyMemoryFile(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, true)
	at := time.UnixMilli(1_700_000_321_000)
	writeBotNotes(t, "", at)

	got := decodeBody[marotte.BotSetup](t, getRoute(t, h, "/api/bots/c1/setup"))

	if got.MemoryFile == nil || got.MemoryFile.Bytes != 0 || got.MemoryFile.UpdatedAt != at.UnixMilli() {
		t.Errorf("memory_file = %+v, want 0 bytes at %d", got.MemoryFile, at.UnixMilli())
	}
}

// The setup read stats the memory file and reads none of it, so a file the service may stat but not read still
// answers its size, with the rule count beside it. Root reads every file, so the case runs only as another user.
func TestBotSetupRoute_StatesAMemoryFileItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, false)
	at := time.UnixMilli(1_700_000_654_000)
	writeBotNotes(t, "- private\n", at)
	_, file := botMemoryHome(t)
	if err := os.Chmod(file, 0o000); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}

	rec := getRoute(t, h, "/api/bots/c1/setup")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bots/c1/setup over an unreadable memory file = %d %s, want 200", rec.Code, rec.Body)
	}
	got := decodeBody[marotte.BotSetup](t, rec)
	if got.MemoryFile == nil || got.MemoryFile.Bytes != int64(len("- private\n")) {
		t.Errorf("memory_file = %+v, want %d bytes", got.MemoryFile, len("- private\n"))
	}
}

func TestBotRoutes_RefuseAChatThatIsNoBot(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub()
	seedChain(t, cs, "c-plain", "sess_a")
	for _, path := range []string{"/api/bots/c-plain/setup", "/api/bots/c-plain/memory", "/api/bots/c-gone/setup", "/api/bots/c-gone/memory"} {
		t.Run(path, func(t *testing.T) {
			rec := getRoute(t, h, path)
			if rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, rec.Code)
			}
			if got := decodeBody[map[string]string](t, rec); got["error"] == "" {
				t.Errorf("GET %s body = %s, want an error message", path, rec.Body)
			}
		})
	}
}

func TestBotRoutes_RefuseAnIDThatIsNoChatID(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	for _, path := range []string{"/api/bots/C%20BAD/setup", "/api/bots/C%20BAD/memory"} {
		if rec := getRoute(t, h, path); rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", path, rec.Code)
		}
	}
}

func TestBotMemoryRoute_AnswersTheNotes(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, true)
	at := time.UnixMilli(1_700_000_789_000)
	writeBotNotes(t, "- seven open\n", at)

	rec := getRoute(t, h, "/api/bots/c1/memory")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bots/c1/memory = %d %s, want 200", rec.Code, rec.Body)
	}
	got := decodeBody[marotte.BotMemoryText](t, rec)
	want := marotte.BotMemoryText{Text: "- seven open\n", Bytes: int64(len("- seven open\n")), UpdatedAt: at.UnixMilli()}
	if got != want {
		t.Errorf("memory = %+v, want %+v", got, want)
	}
}

func TestBotMemoryRoute_AnswersEmptyNotesBeforeTheFileExists(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, true)
	rec := getRoute(t, h, "/api/bots/c1/memory")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bots/c1/memory = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := decodeBody[marotte.BotMemoryText](t, rec); got != (marotte.BotMemoryText{}) {
		t.Errorf("memory = %+v, want empty notes", got)
	}
}

func TestBotMemoryRoute_IsNotFoundWhileMemoryIsOff(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, false)
	writeBotNotes(t, "- left from before\n", time.UnixMilli(1_700_000_000_000))

	rec := getRoute(t, h, "/api/bots/c1/memory")

	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /api/bots/c1/memory = %d, want 404 while memory is off", rec.Code)
	}
	if got := decodeBody[map[string]string](t, rec); got["error"] == "" {
		t.Errorf("body = %s, want an error message", rec.Body)
	}
}

func TestBotMemoryRoute_RefusesALinkedFile(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, true)
	linkBotNotes(t)

	rec := getRoute(t, h, "/api/bots/c1/memory")

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("GET /api/bots/c1/memory through a link = %d, want 500", rec.Code)
	}
	if got := decodeBody[map[string]string](t, rec); got["text"] != "" {
		t.Errorf("body = %s, want nothing read through the link", rec.Body)
	}
}

// The setup read stats the memory file whatever the switch says, so a linked file fails it while memory is off too.
func TestBotSetupRoute_RefusesALinkedMemoryFile(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub()
	seedSetupBot(t, cs, false)
	linkBotNotes(t)

	rec := getRoute(t, h, "/api/bots/c1/setup")

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("GET /api/bots/c1/setup with a linked memory file = %d %s, want 500", rec.Code, rec.Body)
	}
}

// linkBotNotes makes c1's memory file a link to a secret beside KIRO_HOME's bots directory.
func linkBotNotes(t *testing.T) {
	t.Helper()
	kiroHome, file := botMemoryHome(t)
	secret := filepath.Join(kiroHome, "bot-routes-secret.json")
	if err := os.WriteFile(secret, []byte(`{"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "bot-routes-secret.json"), file); err != nil {
		t.Fatal(err)
	}
}
