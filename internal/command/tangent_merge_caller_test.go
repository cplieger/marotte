package command

// An outside caller's merge_tangent is a message into the tangent and its parent: neither a tangent nor a parent the
// user closed takes it, and it reopens neither.

import (
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// callerMergeFixture is the merge fixture behind the real message door, with the tangent and the parent tabs open.
func callerMergeFixture(t *testing.T) (f *mergeFixture, tangentTab, parentTab marotte.TabSubject) {
	t.Helper()
	f = newMergeFixture(t)
	f.roles.door = f.mem
	return f, openChatTab(t, f.mem, "c-tangent", ""), openChatTab(t, f.mem, "c-parent", "")
}

func closeTabOf(t *testing.T, f *mergeFixture, tab marotte.TabSubject) {
	t.Helper()
	if _, _, err := f.mem.closeTab(t.Context(), tab.ID, "op-close-"+tab.Ref, true, nil); err != nil {
		t.Fatalf("close %s: %v", tab.Ref, err)
	}
}

var findingsOfTheCache = &fakeTangents{parent: "c-parent", reply: "The cache halves the load."}

func TestMergeTangent_FromAnAPICallerIntoAClosedChatIsSessionClosed(t *testing.T) {
	for _, closed := range []marotte.ChatID{"c-tangent", "c-parent"} {
		t.Run(string(closed), func(t *testing.T) {
			f, tangentTab, parentTab := callerMergeFixture(t)
			closeTabOf(t, f, map[marotte.ChatID]marotte.TabSubject{"c-tangent": tangentTab, "c-parent": parentTab}[closed])

			_, err := f.mergeFrom(t, findingsOfTheCache, `{"op_id":"op-1"}`, grelotCaller)

			if statusOf(err) != http.StatusGone || reasonOf(err) != reasonSessionClosed {
				t.Errorf("merge = %d %q (%v), want 410 %s", statusOf(err), reasonOf(err), err, reasonSessionClosed)
			}
			if n := f.host.promptCount(); n != 0 {
				t.Errorf("prompts opened = %d, want none", n)
			}
			if _, ok := readMerge(t, f.merges, t.Context(), tangentOp1); ok {
				t.Error("a merge record was written, want none for a refused merge")
			}
			if hasChatTab(f.tabs, closed) {
				t.Errorf("%s has a tab after the merge, want it left closed", closed)
			}
		})
	}
}

// A parent the user closes while the summary runs takes no findings from an outside caller's merge, which fails with
// the findings kept in the tangent, and the parent stays closed.
func TestMergeTangent_FromAnAPICallerFailsWhenTheParentClosesDuringTheSummary(t *testing.T) {
	f, _, parentTab := callerMergeFixture(t)
	f.host.summaryEnded = func() { closeTabOf(t, f, parentTab) }

	if _, err := f.mergeFrom(t, findingsOfTheCache, `{"op_id":"op-1"}`, grelotCaller); err != nil {
		t.Fatalf("CmdMergeTangent = %v, want accepted", err)
	}
	rec := awaitMergeSettled(t, f)

	if rec.State != marotte.TangentMergeFailed || rec.Message != deliveryFailure(mergeParentClosed) {
		t.Errorf("merge = %+v, want failed as the parent closed", rec)
	}
	if n := f.host.promptCount(); n != 1 {
		t.Errorf("prompts opened = %d, want the summary alone", n)
	}
	if rows := f.queue.queued(); len(rows) != 0 {
		t.Errorf("queued rows = %+v, want no findings row in the parent", rows)
	}
	if hasChatTab(f.tabs, "c-parent") {
		t.Error("c-parent has a tab after the merge, want it left closed")
	}
}

// A landed merge reopens a closed parent only for the page's merge.
func TestTangentMerges_OnlyThePagesLandedMergeReopensTheParent(t *testing.T) {
	for name, tc := range map[string]struct {
		from   *marotte.Caller
		reopen bool
	}{
		"the page":      {reopen: true},
		"an API caller": {from: grelotCaller},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, parentTab := callerMergeFixture(t)
			closeTabOf(t, f, parentTab)
			if err := f.merges.admit(t.Context(), tangentOp1, "c-parent", "msg-delivery", tc.from); err != nil {
				t.Fatal(err)
			}

			f.merges.conclude(t.Context(), tangentOp1, "c-parent", tc.from, "")

			if got := hasChatTab(f.tabs, "c-parent"); got != tc.reopen {
				t.Errorf("c-parent tab open = %v, want %v", got, tc.reopen)
			}
		})
	}
}

// The record keeps who asked, so a merge a later process resumes still answers to an outside caller's rules.
func TestMergeTangent_RecordsAnAPICallersMerge(t *testing.T) {
	f, _, _ := callerMergeFixture(t)
	f.host.summaryEnded = func() {
		rec, ok := readMerge(t, f.merges, t.Context(), tangentOp1)
		if !ok || rec.From == nil || rec.From.Label != grelotCaller.Label {
			t.Errorf("running record = %+v (found %v), want it to name grelot", rec, ok)
		}
	}

	if _, err := f.mergeFrom(t, findingsOfTheCache, `{"op_id":"op-1"}`, grelotCaller); err != nil {
		t.Fatalf("CmdMergeTangent = %v, want accepted", err)
	}
	if rec := awaitMergeSettled(t, f); rec.State != marotte.TangentMergeSucceeded {
		t.Errorf("merge = %+v, want succeeded into the open parent", rec)
	}
}

// The findings reach the parent as a message from whoever merged, so a paused Bot parent holds an outside caller's
// findings as it holds every message an outside sender sends, and the page's merge stays the user's own.
func TestMergeTangent_TheFindingsCarryWhoMerged(t *testing.T) {
	for name, tc := range map[string]struct {
		from      *marotte.Caller
		wantLabel string
	}{
		"the page":      {},
		"an API caller": {from: grelotCaller, wantLabel: grelotCaller.Label},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, _ := callerMergeFixture(t)
			if _, err := f.mergeFrom(t, findingsOfTheCache, `{"op_id":"op-1"}`, tc.from); err != nil {
				t.Fatalf("CmdMergeTangent = %v, want accepted", err)
			}
			if rec := awaitMergeSettled(t, f); rec.State != marotte.TangentMergeSucceeded {
				t.Fatalf("merge = %+v, want succeeded into the open parent", rec)
			}
			f.host.mu.Lock()
			opened := slices.Clone(f.host.opened)
			f.host.mu.Unlock()
			if len(opened) != 2 {
				t.Fatalf("prompts opened = %d, want the summary then the findings", len(opened))
			}
			label := ""
			if c := opened[1].Caller; c != nil {
				label = c.Label
			}
			if label != tc.wantLabel {
				t.Errorf("the findings' caller = %q, want %q", label, tc.wantLabel)
			}
		})
	}
}
