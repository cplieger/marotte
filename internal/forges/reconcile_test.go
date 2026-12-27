package forges

// git's credential helper registrations follow the usable connections, healed
// at every Load and every keeper pass, and the helper process reads the
// credential store without writing it.

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/testsupport"
)

func TestReconcileGit_HealsALostEntryAtLoadAndEachPass(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	h.signedIn(t, KindGitHub, "", "ghp_secret", "")
	want := []string{"", h.helperValue(t)}
	lose := func() {
		t.Helper()
		if _, err := runGitConfig(t.Context(), "--unset-all", "credential."+githubOrigin+".helper"); err != nil {
			t.Fatalf("Setup: remove the entry: %v", err)
		}
	}

	lose()
	h.m.Load(t.Context())
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, want) {
		t.Errorf("credential.%s.helper after a Load = %q, want %q restored", githubOrigin, got, want)
	}
	lose()
	NewKeeper(h.m).pass(t.Context())
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, want) {
		t.Errorf("credential.%s.helper after a keeper pass = %q, want %q restored", githubOrigin, got, want)
	}
}

func TestReconcileGit_HelperFollowsUsableRows(t *testing.T) {
	core := newWhoForge(t)
	h := newConnectHarness(t, reach(core)...)
	const foreign = "!/usr/bin/gh auth git-credential"
	writeGitConfig(t, filepath.Join(h.home, ".gitconfig"), "[credential \""+githubOrigin+"\"]\n\thelper =\n\thelper = "+foreign+"\n")
	h.signedIn(t, KindGitHub, "", "ghp_secret", "")
	m := h.m
	ours := h.helperValue(t)
	registered := []string{"", foreign, "", ours}
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, registered) {
		t.Fatalf("Setup: credential.%s.helper = %q, want %q", githubOrigin, got, registered)
	}

	core.answer(whoForbidden)
	if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
		t.Fatal(err)
	}
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, []string{"", foreign}) {
		t.Errorf("credential.%s.helper after a refusal = %q, want only the foreign pair", githubOrigin, got)
	}
	core.answer(whoOK)
	if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
		t.Fatal(err)
	}
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, registered) {
		t.Errorf("credential.%s.helper after a revival = %q, want %q", githubOrigin, got, registered)
	}

	// The row re-addressed to a plaintext origin, as a sign-in to it installs.
	m.mu.Lock()
	moved := *m.conns[ghID]
	moved.spec.WebBaseURL, moved.spec.PlaintextHTTP = "http://github.com", true
	m.conns[ghID] = &moved
	m.mu.Unlock()
	m.reconcileGit(t.Context())
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, []string{"", foreign}) {
		t.Errorf("credential.%s.helper after re-addressing = %q, want only the foreign pair", githubOrigin, got)
	}
	if got := helperValuesFor(t, "http://github.com"); !slices.Equal(got, []string{"", ours}) {
		t.Errorf("credential.http://github.com.helper after re-addressing = %q, want ours", got)
	}
}

// parkedOnGitMu reports whether a goroutine waits for gitMu inside reconcileGit.
func parkedOnGitMu() bool {
	return slices.ContainsFunc(testsupport.Goroutines(), func(g string) bool {
		return strings.Contains(g, "[sync.Mutex.Lock") && strings.Contains(g, ".(*Manager).reconcileGit(")
	})
}

// queuedReconcile starts reconcileGit on ctx while the test holds gitMu, and
// returns once it waits for the lock; release lets it run and waits for it.
func queuedReconcile(t *testing.T, ctx context.Context, m *Manager) (release func()) {
	t.Helper()
	m.gitMu.Lock()
	done := make(chan struct{})
	go func() {
		m.reconcileGit(ctx)
		close(done)
	}()
	var once sync.Once
	release = func() {
		once.Do(func() {
			m.gitMu.Unlock()
			<-done
		})
	}
	t.Cleanup(release)
	waitFor(t, "the reconcile to wait for gitMu", parkedOnGitMu)
	return release
}

func TestReconcileGit_AQueuedReconcileReadsTheRowsItWaitedFor(t *testing.T) {
	m, _ := checkManager(t, newWhoForge(t))
	release := queuedReconcile(t, t.Context(), m)

	added := specFor(KindGitea, "gitea.test")
	m.mu.Lock()
	c := *m.conns[ghID]
	c.spec = added
	m.conns[added.ID] = &c
	m.mu.Unlock()
	release()

	want := []string{"", mustHelperValue(t, testHelperBin, m.configDir)}
	if got := helperValuesFor(t, added.webBase()); !slices.Equal(got, want) {
		t.Errorf("credential.%s.helper after a reconcile queued before the row was installed = %q, want %q",
			added.webBase(), got, want)
	}
}

func TestReconcileGit_AnEndedCallerLogsNoWarning(t *testing.T) {
	noWarning := func(t *testing.T, logs *capture.Recorder) {
		t.Helper()
		for _, r := range logs.Records() {
			if r.Level >= slog.LevelWarn {
				t.Errorf("a reconcile whose caller left logged %s %q, want no warning: git did not fail", r.Level, r.Message)
			}
		}
	}

	t.Run("cancelled while it waits for the lock", func(t *testing.T) {
		m, _ := checkManager(t, newWhoForge(t))
		logs := capture.Default(t)
		ctx, cancel := context.WithCancel(t.Context())
		release := queuedReconcile(t, ctx, m)
		cancel()
		release()
		noWarning(t, logs)
	})

	t.Run("cancelled during the rewrite", func(t *testing.T) {
		m, _ := checkManager(t, newWhoForge(t))
		if _, err := runGitConfig(t.Context(), "--unset-all", "credential."+githubOrigin+".helper"); err != nil {
			t.Fatalf("Setup: remove the entry: %v", err)
		}
		const stale = "credential.https://stale.test.helper"
		for _, v := range []string{"", mustHelperValue(t, testHelperBin, m.configDir)} {
			if _, err := runGitConfig(t.Context(), "--add", stale, v); err != nil {
				t.Fatalf("Setup: register a stale helper: %v", err)
			}
		}
		logs := capture.Default(t)
		ctx, cancel := context.WithCancel(t.Context())
		m.executable = func() (string, error) {
			cancel()
			return testHelperBin, nil
		}
		m.reconcileGit(ctx)
		noWarning(t, logs)
	})
}

// The helper opens the store read-only: a get leaves every file of it as it
// was.
func TestCredentialHelper_ReadsTheStoreReadOnly(t *testing.T) {
	cfg := t.TempDir()
	seedHelperConnections(t, cfg, map[string]helperConnection{"forge": helperOn(KindGitHub, "forge.test", "kept-token")})
	storeFile := filepath.Join(cfg, credentialStoreDir, sealedStoreFile)
	before := fileBytes(t, storeFile)
	infoBefore, err := os.Stat(storeFile)
	if err != nil {
		t.Fatal(err)
	}

	code, out, _ := runHelper(t, cfg, "get", "protocol=https\nhost=forge.test\n\n")
	if code != 0 || !strings.Contains(out, "password=kept-token") {
		t.Fatalf("the helper = %d %q, want the stored credential", code, out)
	}
	infoAfter, err := os.Stat(storeFile)
	if err != nil {
		t.Fatal(err)
	}
	if fileBytes(t, storeFile) != before || !os.SameFile(infoBefore, infoAfter) || infoAfter.Mode() != infoBefore.Mode() {
		t.Error("the helper's get rewrote the store file, want it read and left as it was")
	}
}

// unopenableStore makes cfg's forge store a directory forgeapi refuses to open,
// and answers the func that narrows it again.
func unopenableStore(t *testing.T, cfg string) (narrow func()) {
	t.Helper()
	dir := filepath.Join(cfg, credentialStoreDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	narrow = func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("narrow the store: %v", err)
		}
	}
	t.Cleanup(narrow)
	return narrow
}

func TestLoad_AnUnusableStoreHealsWithoutARestart(t *testing.T) {
	t.Run("the store directory's mode", func(t *testing.T) {
		isolateGit(t)
		cfg := t.TempDir()
		seedConnections(t, cfg, "bob", githubRecord())
		narrow := unopenableStore(t, cfg)
		core := newWhoForge(t)
		m, changes := loadedManager(t, cfg, reach(core)...)
		k := NewKeeper(m)
		if rows := m.List(); len(rows) != 0 || m.storeError() == "" {
			t.Fatalf("rows over an unopenable store = %+v, store error %q; want none and the reason", rows, m.storeError())
		}
		k.pass(t.Context())
		if n := len(core.Requests()); n != 0 {
			t.Errorf("a pass over an unusable store sent %d requests, want none", n)
		}
		probe := httptest.NewRecorder()
		repoRoutes(m).ServeHTTP(probe, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/forges/"+ghID+"/probe", nil))
		if probe.Code != http.StatusServiceUnavailable || decodeBody(t, probe)["code"] != codeConnectionUnusable {
			t.Errorf("a Check over an unusable store = %d %s, want 503 connection_unusable", probe.Code, probe.Body)
		}

		narrow()
		k.pass(t.Context())
		if got := viewFor(t, m, ghID); got.Status != forgeConnected || m.storeError() != "" {
			t.Errorf("row after the store was repaired and a pass = %+v, store error %q; want connected and none", got, m.storeError())
		}
		if _, err := m.reader(ghID); err != nil {
			t.Errorf("reader() after the heal = %v, want a client", err)
		}
		if got := changes.all(); len(got) == 0 || got[0] != (Change{}) || slices.Index(got[1:], Change{}) >= 0 {
			t.Errorf("the heal notified %+v, want one change of every row first and no other", got)
		}
	})

	t.Run("one Error line per verdict", func(t *testing.T) {
		isolateGit(t)
		cfg := t.TempDir()
		seedConnections(t, cfg, "bob", githubRecord())
		narrow := unopenableStore(t, cfg)
		logs := capture.Default(t)
		m, _ := loadedManager(t, cfg, reach(newWhoForge(t))...)
		k := NewKeeper(m)
		k.pass(t.Context())
		k.pass(t.Context())
		narrow()
		k.pass(t.Context())

		var errorLines []string
		for _, r := range logs.Records() {
			if r.Level == slog.LevelError {
				errorLines = append(errorLines, r.Message)
			}
		}
		if len(errorLines) != 1 || !strings.Contains(string(rendered(t, logs)), credentialStoreDir) {
			t.Errorf("a boot Load, two passes and a heal logged Error lines %q, want one naming the store", errorLines)
		}
	})
}

func TestGrantStart_ReadsTheManagersHealth(t *testing.T) {
	e := newGrantEndpoint(t, pendingAnswer)
	h := newConnectHarness(t)
	restore := widenStore(t, h.m)

	if rec := h.do(t, http.MethodPost, githubGrantStart, e.startBody(applianceClientID)); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("start over an unreadable store = %d %s, want 503", rec.Code, rec.Body)
	}
	restore()
	NewKeeper(h.m).pass(t.Context())
	if rec := h.do(t, http.MethodPost, githubGrantStart, e.startBody(applianceClientID)); rec.Code != http.StatusOK {
		t.Errorf("start after the heal = %d %s, want 200 with no restart", rec.Code, rec.Body)
	}
}
