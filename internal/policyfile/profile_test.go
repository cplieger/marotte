package policyfile

import (
	"path/filepath"
	"slices"
	"testing"
)

// TestPresetIDs_MatchKAS pins every profile's preset ids against KAS's registry: KAS's
// validatePresetIds throws InvalidParamsError on an unknown id, failing the session door.
func TestPresetIDs_MatchKAS(t *testing.T) {
	want := []string{
		"allow-all",
		"approve-for-me",
		"dev-shell",
		"edit-workspace",
		"read-all",
		"read-only-shell",
		"read-workspace",
	}
	got := []string{
		PresetAllowAll, presetApproveForMe, presetDevShell, presetEditWorkspace,
		presetReadAll, presetReadOnlyShell, PresetReadWorkspace,
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("preset ids = %v, want %v (KAS 2.37.1 preset registry)", got, want)
	}
}

// TestProfiles_OnlyNameKnownPresets is the same guard applied to the ladder: a
// profile naming a preset id that is not in the registry is a profile that cannot
// start a session at all.
func TestProfiles_OnlyNameKnownPresets(t *testing.T) {
	known := []string{
		PresetAllowAll, presetApproveForMe, presetDevShell, presetEditWorkspace,
		presetReadAll, presetReadOnlyShell, PresetReadWorkspace,
	}
	for _, p := range Profiles() {
		for _, id := range p.Presets {
			if !slices.Contains(known, id) {
				t.Errorf("profile %q names unknown preset %q; session/new would fail outright", p.ID, id)
			}
		}
	}
}

// TestProfiles_AreAMonotonicLadder pins the property the picker's ORDER claims:
// each named profile's presets are a superset of the one before it, so moving down
// the list only ever widens.
//
// Yolo is the deliberate exception and the assertion says so rather than skipping
// it: `allow-all` is a single alias that subsumes every other preset's effect
// without naming any of them, so a set comparison is the wrong test there and the
// right one is that it grants the umbrella.
func TestProfiles_AreAMonotonicLadder(t *testing.T) {
	order := []string{ProfileGuarded, ProfileReadOnly, ProfileTrusted, ProfileDelegated}
	var prev []string
	for _, id := range order {
		p, ok := ProfileFor(id)
		if !ok {
			t.Fatalf("ProfileFor(%q) missing; the ladder is incomplete", id)
		}
		for _, earlier := range prev {
			if !slices.Contains(p.Presets, earlier) {
				t.Errorf("profile %q drops preset %q that a stricter profile grants; the ladder is not monotonic", id, earlier)
			}
		}
		if len(p.Presets) <= len(prev) {
			t.Errorf("profile %q grants %d presets, no more than the stricter %d; it adds nothing", id, len(p.Presets), len(prev))
		}
		prev = p.Presets
	}
	if p, _ := ProfileFor(ProfileDelegated); !slices.Contains(p.Presets, presetApproveForMe) {
		t.Errorf("delegated = %v, want approve-for-me, the preset that hands asks to the classifier", p.Presets)
	}
	yolo, ok := ProfileFor(ProfileUnrestricted)
	if !ok {
		t.Fatal("ProfileFor(unrestricted) missing")
	}
	if !slices.Contains(yolo.Presets, PresetAllowAll) {
		t.Errorf("unrestricted = %v, want the allow-all umbrella", yolo.Presets)
	}
}

// TestProfileReadOnly_SendsNoShellPreset keeps every shell command asking under Read-only.
// KAS's read-only-shell allows `git status > <path>` (a redirect is never checked against
// fs_write), `git log --output=<path>`, a redirect into ~/.kiro/agents/ past the kiro scope,
// and `git status` in a repo whose core.fsmonitor runs a program: each writes or executes.
func TestProfileReadOnly_SendsNoShellPreset(t *testing.T) {
	p, ok := ProfileFor(ProfileReadOnly)
	if !ok {
		t.Fatal("ProfileFor(read-only) missing")
	}
	for _, shell := range []string{presetReadOnlyShell, presetDevShell, PresetAllowAll} {
		if slices.Contains(p.Presets, shell) {
			t.Errorf("read-only sends %v; preset %q auto-allows shell commands that write files and run repo-configured programs", p.Presets, shell)
		}
	}
}

// TestProfileCustom_SendsNoPresets is what makes the files authoritative in Custom.
// A single preset here would silently keep a floor the editable table does not
// show, so the table would stop being the whole policy it claims to be.
func TestProfileCustom_SendsNoPresets(t *testing.T) {
	p, ok := ProfileFor(ProfileCustom)
	if !ok {
		t.Fatal("ProfileFor(custom) missing")
	}
	if len(p.Presets) != 0 {
		t.Errorf("custom sends %v; it must send nothing, or the table is not the whole policy", p.Presets)
	}
}

// TestProfileFor_ReportsAbsenceInBand keeps the two callers honest. A default
// returned for an unknown id would hand the session door a posture nobody chose;
// the settings reader wants the fallback, and it applies it itself with a log line.
func TestProfileFor_ReportsAbsenceInBand(t *testing.T) {
	if _, ok := ProfileFor("nonexistent"); ok {
		t.Error("ProfileFor reported an unknown id as found")
	}
	if p, ok := ProfileFor(DefaultProfile); !ok || p.ID != ProfileDelegated {
		t.Errorf("DefaultProfile %q does not resolve to delegated", DefaultProfile)
	}
	if p, ok := ProfileFor(DefaultRunProfile); !ok || p.ID != ProfileTrusted || DelegatesToSafetyCheck(p.Presets) {
		t.Errorf("DefaultRunProfile %q does not resolve to trusted, which asks a person", DefaultRunProfile)
	}
}

// TestProfiles_ReturnsAnIsolatedCopy: the value being handed out is a security
// posture, so a caller appending to its Presets must not rewrite the profile for
// every later caller.
func TestProfiles_ReturnsAnIsolatedCopy(t *testing.T) {
	first := Profiles()
	for i := range first {
		first[i].Presets = append(first[i].Presets, "tampered")
	}
	for _, p := range Profiles() {
		if slices.Contains(p.Presets, "tampered") {
			t.Fatalf("profile %q kept a caller's append; Profiles() shares its backing array", p.ID)
		}
	}
	if p, _ := ProfileFor(ProfileUnrestricted); slices.Contains(p.Presets, "tampered") {
		t.Error("ProfileFor shares its backing array with the package copy")
	}
}

// TestDelegatesToSafetyCheck_OnlyTheDelegatedProfile: only approve-for-me hands asks to Kiro's safety check, so only
// Delegated reports it; Unrestricted's allow-all settles every request itself, and nil is Custom.
func TestDelegatesToSafetyCheck_OnlyTheDelegatedProfile(t *testing.T) {
	for _, p := range Profiles() {
		if got, want := DelegatesToSafetyCheck(p.Presets), p.ID == ProfileDelegated; got != want {
			t.Errorf("DelegatesToSafetyCheck(%s %v) = %v, want %v", p.ID, p.Presets, got, want)
		}
	}
	if !DelegatesToSafetyCheck([]string{"approve-for-me"}) {
		t.Error("DelegatesToSafetyCheck missed KAS's approve-for-me preset id")
	}
}

// TestGrantsShell_EachShellPreset: Trusted, Delegated and Unrestricted run some commands unasked, and each of KAS's
// three shell presets grants that on its own, so a Bot's role keeps its shell rules under any of them.
func TestGrantsShell_EachShellPreset(t *testing.T) {
	for _, p := range Profiles() {
		want := p.ID == ProfileTrusted || p.ID == ProfileDelegated || p.ID == ProfileUnrestricted
		if got := GrantsShell(p.Presets); got != want {
			t.Errorf("GrantsShell(%s %v) = %v, want %v", p.ID, p.Presets, got, want)
		}
	}
	for _, id := range []string{"read-only-shell", "dev-shell", "allow-all"} {
		if !GrantsShell([]string{PresetReadWorkspace, id}) {
			t.Errorf("GrantsShell missed KAS's %s preset", id)
		}
	}
}

// TestRulesGrant_NamesWhatAFileGrantsOnItsOwn: the chat pill warns that a profile does not take away
// what the files grant, so a grant missed here is a chat that looks tighter than it is. A `policies`
// reference is KAS's to report (PresetStore.Grants), so a file holding only one grants nothing here.
func TestRulesGrant_NamesWhatAFileGrantsOnItsOwn(t *testing.T) {
	cases := []struct {
		name, file, body string
		want             bool
	}{
		{"no file", "", "", false},
		{"blank file", filename, "\n", false},
		{
			"only deny and ask rules", filename,
			"rules:\n  - capability: shell\n    effect: deny\n    match: [\"rm *\"]\n" +
				"  - capability: fs_write\n    effect: ask\n", false,
		},
		{"an allow rule", filename, "rules:\n  - capability: fs_write\n    effect: allow\n", true},
		{"an evaluate rule", filename, "rules:\n  - capability: shell\n    effect: evaluate\n", true},
		{"a preset reference", filename, "policies:\n  - dev-shell\nrules: []\n", false},
		{
			"a preset reference in the json sibling", jsonFilename,
			`{"policies":["read-all"],"rules":[]}`, false,
		},
		{
			"an allow rule in the json sibling KAS reads while the yaml is missing", jsonFilename,
			`{"rules":[{"capability":"fs_write","effect":"allow"}]}`, true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.file != "" {
				writeFixture(t, filepath.Join(dir, tc.file), tc.body)
			}
			got, err := rulesGrant(t.Context(), filepath.Join(dir, filename))
			if err != nil {
				t.Fatalf("rulesGrant: %v", err)
			}
			if got != tc.want {
				t.Errorf("rulesGrant = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRulesGrant_AnUnparseableFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), filename)
	writeFixture(t, path, "rules: [\n")
	if _, err := rulesGrant(t.Context(), path); err == nil {
		t.Error("rulesGrant read an unparseable file as granting nothing; the caller cannot tell it from an empty one")
	}
}

// TestPresetStore_Grants: only a preset KAS applies counts, and a file KAS skipped is never read for rules,
// because KAS loads nothing from it.
func TestPresetStore_Grants(t *testing.T) {
	const allow = "rules:\n  - capability: fs_write\n    effect: allow\n"
	ok := func(presets ...PresetReference) PresetStoreRead { return PresetStoreRead{OK: true, Presets: presets} }
	cases := []struct {
		name, body string
		read       PresetStoreRead
		want       bool
	}{
		{"a file KAS refused", allow, PresetStoreRead{}, false},
		{"a preset KAS applies", "", ok(PresetReference{Status: "applies"}), true},
		{"a preset that needs the classifier", "", ok(PresetReference{Status: "needs-classifier"}), false},
		{"an unknown preset", "", ok(PresetReference{Status: "unknown"}), false},
		{"a status KAS adds later", "", ok(PresetReference{Status: "withheld"}), false},
		{"an allow rule and no preset", allow, ok(), true},
		{"no preset and no file", "", ok(), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), filename)
			if tc.body != "" {
				writeFixture(t, path, tc.body)
			}
			got, err := PresetStore{Scope: ScopeWorkspace, File: path, Read: tc.read}.Grants(t.Context())
			if err != nil {
				t.Fatalf("Grants: %v", err)
			}
			if got != tc.want {
				t.Errorf("Grants = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("a row naming no file is an error", func(t *testing.T) {
		if _, err := (PresetStore{Scope: ScopeUser, Read: PresetStoreRead{OK: true}}).Grants(t.Context()); err == nil {
			t.Error("Grants read a row naming no file as granting nothing; a malformed reply would pass for an empty file")
		}
	})
}
