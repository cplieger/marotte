package agent

import (
	"strings"
	"testing"
)

// A refused run step reroutes through another allowed way and continues, rather than stopping on the refusal.
func TestUnattendedNotes_RerouteInsteadOfStop(t *testing.T) {
	t.Parallel()
	note := unattendedRejectionReason
	if !strings.HasSuffix(note, refusedAskNext) {
		t.Errorf("run floor's note = %q, want it to end on the shared reroute ending %q", note, refusedAskNext)
	}
	if want := "find another allowed way and continue."; !strings.HasSuffix(note, want) {
		t.Errorf("run floor's note = %q, want it to end on the ruled words %q", note, want)
	}
	for _, want := range []string{"Do not reach the refused effect", "name the exact step a person would run"} {
		if !strings.Contains(note, want) {
			t.Errorf("run floor's note = %q, want it to say %q", note, want)
		}
	}
	if strings.Contains(strings.ToLower(note), "stop") {
		t.Errorf("run floor's note = %q, want no instruction to stop", note)
	}
}
