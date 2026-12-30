package push

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

const (
	presentEP = "https://fcm.googleapis.com/fcm/send/present-device"
	goneEP    = "https://fcm.googleapis.com/fcm/send/gone-device"
)

// filteredService is a Service on the in-memory test server with a presence table
// on a fake clock, holding a subscription for each of the two endpoints above.
func filteredService(t *testing.T, h http.Handler) (*Service, *presenceClock) {
	t.Helper()
	clock := &presenceClock{at: time.Unix(1_700_000_000, 0)}
	presence := newPresenceAt(clock)
	srv := httptest.NewTestServer(t, h)
	client := srv.Client()
	s := New(context.Background(), t.TempDir(), testSubject, WithPresence(presence))
	t.Cleanup(s.Close)
	s.client = client
	s.Subscribe(pushSubscriptionWithValidKeys(t, presentEP))
	s.Subscribe(pushSubscriptionWithValidKeys(t, goneEP))
	return s, clock
}

// resetDebounce lets a second Raise about the same subject through the 5 s window
// so a test can observe two consecutive decisions.
func resetDebounce(s *Service) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.lastPush)
}

func TestRaise_SkipsAPresentProfileAndPushesTheGoneOne(t *testing.T) {
	h := &recordingHandler{}
	s, _ := filteredService(t, h)
	s.presence.Observe(connected(tagOf(presentEP)))
	capLog := capture.Default(t)

	send(t, s, &marotte.NotificationPayload{PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindPermission, Title: "title", Body: "body"})

	got := h.snapshot()
	if len(got) != 1 || !strings.HasSuffix(goneEP, got[0].path) {
		t.Fatalf("deliveries = %+v, want exactly one, to the gone device", got)
	}
	if n := s.Suppressed(marotte.PushKindPermission); n != 1 {
		t.Errorf("Suppressed(permission) = %d, want 1", n)
	}
	if n := capLog.CountExact("push: accepted"); n != 1 {
		t.Errorf("Info %q lines = %d, want exactly one", "push: accepted", n)
	}
	if n := capLog.CountExact("push: delivered"); n != 0 {
		t.Errorf("Info %q lines = %d, want none: a 2xx means the push service accepted it", "push: delivered", n)
	}
	if tag, _ := capLog.AttrValue("push: accepted", "tag"); tag != tagOf(goneEP) {
		t.Errorf("accepted line tag = %q, want %q", tag, tagOf(goneEP))
	}
	if tag, _ := capLog.AttrValue("push: suppressed, profile present", "tag"); tag != tagOf(presentEP) {
		t.Errorf("suppressed line tag = %q, want %q", tag, tagOf(presentEP))
	}
	if kind, _ := capLog.AttrValue("push: suppressed, profile present", "kind"); kind != string(marotte.PushKindPermission) {
		t.Errorf("suppressed line kind = %q, want %q", kind, marotte.PushKindPermission)
	}
	for _, r := range capLog.Records() {
		r.Attrs(func(a slog.Attr) bool {
			if strings.Contains(a.Value.String(), "fcm.googleapis.com") {
				t.Errorf("log attr %s=%q names an endpoint", a.Key, a.Value.String())
			}
			return true
		})
	}
}

func TestRaise_EveryProfilePresentSendsNothing(t *testing.T) {
	h := &recordingHandler{}
	s, _ := filteredService(t, h)
	s.presence.Observe(connected(tagOf(presentEP)))
	s.presence.Observe(connected(tagOf(goneEP)))

	send(t, s, &marotte.NotificationPayload{PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindAgentFinished, Title: "title", Body: "body"})

	if got := h.snapshot(); len(got) != 0 {
		t.Errorf("deliveries = %+v, want none", got)
	}
	if n := s.Suppressed(marotte.PushKindAgentFinished); n != 2 {
		t.Errorf("Suppressed(agent_finished) = %d, want 2", n)
	}
	if !s.HasSubscribers() {
		t.Error("a suppressed send pruned the subscriptions")
	}
}

// The PR poller raises through the same ledger, so its kind is held for a present profile too. The kind is switched
// on first because it defaults off and the preference gate would drop it earlier.
func TestRaise_FiltersThePollersKindToo(t *testing.T) {
	h := &recordingHandler{}
	s, _ := filteredService(t, h)
	s.SetPreferences(map[marotte.PushKind]bool{marotte.PushKindPRStatus: true})
	s.presence.Observe(connected(tagOf(presentEP)))

	send(t, s, &marotte.NotificationPayload{Key: "pr:x", Kind: marotte.PushKindPRStatus, Title: "checks", Body: "green"})

	got := h.snapshot()
	if len(got) != 1 || !strings.HasSuffix(goneEP, got[0].path) {
		t.Errorf("deliveries = %+v, want exactly one, to the gone device", got)
	}
	if n := s.Suppressed(marotte.PushKindPRStatus); n != 1 {
		t.Errorf("Suppressed(pr_status) = %d, want 1", n)
	}
}

// Without a table every subscription is pushed: the fail-open direction.
func TestRaise_WithoutPresenceSendsToEveryone(t *testing.T) {
	h := &recordingHandler{}
	s := newServiceOnTestServer(t, h)
	s.Subscribe(pushSubscriptionWithValidKeys(t, presentEP))
	s.Subscribe(pushSubscriptionWithValidKeys(t, goneEP))

	send(t, s, &marotte.NotificationPayload{PushSubject: marotte.ChatSubject("c1"), Kind: marotte.PushKindPermission, Title: "title", Body: "body"})

	if got := h.snapshot(); len(got) != 2 {
		t.Errorf("deliveries = %+v, want both", got)
	}
	if n := s.Suppressed(marotte.PushKindPermission); n != 0 {
		t.Errorf("Suppressed(permission) with no table = %d, want 0", n)
	}
}
