package forges

// A Check reads the account and leaves its verdict on the connection's row as
// one status with its reason in the error envelope's terms, so the row can say
// what went wrong and what fixes it without the client reading the message.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// deadWire is a forge no request reaches, as a network with no route to it.
type deadWire struct{}

func (deadWire) Connection() (forgeapi.Connection, []forgeapi.Option) {
	return forgeapi.Connection{}, []forgeapi.Option{forgeapi.WithWireTransport(deadWire{})}
}

func (deadWire) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial tcp: connect: no route to host")
}

const githubProbePath = "/api/forges/github%3Agithub.com/probe"

func postProbe(t *testing.T, mux *http.ServeMux) ProbeResult {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, githubProbePath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s = %d %s, want 200", githubProbePath, rec.Code, rec.Body)
	}
	var got ProbeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("POST %s body %q: %v", githubProbePath, rec.Body, err)
	}
	if got.Forge == nil {
		t.Fatalf("POST %s = %s, want the row the check left", githubProbePath, rec.Body)
	}
	return got
}

func TestProbeRoute_AScopeRefusalRefusesTheRow(t *testing.T) {
	isolateGit(t)
	f := testGitHub(t)
	f.Answer("GET /user", http.StatusForbidden, http.Header{
		"X-Oauth-Scopes": {"repo"}, "X-Accepted-Oauth-Scopes": {"read:user"},
	}, `{"message":"[User: Read] Access denied"}`)
	got := postProbe(t, repoRoutes(recordManager(t, f)))

	if got.Forge.Status != forgeRefused || got.Forge.Error == nil {
		t.Fatalf("check over a scope refusal = %+v, want refused with its reason", got.Forge)
	}
	if e := got.Forge.Error; e.Code != forgeapi.CodeScopeInsufficient || e.Kind != "forbidden" {
		t.Errorf("row error code, kind = %q, %q, want %q, forbidden", e.Code, e.Kind, forgeapi.CodeScopeInsufficient)
	}
	if !strings.Contains(got.Forge.Error.Message, "read:user") {
		t.Errorf("row message %q, want the sentence naming what the token lacks", got.Forge.Error.Message)
	}
	if got.Forge.Error.Needs != "read:user" {
		t.Errorf("row needs = %q, want read:user, the permission the forge named", got.Forge.Error.Needs)
	}
}

func TestProbeRoute_ATemporaryFailureAnswersRetryingWithItsSentence(t *testing.T) {
	isolateGit(t)
	got := postProbe(t, repoRoutes(recordManager(t, deadWire{})))

	if got.Forge.Status != forgeRetrying || got.Forge.Error == nil || got.Forge.Error.Kind != "transient" {
		t.Fatalf("check over a dead network = %+v, want retrying with kind transient", got.Forge)
	}
	if got.Forge.Error.Message == "" {
		t.Errorf("row message is empty, want the failure's sentence")
	}
}

func TestProbeRoute_ARateLimitNamesWhenItLifts(t *testing.T) {
	isolateGit(t)
	gh := testGitHub(t)
	gh.Answer("GET /user", http.StatusTooManyRequests, http.Header{"Retry-After": {"41"}}, `{"message":"slow down"}`)
	got := postProbe(t, repoRoutes(recordManager(t, gh)))

	f := got.Forge
	if f.Status != forgeRetrying || f.Error == nil || f.Error.Kind != "rate_limited" || f.CheckedAt == 0 {
		t.Fatalf("row = %+v, want retrying, rate_limited and the check's time", f)
	}
	if wait := f.Error.RetryAt - f.CheckedAt; wait != 41000 {
		t.Errorf("retry_at - checked_at = %d ms, want the forge's 41000", wait)
	}
}

func TestProbeRoute_ASuccessClearsTheCodedError(t *testing.T) {
	isolateGit(t)
	f := testGitHub(t)
	f.Answer("GET /user", http.StatusForbidden, nil, `{"message":"Must have admin rights to Repository."}`)
	mux := repoRoutes(recordManager(t, f))
	if got := postProbe(t, mux); got.Forge.Error == nil {
		t.Fatalf("Setup: check over a refusal = %+v, want its coded error", got.Forge)
	}

	f.Answer("GET /user", http.StatusOK, nil, `{"id":7,"login":"bob","name":"Bob"}`)
	got := postProbe(t, mux)
	if got.Forge.Status != forgeConnected || got.Forge.Error != nil {
		t.Errorf("check after the limit lifted = %+v, want connected with no error left from the refusal", got)
	}
}

// forgeapi answers a refusal in its own sentence, so the forge's body text
// never reaches the row.
func TestProbeRoute_TheForgesOwnTextStaysOffTheRow(t *testing.T) {
	isolateGit(t)
	f := testGitHub(t)
	f.Answer("GET /user", http.StatusForbidden, nil, `{"message":"denied \u202egnihton\u202c here\nand on"}`)
	got := postProbe(t, repoRoutes(recordManager(t, f)))

	if got.Forge.Error == nil || got.Forge.Error.Message == "" {
		t.Fatalf("check over a refusal = %+v, want its sentence", got.Forge)
	}
	if text := got.Forge.Error.Message; strings.Contains(text, "gnihton") || strings.ContainsAny(text, "\u202e\u202c\n") {
		t.Errorf("check message = %q, want none of the forge's own text", text)
	}
}

// The row's error is sanitized whatever a failure's text holds, and a failure
// forgeapi did not classify carries no code or kind.
func TestRowError_IsSanitizedAndUncodedOutsideForgeapi(t *testing.T) {
	at := time.Now()
	coded := &forgeapi.Error{
		Op: "Whoami", Kind: forgeapi.KindForbidden, Status: http.StatusForbidden,
		Message: "denied \u202egnihton\u202c here\nand on", Needs: []string{"read:user\u202e"},
	}
	row := viewOf(&connection{spec: githubRecord(), status: statusOf(coded, at)})
	if row.Status != forgeRefused || row.Error == nil || strings.ContainsAny(row.Error.Message+row.Error.Needs, "\u202e\u202c\n") {
		t.Errorf("row over a refusal with bidi controls = %+v, want refused with them and the line break gone", row.Error)
	}
	if !strings.Contains(row.Error.Message, "denied") {
		t.Errorf("row message = %q, want the sentence kept", row.Error.Message)
	}

	row = viewOf(&connection{spec: githubRecord(), status: statusOf(errNoClient, at)})
	if e := row.Error; row.Status != forgeRetrying || e == nil || e.Code != "" || e.Kind != "" || e.Message == "" {
		t.Errorf("row after a failure that is not a forge refusal = %+v, want retrying with its sentence and no code or kind", e)
	}
}
