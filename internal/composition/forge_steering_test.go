package composition

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/marotte/internal/workspace"
)

// countingSteering is w's steering sync with its regenerations counted.
func countingSteering(t *testing.T, w *wiredForges) (*forgeSteering, *atomic.Int32) {
	t.Helper()
	generated := &atomic.Int32{}
	s := testSteering(t, w.m, func(context.Context) error { generated.Add(1); return nil })
	w.notifier.steer = s
	return s, generated
}

func (s *forgeSteering) held() steering.ForgeSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// waitFor polls cond until it holds, failing with what after five seconds.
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

// At boot, the sync wire hands back writes a saved connection into the steering
// file's forge section, with the forge down.
func TestForgeSteering_BootSyncWritesASavedConnectionToTheSteeringFile(t *testing.T) {
	srv, _ := stubGitHub(t)
	w := wireForges(t)
	w.signIn(t, srv)
	srv.Close()

	notifier := &forgeNotifier{hub: &recordingHub{}}
	m := testForges(t, w.dir, notifier.notify)
	m.Load(t.Context())
	poller := forges.NewPRStatusPoller(forges.NewManagerPRSource(m, func(context.Context) []forges.RepoOrigin { return nil }),
		quietNotifier{}, func() forges.Gate { return forges.Gate{} })
	steer := steering.New(steering.Config{WorkDir: t.TempDir(), ConfigDir: t.TempDir(), ToolsDir: t.TempDir()})

	s := notifier.wire(context.WithoutCancel(t.Context()), poller, m, steer)
	t.Cleanup(s.close)
	s.sync()

	path := workspace.KiroSteeringPath("environment.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the steering file: %v", err)
	}
	for _, want := range []string{"## Connected forges", "- Authenticated as: alice"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
}

// sync regenerates only when the snapshot moved: a sync with nothing new does
// not, a sign-out does.
func TestForgeSteering_SyncRegeneratesOnlyWhenTheSnapshotMoves(t *testing.T) {
	srv, _ := stubGitHub(t)
	w := wireForges(t)
	s, generated := countingSteering(t, w)

	id := w.signIn(t, srv)
	waitFor(t, "the sign-in's regeneration", func() bool {
		return generated.Load() == 1 && len(s.held().Providers) == 1
	})
	settled := generated.Load()
	s.sync()
	if got := generated.Load(); got != settled {
		t.Errorf("a sync with nothing moved regenerated, %d times in all, want still %d", got, settled)
	}

	if rec := w.send(t, http.MethodDelete, "/api/forges/"+id, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE the connection = %d %s", rec.Code, rec.Body)
	}
	waitFor(t, "a regeneration for the sign-out", func() bool {
		return generated.Load() > settled && len(s.held().Providers) == 0
	})
}

// close ends a steering sync in flight, through its context, and returns only
// once it has; a kick after it starts nothing.
func TestForgeSteeringClose_EndsAndWaitsForASyncInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := testForges(t, t.TempDir(), func(context.Context, forges.Change) {})
		var calls atomic.Int32
		var ended error
		s := testSteering(t, m, func(ctx context.Context) error {
			calls.Add(1)
			<-ctx.Done()
			ended = ctx.Err()
			return ctx.Err()
		})
		s.kick()
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("regenerations in flight before the stop = %d, want 1", got)
		}

		s.close()
		if !errors.Is(ended, context.Canceled) {
			t.Errorf("the sync's regeneration ended with %v when the stop returned, want context.Canceled", ended)
		}
		s.kick()
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Errorf("regenerations after the stop = %d, want none beyond the first", got-1)
		}
	})
}

// A sync whose Generate ignores its context holds only its own stop: App.Shutdown
// reaches the runtime teardown and the sign-in wait before it waits on the sync,
// and the tools steering stop after it.
func TestApp_ShutdownWaitsOnForgeSteeringOnlyAfterTheRuntimeTeardown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := testForges(t, t.TempDir(), func(context.Context, forges.Change) {})
		release := make(chan struct{})
		s := testSteering(t, m, func(context.Context) error {
			<-release
			return nil
		})
		s.kick()
		synctest.Wait()

		var order []string
		var mu sync.Mutex
		step := func(name string) func() {
			return func() {
				mu.Lock()
				order = append(order, name)
				mu.Unlock()
			}
		}
		app := &App{
			stopScheduleRunner: step("schedule runner"),
			stopKiro:           step("kiro"),
			stopForges:         func() { shutdownWithin("forge reads", m.Shutdown) },
			stopApp:            step("app"),
			waitSignIn:         step("sign-in"),
			stopForgeSteering:  func() { s.close(); step("forge steering")() },
			stopToolsSteering:  step("tools steering"),
		}
		done := make(chan struct{})
		go func() {
			app.Shutdown()
			close(done)
		}()
		synctest.Wait()
		mu.Lock()
		early := slices.Clone(order)
		mu.Unlock()
		if want := []string{"schedule runner", "kiro", "app", "sign-in"}; !slices.Equal(early, want) {
			t.Errorf("stops run while a sync held its Generate = %v, want %v", early, want)
		}

		close(release)
		<-done
		want := []string{"schedule runner", "kiro", "app", "sign-in", "forge steering", "tools steering"}
		if !slices.Equal(order, want) {
			t.Errorf("App.Shutdown stop order = %v, want %v", order, want)
		}
	})
}
