package agent

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// ruleDoor is a rule's prompt for event through the notify door, as the rule engine delivers it.
func (w *tableWorld) ruleDoor(id, event string) {
	w.doorFrom(id, "[rule] "+id, &marotte.Caller{
		Kind: marotte.CallerKindRule, Label: "nightly", Rule: "r-1", Event: event, Depth: 1,
	})
}

// A rule's turn is one marotte starts on its own, so it waits out the model gate as a wake does: held pending at its
// place, a person's row behind it taken instead, and taken once the gate admits.
func TestRunList_TheModelGateHoldsARulesTake(t *testing.T) {
	t.Parallel()
	open := time.Unix(1_800_000_030, 0)
	var asked []string
	admit := false
	w := newTableWorld()
	w.gate = func(e *runEntry) (bool, time.Time) {
		asked = append(asked, e.id)
		return admit, open
	}
	w.ruleDoor("r", "ev-1")
	if got := w.order(); got != "r:pending" {
		t.Fatalf("a held rule prompt = %q, want pending", got)
	}
	if fx := w.l.takeEffects(); !fx.gateAt.Equal(open) {
		t.Errorf("gateAt = %v, want %v", fx.gateAt, open)
	}
	w.user("m-b", marotte.RunWantPrompt)
	if got := w.order(); got != "m-b:starting r:pending" {
		t.Errorf("with the rule prompt held, the list = %q, want the person's row taken", got)
	}
	w.running("m-b")
	admit = true
	w.closed("m-b", listClose{outcome: marotte.TurnOutcomeCompleted, clean: true})
	if got := w.order(); got != "r:starting" {
		t.Errorf("once the gate admits, the list = %q, want the rule prompt taken", got)
	}
	if !slices.Contains(asked, "r") || slices.Contains(asked, "m-b") {
		t.Errorf("the gate was asked for %v, want the rule prompt alone", asked)
	}
}

// A Run now press is the person's own request, so its prompt is never held by the model gate.
func TestRunList_ARunNowPressPassesTheModelGate(t *testing.T) {
	t.Parallel()
	var asked []string
	w := newTableWorld()
	w.gate = func(e *runEntry) (bool, time.Time) {
		asked = append(asked, e.id)
		return false, time.Unix(1_800_000_030, 0)
	}
	w.gateStart = w.gate
	w.ruleDoor("r", "manual:op-1")
	if got := w.order(); got != "r:starting" {
		t.Errorf("a Run now prompt with the gate shut = %q, want it taken", got)
	}
	if len(asked) != 0 {
		t.Errorf("the gate was asked for %v, want nothing", asked)
	}
}
