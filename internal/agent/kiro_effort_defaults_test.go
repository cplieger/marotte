package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/marotte"
)

// fakeKiroSettings stands in for `kiro-cli settings --global <key> <json>` over one file, recording each call.
type fakeKiroSettings struct {
	path  string
	calls [][]string
	mu    sync.Mutex
}

func (f *fakeKiroSettings) Run(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(args))
	if f.path == "" || len(args) != 4 || args[0] != "settings" || args[1] != "--global" {
		return nil, errors.New("fake kiro-cli: unsupported call")
	}
	doc := map[string]json.RawMessage{}
	if data, err := os.ReadFile(f.path); err == nil && json.Unmarshal(data, &doc) != nil {
		return nil, errors.New("fake kiro-cli: unreadable settings file")
	}
	doc[args[2]] = json.RawMessage(args[3])
	body, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return nil, replaceFile(f.path, body)
}

func (f *fakeKiroSettings) recorded() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// replaceFile publishes body by rename, as kiro-cli does, so a cached reader sees a new inode.
func replaceFile(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// fixtureKiroSettings is the kiro-cli global settings file a test runtime reads and writes, inside its config dir
// so parallel tests never share one or read the host's.
func fixtureKiroSettings(configDir string) string {
	if configDir == "" {
		return ""
	}
	return filepath.Join(configDir, "kiro-cli.json")
}

// kiroSettingsInConfigDir points the runtime's chat.modelDefaults reader and writer at fixtureKiroSettings. It runs
// after every other option, so it sees the config dir WithConfigDir set.
func kiroSettingsInConfigDir() Option {
	return func(h *Runtime) {
		path := fixtureKiroSettings(h.lifecycle.configDir)
		h.lifecycle.kiroModelDefaults.global = newCachedField[json.RawMessage](path, kiroModelDefaultsKey, nil)
		h.lifecycle.effortDefaults = &effortDefaultsWriter{
			run:  &fakeKiroSettings{path: path},
			path: func() string { return "/fake/kiro-cli" },
		}
	}
}

func fakeKiroSettingsOf(t *testing.T, h *Runtime) *fakeKiroSettings {
	t.Helper()
	f, ok := h.lifecycle.effortDefaults.run.(*fakeKiroSettings)
	if !ok {
		t.Fatalf("effort writer runs %T, want *fakeKiroSettings", h.lifecycle.effortDefaults.run)
	}
	return f
}

// writeEffortSeed saves seed as kiro-cli's chat.modelDefaults in dir's fixture settings file.
func writeEffortSeed(t *testing.T, dir string, seed map[string]string) {
	t.Helper()
	defaults := map[string]any{}
	for model, level := range seed {
		defaults[model] = map[string]any{"output_config": map[string]string{"effort": level}}
	}
	body, err := json.Marshal(map[string]any{kiroModelDefaultsKey: defaults})
	if err != nil {
		t.Fatalf("marshal the seed map: %v", err)
	}
	if err := replaceFile(fixtureKiroSettings(dir), body); err != nil {
		t.Fatalf("write the kiro-cli settings: %v", err)
	}
}

func TestModelDefaultsEffort(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		// all is efforts()'s answer when it is more than model's own level.
		all               map[string]string
		workspace, global string
		model, want       string
		untrusted         bool
	}{
		"an untrusted engine reads the global map alone": {
			workspace: `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"low"}}}}`,
			global:    `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"high"}}}}`, model: "m1", want: "high",
			untrusted: true,
		},
		"the global file answers": {
			global: `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"high"}}}}`, model: "m1", want: "high",
		},
		"a workspace map replaces the global one whole": {
			workspace: `{"chat.modelDefaults":{"m2":{"output_config":{"effort":"low"}}}}`,
			global:    `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"high"}}}}`, model: "m1", want: "",
			all: map[string]string{"m2": "low"},
		},
		"the workspace map answers its own models": {
			workspace: `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"low"}}}}`,
			global:    `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"high"}}}}`, model: "m1", want: "low",
		},
		"a workspace file without the key leaves the global one": {
			workspace: `{"chat.defaultModel":"m2"}`,
			global:    `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"high"}}}}`, model: "m1", want: "high",
		},
		"a workspace value that is no object means no defaults": {
			workspace: `{"chat.modelDefaults":"none"}`,
			global:    `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"high"}}}}`, model: "m1", want: "",
		},
		"output_config wins over reasoning": {
			global: `{"chat.modelDefaults":{"m1":{"reasoning":{"effort":"low"},"output_config":{"effort":"max"}}}}`,
			model:  "m1", want: "max",
		},
		"reasoning alone answers": {
			global: `{"chat.modelDefaults":{"m1":{"reasoning":{"effort":"medium"}}}}`, model: "m1", want: "medium",
		},
		"an invalid level answers nothing": {
			global: `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"TURBO"}}}}`, model: "m1", want: "",
		},
		"an entry that is no object answers nothing": {
			global: `{"chat.modelDefaults":{"m1":"high"}}`, model: "m1", want: "",
		},
		"an empty model answers nothing": {
			global: `{"chat.modelDefaults":{"":{"output_config":{"effort":"high"}}}}`, model: "", want: "",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			work, home := t.TempDir(), t.TempDir()
			global := filepath.Join(home, "cli.json")
			if tc.workspace != "" {
				writeKiroCLISettings(t, filepath.Join(work, filepath.FromSlash(workspaceKiroSettingsFile)), tc.workspace)
			}
			if tc.global != "" {
				writeKiroCLISettings(t, global, tc.global)
			}
			f := newModelDefaultsFields(work)
			f.global = newCachedField[json.RawMessage](global, kiroModelDefaultsKey, nil)
			f.untrusted = func() bool { return tc.untrusted }

			if got := f.effortFor(tc.model); got != tc.want {
				t.Errorf("effortFor(%q) = %q, want %q", tc.model, got, tc.want)
			}
			wantAll := map[string]string{}
			if tc.want != "" {
				wantAll[tc.model] = tc.want
			}
			if tc.all != nil {
				wantAll = tc.all
			}
			if got := f.efforts(); !maps.Equal(got, wantAll) {
				t.Errorf("efforts() = %v, want %v", got, wantAll)
			}
		})
	}
}

func TestMergeEffortDefault(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		global      string
		pick        effortPick
		path        string
		wantEntry   string
		wantChanged bool
	}{
		"sets the leaf and keeps every other key": {
			global:      `{"m1":{"thinking":{"type":"adaptive"},"x":1},"m2":{"reasoning":{"effort":"low"}}}`,
			pick:        effortPick{model: "m1", level: "high"},
			path:        "output_config",
			wantEntry:   `{"output_config":{"effort":"high"},"thinking":{"type":"adaptive"},"x":1}`,
			wantChanged: true,
		},
		"moves the level off the other path and prunes its emptied parent": {
			global:      `{"m1":{"reasoning":{"effort":"low"}}}`,
			pick:        effortPick{model: "m1", level: "high"},
			path:        "output_config",
			wantEntry:   `{"output_config":{"effort":"high"}}`,
			wantChanged: true,
		},
		"keeps the other path's other keys": {
			global:      `{"m1":{"reasoning":{"effort":"low","budget":2}}}`,
			pick:        effortPick{model: "m1", level: "high"},
			path:        "output_config",
			wantEntry:   `{"output_config":{"effort":"high"},"reasoning":{"budget":2}}`,
			wantChanged: true,
		},
		"xhigh over a saved disabled turns thinking adaptive": {
			global:      `{"m1":{"thinking":{"type":"disabled"}}}`,
			pick:        effortPick{model: "m1", level: "xhigh", toggleable: true},
			path:        "output_config",
			wantEntry:   `{"output_config":{"effort":"xhigh"},"thinking":{"type":"adaptive"}}`,
			wantChanged: true,
		},
		"max on an unsaved default-off model turns thinking adaptive": {
			global:      `{}`,
			pick:        effortPick{model: "m1", level: "max", toggleable: true, defaultOff: true},
			path:        "output_config",
			wantEntry:   `{"output_config":{"effort":"max"},"thinking":{"type":"adaptive"}}`,
			wantChanged: true,
		},
		"a non-toggleable model gains no thinking key": {
			global:      `{}`,
			pick:        effortPick{model: "m1", level: "max", defaultOff: true},
			path:        "reasoning",
			wantEntry:   `{"reasoning":{"effort":"max"}}`,
			wantChanged: true,
		},
		"a lower level leaves a saved disabled alone": {
			global:      `{"m1":{"thinking":{"type":"disabled"}}}`,
			pick:        effortPick{model: "m1", level: "high", toggleable: true},
			path:        "output_config",
			wantEntry:   `{"output_config":{"effort":"high"},"thinking":{"type":"disabled"}}`,
			wantChanged: true,
		},
		"the saved level is no change": {
			global:    `{"m1":{"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}}`,
			pick:      effortPick{model: "m1", level: "high"},
			path:      "output_config",
			wantEntry: `{"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var global map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.global), &global); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			before := maps.Clone(global)
			got, changed := mergeEffortDefault(global, &tc.pick, tc.path)
			if changed != tc.wantChanged {
				t.Errorf("changed = %v, want %v", changed, tc.wantChanged)
			}
			if !sameJSON(got[tc.pick.model], json.RawMessage(tc.wantEntry)) {
				t.Errorf("entry = %s, want %s", got[tc.pick.model], tc.wantEntry)
			}
			for model, entry := range before {
				if model != tc.pick.model && !sameJSON(got[model], entry) {
					t.Errorf("model %s's entry = %s, want it kept as %s", model, got[model], entry)
				}
			}
			if !maps.EqualFunc(global, before, func(a, b json.RawMessage) bool { return string(a) == string(b) }) {
				t.Errorf("the input map was modified: %v", global)
			}
		})
	}
}

// rememberFixture is a hub whose catalog lists m1 with an output_config schema path and two tiers, whose kiro-cli
// global file holds another model's default, and whose workspace file pins its own map.
func rememberFixture(t *testing.T) (h *Runtime, configDir, workspaceFile string) {
	t.Helper()
	configDir, work := t.TempDir(), t.TempDir()
	workspaceFile = filepath.Join(work, filepath.FromSlash(workspaceKiroSettingsFile))
	writeKiroCLISettings(t, workspaceFile, `{"chat.modelDefaults":{"m1":{"output_config":{"effort":"low"}}}}`)
	writeKiroCLISettings(t, fixtureKiroSettings(configDir),
		`{"chat.defaultModel":"m2","chat.modelDefaults":{"m2":{"reasoning":{"effort":"low"}}}}`)
	h, _, _ = newTestHubIn(t, work, WithConfigDir(configDir))
	t.Cleanup(func() { shutdownHub(t, h) })
	h.coord.catalog.SetModels([]marotte.SessionModel{
		catalogModel(t, "m1", `{"kiro":{"effortSchemaPath":"output_config","effortLevels":["low","high"]}}`),
		catalogModel(t, "m3", `{"kiro":{"effortLevels":["low","high"]}}`),
	})
	return h, configDir, workspaceFile
}

func countSettingsUpdated(h *Runtime, since uint64) int {
	n := 0
	for _, typ := range broadcastTypes(h, since) {
		if typ == marotte.EventSettingsUpdated {
			n++
		}
	}
	return n
}

func TestRememberEffort_WritesKiroCLIModelDefaults(t *testing.T) {
	t.Parallel()
	h, configDir, workspaceFile := rememberFixture(t)
	fake := fakeKiroSettingsOf(t, h)
	workspaceBefore, err := os.ReadFile(workspaceFile)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	since := h.bus.fanout.Position(sse.All()).Head
	h.coord.RememberEffort(t.Context(), "c1", "m1", "high")

	calls := fake.recorded()
	if len(calls) != 1 {
		t.Fatalf("kiro-cli calls = %q, want one settings write", calls)
	}
	if got := calls[0][:3]; !slices.Equal(got, []string{"settings", "--global", kiroModelDefaultsKey}) {
		t.Errorf("kiro-cli args = %q, want settings --global %s <json>", calls[0], kiroModelDefaultsKey)
	}
	want := `{"m1":{"output_config":{"effort":"high"}},"m2":{"reasoning":{"effort":"low"}}}`
	if !sameJSON(json.RawMessage(calls[0][3]), json.RawMessage(want)) {
		t.Errorf("written map = %s, want %s: the global file's other models kept, the catalog's path used", calls[0][3], want)
	}
	if n := countSettingsUpdated(h, since); n != 1 {
		t.Errorf("settings_updated after a saved pick = %d, want 1", n)
	}
	if after, _ := os.ReadFile(workspaceFile); string(after) != string(workspaceBefore) {
		t.Errorf("the workspace file changed to %s; a pick writes only the global file", after)
	}
	if data, err := os.ReadFile(filepath.Join(configDir, "config.json")); err == nil && strings.Contains(string(data), "effort") {
		t.Errorf("config.json = %s, want no effort memory of marotte's own", data)
	}

	since = h.bus.fanout.Position(sse.All()).Head
	h.coord.RememberEffort(t.Context(), "c1", "m1", "high")
	if got := len(fake.recorded()); got != 1 {
		t.Errorf("kiro-cli calls after repeating the saved level = %d, want still 1", got)
	}
	if n := countSettingsUpdated(h, since); n != 0 {
		t.Errorf("settings_updated after repeating the saved level = %d, want 0", n)
	}
}

func TestRememberEffort_SkipsWhatKiroCLIWouldNotSave(t *testing.T) {
	t.Parallel()
	t.Run("a tier the listed model lacks", func(t *testing.T) {
		t.Parallel()
		h, _, _ := rememberFixture(t)
		h.coord.RememberEffort(t.Context(), "c1", "m1", "max")
		if calls := fakeKiroSettingsOf(t, h).recorded(); len(calls) != 0 {
			t.Errorf("kiro-cli calls = %q, want none", calls)
		}
	})
	t.Run("an empty model", func(t *testing.T) {
		t.Parallel()
		h, _, _ := rememberFixture(t)
		h.coord.RememberEffort(t.Context(), "c1", "", "high")
		if calls := fakeKiroSettingsOf(t, h).recorded(); len(calls) != 0 {
			t.Errorf("kiro-cli calls = %q, want none", calls)
		}
	})
	t.Run("a model with no schema path and no saved leaf", func(t *testing.T) {
		t.Parallel()
		h, _, _ := rememberFixture(t)
		h.coord.RememberEffort(t.Context(), "c1", "m3", "high")
		if calls := fakeKiroSettingsOf(t, h).recorded(); len(calls) != 0 {
			t.Errorf("kiro-cli calls = %q, want none: kiro-cli applies such a level to the session only", calls)
		}
	})
	// A whole-key write built from a map it could not read would erase the other models' saved levels.
	for name, global := range map[string]string{
		"an unparseable global file":     `{"chat.modelDefaults":`,
		"a global key that is no object": `{"chat.modelDefaults":["m2"]}`,
		"a global key that is null":      `{"chat.modelDefaults":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, configDir, _ := rememberFixture(t)
			writeKiroCLISettings(t, fixtureKiroSettings(configDir), global)
			h.coord.RememberEffort(t.Context(), "c1", "m1", "high")
			if calls := fakeKiroSettingsOf(t, h).recorded(); len(calls) != 0 {
				t.Errorf("kiro-cli calls = %q, want none over an unread map", calls)
			}
		})
	}
	// A FIFO at cli.json is refused by the bounded read instead of blocking the writer's lock with no reader.
	t.Run("a FIFO at the global file", func(t *testing.T) {
		t.Parallel()
		h, configDir, _ := rememberFixture(t)
		path := fixtureKiroSettings(configDir)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
		done := make(chan struct{})
		go func() {
			h.coord.RememberEffort(t.Context(), "c1", "m1", "high")
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("RememberEffort still blocked on a FIFO after 5 s")
		}
		if calls := fakeKiroSettingsOf(t, h).recorded(); len(calls) != 0 {
			t.Errorf("kiro-cli calls = %q, want none over an unread map", calls)
		}
	})
	t.Run("no kiro-cli installed", func(t *testing.T) {
		t.Parallel()
		h, _, _ := rememberFixture(t)
		fake := fakeKiroSettingsOf(t, h)
		w := &effortDefaultsWriter{run: fake, path: func() string { return "" }}
		pick := &effortPick{model: "m1", level: "high", schemaPath: "output_config"}
		// A valid pick with no kiro-cli to save it is a failed save, which tells the chat's user.
		if got := w.remember(t.Context(), h.lifecycle.kiroModelDefaults, pick); got != effortSaveFailed {
			t.Errorf("remember with no kiro-cli path = %v, want effortSaveFailed", got)
		}
		if calls := fake.recorded(); len(calls) != 0 {
			t.Errorf("kiro-cli calls = %q, want none", calls)
		}
	})
}
