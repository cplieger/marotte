package marotte

import (
	"fmt"
	"strings"
	"testing"
)

const (
	testReviewID = "rev-0123456789abcdef01234567"
	testFindingA = "f-0123456789abcdef"
	testFindingB = "f-fedcba9876543210"
)

func decisions(ds ...ReviewDecision) *ReviewDecisions {
	return &ReviewDecisions{ReviewID: testReviewID, Iteration: 1, IterationBudget: 3, Decisions: ds}
}

func TestReviewDecisionsValid(t *testing.T) {
	t.Parallel()
	many := make([]ReviewDecision, 200)
	for i := range many {
		many[i] = ReviewDecision{FindingID: fmt.Sprintf("f-%016x", i), Choice: ReviewAccept}
	}
	refused := map[string]*ReviewDecisions{
		"a malformed review id":   {ReviewID: "rev-1", Iteration: 1, IterationBudget: 1, Decisions: []ReviewDecision{{FindingID: testFindingA, Choice: ReviewFix}}},
		"iteration 0":             {ReviewID: testReviewID, Iteration: 0, IterationBudget: 1, Decisions: []ReviewDecision{{FindingID: testFindingA, Choice: ReviewFix}}},
		"budget 0":                {ReviewID: testReviewID, Iteration: 1, IterationBudget: 0, Decisions: []ReviewDecision{{FindingID: testFindingA, Choice: ReviewFix}}},
		"no decisions":            decisions(),
		"a malformed finding id":  decisions(ReviewDecision{FindingID: "f-XYZ", Choice: ReviewFix}),
		"an unknown choice":       decisions(ReviewDecision{FindingID: testFindingA, Choice: "ignore"}),
		"a reply with no note":    decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewRespond, Note: " \t\n"}),
		"a reply of only U+FEFF":  decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewRespond, Note: "\uFEFF"}),
		"a note of 1,001 units":   decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewRespond, Note: strings.Repeat("a", 999) + "😀"}),
		"a finding named twice":   decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewFix}, ReviewDecision{FindingID: testFindingA, Choice: ReviewAccept}),
		"an upper-case review id": {ReviewID: "rev-0123456789ABCDEF01234567", Iteration: 1, IterationBudget: 1, Decisions: []ReviewDecision{{FindingID: testFindingA, Choice: ReviewFix}}},
	}
	for name, d := range refused {
		if err := d.Valid(); err == nil {
			t.Errorf("%s: Valid() = nil, want a refusal", name)
		}
	}
	accepted := map[string]*ReviewDecisions{
		"fix and reply":                 decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewFix}, ReviewDecision{FindingID: testFindingB, Choice: ReviewRespond, Note: "Keep it."}),
		"a note of 500 astral runes":    decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewRespond, Note: strings.Repeat("😀", 500)}),
		"a reply of only U+0085":        decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewRespond, Note: "\u0085"}),
		"200 decisions":                 {ReviewID: testReviewID, Iteration: 1, IterationBudget: 1, Decisions: many},
		"an iteration past the budget":  {ReviewID: testReviewID, Iteration: 4, IterationBudget: 3, Decisions: []ReviewDecision{{FindingID: testFindingA, Choice: ReviewAccept}}},
		"a note on a fix":               decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewFix, Note: "Use the helper."}),
		"an accept alone, with no note": decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewAccept}),
	}
	for name, d := range accepted {
		if err := d.Valid(); err != nil {
			t.Errorf("%s: Valid() = %v, want nil", name, err)
		}
	}
}

func TestChatTrackCodeReview(t *testing.T) {
	t.Parallel()
	var c Chat
	if !c.TrackCodeReview("rev-a", "marotte") || !c.TrackCodeReview("rev-b", "") {
		t.Fatal("a new review did not change the list")
	}
	if c.TrackCodeReview("rev-b", "") {
		t.Error("the front review again changed the list")
	}
	if !c.TrackCodeReview("rev-a", "") {
		t.Error("an older review moving to the front did not change the list")
	}
	if want := []ChatCodeReview{{ReviewID: "rev-a", Repo: "marotte"}, {ReviewID: "rev-b"}}; !equalReviews(c.CodeReviews, want) {
		t.Errorf("list = %+v, want %+v (moved to the front, its repo kept)", c.CodeReviews, want)
	}
	if !c.TrackCodeReview("rev-b", "go") {
		t.Error("a review gaining its repo did not change the list")
	}
	for _, id := range []string{"rev-c", "rev-d", "rev-e"} {
		c.TrackCodeReview(id, "")
	}
	if want := []ChatCodeReview{{ReviewID: "rev-e"}, {ReviewID: "rev-d"}, {ReviewID: "rev-c"}, {ReviewID: "rev-b", Repo: "go"}}; !equalReviews(c.CodeReviews, want) {
		t.Errorf("list = %+v, want the newest %d with the oldest dropped: %+v", c.CodeReviews, MaxChatCodeReviews, want)
	}
	if got := c.Header().CodeReviews; !equalReviews(got, c.CodeReviews) {
		t.Errorf("header code_reviews = %+v, want the chat's %+v", got, c.CodeReviews)
	}
}

func TestChatDismissCodeReview(t *testing.T) {
	t.Parallel()
	c := Chat{CodeReviews: []ChatCodeReview{{ReviewID: "rev-a"}, {ReviewID: "rev-b"}}}
	if !c.DismissCodeReview("rev-a") {
		t.Error("dismissing a listed review reported no change")
	}
	if c.DismissCodeReview("rev-a") || c.DismissCodeReview("rev-z") {
		t.Error("dismissing a review the list does not hold reported a change")
	}
	if want := []ChatCodeReview{{ReviewID: "rev-b"}}; !equalReviews(c.CodeReviews, want) {
		t.Errorf("list = %+v, want %+v", c.CodeReviews, want)
	}
}

func TestSameSubmission_ReviewDecisions(t *testing.T) {
	t.Parallel()
	fix := decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewFix})
	accept := decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewAccept})
	row := func(d *ReviewDecisions) *QueuedPrompt {
		return &QueuedPrompt{ID: "m1", Text: "Review decisions", ReviewDecisions: d}
	}
	if !row(fix).SameSubmission(row(decisions(ReviewDecision{FindingID: testFindingA, Choice: ReviewFix}))) {
		t.Error("the same text and decisions are not the same submission")
	}
	if row(fix).SameSubmission(row(accept)) {
		t.Error("the same text with other decisions is the same submission")
	}
	if row(fix).SameSubmission(row(nil)) || row(nil).SameSubmission(row(fix)) {
		t.Error("the same text with and without decisions is the same submission")
	}
}

func FuzzValidReviewID(f *testing.F) {
	for _, s := range []string{testReviewID, "rev-", "rev-0123456789abcdef0123456", "rev-0123456789abcdef012345678", "REV-0123456789abcdef01234567"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, id string) {
		if !ValidReviewID(id) {
			return
		}
		if len(id) != 28 || !strings.HasPrefix(id, "rev-") || strings.Trim(id[4:], "0123456789abcdef") != "" {
			t.Errorf("ValidReviewID(%q) = true for an id outside rev-<24 lower-case hex>", id)
		}
	})
}

func equalReviews(a, b []ChatCodeReview) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
