package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

// fakeBackend is a device-flow backend whose Poll blocks until the test approves or fails it, asking first when
// options is set.
type fakeBackend struct {
	beginErr error
	outcomes chan pollOutcome
	picked   chan string
	options  []signin.Option
}

type pollOutcome struct {
	err     error
	account string
}

var _ signin.Backend = (*fakeBackend)(nil)

func newFakeBackend() *fakeBackend {
	return &fakeBackend{outcomes: make(chan pollOutcome, 4), picked: make(chan string, 4)}
}

func (*fakeBackend) Declaration() signin.Declaration {
	return signin.Declaration{Backend: "fake", HostCallback: "_test/auth/token", Flows: []signin.FlowKind{signin.FlowDevice}}
}

func (f *fakeBackend) Begin(context.Context, signin.FlowParams) (signin.DeviceStart, error) {
	if f.beginErr != nil {
		return signin.DeviceStart{}, f.beginErr
	}
	return signin.DeviceStart{
		VerificationURL: "https://device.example/activate", UserCode: "ABCD-EFGH", ExpiresIn: 10 * time.Minute,
	}, nil
}

func (f *fakeBackend) Poll(ctx context.Context, _ signin.DeviceStart, choose signin.Choose) (signin.Credential, error) {
	if f.options != nil {
		id, err := choose(ctx, f.options)
		if err != nil {
			return signin.Credential{}, err
		}
		f.picked <- id
	}
	select {
	case o := <-f.outcomes:
		if o.err != nil {
			return signin.Credential{}, o.err
		}
		data, _ := json.Marshal(map[string]string{"account": o.account})
		return signin.Credential{Data: data}, nil
	case <-ctx.Done():
		return signin.Credential{}, ctx.Err()
	}
}

func (*fakeBackend) Refresh(_ context.Context, c signin.Credential) (signin.Credential, error) {
	return c, nil
}
func (*fakeBackend) Validate(signin.Credential) error { return nil }

func (*fakeBackend) Label(c signin.Credential) signin.Identity {
	var r struct {
		Account string `json:"account"`
	}
	_ = json.Unmarshal(c.Data, &r)
	return signin.Identity{Method: "Logged in with Builder ID", AccountType: "BuilderId", Email: r.Account}
}

func (*fakeBackend) LiveSwitchable(signin.Credential, signin.Credential) bool { return true }
func (*fakeBackend) Fresh(signin.Credential, time.Time) bool                  { return true }
func (*fakeBackend) Servable(signin.Credential, time.Time) bool               { return true }

func (*fakeBackend) Result(signin.Credential, time.Time) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (*fakeBackend) Refusal(signin.Refusal) *marotte.RPCError {
	return &marotte.RPCError{Code: -32000, Message: "not signed in"}
}

// harness is a vault over a marotte.db of its own and the handler over it.
type harness struct {
	t       *testing.T
	backend *fakeBackend
	vault   *signin.Vault
	h       *Handler
	db      *store.DB
}

func newHarness(t *testing.T, opts ...Option) *harness {
	t.Helper()
	db := testsupport.SetupDB(t, signin.Part)
	ctx, cancel := context.WithCancel(context.Background())
	b := newFakeBackend()
	v := signin.Open(ctx, db.Setup(), db.Keys(), b)
	t.Cleanup(func() {
		cancel()
		v.Wait()
	})
	h := NewHandler(v, "fake", opts...)
	h.managedSettingsPath = filepath.Join(t.TempDir(), "no-managed-settings.json")
	return &harness{t: t, backend: b, vault: v, h: h, db: db}
}

func (hs *harness) do(method, path, body string) *httptest.ResponseRecorder {
	hs.t.Helper()
	mux := http.NewServeMux()
	hs.h.RegisterRoutes(mux)
	req := httptest.NewRequestWithContext(hs.t.Context(), method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func (hs *harness) whoami() WhoamiResponse {
	hs.t.Helper()
	rec := hs.do(http.MethodGet, "/api/whoami", "")
	var w WhoamiResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &w); err != nil {
		hs.t.Fatalf("whoami body %q: %v", rec.Body.String(), err)
	}
	return w
}

// login starts a sign-in and returns its attempt.
func (hs *harness) login() LoginResponse {
	hs.t.Helper()
	rec := hs.do(http.MethodPost, "/api/login", "")
	if rec.Code != http.StatusOK {
		hs.t.Fatalf("POST /api/login = %d %s", rec.Code, rec.Body.String())
	}
	var lr LoginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &lr); err != nil {
		hs.t.Fatalf("login body: %v", err)
	}
	return lr
}

// awaitAttempt polls whoami until attempt left pending, the client's own stop rule.
func (hs *harness) awaitAttempt(attempt uint64) WhoamiResponse {
	hs.t.Helper()
	var w WhoamiResponse
	if !testsupport.Await(func() bool {
		w = hs.whoami()
		return w.LoginAttempt == attempt && w.LoginState != string(signin.AttemptPending)
	}) {
		hs.t.Fatalf("attempt %d never left pending", attempt)
	}
	return w
}

func (hs *harness) signIn(account string) {
	hs.t.Helper()
	lr := hs.login()
	hs.backend.outcomes <- pollOutcome{account: account}
	if w := hs.awaitAttempt(lr.Attempt); w.State != whoamiSignedIn || w.Email != account {
		hs.t.Fatalf("after signing in %s: whoami = %+v", account, w)
	}
}

func TestLogin_AnswersTheURLAndCodeShape(t *testing.T) {
	hs := newHarness(t)
	lr := hs.login()
	if lr.URL != "https://device.example/activate" || lr.Code != "ABCD-EFGH" || lr.Attempt == 0 {
		t.Errorf("login = %+v, want the device URL, the code and a numbered attempt", lr)
	}
	if rec := hs.do(http.MethodPost, "/api/login", ""); rec.Code != http.StatusConflict {
		t.Errorf("a second login while one polls = %d, want 409", rec.Code)
	}
}

func TestLogin_ClientDisconnectAfterTheResponseStillCompletes(t *testing.T) {
	hs := newHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	mux := http.NewServeMux()
	hs.h.RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/login", nil))
	var lr LoginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &lr); err != nil {
		t.Fatalf("login: %v (%s)", err, rec.Body.String())
	}
	cancel()
	hs.backend.outcomes <- pollOutcome{account: "a@example.com"}
	if w := hs.awaitAttempt(lr.Attempt); w.State != whoamiSignedIn {
		t.Errorf("after the request ended, the approval = %+v, want signed in", w)
	}
}

func TestWhoami_FromTheVault(t *testing.T) {
	hs := newHarness(t)
	if w := hs.whoami(); w.State != whoamiSignedOut {
		t.Errorf("an empty vault = %+v, want signed_out", w)
	}
	hs.signIn("a@example.com")
	w := hs.whoami()
	if w.Auth != "Logged in with Builder ID" || w.AccountType != "BuilderId" {
		t.Errorf("whoami labels = %+v, want the backend's", w)
	}
}

// Whoami carries the sign-in's health on every arm, the boot's first read of it.
func TestWhoami_CarriesSignInHealth(t *testing.T) {
	since := time.Date(2026, 11, 15, 11, 43, 55, 0, time.UTC)
	failing := marotte.SignInHealth{
		State: marotte.SignInFailing, Cause: marotte.SignInCauseProviderUnreachable, Since: &since,
		Version: marotte.SignInHealthVersion{BootMS: 1, Seq: 7},
	}
	health := func() marotte.SignInHealth { return failing }
	check := func(t *testing.T, w WhoamiResponse) {
		t.Helper()
		if w.Health == nil {
			t.Fatal("whoami carries no health")
		}
		if got := *w.Health; got.State != failing.State || got.Cause != failing.Cause || got.Version != failing.Version ||
			got.Since == nil || !got.Since.Equal(since) {
			t.Errorf("health = %+v, want %+v", got, failing)
		}
	}
	t.Run("signed out", func(t *testing.T) {
		check(t, newHarness(t, WithSignInHealth(health)).whoami())
	})
	t.Run("signed in", func(t *testing.T) {
		hs := newHarness(t, WithSignInHealth(health))
		hs.signIn("a@example.com")
		check(t, hs.whoami())
	})
	t.Run("API key", func(t *testing.T) {
		hs := newHarness(t, WithSignInHealth(health))
		hs.saveKey("test-key")
		check(t, hs.whoami())
	})
	t.Run("no health source", func(t *testing.T) {
		if w := newHarness(t).whoami(); w.Health != nil {
			t.Errorf("health = %+v, want none with no source wired", *w.Health)
		}
	})
}

var profileChoices = []signin.Option{
	{ID: "arn:aws:codewhisperer:us-east-1:111:profile/AAAA", Label: "Team one", Detail: "us-east-1"},
	{ID: "arn:aws:codewhisperer:eu-central-1:111:profile/BBBB", Label: "Team \u202etwo", Detail: "eu-central-1"},
}

// awaitChoices polls whoami until attempt offers its choices.
func (hs *harness) awaitChoices(attempt uint64) WhoamiResponse {
	hs.t.Helper()
	var w WhoamiResponse
	if !testsupport.Await(func() bool {
		w = hs.whoami()
		return w.LoginAttempt == attempt && len(w.LoginChoices) > 0
	}) {
		hs.t.Fatalf("attempt %d never offered a choice", attempt)
	}
	return w
}

func TestLoginChoice_MapsTheVaultsAnswers(t *testing.T) {
	hs := newHarness(t)
	hs.backend.options = profileChoices
	lr := hs.login()
	hs.awaitChoices(lr.Attempt)
	choice := func(body string) int {
		t.Helper()
		return hs.do(http.MethodPost, "/api/login/choice", body).Code
	}
	pick := func(attempt uint64, id string) string {
		b, _ := json.Marshal(LoginChoiceRequest{Attempt: attempt, Choice: id})
		return string(b)
	}
	if code := choice(pick(lr.Attempt, "arn:not-offered")); code != http.StatusBadRequest {
		t.Errorf("an unknown choice = %d, want 400", code)
	}
	if code := choice("{"); code != http.StatusBadRequest {
		t.Errorf("a malformed body = %d, want 400", code)
	}
	if code := choice(pick(lr.Attempt+1, profileChoices[1].ID)); code != http.StatusConflict {
		t.Errorf("a choice for another attempt = %d, want 409", code)
	}
	if rec := hs.do(http.MethodGet, "/api/login/choice", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /api/login/choice = %d, want 405", rec.Code)
	}
	if code := choice(pick(lr.Attempt, profileChoices[1].ID)); code != http.StatusNoContent {
		t.Fatalf("the offered choice = %d, want 204", code)
	}
	if got := <-hs.backend.picked; got != profileChoices[1].ID {
		t.Errorf("the backend was answered %q, want %q", got, profileChoices[1].ID)
	}
	if code := choice(pick(lr.Attempt, profileChoices[0].ID)); code != http.StatusConflict {
		t.Errorf("a second choice = %d, want 409, nothing is waiting", code)
	}
	hs.saveKey("test-key")
	if rec := hs.do(http.MethodPost, "/api/login/choice", pick(lr.Attempt, profileChoices[0].ID)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "API key") {
		t.Errorf("a choice with the key = %d %s, want 409 naming the key", rec.Code, rec.Body.String())
	}
}

func TestWhoami_ReportsTheAttemptsChoicesAndTheProfile(t *testing.T) {
	hs := newHarness(t)
	hs.backend.options = profileChoices
	lr := hs.login()
	w := hs.awaitChoices(lr.Attempt)
	want := []LoginChoice{
		{ID: profileChoices[0].ID, Label: "Team one", Detail: "us-east-1"},
		{ID: profileChoices[1].ID, Label: "Team  two", Detail: "eu-central-1"},
	}
	if w.LoginState != string(signin.AttemptPending) || !slices.Equal(w.LoginChoices, want) {
		t.Errorf("whoami = %+v, want the attempt pending on %+v, each label one safe line", w, want)
	}

	got := whoamiFrom(&signin.Status{Kind: signin.StatusSignedIn, Label: signin.Identity{Profile: "Team \u202eone"}})
	if got.Profile != "Team  one" {
		t.Errorf("Profile = %q, want the profile as one safe line", got.Profile)
	}
}

func TestLogout_ClearsTheVault(t *testing.T) {
	hs := newHarness(t)
	hs.signIn("a@example.com")
	if rec := hs.do(http.MethodPost, "/api/logout", ""); rec.Code != http.StatusOK {
		t.Fatalf("logout = %d %s", rec.Code, rec.Body.String())
	}
	if w := hs.whoami(); w.State != whoamiSignedOut {
		t.Errorf("after logout whoami = %+v, want signed_out", w)
	}
}

func TestLogout_RemoveFailureIs500AndKeepsTheAccount(t *testing.T) {
	hs := newHarness(t)
	hs.signIn("a@example.com")
	if err := hs.db.Close(t.Context()); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	rec := hs.do(http.MethodPost, "/api/logout", "")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "still signed in") || !strings.Contains(rec.Body.String(), codeSignOutNotSaved) {
		t.Errorf("logout over a closed store = %d %s, want 500 naming the kept sign-in", rec.Code, rec.Body.String())
	}
	if w := hs.whoami(); w.State != whoamiSignedIn {
		t.Errorf("after a failed logout whoami = %+v, want still signed in", w)
	}
}

// A removal that waits too long, here behind another save, leaves the sign-out in doubt: a 503 whose code the browser words as such.
func TestLogout_AnUnconfirmedRemovalIs503InDoubt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hs := newHarness(t)
		hs.signIn("a@example.com")
		entered, release, held := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		go func() {
			held <- hs.db.Setup().Save(context.Background(), func(context.Context, *sqlitestore.Tx) error {
				close(entered)
				<-release
				return nil
			})
		}()
		<-entered
		t.Cleanup(func() {
			close(release)
			if err := <-held; err != nil {
				t.Errorf("the save that held the sign-out up = %v", err)
			}
		})

		rec := hs.do(http.MethodPost, "/api/logout", "")

		var body struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("logout body %q: %v", rec.Body.String(), err)
		}
		if rec.Code != http.StatusServiceUnavailable || body.Code != "sign_out_in_doubt" || body.Error == "" {
			t.Errorf("logout while the removal is held = %d %s, want 503 sign_out_in_doubt", rec.Code, rec.Body.String())
		}
	})
}

func TestLoginControls_StillGateTheDoors(t *testing.T) {
	hs := newHarness(t)
	hs.h.managedSettingsPath = managedFile(t, `{"rules":[{"capability":"signin_method","effect":"deny","match":["builder_id","google","github"]}]}`)
	if rec := hs.do(http.MethodPost, "/api/login", ""); rec.Code != http.StatusForbidden {
		t.Errorf("a denied Builder ID login = %d, want 403", rec.Code)
	}
	body := `{"provider":"https://d-1234.awsapps.com/start","region":"eu-west-1"}`
	if rec := hs.do(http.MethodPost, "/api/login", body); rec.Code != http.StatusOK {
		t.Errorf("a permitted organization login = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestWhoami_CarriesLoginErrorAfterAFailedSignIn(t *testing.T) {
	failure := &signin.FailureError{Text: "This account has no Kiro profile marotte can use"}
	t.Run("signed out", func(t *testing.T) {
		hs := newHarness(t)
		lr := hs.login()
		hs.backend.outcomes <- pollOutcome{err: failure}
		w := hs.awaitAttempt(lr.Attempt)
		if w.State != whoamiSignedOut || w.LoginState != string(signin.AttemptFailed) || w.LoginError != failure.Text {
			t.Errorf("a failed first sign-in = %+v, want signed_out with the failure", w)
		}
	})
	t.Run("signed in after a failed switch", func(t *testing.T) {
		hs := newHarness(t)
		hs.signIn("a@example.com")
		lr := hs.login()
		// The old account stays signed in while the switch polls: a poll must not read that as the switch's success.
		if w := hs.whoami(); w.State != whoamiSignedIn || w.LoginAttempt != lr.Attempt || w.LoginState != string(signin.AttemptPending) {
			t.Fatalf("during the switch whoami = %+v, want the old account and this attempt pending", w)
		}
		hs.backend.outcomes <- pollOutcome{err: failure}
		w := hs.awaitAttempt(lr.Attempt)
		if w.State != whoamiSignedIn || w.Email != "a@example.com" || w.LoginError != failure.Text {
			t.Errorf("a failed switch = %+v, want the old account kept and the failure named", w)
		}
	})
	t.Run("a switch that commits is told from the old account", func(t *testing.T) {
		hs := newHarness(t)
		hs.signIn("a@example.com")
		lr := hs.login()
		hs.backend.outcomes <- pollOutcome{account: "b@example.com"}
		if w := hs.awaitAttempt(lr.Attempt); w.LoginState != string(signin.AttemptSignedIn) || w.Email != "b@example.com" {
			t.Errorf("a committed switch = %+v, want the new account", w)
		}
	})
}

func TestWhoami_LoginErrorClearsOnTheNextStart(t *testing.T) {
	hs := newHarness(t)
	lr := hs.login()
	hs.backend.outcomes <- pollOutcome{err: &signin.FailureError{Text: "denied"}}
	hs.awaitAttempt(lr.Attempt)
	next := hs.login()
	w := hs.whoami()
	if w.LoginError != "" || w.LoginAttempt != next.Attempt || w.LoginState != string(signin.AttemptPending) {
		t.Errorf("after a new start whoami = %+v, want no error and the new attempt pending", w)
	}
}

func (hs *harness) saveKey(key string) {
	hs.t.Helper()
	if rec := hs.do(http.MethodPut, "/api/login/key", `{"key":"`+key+`"}`); rec.Code != http.StatusNoContent {
		hs.t.Fatalf("PUT /api/login/key = %d %s, want 204", rec.Code, rec.Body.String())
	}
}

func TestAPIKey_RefusesLoginAndLogoutAndKeepsTheStoredAccount(t *testing.T) {
	hs := newHarness(t)
	hs.signIn("a@example.com")
	hs.saveKey(" test-key ")
	if w := hs.whoami(); w.State != whoamiSignedIn || w.Auth != textAPIKeyAuth || !w.APIKey || w.Email != "" {
		t.Errorf("with the key whoami = %+v, want the API key named and flagged", w)
	}
	for _, path := range []string{"/api/login", "/api/logout"} {
		if rec := hs.do(http.MethodPost, path, ""); rec.Code != http.StatusConflict {
			t.Errorf("POST %s with the key = %d, want 409", path, rec.Code)
		}
	}
	hs.vault.EngineSpawned("fake")
	if got, _ := hs.vault.EngineKey("fake"); got != "test-key" {
		t.Error("the next engine does not get the key as it was entered, without the spaces around it")
	}
	if rec := hs.do(http.MethodDelete, "/api/login/key", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/login/key = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if w := hs.whoami(); w.State != whoamiSignedIn || w.Email != "a@example.com" || w.APIKey {
		t.Errorf("without the key whoami = %+v, want the stored account, not flagged", w)
	}
}

func TestAPIKey_OneThatWaitsIsNotSignedInAndCanGo(t *testing.T) {
	hs := newHarness(t)
	hs.vault.KeepAPIKeyBack(func() bool { return true })
	hs.saveKey("test-key")
	if w := hs.whoami(); w.State != whoamiUnavailable || !w.APIKey || w.Reason == "" {
		t.Errorf("whoami = %+v, want the key saved, not signed in, and why", w)
	}
	if rec := hs.do(http.MethodDelete, "/api/login/key", ""); rec.Code != http.StatusNoContent || hs.whoami().State != whoamiSignedOut {
		t.Errorf("DELETE = %d, then %+v; want it gone", rec.Code, hs.whoami())
	}
}

func TestAPIKey_RefusesWhatIsNoKeyAndNamesNoValue(t *testing.T) {
	hs := newHarness(t)
	for name, body := range map[string]string{
		"empty": `{"key":"  "}`, "two words": `{"key":"hush hush"}`, "two lines": `{"key":"hush\nhush"}`,
		"not ASCII": `{"key":"húsh"}`, "too long": `{"key":"` + strings.Repeat("h", maxAPIKey+1) + `"}`,
	} {
		rec := hs.do(http.MethodPut, "/api/login/key", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), textKeyShape) || strings.Contains(rec.Body.String(), "hush") {
			t.Errorf("%s = %d %s, want 400 with the sentence alone", name, rec.Code, rec.Body.String())
		}
	}
	if rec := hs.do(http.MethodGet, "/api/login/key", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d, want 405: nobody reads the key back", rec.Code)
	}
	if hs.whoami().APIKey {
		t.Error("a refused key is saved")
	}
}

func TestWhoami_RejectsNonGET(t *testing.T) {
	hs := newHarness(t)
	if rec := hs.do(http.MethodPost, "/api/whoami", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/whoami = %d, want 405", rec.Code)
	}
}

func TestHandleLogin_RejectsBadBodies(t *testing.T) {
	hs := newHarness(t)
	for name, body := range map[string]string{
		"malformed":   "{",
		"flag region": `{"region":"--help"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if rec := hs.do(http.MethodPost, "/api/login", body); rec.Code != http.StatusBadRequest {
				t.Errorf("login with %s = %d, want 400", name, rec.Code)
			}
		})
	}
	big := `{"provider":"` + strings.Repeat("a", 2<<20) + `"}`
	if rec := hs.do(http.MethodPost, "/api/login", big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an oversize body = %d, want 413", rec.Code)
	}
}

func TestLogin_BackendParamRefusalIsA400WithItsText(t *testing.T) {
	hs := newHarness(t)
	hs.backend.beginErr = &signin.FailureError{Text: "Use your portal URL", Err: fmt.Errorf("%w: x", signin.ErrInvalidParams)}
	rec := hs.do(http.MethodPost, "/api/login", `{"provider":"acme.awsapps.com"}`)
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusBadRequest || body.Error != "Use your portal URL" {
		t.Errorf("login = %d %s, want 400 with the backend's text", rec.Code, rec.Body.String())
	}
}

func TestSignInErrorText_UsesTheBackendsWords(t *testing.T) {
	if got := signInErrorText(&signin.FailureError{Text: "no profile"}); got != "no profile" {
		t.Errorf("a backend failure = %q, want its text", got)
	}
	if got := signInErrorText(errors.New("dial tcp: refused")); strings.Contains(got, "dial") {
		t.Errorf("an internal error leaked into the user text: %q", got)
	}
}

func TestValidateProvider(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"empty is allowed", "", false},
		{"valid https URL", "https://view.awsapps.com/start", false},
		{"bare host left to the backend", "acme.awsapps.com", false},
		{"over length rejected", "https://example.com/" + strings.Repeat("a", maxProviderLen), true},
		{"boundary length exactly max accepted", "https://example.com/" + strings.Repeat("a", maxProviderLen-len("https://example.com/")), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateProvider(tc.in)
			if tc.wantErr && err == nil {
				t.Errorf("validateProvider(%q) = nil, want error", tc.in)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("validateProvider(%q) = %v, want nil", tc.in, err)
			}
		})
	}
}

func TestValidateRegion(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"empty is allowed", "", false},
		{"us-east-1", "us-east-1", false},
		{"eu-west-2", "eu-west-2", false},
		{"ap-southeast-1", "ap-southeast-1", false},
		{"cn-north-1 (China)", "cn-north-1", false},
		{"us-gov-west-1 (GovCloud)", "us-gov-west-1", false},
		{"us-iso-east-1 (ISO)", "us-iso-east-1", false},
		{"us-isob-east-1 (ISO-B)", "us-isob-east-1", false},
		{"eu-isoe-west-1 (ISO-E)", "eu-isoe-west-1", false},
		{"flag smuggling rejected", "--help", true},
		{"uppercase rejected", "US-EAST-1", true},
		{"over length rejected", strings.Repeat("a", maxRegionLen+1), true},
		{"empty interior segment rejected", "us--east-1", true},
		{"boundary length exactly max accepted", "aa-" + strings.Repeat("b", maxRegionLen-5) + "-1", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRegion(tc.in)
			if tc.wantErr && err == nil {
				t.Errorf("validateRegion(%q) = nil, want error", tc.in)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("validateRegion(%q) = %v, want nil", tc.in, err)
			}
		})
	}
}

// The account row's strings are upstream text (the identity provider's, through the backend's label); these pin
// that whoami bounds each to one line.
func TestWhoamiFrom_SanitizesAndBoundsEveryIdentityString(t *testing.T) {
	const rlo = "\u202e" // RIGHT-TO-LEFT OVERRIDE

	// A 60 KiB email and a direction override in every field, which the output cap alone allowed.
	huge := strings.Repeat("a", 60*1024) + "@example.com"
	got := whoamiFrom(&signin.Status{Kind: signin.StatusSignedIn, Label: signin.Identity{
		Email:       huge,
		Method:      "Logged in with " + rlo + "detsurt",
		AccountType: "SomethingNew" + rlo + "detsurt",
		StartURL:    "https://" + rlo + "moc.live" + "/start",
		Region:      "us-east-1" + rlo,
	}})

	for name, v := range map[string]string{
		"Email":       got.Email,
		"Auth":        got.Auth,
		"AccountType": got.AccountType,
		"StartURL":    got.StartURL,
		"Region":      got.Region,
	} {
		if len(v) > maxIdentityFieldBytes+len("...") {
			t.Errorf("%s = %d bytes, want <= %d", name, len(v), maxIdentityFieldBytes+3)
		}
		for _, r := range v {
			if textsafe.IsBidiControl(r) {
				t.Errorf("%s = %q still carries U+%04X", name, v, r)
			}
		}
	}
	// Bounded, not emptied: the field still identifies the account.
	if !strings.HasPrefix(got.Email, "aaaa") || !strings.HasSuffix(got.Email, "...") {
		t.Errorf("Email = %q..., want a truncated prefix ending in the cut marker", got.Email[:min(20, len(got.Email))])
	}
}

// TestWhoamiFrom_LeavesOrdinaryIdentityFieldsByteIdentical pins that real emails, region ids and start URLs are untouched.
func TestWhoamiFrom_LeavesOrdinaryIdentityFieldsByteIdentical(t *testing.T) {
	got := whoamiFrom(&signin.Status{Kind: signin.StatusSignedIn, Label: signin.Identity{
		Email: "jean-rené@société.example", Method: "Logged in with Builder ID", AccountType: "BuilderId",
		StartURL: "https://d-9067f19e2b.awsapps.com/start", Region: "eu-west-3",
	}})
	for name, pair := range map[string][2]string{
		"Email":       {got.Email, "jean-rené@société.example"},
		"AccountType": {got.AccountType, "BuilderId"},
		"StartURL":    {got.StartURL, "https://d-9067f19e2b.awsapps.com/start"},
		"Region":      {got.Region, "eu-west-3"},
		"Auth":        {got.Auth, "Logged in with Builder ID"},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want byte-identical %q", name, pair[0], pair[1])
		}
	}
}
