package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestEnsureCodeIntelligence_Guards pins the no-op paths; reaching an observer pass would fail or hang, so returning
// cleanly is the assertion where no observer is set.
func TestEnsureCodeIntelligence_Guards(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "lsp.json")

	t.Run("not wired is a no-op", func(t *testing.T) {
		h, _, _ := newTestHub(t)
		h.ensureCodeIntelligence(t.Context())
	})

	t.Run("existing config is a no-op", func(t *testing.T) {
		h, _, _ := newTestHub(t)
		if err := os.WriteFile(cfgPath, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		gateCalled := false
		h.SetCodeIntelligence(cfgPath, func() bool { gateCalled = true; return true })
		h.ensureCodeIntelligence(t.Context())
		if gateCalled {
			t.Error("gate consulted although lsp.json already exists")
		}
		if err := os.Remove(cfgPath); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("closed gate is a no-op", func(t *testing.T) {
		h, _, _ := newTestHub(t)
		h.SetCodeIntelligence(cfgPath, func() bool { return false })
		h.ensureCodeIntelligence(t.Context())
		if h.ciBusy.Load() {
			t.Error("in-flight guard left set on the closed-gate path")
		}
	})

	t.Run("an engine spawned with code intelligence off is a no-op", func(t *testing.T) {
		h, _, _ := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		br := oneObserver(t, h)
		br.callResults = map[string]json.RawMessage{
			methodKiroCodeIntel: json.RawMessage(`{"success":true,"message":"started go"}`),
		}
		h.engine.mu.Lock()
		h.engine.codeIntel = false
		h.engine.mu.Unlock()
		gateCalled := false
		h.SetCodeIntelligence(filepath.Join(t.TempDir(), "lsp.json"), func() bool { gateCalled = true; return true })
		h.ensureCodeIntelligence(t.Context())
		if slices.Contains(br.callLog(), methodKiroCodeIntel) {
			t.Error("init sent to an engine that has no code tool, which KAS refuses")
		}
		if gateCalled {
			t.Error("gate consulted, running every tool's probe, for an init the running engine refuses")
		}
	})

	t.Run("cancelled ctx is a no-op", func(t *testing.T) {
		h, _, _ := newTestHub(t)
		gateCalled := false
		h.SetCodeIntelligence(cfgPath, func() bool { gateCalled = true; return true })
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		h.ensureCodeIntelligence(ctx)
		if gateCalled {
			t.Error("gate consulted, running every tool's probe, for an init a cancelled ctx can only fail")
		}
	})
}

// TestEnsureCodeIntelligence_WiredAndUnconfiguredRunsTheInit pins the one path that acts: a guard
// firing too wide silently disables code intelligence.
func TestEnsureCodeIntelligence_WiredAndUnconfiguredRunsTheInit(t *testing.T) {
	logs := captureLogs(t)
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	br := oneObserver(t, h)
	br.callResults = map[string]json.RawMessage{
		methodKiroCodeIntel: json.RawMessage(`{"success":true,"message":"started go, typescript"}`),
	}
	// A path that does not exist yet is the trigger.
	h.SetCodeIntelligence(filepath.Join(t.TempDir(), "lsp.json"), func() bool { return true })

	h.ensureCodeIntelligence(t.Context())

	if !slices.Contains(br.callLog(), methodKiroCodeIntel) {
		t.Fatalf("no code-intelligence init was issued; calls were %v", br.callLog())
	}
	if h.ciBusy.Load() {
		t.Error("the in-flight guard was left set, so no later trigger can ever retry")
	}
	out := logs.String()
	if !strings.Contains(out, `"msg":"code intelligence initialized"`) {
		t.Errorf("a completed init said nothing: %s", out)
	}
	if !strings.Contains(out, `"detail":"started go, typescript"`) {
		t.Errorf("the init line drops KAS's own report of what it started: %s", out)
	}
}

// A kicked activation is the runtime's: Shutdown waits for one in flight, and a
// kick once Shutdown has run starts nothing.
func TestKickCodeIntelligence_ShutdownWaitsAndRefusesLaterKicks(t *testing.T) {
	h, _, _ := newTestHub(t)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	h.SetCodeIntelligence(filepath.Join(t.TempDir(), "lsp.json"), func() bool {
		entered <- struct{}{}
		<-release
		return false
	})

	h.KickCodeIntelligence()
	<-entered
	stopped := make(chan struct{})
	go func() {
		shutdownHub(t, h)
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("Shutdown returned while a kicked activation was still in its gate")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	<-stopped

	h.KickCodeIntelligence()
	select {
	case <-entered:
		t.Error("a kick after Shutdown started an activation")
	case <-time.After(200 * time.Millisecond):
	}
}
