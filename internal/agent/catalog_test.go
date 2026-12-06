package agent

import (
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// The picker list drops what the picker hides while the served ids keep it, and both follow one install, so a later
// catalog update moves the entitlement with the picker.
func TestCatalog_SetModelsMovesThePickerAndTheServedIdsTogether(t *testing.T) {
	t.Parallel()
	c := &catalog{}
	c.SetModels([]marotte.SessionModel{{ID: "a"}, {ID: "b"}, {ID: "old", Description: "[Deprecated] retired"}})
	c.SetModels([]marotte.SessionModel{{ID: "b"}, {ID: "c"}, {ID: "legacy", Description: "[Legacy] v1"}})

	c.mu.Lock()
	picker := sessionModelIDs(c.models)
	c.mu.Unlock()
	if !slices.Equal(picker, []string{"b", "c"}) {
		t.Errorf("picker = %v, want [b c]", picker)
	}
	if got := c.servedIDs(); !slices.Equal(got, []string{"b", "c", "legacy"}) {
		t.Errorf("served = %v, want [b c legacy]", got)
	}
}

// An advertisement whose every model is hidden still replaces the catalog: the served ids move to it and the picker
// list empties, so Settings and a fresh chat stop offering models the account lost.
func TestCatalog_AnAllHiddenAdvertisementIsInstalled(t *testing.T) {
	t.Parallel()
	c := &catalog{}
	c.SetModels([]marotte.SessionModel{{ID: "a"}, {ID: "b"}})
	if !c.SetModels([]marotte.SessionModel{{ID: "x", Description: "[Legacy] x"}, {ID: "y", Description: "[Legacy] y"}}) {
		t.Error("SetModels(all hidden) reported no change")
	}
	_, models, _, live := c.liveStamped()
	if !live || len(models) != 0 {
		t.Errorf("picker = %v, live %v, want an empty live list", models, live)
	}
	if got := c.servedIDs(); !slices.Equal(got, []string{"x", "y"}) {
		t.Errorf("served = %v, want [x y]", got)
	}
}

// Before any live list the template is the entitlement: a template response gaining a hidden model moves the
// version, an equal one does not, and each answer carries the stamp of the list it installed.
func TestCatalog_ATemplateChangeMovesTheVersionBeforeALiveList(t *testing.T) {
	t.Parallel()
	c := &catalog{}
	_, _, first, _ := c.templateStamped([]marotte.SessionModel{{ID: "a"}})
	_, _, same, _ := c.templateStamped([]marotte.SessionModel{{ID: "a"}})
	if same.Version != first.Version {
		t.Errorf("an equal template moved the version %q to %q", first.Version, same.Version)
	}
	_, _, moved, live := c.templateStamped([]marotte.SessionModel{{ID: "a"}, {ID: "h", Description: "[Legacy] h"}})
	if live || moved.Version == first.Version {
		t.Errorf("a template gaining a hidden model: version %q, was %q, live %v; want a moved version", moved.Version, first.Version, live)
	}

	c.SetModels([]marotte.SessionModel{{ID: "a"}})
	_, _, liveStamp, _ := c.liveStamped()
	_, _, after, _ := c.templateStamped([]marotte.SessionModel{{ID: "b"}})
	if after.Version != liveStamp.Version {
		t.Errorf("a template change under a live list moved the version %q to %q", liveStamp.Version, after.Version)
	}
}

// A hidden model joining the advertisement moves the catalog version though the picker list is unchanged: it
// moves the entitlement Settings judges a saved model by.
func TestCatalog_AHiddenModelAloneMovesTheVersion(t *testing.T) {
	t.Parallel()
	c := &catalog{}
	c.SetModels([]marotte.SessionModel{{ID: "a"}, {ID: "b"}})
	_, before, stamp, _ := c.liveStamped()
	if !c.SetModels([]marotte.SessionModel{{ID: "a"}, {ID: "b"}, {ID: "h", Description: "[Legacy] h"}}) {
		t.Error("SetModels(+hidden) reported no change")
	}
	_, after, moved, _ := c.liveStamped()
	if !reflect.DeepEqual(before, after) || moved.Version == stamp.Version {
		t.Errorf("picker %v -> %v, version %s -> %s, want the same picker and a new version", before, after,
			stamp.Version, moved.Version)
	}
	if got := c.servedIDs(); !slices.Contains(got, "h") {
		t.Errorf("served = %v, want h", got)
	}
}

func TestCatalog_AnEmptyListIsNotAnEmptyCatalog(t *testing.T) {
	t.Parallel()
	// session/load omits the catalog routinely and modes have no repair channel, so empty must not overwrite.
	seededModes := []marotte.SessionMode{{ID: "spec", Name: "Spec"}}
	seededModels := []marotte.SessionModel{{ID: "m1", Name: "One"}}
	c := &catalog{}
	c.setModes(seededModes)
	c.SetModels(seededModels)

	for _, modes := range [][]marotte.SessionMode{nil, {}} {
		if c.setModes(modes) {
			t.Errorf("SetModes(%v) reported a change, want false", modes)
		}
	}
	for _, models := range [][]marotte.SessionModel{nil, {}} {
		if c.SetModels(models) {
			t.Errorf("SetModels(%v) reported a change, want false", models)
		}
	}

	modes, models, _, _ := c.liveStamped()
	if !slices.Equal(modes, seededModes) {
		t.Errorf("modes = %v, want the seeded %v", modes, seededModes)
	}
	if !reflect.DeepEqual(models, seededModels) {
		t.Errorf("models = %v, want the seeded %v", models, seededModels)
	}
}

func TestCatalog_ReportsAChangeOnlyWhenSomethingChanged(t *testing.T) {
	t.Parallel()
	// The chat store persists and broadcasts only on change, so a repeated frame answers false.
	modes := []marotte.SessionMode{{ID: "spec", Name: "Spec"}}
	c := &catalog{}

	if !c.setModes(modes) {
		t.Error("the first SetModes reported no change, want true")
	}
	if c.setModes(slices.Clone(modes)) {
		t.Error("an identical SetModes reported a change, want false")
	}
	if !c.setModes([]marotte.SessionMode{{ID: "spec", Name: "Specification"}}) {
		t.Error("a renamed mode reported no change, want true: the NAME is what the picker renders")
	}
}

func TestCatalog_ReturnsACopy(t *testing.T) {
	t.Parallel()
	// A reader must not reach the holder's slice; SessionMode holds only strings.
	c := &catalog{}
	c.setModes([]marotte.SessionMode{{ID: "spec", Name: "Spec"}})

	got, _, _, _ := c.liveStamped()
	got[0].Name = "mutated by the caller"

	if again, _, _, _ := c.liveStamped(); again[0].Name != "Spec" {
		t.Errorf("modes[0].Name = %q after a caller mutated its copy, want %q",
			again[0].Name, "Spec")
	}
}

func TestCatalog_SeedingIsNotSharedWithTheCaller(t *testing.T) {
	t.Parallel()
	// The holder must not alias the slice it was handed.
	modes := []marotte.SessionMode{{ID: "spec", Name: "Spec"}}
	c := &catalog{}
	c.setModes(modes)

	modes[0].Name = "mutated by the writer"

	if held, _, _, _ := c.liveStamped(); held[0].Name != "Spec" {
		t.Errorf("modes[0].Name = %q after the writer mutated its own slice, want %q",
			held[0].Name, "Spec")
	}
}

// tiersOf tells a model no session has reported from one reported with no tiers.
func TestCatalog_TiersOf(t *testing.T) {
	t.Parallel()
	c := &catalog{}
	c.SetModels([]marotte.SessionModel{
		{ID: "m1", DefaultEffortLevel: "high", EffortTiers: []string{"low", "high"}},
		{ID: "m2", DefaultEffortLevel: "high"},
	})

	tests := map[string]modelTiers{
		"m1": {known: tiersListed, levels: []string{"low", "high"}, def: "high"},
		"m2": {known: tiersNone},
		"m9": {known: tiersUnknown},
	}
	for model, want := range tests {
		got := c.tiersOf(model)
		if got.known != want.known || got.def != want.def || !slices.Equal(got.levels, want.levels) {
			t.Errorf("tiersOf(%q) = %+v, want %+v", model, got, want)
		}
	}
}

func TestCatalog_ConcurrentReadersAndWriters(t *testing.T) {
	t.Parallel()
	// One holder, many bridges publishing while /api/config-template reads.
	c := &catalog{}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			c.setModes([]marotte.SessionMode{{ID: "m", Name: string(rune('a' + i))}})
			c.SetModels([]marotte.SessionModel{{ID: "m", Name: string(rune('a' + i))}})
		})
		wg.Go(func() {
			_, _, _, _ = c.liveStamped()
			_ = c.tiersOf("m")
		})
	}
	wg.Wait()

	if modes, models, _, _ := c.liveStamped(); len(modes) != 1 || len(models) != 1 {
		t.Errorf("modes=%v models=%v, want one entry each", modes, models)
	}
}
