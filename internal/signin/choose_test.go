package signin

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/testsupport"
)

var twoOptions = []Option{
	{ID: "arn:one", Label: "Team one", Detail: "us-east-1"},
	{ID: "arn:two", Label: "Team two", Detail: "eu-central-1"},
}

// awaitChoices waits until the backend's attempt shows the options it asks about.
func (h *harness) awaitChoices(id BackendID) Status {
	h.t.Helper()
	var st Status
	testsupport.Eventually(h.t, "the attempt's choices", func() bool {
		st = h.v.Status(id)
		return len(st.SignIn.Choices) > 0
	})

	return st
}

func TestChoose_RefusesAnOptionNotOfferedAndAnAttemptNotWaiting(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	fb.options = twoOptions
	h := newChoosingHarness(t, time.Minute, fb)
	p, err := h.v.StartSignIn(t.Context(), "cb", FlowParams{Flow: FlowDevice})
	if err != nil {
		t.Fatal(err)
	}
	st := h.awaitChoices("cb")
	if st.SignIn.State != AttemptPending || !slices.Equal(st.SignIn.Choices, twoOptions) {
		t.Errorf("SignIn = %+v, want the attempt pending with both options", st.SignIn)
	}
	if err := h.v.Choose("cb", p.Attempt+1, "arn:two"); !errors.Is(err, errNoChoice) {
		t.Errorf("Choose for another attempt = %v, want errNoChoice", err)
	}
	if err := h.v.Choose("cb", p.Attempt, "arn:three"); !errors.Is(err, ErrUnknownChoice) {
		t.Errorf("Choose of an option not offered = %v, want ErrUnknownChoice", err)
	}
	if err := h.v.Choose("cb", p.Attempt, "arn:two"); err != nil {
		t.Fatalf("Choose = %v", err)
	}
	if err := h.v.Choose("cb", p.Attempt, "arn:one"); !errors.Is(err, errNoChoice) {
		t.Errorf("a second Choose = %v, want errNoChoice", err)
	}
	if got := <-fb.picked; got != "arn:two" {
		t.Errorf("the backend was answered %q, want arn:two", got)
	}
	if st := h.v.Status("cb"); len(st.SignIn.Choices) != 0 {
		t.Errorf("Choices after the pick = %+v, want none", st.SignIn.Choices)
	}
	fb.approvals <- approval{cred: credOf(t, h.account("alice"))}
	if st := h.settled("cb"); st.Kind != StatusSignedIn || st.SignIn.State != AttemptSignedIn {
		t.Errorf("Status = %+v, want signed in after the pick", st)
	}
	if err := h.v.Choose("ghost", p.Attempt, "arn:two"); !errors.Is(err, errUnknownBackend) {
		t.Errorf("Choose for an unknown backend = %v, want errUnknownBackend", err)
	}
}

func TestSignOut_DuringAChoiceCommitsNothing(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	fb.options = twoOptions
	h := newChoosingHarness(t, time.Minute, fb)
	p, err := h.v.StartSignIn(t.Context(), "cb", FlowParams{Flow: FlowDevice})
	if err != nil {
		t.Fatal(err)
	}
	h.awaitChoices("cb")
	if err := h.v.SignOut("cb"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-fb.pollEnded:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the choice ended with %v, want the poll's context cancelled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the sign-out left the choice waiting")
	}
	st := h.v.Status("cb")
	if want := (Attempt{ID: p.Attempt, State: attemptCancelled}); st.Kind != StatusSignedOut || !sameAttempt(st.SignIn, want) {
		t.Errorf("Status = %+v, want signed_out and the attempt cancelled with no choices", st)
	}
	if err := h.v.Choose("cb", p.Attempt, "arn:one"); !errors.Is(err, errNoChoice) {
		t.Errorf("Choose after the sign-out = %v, want errNoChoice", err)
	}
}

// An approval near the device code's expiry still leaves the whole choice wait.
func TestChoose_OutlastsTheDeviceCodesExpiry(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	fb.options = twoOptions
	fb.expiresIn = 50 * time.Millisecond
	h := newChoosingHarness(t, time.Minute, fb)
	p, err := h.v.StartSignIn(t.Context(), "cb", FlowParams{Flow: FlowDevice})
	if err != nil {
		t.Fatal(err)
	}
	h.awaitChoices("cb")
	time.Sleep(4 * fb.expiresIn)
	if err := h.v.Choose("cb", p.Attempt, "arn:one"); err != nil {
		t.Fatalf("Choose past the code's expiry = %v, want the pick taken", err)
	}
	fb.approvals <- approval{cred: credOf(t, h.account("alice"))}
	if st := h.settled("cb"); st.Kind != StatusSignedIn {
		t.Errorf("Status = %+v, want signed in", st)
	}
}

func TestChoose_TimesOutWithItsOwnText(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	fb.options = twoOptions
	h := newChoosingHarness(t, 20*time.Millisecond, fb)
	if _, err := h.v.StartSignIn(t.Context(), "cb", FlowParams{Flow: FlowDevice}); err != nil {
		t.Fatal(err)
	}
	st := h.settled("cb")
	if st.Kind != StatusSignedOut || st.SignIn.State != AttemptFailed || st.SignIn.Error != textChoiceTimeout || len(st.SignIn.Choices) != 0 {
		t.Errorf("Status = %+v, want the attempt failed with the choice's own text and no choices", st)
	}
}

// An approval near the code's expiry leaves the poll's deadline less than choiceWait after the listing.
func TestChoose_TimesOutWithItsOwnTextAtThePollsDeadline(t *testing.T) {
	fb := newFake(nil, "cb", "_test/auth/token")
	fb.options = twoOptions
	fb.expiresIn = 20 * time.Millisecond
	fb.askAfter = 150 * time.Millisecond
	h := newChoosingHarness(t, 100*time.Millisecond, fb)
	if _, err := h.v.StartSignIn(t.Context(), "cb", FlowParams{Flow: FlowDevice}); err != nil {
		t.Fatal(err)
	}
	if err := <-fb.pollEnded; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the choice ended with %v, want the poll's deadline", err)
	}
	if st := h.settled("cb"); st.SignIn.State != AttemptFailed || st.SignIn.Error != textChoiceTimeout {
		t.Errorf("Status = %+v, want the attempt failed with the choice's own text", st)
	}
}
