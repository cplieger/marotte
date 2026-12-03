package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const marker = "s3cr3t"

// A refusal names the entry by its position in the list, never by its text or a path derived from it.
func assertNoEntryText(t *testing.T, what, got string, forbidden []string, wants ...string) {
	t.Helper()
	for _, f := range forbidden {
		if strings.Contains(got, f) {
			t.Errorf("%s = %q, must not echo %q", what, got, f)
		}
	}
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s = %q, want it to hold %q", what, got, w)
		}
	}
}

func TestAssess_ReasonsNameEntriesByPosition(t *testing.T) {
	f := newAgentDirsFixture(t)
	inner := filepath.Join(f.extra, "inner-"+marker)
	target := filepath.Join(filepath.Dir(f.extra), "target-"+marker)
	link := filepath.Join(filepath.Dir(f.extra), "link")
	mkdirs(t, inner, target)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	entries := []string{f.extra, "rel-" + marker, inner, link, f.extra + "/" + marker + "/..", f.extra + "//gone-" + marker}
	_, refused := f.dirs.Assess(entries)
	forbidden := []string{marker, f.extra, filepath.Dir(f.extra)}
	for entry, want := range map[string]string{
		entries[1]: "give an absolute path",
		entries[2]: "it lies inside entry 1, which is already granted",
		entries[3]: "it is reached through a symbolic link",
		entries[4]: "write it",
		entries[5]: "write it",
	} {
		// The map is keyed by the entry, so the reason the UI shows beside it names no key or position.
		assertNoEntryText(t, "reason", refused[entry], append(forbidden, KeyAdditionalDirectories), want)
	}
}

func TestValidatePatch_RefusalNamesThePosition(t *testing.T) {
	f := newAgentDirsFixture(t)
	none := map[string]json.RawMessage{}
	forbidden := []string{marker, f.extra}

	err := f.dirs.validatePatch(none, patchOf(t, []string{f.extra, f.extra}))
	if !errors.Is(err, errAdditionalDirectory) {
		t.Fatalf("validatePatch(twice) = %v, want errAdditionalDirectory", err)
	}
	assertNoEntryText(t, "error", err.Error(), forbidden, "additional_directories entry 2: it repeats entry 1")

	err = f.dirs.validatePatch(none, patchOf(t, []string{f.extra, filepath.Join(filepath.Dir(f.extra), "gone-"+marker)}))
	if err == nil {
		t.Fatal("validatePatch(missing) = nil, want a refusal")
	}
	assertNoEntryText(t, "error", err.Error(), forbidden, "additional_directories entry 2: no such directory")

	err = f.dirs.validatePatch(none, patchOf(t, []string{f.extra, "rel-" + marker}))
	if !errors.Is(err, errAdditionalDirectory) {
		t.Fatalf("validatePatch(relative) = %v, want errAdditionalDirectory", err)
	}
	assertNoEntryText(t, "error", err.Error(), forbidden, "additional_directories entry 2: give an absolute path")
}

func TestValidateAgentIgnorePatch_RefusalNamesThePosition(t *testing.T) {
	for _, entry := range []string{" " + marker, marker + "/x", marker + "*", "a..." + marker} {
		raw, err := json.Marshal([]string{".ok", entry})
		if err != nil {
			t.Fatal(err)
		}
		err = validateAgentIgnorePatch(map[string]json.RawMessage{KeyAgentIgnoreFiles: raw})
		if !errors.Is(err, errAgentIgnoreEntry) {
			t.Fatalf("validateAgentIgnorePatch(%q) = %v, want errAgentIgnoreEntry", entry, err)
		}
		assertNoEntryText(t, "error", err.Error(), []string{marker}, "agent_ignore_files entry 2:")
	}
}

func TestDecodeChecked_RefusalOmitsTheValue(t *testing.T) {
	var v string
	err := decodeChecked(&v, json.RawMessage(`"`+marker+`"`), KeySpecPlanning, ValidSpecPlanning)
	if err == nil {
		t.Fatal("decodeChecked() = nil, want a refusal")
	}
	assertNoEntryText(t, "error", err.Error(), []string{marker}, KeySpecPlanning)
}

func TestGrantedAt_AnswersEachGrantedEntrysPosition(t *testing.T) {
	f := newAgentDirsFixture(t)
	second := filepath.Join(filepath.Dir(f.extra), "second")
	mkdirs(t, second)
	storeDirs(t, f.dirs.Config, "rel", f.extra, f.extra, second)
	granted, positions, err := f.dirs.GrantedAt(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(granted) != 2 || granted[0] != f.extra || granted[1] != second {
		t.Errorf("granted = %v, want %v then %v", granted, f.extra, second)
	}
	if len(positions) != 2 || positions[0] != 2 || positions[1] != 4 {
		t.Errorf("positions = %v, want [2 4]", positions)
	}
}
