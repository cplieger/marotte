package composition

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/ownedfile"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/marotte/internal/workspace"
	"github.com/cplieger/toolbelt/v3"
)

// brokenManifestMsg is the engine's one line about a tools.json with a mistake at the start, brokenEditMsg the one while
// it is up, and engineDownMsg is marotte's about an engine that did not start: what an operator searches the log for.
const (
	brokenManifestMsg = "tools.list.unusable"
	brokenEditMsg     = "tools.list.edit_unusable"
	engineDownMsg     = "tools engine disabled: marotte is running without the tools subsystem"
)

// loggedAs answers the ERROR records whose message begins with msg.
func loggedAs(t *testing.T, logs *lockedBuffer, msg string) []map[string]any {
	t.Helper()
	var found []map[string]any
	dec := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for {
		var rec map[string]any
		if err := dec.Decode(&rec); err != nil {
			return found
		}
		if text, _ := rec["msg"].(string); rec["level"] == "ERROR" && strings.HasPrefix(text, msg) {
			found = append(found, rec)
		}
	}
}

// assertWaits checks that the engine is up, and that Engine answers want as the reason nothing changes until tools.json
// is repaired.
func assertWaits(t *testing.T, s *toolsSlot, want string) {
	t.Helper()
	if engine, down := s.live(); engine == nil {
		t.Errorf("the engine is down (%v), want it up and waiting for the repair", down)
	}
	engine, reason := s.Engine()
	if engine != nil || reason == nil || !strings.Contains(reason.Error(), want) ||
		!strings.Contains(reason.Error(), "No tool is installed, changed or removed until it is repaired") {
		t.Errorf("Engine() = (%v, %v), want none, with a reason saying %q and what waits", engine, reason, want)
	}
}

func assertUp(t *testing.T, s *toolsSlot, when string) {
	t.Helper()
	if engine, reason := s.Engine(); engine == nil {
		t.Errorf("Engine() %s = (nil, %v), want the engine", when, reason)
	}
}

// A mistake in tools.json is named by its place, on the page and in the log, never by what stands there, and the engine
// goes on by itself after the repair.
func TestWireToolsEngine_StartsOverABrokenManifestAndGoesOnAfterItsRepair(t *testing.T) {
	for name, tc := range map[string]struct{ doc, want string }{
		"another version": {
			doc:  `{"version":123456789,"tools":{}}`,
			want: fmt.Sprintf("unsupported manifest schema version, want %d", toolbelt.ManifestVersion),
		},
		"a tool that is no object": {doc: `{"version":2,"tools":{"ghp_123456789":"x"}}`, want: "at byte"},
	} {
		t.Run(name, func(t *testing.T) {
			configDir, toolsDir := fitTree(t)
			manifest := filepath.Join(configDir, toolsManifestName)
			writeConfig(t, manifest, tc.doc)
			logs := captureDefaultLogger(t)

			tools, err := wireToolsEngine(&Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}}, ownCatalog, testRuntime(t), nil)
			if err != nil {
				t.Fatalf("a tools.json with a mistake stopped the boot: %v", err)
			}
			t.Cleanup(tools.close)

			assertWaits(t, tools, tc.want)
			if _, reason := tools.Engine(); reason != nil && strings.Contains(reason.Error(), "123456789") {
				t.Errorf("Engine() reason = %v, want nothing of the file quoted", reason)
			}
			recs := loggedAs(t, logs, brokenManifestMsg)
			if len(recs) != 1 {
				t.Fatalf("ERROR records about the broken tools.json = %d, want 1; logs:\n%s", len(recs), logs)
			}
			if !strings.Contains(fmt.Sprint(recs[0]["reason"]), tc.want) {
				t.Errorf("the record = %v, want a reason saying %q", recs[0], tc.want)
			}
			if strings.Contains(logs.String(), "123456789") || strings.Contains(logs.String(), configDir) {
				t.Errorf("logs = %s, want neither the file's content nor the operator's path", logs)
			}
			if after, _ := os.ReadFile(manifest); string(after) != tc.doc {
				t.Errorf("tools.json after the start = %q, want %q untouched", after, tc.doc)
			}

			writeConfig(t, manifest, manifestOf(disabledRow("mine")))
			tools.tick(t.Context())
			assertUp(t, tools, "after the repair and a tick")
			if inv, ok := liveInventory(t, tools); !ok || len(inv.Tools) != 1 || inv.Tools[0].Name != "mine" {
				t.Errorf("Inventory after the repair = %+v, want the repaired file's one row", inv)
			}
		})
	}
}

func liveInventory(t *testing.T, s *toolsSlot) (*toolbelt.Inventory, bool) {
	t.Helper()
	engine, down := s.live()
	if engine == nil {
		t.Errorf("the engine is down: %v", down)
		return nil, false
	}
	inv, err := engine.Inventory()
	if err != nil {
		t.Errorf("Inventory: %v", err)
	}
	return inv, err == nil
}

func TestWireToolsEngineBootsOverAnUnreadableManifest(t *testing.T) {
	configDir, toolsDir := fitTree(t)
	if err := os.Mkdir(filepath.Join(configDir, "tools.json"), 0o750); err != nil {
		t.Fatal(err)
	}
	captureDefaultLogger(t)

	tools, err := wireToolsEngine(&Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}}, ownCatalog, testRuntime(t), nil)
	if err != nil {
		t.Fatalf("an unreadable tools.json stopped the boot: %v", err)
	}
	t.Cleanup(tools.close)

	if engine, reason := tools.Engine(); engine != nil || reason == nil ||
		!strings.Contains(reason.Error(), "tools.json cannot be read") {
		t.Errorf("Engine() over a directory at tools.json = (%v, %v), want down saying it cannot be read", engine, reason)
	}
}

func TestToolsSlot_StaysDownAfterClose(t *testing.T) {
	good := toolsSetup{manifest: manifestOf()}
	for name, setup := range map[string]toolsSetup{
		"up":      good,
		"waiting": {manifest: `{"version":1,"tools":{}}`},
		"down":    {manifest: good.manifest, prepare: unfitTools},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newOwnedFilesFixtureWith(t, setup)
			before := len(fx.enqueued())
			fx.tools.close()
			repairTools(t, fx.toolsDir)
			writeConfig(t, fx.manifest, `{"version":2,"tools":{"x":{"source":"manual","install":"true"}}}`)

			fx.tools.tick(t.Context())
			fx.tools.tick(t.Context())
			if _, err := fx.tools.Replace(t.Context(), []byte(manifestOf()), nil); err != nil {
				t.Errorf("Replace after Close = %v, want the file written", err)
			}

			if engine, reason := fx.tools.Engine(); engine != nil || !errors.Is(reason, errToolsClosed) {
				t.Errorf("Engine() after Close, two ticks and a save = (%v, %v), want (nil, %v)", engine, reason, errToolsClosed)
			}
			if got := fx.enqueued(); len(got) != before {
				t.Errorf("jobs queued = %v, want none after the %d before Close", got, before)
			}
		})
	}
}

// unfitTools plants a file where the tools folder has one of its own, which keeps the engine from starting, and
// repairTools takes it away.
func unfitTools(t *testing.T, _, toolsDir string) {
	t.Helper()
	if err := os.MkdirAll(toolsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, filepath.Join(toolsDir, "opt"), "no folder")
}

func repairTools(t *testing.T, toolsDir string) {
	t.Helper()
	opt := filepath.Join(toolsDir, "opt")
	if info, err := os.Lstat(opt); err == nil && !info.IsDir() {
		if err := os.Remove(opt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestToolsSlot_AMistakeWhileUpIsNamedAtOnceAndTheRepairIsApplied(t *testing.T) {
	fx := newOwnedFilesFixtureWith(t, installedTools())
	assertUp(t, fx.tools, "over a good tools.json")
	writeConfig(t, fx.manifest, `{"version":2,"tools":{"a":{"source":"ghp_s3cr3t","install":7}}}`)

	assertWaits(t, fx.tools, "at byte")
	for range 3 {
		fx.tools.tick(t.Context())
	}
	assertWaits(t, fx.tools, "at byte")
	if _, reason := fx.tools.Engine(); strings.Contains(fmt.Sprint(reason), "s3cr3t") || strings.Contains(fx.logs.String(), "s3cr3t") {
		t.Errorf("reason %v, logs %s; want nothing of the file quoted", reason, fx.logs)
	}
	if n := len(loggedAs(t, fx.logs, brokenEditMsg)); n != 1 {
		t.Errorf("ERROR records about the broken tools.json = %d, want 1; logs:\n%s", n, fx.logs)
	}
	if tools, ok := fx.tools.installedTools(); !ok || len(tools.Tools) != 2 {
		t.Errorf("installedTools() while it waits = (%+v, %v), want both tools of the last good file", tools, ok)
	}
	if got := fx.enqueued(); len(got) != 0 {
		t.Errorf("jobs while it waits = %v, want none", got)
	}

	writeConfig(t, fx.manifest, manifestOf(pinnedManualRow("a"), pinnedManualRow("b"), disabledRow("c")))
	fx.tools.tick(t.Context())

	assertUp(t, fx.tools, "after the repair")
	if got := fx.awaitEnqueued(t, 1); !slices.Equal(got, []string{toolbelt.JobKindReconcile}) {
		t.Errorf("jobs after the repair = %v, want one %q", got, toolbelt.JobKindReconcile)
	}
}

func TestToolsSlot_ARepairDuringTheStartIsTakenUp(t *testing.T) {
	configDir, toolsDir := fitTree(t)
	manifest := filepath.Join(configDir, toolsManifestName)
	writeConfig(t, manifest, `{"version":3,"tools":{}}`)
	captureDefaultLogger(t)
	builds := 0
	tools := newToolsSlot(manifest, func() (*toolbelt.Engine, error) {
		builds++
		engine, err := toolbelt.New(&toolbelt.Config{ConfigDir: configDir, ToolsDir: toolsDir})
		writeConfig(t, manifest, manifestOf(disabledRow("mine")))
		return engine, err
	})
	t.Cleanup(tools.close)

	if err := tools.start(); err != nil {
		t.Fatalf("start() with tools.json repaired meanwhile = %v, want no fatal boot", err)
	}
	tools.tick(t.Context())

	assertUp(t, tools, "after a tick")
	if inv, ok := liveInventory(t, tools); builds != 1 || !ok || len(inv.Tools) != 1 {
		t.Errorf("after a tick: %d builds, Inventory %+v; want 1 and the repaired file's row", builds, inv)
	}
}

// Each of these keeps the engine from starting, and a good change of tools.json after the repair starts it, by hand or
// through the editor.
func TestToolsSlot_StartsAfterEachThingThatKeptItDown(t *testing.T) {
	inPlaceOfManifest := func(plant func(t *testing.T, path string)) func(*testing.T, string, string) {
		return func(t *testing.T, configDir, _ string) {
			t.Helper()
			plant(t, filepath.Join(configDir, toolsManifestName))
		}
	}
	withheld := false
	real := classifyManifest
	classifyManifest = func(path string, o ownedfile.Options, accept func([]byte) error) (ownedfile.Read, []byte, fs.FileInfo, error) {
		if !withheld {
			return real(path, o, accept)
		}
		err := &fs.PathError{Op: "read", Path: path, Err: syscall.EIO}
		return ownedfile.Read{Kind: ownedfile.Unreadable, Key: "error"}, nil, nil, err
	}
	t.Cleanup(func() { classifyManifest = real })
	for name, tc := range map[string]struct {
		plant  func(t *testing.T, configDir, toolsDir string)
		repair func(t *testing.T, toolsDir, manifest string)
		// broken fails the build, for what a test cannot plant.
		broken error
		reason string
		logged string
	}{
		"a folder of the tools is a file": {
			plant:  unfitTools,
			repair: func(t *testing.T, toolsDir, _ string) { t.Helper(); repairTools(t, toolsDir) },
			reason: errToolsRootUnfit.Error(), logged: unfitRootMsg,
		},
		"a folder at tools.json": {
			plant: inPlaceOfManifest(func(t *testing.T, path string) {
				t.Helper()
				if err := os.Mkdir(path, 0o750); err != nil {
					t.Fatal(err)
				}
			}),
			repair: func(t *testing.T, _, manifest string) { t.Helper(); removeFile(t, manifest) },
			reason: "not a regular file", logged: engineDownMsg,
		},
		"a FIFO at tools.json": {
			plant:  inPlaceOfManifest(fifoAt),
			repair: func(t *testing.T, _, manifest string) { t.Helper(); removeFile(t, manifest) },
			reason: "not a regular file", logged: engineDownMsg,
		},
		"a tools.json the disk withholds": {
			plant:  func(*testing.T, string, string) { withheld = true },
			repair: func(*testing.T, string, string) { withheld = false },
			broken: errors.New("toolbelt: init manifest: input/output error"),
			reason: "tools.json cannot be read: read: input/output error", logged: engineDownMsg,
		},
	} {
		for _, byEditor := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, editor %v", name, byEditor), func(t *testing.T) {
				configDir, toolsDir := fitTree(t)
				manifest := filepath.Join(configDir, toolsManifestName)
				tc.plant(t, configDir, toolsDir)
				logs := captureDefaultLogger(t)
				failing := tc.broken
				slot := newToolsSlot(manifest, func() (*toolbelt.Engine, error) {
					if failing != nil {
						return nil, failing
					}
					return toolbelt.New(&toolbelt.Config{ConfigDir: configDir, ToolsDir: toolsDir})
				})
				t.Cleanup(slot.close)

				within(t, 5*time.Second, "start", func() {
					if err := slot.start(); err != nil {
						t.Errorf("start() = %v, want the boot to go on", err)
					}
				})
				if engine, reason := slot.Engine(); engine != nil || reason == nil || !strings.Contains(reason.Error(), tc.reason) {
					t.Errorf("Engine() = (%v, %v), want down saying %q", engine, reason, tc.reason)
				}
				if recs := loggedAs(t, logs, tc.logged); len(recs) != 1 {
					t.Errorf("ERROR records beginning %q = %v, want one", tc.logged, recs)
				}

				tc.repair(t, toolsDir, manifest)
				failing = nil
				if byEditor {
					if _, err := slot.Replace(t.Context(), []byte(manifestOf(disabledRow("mine"))), nil); err != nil {
						t.Fatalf("Replace = %v, want written", err)
					}
				} else {
					writeConfig(t, manifest, manifestOf(disabledRow("mine")))
					slot.tick(t.Context())
				}
				assertUp(t, slot, "after the repair and a change of tools.json")
			})
		}
	}
}

// Everything a save replaces was shown to the check first, also what was written while the save was under way.
func TestToolsSlotReplace_ChecksTheBytesItWouldReplace(t *testing.T) {
	stale := errors.New("stale")
	seenBy := func(seen *[]string, on func(n int) error) func([]byte) error {
		return func(current []byte) error {
			*seen = append(*seen, string(current))
			return on(len(*seen))
		}
	}
	for name, onDisk := range map[string]string{"a good file": manifestOf(disabledRow("x")), "a broken file": truncatedManifest} {
		t.Run(name, func(t *testing.T) {
			fx := newOwnedFilesFixture(t)
			writeConfig(t, fx.manifest, onDisk)
			var seen []string
			_, err := fx.tools.Replace(t.Context(), []byte(manifestOf()), seenBy(&seen, func(int) error { return stale }))
			if !errors.Is(err, stale) || !slices.Equal(seen, []string{onDisk}) {
				t.Errorf("Replace = %v, checked %q; want the check's refusal of %q", err, seen, onDisk)
			}
			assertBytes(t, fx.manifest, onDisk, "after the refused save")
		})
		t.Run(name+" written during the save", func(t *testing.T) {
			fx := newOwnedFilesFixture(t)
			before, _ := os.ReadFile(fx.manifest)
			var seen []string
			_, err := fx.tools.Replace(t.Context(), []byte(manifestOf()), seenBy(&seen, func(n int) error {
				if n == 1 {
					writeConfig(t, fx.manifest, onDisk)
					return nil
				}
				return stale
			}))
			if !errors.Is(err, stale) || !slices.Equal(seen, []string{string(before), onDisk}) {
				t.Errorf("Replace = %v, checked %q; want the check's refusal of what came between, %q", err, seen, onDisk)
			}
			assertBytes(t, fx.manifest, onDisk, "after the refused save")
		})
	}
}

func TestToolsSlot_AnUnusableToolsFolderIsBuiltOncePerAttempt(t *testing.T) {
	configDir, _ := fitTree(t)
	manifest := filepath.Join(configDir, "tools.json")
	doc := fmt.Sprintf(`{"version":%d,"tools":{}}`, toolbelt.ManifestVersion)
	if err := os.WriteFile(manifest, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	captureDefaultLogger(t)
	problem := checkToolsRoot("MAROTTE_TOOLS_DIR", "/tools:x").err
	builds := 0
	tools := newToolsSlot(manifest, func() (*toolbelt.Engine, error) {
		builds++
		return nil, problem
	})
	t.Cleanup(tools.close)

	if err := tools.start(); err != nil {
		t.Fatalf("start() = %v, want the boot to go on", err)
	}
	if builds != 1 {
		t.Errorf("start() built the engine %d times, want 1", builds)
	}
	tools.tick(t.Context())
	if builds != 1 {
		t.Errorf("a tick over the tools.json start read built the engine again: %d builds, want 1", builds)
	}
	if err := os.WriteFile(manifest, []byte(fmt.Sprintf(`{"version":%d,"tools":{"x":{"source":"manual","install":"true"}}}`,
		toolbelt.ManifestVersion)), 0o600); err != nil {
		t.Fatal(err)
	}
	tools.tick(t.Context())
	if builds != 2 {
		t.Errorf("start() and one tools.json write built the engine %d times, want 2", builds)
	}
}

// A tools folder the engine cannot use is a setting, so the boot goes on with the engine down,
// the Tools tab says why, and a tools.json save does not start it there.
func TestWireToolsEngine_StaysDownOverAnUnusableToolsFolder(t *testing.T) {
	configDir, toolsDir := fitTree(t)
	paths := resolveBootPaths(envSource(map[string]string{"KIRO_CONFIG_DIR": configDir, "MAROTTE_TOOLS_DIR": toolsDir + ":x"}))
	captureDefaultLogger(t)
	cfg := &Config{ConfigDir: configDir, Tools: paths.tools}

	tools, err := wireToolsEngine(cfg, ownCatalog, testRuntime(t), nil)
	if err != nil {
		t.Fatalf("an unusable tools folder stopped the boot: %v", err)
	}
	t.Cleanup(tools.close)
	if engine, reason := tools.Engine(); engine != nil || !errors.Is(reason, errToolsDirUnusable) {
		t.Fatalf("Engine() = (%v, %v), want down with the folder's reason", engine, reason)
	}
	doc := fmt.Sprintf(`{"version":%d,"tools":{}}`, toolbelt.ManifestVersion)
	if err := os.WriteFile(filepath.Join(configDir, "tools.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	tools.tick(t.Context())
	if engine, reason := tools.Engine(); engine != nil || !errors.Is(reason, errToolsDirUnusable) {
		t.Errorf("after a tools.json write Engine() = (%v, %v), want still down with the folder's reason", engine, reason)
	}
	if _, err := os.Stat(toolsDir + ":x"); err == nil {
		t.Errorf("the engine created %s, a folder it cannot use", toolsDir+":x")
	}
}

func TestToolsSnapshot_KeepsWhatTheProbeReportsInstalledAndEnabled(t *testing.T) {
	inv := &toolbelt.Inventory{
		Tools: []toolbelt.ToolInfo{
			{Name: "go", Source: "aqua:golang/go", InstalledVersion: "1.26.2", Installed: true, Commands: []string{"go", "gofmt"}},
			{Name: "black", Source: "pip:black", InstalledVersion: "24.1.0", Commands: []string{"black"}},
			{Name: "ripgrep", Source: "apt:ripgrep", InstalledVersion: "14.1.1-1", Installed: true, Disabled: true, Commands: []string{"rg"}},
			{Name: "libfoo", Source: "apt:libfoo", InstalledVersion: "2.0", Installed: true},
			{Name: "fd", Installed: true},
		},
		System: []toolbelt.SystemTool{{Name: "git", Installed: true}, {Name: "ssh"}, {Name: "jq", Installed: true}},
	}

	got := toolsSnapshot(inv)

	want := []steering.InstalledTool{
		{Commands: []string{"go", "gofmt"}},
		{Apt: true},
		{},
	}
	same := func(a, b steering.InstalledTool) bool {
		return slices.Equal(a.Commands, b.Commands) && a.Apt == b.Apt
	}
	if !slices.EqualFunc(got.Tools, want, same) {
		t.Errorf("toolsSnapshot rows = %+v, want %+v", got.Tools, want)
	}
	if want := []string{"git", "jq"}; !slices.Equal(got.System, want) {
		t.Errorf("toolsSnapshot system = %v, want the present ones %v", got.System, want)
	}
}

func TestToolsSlot_InstalledToolsAnswersOnlyWhileTheEngineIsUp(t *testing.T) {
	configDir, toolsDir := fitTree(t)
	manifest := filepath.Join(configDir, "tools.json")
	doc := fmt.Sprintf(`{"version":%d,"tools":{}}`, toolbelt.ManifestVersion)
	if err := os.WriteFile(manifest, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	captureDefaultLogger(t)

	down := newToolsSlot(manifest, func() (*toolbelt.Engine, error) {
		return nil, checkToolsRoot("MAROTTE_TOOLS_DIR", "/tools:x").err
	})
	t.Cleanup(down.close)
	if err := down.start(); err != nil {
		t.Fatal(err)
	}
	if tools, ok := down.installedTools(); ok || tools.Tools != nil || tools.System != nil {
		t.Errorf("installedTools() with the engine down = (%v, %t), want (empty, false)", tools, ok)
	}

	up := newToolsSlot(manifest, func() (*toolbelt.Engine, error) {
		return toolbelt.New(&toolbelt.Config{ConfigDir: configDir, ToolsDir: toolsDir})
	})
	t.Cleanup(up.close)
	if err := up.start(); err != nil {
		t.Fatal(err)
	}
	if tools, ok := up.installedTools(); !ok || len(tools.Tools) != 0 {
		t.Errorf("installedTools() with the engine up over an empty tools.json = (%v, %t), want (none, true)", tools, ok)
	}
}

// The boot regenerates environment.md once the engine is up, listing the commands of what its
// probe reports installed.
func TestWireToolsSteering_ListsTheEnginesInstalledTools(t *testing.T) {
	testhome.SetVar(t, "HOME", t.TempDir())
	configDir, toolsDir := fitTree(t)
	manifest := filepath.Join(configDir, toolsManifestName)
	doc := fmt.Sprintf(`{"version":%d,"tools":{"hello":{"source":"manual","install":"true","version":"1.0","pin":true}}}`,
		toolbelt.ManifestVersion)
	if err := os.WriteFile(manifest, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	state := `{"tools":{"hello":{"installed_version":"1.0","bins":["hello","hello-cli"]}}}`
	if err := os.WriteFile(filepath.Join(configDir, "tools-state.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(toolsDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	syscall.ForkLock.RLock()
	for _, bin := range []string{"hello", "hello-cli"} {
		if err := os.WriteFile(filepath.Join(toolsDir, "bin", bin), []byte("#!/bin/sh\necho 1.0\n"), 0o755); err != nil {
			syscall.ForkLock.RUnlock()
			t.Fatal(err)
		}
	}
	syscall.ForkLock.RUnlock()
	captureDefaultLogger(t)
	tools := newToolsSlot(manifest, func() (*toolbelt.Engine, error) {
		return toolbelt.New(&toolbelt.Config{ConfigDir: configDir, ToolsDir: toolsDir})
	})
	t.Cleanup(tools.close)
	if err := tools.start(); err != nil {
		t.Fatal(err)
	}

	wireToolsSteering(context.WithoutCancel(t.Context()), tools, steering.New(steering.Config{WorkDir: t.TempDir(), ConfigDir: configDir, ToolsDir: toolsDir}))

	path := workspace.KiroSteeringPath("environment.md")
	want := "## Installed tools\n\nCommands: hello, hello-cli\n\n"
	testsupport.Eventually(t, "environment.md to list the installed tool", func() bool {
		data, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(data), want)
	})
}

// within fails the test unless f returns inside d.
func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s has not returned after %v", what, d)
	}
}

// fifoAt replaces path with a FIFO no one writes to.
func fifoAt(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("Setup: mkfifo: %v", err)
	}
	// A writer end opened and closed releases a read the slot may have left blocked on the FIFO.
	t.Cleanup(func() {
		if f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
	})
}

func TestToolsSlot_AFIFOAtToolsJSONNeverBlocks(t *testing.T) {
	fx := newOwnedFilesFixture(t)
	fifoAt(t, fx.manifest)

	for range 2 {
		within(t, time.Second, "a tick over a FIFO", func() { fx.tools.tick(t.Context()) })
	}
	within(t, time.Second, "Engine() over a FIFO", func() { assertWaits(t, fx.tools, "not a regular file") })
	if n := len(loggedAs(t, fx.logs, engineDownMsg)); n != 0 {
		t.Errorf("records of an engine that is down = %d, want none", n)
	}
	if got := fx.enqueued(); len(got) != 0 {
		t.Errorf("jobs queued = %v, want none", got)
	}
}

// countedSlot is a started tools slot over a fresh config dir whose build counts its calls: it
// fails with fail when that is set and runs toolbelt.New otherwise.
type countedSlot struct {
	fail     error
	slot     *toolsSlot
	logs     *lockedBuffer
	manifest string
	builds   int
}

func newCountedSlot(t *testing.T, doc string, fail error) *countedSlot {
	t.Helper()
	configDir, toolsDir := fitTree(t)
	c := &countedSlot{manifest: filepath.Join(configDir, toolsManifestName), fail: fail}
	writeConfig(t, c.manifest, doc)
	c.logs = captureDefaultLogger(t)
	c.slot = newToolsSlot(c.manifest, func() (*toolbelt.Engine, error) {
		c.builds++
		if c.fail != nil {
			return nil, c.fail
		}
		return toolbelt.New(&toolbelt.Config{ConfigDir: configDir, ToolsDir: toolsDir})
	})
	t.Cleanup(c.slot.close)
	if err := c.slot.start(); err != nil {
		t.Fatalf("Setup: start: %v", err)
	}
	return c
}

func (c *countedSlot) broken(t *testing.T) int {
	t.Helper()
	return len(loggedAs(t, c.logs, brokenManifestMsg))
}

func (c *countedSlot) remove(t *testing.T) {
	t.Helper()
	if err := os.Remove(c.manifest); err != nil {
		t.Fatal(err)
	}
}

func TestToolsSlotTick_ActsOnceOnEachChange(t *testing.T) {
	unfit := fmt.Errorf("toolbelt: %w", toolbelt.ErrRootIntegrity)
	invalid, otherInvalid := `{"version":3,"tools":{}}`, `{"version":4,"tools":{}}`
	t.Run("an invalid file from the start", func(t *testing.T) {
		c := newCountedSlot(t, invalid, nil)
		for _, doc := range []string{invalid, otherInvalid} {
			writeConfig(t, c.manifest, doc)
			c.slot.tick(t.Context())
			c.slot.tick(t.Context())
			if c.builds != 1 || c.broken(t) != 1 {
				t.Errorf("after two ticks over %s: %d builds, %d records; want 1 and 1", doc, c.builds, c.broken(t))
			}
			assertWaits(t, c.slot, "unsupported manifest schema version")
		}
		writeConfig(t, c.manifest, manifestOf())
		c.slot.tick(t.Context())
		assertUp(t, c.slot, "after a valid edit and a tick")
		if c.builds != 1 {
			t.Errorf("builds after the repair = %d, want still 1", c.builds)
		}
	})
	t.Run("an unfit root", func(t *testing.T) {
		c := newCountedSlot(t, manifestOf(), unfit)
		c.slot.tick(t.Context())
		c.slot.tick(t.Context())
		if c.builds != 1 {
			t.Errorf("builds after start and two unchanged ticks = %d, want 1", c.builds)
		}
		writeConfig(t, c.manifest, manifestOf(disabledRow("x")))
		c.slot.tick(t.Context())
		if c.builds != 2 {
			t.Errorf("builds after an edit and a tick = %d, want 2", c.builds)
		}
	})
	t.Run("an invalid file, moved away and put back repaired", func(t *testing.T) {
		c := newCountedSlot(t, invalid, nil)
		c.remove(t)
		c.slot.tick(t.Context())
		if !absent(c.manifest) {
			t.Error("tools.json was written after one tick over an absence, want it still absent")
		}
		assertWaits(t, c.slot, "unsupported manifest schema version")
		doc := manifestOf(disabledRow("mine"))
		writeConfig(t, c.manifest, doc)
		c.slot.tick(t.Context())
		assertBytes(t, c.manifest, doc, "after the person's manifest and a tick")
		assertUp(t, c.slot, "after the person's manifest and a tick")
	})
	t.Run("an invalid file, absent for two ticks", func(t *testing.T) {
		c := newCountedSlot(t, invalid, nil)
		// The lock file of the last save tells a tools.json that somebody removed from a folder that is gone.
		writeConfig(t, c.manifest+".lock", "")
		c.remove(t)
		c.slot.tick(t.Context())
		c.slot.tick(t.Context())
		got, err := os.ReadFile(c.manifest)
		if m, perr := toolbelt.ParseManifest(got); err != nil || perr != nil || len(m.Tools) != 0 {
			t.Errorf("tools.json after two ticks over an absence = %q (%v, %v), want the empty seed", got, err, perr)
		}
		assertUp(t, c.slot, "over the seed")
	})
	t.Run("absent under an unfit root", func(t *testing.T) {
		c := newCountedSlot(t, manifestOf(), unfit)
		c.remove(t)
		c.slot.tick(t.Context())
		if c.builds != 1 {
			t.Errorf("builds after one tick over an absence = %d, want 1", c.builds)
		}
	})
	t.Run("a save ends a hold from before it", func(t *testing.T) {
		c := newCountedSlot(t, manifestOf(), unfit)
		c.builds = 0
		c.remove(t)
		c.slot.tick(t.Context())
		if _, err := c.slot.Replace(t.Context(), []byte(manifestOf(disabledRow("x"))), nil); err != nil {
			t.Fatalf("Replace = %v, want written", err)
		}
		if engine, _ := c.slot.Engine(); c.builds != 1 || engine != nil {
			t.Fatalf("after Replace: %d builds, engine up %v; want 1 and still down", c.builds, engine != nil)
		}
		c.remove(t)
		c.slot.tick(t.Context())
		if c.builds != 1 {
			t.Errorf("builds after one tick over the absence that followed the save = %d, want 1 (a hold from before the save counted)", c.builds)
		}
	})
}

// pinnedManualRow is a manual row the fixture's state reports installed at 1.0.
func pinnedManualRow(name string) string {
	return fmt.Sprintf(`%q:{"source":"manual","install":"true","version":"1.0","pin":true}`, name)
}

// installedToolsSeed lists a alone.
func installedToolsSeed() *toolbelt.Manifest {
	return &toolbelt.Manifest{Version: toolbelt.ManifestVersion, Tools: map[string]toolbelt.Tool{
		"a": {Source: toolbelt.SourceManual, Install: "true", Version: "1.0", Pin: true},
	}}
}

// installedTools is an engine up over tools.json holding rows a and b, both installed, with a
// seed listing a alone.
func installedTools() toolsSetup {
	return toolsSetup{
		manifest: manifestOf(pinnedManualRow("a"), pinnedManualRow("b")),
		config:   func(c *toolbelt.Config) { c.Seed = installedToolsSeed() },
		prepare: func(t *testing.T, configDir, toolsDir string) {
			t.Helper()
			state := `{"tools":{"a":{"installed_version":"1.0","bins":["a"]},"b":{"installed_version":"1.0","bins":["b"]}}}`
			writeConfig(t, filepath.Join(configDir, "tools-state.json"), state)
			if err := os.MkdirAll(filepath.Join(toolsDir, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			syscall.ForkLock.RLock()
			defer syscall.ForkLock.RUnlock()
			for _, bin := range []string{"a", "b"} {
				if err := os.WriteFile(filepath.Join(toolsDir, "bin", bin), []byte("#!/bin/sh\necho 1.0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		},
	}
}

// seedAsNewWritesIt is tools.json as toolbelt.New writes installedToolsSeed on a fresh config dir.
func seedAsNewWritesIt(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	engine, err := toolbelt.New(&toolbelt.Config{ConfigDir: dir, ToolsDir: filepath.Join(dir, "tools"), Seed: installedToolsSeed()})
	if err != nil {
		t.Fatalf("Setup: a second engine for the seed: %v", err)
	}
	stopEngine(t, engine)
	data, err := os.ReadFile(filepath.Join(dir, toolsManifestName))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestToolsSlotTick_ARemovalWhileUpIsSeededAtTheSecondTick(t *testing.T) {
	remove := func(t *testing.T, fx *ownedFilesFixture) {
		t.Helper()
		if err := os.Remove(fx.manifest); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("removed", func(t *testing.T) {
		fx := newOwnedFilesFixtureWith(t, installedTools())
		seed := seedAsNewWritesIt(t)
		remove(t, fx)
		fx.tools.tick(t.Context())
		if _, err := os.Stat(fx.manifest); !os.IsNotExist(err) || len(fx.enqueued()) != 0 {
			t.Errorf("after one tick: stat %v, jobs %v; want still absent and none", err, fx.enqueued())
		}
		fx.tools.tick(t.Context())
		if got, _ := os.ReadFile(fx.manifest); !bytes.Equal(got, seed) {
			t.Errorf("tools.json after two ticks = %q, want the seed as New writes it %q", got, seed)
		}
		if got := fx.awaitEnqueued(t, 1); !slices.Equal(got, []string{toolbelt.JobKindReconcile}) {
			t.Errorf("jobs after two ticks = %v, want one %q", got, toolbelt.JobKindReconcile)
		}
		fx.tools.tick(t.Context())
		if got := fx.enqueued(); len(got) != 1 {
			t.Errorf("jobs after a third tick = %v, want still one", got)
		}
	})
	t.Run("removed, then the person's manifest", func(t *testing.T) {
		fx := newOwnedFilesFixtureWith(t, installedTools())
		remove(t, fx)
		fx.tools.tick(t.Context())
		doc := manifestOf(pinnedManualRow("a"), disabledRow("mine"))
		writeConfig(t, fx.manifest, doc)
		fx.tools.tick(t.Context())
		if got, _ := os.ReadFile(fx.manifest); string(got) != doc {
			t.Errorf("tools.json = %q, want the person's %q byte for byte", got, doc)
		}
		if got := fx.awaitEnqueued(t, 1); !slices.Equal(got, []string{toolbelt.JobKindReconcile}) {
			t.Errorf("jobs = %v, want one %q", got, toolbelt.JobKindReconcile)
		}
	})
	t.Run("a save ends a hold from before it", func(t *testing.T) {
		fx := newOwnedFilesFixtureWith(t, installedTools())
		remove(t, fx)
		fx.tools.tick(t.Context())
		if _, err := fx.tools.Replace(t.Context(), []byte(manifestOf(pinnedManualRow("a"), pinnedManualRow("b"), disabledRow("x"))), nil); err != nil {
			t.Fatalf("Replace = %v, want written", err)
		}
		if got := fx.enqueued(); len(got) != 1 {
			t.Fatalf("Setup: jobs after the save = %v, want its one reconcile", got)
		}
		remove(t, fx)
		fx.tools.tick(t.Context())
		if _, err := os.Stat(fx.manifest); !os.IsNotExist(err) || len(fx.enqueued()) != 1 {
			t.Errorf("after one tick over the removal that followed the save: stat %v, jobs %v; want still absent and no new job", err, fx.enqueued())
		}
	})
	t.Run("an Add inside the hold", func(t *testing.T) {
		fx := newOwnedFilesFixtureWith(t, installedTools())
		remove(t, fx)
		fx.tools.tick(t.Context())
		engine, reason := fx.tools.Engine()
		if engine == nil {
			t.Fatalf("Setup: Engine() = (nil, %v)", reason)
		}
		if _, err := engine.Add(t.Context(), &toolbelt.AddRequest{Name: "c", Source: toolbelt.SourceManual, Install: "true", Disabled: true}); err != nil {
			t.Fatalf("Add inside the hold = %v", err)
		}
		fx.tools.tick(t.Context())
		got, _ := os.ReadFile(fx.manifest)
		m, err := toolbelt.ParseManifest(got)
		if err != nil || !slices.Equal(slices.Sorted(maps.Keys(m.Tools)), []string{"a", "b", "c"}) {
			t.Errorf("tools.json after an Add inside the hold and a tick = %q (%v), want rows a, b and c", got, err)
		}
		if got := fx.enqueued(); len(got) != 0 {
			t.Errorf("jobs = %v, want none (nothing was seeded)", got)
		}
	})
}

// stopEngine shuts engine down and fails t if its cleanup did not finish.
func stopEngine(t *testing.T, engine *toolbelt.Engine) {
	t.Helper()
	if err := engine.Shutdown(context.Background()); err != nil {
		t.Errorf("engine Shutdown: %v", err)
	}
}

func TestToolsSlotReplace_ARefusedSaveSaysWhyWithoutQuotingIt(t *testing.T) {
	for name, tc := range map[string]struct{ doc, want string }{
		"a misspelled member": {
			doc:  `{"version":2,"tools":{"mine":{"source":"manual","install":"true","unknown_s3cr3t":true}}}`,
			want: "unknown field at byte 65",
		},
		"a probe that is a path": {
			doc:  `{"version":2,"tools":{"mine":{"source":"manual","install":"true","probe":"/bin/s3cr3t"}}}`,
			want: "tools.mine.probe: probe must be one bin name, not a path",
		},
	} {
		t.Run(name, func(t *testing.T) {
			for state, setup := range map[string]toolsSetup{
				"up": {manifest: manifestOf()}, "waiting": {manifest: `{"version":1,"tools":{}}`}, "down": {prepare: unfitTools},
			} {
				fx := newOwnedFilesFixtureWith(t, setup)
				_, err := fx.tools.Replace(t.Context(), []byte(tc.doc), nil)
				if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "s3cr3t") {
					t.Errorf("Replace with the engine %s = %v, want a refusal saying %q, quoting nothing", state, err, tc.want)
				}
			}
		})
	}
}

// ownCatalog is the address of a marotte in which nobody set one.
func ownCatalog() string { return "" }

func TestSettledRuntime_ANewCatalogAddressReachesTheRunningEngine(t *testing.T) {
	testhome.SetVar(t, "HOME", t.TempDir())
	configDir, toolsDir := fitTree(t)
	captureDefaultLogger(t)
	const saved = "https://catalog.invalid/c.json"
	address := ""
	h := testRuntime(t)
	tools, err := wireToolsEngine(&Config{ConfigDir: configDir, Tools: toolsRoot{dir: toolsDir}}, func() string { return address }, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tools.close)
	engine, err := tools.live()
	if err != nil {
		t.Fatal(err)
	}
	fetches := func() int {
		active, waiting, recent := engine.Jobs()
		n := 0
		for _, j := range append(append(waiting, recent...), active) {
			if j != nil && j.Kind == toolbelt.JobKindCatalogRefresh {
				n++
			}
		}
		return n
	}
	told := settledRuntime{Runtime: h, tools: tools}
	atStart := fetches()

	address = saved
	told.SettingsWritten(t.Context(), []string{settings.KeyBrowseRoots})
	if got := engine.CatalogInfo().URL; got != defaultCatalogURL || fetches() != atStart {
		t.Errorf("another setting moved the catalog to %q, %d fetches", got, fetches())
	}
	told.SettingsWritten(t.Context(), []string{settings.KeyToolCatalogURL})
	if got := engine.CatalogInfo().URL; got != saved || fetches() != atStart+1 {
		t.Errorf("after the save the engine asks %q with %d fetches, want %q with %d", got, fetches(), saved, atStart+1)
	}

	tools.close()
	told.SettingsWritten(t.Context(), []string{settings.KeyToolCatalogURL}) // a closed slot has no engine to tell
}
