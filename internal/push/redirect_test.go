package push

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// hostRouter sends each request to the in-memory test server registered for its host, so a
// redirect between two allowlisted push hosts reaches a second server.
type hostRouter map[string]http.RoundTripper

func (h hostRouter) RoundTrip(req *http.Request) (*http.Response, error) {
	rt, ok := h[req.URL.Host]
	if !ok {
		return nil, errors.New("hostRouter: no server for " + req.URL.Host)
	}
	return rt.RoundTrip(req)
}

// newRoutedPushService builds a Service that keeps New's CheckRedirect and reaches each
// host's in-memory server through routes.
func newRoutedPushService(t *testing.T, routes hostRouter) *Service {
	t.Helper()
	s := New(context.Background(), t.TempDir(), testSubject)
	t.Cleanup(s.Close)
	s.client.Transport = routes
	return s
}

func pushTo(t *testing.T, s *Service, endpoint string) (int, error) {
	t.Helper()
	meta := pushMeta{kind: marotte.PushKindAgentFinished, topic: "redirect"}
	code, _, err := s.push(t.Context(), pushSubscriptionWithValidKeys(t, endpoint), []byte(`{}`), meta, time.Minute)
	return code, err
}

// TestPushRedirectCarriesNoEndpoint pins that a push service's redirect does not hand the
// subscription endpoint, a capability URL, to the redirect target.
func TestPushRedirectCarriesNoEndpoint(t *testing.T) {
	const (
		token    = "capability-token-0123456789"
		endpoint = "https://fcm.googleapis.com/fcm/send/" + token
		target   = "https://updates.push.services.mozilla.com/wpush/v2/moved"
	)
	origin := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}))
	var (
		mu  sync.Mutex
		got http.Header
	)
	moved := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))

	s := newRoutedPushService(t, hostRouter{
		"fcm.googleapis.com":                origin.Client().Transport,
		"updates.push.services.mozilla.com": moved.Client().Transport,
	})

	code, err := pushTo(t, s, endpoint)
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if code != http.StatusCreated {
		t.Fatalf("status = %d, want %d from the redirect target", code, http.StatusCreated)
	}

	mu.Lock()
	defer mu.Unlock()
	if got == nil {
		t.Fatal("redirect target received no request")
	}
	if ref := got.Get("Referer"); ref != "" {
		t.Errorf("redirect target got Referer %q, want none", ref)
	}
	for name, values := range got {
		for _, v := range values {
			if strings.Contains(v, token) {
				t.Errorf("redirect target got header %s = %q, which carries the endpoint's token", name, v)
			}
		}
	}
}

// TestPushRedirectRefusesOffAllowlistHost pins that a redirect to a host outside
// pushEndpointRules fails the send before the client contacts that host.
func TestPushRedirectRefusesOffAllowlistHost(t *testing.T) {
	origin := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://push.example.net/elsewhere", http.StatusTemporaryRedirect)
	}))
	var hits atomic.Int32
	other := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	s := newRoutedPushService(t, hostRouter{
		"fcm.googleapis.com": origin.Client().Transport,
		"push.example.net":   other.Client().Transport,
	})

	if _, err := pushTo(t, s, "https://fcm.googleapis.com/fcm/send/test-token"); err == nil {
		t.Error("push followed a redirect off the allowlist, want an error")
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("off-allowlist host got %d requests, want 0", n)
	}
}

// TestPushRedirectStopsAtFiveRequests pins the hop cap: a push service redirecting forever
// gets five requests and the send fails.
func TestPushRedirectStopsAtFiveRequests(t *testing.T) {
	var hits atomic.Int32
	loop := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, r.URL.Path+"x", http.StatusTemporaryRedirect)
	}))
	s := newRoutedPushService(t, hostRouter{"fcm.googleapis.com": loop.Client().Transport})

	if _, err := pushTo(t, s, "https://fcm.googleapis.com/fcm/send/test-token"); err == nil {
		t.Error("push followed an endless redirect chain, want an error")
	}
	if n := hits.Load(); n != 5 {
		t.Errorf("push service got %d requests, want 5", n)
	}
}
