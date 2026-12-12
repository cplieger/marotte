package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/testsupport"
)

// withKASConfigPath renders KAS's config file at path: the default resolves under $HOME, so a
// store built without it writes the developer's own ~/.kiro/settings/mcp.json.
func withKASConfigPath(path string) Option {
	return func(s *Store) { s.kasPath = path }
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	s, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

// newCallbackStore is a store firing onChange, with Shutdown registered as cleanup so no callback
// outlives the test.
func newCallbackStore(t *testing.T, onChange func(context.Context)) *Store {
	t.Helper()
	dir := t.TempDir()
	s, err := New(t.Context(), dir, onChange, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	})
	return s
}

func TestCreate_ValidStdio(t *testing.T) {
	s := newTestStore(t)
	got, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio,
		Name:      "github",
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github"},
		Env:       []keyPair{{Name: "GITHUB_TOKEN", Value: "ghp_abc"}},
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.ID == "" {
		t.Error("expected ID assigned")
	}
	if got.CreatedAt == 0 || got.UpdatedAt == 0 {
		t.Error("expected timestamps")
	}
	// List returns masked.
	list := s.list(t.Context())
	if len(list) != 1 {
		t.Fatalf("List len = %d", len(list))
	}
	if list[0].Env[0].Value != secretMask {
		t.Errorf("secret not masked: %q", list[0].Env[0].Value)
	}
}

// A name collision is only a conflict when the SPEC differs; an identical spec is
// a no-op that keeps the stored record (TestCreate_IdenticalSpecPreservesEnvValues).
func TestCreate_NameConflict(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "foo", Command: "bash", Enabled: true,
	})
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	// Case-insensitive conflict check: a different command under the same name,
	// spelled differently, is still the same server and still a conflict.
	_, err = s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "FOO", Command: "zsh", Enabled: true,
	})
	if !errors.Is(err, errNameConflict) {
		t.Errorf("expected ErrNameConflict, got %v", err)
	}
	if got := len(s.list(t.Context())); got != 1 {
		t.Errorf("stored servers = %d, want 1 (the conflict must not append)", got)
	}
}

// The same POST twice keeps the record the user has since filled in. This is
// the no-op that replaced the 409: its only workaround was delete-then-re-add,
// and DELETE discards the record's stored secrets outright.
func TestCreate_IdenticalSpecPreservesEnvValues(t *testing.T) {
	s := newTestStore(t)
	spec := func() *Server {
		return &Server{
			Transport: TransportStdio, Name: "github", Command: "npx",
			Args:    []string{"-y", "@modelcontextprotocol/server-github"},
			Env:     []keyPair{{Name: "TOKEN", Value: "<YOUR_TOKEN>"}},
			Enabled: true,
		}
	}
	first, err := s.Create(t.Context(), spec())
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	// The user replaces the placeholder with the real key.
	if _, err := s.update(t.Context(), first.ID, &Server{
		Transport: TransportStdio, Name: "github", Command: "npx",
		Args:    []string{"-y", "@modelcontextprotocol/server-github"},
		Env:     []keyPair{{Name: "TOKEN", Value: "ghp_real"}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("fill token: %v", err)
	}

	again, err := s.Create(t.Context(), spec())
	if err != nil {
		t.Fatalf("reinstall should be a no-op, got %v", err)
	}
	if again.ID != first.ID {
		t.Errorf("reinstall returned a new record: %q vs %q", again.ID, first.ID)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 {
		t.Fatalf("stored = %d, want 1 (no duplicate)", len(raw))
	}
	if raw[0].Env[0].Value != "ghp_real" {
		t.Errorf("env value = %q, want the token the user typed", raw[0].Env[0].Value)
	}
}

// A re-POST says nothing about the toggles the user set afterwards, so they are
// outside the spec comparison and must survive it.
func TestCreate_IdenticalSpecKeepsUserPolicy(t *testing.T) {
	s := newTestStore(t)
	created, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "gh", Command: "npx", Enabled: true,
		DisabledTools: []string{"delete_repo"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.setEnabled(t.Context(), created.ID, false); err != nil {
		t.Fatalf("disable: %v", err)
	}

	// The block carries neither the disabled flag nor the tool denial.
	if _, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "gh", Command: "npx", Enabled: true,
	}); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	list := s.list(t.Context())
	if len(list) != 1 {
		t.Fatalf("stored = %d", len(list))
	}
	if list[0].Enabled {
		t.Error("a reinstall re-enabled a server the user had switched off")
	}
	if len(list[0].DisabledTools) != 1 {
		t.Errorf("disabled_tools = %#v, want the user's denial kept", list[0].DisabledTools)
	}
}

func TestUpdate_PreservesSecretsWithMask(t *testing.T) {
	s := newTestStore(t)
	orig, _ := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "gh", Command: "npx",
		Env:     []keyPair{{Name: "TOKEN", Value: "real-secret"}},
		Enabled: true,
	})

	// PUT with the mask as the value — should preserve the stored secret.
	_, err := s.update(t.Context(), orig.ID, &Server{
		Transport: TransportStdio, Name: "gh", Command: "npx",
		Env:     []keyPair{{Name: "TOKEN", Value: secretMask}},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 {
		t.Fatalf("expected 1 enabled, got %d", len(raw))
	}
	if raw[0].Env[0].Value != "real-secret" {
		t.Errorf("secret not preserved; got %q", raw[0].Env[0].Value)
	}
}

func TestUpdate_ReplacesSecretWithNewValue(t *testing.T) {
	s := newTestStore(t)
	orig, _ := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "gh", Command: "npx",
		Env:     []keyPair{{Name: "TOKEN", Value: "old-secret"}},
		Enabled: true,
	})
	_, err := s.update(t.Context(), orig.ID, &Server{
		Transport: TransportStdio, Name: "gh", Command: "npx",
		Env:     []keyPair{{Name: "TOKEN", Value: "new-secret"}},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	raw := s.enabledRaw(t.Context())
	if raw[0].Env[0].Value != "new-secret" {
		t.Errorf("secret not replaced; got %q", raw[0].Env[0].Value)
	}
}

func TestSetEnabled_TogglesAndPersists(t *testing.T) {
	s := newTestStore(t)
	orig, _ := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "x", Command: "bash", Enabled: true,
	})
	got, err := s.setEnabled(t.Context(), orig.ID, false)
	if err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if got.Enabled {
		t.Error("expected disabled")
	}
	if len(s.enabledRaw(t.Context())) != 0 {
		t.Error("disabled server leaked into EnabledRaw")
	}
	record, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.setEnabled(t.Context(), orig.ID, false)
	if err != nil {
		t.Fatalf("idempotent set: %v", err)
	}
	if again.UpdatedAt != got.UpdatedAt {
		t.Errorf("idempotent set moved UpdatedAt from %d to %d", got.UpdatedAt, again.UpdatedAt)
	}
	if after, _ := os.ReadFile(s.path); string(after) != string(record) {
		t.Errorf("idempotent set rewrote the record:\n%s\nto\n%s", record, after)
	}
}

func TestDelete_RemovesAndIsIdempotent(t *testing.T) {
	s := newTestStore(t)
	orig, _ := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "x", Command: "bash",
	})
	if err := s.delete(t.Context(), orig.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(s.list(t.Context())) != 0 {
		t.Error("server not removed")
	}
	// Second delete is a no-op.
	if err := s.delete(t.Context(), orig.ID); err != nil {
		t.Errorf("idempotent delete: %v", err)
	}
}

func TestPersist_FileIs0600(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "x", Command: "bash",
	})
	info, err := os.Stat(s.path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestOnChangeFires(t *testing.T) {
	var calls atomic.Int32
	s := newCallbackStore(t, func(context.Context) { calls.Add(1) })
	_, _ = s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash"})
	waitForCounter(t, &calls, 1)
}

func TestLoad_ReadsExistingFile(t *testing.T) {
	dir := t.TempDir()
	data := `{
		"version": 1,
		"servers": [
			{"id":"abc","name":"x","transport":"stdio","command":"bash","enabled":true,
			 "env":[{"name":"K","value":"v"}], "created_at":1, "updated_at":1}
		]
	}`
	path := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	list := s.list(t.Context())
	if len(list) != 1 || list[0].Name != "x" {
		t.Fatalf("unexpected list: %#v", list)
	}
	// Secret is masked.
	if list[0].Env[0].Value != secretMask {
		t.Error("env not masked on load")
	}
	// Raw value is preserved on disk.
	raw := s.enabledRaw(t.Context())
	if raw[0].Env[0].Value != "v" {
		t.Errorf("raw value lost; got %q", raw[0].Env[0].Value)
	}
}

func TestLoad_CorruptFileStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(path, []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err != nil {
		t.Fatalf("New should tolerate corrupt file, got: %v", err)
	}
	if len(s.list(t.Context())) != 0 {
		t.Error("corrupt file should load empty")
	}
}

// TestParseTransport pins the first-class transport set: stdio/http/sse
// each parse to their own value (sse is NOT folded into http), and any
// other string errors.
func TestParseTransport(t *testing.T) {
	ok := []struct {
		in   string
		want Transport
	}{
		{"stdio", TransportStdio},
		{"http", transportHTTP},
		{"sse", transportSSE},
	}
	for _, tc := range ok {
		got, err := parseTransport(tc.in)
		if err != nil {
			t.Errorf("ParseTransport(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ParseTransport(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "SSE", "grpc", "websocket", "streamable-http"} {
		if _, err := parseTransport(bad); err == nil {
			t.Errorf("ParseTransport(%q) = nil error, want unknown-transport error", bad)
		}
	}
}

// TestCreate_SSERoundTripsFromDisk verifies an SSE server survives a save +
// reload as transportSSE (no migration to http) and still validates — the
// backward-compat guarantee that adding sse doesn't rewrite stored entries.
func TestCreate_SSERoundTripsFromDisk(t *testing.T) {
	dir := t.TempDir()
	s, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.Create(t.Context(), &Server{
		Transport: transportSSE, Name: "legacy", URL: "https://mcp.example/sse",
		Enabled: true,
	}); err != nil {
		t.Fatalf("Create sse: %v", err)
	}
	// Reload from the same directory: the transport must stay "sse".
	reloaded, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err != nil {
		t.Fatalf("reload New: %v", err)
	}
	list := reloaded.list(t.Context())
	if len(list) != 1 {
		t.Fatalf("reloaded list len = %d, want 1", len(list))
	}
	if list[0].Transport != transportSSE {
		t.Errorf("reloaded transport = %q, want %q (sse must not migrate to http)",
			list[0].Transport, transportSSE)
	}
}

// TestSSE_SecretRoundTrip proves an SSE server's header secret masks on read
// and survives a "***"-preserving Update, exactly like an HTTP server — the
// masking/merge helpers are transport-agnostic, and SSE must not regress that
// parity.
func TestSSE_SecretRoundTrip(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), &Server{
		Transport: transportSSE,
		Name:      "sse-secret",
		URL:       "https://mcp.example/sse",
		Headers:   []keyPair{{Name: "Authorization", Value: "Bearer real-token"}},
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Read is masked.
	got := s.get(t.Context(), orig.ID)
	if got == nil {
		t.Fatal("Get returned nil")
	}
	if got.Headers[0].Value != secretMask {
		t.Errorf("header secret not masked on read: %q", got.Headers[0].Value)
	}

	// Update resubmitting the mask preserves the stored secret.
	if _, err := s.update(t.Context(), orig.ID, &Server{
		Transport: transportSSE,
		Name:      "sse-secret",
		URL:       "https://mcp.example/sse",
		Headers:   []keyPair{{Name: "Authorization", Value: secretMask}},
		Enabled:   true,
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 {
		t.Fatalf("EnabledRaw len = %d, want 1", len(raw))
	}
	if raw[0].Headers[0].Value != "Bearer real-token" {
		t.Errorf("header secret not preserved: %q", raw[0].Headers[0].Value)
	}
}

func TestEnabledNames_DefensiveFilter(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "on", Command: "bash", Enabled: true})
	_, _ = s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "off", Command: "bash", Enabled: false})
	names := s.EnabledNames(t.Context())
	if _, ok := names["on"]; !ok {
		t.Error("on missing")
	}
	if _, ok := names["off"]; ok {
		t.Error("off present")
	}
}

func TestCreate_IDNotNameCollides(t *testing.T) {
	// The ID is a generated random string, not the
	// user-supplied name. If it were the name, a user could create a
	// server named "status" or "registry" and collide with the
	// /api/mcp/status and /api/mcp/registry/search routes.
	s := newTestStore(t)
	got, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "status", Command: "bash",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.ID == "status" {
		t.Error("ID leaked the user-supplied name; would collide with /api/mcp/status")
	}
	if got.ID == "" {
		t.Error("ID empty")
	}
}

func waitForCounter(t *testing.T, c *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.Load() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("counter never reached %d (last=%d)", want, c.Load())
}

// SetOnChange replaces the callback so the later-wired consumer actually sees
// mutations, which the circular-init ordering with PrewarmRunner depends on.
func TestSetOnChange_ReplacesCallback(t *testing.T) {
	var firstCalls, secondCalls atomic.Int32
	s := newCallbackStore(t, func(context.Context) { firstCalls.Add(1) })

	// First mutation fires the original callback.
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash"}); err != nil {
		t.Fatalf("Create a: %v", err)
	}
	waitForCounter(t, &firstCalls, 1)

	// Replace the callback.
	s.SetOnChange(func(context.Context) { secondCalls.Add(1) })

	// Second mutation fires only the replacement.
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "b", Command: "bash"}); err != nil {
		t.Fatalf("Create b: %v", err)
	}
	waitForCounter(t, &secondCalls, 1)

	if got := firstCalls.Load(); got != 1 {
		t.Errorf("SetOnChange did not detach old callback: firstCalls = %d, want 1", got)
	}
}

func TestSetOnChange_NilIsNoop(t *testing.T) {
	dir := t.TempDir()
	// Absence is provable inside a bubble and only observable outside one. The
	// 50ms sleep this replaces failed OPEN: a notifier goroutine slower than
	// the sleep left calls==0 and the test passed for the wrong reason.
	// synctest.Wait returns when every goroutine in the bubble is durably
	// blocked, so a spawned callback has necessarily run by then.
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		s, err := New(t.Context(), dir, func(context.Context) { calls.Add(1) }, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		s.SetOnChange(nil) // detach

		if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash"}); err != nil {
			t.Fatalf("Create: %v", err)
		}
		synctest.Wait()
		if got := calls.Load(); got != 0 {
			t.Errorf("SetOnChange(nil) did not detach callback: calls = %d, want 0", got)
		}
	})
}

// Shutdown ends the callback in flight through its context and returns only once it has, and a
// mutation after Shutdown fires no callback.
func TestShutdown_WaitsForACallbackInFlightAndFiresNoneAfter(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		var cancelled atomic.Bool
		release := make(chan struct{})
		s, err := New(t.Context(), dir, func(ctx context.Context) {
			calls.Add(1)
			<-ctx.Done()
			cancelled.Store(true)
			<-release
		}, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash"}); err != nil {
			t.Fatalf("Create a: %v", err)
		}
		synctest.Wait()

		shutdown := make(chan error, 1)
		go func() { shutdown <- s.Shutdown(t.Context()) }()
		synctest.Wait()
		if !cancelled.Load() {
			t.Error("the callback's context was not cancelled by Shutdown")
		}
		select {
		case err := <-shutdown:
			t.Fatalf("Shutdown returned (%v) while the callback was still running", err)
		default:
		}
		close(release)
		if err := <-shutdown; err != nil {
			t.Fatalf("Shutdown: %v", err)
		}

		if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "b", Command: "bash"}); err != nil {
			t.Fatalf("Create b: %v", err)
		}
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Errorf("calls = %d, want 1: a mutation after Shutdown fired its callback", got)
		}
	})
}

// Create and Update must persist DisabledTools, or the deny list ToACP emits
// never reaches kiro-cli.
func TestCreate_PersistsDisabledTools(t *testing.T) {
	s := newTestStore(t)
	got, err := s.Create(t.Context(), &Server{
		Transport:     TransportStdio,
		Name:          "gh",
		Command:       "npx",
		DisabledTools: []string{"delete_repo"},
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(got.DisabledTools) != 1 || got.DisabledTools[0] != "delete_repo" {
		t.Errorf("Create dropped DisabledTools: got %+v, want [delete_repo]", got.DisabledTools)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 {
		t.Fatalf("EnabledRaw len = %d, want 1", len(raw))
	}
	if len(raw[0].DisabledTools) != 1 || raw[0].DisabledTools[0] != "delete_repo" {
		t.Errorf("EnabledRaw lost DisabledTools: got %+v", raw[0].DisabledTools)
	}
}

func TestUpdate_PersistsDisabledTools(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "gh", Command: "npx", Enabled: true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.update(t.Context(), orig.ID, &Server{
		Transport:     TransportStdio,
		Name:          "gh",
		Command:       "npx",
		DisabledTools: []string{"delete_repo", "force_push"},
		Enabled:       true,
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	raw := s.enabledRaw(t.Context())
	if len(raw[0].DisabledTools) != 2 {
		t.Errorf("Update dropped DisabledTools: got %+v", raw[0].DisabledTools)
	}
}

// Update replaces WaitForReady and TimeoutMS, and reports its error branches.
func TestUpdate_ReplacesWaitForReadyAndTimeout(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "gh", Command: "npx", Enabled: true})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.update(t.Context(), orig.ID, &Server{
		Transport: TransportStdio, Name: "gh", Command: "npx", Enabled: true,
		WaitForReady: true, TimeoutMS: 90_000,
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got := s.get(t.Context(), orig.ID)
	if got == nil || !got.WaitForReady || got.TimeoutMS != 90_000 {
		t.Errorf("after Update, record = %+v, want wait_for_ready true and timeout_ms 90000", got)
	}
}

func TestUpdate_ReturnsErrNotFoundForUnknownID(t *testing.T) {
	s := newTestStore(t)
	_, err := s.update(t.Context(), "does-not-exist", &Server{
		Transport: TransportStdio, Name: "x", Command: "bash",
	})
	if err != errNotFound {
		t.Errorf("Update(unknown) = %v, want ErrNotFound", err)
	}
}

func TestUpdate_RejectsInvalidShape(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "ok", Command: "bash", Enabled: true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Change to HTTP without URL — must fail validate.
	if _, err := s.update(t.Context(), orig.ID, &Server{
		Transport: transportHTTP, Name: "ok", URL: "",
	}); err == nil {
		t.Errorf("Update(invalid) = nil, want validation error")
	}
	// Original record must be untouched on validation failure.
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].Command != "bash" {
		t.Errorf("Update rollback failed on validation error: %+v", raw)
	}
}

func TestUpdate_RejectsRenameToExistingName(t *testing.T) {
	s := newTestStore(t)
	a, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "alpha", Command: "bash"})
	if err != nil {
		t.Fatalf("Create alpha: %v", err)
	}
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "beta", Command: "bash"}); err != nil {
		t.Fatalf("Create beta: %v", err)
	}
	// Rename alpha → BETA (case-insensitive collision).
	if _, err := s.update(t.Context(), a.ID, &Server{
		Transport: TransportStdio, Name: "BETA", Command: "bash",
	}); err != errNameConflict {
		t.Errorf("Update rename-to-conflict = %v, want ErrNameConflict", err)
	}
}

// KAS folds '-' to '_' in a tool's invocation id (mcp_<server>_<tool>), so names differing only there would
// collide on every same-named tool.
func TestCreate_HyphenUnderscoreFoldIsADuplicate(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "foo-bar", Command: "bash"}); err != nil {
		t.Fatalf("Create foo-bar: %v", err)
	}
	for _, name := range []string{"foo_bar", "FOO-BAR", "Foo_Bar"} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: name, Command: "zsh"}); !errors.Is(err, errNameConflict) {
				t.Errorf("Create(%q) beside foo-bar = %v, want errNameConflict", name, err)
			}
		})
	}
	for _, name := range []string{"foobar", "foo-baz", "foo--bar"} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: name, Command: "zsh"}); err != nil {
				t.Errorf("Create(%q) beside foo-bar = %v, want a distinct server admitted", name, err)
			}
		})
	}
}

func TestUpdate_RejectsRenameOntoTheFoldOfAnExistingName(t *testing.T) {
	s := newTestStore(t)
	a, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "alpha", Command: "bash"})
	if err != nil {
		t.Fatalf("Create alpha: %v", err)
	}
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "my-beta", Command: "bash"}); err != nil {
		t.Fatalf("Create my-beta: %v", err)
	}
	if _, err := s.update(t.Context(), a.ID, &Server{Transport: TransportStdio, Name: "my_beta", Command: "bash"}); !errors.Is(err, errNameConflict) {
		t.Errorf("Update rename alpha -> my_beta = %v, want errNameConflict", err)
	}
}

func TestUpdate_RenameToOwnNameAllowed(t *testing.T) {
	// Boundary: a rename that keeps the same name must succeed (the
	// hasNameLocked check correctly ignores the target record via
	// ignoreID).
	s := newTestStore(t)
	a, _ := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "alpha", Command: "bash"})
	if _, err := s.update(t.Context(), a.ID, &Server{
		Transport: TransportStdio, Name: "alpha", Command: "zsh",
	}); err != nil {
		t.Errorf("Update same-name rename = %v, want nil", err)
	}
}

// Not-found branches on Get / SetEnabled / Delete.
func TestGet_ReturnsNilForUnknownID(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash"})
	if got := s.get(t.Context(), "does-not-exist"); got != nil {
		t.Errorf("Get(unknown) = %+v, want nil", got)
	}
}

func TestSetEnabled_ReturnsErrNotFoundForUnknownID(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.setEnabled(t.Context(), "does-not-exist", true); err != errNotFound {
		t.Errorf("SetEnabled(unknown) = %v, want ErrNotFound", err)
	}
}

func TestDelete_UnknownIDReturnsNoError(t *testing.T) {
	// Documented behaviour: "No-op if not found." Make it explicit.
	s := newTestStore(t)
	if err := s.delete(t.Context(), "does-not-exist"); err != nil {
		t.Errorf("Delete(unknown) = %v, want nil", err)
	}
}

// List and Get must return deep copies so callers can't mutate the store.
func TestList_ReturnsDeepCopy(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "a", Command: "bash",
		Args:    []string{"-c", "echo"},
		Env:     []keyPair{{Name: "K", Value: "v"}},
		Enabled: true,
	})
	list := s.list(t.Context())
	if len(list) != 1 {
		t.Fatalf("List len = %d", len(list))
	}

	// Mutate the returned slice and underlying fields.
	list[0].Name = "mutated"
	list[0].Args[0] = "HIJACKED"
	list[0].Env[0].Name = "HIJACKED"

	// Re-read and verify the store is untouched.
	refresh := s.list(t.Context())
	if refresh[0].Name != "a" {
		t.Errorf("List returned shallow copy (Name mutated): %q", refresh[0].Name)
	}
	if refresh[0].Args[0] != "-c" {
		t.Errorf("List returned shallow Args: %q", refresh[0].Args[0])
	}
	if refresh[0].Env[0].Name != "K" {
		t.Errorf("List returned shallow Env: %q", refresh[0].Env[0].Name)
	}
}

func TestGet_ReturnsDeepCopy(t *testing.T) {
	s := newTestStore(t)
	orig, _ := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "a", Command: "bash",
		Env: []keyPair{{Name: "K", Value: "v"}},
	})
	got := s.get(t.Context(), orig.ID)
	if got == nil {
		t.Fatal("Get returned nil")
	}
	got.Env[0].Name = "HIJACKED"

	refresh := s.get(t.Context(), orig.ID)
	if refresh.Env[0].Name != "K" {
		t.Errorf("Get returned shallow Env: %q", refresh.Env[0].Name)
	}
}

// load() must preserve the corrupt mcp.json aside so the next persist
// doesn't destroy the user's config.
func TestLoad_CorruptFilePreservedAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(path, []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}

	buf := captureSlog(t)
	s, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err != nil {
		t.Fatalf("New should tolerate corrupt file, got: %v", err)
	}
	if len(s.list(t.Context())) != 0 {
		t.Error("corrupt file should load empty")
	}
	// The original file should have been moved to a .corrupt.<ts> sibling.
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("corrupt mcp.json should have been renamed aside, still at %s", path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "mcp.json.corrupt.") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected mcp.json.corrupt.<ts> sibling, got: %v", entries)
	}
	// The rename succeeded, so load logs the Warn "moved aside" and not
	// the Error "preserve corrupt" — pins the rErr != nil branch selection.
	log := buf.String()
	if !strings.Contains(log, "moved aside") {
		t.Errorf("corrupt file renamed but 'moved aside' not logged; log=%q", log)
	}
	if strings.Contains(log, "preserve corrupt mcp.json failed") {
		t.Errorf("rename succeeded but 'preserve corrupt' error logged; log=%q", log)
	}
}

// load() must re-enforce 0600 when the file arrives with looser perms.
func TestLoad_ReenforcesTightPermsOnDrift(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"servers":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Force 0644 regardless of umask so the tighten path actually runs.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	buf := captureSlog(t)
	if _, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json"))); err != nil {
		t.Fatalf("New: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("load did not tighten perms: got %v, want 0600", info.Mode().Perm())
	}
	// The enforcement succeeded, so no perms warning is logged. Pins the
	// chErr != nil guard against a negation that would warn on success. The
	// string must track the warning in load(): a stale one here asserts the
	// absence of a message that can no longer be emitted, which passes forever.
	if strings.Contains(buf.String(), "could not be made 0600") {
		t.Errorf("mode enforcement succeeded but warn logged; log=%q", buf.String())
	}
}

// load() must preserve the non-nil []*Server{} invariant even when the
// on-disk file has a null "servers" field.
func TestLoad_NullServersPreservesNonNilInvariant(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"servers":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// After load, the next persist should emit "servers":[], not "servers":null.
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "x", Command: "bash"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"servers":null`) {
		t.Errorf("persist emitted null servers: %s", data)
	}
}

// breakPersist makes the store dir read-only after construction, so persist
// fails. Every mutator (Create / Update / SetEnabled / Delete) must then roll its
// in-memory change back so callers don't see ghost records.
func breakPersist(t *testing.T, s *Store) {
	t.Helper()
	if os.Geteuid() == 0 {
		// Root bypasses 0o500 on ext/btrfs, so the rollback path
		// can't be triggered this way. Skip rather than falsify.
		t.Skip("cannot deny writes as root; rollback branches remain uncovered")
	}
	dir := filepath.Dir(s.path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

func TestCreate_RollsBackOnPersistFailure(t *testing.T) {
	s := newTestStore(t)
	// Seed one record so we can assert the count stays at 1.
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash"}); err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	breakPersist(t, s)

	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "b", Command: "bash"}); err == nil {
		t.Fatal("Create against read-only dir succeeded; expected persist error")
	}
	if got := len(s.list(t.Context())); got != 1 {
		t.Errorf("Create rollback failed: len(List) = %d, want 1", got)
	}
}

func TestUpdate_RollsBackOnPersistFailure(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash", Enabled: true})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	breakPersist(t, s)

	if _, err := s.update(t.Context(), orig.ID, &Server{
		Transport: TransportStdio, Name: "a", Command: "zsh", Enabled: true,
	}); err == nil {
		t.Fatal("Update succeeded on read-only dir")
	}
	// In-memory record must still show the original command.
	got := s.get(t.Context(), orig.ID)
	if got == nil {
		t.Fatal("Get returned nil after rollback; record disappeared")
	}
	raw := s.enabledRaw(t.Context())
	if len(raw) != 1 || raw[0].Command != "bash" {
		t.Errorf("Update rollback: EnabledRaw[0].Command = %q, want %q", raw[0].Command, "bash")
	}
}

func TestSetEnabled_RollsBackOnPersistFailure(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash", Enabled: true})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	breakPersist(t, s)

	if _, err := s.setEnabled(t.Context(), orig.ID, false); err == nil {
		t.Fatal("SetEnabled succeeded on read-only dir")
	}
	got := s.get(t.Context(), orig.ID)
	if got == nil || !got.Enabled {
		t.Errorf("SetEnabled rollback failed: Get(%s).Enabled = %v, want true", orig.ID, got.Enabled)
	}
}

func TestDelete_RollsBackOnPersistFailure(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "a", Command: "bash"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	breakPersist(t, s)

	if err := s.delete(t.Context(), orig.ID); err == nil {
		t.Fatal("Delete succeeded on read-only dir")
	}
	if s.get(t.Context(), orig.ID) == nil {
		t.Error("Delete rollback failed: record disappeared despite persist error")
	}
}

// A record that can be neither parsed nor moved aside is held: KAS's file keeps the servers it serves and no save
// overwrites the record.
func TestLoad_AnUnmovableCorruptRecordIsHeldReadOnly(t *testing.T) {
	const kasBody = `{"mcpServers":{"kept":{"command":"c1"}}}`
	dir, kas := seedStoreDir(t, "{garbage", kasBody)
	orig := renameAside
	renameAside = func(string, string) error { return syscall.EBUSY }
	t.Cleanup(func() { renameAside = orig })

	s := openSeeded(t, dir, kas)

	if got := len(s.list(t.Context())); got != 0 {
		t.Errorf("held record loaded %d servers, want 0", got)
	}
	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "new", Command: "c2", Enabled: true}); !errors.Is(err, errRecordHeld) {
		t.Errorf("Create = %v, want errRecordHeld", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "mcp.json")); err != nil || string(got) != "{garbage" {
		t.Errorf("record = %q (%v), want it untouched", got, err)
	}
	if got, err := os.ReadFile(kas); err != nil || string(got) != kasBody {
		t.Errorf("KAS file = %q (%v), want it still serving 'kept'", got, err)
	}
}

// A record that exists but cannot be read is held rather than read as empty, and boot goes on.
func TestLoad_AnUnreadableRecordIsHeldReadOnly(t *testing.T) {
	const kasBody = `{"mcpServers":{"kept":{"command":"c1"}}}`
	dir, kas := seedStoreDir(t, `{"version":1,"servers":[]}`, kasBody)
	orig := readRecordFile
	readRecordFile = func(context.Context, string, int64) ([]byte, error) { return nil, syscall.EACCES }
	t.Cleanup(func() { readRecordFile = orig })

	s := openSeeded(t, dir, kas)

	if _, err := s.Create(t.Context(), &Server{Transport: TransportStdio, Name: "new", Command: "c2", Enabled: true}); !errors.Is(err, errRecordHeld) {
		t.Errorf("Create = %v, want errRecordHeld", err)
	}
	if got, err := os.ReadFile(kas); err != nil || string(got) != kasBody {
		t.Errorf("KAS file = %q (%v), want it still serving 'kept'", got, err)
	}
}

// ---------------------------------------------------------------------------
// OAuth client ID (kiro-cli 2.3+): pre-registered client_id for HTTP MCP
// servers that don't support DCR.
// ---------------------------------------------------------------------------

func TestUpdate_PreservesOAuthClientID(t *testing.T) {
	s := newTestStore(t)
	created, err := s.Create(t.Context(), &Server{
		Transport: transportHTTP, Name: "slack", URL: "https://slack.example/mcp",
		OAuthClientID: "abc123", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Update keeps the OAuthClientID — it's a non-secret config value
	// that round-trips verbatim (no secretMask treatment).
	updated, err := s.update(t.Context(), created.ID, &Server{
		Transport: transportHTTP, Name: "slack", URL: "https://slack.example/mcp",
		OAuthClientID: "abc123", Enabled: true,
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.OAuthClientID != "abc123" {
		t.Errorf("OAuthClientID = %q, want abc123", updated.OAuthClientID)
	}
}

func TestUpdate_ChangesOAuthClientID(t *testing.T) {
	s := newTestStore(t)
	created, _ := s.Create(t.Context(), &Server{
		Transport: transportHTTP, Name: "slack", URL: "https://slack.example/mcp",
		OAuthClientID: "old-id", Enabled: true,
	})
	updated, err := s.update(t.Context(), created.ID, &Server{
		Transport: transportHTTP, Name: "slack", URL: "https://slack.example/mcp",
		OAuthClientID: "new-id", Enabled: true,
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.OAuthClientID != "new-id" {
		t.Errorf("OAuthClientID = %q, want new-id", updated.OAuthClientID)
	}
}

func TestCreate_RejectsOAuthClientIDOnStdio(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Create(t.Context(), &Server{
		Transport: TransportStdio, Name: "x", Command: "true",
		OAuthClientID: "should-not-work",
		Enabled:       true,
	})
	if err == nil {
		t.Fatal("expected validation error for OAuthClientID on stdio transport")
	}
	if !strings.Contains(err.Error(), "oauth_client_id") {
		t.Errorf("error should mention oauth_client_id, got: %v", err)
	}
}

func TestCreate_RejectsOversizedOAuthClientID(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Create(t.Context(), &Server{
		Transport:     transportHTTP,
		Name:          "x",
		URL:           "https://example.com/mcp",
		OAuthClientID: strings.Repeat("a", 1024),
		Enabled:       true,
	})
	if err == nil {
		t.Fatal("expected error for oversized OAuthClientID")
	}
	if !strings.Contains(err.Error(), "oauth_client_id too long") {
		t.Errorf("error should mention size limit, got: %v", err)
	}
}

func TestCreate_RejectsControlCharsInOAuthClientID(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Create(t.Context(), &Server{
		Transport:     transportHTTP,
		Name:          "x",
		URL:           "https://example.com/mcp",
		OAuthClientID: "abc\x00def",
		Enabled:       true,
	})
	if err == nil {
		t.Fatal("expected error for control char in OAuthClientID")
	}
}

// TestStore_MCPConfigContract runs the shared MCPConfig contract test
// against the real mcp.Store to catch drift between the fake and the
// production implementation.
func TestStore_MCPConfigContract(t *testing.T) {
	testsupport.MCPConfigContractTest(t, func(t *testing.T) testsupport.MCPNameSets {
		t.Helper()
		return newTestStore(t)
	})
}

// TestNew_RefusesNilContext pins the construction-time requirement: a context.Background() fallback
// would parent the change callback on a lifetime nothing cancels.
func TestNew_RefusesNilContext(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	//nolint:staticcheck // SA1012: passing nil is the whole point of this test.
	s, err := New(nil, dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
	if err == nil {
		t.Fatal("New(nil ctx) returned no error; a nil store ctx must be refused at " +
			"construction rather than substituted with context.Background() at the " +
			"point of use, where it becomes an uncancellable prewarm goroutine")
	}
	if s != nil {
		t.Errorf("New(nil ctx) returned a non-nil store (%p) alongside its error", s)
	}
}

// A store that boots cleanly says nothing. The boot reconcile logs at ERROR
// because a failed KAS write means the agent runs on a stale server set, so an
// error line on every healthy start would train the reader to ignore the one
// that matters.
//
// Not parallel: it swaps the process-wide slog default.
func TestNew_CleanBootIsSilent(t *testing.T) {
	logs := captureSlog(t)
	dir := t.TempDir()
	if _, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json"))); err != nil {
		t.Fatalf("New: %v", err)
	}
	if strings.Contains(logs.String(), "initial kas config write failed") {
		t.Errorf("a clean boot reported a failed kas config write:\n%s", logs.String())
	}
}

// The import log carries how many entries it actually created, which is what
// distinguishes a paste that landed from a re-paste that matched the stored set.
//
// Not parallel: it swaps the process-wide slog default.
func TestImportServers_LogsTheCreatedCount(t *testing.T) {
	s := newTestStore(t)
	logs := captureSlog(t)
	in := []*Server{
		{Name: "one", Transport: TransportStdio, Command: "x"},
		{Name: "two", Transport: TransportStdio, Command: "y"},
	}
	if _, err := s.importServers(t.Context(), importOf(in...)); err != nil {
		t.Fatalf("ImportServers: %v", err)
	}
	if !strings.Contains(logs.String(), "created=2") {
		t.Errorf("import of %d new servers did not log created=2:\n%s", len(in), logs.String())
	}
}

// An import naming exactly as many servers as the cap allows lands. The cap
// bounds what is too much, so its own boundary value has to be accepted.
func TestImportServers_AcceptsExactlyTheCap(t *testing.T) {
	s := newTestStore(t)
	in := make([]*Server, 0, maxImportServers)
	for i := range maxImportServers {
		in = append(in, &Server{
			Name:      fmt.Sprintf("srv%c%c", 'a'+rune(i/26), 'a'+rune(i%26)),
			Transport: TransportStdio,
			Command:   "x",
		})
	}
	results, err := s.importServers(t.Context(), importOf(in...))
	if err != nil {
		t.Fatalf("ImportServers(%d servers): %v", maxImportServers, err)
	}
	if len(results) != maxImportServers {
		t.Errorf("ImportServers(%d servers) returned %d results, want %d",
			maxImportServers, len(results), maxImportServers)
	}
}

// corruptSiblings lists the mcp.json.corrupt.* files load moved aside in dir.
func corruptSiblings(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "mcp.json.corrupt.") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestLoad_BOMPrefixedRecordLoadsItsServers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	record := `{"version":1,"servers":[{"id":"abc","name":"bom","transport":"stdio","command":"bash","enabled":true}]}`
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, record...), 0o600); err != nil {
		t.Fatal(err)
	}
	kas := filepath.Join(dir, "kas-mcp.json")

	s, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if list := s.list(t.Context()); len(list) != 1 || list[0].Name != "bom" {
		t.Errorf("list = %#v, want the BOM-prefixed record's one server", list)
	}
	if got := corruptSiblings(t, dir); len(got) != 0 {
		t.Errorf("a BOM-prefixed record was moved aside as corrupt: %v", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("mcp.json is gone after load: %v", err)
	}
	if _, ok := readKASServers(t, kas)["bom"]; !ok {
		t.Errorf("KAS's file lacks the record's server: %s", readKAS(t, kas)[kasServerKey])
	}
}

// Not parallel: it swaps the process-wide slog default.
func TestLoad_EmptyRecordIsNoServersNotCorrupt(t *testing.T) {
	for _, tc := range []struct{ name, content string }{
		{name: "zero bytes", content: ""},
		{name: "spaces", content: "  "},
		{name: "json whitespace", content: " \t\r\n"},
		{name: "bom only", content: "\xEF\xBB\xBF\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSlog(t)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json")))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if n := len(s.list(t.Context())); n != 0 {
				t.Errorf("list has %d servers, want none", n)
			}
			if got := corruptSiblings(t, dir); len(got) != 0 {
				t.Errorf("an empty record was moved aside: %v", got)
			}
			if strings.Contains(logs.String(), "level=WARN") || strings.Contains(logs.String(), "level=ERROR") {
				t.Errorf("an empty record logged a warning:\n%s", logs.String())
			}
		})
	}
}

// \v and \f are whitespace to unicode.IsSpace but not to JSON, so a file of
// only them is garbage and keeps the corrupt-aside path.
func TestLoad_VerticalTabOnlyRecordStaysCorrupt(t *testing.T) {
	for _, tc := range []struct{ name, content string }{
		{name: "vertical tab", content: "\x0b"},
		{name: "form feed", content: "\x0c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := New(t.Context(), dir, nil, withKASConfigPath(filepath.Join(dir, "kas-mcp.json"))); err != nil {
				t.Fatalf("New: %v", err)
			}
			if got := corruptSiblings(t, dir); len(got) != 1 {
				t.Errorf("corrupt siblings = %v, want the %q-only record moved aside", got, tc.content)
			}
		})
	}
}

func TestCreate_IdenticalSpecReRendersADriftedFile(t *testing.T) {
	s := newTestStore(t)
	spec := &Server{Transport: TransportStdio, Name: "agent-mail", Command: "bash", Enabled: true}
	if _, err := s.Create(t.Context(), spec); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := os.WriteFile(s.kasPath, []byte(`{"mcpServers": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Create(t.Context(), spec); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if _, ok := readKASServers(t, s.kasPath)["agent-mail"]; !ok {
		t.Error("reinstalling the identical spec left agent-mail missing from KAS's file")
	}
}

func TestImport_UnchangedBlockReRendersADriftedFile(t *testing.T) {
	s := newTestStore(t)
	entry := func() []*Server {
		return []*Server{{Transport: TransportStdio, Name: "agent-mail", Command: "bash", Enabled: true}}
	}
	if _, err := s.importServers(t.Context(), importOf(entry()...)); err != nil {
		t.Fatalf("import: %v", err)
	}
	if err := os.WriteFile(s.kasPath, []byte(`{"mcpServers": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	results, err := s.importServers(t.Context(), importOf(entry()...))
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if len(results) != 1 || results[0].Outcome != importUnchanged {
		t.Errorf("re-import results = %+v, want one unchanged", results)
	}
	if _, ok := readKASServers(t, s.kasPath)["agent-mail"]; !ok {
		t.Error("re-importing the unchanged block left agent-mail missing from KAS's file")
	}
}

func stdioWithNegotiation(v versionNegotiation) *Server {
	return &Server{Transport: TransportStdio, Name: "local", Command: "npx", Enabled: true, VersionNegotiation: v}
}

func TestCreate_KeepsVersionNegotiation(t *testing.T) {
	s := newTestStore(t)
	got, err := s.Create(t.Context(), stdioWithNegotiation(versionNegotiationLegacy))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.VersionNegotiation != versionNegotiationLegacy {
		t.Errorf("Create returned version_negotiation %q, want legacy", got.VersionNegotiation)
	}
	if stored := s.get(t.Context(), got.ID); stored == nil || stored.VersionNegotiation != versionNegotiationLegacy {
		t.Errorf("stored = %+v, want version_negotiation legacy", stored)
	}
}

func TestUpdate_VersionNegotiationReplacesAndClears(t *testing.T) {
	s := newTestStore(t)
	orig, err := s.Create(t.Context(), stdioWithNegotiation(versionNegotiationAuto))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.update(t.Context(), orig.ID, stdioWithNegotiation(versionNegotiationLegacy)); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := s.get(t.Context(), orig.ID); got == nil || got.VersionNegotiation != versionNegotiationLegacy {
		t.Fatalf("after Update, record = %+v, want version_negotiation legacy", got)
	}
	if _, err := s.update(t.Context(), orig.ID, stdioWithNegotiation("")); err != nil {
		t.Fatalf("clearing Update: %v", err)
	}
	if got := s.get(t.Context(), orig.ID); got == nil || got.VersionNegotiation != "" {
		t.Errorf("after a clearing Update, record = %+v, want no version_negotiation", got)
	}
}

func TestPersist_VersionNegotiationRoundTrips(t *testing.T) {
	dir := t.TempDir()
	kas := filepath.Join(dir, "kas-mcp.json")
	s, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.Create(t.Context(), stdioWithNegotiation(versionNegotiationLegacy)); err != nil {
		t.Fatalf("Create: %v", err)
	}
	reloaded, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
	if err != nil {
		t.Fatalf("reload New: %v", err)
	}
	if list := reloaded.list(t.Context()); len(list) != 1 || list[0].VersionNegotiation != versionNegotiationLegacy {
		t.Errorf("reloaded = %+v, want version_negotiation legacy", list)
	}
}
