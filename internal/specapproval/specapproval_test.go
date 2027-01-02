package specapproval

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// hashA and hashB are two distinct sha256-shaped digests.
var (
	hashA = strings.Repeat("a", 64)
	hashB = strings.Repeat("b", 64)
)

const specDir = ".kiro/specs/demo"

func approve(t *testing.T, s *Store, dir, phase, hash string) {
	t.Helper()
	if err := s.Approve(t.Context(), dir, phase, hash, "ada"); err != nil {
		t.Fatalf("Approve(%s, %s) = %v, want nil", dir, phase, err)
	}
}

func read(t *testing.T, s *Store, dir string) map[string]marotte.SpecApproval {
	t.Helper()
	got, err := s.For(t.Context(), dir)
	if err != nil {
		t.Fatalf("For(%s) = %v", dir, err)
	}
	return got
}

func TestApprove_IsReadBackByPhase(t *testing.T) {
	f := testsupport.SetupFile(t, Part)
	before := time.Now().Truncate(time.Millisecond)
	s := NewStore(f)
	approve(t, s, specDir, "design", hashA)
	approve(t, s, specDir, "tasks", hashA)
	approve(t, s, specDir, "design", hashB)
	approve(t, s, ".kiro/specs/other", "design", hashA)

	got := read(t, NewStore(f), specDir)
	if len(got) != 2 || got["design"].Hash != hashB || got["tasks"].Hash != hashA || got["design"].User != "ada" {
		t.Errorf("approvals %+v, want the newest of each phase of this spec", got)
	}
	if at := got["design"].At; at.Before(before) || at.After(time.Now()) {
		t.Errorf("approved at %v, want about now", at)
	}
	if got := read(t, s, ".kiro/specs/nobody"); got != nil {
		t.Errorf("a spec nobody approved = %+v, want nil", got)
	}
}

func TestApprove_RefusesWhatItWouldNotStore(t *testing.T) {
	s := NewStore(testsupport.SetupFile(t, Part))
	for name, tc := range map[string]struct {
		want             error
		dir, phase, hash string
	}{
		"no dir":              {errBadDir, "", "design", hashA},
		"a dir over the cap":  {errBadDir, strings.Repeat("d", maxDirBytes+1), "design", hashA},
		"the residual role":   {errBadPhase, specDir, "other", hashA},
		"a hash in capitals":  {errBadHash, specDir, "design", strings.ToUpper(hashA)},
		"a hash with a break": {errBadHash, specDir, "design", hashA + "\n"},
	} {
		if err := s.Approve(t.Context(), tc.dir, tc.phase, tc.hash, ""); !errors.Is(err, tc.want) {
			t.Errorf("%s: Approve = %v, want %v", name, err, tc.want)
		}
	}
	if got := read(t, s, specDir); got != nil {
		t.Errorf("a refused approval stands in the store: %+v", got)
	}
}

// brokenFile fails each save, and is gone afterwards when it says so.
type brokenFile struct {
	file
	gone, shut bool
}

var errMadeUp = errors.New("a made-up fault")

func (f *brokenFile) Err() error {
	if f.gone {
		return errMadeUp
	}
	return nil
}

func (f *brokenFile) Save(context.Context, func(context.Context, *sqlitestore.Tx) error) error {
	f.gone = f.shut
	return errMadeUp
}

func TestApprove_SaysWhetherItMayHaveBeenSaved(t *testing.T) {
	for name, tc := range map[string]struct {
		f                *brokenFile
		isShut, isUnsure bool
	}{
		"the file was not open": {&brokenFile{gone: true}, true, false},
		"the save failed":       {&brokenFile{}, false, false},
		"the file went away":    {&brokenFile{shut: true}, false, true},
	} {
		err := NewStore(tc.f).Approve(t.Context(), specDir, "design", hashA, "")
		if !errors.Is(err, errMadeUp) || errors.Is(err, ErrShut) != tc.isShut || errors.Is(err, ErrUnsure) != tc.isUnsure {
			t.Errorf("%s: Approve = %v, want ErrShut %t and ErrUnsure %t", name, err, tc.isShut, tc.isUnsure)
		}
	}
}

// TestDerive_MarksAMovedOrMissingDocumentStale pins both stale shapes.
func TestDerive_MarksAMovedOrMissingDocumentStale(t *testing.T) {
	approved := map[string]marotte.SpecApproval{
		"requirements": {Hash: hashA},
		"design":       {Hash: hashA},
		"tasks":        {Hash: hashA},
	}
	docs := []marotte.SpecDoc{
		{File: "requirements.md", Role: marotte.SpecDocRoleRequirements, Hash: hashA},
		{File: "design.md", Role: marotte.SpecDocRoleDesign, Hash: hashB},
		// tasks.md is absent: nothing is left for its approval to describe.
	}

	got := Derive(approved, docs)

	want := map[string]bool{"requirements": false, "design": true, "tasks": true}
	if len(got) != len(want) {
		t.Fatalf("Derive returned %d phases, want %d: a phase is never dropped", len(got), len(want))
	}
	for phase, wantStale := range want {
		if got[phase].Stale != wantStale {
			t.Errorf("Derive[%s].Stale = %t, want %t", phase, got[phase].Stale, wantStale)
		}
		if got[phase].Hash != hashA {
			t.Errorf("Derive[%s].Hash = %q, want the approved %q", phase, got[phase].Hash, hashA)
		}
	}
}

// TestDerive_ComparesTheFirstDocumentInDisplayOrderForASharedRole pins the first document as
// the comparand.
func TestDerive_ComparesTheFirstDocumentInDisplayOrderForASharedRole(t *testing.T) {
	got := Derive(
		map[string]marotte.SpecApproval{"requirements": {Hash: hashA}},
		[]marotte.SpecDoc{
			{File: "requirements.md", Role: marotte.SpecDocRoleRequirements, Hash: hashA},
			{File: "bugfix.md", Role: marotte.SpecDocRoleRequirements, Hash: hashB},
		},
	)

	if got["requirements"].Stale {
		t.Error("Derive marked the first-in-order document stale, so it compared a later one")
	}
}

func TestDerive_AnswersNothingForASpecNobodyApproved(t *testing.T) {
	if got := Derive(nil, []marotte.SpecDoc{{Role: marotte.SpecDocRoleDesign, Hash: hashA}}); got != nil {
		t.Errorf("Derive(nil) = %+v, want nil", got)
	}
}

// TestPhases_AreTheApprovableRolesAndNotTheResidualBucket pins the derived membership.
func TestPhases_AreTheApprovableRolesAndNotTheResidualBucket(t *testing.T) {
	for _, phase := range Phases() {
		if !ValidPhase(string(phase)) {
			t.Errorf("ValidPhase(%q) = false for a phase Phases names", phase)
		}
	}
	if ValidPhase(string(marotte.SpecDocRoleOther)) {
		t.Error("ValidPhase accepted the residual role, which names no single document")
	}
	if got := len(Phases()); got != 3 {
		t.Errorf("Phases() has %d members, want 3: a change here is a wire change, not a tidy-up", got)
	}
}
