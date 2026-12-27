package composition

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/marotte/internal/subject"
)

// recordingHub keeps every frame broadcast, and with versions set, the forge
// inventory version of each frame's moment.
type recordingHub struct {
	versions *subject.Versions
	frames   []marotte.ServerEvent
	seen     []string
	mu       sync.Mutex
}

func (h *recordingHub) Broadcast(_ context.Context, evt marotte.ServerEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.frames = append(h.frames, evt)
	if h.versions != nil {
		v, _ := h.versions.Current(subject.KindForgeInventory, "github:github.com")
		h.seen = append(h.seen, v)
	}
}

func (*recordingHub) Epoch() string { return "epoch" }

func (h *recordingHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.frames)
}

type quietNotifier struct{}

func (quietNotifier) Notify(context.Context, *marotte.NotificationPayload) {}

// stubGitHub is a plaintext loopback GitHub Enterprise Server whose token is alice's.
func stubGitHub(t *testing.T) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&githubtest.User{Login: "alice", ID: 1})
	return f
}

// webBase is f's web base, the address a sign-in names.
func webBase(f *githubtest.Fake) string {
	conn, _ := f.Connection()
	return conn.WebBaseURL
}

// wiredForges is the manager, routes and notifier composed as Build composes
// them, with a steering sync that writes no file.
type wiredForges struct {
	m        *forges.Manager
	mux      *http.ServeMux
	notifier *forgeNotifier
	hub      *recordingHub
	dir      string
}

func wireForges(t *testing.T) *wiredForges {
	t.Helper()
	isolateForgeGit(t)
	hub := &recordingHub{}
	notifier := &forgeNotifier{hub: hub}
	dir := t.TempDir()
	m := testForges(t, dir, notifier.notify)
	m.Load(t.Context())
	poller := forges.NewPRStatusPoller(forges.NewManagerPRSource(m, func(context.Context) []forges.RepoOrigin { return nil }),
		quietNotifier{}, func() forges.Gate { return forges.Gate{} })
	notifier.poller, notifier.steer = poller, quietSteering(t, m)
	mux := http.NewServeMux()
	forges.NewHTTPHandler(m).RegisterRoutes(mux)
	return &wiredForges{m: m, mux: mux, notifier: notifier, hub: hub, dir: dir}
}

// testForges is a forge manager over dir whose background reads end with the
// test. Its own context: t's is already cancelled in a cleanup.
func testForges(t *testing.T, dir string, notify func(context.Context, forges.Change)) *forges.Manager {
	t.Helper()
	m := forges.NewManager(dir, notify)
	t.Cleanup(func() { closeForges(t, m) })
	return m
}

// closeForges ends m's background reads, then closes its store and key file, as the app's shutdown does.
func closeForges(t *testing.T, m *forges.Manager) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.Shutdown(ctx); err != nil {
		t.Errorf("forges Shutdown() = %v, want nil", err)
	}
	if err := m.Close(); err != nil {
		t.Errorf("forges Close() = %v, want nil", err)
	}
}

// testSteering is a steering sync over m regenerating through generate, whose
// syncs end with the test.
func testSteering(t *testing.T, m *forges.Manager, generate func(context.Context) error) *forgeSteering {
	t.Helper()
	s := newForgeSteering(context.WithoutCancel(t.Context()), m, generate)
	t.Cleanup(s.close)
	return s
}

// quietSteering is a steering sync over m whose regeneration does nothing.
func quietSteering(t *testing.T, m *forges.Manager) *forgeSteering {
	t.Helper()
	return testSteering(t, m, func(context.Context) error { return nil })
}

func (w *wiredForges) send(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	w.mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))
	return rec
}

func (w *wiredForges) signIn(t *testing.T, f *githubtest.Fake) string {
	t.Helper()
	web := webBase(f)
	body, err := json.Marshal(map[string]any{
		"kind": "github", "host": strings.TrimPrefix(web, "http://"), "token": "ghp-test",
		"web_base_url": web, "plaintext_http": true, "private_addresses": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := w.send(t, http.MethodPost, "/api/forges/login", string(body))
	var got forges.LoginResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.ForgeID == "" {
		t.Fatalf("POST /api/forges/login = %d %s, want 200 with the minted id", rec.Code, rec.Body)
	}
	return got.ForgeID
}

// signOut removes connection id as Sources does, naming the account its row shows.
func (w *wiredForges) signOut(t *testing.T, id string) {
	t.Helper()
	var list struct {
		Forges []forges.ConfiguredForge `json:"forges"`
	}
	if rec := w.send(t, http.MethodGet, "/api/forges", ""); json.Unmarshal(rec.Body.Bytes(), &list) != nil {
		t.Fatalf("GET /api/forges = %d %s", rec.Code, rec.Body)
	}
	i := slices.IndexFunc(list.Forges, func(f forges.ConfiguredForge) bool { return f.ID == id })
	if i < 0 {
		t.Fatalf("GET /api/forges lists no row %s", id)
	}
	path := "/api/forges/" + id + "?account=" + url.QueryEscape(list.Forges[i].Account)
	if rec := w.send(t, http.MethodDelete, path, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE the connection = %d %s", rec.Code, rec.Body)
	}
}

func hostsOf(snap steering.ForgeSnapshot) []string {
	out := make([]string, 0, len(snap.Providers))
	for _, p := range snap.Providers {
		out = append(out, p.Host)
	}
	return out
}

// A chat started right after a sign-in or a sign-out lists the right accounts,
// and a check whose only news is its time notifies nothing.
func TestForgeNotify_ANewChatSeesTheAccountAtOnce(t *testing.T) {
	f := stubGitHub(t)
	w := wireForges(t)
	host := strings.TrimPrefix(webBase(f), "http://")

	id := w.signIn(t, f)
	if got := hostsOf(forgeSnapshot(w.m)); len(got) != 1 || got[0] != host {
		t.Fatalf("forgeSnapshot right after the sign-in = %v, want [%s]", got, host)
	}
	w.signOut(t, id)
	if got := hostsOf(forgeSnapshot(w.m)); len(got) != 0 {
		t.Fatalf("forgeSnapshot right after the sign-out = %v, want none", got)
	}

	w.signIn(t, f)
	whoamis := func() int { return f.Sent("GET /user") }
	before, reads := w.hub.count(), whoamis()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		forges.NewKeeper(w.m).Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for whoamis() == reads {
		if time.Now().After(deadline) {
			t.Fatal("the keeper pass sent no check within ten seconds")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if got := w.hub.count(); got != before {
		t.Errorf("a pass whose check changed only checked_at broadcast %d frames, want none", got-before)
	}
}

// A sign-in drops the replaced account's inventory before any tab is told, so
// no tab re-reads the old account's entry on the broadcast.
func TestForgeNotify_ASignInDropsTheInventoryBeforeTheBroadcast(t *testing.T) {
	versions := &subject.Versions{}
	hub := &recordingHub{versions: versions}
	poller := forges.NewPRStatusPoller(nil, quietNotifier{}, func() forges.Gate { return forges.Gate{} },
		forges.WithInventoryPush(versions, hub))
	m := testForges(t, t.TempDir(), func(context.Context, forges.Change) {})
	n := &forgeNotifier{hub: hub, poller: poller, steer: quietSteering(t, m)}
	before, _ := versions.Current(subject.KindForgeInventory, "github:github.com")

	n.notify(t.Context(), forges.Change{ID: "github:github.com", AccountChanged: true})

	if len(hub.seen) != 1 || hub.seen[0] == before {
		t.Errorf("inventory version at the broadcast = %v, was %q: want it already moved by the drop", hub.seen, before)
	}
}

// Wiring the notifier after the manager makes construction order load-bearing,
// so a change notified before the poller is wired says so and sends nothing.
func TestForgeNotify_BeforeWiringLogsAndBroadcastsNothing(t *testing.T) {
	logs := captureDefaultLogger(t)
	hub := &recordingHub{}
	n := &forgeNotifier{hub: hub}

	n.notify(t.Context(), forges.Change{ID: "github:github.com", AccountChanged: true})

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("notify before wiring logged %d lines, want one:\n%s", len(lines), logs)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("decode the line %q: %v", lines[0], err)
	}
	if rec["level"] != "ERROR" || rec["msg"] != "forges: a change was notified before the forge poller was wired" ||
		rec["connection"] != "github:github.com" {
		t.Errorf("logged %v, want the one Error line naming the connection", rec)
	}
	if got := hub.count(); got != 0 {
		t.Errorf("notify before wiring broadcast %d frames, want none", got)
	}
}
