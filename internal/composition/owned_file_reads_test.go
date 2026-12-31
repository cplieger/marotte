package composition

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/ownedfile"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/toolbelt/v3"
)

// truncatedManifest is what the unparseable cells write.
const truncatedManifest = `{"version":`

// logCount counts the JSON log records at level whose message starts with prefix.
func logCount(t *testing.T, logs *lockedBuffer, level, prefix string) int {
	t.Helper()
	n := 0
	dec := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for {
		var rec struct {
			Msg   string `json:"msg"`
			Level string `json:"level"`
		}
		if err := dec.Decode(&rec); err != nil {
			return n
		}
		if rec.Level == level && strings.HasPrefix(rec.Msg, prefix) {
			n++
		}
	}
}

func removeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// renameAway moves path aside as an editor's rename-away save does before it creates the file again.
func renameAway(t *testing.T, path string) {
	t.Helper()
	if err := os.Rename(path, path+"~"); err != nil {
		t.Fatal(err)
	}
}

func absent(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

// editorGet reads path through the editor's read and answers its status and the content it served.
func (fx *ownedFilesFixture) editorGet(t *testing.T, path string) (code int, content string) {
	t.Helper()
	rec := httptest.NewRecorder()
	fx.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/file?path="+url.QueryEscape(path), nil))
	var read filebrowse.FileRead
	_ = json.Unmarshal(rec.Body.Bytes(), &read)
	return rec.Code, read.Content
}

func TestOwnedFileReads(t *testing.T) {
	t.Run("cells", func(t *testing.T) {
		t.Run("permissions.yaml", testPermissionsYAMLCells)
		t.Run("tools.json", testToolsJSONCells)
	})
	t.Run("reader", func(t *testing.T) {
		t.Run("tools.json", testToolsJSONReaders)
	})
}

// The user permissions file as its cells start: rule Y in the .yaml and rule J in its .json sibling, which
// KAS reads only while the .yaml is missing. personYAML is the person's new document, rule Y2.
const (
	permsYAML       = "rules:\n  - capability: shell\n    effect: ask\n"
	permsJSON       = `{"rules":[{"capability":"web_search","effect":"deny"}]}`
	personYAML      = "rules:\n  - capability: fs_read\n    effect: allow\n"
	truncatedPolicy = "rules: [\n"
)

var permsAdded = policyfile.Rule{Capability: "web_fetch", Effect: policyfile.EffectAllow}

// panelAdd is the Policy panel's add of permsAdded through policyfile.Mutate. onFirstEdit, when set, runs
// inside the first attempt, after its read and before its compare. It answers how many attempts ran.
func panelAdd(t *testing.T, path string, onFirstEdit func()) (attempts int, err error) {
	t.Helper()
	err = policyfile.Mutate(t.Context(), path, func(f *policyfile.File) (bool, error) {
		attempts++
		if attempts == 1 && onFirstEdit != nil {
			onFirstEdit()
		}
		return f.Upsert(&permsAdded)
	})
	return attempts, err
}

func ruleCaps(t *testing.T, path string) []string {
	t.Helper()
	f, err := policyfile.Load(path)
	if err != nil {
		t.Fatalf("Load %s: %v", path, err)
	}
	out := make([]string, 0, len(f.Rules))
	for i := range f.Rules {
		out = append(out, f.Rules[i].Capability)
	}
	slices.Sort(out)
	return out
}

// testPermissionsYAMLCells: marotte keeps no applied copy of permissions.yaml and no tick reads it, so each
// event answers the same with the runtime up or draining, and no tick touches the file.
func testPermissionsYAMLCells(t *testing.T) {
	for _, down := range []bool{false, true} {
		engine := map[bool]string{false: "up", true: "down"}[down]
		for _, event := range []struct {
			apply func(t *testing.T, path string)
			name  string
		}{
			{name: "mid-save rename", apply: renameAway},
			{name: "removed", apply: removeFile},
			{name: "unparseable", apply: func(t *testing.T, path string) {
				t.Helper()
				writeConfig(t, path, truncatedPolicy)
			}},
		} {
			t.Run(engine+"/"+event.name, func(t *testing.T) {
				fx := newOwnedFilesFixture(t)
				dir := t.TempDir()
				path := filepath.Join(dir, "permissions.yaml")
				writeConfig(t, path, permsYAML)
				writeConfig(t, filepath.Join(dir, "permissions.json"), permsJSON)
				event.apply(t, path)
				tick := func(n int) {
					t.Helper()
					before, _ := os.ReadFile(path)
					fx.tools.tick(t.Context())
					if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
						t.Errorf("tick %d changed permissions.yaml from %q to %q, want no tick to touch it", n, before, after)
					}
				}

				tick(1)
				left, _ := os.ReadFile(path)
				if event.name != "unparseable" {
					if got := ruleCaps(t, path); !slices.Equal(got, []string{"web_search"}) {
						t.Errorf("Load over the missing .yaml = %v, want the .json sibling's J", got)
					}
				}
				attempts, err := panelAdd(t, path, nil)
				switch event.name {
				case "unparseable":
					if !errors.Is(err, policyfile.ErrUnreadable) {
						t.Errorf("an add over an unparseable file = %v, want ErrUnreadable", err)
					}
					if got, _ := os.ReadFile(path); !bytes.Equal(got, left) {
						t.Errorf("permissions.yaml after a refused add = %q, want %q unchanged", got, left)
					}
					if _, lErr := policyfile.Load(path); lErr == nil {
						t.Error("Load over an unparseable file succeeded, want it refused")
					}
				default:
					if err != nil || attempts != 1 {
						t.Fatalf("an add = %v after %d attempts, want nil after one", err, attempts)
					}
					if got, want := ruleCaps(t, path), []string{"web_fetch", "web_search"}; !slices.Equal(got, want) {
						t.Errorf("rules after the add = %v, want J and the added rule %v (KAS's own reading)", got, want)
					}
				}
				if event.name == "mid-save rename" {
					removeFile(t, path)
					attempts, err := panelAdd(t, path, func() { writeConfig(t, path, personYAML) })
					if err != nil || attempts != 2 {
						t.Errorf("an add over the person's create = %v after %d attempts, want nil after two", err, attempts)
					}
					if got, want := ruleCaps(t, path), []string{"fs_read", "web_fetch"}; !slices.Equal(got, want) {
						t.Errorf("rules after the retried add = %v, want Y2 and the added rule %v", got, want)
					}
				}
				tick(2)
				tick(3)
			})
		}
	}
}

func assertBytes(t *testing.T, path, want, when string) {
	t.Helper()
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Errorf("%s %s = %q, want %q unchanged", filepath.Base(path), when, got, want)
	}
}

// toolsState is one read state tools.json's readers are asked in, from the engine up over installedTools.
type toolsState struct {
	plant func(t *testing.T, fx *ownedFilesFixture)
	name  string
}

func toolsStates() []toolsState {
	ticks := func(n int, edit func(t *testing.T, fx *ownedFilesFixture)) func(*testing.T, *ownedFilesFixture) {
		return func(t *testing.T, fx *ownedFilesFixture) {
			t.Helper()
			edit(t, fx)
			for range n {
				fx.tools.tick(t.Context())
			}
		}
	}
	remove := func(t *testing.T, fx *ownedFilesFixture) {
		t.Helper()
		removeFile(t, fx.manifest)
	}
	truncate := func(t *testing.T, fx *ownedFilesFixture) {
		t.Helper()
		writeConfig(t, fx.manifest, truncatedManifest)
	}
	return []toolsState{
		{name: "held absence", plant: ticks(1, remove)},
		{name: "held unparseable", plant: ticks(1, truncate)},
		{name: "adopted absence", plant: ticks(2, remove)},
		{name: "unparseable for two ticks", plant: ticks(2, truncate)},
		{name: "held absence after an unparseable read", plant: func(t *testing.T, fx *ownedFilesFixture) {
			t.Helper()
			ticks(2, truncate)(t, fx)
			ticks(1, remove)(t, fx)
		}},
	}
}

// toolsStateWant is what the engine's readers answer in one toolsState, from "Every reader, through the rule".
type toolsStateWant struct {
	inventory []string // the rows Inventory lists
	afterAdd  []string // tools.json's rows after an Add of c; nil when the Add refuses
	keepsB    bool     // b's binary is still installed after a Reconcile runs to completion
	waits     bool     // Engine answers why nothing changes until the repair
}

func testToolsJSONReaders(t *testing.T) {
	wants := map[string]toolsStateWant{
		"held absence":                           {inventory: []string{"a", "b"}, keepsB: true, afterAdd: []string{"a", "b", "c"}},
		"held unparseable":                       {inventory: []string{"a", "b"}, keepsB: true, waits: true},
		"unparseable for two ticks":              {inventory: []string{"a", "b"}, keepsB: true, waits: true},
		"held absence after an unparseable read": {inventory: []string{"a", "b"}, keepsB: true, afterAdd: []string{"a", "b", "c"}},
		"adopted absence":                        {inventory: []string{"a"}, afterAdd: []string{"a", "c"}},
	}
	for _, state := range toolsStates() {
		t.Run(state.name, func(t *testing.T) {
			want, ok := wants[state.name]
			if !ok {
				t.Fatalf("Setup: no expected answers for %q", state.name)
			}
			setup := func(t *testing.T) (*ownedFilesFixture, *toolbelt.Engine) {
				t.Helper()
				fx := newOwnedFilesFixtureWith(t, installedTools())
				state.plant(t, fx)
				return fx, upEngine(t, fx)
			}
			t.Run("Engine", func(t *testing.T) {
				fx, _ := setup(t)
				if want.waits {
					assertWaits(t, fx.tools, "tools.json on disk is invalid")
					return
				}
				assertUp(t, fx.tools, "without a mistake in tools.json")
			})
			t.Run("Inventory", func(t *testing.T) {
				_, engine := setup(t)
				inv, err := engine.Inventory()
				if err != nil {
					t.Fatalf("Inventory: %v", err)
				}
				var names []string
				for _, tool := range inv.Tools {
					names = append(names, tool.Name)
				}
				slices.Sort(names)
				if !slices.Equal(names, want.inventory) {
					t.Errorf("Inventory lists %q, want %q", names, want.inventory)
				}
			})
			t.Run("Reconcile", func(t *testing.T) {
				fx, engine := setup(t)
				reconcileAndWait(t, engine)
				if got := !absent(filepath.Join(fx.toolsDir, "bin", "b")); got != want.keepsB {
					t.Errorf("b's binary present after a Reconcile = %v, want %v", got, want.keepsB)
				}
			})
			t.Run("Add", func(t *testing.T) {
				fx, engine := setup(t)
				before, _ := os.ReadFile(fx.manifest)
				_, err := engine.Add(t.Context(), &toolbelt.AddRequest{Name: "c", Source: toolbelt.SourceManual, Install: "true", Disabled: true})
				after, _ := os.ReadFile(fx.manifest)
				if want.afterAdd == nil {
					if !errors.Is(err, toolbelt.ErrManifestInvalid) || !bytes.Equal(after, before) {
						t.Errorf("Add = %v, tools.json %q; want ErrManifestInvalid and %q unchanged", err, after, before)
					}
					return
				}
				m, perr := toolbelt.ParseManifest(after)
				if err != nil || perr != nil || !slices.Equal(slices.Sorted(maps.Keys(m.Tools)), want.afterAdd) {
					t.Errorf("Add = %v; tools.json %q (%v), want rows %q", err, after, perr, want.afterAdd)
				}
			})
		})
	}
	t.Run("readManifest/a FIFO answers within 1s", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), toolsManifestName)
		fifoAt(t, path)
		var r ownedfile.Read
		var problem error
		within(t, time.Second, "readManifest over a FIFO", func() { r, _, problem = readManifest(path) })
		if r.Kind != ownedfile.Unreadable || problem == nil || !strings.Contains(problem.Error(), "not a regular file") {
			t.Errorf("readManifest over a FIFO = %+v, %v; want Unreadable naming a file that is not regular", r, problem)
		}
	})
}

// reconcileAndWait runs a ReconcileMissing pass to completion.
func reconcileAndWait(t *testing.T, engine *toolbelt.Engine) {
	t.Helper()
	job, enqueued, err := engine.Reconcile(toolbelt.ReconcileMissing)
	if err != nil || !enqueued {
		t.Fatalf("Reconcile = (%v, %v), want a job", enqueued, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done, err := engine.Wait(ctx, job.ID)
	if err != nil || done.State != toolbelt.JobDone {
		t.Fatalf("the reconcile job ended %+v (%v), want done", done, err)
	}
}

func testToolsJSONCells(t *testing.T) {
	jobsSince := func(fx *ownedFilesFixture, n int) []string { return fx.enqueued()[n:] }
	t.Run("up/mid-save rename", func(t *testing.T) {
		fx := newOwnedFilesFixtureWith(t, installedTools())
		engine := upEngine(t, fx)
		renameAway(t, fx.manifest)

		fx.tools.tick(t.Context())
		if !absent(fx.manifest) || len(fx.enqueued()) != 0 {
			t.Errorf("after tick 1: absent %v, jobs %v; want still absent and none", absent(fx.manifest), fx.enqueued())
		}
		assertInventory(t, engine, []string{"a", "b"})
		reconcileAndWait(t, engine)
		if absent(filepath.Join(fx.toolsDir, "bin", "b")) {
			t.Error("a Reconcile inside the hold uninstalled b, want nothing uninstalled")
		}
		base := len(fx.awaitEnqueued(t, 1))
		person := manifestOf(pinnedManualRow("a"), pinnedManualRow("b"), disabledRow("mine"))
		writeConfig(t, fx.manifest, person)

		fx.tools.tick(t.Context())
		assertBytes(t, fx.manifest, person, "after tick 2")
		if got := fx.awaitEnqueued(t, base+1)[base:]; !slices.Equal(got, []string{toolbelt.JobKindReconcile}) {
			t.Errorf("jobs queued by tick 2 = %v, want one %q", got, toolbelt.JobKindReconcile)
		}

		fx.tools.tick(t.Context())
		if got := jobsSince(fx, base); len(got) != 1 {
			t.Errorf("jobs queued by ticks 2 and 3 = %v, want only tick 2's", got)
		}
	})
	t.Run("up/removed", func(t *testing.T) {
		fx := newOwnedFilesFixtureWith(t, installedTools())
		engine := upEngine(t, fx)
		seed := seedAsNewWritesIt(t)
		removeFile(t, fx.manifest)

		fx.tools.tick(t.Context())
		if !absent(fx.manifest) || len(fx.enqueued()) != 0 {
			t.Errorf("after tick 1: absent %v, jobs %v; want still absent and none", absent(fx.manifest), fx.enqueued())
		}
		assertInventory(t, engine, []string{"a", "b"})

		fx.tools.tick(t.Context())
		if got, _ := os.ReadFile(fx.manifest); !bytes.Equal(got, seed) {
			t.Errorf("tools.json after tick 2 = %q, want the seed as New writes it %q", got, seed)
		}
		if got := fx.awaitEnqueued(t, 1); !slices.Equal(got, []string{toolbelt.JobKindReconcile}) {
			t.Errorf("jobs after tick 2 = %v, want one %q", got, toolbelt.JobKindReconcile)
		}
		reconcileAndWait(t, engine)
		if !absent(filepath.Join(fx.toolsDir, "bin", "b")) {
			t.Error("b, which the seed lacks, is still installed after the seed's reconcile")
		}
		base := len(fx.enqueued())

		fx.tools.tick(t.Context())
		if got := jobsSince(fx, base); len(got) != 0 {
			t.Errorf("jobs queued by tick 3 = %v, want none", got)
		}
	})
	t.Run("up/unparseable", func(t *testing.T) {
		fx := newOwnedFilesFixtureWith(t, installedTools())
		engine := upEngine(t, fx)
		writeConfig(t, fx.manifest, truncatedManifest)

		fx.tools.tick(t.Context())
		if len(fx.enqueued()) != 0 {
			t.Errorf("jobs after tick 1 = %v, want none", fx.enqueued())
		}
		assertInventory(t, engine, []string{"a", "b"})
		if _, err := engine.Add(t.Context(), &toolbelt.AddRequest{Name: "c", Source: toolbelt.SourceManual, Install: "true", Disabled: true}); !errors.Is(err, toolbelt.ErrManifestInvalid) {
			t.Errorf("Add after tick 1 = %v, want ErrManifestInvalid", err)
		}
		assertBytes(t, fx.manifest, truncatedManifest, "after a refused Add")

		fx.tools.tick(t.Context())
		fx.tools.tick(t.Context())
		assertWaits(t, fx.tools, "tools.json on disk is invalid")
		assertInventory(t, engine, []string{"a", "b"})
		if n := len(loggedAs(t, fx.logs, brokenManifestMsg)); n != 1 {
			t.Errorf("records of the broken tools.json after tick 3 = %d, want 1", n)
		}
	})
	unfit := fmt.Errorf("toolbelt: %w", toolbelt.ErrRootIntegrity)
	t.Run("down/mid-save rename", func(t *testing.T) {
		c := newCountedSlot(t, manifestOf(), unfit)
		c.builds = 0
		renameAway(t, c.manifest)

		c.slot.tick(t.Context())
		if c.builds != 0 || !absent(c.manifest) {
			t.Errorf("after tick 1: %d builds, absent %v; want 0 and still absent", c.builds, absent(c.manifest))
		}
		person := manifestOf(disabledRow("mine"))
		writeConfig(t, c.manifest, person)

		c.slot.tick(t.Context())
		if c.builds != 1 {
			t.Errorf("builds after tick 2 = %d, want 1 over the person's bytes", c.builds)
		}
		assertBytes(t, c.manifest, person, "after tick 2")

		c.slot.tick(t.Context())
		if c.builds != 1 {
			t.Errorf("builds after tick 3 = %d, want still 1", c.builds)
		}
	})
	t.Run("down/removed", func(t *testing.T) {
		c := newCountedSlot(t, manifestOf(), unfit)
		c.builds = 0
		c.remove(t)

		c.slot.tick(t.Context())
		if c.builds != 0 {
			t.Errorf("builds after tick 1 = %d, want 0", c.builds)
		}

		c.slot.tick(t.Context())
		if _, reason := c.slot.Engine(); c.builds != 1 || !absent(c.manifest) || !errors.Is(reason, errToolsRootUnfit) {
			t.Errorf("after tick 2: %d builds, absent %v, reason %v; want 1, still absent and the root-integrity reason", c.builds, absent(c.manifest), reason)
		}

		c.slot.tick(t.Context())
		if c.builds != 1 {
			t.Errorf("builds after tick 3 = %d, want still 1", c.builds)
		}
	})
	t.Run("down/unparseable", func(t *testing.T) {
		c := newCountedSlot(t, manifestOf(), unfit)
		c.builds = 0
		writeConfig(t, c.manifest, truncatedManifest)

		for range 3 {
			c.slot.tick(t.Context())
		}
		if _, reason := c.slot.Engine(); c.builds != 0 || !errors.Is(reason, errToolsRootUnfit) {
			t.Errorf("after three ticks: %d builds, reason %v; want 0 and the root-integrity reason", c.builds, reason)
		}
	})
}

func upEngine(t *testing.T, fx *ownedFilesFixture) *toolbelt.Engine {
	t.Helper()
	engine, reason := fx.tools.live()
	if engine == nil {
		t.Fatalf("Setup: the engine is down (%v), want up", reason)
	}
	return engine
}

func assertInventory(t *testing.T, engine *toolbelt.Engine, want []string) {
	t.Helper()
	inv, err := engine.Inventory()
	if err != nil {
		t.Errorf("Inventory: %v", err)
		return
	}
	var names []string
	for _, tool := range inv.Tools {
		if tool.Installed {
			names = append(names, tool.Name)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Errorf("Inventory's installed rows = %q, want %q", names, want)
	}
}
