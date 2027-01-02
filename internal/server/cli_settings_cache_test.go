package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/settings"
)

// kiroSettingsStore is a kiro-cli whose settings live in memory, answering as the pinned 3.5.0
// does: `settings list --format json` prints only the keys that hold a value (`{}` on a fresh
// home), `settings <key>` for an unset key exits 1, and a write or a --delete changes what the
// next list prints.
type kiroSettingsStore struct {
	set map[string]string
	// hold, when non-nil, parks every list read until it is closed or the read's context ends.
	hold chan struct{}
	// file, when set, is the cli.json each write through Run rewrites, as kiro-cli's own does.
	file     string
	others   [][]string
	lists    int
	mu       sync.Mutex
	failList bool
}

var _ cliRunner = (*kiroSettingsStore)(nil)

// put is a write kiro-cli's own TUI makes, outside marotte.
func (f *kiroSettingsStore) put(key, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.set == nil {
		f.set = map[string]string{}
	}
	f.set[key] = value
}

func (f *kiroSettingsStore) listCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

func (f *kiroSettingsStore) otherSpawns() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.others)
}

func (f *kiroSettingsStore) Run(_ context.Context, args ...string) ([]byte, error) {
	switch {
	case len(args) == 3 && args[0] == "settings" && args[1] == "--delete":
		f.mu.Lock()
		delete(f.set, args[2])
		f.mu.Unlock()
		return nil, f.save()
	case len(args) == 3 && args[0] == "settings":
		f.put(args[1], args[2])
		return nil, f.save()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.others = append(f.others, args)
	if len(args) == 2 && args[0] == "settings" {
		if v, ok := f.set[args[1]]; ok {
			return []byte(v + " (global)"), nil
		}
		return []byte("error: No value associated with " + args[1]), errors.New("exit status 1")
	}
	return nil, fmt.Errorf("kiroSettingsStore: unexpected Run args %v", args)
}

func (f *kiroSettingsStore) save() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == "" {
		return nil
	}
	out, err := json.Marshal(f.document())
	if err != nil {
		return err
	}
	return os.WriteFile(f.file, out, 0o600)
}

// document is what `settings list --format json` prints. The caller holds mu.
func (f *kiroSettingsStore) document() map[string]json.RawMessage {
	doc := make(map[string]json.RawMessage, len(f.set))
	for k, v := range f.set {
		doc[k] = json.RawMessage(v)
	}
	return doc
}

func (f *kiroSettingsStore) RunStdoutCapped(ctx context.Context, _ int, args ...string) ([]byte, bool, error) {
	if !slices.Equal(args, settingsListArgs) {
		return nil, false, fmt.Errorf("kiroSettingsStore: unexpected RunStdoutCapped args %v", args)
	}
	f.mu.Lock()
	f.lists++
	hold := f.hold
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failList {
		return nil, false, errors.New("exit status 1")
	}
	out, err := json.Marshal(f.document())
	return out, false, err
}

func newSettingsServer(f *kiroSettingsStore) *Server {
	return &Server{cliRunner: f, cliTimeouts: defaultCLITimeouts(), settings: settings.InMemory(settings.AgentDirs{})}
}

func readSettingsFrom(t *testing.T, s *Server, query string) map[string]string {
	t.Helper()
	return readSettingsWith(t, s, httptest.NewRequest(http.MethodGet, "/api/kiro-settings"+query, nil))
}

func readSettingsWith(t *testing.T, s *Server, req *http.Request) map[string]string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleKiroSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/kiro-settings = %d, want 200: %s", rec.Code, rec.Body)
	}
	var body struct {
		Settings map[string]string `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return body.Settings
}

func TestKiroSettingsCache_OneSpawnAnswersEveryReadOfAProcess(t *testing.T) {
	f := &kiroSettingsStore{}
	f.put("hooks.showStatus", "false")
	s := newSettingsServer(f)

	for range 3 {
		readSettingsFrom(t, s, "?keys=hooks.showStatus,telemetry.enabled")
	}
	got := readSettingsFrom(t, s, "")

	if f.listCount() != 1 {
		t.Errorf("settings list ran %d times over four reads, want 1", f.listCount())
	}
	if got["hooks.showStatus"] != "false" {
		t.Errorf("hooks.showStatus = %q, want the listed %q", got["hooks.showStatus"], "false")
	}
}

// 3.5.0's list omits every unset key, and its per-key read of one exits 1, so an omitted key
// is unset: it answers "" (the control's default) and costs no spawn of its own.
func TestKiroSettingsCache_AKeyTheListOmitsAnswersEmptyWithoutASpawn(t *testing.T) {
	f := &kiroSettingsStore{}
	s := newSettingsServer(f)

	got := readSettingsFrom(t, s, "")

	want := map[string]string{}
	for key := range allowedKiroSettings {
		want[key] = ""
	}
	if !maps.Equal(got, want) {
		t.Errorf("settings = %v, want every key empty", got)
	}
	if others := f.otherSpawns(); len(others) != 0 {
		t.Errorf("the read spawned %v beside the list, want nothing", others)
	}
}

// A failed list answers 502 and is not kept, so the next read asks again.
func TestKiroSettingsCache_AFailedListIsNotKept(t *testing.T) {
	f := &kiroSettingsStore{failList: true}
	f.put("telemetry.enabled", "false")
	s := newSettingsServer(f)

	rec := httptest.NewRecorder()
	s.handleKiroSettings(rec, httptest.NewRequest(http.MethodGet, "/api/kiro-settings?keys=telemetry.enabled", nil))
	f.mu.Lock()
	f.failList = false
	f.mu.Unlock()
	second := readSettingsFrom(t, s, "?keys=telemetry.enabled")

	if rec.Code != http.StatusBadGateway {
		t.Errorf("a failed list answered %d %s, want 502", rec.Code, rec.Body)
	}
	if second["telemetry.enabled"] != "false" {
		t.Errorf("the read after a failed list answered %q, want the listed %q", second["telemetry.enabled"], "false")
	}
	if f.listCount() != 2 {
		t.Errorf("settings list ran %d times, want 2", f.listCount())
	}
	if others := f.otherSpawns(); len(others) != 0 {
		t.Errorf("the reads spawned %v beside the list, want nothing", others)
	}
}

func TestKiroSettingsCache_APutRefillsOnce(t *testing.T) {
	f := &kiroSettingsStore{}
	s := newSettingsServer(f)
	readSettingsFrom(t, s, "")
	readSettingsFrom(t, s, "")

	if rec := putKiroSetting(t, s, `{"key":"chat.enableKnowledge","value":"false"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d, want 200: %s", rec.Code, rec.Body)
	}
	got := readSettingsFrom(t, s, "?keys=chat.enableKnowledge")
	readSettingsFrom(t, s, "")

	if got["chat.enableKnowledge"] != "false" {
		t.Errorf("chat.enableKnowledge after the PUT = %q, want %q", got["chat.enableKnowledge"], "false")
	}
	if f.listCount() != 2 {
		t.Errorf("settings list ran %d times, want 2: one fill, one after the PUT", f.listCount())
	}
}

// A seed is a kiro-cli write marotte makes outside the PUT; the next read shows it.
func TestKiroSettingsCache_ASeedIsSeenByTheNextRead(t *testing.T) {
	f := &kiroSettingsStore{}
	s := newSettingsServer(f)
	readSettingsFrom(t, s, "")

	s.SeedKiroSettings(t.Context())
	got := readSettingsFrom(t, s, "?keys=chat.enableKnowledge")

	if got["chat.enableKnowledge"] != kiroTrue {
		t.Errorf("chat.enableKnowledge after the seed = %q, want the seeded %q", got["chat.enableKnowledge"], kiroTrue)
	}
}

// The seed's absence check lists afresh, so a TUI edit the kept document predates is not
// overwritten by its Seed.
func TestKiroSettingsCache_TheSeedDoesNotTrustAKeptDocument(t *testing.T) {
	f := &kiroSettingsStore{}
	s := newSettingsServer(f)
	readSettingsFrom(t, s, "")
	f.put("chat.enableKnowledge", kiroFalse)

	s.SeedKiroSettings(t.Context())

	f.mu.Lock()
	got := f.set["chat.enableKnowledge"]
	f.mu.Unlock()
	if got != kiroFalse {
		t.Errorf("chat.enableKnowledge after the seed = %q, want the TUI's %q", got, kiroFalse)
	}
}

// The seed's list is the process's first read, so a start that seeds nothing (every key with a
// Seed already holds a value) leaves the first General read spawn-free.
func TestKiroSettingsCache_ASeedThatWritesNothingFillsTheCache(t *testing.T) {
	f := &kiroSettingsStore{}
	for key, setting := range allowedKiroSettings {
		if setting.Seed != "" {
			f.put(key, setting.Seed)
		}
	}
	s := newSettingsServer(f)

	s.SeedKiroSettings(t.Context())
	got := readSettingsFrom(t, s, "?keys=chat.enableKnowledge")

	if n := f.listCount(); n != 1 {
		t.Errorf("settings list spawns over the seed and one read = %d, want 1", n)
	}
	if got["chat.enableKnowledge"] != kiroTrue {
		t.Errorf("chat.enableKnowledge = %q, want the held %q", got["chat.enableKnowledge"], kiroTrue)
	}
}

// With no watch, the cache is trusted for 60 s, so a TUI edit is seen within a minute.
func TestKiroSettingsCache_UnwatchedExpiresAfterAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &kiroSettingsStore{}
		s := newSettingsServer(f)
		readSettingsFrom(t, s, "")
		f.put("chat.enableSubagent", "false")

		time.Sleep(59 * time.Second)
		before := readSettingsFrom(t, s, "?keys=chat.enableSubagent")
		listsBefore := f.listCount()
		time.Sleep(2 * time.Second)
		after := readSettingsFrom(t, s, "?keys=chat.enableSubagent")

		if before["chat.enableSubagent"] != "" || listsBefore != 1 {
			t.Errorf("at 59 s: chat.enableSubagent = %q after %d lists, want the cached %q from 1",
				before["chat.enableSubagent"], listsBefore, "")
		}
		if after["chat.enableSubagent"] != "false" {
			t.Errorf("at 61 s: chat.enableSubagent = %q, want the TUI's %q", after["chat.enableSubagent"], "false")
		}
	})
}

func TestKiroSettingsCache_ConcurrentReadsShareOneFill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &kiroSettingsStore{hold: make(chan struct{})}
		f.put("hooks.showStatus", "false")
		s := newSettingsServer(f)
		answers := make([]map[string]string, 4)
		var wg sync.WaitGroup
		for i := range answers {
			wg.Go(func() { answers[i] = readSettingsFrom(t, s, "?keys=hooks.showStatus") })
		}

		synctest.Wait()
		close(f.hold)
		wg.Wait()

		if f.listCount() != 1 {
			t.Errorf("settings list ran %d times for 4 concurrent reads, want 1", f.listCount())
		}
		for i, got := range answers {
			if got["hooks.showStatus"] != "false" {
				t.Errorf("read %d answered %q, want %q", i, got["hooks.showStatus"], "false")
			}
		}
	})
}

// A list that began before a write answers its own reader but is not kept, since it may hold
// the value the write replaced.
func TestKiroSettingsCache_AFillBegunBeforeAWriteIsNotKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &kiroSettingsStore{hold: make(chan struct{})}
		s := newSettingsServer(f)
		done := make(chan struct{})
		go func() {
			defer close(done)
			readSettingsFrom(t, s, "")
		}()
		synctest.Wait()

		if rec := putKiroSetting(t, s, `{"key":"chat.enablePromptHints","value":"false"}`); rec.Code != http.StatusOK {
			t.Fatalf("PUT = %d, want 200: %s", rec.Code, rec.Body)
		}
		close(f.hold)
		<-done
		got := readSettingsFrom(t, s, "?keys=chat.enablePromptHints")

		if got["chat.enablePromptHints"] != "false" {
			t.Errorf("chat.enablePromptHints = %q, want the PUT's %q", got["chat.enablePromptHints"], "false")
		}
	})
}

// A reader that walks away does not take the shared list down with it.
func TestKiroSettingsCache_AReaderThatLeavesDoesNotFailTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &kiroSettingsStore{hold: make(chan struct{})}
		f.put("telemetry.enabled", "false")
		s := newSettingsServer(f)
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequest(http.MethodGet, "/api/kiro-settings?keys=telemetry.enabled", nil).WithContext(ctx)
		left := make(chan struct{})
		go func() {
			defer close(left)
			rec := httptest.NewRecorder()
			s.handleKiroSettings(rec, req)
		}()
		synctest.Wait()
		var stayed map[string]string
		stays := make(chan struct{})
		go func() {
			defer close(stays)
			stayed = readSettingsFrom(t, s, "?keys=telemetry.enabled")
		}()
		synctest.Wait()

		cancel()
		<-left
		close(f.hold)
		<-stays

		if stayed["telemetry.enabled"] != "false" {
			t.Errorf("the reader that stayed answered %q, want %q", stayed["telemetry.enabled"], "false")
		}
		if f.listCount() != 1 {
			t.Errorf("settings list ran %d times, want 1 shared by both readers", f.listCount())
		}
	})
}
