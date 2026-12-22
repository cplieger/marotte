package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/toolbelt/v3/pin"
)

// TestKiroReasonTextIsTheClientContract pins the four reason literals runtime-health.ts keys
// on (change STATES there in the same commit), and that an unknown reason reads as blocking.
func TestKiroReasonTextIsTheClientContract(t *testing.T) {
	tests := map[pin.Reason]string{
		pin.ReasonReady:       "",
		pin.ReasonInstalling:  "kiro-cli installing",
		pin.ReasonRetrying:    "kiro-cli install retrying",
		pin.ReasonUnavailable: "kiro-cli unavailable",
		pin.ReasonAssertion:   "kiro-cli required settings not enforced",
	}
	for why, want := range tests {
		if got := kiroReasonText(why); got != want {
			t.Errorf("kiroReasonText(%s) = %q, want %q (runtime-health.ts keys its banner copy on this literal)", why, got, want)
		}
	}
	unknown := pin.Reason(200)
	if got := kiroReasonText(unknown); got != reasonUnavailable {
		t.Errorf("kiroReasonText(unknown) = %q, want %q: an unnameable state still blocks chats", got, reasonUnavailable)
	}
	for why, want := range tests {
		if why == pin.ReasonReady {
			continue
		}
		if !strings.HasPrefix(want, "kiro-cli") {
			t.Errorf("reason %q does not carry the kiro-cli prefix the client matches on", want)
		}
	}
}

// TestHandleKiroRescanReportsTheResultingReadiness pins the repair hook's two answers.
func TestHandleKiroRescanReportsTheResultingReadiness(t *testing.T) {
	tests := map[string]struct {
		ok         bool
		rescanErr  error
		ready      func() (bool, pin.Reason)
		wantStatus int
		wantBody   string
	}{
		"a successful rescan reports ok": {
			ok:         true,
			ready:      func() (bool, pin.Reason) { return true, pin.ReasonReady },
			wantStatus: http.StatusOK,
			wantBody:   `{"status":"ok"}`,
		},
		"a failed rescan carries the manager's reason": {
			rescanErr:  pin.ErrNoVersion,
			ready:      func() (bool, pin.Reason) { return false, pin.ReasonAssertion },
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   `{"status":"unready","reason":"` + reasonSettings + `"}`,
		},
		"with no readiness verdict it falls back to unavailable": {
			rescanErr:  errors.New("/config/tools/kiro-cli-versions/2.14.2: permission denied"),
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   `{"status":"unready","reason":"` + reasonUnavailable + `"}`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			s := &Server{
				kiroReady:  tc.ready,
				kiroRescan: func(context.Context) (bool, error) { return tc.ok, tc.rescanErr },
			}
			rec := httptest.NewRecorder()
			s.handleKiroRescan(rec, httptest.NewRequest(http.MethodPost, kiroRescanPath, nil))

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.wantBody {
				t.Errorf("body = %q, want %q", got, tc.wantBody)
			}
		})
	}
}

// TestHandleKiroRescanNeverLeaksTheErrorText pins that the response carries the verdict only.
func TestHandleKiroRescanNeverLeaksTheErrorText(t *testing.T) {
	const secretish = "/config/home/.aws/sso/cache/token.json"
	s := &Server{
		kiroReady:  func() (bool, pin.Reason) { return false, pin.ReasonUnavailable },
		kiroRescan: func(context.Context) (bool, error) { return false, errors.New("cannot read " + secretish) },
	}
	rec := httptest.NewRecorder()
	s.handleKiroRescan(rec, httptest.NewRequest(http.MethodPost, kiroRescanPath, nil))

	if strings.Contains(rec.Body.String(), secretish) {
		t.Errorf("the response echoed the error text: %s", rec.Body.String())
	}
}

// TestLoopbackOnlyAdmitsOnlyInContainerCallers pins that BOTH ends must be loopback: a
// DNS-rebound page arrives with a loopback peer and the attacker's Host.
func TestLoopbackOnlyAdmitsOnlyInContainerCallers(t *testing.T) {
	tests := map[string]struct {
		remote     string
		host       string
		wantStatus int
	}{
		"loopback peer and loopback host": {remote: "127.0.0.1:54321", host: "localhost:9847", wantStatus: http.StatusOK},
		"loopback IP host":                {remote: "127.0.0.1:54321", host: "127.0.0.1:9847", wantStatus: http.StatusOK},
		"IPv6 loopback":                   {remote: "[::1]:54321", host: "[::1]:9847", wantStatus: http.StatusOK},
		"LAN peer":                        {remote: "192.168.1.20:54321", host: "localhost:9847", wantStatus: http.StatusForbidden},
		"rebound host on a loopback peer": {remote: "127.0.0.1:54321", host: "evil.example.com", wantStatus: http.StatusForbidden},
		"malformed peer fails closed":     {remote: "not-an-address", host: "localhost:9847", wantStatus: http.StatusForbidden},
		"malformed host fails closed":     {remote: "127.0.0.1:54321", host: "http://localhost:9847/x", wantStatus: http.StatusForbidden},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			admitted := false
			h := loopbackOnly(kiroRescanSurface,
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) { admitted = true }))
			req := httptest.NewRequest(http.MethodPost, kiroRescanPath, nil)
			req.RemoteAddr = tc.remote
			req.Host = tc.host
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			switch tc.wantStatus {
			case http.StatusOK:
				if !admitted {
					t.Errorf("refused an in-container caller (%s / %s); the documented repair path would not work", tc.remote, tc.host)
				}
			default:
				if admitted {
					t.Fatalf("admitted %s / %s", tc.remote, tc.host)
				}
				if rec.Code != http.StatusForbidden {
					t.Errorf("status = %d, want 403", rec.Code)
				}
				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("body not JSON: %v; body=%s", err, rec.Body.String())
				}
				if body["error"] == "" {
					t.Errorf("body = %v, want the canonical error envelope", body)
				}
				// The refusal names THIS surface; the middleware also backs /debug/pprof/.
				if !strings.Contains(body["error"], kiroRescanSurface) {
					t.Errorf("refusal = %q, want it to name %q", body["error"], kiroRescanSurface)
				}
				if _, isVerdict := body["status"]; isVerdict {
					t.Error("a rejected request answered with the readiness envelope; a caller could read the 403 as a verdict")
				}
			}
		})
	}
}

// TestKiroRescan_TheInContainerCallerPassesEveryGate pins the repair hook's one caller, a command inside the
// container, through the production route table and middleware stack: a POST from a loopback peer to a loopback
// Host with neither Origin nor Sec-Fetch-Site is served, and the same call carrying either header is refused by the
// loopback gate. So no write rule on this route may ask for a browser's Origin or Sec-Fetch-Site: it would refuse
// every call.
func TestKiroRescan_TheInContainerCallerPassesEveryGate(t *testing.T) {
	rescans := 0
	s := docServer(t.TempDir(), WithHostPolicy(hostPolicy(t)),
		WithKiroRescan(func(context.Context) (bool, error) { rescans++; return true, nil }))
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	h := httpserver.Chain(s.routes(), s.middlewareStack(baseCSPPolicy, idem)...)
	call := func(header, value string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://localhost:9847"+kiroRescanPath, http.NoBody)
		req.RemoteAddr = "127.0.0.1:54321"
		if header != "" {
			req.Header.Set(header, value)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := call("", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` || rescans != 1 {
		t.Fatalf("the in-container call answered %d %s after %d rescans, want 200 {\"status\":\"ok\"} after 1",
			rec.Code, rec.Body.String(), rescans)
	}
	for _, header := range [][2]string{{"Origin", "http://localhost:9847"}, {"Sec-Fetch-Site", "same-origin"}} {
		rec := call(header[0], header[1])
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), kiroRescanSurface) {
			t.Errorf("with %s: %d %s, want the loopback gate's 403 naming %q",
				header[0], rec.Code, rec.Body.String(), kiroRescanSurface)
		}
	}
	if rescans != 1 {
		t.Errorf("rescans = %d, want 1: a refused call ran the rescan", rescans)
	}
}
