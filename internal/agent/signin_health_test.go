package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/filemode/filemodetest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

// healthPush records every notification delivered, in order.
type healthPush struct {
	pushStub
	sent []marotte.NotificationPayload
	mu   sync.Mutex
}

func (p *healthPush) Raise(_ context.Context, _ marotte.ChatID, n *marotte.NotificationPayload, _ uint64) func(context.Context) {
	return func(context.Context) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.sent = append(p.sent, *n)
	}
}

// signInPushes is every delivered notification of the sign-in's kind.
func (p *healthPush) signInPushes() []marotte.NotificationPayload {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []marotte.NotificationPayload
	for _, n := range p.sent {
		if n.Kind == marotte.PushKindSignIn {
			out = append(out, n)
		}
	}
	return out
}

// healthHub is a runtime that answers the engine's credential asks from a vault over gateBackend, its pushes
// recorded.
type healthHub struct {
	h     *Runtime
	cs    *testChatStore
	vault *signin.Vault
	b     *gateBackend
	push  *healthPush
}

func newHealthHub(t *testing.T, opts ...Option) *healthHub {
	t.Helper()
	b := newGateBackend()
	vault := openVault(t, filemodetest.NewDisk(), b)
	p := &healthPush{}
	h, cs, _ := newTestHub(t, append([]Option{WithSignIn(vault, gateBackendID), WithPush(p)}, opts...)...)
	t.Cleanup(func() { shutdownHub(t, h) })
	return &healthHub{h: h, cs: cs, vault: vault, b: b, push: p}
}

func (s *healthHub) signIn(t *testing.T) {
	t.Helper()
	p, err := s.vault.StartSignIn(t.Context(), gateBackendID, signin.FlowParams{Flow: signin.FlowDevice})
	if err != nil {
		t.Fatalf("StartSignIn: %v", err)
	}
	// Answerable alone is already true on a second sign-in, before this one commits.
	waitUntil(t, "the sign-in to commit", func() bool {
		a := s.vault.Status(gateBackendID).SignIn
		return (a.ID > p.Attempt || a.State != signin.AttemptPending) && s.vault.Answerability(gateBackendID) == signin.Answerable
	})
	// recompute stores a move before it broadcasts it, so the ok state reads before its event is buffered, and a
	// head taken in between would count that event as the next move's.
	waitUntil(t, "the sign-in's health to reach the clients", func() bool {
		now := s.h.SignInHealth()
		if now.State != marotte.SignInOK {
			return false
		}
		return now.Version.Seq == 0 || slices.ContainsFunc(s.events(t, 0), func(e marotte.SignInHealth) bool { return e.Version == now.Version })
	})
}

// ask answers one engine credential ask, as the engine's host callback does.
func (s *healthHub) ask(t *testing.T) *marotte.RPCError {
	t.Helper()
	answer, ok := s.h.hostCallbackNow(gateCallback)
	if !ok {
		t.Fatal("the backend's host callback is not answered")
	}
	return answer(t.Context()).Err
}

// head is the replay position now, so events reads only what follows.
func (s *healthHub) head() uint64 { return s.h.bus.fanout.Position(sse.All()).Head }

// events are the signin_health payloads broadcast after since.
func (s *healthHub) events(t *testing.T, since uint64) []marotte.SignInHealth {
	t.Helper()
	return payloadsOfType[marotte.SignInHealth](t, bufferedSince(s.h, since), marotte.EventSignInHealth)
}

func statesOf(hs []marotte.SignInHealth) []marotte.SignInState {
	out := make([]marotte.SignInState, 0, len(hs))
	for _, h := range hs {
		out = append(out, h.State)
	}
	return out
}

var errProviderDown = errors.New("kiro: the token endpoint answered 500")

// failPastTheGrace makes every renewal fail, asks once, which spends the vault's answer window and marks the
// provider unreachable, then waits out the rest of the grace.
func (s *healthHub) failPastTheGrace(t *testing.T) {
	t.Helper()
	s.b.set(false, false, func() error { return errProviderDown })
	if rerr := s.ask(t); rerr == nil {
		t.Fatal("an ask was answered with every renewal failing")
	}
	time.Sleep(signInGrace)
	synctest.Wait()
}

// Renewals failing for longer than the grace, with no usable lease left, read failing from the episode's first
// failure, and the state reaches every client once.
func TestSignInHealth_RenewalsFailingPastTheGraceTurnFailing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newHealthHub(t)
		s.signIn(t)
		head := s.head()
		s.b.set(false, false, func() error { return errProviderDown })
		first := time.Now()
		if rerr := s.ask(t); rerr == nil {
			t.Fatal("an ask was answered with every renewal failing")
		}
		synctest.Wait()
		if got := s.h.SignInHealth().State; got != marotte.SignInOK {
			t.Errorf("state %v after the first failure, inside the grace = %q, want ok", time.Since(first), got)
		}

		time.Sleep(signInGrace)
		synctest.Wait()

		got := s.h.SignInHealth()
		if got.State != marotte.SignInFailing || got.Cause != marotte.SignInCauseProviderUnreachable {
			t.Errorf("health past the grace = %s/%s, want failing/provider_unreachable", got.State, got.Cause)
		}
		if got.Since == nil || !got.Since.Equal(first) {
			t.Errorf("Since = %v, want the first failed renewal at %v", got.Since, first)
		}
		evs := s.events(t, head)
		if len(evs) != 1 || evs[0].State != marotte.SignInFailing || evs[0].Version != got.Version {
			t.Errorf("signin_health events = %+v, want exactly one carrying %+v", evs, got)
		}
	})
}

// The next usable renewal ends the episode: the state reads ok again, every client is told, and the end is logged
// with how long it lasted.
func TestSignInHealth_ASuccessfulRenewalClearsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newHealthHub(t)
		s.signIn(t)
		logs := captureLogs(t)
		s.failPastTheGrace(t)
		if got := s.h.SignInHealth().State; got != marotte.SignInFailing {
			t.Fatalf("Setup: state = %q, want failing", got)
		}
		head := s.head()

		s.b.set(false, false, nil)
		time.Sleep(time.Minute)
		synctest.Wait()

		if got := s.h.SignInHealth(); got.State != marotte.SignInOK || got.Cause != "" || got.Since != nil {
			t.Errorf("health after a usable renewal = %+v, want ok with no cause or since", got)
		}
		if got := statesOf(s.events(t, head)); !slices.Equal(got, []marotte.SignInState{marotte.SignInOK}) {
			t.Errorf("signin_health states after the recovery = %v, want [ok]", got)
		}
		var ends []string
		for line := range strings.Lines(logs.String()) {
			if strings.Contains(line, `"msg":"sign-in health: the Kiro sign-in works again"`) {
				ends = append(ends, line)
			}
		}
		if len(ends) != 1 || !strings.Contains(ends[0], `"duration":`) || !strings.Contains(ends[0], `"from":"failing"`) {
			t.Errorf("end lines = %q, want exactly one naming the state it ended and its duration", ends)
		}
	})
}

// A blip shorter than the grace shows nothing: neither failures the cached token still covers, nor a lease too short
// to use that a usable one replaces in time.
func TestSignInHealth_ABlipUnderTheGraceShowsNothing(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, s *healthHub){
		"failures while the token is still served": func(t *testing.T, s *healthHub) {
			s.b.set(false, true, func() error { return errProviderDown })
			if rerr := s.ask(t); rerr != nil {
				t.Fatalf("an ask the cached token covers = %v, want an answer", rerr)
			}
			s.b.set(false, true, nil)
			if rerr := s.ask(t); rerr != nil {
				t.Fatalf("an ask after the provider came back = %v, want an answer", rerr)
			}
		},
		"a short lease replaced inside the grace": func(t *testing.T, s *healthHub) {
			s.b.set(false, false, nil)
			s.b.setShort(true)
			if rerr := s.ask(t); rerr == nil {
				t.Fatal("an ask on a short lease was answered")
			}
			if a := s.vault.Answerability(gateBackendID); a != signin.ProviderUnreachable {
				t.Fatalf("Setup: answerability after a short lease = %v, want provider_unreachable", a)
			}
			s.b.setShort(false)
			if rerr := s.ask(t); rerr != nil {
				t.Fatalf("an ask after a usable lease = %v, want an answer", rerr)
			}
		},
	}
	for name, blip := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newHealthHub(t)
				s.signIn(t)
				head := s.head()

				blip(t, s)
				time.Sleep(2 * signInGrace)
				synctest.Wait()

				if got := s.h.SignInHealth().State; got != marotte.SignInOK {
					t.Errorf("state after the blip = %q, want ok", got)
				}
				if evs := s.events(t, head); len(evs) != 0 {
					t.Errorf("signin_health events = %+v, want none", evs)
				}
				if n := len(s.push.signInPushes()); n != 0 {
					t.Errorf("sign-in pushes = %d, want none", n)
				}
			})
		})
	}
}

// A definite refusal reads signed_out at once, with no grace; a sign-out the person asked for reads none, and a turn
// the engine failed for the outage is the outage.
func TestSignInHealth_ADefiniteRefusalGivesSignedOut(t *testing.T) {
	t.Parallel()
	t.Run("the identity provider rejects the renewal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			head := s.head()
			s.b.set(false, false, func() error { return signin.ErrRejected })
			if rerr := s.ask(t); rerr == nil {
				t.Fatal("a rejected renewal was answered")
			}
			synctest.Wait()
			got := s.h.SignInHealth()
			if got.State != marotte.SignInSignedOut || got.Cause != marotte.SignInCauseRejected || got.Since == nil {
				t.Errorf("health after a rejected renewal = %+v, want signed_out/rejected with a since", got)
			}
			if got := statesOf(s.events(t, head)); !slices.Equal(got, []marotte.SignInState{marotte.SignInSignedOut}) {
				t.Errorf("signin_health states = %v, want [signed_out]", got)
			}
			s.b.set(true, true, nil)
			s.signIn(t)
		})
	})
	t.Run("Kiro refuses a credential while the provider answers", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			s.h.NoteEngineRefusal(marotte.FailureKindSignIn)
			synctest.Wait()
			if got := s.h.SignInHealth(); got.State != marotte.SignInSignedOut || got.Cause != marotte.SignInCauseRefused {
				t.Errorf("health after an engine refusal = %s/%s, want signed_out/refused", got.State, got.Cause)
			}
			if !s.h.SignInRefused() {
				t.Error("SignInRefused = false after an engine refusal, want true")
			}
			s.h.NoteEngineAccepted()
			synctest.Wait()
			if got := s.h.SignInHealth().State; got != marotte.SignInOK || s.h.SignInRefused() {
				t.Errorf("state after an accepted turn = %q (refused %v), want ok", got, s.h.SignInRefused())
			}
		})
	})
	t.Run("a sign-out the person asked for", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			if got := s.h.SignInHealth().State; got != marotte.SignInNone {
				t.Errorf("state with no account = %q, want none", got)
			}
			s.signIn(t)
			if err := s.vault.SignOut(gateBackendID); err != nil {
				t.Fatalf("SignOut: %v", err)
			}
			synctest.Wait()
			if got := s.h.SignInHealth().State; got != marotte.SignInNone {
				t.Errorf("state after a sign-out = %q, want none", got)
			}
			if n := len(s.push.signInPushes()); n != 0 {
				t.Errorf("sign-in pushes = %d, want none for a sign-out the person asked for", n)
			}
		})
	})
	t.Run("a refusal whose close names no sign-in cause", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			s.h.NoteEngineRefusal("")
			synctest.Wait()
			if got := s.h.SignInHealth().State; got != marotte.SignInOK || s.h.SignInRefused() {
				t.Errorf("state = %q (refused %v), want ok: nothing says whose refusal it was", got, s.h.SignInRefused())
			}
		})
	})
	t.Run("a turn failed for the outage while the provider is down", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			s.failPastTheGrace(t)
			s.h.NoteEngineRefusal(marotte.FailureKindSignInUnreachable)
			synctest.Wait()
			if got := s.h.SignInHealth(); got.State != marotte.SignInFailing || got.Cause != marotte.SignInCauseProviderUnreachable {
				t.Errorf("health = %s/%s, want failing/provider_unreachable: the refusal is the outage's", got.State, got.Cause)
			}
		})
	})
}

// stepAuthError opens a workflow step on a fresh run log, feeds it the auth-class display_error KAS shows when Kiro
// refuses the step's credential, then ends its KAS turn with stop.
func (s *healthHub) stepAuthError(t *testing.T, stop marotte.StopReason) {
	t.Helper()
	s.h.runs.useLog(newRunLog(testsupport.ChatDB(t, t.TempDir())))
	step := &translate.RunStep{RunID: gateRunID, NodePath: workflow.PathKey([]string{gateRunID, "review"}), SessionID: "step-session-a"}
	if _, _, err := s.h.runs.log.open(t.Context(), step, parkChat); err != nil {
		t.Fatalf("Setup: open the step: %v", err)
	}
	if !s.h.runs.RunStepError(gateRunID, step.NodePath, marotte.EngineError{ErrorType: "TokenInvalidError", RetryErrorType: "CLIENT_ERROR"}) {
		t.Fatal("Setup: the display_error found no open turn")
	}
	if !s.h.runs.RunStopReason(gateRunID, step.NodePath, stop) {
		t.Fatal("Setup: the turn_end found no open turn")
	}
	synctest.Wait()
}

// stepRefused is a step whose KAS turn Kiro failed on a refused credential.
func (s *healthHub) stepRefused(t *testing.T) { s.stepAuthError(t, marotte.StopReasonError) }

// A workflow step Kiro refuses a credential for reaches every surface a chat turn's refusal does, and clears by the
// same rules: an accepted turn or an account change.
func TestSignInHealth_AStepRefusalReportsAsAChatRefusalDoes(t *testing.T) {
	t.Parallel()
	t.Run("an accepted chat turn clears it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			head := s.head()
			s.stepRefused(t)
			if got := s.h.SignInHealth(); got.State != marotte.SignInSignedOut || got.Cause != marotte.SignInCauseRefused {
				t.Errorf("health after a step refusal = %s/%s, want signed_out/refused", got.State, got.Cause)
			}
			if !s.h.SignInRefused() {
				t.Error("SignInRefused = false after a step refusal, want true")
			}
			if got := statesOf(s.events(t, head)); !slices.Equal(got, []marotte.SignInState{marotte.SignInSignedOut}) {
				t.Errorf("signin_health states = %v, want [signed_out]", got)
			}
			if p := s.push.signInPushes(); len(p) != 1 {
				t.Errorf("sign-in pushes = %d, want 1", len(p))
			}
			s.h.NoteEngineAccepted()
			synctest.Wait()
			if got := s.h.SignInHealth().State; got != marotte.SignInOK || s.h.SignInRefused() {
				t.Errorf("state after an accepted turn = %q (refused %v), want ok", got, s.h.SignInRefused())
			}
		})
	})
	t.Run("a new sign-in clears it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			s.stepRefused(t)
			if !s.h.SignInRefused() {
				t.Fatal("Setup: SignInRefused = false after a step refusal")
			}
			s.signIn(t)
			if s.h.SignInRefused() {
				t.Error("SignInRefused = true after a new sign-in, want the account change to void it")
			}
		})
	})
	t.Run("a display_error on a step turn that recovers is no refusal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			head := s.head()
			s.stepAuthError(t, marotte.StopReasonEndTurn)
			if got := s.h.SignInHealth(); got.State != marotte.SignInOK || s.h.SignInRefused() {
				t.Errorf("health = %s/%s (refused %v), want ok: the step's turn ended end_turn", got.State, got.Cause, s.h.SignInRefused())
			}
			if got := statesOf(s.events(t, head)); len(got) != 0 {
				t.Errorf("signin_health states = %v, want none", got)
			}
			if p := s.push.signInPushes(); len(p) != 0 {
				t.Errorf("sign-in pushes = %d, want 0", len(p))
			}
		})
	})
	t.Run("a step failed for the outage while the provider is down", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			s.failPastTheGrace(t)
			s.stepRefused(t)
			if got := s.h.SignInHealth(); got.State != marotte.SignInFailing || got.Cause != marotte.SignInCauseProviderUnreachable {
				t.Errorf("health = %s/%s, want failing/provider_unreachable: the refusal is the outage's", got.State, got.Cause)
			}
			if s.h.SignInRefused() {
				t.Error("SignInRefused = true for the outage's refusal, want false")
			}
			s.b.set(false, false, nil)
			time.Sleep(time.Minute)
			synctest.Wait()
			if got := s.h.SignInHealth(); got.State != marotte.SignInOK || got.Cause != "" || s.h.SignInRefused() {
				t.Errorf("health after the recovery = %s/%q (refused %v), want ok with no cause", got.State, got.Cause, s.h.SignInRefused())
			}
		})
	})
	t.Run("an outage that ended before the step opened is not its cause", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newHealthHub(t)
			s.signIn(t)
			s.failPastTheGrace(t)
			s.b.set(false, false, nil)
			time.Sleep(time.Minute)
			synctest.Wait()
			if rerr := s.ask(t); rerr != nil {
				t.Fatalf("Setup: an ask after the recovery = %v, want served", rerr)
			}
			s.stepRefused(t)
			if got := s.h.SignInHealth(); got.State != marotte.SignInSignedOut || got.Cause != marotte.SignInCauseRefused {
				t.Errorf("health = %s/%s, want signed_out/refused: Kiro refused a credential served after the outage", got.State, got.Cause)
			}
		})
	})
}

// One push per episode: entering failing sends one, nothing more while it lasts or when it turns into a sign-out,
// and only a recovery re-arms it.
func TestSignInHealth_OnePushPerEpisode(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newHealthHub(t)
		s.signIn(t)
		s.failPastTheGrace(t)
		pushes := s.push.signInPushes()
		if len(pushes) != 1 {
			t.Fatalf("sign-in pushes on entering failing = %d, want 1", len(pushes))
		}
		if p := pushes[0]; p.PushSubject != (marotte.PushSubject{}) || p.ChatID != "" ||
			!strings.HasPrefix(p.Body, "Kiro sign-in is failing") {
			t.Errorf("push = %+v, want a workspace notice saying the sign-in is failing", p)
		}

		if rerr := s.ask(t); rerr == nil {
			t.Fatal("an ask was answered during the outage")
		}
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		if n := len(s.push.signInPushes()); n != 1 {
			t.Errorf("sign-in pushes while the outage lasts = %d, want still 1", n)
		}

		s.b.set(false, false, nil)
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := s.h.SignInHealth().State; got != marotte.SignInOK {
			t.Fatalf("Setup: state after the recovery = %q, want ok", got)
		}
		// A fresh account's record, since gateBackend counts a renewed one fresh forever.
		s.signIn(t)
		s.failPastTheGrace(t)
		if n := len(s.push.signInPushes()); n != 2 {
			t.Errorf("sign-in pushes after a second episode = %d, want 2", n)
		}

		s.b.set(false, false, func() error { return signin.ErrRejected })
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := s.h.SignInHealth().State; got != marotte.SignInSignedOut {
			t.Fatalf("Setup: state after a rejected reprobe = %q, want signed_out", got)
		}
		if n := len(s.push.signInPushes()); n != 2 {
			t.Errorf("sign-in pushes after failing turned signed_out = %d, want still 2", n)
		}
	})
}

// With an API key the vault answers nothing the engine uses, so only the engine's own refusals move the state.
func TestSignInHealth_APIKeyReadsOnlyEngineRefusals(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newHealthHub(t, WithAPIKey(true))
		if got := s.h.SignInHealth().State; got != marotte.SignInOK {
			t.Errorf("state with an API key = %q, want ok", got)
		}
		if _, err := s.vault.StartSignIn(t.Context(), gateBackendID, signin.FlowParams{Flow: signin.FlowDevice}); err != nil {
			t.Fatalf("StartSignIn: %v", err)
		}
		waitUntil(t, "the sign-in to commit", func() bool { return s.vault.Answerability(gateBackendID) == signin.Answerable })
		s.b.set(false, false, func() error { return signin.ErrRejected })
		if s.vault.Answer(t.Context(), s.vault.Admit(gateBackendID)).Err == nil {
			t.Fatal("a rejected renewal was answered")
		}
		synctest.Wait()
		if got := s.h.SignInHealth().State; got != marotte.SignInOK {
			t.Errorf("state after the vault's record lapsed = %q, want ok: the API key signs the engine in", got)
		}

		s.h.NoteEngineRefusal(marotte.FailureKindAPIKeyRefused)
		synctest.Wait()
		if got := s.h.SignInHealth(); got.State != marotte.SignInSignedOut || got.Cause != marotte.SignInCauseAPIKeyRefused {
			t.Errorf("health after an engine refusal = %s/%s, want signed_out/api_key_refused", got.State, got.Cause)
		}
		if p := s.push.signInPushes(); len(p) != 1 || !strings.Contains(p[0].Body, "KIRO_API_KEY") {
			t.Errorf("sign-in pushes = %+v, want one naming the KIRO_API_KEY to replace", p)
		}
		s.h.NoteEngineAccepted()
		synctest.Wait()
		if got := s.h.SignInHealth().State; got != marotte.SignInOK {
			t.Errorf("state after an accepted turn = %q, want ok", got)
		}
	})
}

// However the moves interleave, the gauge reads the state the last move left.
func TestSignInHealth_TheGaugeFollowsTheLastMove_Concurrent(t *testing.T) {
	if !testsupport.Alone(t) {
		return
	}
	s := newHealthHub(t, WithAPIKey(true))
	for round := range 200 {
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Go(func() {
				if (i+round)%2 == 0 {
					s.h.NoteEngineRefusal(marotte.FailureKindAPIKeyRefused)
				} else {
					s.h.NoteEngineAccepted()
				}
			})
		}
		wg.Wait()
		want := s.h.SignInHealth().State
		for _, st := range []marotte.SignInState{marotte.SignInOK, marotte.SignInSignedOut} {
			v := testsupport.MetricValue(t, `marotte_signin_state{state="`+string(st)+`"}`)
			if (v == 1) != (st == want) {
				t.Fatalf("round %d: marotte_signin_state{state=%q} = %v with the state %q", round, st, v, want)
			}
		}
	}
}
