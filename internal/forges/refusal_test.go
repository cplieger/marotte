package forges

// A refusal is durable: it survives a restart, git's helper is unregistered
// for its origin, and no reader sends a request through the row until the
// remedy its status names revives it.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// refusalLeg is one forge refusing a signed-in account's identity read.
type refusalLeg struct {
	forge  func(t *testing.T) (refusingForge, []forgeapi.Option)
	name   string
	kind   Kind
	status ForgeStatus
}

// refusingForge is a test forge whose identity read can be made to refuse and
// to answer again.
type refusingForge interface {
	refuse()
	heal()
	sent() int
}

type githubRefusing struct {
	*githubtest.Fake
	status int
	body   string
}

func (f *githubRefusing) refuse() { f.Answer("GET /user", f.status, nil, f.body) }
func (f *githubRefusing) heal() {
	f.Answer("GET /user", http.StatusOK, nil, `{"id":42,"login":"alice","name":"Alice"}`)
}
func (f *githubRefusing) sent() int { return len(f.Requests()) }

type gitlabRefusing struct{ *gitlabtest.Fake }

func (f gitlabRefusing) refuse() {
	f.Answer("GET /user", http.StatusForbidden, nil,
		`{"error":"insufficient_scope","error_description":"The request requires higher privileges than provided by the access token.","scope":"api read_user"}`)
}

func (f gitlabRefusing) heal() {
	f.Answer("GET /user", http.StatusOK, nil, `{"id":1,"username":"alice","name":"Alice"}`)
}
func (f gitlabRefusing) sent() int { return len(f.Requests()) }

func TestRefusal_SurvivesARestartAndGitDeclines(t *testing.T) {
	github := func(status int, body string) func(t *testing.T) (refusingForge, []forgeapi.Option) {
		return func(t *testing.T) (refusingForge, []forgeapi.Option) {
			f := aliceGitHub(t)
			return &githubRefusing{Fake: f, status: status, body: body}, append(reach(f), forgeapi.WithRetries(0))
		}
	}
	legs := []refusalLeg{
		{
			name: "a bare 401", kind: KindGitHub, status: forgeReconnect,
			forge: github(http.StatusUnauthorized, `{"message":"Bad credentials"}`),
		},
		{
			name: "a scope refusal", kind: KindGitLab, status: forgeRefused,
			forge: func(t *testing.T) (refusingForge, []forgeapi.Option) {
				f, opt := testGitLab(t, "alice")
				return gitlabRefusing{f}, []forgeapi.Option{opt, forgeapi.WithRetries(0)}
			},
		},
		{
			name: "a 404", kind: KindGitHub, status: forgeRefused,
			forge: github(http.StatusNotFound, `{"message":"Not Found"}`),
		},
	}
	for _, leg := range legs {
		t.Run(leg.name, func(t *testing.T) { refusalSurvives(t, &leg) })
	}
}

func refusalSurvives(t *testing.T, leg *refusalLeg) {
	forge, opts := leg.forge(t)
	h := newConnectHarness(t, opts...)
	id := h.signedIn(t, leg.kind, "", "pat-secret", "")
	host := viewFor(t, h.m, id).Host
	forge.refuse()
	NewKeeper(h.m).pass(t.Context())
	if got := viewFor(t, h.m, id); got.Status != leg.status {
		t.Fatalf("row after the refusal = %+v, want %s", got, leg.status)
	}

	again := restarted(t, h.m)
	if got := viewFor(t, again, id); got.Status != leg.status {
		t.Errorf("row after a restart = %+v, want %s", got, leg.status)
	}
	sent := forge.sent()
	NewKeeper(again).pass(t.Context())
	if helperRegistered(t, h.cfgDir, host) {
		t.Errorf("git's config names marotte's helper for %s, a refused account's origin, want it unregistered", host)
	}
	if leg.kind == KindGitHub {
		if token := again.GitHubToken(t.Context()); token != "" {
			t.Errorf("GitHubToken() = %q, want nothing for a refused account", token)
		}
	}
	mux := repoRoutes(again)
	for _, path := range []string{"/api/forges/" + id + "/repos", "/api/forges/" + id + "/capabilities"} {
		if rec := getRoute(t, mux, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d %s, want 404", path, rec.Code, rec.Body)
		}
	}
	if n := forge.sent() - sent; n != 0 {
		t.Errorf("a pass, the helper and the routes sent %d requests to the forge, want none", n)
	}

	forge.heal()
	probe := httptest.NewRecorder()
	mux.ServeHTTP(probe, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/forges/"+id+"/probe", nil))
	if leg.status == forgeReconnect {
		if probe.Code != http.StatusConflict || decodeBody(t, probe)["code"] != codeReconnectRequired {
			t.Errorf("Check of a reconnect row = %d %s, want 409 reconnect_required", probe.Code, probe.Body)
		}
		if n := forge.sent() - sent; n != 0 {
			t.Errorf("the Check sent %d requests, want none", n)
		}
		live := &connectHarness{m: again, mux: repoRoutes(again), cfgDir: h.cfgDir}
		live.signedIn(t, leg.kind, "", "pat-new", "")
		again = restarted(t, again)
		mux = repoRoutes(again)
	} else if probe.Code != http.StatusOK {
		t.Errorf("Check with the forge fixed = %d %s, want 200", probe.Code, probe.Body)
	}
	if got := viewFor(t, again, id); got.Status != forgeConnected {
		t.Errorf("row after its remedy = %+v, want connected", got)
	}
	sent = forge.sent()
	if rec := getRoute(t, mux, "/api/forges/"+id+"/repos"); rec.Code != http.StatusOK || forge.sent() == sent {
		t.Errorf("GET repos after the remedy = %d %s with %d forge requests, want 200 through the forge",
			rec.Code, rec.Body, forge.sent()-sent)
	}
}

func TestRefused_NoReaderSendsARequest(t *testing.T) {
	core := newWhoForge(t)
	core.answer(whoUnauthorized)
	m, _ := checkManager(t, core)
	if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
		t.Fatalf("check() = %v", err)
	}
	if got := viewFor(t, m, ghID); got.Status != forgeReconnect {
		t.Fatalf("Setup: row after a 401 = %+v, want reconnect", got)
	}
	sent := len(core.Requests())
	src := NewManagerPRSource(m, fixedOrigins(RepoOrigin{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"}))
	p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{present: true}).Open)
	p.sweep(t.Context())
	mux := inventoryRoutes(m, p)

	if reads := src.Read(t.Context(), true, firstPage); len(reads) != 0 {
		t.Errorf("a present read = %+v, want no connection read", reads)
	}
	if token := m.GitHubToken(t.Context()); token != "" {
		t.Errorf("GitHubToken() = %q, want nothing", token)
	}
	for _, path := range []string{"/api/forges/" + ghID + "/repos", githubCapsPath} {
		if rec := getRoute(t, mux, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
	if got := readInventory(t, mux); len(got) != 0 {
		t.Errorf("inventory = %+v, want the refused row left out", got)
	}
	if n := len(core.Requests()) - sent; n != 0 {
		t.Errorf("the readers sent %d requests to the forge, want none", n)
	}
}

// A verdict the store cannot take installs what a restart would load from the
// store as it stands, so the live row, git's helper and a restart agree; the
// keeper repeats the whole verdict once the store is writable.
func TestCheck_AFailedStandingWriteKeepsTheDurableView(t *testing.T) {
	t.Run("a refusal", func(t *testing.T) {
		core := newWhoForge(t)
		m, _ := checkManager(t, core)
		core.answer(whoUnauthorized)
		restore := failingWrites(t, m)

		NewKeeper(m).pass(t.Context())
		got := viewFor(t, m, ghID)
		if got.Status != forgeRetrying || got.Error == nil || !strings.Contains(got.Error.Message, "refused") ||
			!strings.Contains(got.Error.Message, "disk refused the write") {
			t.Fatalf("row after an unsavable refusal = %+v, want retrying naming the refusal and the write failure", got)
		}
		if _, doc := storedRecord(t, m, ghID); doc.Standing != standingUsable {
			t.Errorf("stored standing = %q, want the record still usable, as a restart loads it", doc.Standing)
		}
		if _, err := m.reader(ghID); err != nil {
			t.Errorf("reader() = %v, want the row still serving as the store says", err)
		}
		if !helperRegistered(t, m.configDir, "github.com") {
			t.Error("git's config names no marotte helper for github.com, want it registered while the store holds the row usable")
		}

		restore()
		NewKeeper(m).pass(t.Context())
		if got := viewFor(t, m, ghID); got.Status != forgeReconnect {
			t.Errorf("row after the next pass with the store writable = %+v, want reconnect", got)
		}
		if _, doc := storedRecord(t, m, ghID); doc.Standing != standingReconnect {
			t.Errorf("stored standing = %q, want reconnect", doc.Standing)
		}
		if helperRegistered(t, m.configDir, "github.com") {
			t.Error("git's config names marotte's helper for github.com after the reconnect verdict was saved, want it unregistered")
		}
		if row := viewFor(t, restarted(t, m), ghID); row.Status != forgeReconnect {
			t.Errorf("a restart loads %+v, want reconnect", row)
		}
	})

	t.Run("a revival", func(t *testing.T) {
		isolateGit(t)
		cfg := t.TempDir()
		seedStanding(t, cfg, githubRecord(), standingRefused)
		core := newWhoForge(t)
		m, _ := loadedManager(t, cfg, reach(core)...)
		restore := failingWrites(t, m)

		if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
			t.Fatalf("Check() = %v", err)
		}
		got := viewFor(t, m, ghID)
		if got.Status != forgeRefused || got.Error == nil || !strings.Contains(got.Error.Message, "disk refused the write") ||
			!strings.Contains(got.Error.Message, "the forge accepted this account") {
			t.Fatalf("row after an unsavable revival = %+v, want still refused naming the acceptance and the write failure", got)
		}
		if _, err := m.reader(ghID); err == nil {
			t.Error("reader() of a row the store still refuses = a handle, want refused")
		}
		if helperRegistered(t, cfg, "github.com") {
			t.Error("git's config names marotte's helper for github.com while the store still refuses the row, want it unregistered")
		}
		restore()
		if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
			t.Fatalf("Check() = %v", err)
		}
		if got := viewFor(t, m, ghID); got.Status != forgeConnected {
			t.Errorf("row after a Check with the store writable = %+v, want connected", got)
		}
	})

	t.Run("a revival the forge did not answer", func(t *testing.T) {
		isolateGit(t)
		cfg := t.TempDir()
		seedStanding(t, cfg, githubRecord(), standingRefused)
		core := newWhoForge(t)
		core.answer(whoTransient)
		m, _ := loadedManager(t, cfg, reach(core)...)
		failingWrites(t, m)

		if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
			t.Fatalf("Check() = %v", err)
		}
		got := viewFor(t, m, ghID)
		if got.Status != forgeRefused || got.Error == nil {
			t.Fatalf("row after an unsavable check the forge did not answer = %+v, want still refused", got)
		}
		if msg := got.Error.Message; strings.Contains(msg, "accepted") || !strings.Contains(msg, "did not answer the check (") ||
			!strings.Contains(msg, "cannot reach the forge") || !strings.Contains(msg, "disk refused the write") {
			t.Errorf("message = %q, want it to name the forge's missing answer and the write failure, never an acceptance", msg)
		}
	})
}
