package agent

import (
	"strings"
	"testing"
)

// A refused run step finishes what it can by another allowed path, rather than stopping on the refusal.
func TestUnattendedNotes_RerouteInsteadOfStop(t *testing.T) {
	t.Parallel()
	note := unattendedRejectionReason
	if !strings.HasSuffix(note, refusedAskNext) {
		t.Errorf("run floor's note = %q, want it to end on the shared reroute ending %q", note, refusedAskNext)
	}
	for _, want := range []string{"another allowed path", "does not reach the same effect", "finish what you can"} {
		if !strings.Contains(note, want) {
			t.Errorf("run floor's note = %q, want it to say %q", note, want)
		}
	}
	if strings.Contains(strings.ToLower(note), "stop") {
		t.Errorf("run floor's note = %q, want no instruction to stop", note)
	}
}
