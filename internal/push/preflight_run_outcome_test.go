package push

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// The run_outcome switch has to reach the SEND gate, not just the settings file: a
// kind whose preference is not consulted by preflightSend is a toggle that changes
// nothing. preflightSend is read directly because its two answers are the contract
// (nil means do not send, a non-nil slice means every gate passed), and Send folds
// that decision into a fan-out no assertion can see through.
func TestPreflightSend_HonoursTheRunOutcomePreference(t *testing.T) {
	for name, tc := range map[string]struct {
		enabled  bool
		wantSend bool
	}{
		"off": {enabled: false, wantSend: false},
		"on":  {enabled: true, wantSend: true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newService(t.Context(), t)
			t.Cleanup(s.Close)
			s.SetPreferences(map[marotte.PushKind]bool{marotte.PushKindRunOutcome: tc.enabled})

			v := s.preflightSend(marotte.PushKindRunOutcome, marotte.RunSubject("wf_x"))

			if got := v.pushable; got != tc.wantSend {
				t.Errorf("preflightSend(run_outcome) sends = %v with the preference %v, want %v",
					got, tc.enabled, tc.wantSend)
			}
		})
	}
}
