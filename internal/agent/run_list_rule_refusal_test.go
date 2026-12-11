package agent

import (
	"testing"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// A rule's row whose launch was refused because its event is withdrawn (its Bot paused, or the event gone from its
// rule's queue) leaves the list: it is neither paused for a resend nor taken again.
func TestRunList_ARowWhoseRuleEventWasWithdrawnLeavesTheList(t *testing.T) {
	t.Parallel()
	w := newTableWorld()
	w.doorFrom("d", "Check.", &marotte.Caller{Kind: marotte.CallerKindRule, Label: "Tidy", Rule: "r1", Event: "every:t1:1", Depth: 1})
	w.wantOrder(t, "taken", "d:starting")
	w.l.takeEffects()
	token := w.entry(t, "d").res.Token
	w.held = false
	w.l.reservationReleased(token)
	err := command.ErrRuleEventWithdrawn
	w.l.launched("d", token, "", launchRefusalOf("", err), err)
	w.advance()
	w.wantOrder(t, "after the refusal", "")
	if fx := w.l.takeEffects(); len(fx.launch) != 0 {
		t.Errorf("after the refusal the list launched %d entries, want none", len(fx.launch))
	}
}
