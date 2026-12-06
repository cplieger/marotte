package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// settingsFiles are the two cli.json files kiro-cli reads: the global one under KIRO_HOME and
// the workspace's, which the TUI merges (kiro-cli/runtime.md).
type settingsFiles struct {
	global    string
	workspace string
}

// watchedSettingsServer serves a store behind a running cli.json watch, KIRO_HOME at
// $HOME/.kiro as kiro-cli resolves it with no override. The global settings directory exists;
// the workspace's has not been made.
func watchedSettingsServer(t *testing.T, f *kiroSettingsStore) (*Server, settingsFiles) {
	t.Helper()
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	work := t.TempDir()
	files := settingsFiles{
		global:    filepath.Join(home, ".kiro", "settings", "cli.json"),
		workspace: filepath.Join(work, ".kiro", "settings", "cli.json"),
	}
	if err := os.MkdirAll(filepath.Dir(files.global), 0o755); err != nil {
		t.Fatal(err)
	}
	s := newSettingsServer(f)
	WithWorkDir(work)(s)
	return s, files
}

func startSettingsWatch(t *testing.T, s *Server) (stop func()) {
	t.Helper()
	stop, err := s.WatchKiroSettings()
	if err != nil {
		t.Fatalf("WatchKiroSettings: %v", err)
	}
	t.Cleanup(stop)
	return stop
}

// readUntil polls the read, which answers from the cache until the watch's change lands.
func readUntil(t *testing.T, s *Server, key, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := readSettingsFrom(t, s, "?keys="+key)[key]
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s still reads %q 5 s after its cli.json changed, want %q", key, got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func writeSettingsFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// saveAtomically saves as an editor or a tool does: a temporary file renamed over the original.
func saveAtomically(t *testing.T, path, content string) {
	t.Helper()
	tmp := path + ".save-tmp"
	writeSettingsFile(t, tmp, content)
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestKiroSettingsWatch_AGlobalWriteRefillsOnce(t *testing.T) {
	f := &kiroSettingsStore{}
	s, files := watchedSettingsServer(t, f)
	writeSettingsFile(t, files.global, `{}`)
	startSettingsWatch(t, s)
	readSettingsFrom(t, s, "")

	f.put("chat.enableKnowledge", "false")
	writeSettingsFile(t, files.global, `{"chat.enableKnowledge":false}`)
	readUntil(t, s, "chat.enableKnowledge", "false")
	for range 3 {
		readSettingsFrom(t, s, "")
	}

	if f.listCount() != 2 {
		t.Errorf("settings list ran %d times, want 2: the fill and one after the write", f.listCount())
	}
}

// The watch survives the first rename: each save of the pair refills once.
func TestKiroSettingsWatch_TwoAtomicSavesRefillOnceEach(t *testing.T) {
	f := &kiroSettingsStore{}
	s, files := watchedSettingsServer(t, f)
	writeSettingsFile(t, files.global, `{}`)
	startSettingsWatch(t, s)
	readSettingsFrom(t, s, "")

	f.put("hooks.showStatus", "false")
	saveAtomically(t, files.global, `{"hooks.showStatus":false}`)
	readUntil(t, s, "hooks.showStatus", "false")
	afterFirst := f.listCount()
	f.put("hooks.showStatus", "true")
	saveAtomically(t, files.global, `{"hooks.showStatus":true}`)
	readUntil(t, s, "hooks.showStatus", "true")

	if afterFirst != 2 || f.listCount() != 3 {
		t.Errorf("settings list ran %d times after the first save and %d after the second, want 2 and 3",
			afterFirst, f.listCount())
	}
}

// Only cli.json is a trigger: another file in either settings directory, or a chmod of
// cli.json, refills nothing. A save after them proves the watch was listening throughout.
func TestKiroSettingsWatch_OtherFilesAndAChmodRefillNothing(t *testing.T) {
	f := &kiroSettingsStore{}
	s, files := watchedSettingsServer(t, f)
	if err := os.MkdirAll(filepath.Dir(files.workspace), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSettingsFile(t, files.global, `{}`)
	startSettingsWatch(t, s)
	readSettingsFrom(t, s, "")

	writeSettingsFile(t, filepath.Join(filepath.Dir(files.global), "mcp.json"), `{}`)
	writeSettingsFile(t, filepath.Join(filepath.Dir(files.workspace), "mcp.json"), `{}`)
	if err := os.Chmod(files.global, 0o600); err != nil {
		t.Fatal(err)
	}
	quiet := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(quiet) {
		readSettingsFrom(t, s, "")
		time.Sleep(10 * time.Millisecond)
	}
	quietLists := f.listCount()
	f.put("telemetry.enabled", "false")
	saveAtomically(t, files.workspace, `{"telemetry.enabled":false}`)
	readUntil(t, s, "telemetry.enabled", "false")

	if quietLists != 1 {
		t.Errorf("settings list ran %d times after the other writes and the chmod, want 1", quietLists)
	}
}

func invalidations(s *Server) uint64 {
	s.kiroSettings.mu.Lock()
	defer s.kiroSettings.mu.Unlock()
	return s.kiroSettings.gen
}

// A PUT drops the cache, and the watch then reports kiro-cli's own write of cli.json and drops
// it again; reads after both still list once.
func TestKiroSettingsWatch_APutRefillsOnce(t *testing.T) {
	f := &kiroSettingsStore{}
	s, files := watchedSettingsServer(t, f)
	f.file = files.global
	writeSettingsFile(t, files.global, `{}`)
	startSettingsWatch(t, s)
	readSettingsFrom(t, s, "")
	before := invalidations(s)

	if rec := putKiroSetting(t, s, `{"key":"chat.enableKnowledge","value":"false"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d, want 200: %s", rec.Code, rec.Body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for invalidations(s) < before+2 {
		if time.Now().After(deadline) {
			t.Fatalf("the watch never reported the PUT's write of cli.json: %d invalidations, want %d",
				invalidations(s)-before, 2)
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := readSettingsFrom(t, s, "?keys=chat.enableKnowledge")
	readSettingsFrom(t, s, "")

	if got["chat.enableKnowledge"] != "false" {
		t.Errorf("chat.enableKnowledge after the PUT = %q, want %q", got["chat.enableKnowledge"], "false")
	}
	if f.listCount() != 2 {
		t.Errorf("settings list ran %d times, want 2: the fill and one after the PUT", f.listCount())
	}
}

// A workspace .kiro/settings made after boot is watched once it appears.
func TestKiroSettingsWatch_AWorkspaceSettingsDirectoryMadeLaterIsWatched(t *testing.T) {
	f := &kiroSettingsStore{}
	s, files := watchedSettingsServer(t, f)
	startSettingsWatch(t, s)
	readSettingsFrom(t, s, "")

	if err := os.MkdirAll(filepath.Dir(files.workspace), 0o755); err != nil {
		t.Fatal(err)
	}
	f.put("chat.enableSubagent", "false")
	saveAtomically(t, files.workspace, `{"chat.enableSubagent":false}`)
	readUntil(t, s, "chat.enableSubagent", "false")
	afterFirst := f.listCount()
	f.put("chat.enableSubagent", "true")
	saveAtomically(t, files.workspace, `{"chat.enableSubagent":true}`)
	readUntil(t, s, "chat.enableSubagent", "true")

	if afterFirst != 2 || f.listCount() != 3 {
		t.Errorf("settings list ran %d times after the first save and %d after the second, want 2 and 3",
			afterFirst, f.listCount())
	}
}

// A change made before the watch was added is not missed: going live drops the earlier fill.
func TestKiroSettingsWatch_AChangeBeforeTheWatchIsSeen(t *testing.T) {
	f := &kiroSettingsStore{}
	s, _ := watchedSettingsServer(t, f)
	readSettingsFrom(t, s, "")
	f.put("chat.enableKnowledge", "false")

	startSettingsWatch(t, s)
	got := readSettingsFrom(t, s, "?keys=chat.enableKnowledge")

	if got["chat.enableKnowledge"] != "false" {
		t.Errorf("chat.enableKnowledge = %q, want the %q written before the watch started",
			got["chat.enableKnowledge"], "false")
	}
}

// A live watch is trusted with no expiry; once stopped, the expiry applies again.
func TestKiroSettingsWatch_ALiveWatchNeverExpires(t *testing.T) {
	saved := kiroSettingsExpiry
	kiroSettingsExpiry = 50 * time.Millisecond
	t.Cleanup(func() { kiroSettingsExpiry = saved })
	f := &kiroSettingsStore{}
	s, _ := watchedSettingsServer(t, f)
	stop := startSettingsWatch(t, s)
	readSettingsFrom(t, s, "")

	time.Sleep(3 * kiroSettingsExpiry)
	readSettingsFrom(t, s, "")
	watchedLists := f.listCount()
	stop()
	time.Sleep(3 * kiroSettingsExpiry)
	readSettingsFrom(t, s, "")

	if watchedLists != 1 {
		t.Errorf("settings list ran %d times past the expiry under a live watch, want 1", watchedLists)
	}
	if f.listCount() != 2 {
		t.Errorf("settings list ran %d times past the expiry after the watch stopped, want 2", f.listCount())
	}
}

// watchEngine counts settings_updated events; the watch publishes from its own goroutine.
type watchEngine struct {
	*fakeEngine
	mu        sync.Mutex
	announced int
}

func (e *watchEngine) Broadcast(_ context.Context, evt marotte.ServerEvent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if evt.Type == marotte.EventSettingsUpdated {
		e.announced++
	}
}

func (e *watchEngine) announcements() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.announced
}

// An edit made outside marotte (the TUI, an editor) announces the effective settings, so an open Settings page and
// an unstarted chat reread what it changed, the model and effort defaults included.
func TestKiroSettingsWatch_AnExternalEditAnnouncesTheSettings(t *testing.T) {
	f := &kiroSettingsStore{}
	s, files := watchedSettingsServer(t, f)
	eng := &watchEngine{fakeEngine: &fakeEngine{}}
	s.agent, s.configDir = eng, t.TempDir()
	writeSettingsFile(t, files.global, `{}`)
	startSettingsWatch(t, s)
	before := eng.announcements()

	f.put("chat.enableKnowledge", "false")
	saveAtomically(t, files.global, `{"chat.enableKnowledge":false}`)

	deadline := time.Now().Add(5 * time.Second)
	for eng.announcements() == before {
		if time.Now().After(deadline) {
			t.Fatal("no settings_updated 5 s after cli.json changed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	readUntil(t, s, "chat.enableKnowledge", "false")
}
