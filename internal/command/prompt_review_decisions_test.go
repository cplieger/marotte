package command

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

const reviewDecisionsRecord = "Review decisions, iteration 1 of 3:\nFix: Leak (main.go:4)"

func reviewDecisionsPayload(decisions any) map[string]any {
	return map[string]any{
		"text": reviewDecisionsRecord, "message_id": "m-1", "composer": true,
		"review_decisions": decisions,
	}
}

func goodReviewDecisions() map[string]any {
	return map[string]any{
		"review_id": "rev-0123456789abcdef01234567", "iteration": 1, "iteration_budget": 3,
		"decisions": []map[string]any{
			{"finding_id": "f-0123456789abcdef", "choice": "fix"},
			{"finding_id": "f-fedcba9876543210", "choice": "respond", "note": "Keep it; the caller checks first."},
		},
	}
}

func TestPromptReviewDecisions_Validation(t *testing.T) {
	bad := map[string]map[string]any{
		"a malformed review id": {"review_id": "rev-1", "iteration": 1, "iteration_budget": 3,
			"decisions": []map[string]any{{"finding_id": "f-0123456789abcdef", "choice": "fix"}}},
		"a malformed finding id": {"review_id": "rev-0123456789abcdef01234567", "iteration": 1, "iteration_budget": 3,
			"decisions": []map[string]any{{"finding_id": "f-1", "choice": "fix"}}},
		"iteration 0": {"review_id": "rev-0123456789abcdef01234567", "iteration": 0, "iteration_budget": 3,
			"decisions": []map[string]any{{"finding_id": "f-0123456789abcdef", "choice": "fix"}}},
		"no decisions": {"review_id": "rev-0123456789abcdef01234567", "iteration": 1, "iteration_budget": 3,
			"decisions": []map[string]any{}},
		"an unknown choice": {"review_id": "rev-0123456789abcdef01234567", "iteration": 1, "iteration_budget": 3,
			"decisions": []map[string]any{{"finding_id": "f-0123456789abcdef", "choice": "ignore"}}},
		"a reply with no note": {"review_id": "rev-0123456789abcdef01234567", "iteration": 1, "iteration_budget": 3,
			"decisions": []map[string]any{{"finding_id": "f-0123456789abcdef", "choice": "respond", "note": "  "}}},
		"a note over 1,000 characters": {"review_id": "rev-0123456789abcdef01234567", "iteration": 1, "iteration_budget": 3,
			"decisions": []map[string]any{{"finding_id": "f-0123456789abcdef", "choice": "respond", "note": strings.Repeat("n", 1001)}}},
		"a finding named twice": {"review_id": "rev-0123456789abcdef01234567", "iteration": 1, "iteration_budget": 3,
			"decisions": []map[string]any{
				{"finding_id": "f-0123456789abcdef", "choice": "fix"}, {"finding_id": "f-0123456789abcdef", "choice": "accept"},
			}},
	}
	for name, decisions := range bad {
		t.Run(name, func(t *testing.T) {
			f := newCallerFixture(t)
			w := f.send(t, marotte.CmdPrompt, "", pageHeaders, reviewDecisionsPayload(decisions))
			if w.Code != http.StatusBadRequest {
				t.Errorf("prompt answered %d (%s), want 400", w.Code, w.Body.String())
			}
			if prompts := f.opens.prompts(); len(prompts) != 0 {
				t.Errorf("turn opens = %v, want none for a refused send", prompts)
			}
		})
	}
	t.Run("a good set", func(t *testing.T) {
		f := newCallerFixture(t)
		if w := f.send(t, marotte.CmdPrompt, "", pageHeaders, reviewDecisionsPayload(goodReviewDecisions())); w.Code != http.StatusOK {
			t.Errorf("prompt answered %d (%s), want 200", w.Code, w.Body.String())
		}
	})
}

// A decisions send is never steered, even under the steer setting beside a steerable running reply: the kind
// sendKindOf gives it must make VerbFor queue it as a turn of its own. The plain send beside it shows the reply does
// take steers.
func TestSendKindOf_ReviewDecisionsNeverSteer(t *testing.T) {
	running := []marotte.RunEntry{{
		ID: "A", Kind: marotte.RunKindRow, State: marotte.RunRunning, Origin: marotte.RunFromPrompt, Turn: "A",
		Steerable: true, Row: &marotte.QueuedPrompt{ID: "A", Text: "A"},
	}}
	plain := &marotte.PromptCommand{Text: "more"}
	if got := marotte.VerbFor(running, marotte.InterruptSteer, sendKindOf(plain)); got != marotte.SendSteer {
		t.Fatalf("plain send beside the running reply: %q, want steer", got)
	}
	p := &marotte.PromptCommand{Text: reviewDecisionsRecord, ReviewDecisions: &marotte.ReviewDecisions{
		ReviewID: "rev-0123456789abcdef01234567", Iteration: 1, IterationBudget: 3,
		Decisions: []marotte.ReviewDecision{{FindingID: "f-0123456789abcdef", Choice: marotte.ReviewFix}},
	}}
	if got := marotte.VerbFor(running, marotte.InterruptSteer, sendKindOf(p)); got != marotte.SendQueue {
		t.Errorf("decisions send beside the running reply: %q, want queue", got)
	}
}

// A decisions send carries no display label, yet beside a running turn it waits as its own queued row and is never
// steered: a steer carrier joins rows and would lose the decisions. Delivered, the row's prompt carries KAS's
// codeReviewDecisions and no displayText, so KAS keeps the record text as the turn's display text.
func TestPromptReviewDecisions_QueueAndDeliver(t *testing.T) {
	f := newCallerFixture(t)
	f.opens.admitFirst = AdmissionBusy
	w := f.send(t, marotte.CmdPrompt, "", pageHeaders, reviewDecisionsPayload(goodReviewDecisions()))
	if w.Code != http.StatusOK {
		t.Fatalf("prompt answered %d: %s", w.Code, w.Body.String())
	}
	if len(f.steers.froms) != 0 {
		t.Errorf("a decisions send was steered into the running turn")
	}
	rows := f.queue.queued()
	if len(rows) != 1 || rows[0].ReviewDecisions == nil {
		t.Fatalf("queue = %+v, want the send as one row carrying its decisions", rows)
	}
	row := rows[0]
	if row.Label != "" || row.ReviewDecisions.ReviewID != "rev-0123456789abcdef01234567" || len(row.ReviewDecisions.Decisions) != 2 {
		t.Errorf("queued row label %q decisions %+v, want no label and the two decisions", row.Label, row.ReviewDecisions)
	}

	params, _ := buildPromptParams(t.Context(), Workspace{}, fixedSession("s"), promptOfRow(&row), "t-1", 0)
	meta, _ := params["_meta"].(map[string]any)
	kiro, _ := meta["kiro"].(map[string]any)
	raw, err := json.Marshal(kiro["codeReviewDecisions"])
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"decisions":[{"choice":"fix","findingId":"f-0123456789abcdef"},` +
		`{"choice":"respond","findingId":"f-fedcba9876543210","note":"Keep it; the caller checks first."}],` +
		`"iteration":1,"iterationBudget":3,"reviewId":"rev-0123456789abcdef01234567"}`
	if string(raw) != want {
		t.Errorf("delivered _meta.kiro.codeReviewDecisions = %s, want %s", raw, want)
	}
	if got, sent := kiro["displayText"]; sent {
		t.Errorf("delivered _meta.kiro.displayText = %v, want none", got)
	}
}
