package forges

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/connect"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const (
	detectPath        = "/api/forges/detect"
	githubGrantStart  = "/api/forges/oauth/github/start"
	githubGrantPoll   = "/api/forges/oauth/github/poll"
	githubGrantCancel = "/api/forges/oauth/github/cancel"
	applianceClientID = "Iv1.appliance"
	testDeviceCode    = "example-device-code"
)

const (
	pendingAnswer  = `{"error":"authorization_pending"}`
	approvedAnswer = `{"access_token":"token-new","token_type":"bearer","scope":"repo,read:org,workflow",` +
		`"expires_in":28800,"refresh_token":"refresh-new","refresh_token_expires_in":15897600}`
)

// grantEndpoint is a GitHub appliance on a loopback socket: GitHub's device
// endpoint pair, answered here, and the API, a GHES fake's, which the
// identity read of a granted sign-in reaches.
type grantEndpoint struct {
	srv *httptest.Server
	api *githubtest.Fake
	// onUser, when set, runs as an identity read arrives.
	onUser   func()
	codeForm url.Values
	// answers is each token request's answer in turn, the last repeating.
	answers []string
	// tokenStatus is the token answers' status, 200 when unset.
	tokenStatus int
	codes       atomic.Int32
	tokens      atomic.Int32
	mu          sync.Mutex
}

func newGrantEndpoint(t *testing.T, answers ...string) *grantEndpoint {
	t.Helper()
	e := &grantEndpoint{answers: answers, api: githubtest.New(t, forgeapi.ProductGHES)}
	e.api.SetUser(&githubtest.User{ID: 42, Login: "alice", Scopes: []string{"repo", "read:org", "workflow"}})
	apiURL, err := url.Parse(e.api.APIURL())
	if err != nil {
		t.Fatal(err)
	}
	apiURL.Path = ""
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(apiURL) }}
	e.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if r.URL.Path == "/api/v3/user" {
				e.mu.Lock()
				onUser := e.onUser
				e.mu.Unlock()
				if onUser != nil {
					onUser()
				}
			}
			proxy.ServeHTTP(w, r)
			return
		}
		e.serve(t, w, r)
	}))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *grantEndpoint) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		t.Errorf("Setup: the request body is not a form: %v", err)
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/login/device/code":
		e.codes.Add(1)
		e.mu.Lock()
		e.codeForm = r.PostForm
		e.mu.Unlock()
		_, _ = io.WriteString(w, `{"device_code":"`+testDeviceCode+`","user_code":"ABCD-1234",`+
			`"verification_uri":"`+e.srv.URL+`/login/device","expires_in":900,"interval":1}`)
	case "/login/oauth/access_token":
		n := int(e.tokens.Add(1))
		e.mu.Lock()
		answer := e.answers[min(n, len(e.answers))-1]
		status := e.tokenStatus
		e.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
		}
		_, _ = io.WriteString(w, answer)
	default:
		http.NotFound(w, r)
	}
}

func (e *grantEndpoint) startBody(clientID string) string {
	return fmt.Sprintf(`{"host":%q,"client_id":%q,"web_base_url":%q,"ca_pem":%q,"private_addresses":true}`,
		e.host(), clientID, e.srv.URL, e.caPEM())
}

// caPEM is the endpoint's own certificate, the trust anchor its connection names.
func (e *grantEndpoint) caPEM() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: e.srv.Certificate().Raw}))
}

func (e *grantEndpoint) host() string { return strings.TrimPrefix(e.srv.URL, "https://") }

func (e *grantEndpoint) id() string { return MakeID(KindGitHub, e.host()) }

func (e *grantEndpoint) record() connectionSpec {
	s := specFor(KindGitHub, e.host())
	s.WebBaseURL, s.CAPEM, s.PrivateAddresses, s.OAuthClientID = e.srv.URL, e.caPEM(), true, applianceClientID
	return s
}

func (e *grantEndpoint) form() url.Values {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.codeForm
}

func (h *connectHarness) startGrant(t *testing.T, e *grantEndpoint) string {
	t.Helper()
	rec := h.do(t, http.MethodPost, githubGrantStart, e.startBody(applianceClientID))
	body := decodeBody(t, rec)
	id, _ := body["grant_id"].(string)
	if rec.Code != http.StatusOK || id == "" {
		t.Fatalf("Setup: POST %s = %d %v, want a started grant", githubGrantStart, rec.Code, body)
	}
	return id
}

func (h *connectHarness) pollGrant(t *testing.T, ctx context.Context, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, githubGrantPoll,
		strings.NewReader(fmt.Sprintf(`{"grant_id":%q}`, id)))
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

// deviceState reads grant's state from connect, which a poll route would act
// on.
func (h *connectHarness) deviceState(t *testing.T, grant string) connect.DeviceState {
	t.Helper()
	spec, ok := h.handler.devices.get(grant)
	if !ok {
		t.Fatalf("Setup: grant %q is not held", grant)
	}
	cn, err := h.m.connector(&spec)
	if err != nil {
		t.Fatalf("Setup: connector: %v", err)
	}
	dev, err := cn.ReadDevice(ownerCaller, grant)
	if err != nil {
		t.Fatalf("Setup: ReadDevice: %v", err)
	}
	return dev.State
}

// settledPoll polls grant until it answers anything but a 200 pending, or
// ten seconds pass: connect's poller asks the forge at the grant's interval.
func (h *connectHarness) settledPoll(t *testing.T, grant string) *httptest.ResponseRecorder {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec := h.pollGrant(t, t.Context(), grant)
		if rec.Code != http.StatusOK || decodeBody(t, rec)["status"] != statePending {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatalf("the grant still answers pending after 10 s")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Detection and a grant start draw on one bucket, and a poll never does: a
// client polls a grant it already holds every few seconds.
func TestOutboundProbes_ShareOneBucketThatPollsDoNotDraw(t *testing.T) {
	h := newConnectHarness(t)
	for i := range outboundBurst {
		if rec := h.do(t, http.MethodPost, detectPath, `{"web_base_url":"not an origin"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("Setup: detect %d with no origin = %d, want 400", i, rec.Code)
		}
	}
	e := newGrantEndpoint(t, pendingAnswer)
	rec := h.do(t, http.MethodPost, githubGrantStart, e.startBody(applianceClientID))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("POST %s after %d detections = %d (Retry-After %q), want 429 with a hint",
			githubGrantStart, outboundBurst, rec.Code, rec.Header().Get("Retry-After"))
	}
	var refusal struct{ Error, Code string }
	if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil ||
		refusal.Error != "Too many sign-ins or detections were started. Wait a moment and try again" || refusal.Code != "rate_limited" {
		t.Errorf("POST %s 429 body = %s (decode error %v), want marotte's envelope with the limiter's text and code",
			githubGrantStart, strings.TrimSpace(rec.Body.String()), err)
	}
	poll := h.pollGrant(t, t.Context(), "unknown-handle")
	if poll.Code == http.StatusTooManyRequests {
		t.Errorf("POST %s with the bucket empty = 429, want polls unthrottled", githubGrantPoll)
	}
}

// A start refused by connect's per-person ceiling is a 429, which the dialog
// reads as try again later rather than as a broken instance.
func TestDeviceStart_PastTheCeilingIs429(t *testing.T) {
	e := newGrantEndpoint(t, pendingAnswer)
	h := newConnectHarness(t)
	spec := e.record()
	cn, err := h.m.connector(&spec)
	if err != nil {
		t.Fatal(err)
	}
	req := marotteAppFor(t)
	req.ClientID = applianceClientID
	for i := 0; ; i++ {
		_, err := cn.StartDevice(t.Context(), ownerCaller, &connect.Draft{Key: spec.ID, Connection: connectionFor(&spec)}, req)
		if errors.Is(err, connect.ErrDeviceBusy) {
			break
		}
		if err != nil || i > 64 {
			t.Fatalf("Setup: start %d = %v, want the ceiling reached", i, err)
		}
	}
	rec := h.do(t, http.MethodPost, githubGrantStart, e.startBody(applianceClientID))
	if body := decodeBody(t, rec); rec.Code != http.StatusTooManyRequests || body["error"] != errTooManyGrants.Error() {
		t.Errorf("POST %s with the ceiling reached = %d %v, want 429 %q", githubGrantStart, rec.Code, body, errTooManyGrants)
	}
}

func marotteAppFor(t *testing.T) creds.GrantRequest {
	t.Helper()
	req, ok := marotteApp(forgeapi.FamilyGitHub)
	if !ok {
		t.Fatal("Setup: marotteApp(github) has no application")
	}
	return req
}

func TestDeviceStart_ProxyWithUserinfoIs400(t *testing.T) {
	e := newGrantEndpoint(t, pendingAnswer)
	h := newConnectHarness(t)

	body := fmt.Sprintf(`{"host":%q,"client_id":%q,"proxy":"http://alice:s3cret@proxy.test:3128"}`, e.host(), applianceClientID)
	rec := h.do(t, http.MethodPost, githubGrantStart, body)
	if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["error"] != errProxyInvalid.Error() {
		t.Errorf("POST %s through a proxy with userinfo = %d %v, want 400 %q", githubGrantStart, rec.Code, got, errProxyInvalid.Error())
	}
	if form := e.form(); form != nil {
		t.Errorf("the refused start sent a device-code request %v, want none", form)
	}
}

func TestDeviceStart_AnswersAGrantIDAndNoDeviceCode(t *testing.T) {
	e := newGrantEndpoint(t, pendingAnswer)
	h := newConnectHarness(t)

	rec := h.do(t, http.MethodPost, githubGrantStart, e.startBody(applianceClientID))

	body := decodeBody(t, rec)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s = %d %v, want 200", githubGrantStart, rec.Code, body)
	}
	if id, _ := body["grant_id"].(string); id == "" {
		t.Errorf("start grant_id = %v, want the sign-in's handle", body["grant_id"])
	}
	if _, ok := body["device_code"]; ok || strings.Contains(rec.Body.String(), testDeviceCode) {
		t.Errorf("start body = %s, which carries the device code", rec.Body)
	}
	if body["user_code"] != "ABCD-1234" || body["verification_uri"] != e.srv.URL+"/login/device" ||
		body["interval"] != float64(1) || body["expires_in"] != float64(900) {
		t.Errorf("start body = %v, want the code answer's user code, URI, interval 1 and expires_in 900", body)
	}
	if form := e.form(); form.Get("client_id") != applianceClientID || form.Get("scope") != "repo read:org workflow" {
		t.Errorf("the device-code request named client %q scopes %q, want the appliance's application and repo read:org workflow",
			form.Get("client_id"), form.Get("scope"))
	}
}

func TestDeviceGrant_CompleteSavesTheRecordWithItsAccount(t *testing.T) {
	e := newGrantEndpoint(t, pendingAnswer, approvedAnswer)
	h := newConnectHarness(t)
	grant := h.startGrant(t, e)

	if body := decodeBody(t, h.pollGrant(t, t.Context(), grant)); body["status"] != statePending {
		t.Errorf("the first poll = %v, want pending before the person approved", body)
	}
	rec := h.settledPoll(t, grant)

	if body := decodeBody(t, rec); rec.Code != http.StatusOK || body["status"] != stateComplete || body["forge_id"] != e.id() {
		t.Fatalf("poll of an approved grant = %d %v, want 200 complete naming %s", rec.Code, body, e.id())
	}
	cred, doc := h.stored(t, e.id())
	if cred.Kind != forgeapi.CredKindRotatingOAuth || cred.Token.Reveal() != "token-new" || cred.RefreshToken.Reveal() != "refresh-new" ||
		cred.Account != "alice" || cred.ClientID != applianceClientID || cred.Family != forgeapi.FamilyGitHub {
		t.Errorf("stored credential = %+v, want the rotating grant for alice from the appliance's application", cred)
	}
	if doc.OAuthClientID != applianceClientID || doc.WebBaseURL != e.srv.URL || doc.CAPEM != e.caPEM() || !doc.PrivateAddresses {
		t.Errorf("stored settings = %+v; want the appliance's connection naming its application", doc)
	}
	if reqs := sent(e.api, "GET /user"); len(reqs) == 0 || !authorized(reqs) {
		t.Errorf("identity reads = %+v, want the grant's token on each", reqs)
	}
	if got, want := helperValuesFor(t, e.srv.URL), []string{"", h.helperValue(t)}; !slices.Equal(got, want) {
		t.Errorf("credential.%s.helper = %q, want %q", e.srv.URL, got, want)
	}
	if row := viewFor(t, h.m, e.id()); row.Status != forgeConnected || row.Username != "alice" {
		t.Errorf("row after the grant = %+v, want alice connected", row)
	}
	if again := decodeBody(t, h.pollGrant(t, t.Context(), grant)); again["code"] != codeGrantNotFound {
		t.Errorf("a second poll of an answered grant = %v, want %s", again, codeGrantNotFound)
	}
}

// connect holds a granted sign-in until a save commits, so a client walking
// away while the credential is verified loses nothing: the next poll saves.
func TestDeviceGrant_ApprovalIsSavedByThePollAfterAWalkAway(t *testing.T) {
	e := newGrantEndpoint(t, approvedAnswer)
	h := newConnectHarness(t)
	grant := h.startGrant(t, e)
	waitFor(t, "connect's poller to hold the grant", func() bool { return h.deviceState(t, grant) == connect.DeviceGranted })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.mu.Lock()
	e.onUser = cancel
	e.mu.Unlock()

	if rec := h.pollGrant(t, ctx, grant); rec.Body.Len() != 0 {
		t.Errorf("poll answered %q to a client that walked away, want nothing", rec.Body)
	}
	e.mu.Lock()
	e.onUser = nil
	e.mu.Unlock()
	if body := decodeBody(t, h.settledPoll(t, grant)); body["status"] != stateComplete {
		t.Fatalf("the poll after the walk-away = %v, want complete", body)
	}
	if cred, _ := h.stored(t, e.id()); cred.Token.Reveal() != "token-new" {
		t.Errorf("stored token = %q, want the approved one", cred.Token.Reveal())
	}
	if n := e.tokens.Load(); n != 1 {
		t.Errorf("token requests = %d, want the one grant answer", n)
	}
}

func TestDeviceGrant_EnterpriseHostWithoutClientIDIsRefused(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"another instance naming no application", `{"host":"ghe.example.com"}`},
		{"the public instance naming an application", `{"client_id":"Iv1.someone-else"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newConnectHarness(t)

			rec := h.do(t, http.MethodPost, githubGrantStart, tc.body)

			if body := decodeBody(t, rec); rec.Code != http.StatusBadRequest || body["code"] != codeClientIDInvalid {
				t.Errorf("POST %s %s = %d %v, want 400 %s", githubGrantStart, tc.body, rec.Code, body, codeClientIDInvalid)
			}
		})
	}
}

func TestDeviceStart_UnusablePersistenceAnswers503(t *testing.T) {
	e := newGrantEndpoint(t, pendingAnswer)
	h := newConnectHarness(t)
	widenStore(t, h.m)

	rec := h.do(t, http.MethodPost, githubGrantStart, e.startBody(applianceClientID))

	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), codeConnectionUnusable) {
		t.Errorf("start over an unreadable store = %d %s, want 503", rec.Code, rec.Body)
	}
	if form := e.form(); form != nil {
		t.Errorf("a start the server cannot save sent the device-code request %v", form)
	}
}

// A granted sign-in whose save meets a connection busy with another change
// answers a non-2xx the client polls again from, and the next poll saves it.
func TestDevicePoll_ABusyConnectionLeavesTheGrantPollable(t *testing.T) {
	e := newGrantEndpoint(t, approvedAnswer)
	h := newConnectHarness(t)
	h.m.deadlines = mutationDeadlines{total: 500 * time.Millisecond, reserve: 100 * time.Millisecond}
	grant := h.startGrant(t, e)
	waitFor(t, "the grant's token request", func() bool { return e.tokens.Load() > 0 })
	unlock, err := h.m.locks.Lock(t.Context(), e.id())
	if err != nil {
		t.Fatal(err)
	}

	busy := h.settledPoll(t, grant)
	unlock()
	if busy.Code < 400 || decodeBody(t, busy)["code"] != codeConnectionBusy {
		t.Errorf("poll over a busy connection = %d %s, want a non-2xx coded %s", busy.Code, busy.Body, codeConnectionBusy)
	}
	if body := decodeBody(t, h.settledPoll(t, grant)); body["status"] != stateComplete {
		t.Errorf("the poll once the connection is free = %v, want complete", body)
	}
}

func TestDevicePoll_DenialAndExpiryAreTerminalStatuses(t *testing.T) {
	cases := []struct {
		answer, status, code string
	}{
		{`{"error":"access_denied"}`, grantDenied, forgeapi.CodeGrantDenied},
		{`{"error":"expired_token"}`, grantExpired, forgeapi.CodeGrantExpired},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			e := newGrantEndpoint(t, tc.answer)
			h := newConnectHarness(t)
			grant := h.startGrant(t, e)

			rec := h.settledPoll(t, grant)

			if body := decodeBody(t, rec); rec.Code != http.StatusOK || body["status"] != tc.status || body["code"] != tc.code {
				t.Errorf("poll answered by %s = %d %v, want 200 status %s code %s", tc.answer, rec.Code, body, tc.status, tc.code)
			}
			if keys := h.storedKeys(t); len(keys) != 0 {
				t.Errorf("store keys = %q after an ended sign-in, want none", keys)
			}
		})
	}
}

// A server failure naming no OAuth error member is one the grant survives
// (creds' device grant ends only on a member RFC 8628 3.5 does not continue
// on), so it stays pending and the person's later approval completes it.
func TestDevicePoll_ServerFailureLeavesTheGrantPollable(t *testing.T) {
	e := newGrantEndpoint(t, `{}`)
	e.tokenStatus = http.StatusServiceUnavailable
	h := newConnectHarness(t)
	grant := h.startGrant(t, e)
	waitFor(t, "the failed token request", func() bool { return e.tokens.Load() > 0 })

	if body := decodeBody(t, h.pollGrant(t, t.Context(), grant)); body["status"] != statePending {
		t.Errorf("poll after a server failure = %v, want pending", body)
	}
	e.mu.Lock()
	e.tokenStatus, e.answers = 0, []string{approvedAnswer}
	e.mu.Unlock()
	if body := decodeBody(t, h.settledPoll(t, grant)); body["status"] != stateComplete {
		t.Errorf("poll after the approval = %v, want complete", body)
	}
}

func TestDeviceCancel_LaterPollIsNotFound(t *testing.T) {
	e := newGrantEndpoint(t, pendingAnswer)
	h := newConnectHarness(t)
	grant := h.startGrant(t, e)

	cancelled := h.do(t, http.MethodPost, githubGrantCancel, fmt.Sprintf(`{"grant_id":%q}`, grant))
	if cancelled.Code != http.StatusNoContent {
		t.Errorf("POST %s = %d %s, want 204", githubGrantCancel, cancelled.Code, cancelled.Body)
	}
	rec := h.pollGrant(t, t.Context(), grant)

	if body := decodeBody(t, rec); rec.Code != http.StatusOK || body["status"] != statusError || body["code"] != codeGrantNotFound {
		t.Errorf("poll after cancel = %d %v, want 200 status error code %s", rec.Code, body, codeGrantNotFound)
	}
	if again := h.do(t, http.MethodPost, githubGrantCancel, fmt.Sprintf(`{"grant_id":%q}`, grant)); again.Code != http.StatusNoContent {
		t.Errorf("a second cancel = %d, want 204", again.Code)
	}
}

func TestForgesList_OffersDeviceSignInOnGitHubAndGitLab(t *testing.T) {
	h := newConnectHarness(t)

	body := decodeBody(t, h.do(t, http.MethodGet, "/api/forges", ""))

	if got, _ := body["oauth"].(map[string]any); got["github"] != true || got["gitlab"] != true {
		t.Errorf("GET /api/forges oauth = %v, want github true and gitlab true", got)
	}
}

func TestGitLabGrant_PublicInstanceUsesMarottesApplication(t *testing.T) {
	h := newConnectHarness(t)

	rec, req, err := h.handler.grantFor(KindGitLab, &grantBody{})
	if err != nil {
		t.Fatalf("grantFor(gitlab, no host) = %v, want Marotte's application on gitlab.com", err)
	}

	const marotteGitLabApp = "55c83c54905fe86fc799b972eed5fe8c3af32f59bf7ac35d70b92240d45403ea"
	if rec.Host != "gitlab.com" || rec.OAuthClientID != "" {
		t.Errorf("grantFor(gitlab) record host %q client %q, want gitlab.com with no client of its own", rec.Host, rec.OAuthClientID)
	}
	if req.ClientID != marotteGitLabApp || !slices.Equal(req.Scopes, []string{"api"}) {
		t.Errorf("grantFor(gitlab) request = client %q scopes %v, want %s with scope api", req.ClientID, req.Scopes, marotteGitLabApp)
	}
}

func TestDeviceGrant_FamilyWithoutOneIsNotFound(t *testing.T) {
	for _, kind := range []string{"gitea", "codeberg", "bogus"} {
		t.Run(kind, func(t *testing.T) {
			h := newConnectHarness(t)

			rec := h.do(t, http.MethodPost, "/api/forges/oauth/"+kind+"/start", `{}`)

			if rec.Code != http.StatusNotFound {
				t.Errorf("POST /api/forges/oauth/%s/start = %d, want 404", kind, rec.Code)
			}
		})
	}
}

func TestGitLabGrant_SelfManagedInstanceNeedsItsOwnClientID(t *testing.T) {
	h := newConnectHarness(t)

	if _, _, err := h.handler.grantFor(KindGitLab, &grantBody{Host: "gitlab.example.com"}); !errors.Is(err, errClientIDNeeded) {
		t.Errorf("grantFor(gitlab.example.com, no client id) = %v, want errClientIDNeeded", err)
	}
	rec, req, err := h.handler.grantFor(KindGitLab, &grantBody{Host: "gitlab.example.com", ClientID: "admin-app"})
	if err != nil || rec.OAuthClientID != "admin-app" || req.ClientID != "admin-app" || !slices.Equal(req.Scopes, []string{"api"}) {
		t.Errorf("grantFor(gitlab.example.com, admin-app) = record client %q, request %+v, %v; want admin-app with scope api",
			rec.OAuthClientID, req, err)
	}
}

// waitFor polls cond until it holds or five seconds pass.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
