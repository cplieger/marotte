package forges

// A sign-in takes one deadline at its route's entry: the forge-facing half,
// the check and the save, ends durableReserve before it. A stage case reads the
// deadline the identity read's context carried and bounds the instant it was
// taken by two the test saw (the request's start and the read's arrival), never
// by how late the answer came; the lock case proves only that the answer
// arrives before the durable half's deadline.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

const (
	testTotal   = 1000 * time.Millisecond
	testReserve = 200 * time.Millisecond
)

var (
	// shortWindow is the pair a case past the window waits out.
	shortWindow = mutationDeadlines{total: testTotal, reserve: testReserve}
	// roomyWindow keeps an answering case's stages far inside its forge-facing half and
	// under forgeapi's 20 s operation bound, so the identity read carries the route's
	// deadline rather than the library's.
	roomyWindow = mutationDeadlines{total: 10 * time.Second, reserve: 2 * time.Second}
	// lockWindow ends the forge-facing half at testTotal-testReserve and the durable one
	// seconds later, so a lock wait on the wrong context answers late by seconds.
	lockWindow = mutationDeadlines{total: 10 * time.Second, reserve: 10*time.Second - (testTotal - testReserve)}
)

// deadlineHarness is a harness whose mutations take d, its forge reached by
// e's server through w.
func deadlineHarness(t *testing.T, d mutationDeadlines, w *stageWire) (*connectHarness, *grantEndpoint) {
	t.Helper()
	e := newGrantEndpoint(t, approvedAnswer)
	w.next = e.srv.Client().Transport
	h := newConnectHarness(t, forgeapi.WithWireTransport(w))
	h.m.deadlines = d
	return h, e
}

// loginAt posts a token sign-in for e and answers the instant just before the
// route ran, which no deadline it took can precede.
func (h *connectHarness) loginAt(t *testing.T, ctx context.Context, e *grantEndpoint) (*httptest.ResponseRecorder, time.Time) {
	t.Helper()
	body := fmt.Sprintf(`{"kind":"github","host":%q,"token":"ghp","web_base_url":%q,"private_addresses":true}`,
		e.host(), e.srv.URL)
	rec := httptest.NewRecorder()
	start := time.Now()
	h.mux.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, loginPath, strings.NewReader(body)))
	return rec, start
}

// settledPollAt polls grant until it answers anything but a 200 pending, and
// answers that answer and the instant just before its poll ran.
func (h *connectHarness) settledPollAt(t *testing.T, grant string) (*httptest.ResponseRecorder, time.Time) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		start := time.Now()
		rec := h.pollGrant(t, t.Context(), grant)
		if rec.Code != http.StatusOK || decodeBody(t, rec)["status"] != statePending {
			return rec, start
		}
		if time.Now().After(deadline) {
			t.Fatalf("the grant still answers pending after 10 s")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// stageWire passes every request to next and records when the identity read
// arrived and the deadline its context carried. hold keeps that read until its
// context ends, a forge that never answers; a read with no deadline is refused.
type stageWire struct {
	next     http.RoundTripper
	arrived  time.Time
	deadline time.Time
	mu       sync.Mutex
	hold     bool
}

func (w *stageWire) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/api/v3/user" {
		return w.next.RoundTrip(r)
	}
	deadline, ok := r.Context().Deadline()
	w.mu.Lock()
	w.arrived, w.deadline = time.Now(), deadline
	w.mu.Unlock()
	switch {
	case !ok:
		return nil, errors.New("stageWire: the identity read carries no deadline")
	case w.hold:
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return w.next.RoundTrip(r)
}

func (w *stageWire) read() (arrived, deadline time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.arrived, w.deadline
}

// takenBetween reports whether deadline is window after an instant in [from, to].
func takenBetween(deadline time.Time, window time.Duration, from, to time.Time) bool {
	at := deadline.Add(-window)
	return !at.Before(from) && !at.After(to)
}

func TestSignIn_OneDeadlineCoversVerifyLockAndSave(t *testing.T) {
	t.Run("a verify inside the window saves under the entry's deadline", func(t *testing.T) {
		d, w := roomyWindow, &stageWire{}
		h, e := deadlineHarness(t, d, w)
		rec, start := h.loginAt(t, t.Context(), e)
		var got LoginResult
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.ForgeID != e.id() {
			t.Fatalf("sign-in = %d %s, want 200 naming %s", rec.Code, rec.Body, e.id())
		}
		arrived, verify := w.read()
		if !takenBetween(verify, d.total-d.reserve, start, arrived) {
			t.Errorf("verify's deadline %v, want %v after an instant from the route's entry (%v) to the read (%v)",
				verify, d.total-d.reserve, start, arrived)
		}
		if rec, _ := h.stored(t, e.id()); rec.Account == "" {
			t.Errorf("the saved record names no account, want the verified one")
		}
	})
	t.Run("a verify past the window", func(t *testing.T) {
		d, w := shortWindow, &stageWire{hold: true}
		h, e := deadlineHarness(t, d, w)
		rec, start := h.loginAt(t, t.Context(), e)
		if body := decodeBody(t, rec); rec.Code != http.StatusGatewayTimeout || body["code"] != codeSignInTimedOut {
			t.Errorf("sign-in = %d %v, want 504 %s", rec.Code, body, codeSignInTimedOut)
		}
		if arrived, verify := w.read(); !takenBetween(verify, d.total-d.reserve, start, arrived) {
			t.Errorf("verify ended at %v, want %v after an instant from the route's entry (%v) to the read (%v)",
				verify, d.total-d.reserve, start, arrived)
		}
		h.assertNothingStored(t, e.srv.URL)
	})
	t.Run("a lock held past the window", func(t *testing.T) {
		d, w := lockWindow, &stageWire{}
		h, e := deadlineHarness(t, d, w)
		unlock, err := h.m.locks.Lock(t.Context(), e.id())
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		rec, _ := h.loginAt(t, t.Context(), e)
		answered := time.Now()
		if body := decodeBody(t, rec); rec.Code != http.StatusConflict || body["code"] != codeConnectionBusy {
			t.Errorf("sign-in behind a held lock = %d %v, want 409 %s", rec.Code, body, codeConnectionBusy)
		}
		// verify's deadline is the lock's too; the durable half's comes d.reserve later.
		if _, verify := w.read(); !answered.Before(verify.Add(d.reserve)) {
			t.Errorf("the answer came at %v, want it before the durable half's deadline %v",
				answered, verify.Add(d.reserve))
		}
		h.assertNothingStored(t, e.srv.URL)
	})
	t.Run("a token sign-in the browser leaves mid-verify", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		h, e := deadlineHarness(t, roomyWindow, &stageWire{})
		e.mu.Lock()
		e.onUser = cancel
		e.mu.Unlock()
		h.loginAt(t, ctx, e)
		h.assertNothingStored(t, e.srv.URL)
	})
	t.Run("a device grant answering inside the window", func(t *testing.T) {
		d, w := roomyWindow, &stageWire{}
		h, e := deadlineHarness(t, d, w)
		grant := h.startGrant(t, e)
		rec, start := h.settledPollAt(t, grant)
		if body := decodeBody(t, rec); body["status"] != stateComplete || body["forge_id"] != e.id() {
			t.Fatalf("poll = %d %v, want complete naming %s", rec.Code, body, e.id())
		}
		if arrived, verify := w.read(); !takenBetween(verify, d.total-d.reserve, start, arrived) {
			t.Errorf("verify's deadline %v, want %v after an instant from the saving poll's entry (%v) to the read (%v)",
				verify, d.total-d.reserve, start, arrived)
		}
	})
	t.Run("a device sign-in past the window stays pollable", func(t *testing.T) {
		d, w := shortWindow, &stageWire{hold: true}
		h, e := deadlineHarness(t, d, w)
		grant := h.startGrant(t, e)
		rec, start := h.settledPollAt(t, grant)
		if body := decodeBody(t, rec); rec.Code != http.StatusGatewayTimeout || body["code"] != codeSignInTimedOut {
			t.Errorf("poll = %d %v, want 504 %s: a sign-in the grant survives answers non-2xx", rec.Code, body, codeSignInTimedOut)
		}
		if arrived, verify := w.read(); !takenBetween(verify, d.total-d.reserve, start, arrived) {
			t.Errorf("verify ended at %v, want %v after an instant from the poll's entry (%v) to the read (%v)",
				verify, d.total-d.reserve, start, arrived)
		}
		w.mu.Lock()
		w.hold = false
		w.mu.Unlock()
		if body := decodeBody(t, h.pollGrant(t, t.Context(), grant)); body["status"] != stateComplete {
			t.Errorf("the next poll = %v, want complete: connect holds the grant until a save commits", body)
		}
	})
}
