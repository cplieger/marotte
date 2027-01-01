package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp"
	"github.com/cplieger/marotte/internal/secretstore"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

// probeKey is the key shape KAS derives (sha256("http://127.0.0.1:46877/mcp" + "|")).
const probeKey = "kiro.mcp.2a0a3d1d4672ffaff77fcbe95f21be210e2e444f1b152fb537773dd72a3ddf3a.client"

func newSecretStore(t *testing.T) *secretstore.Store {
	t.Helper()
	db := testsupport.SetupDB(t, secretstore.Part)
	s, err := secretstore.New(t.Context(), db.Setup(), db.Keys())
	if err != nil {
		t.Fatalf("secretstore.New() error = %v", err)
	}
	return s
}

func rawParams(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return data
}

// A store that failed to open still answers a provider change, with a refusal: the grant an earlier start wrote stays
// in the file, and the next start that opens it would serve that grant beside the new provider.
func TestIdentityProviderChange_AFailedOpenRefusesTheChange(t *testing.T) {
	rt := &Runtime{inbound: &inbound{}, db: testsupport.ChatDB(t, t.TempDir())}
	if err := rt.ReopenSecretStore(t.Context()); err == nil || rt.inbound.secrets.Load() != nil {
		t.Fatalf("ReopenSecretStore over a store without its table = %v, want its error", err)
	}
	begin := rt.IdentityProviderChange()
	if begin == nil {
		t.Fatal("IdentityProviderChange() = nil after a failed open, want a change that refuses")
	}
	for _, had := range []bool{true, false} {
		if change, err := begin(had); change != nil || !errors.Is(err, mcp.ErrGrantStoreUnopened) {
			t.Errorf("begin(%v) = %v, %v; want no change and mcp.ErrGrantStoreUnopened", had, change, err)
		}
	}
	if (&Runtime{inbound: &inbound{}}).IdentityProviderChange() != nil {
		t.Error("IdentityProviderChange() without a database is non-nil, want nil: nothing holds a grant")
	}
}

// TestSecretGetMissIsExplicitNull pins the wire contract: KAS reads null as no credential yet.
func TestSecretGetMissIsExplicitNull(t *testing.T) {
	t.Parallel()
	store := newSecretStore(t)
	got := secretGetResult(store, 0, rawParams(t, map[string]string{"key": probeKey}))
	if got.Value != nil {
		t.Errorf("Value = %q, want nil for a miss", *got.Value)
	}
	// An explicit null, not an omitted key.
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	if string(data) != `{"value":null}` {
		t.Errorf("wire form = %s, want {\"value\":null}", data)
	}
}

// TestSecretStoreThenGet is the round trip KAS relies on across a spawn.
func TestSecretStoreThenGet(t *testing.T) {
	t.Parallel()
	store := newSecretStore(t)
	ctx := t.Context()
	blob := `{"client_id":"probe-client-1","client_secret":"s3cret"}`

	result, err := secretStoreResult(ctx, store, 0, rawParams(t, map[string]string{"key": probeKey, "value": blob}))
	if err != nil {
		t.Fatalf("secretStoreResult() error = %v, want nil", err)
	}
	if len(result) != 0 {
		t.Errorf("store result = %v, want an empty object", result)
	}

	got := secretGetResult(store, 0, rawParams(t, map[string]string{"key": probeKey}))
	if got.Value == nil || *got.Value != blob {
		t.Errorf("Value = %v, want %q", got.Value, blob)
	}
}

// TestSecretDelete covers delete, including the absent key KAS issues speculatively.
func TestSecretDelete(t *testing.T) {
	t.Parallel()
	store := newSecretStore(t)
	ctx := t.Context()
	if err := store.Set(ctx, 0, probeKey, "v"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := secretDeleteResult(ctx, store, 0, rawParams(t, map[string]string{"key": probeKey})); err != nil {
		t.Fatalf("secretDeleteResult() error = %v, want nil", err)
	}
	if got := secretGetResult(store, 0, rawParams(t, map[string]string{"key": probeKey})); got.Value != nil {
		t.Errorf("Value = %q after delete, want nil", *got.Value)
	}
	if _, err := secretDeleteResult(ctx, store, 0, rawParams(t, map[string]string{"key": probeKey})); err != nil {
		t.Errorf("secretDeleteResult(absent) error = %v, want nil", err)
	}
}

// TestSecretStoreRejectsBadParams pins a JSON-RPC error rather than a store under an empty key.
func TestSecretStoreRejectsBadParams(t *testing.T) {
	t.Parallel()
	store := newSecretStore(t)
	ctx := t.Context()

	cases := []struct {
		name     string
		params   json.RawMessage
		wantCode int
	}{
		{"no key", rawParams(t, map[string]string{"value": "v"}), -32602},
		{"empty key", rawParams(t, map[string]string{"key": "", "value": "v"}), -32602},
		{"not an object", json.RawMessage(`["key","value"]`), -32602},
		{"nil params", nil, -32602},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := secretStoreResult(ctx, store, 0, tc.params)
			if err == nil {
				t.Error("secretStoreResult() error = nil, want an error")
			}
			// A bad request is invalid-params (-32602).
			rpcErr, isRPC := errors.AsType[*marotte.RPCError](err)
			if !isRPC {
				t.Errorf("secretStoreResult(%s) error = %T, want *marotte.RPCError", tc.name, err)
			} else if rpcErr.Code != tc.wantCode {
				t.Errorf("secretStoreResult(%s) error code = %d, want %d", tc.name, rpcErr.Code, tc.wantCode)
			}
			// Asserted through the read path: "not there" is what KAS sees.
			if got := secretGetResult(store, 0, rawParams(t, map[string]string{"key": probeKey})); got.Value != nil {
				t.Errorf("a rejected store left a value: %q", *got.Value)
			}
		})
	}
}

// TestSecretNilStoreDegradesRatherThanFails pins that with no store a get reports absent so MCP OAuth re-registers per spawn.
func TestSecretNilStoreDegradesRatherThanFails(t *testing.T) {
	t.Parallel()
	if got := secretGetResult(nil, 0, rawParams(t, map[string]string{"key": probeKey})); got.Value != nil {
		t.Errorf("Value = %q, want nil", *got.Value)
	}
	// A delete against no store succeeds.
	if _, err := secretDeleteResult(t.Context(), nil, 0, rawParams(t, map[string]string{"key": probeKey})); err != nil {
		t.Errorf("secretDeleteResult(nil store) error = %v, want nil", err)
	}
	// A store against no store must not claim success.
	_, err := secretStoreResult(t.Context(), nil, 0, rawParams(t, map[string]string{"key": probeKey, "value": "v"}))
	if err == nil {
		t.Error("secretStoreResult(nil store) error = nil, want an error")
	}
	// Internal-error (-32603): the request was well formed.
	rpcErr, isRPC := errors.AsType[*marotte.RPCError](err)
	if !isRPC {
		t.Errorf("secretStoreResult(nil store) error = %T, want *marotte.RPCError", err)
	} else if rpcErr.Code != -32603 {
		t.Errorf("secretStoreResult(nil store) error code = %d, want -32603", rpcErr.Code)
	}
}

// TestSecretDeleteRejectsMissingKey pins that a keyless delete is invalid-params, not a no-op success.
func TestSecretDeleteRejectsMissingKey(t *testing.T) {
	t.Parallel()
	store := newSecretStore(t)
	ctx := t.Context()

	cases := []struct {
		name     string
		params   json.RawMessage
		wantCode int
	}{
		{"no_key", rawParams(t, map[string]string{}), -32602},
		{"empty_key", rawParams(t, map[string]string{"key": ""}), -32602},
		{"not_an_object", json.RawMessage(`"probe"`), -32602},
		{"nil_params", nil, -32602},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := secretDeleteResult(ctx, store, 0, tc.params)
			if err == nil {
				t.Error("secretDeleteResult() error = nil, want an error")
			}
			if result != nil {
				t.Errorf("secretDeleteResult(%s) result = %v, want nil alongside an error", tc.name, result)
			}
			rpcErr, isRPC := errors.AsType[*marotte.RPCError](err)
			if !isRPC {
				t.Errorf("secretDeleteResult(%s) error = %T, want *marotte.RPCError", tc.name, err)
			} else if rpcErr.Code != tc.wantCode {
				t.Errorf("secretDeleteResult(%s) error code = %d, want %d", tc.name, rpcErr.Code, tc.wantCode)
			}
		})
	}
}

// TestHandleKiroSecretRequestClaimsOnlyItsOwnMethods pins the dispatch hop: a wrong claim
// swallows a frame, a missed one wedges the turn.
func TestHandleKiroSecretRequestClaimsOnlyItsOwnMethods(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	var id int64 = 1
	cases := []struct {
		method string
		want   bool
	}{
		{methodKiroSecretGet, true},
		{methodKiroSecretStore, true},
		{methodKiroSecretDelete, true},
		{"_kiro/auth/get" + "AccessToken", false},
		{marotte.MethodFSRead, false},
		{"_kiro/secret/unknown", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			msg := &marotte.RPCResponse{Method: tc.method, ID: &id}
			// No bridge is registered, so the return value is the whole contract.
			if got := h.inbound.handleKiroSecretRequest(t.Context(), "c1", h.originOf("c1"), msg); got != tc.want {
				t.Errorf("handleKiroSecretRequest(%q) = %v, want %v", tc.method, got, tc.want)
			}
		})
	}
}

// TestSecretStoreIsSharedAcrossSessions pins that one session's DCR result is visible to the next.
func TestSecretStoreIsSharedAcrossSessions(t *testing.T) {
	t.Parallel()
	store := newSecretStore(t)
	ctx := t.Context()

	if _, err := secretStoreResult(ctx, store, 0, rawParams(t, map[string]string{"key": probeKey, "value": "reg"})); err != nil {
		t.Fatalf("bridge A store: %v", err)
	}
	// Same process, same store pointer.
	if got := secretGetResult(store, 0, rawParams(t, map[string]string{"key": probeKey})); got.Value == nil || *got.Value != "reg" {
		t.Errorf("bridge B Value = %v, want %q", got.Value, "reg")
	}
}

// TestSecretRequestReportsOnlyUndecodableParams pins that a handler reports only undecodable params; the store
// reports a saved sign-in's transitions, and KAS gets on every MCP connect. No t.Parallel: captureLogs swaps the
// slog default.
func TestSecretRequestReportsOnlyUndecodableParams(t *testing.T) {
	const wantLine = "v3 secret: undecodable params"

	t.Run("undecodable_params", func(t *testing.T) {
		logs := captureLogs(t)
		secretGetResult(nil, 0, json.RawMessage(`["probe"]`))
		if got := logs.String(); !strings.Contains(got, wantLine) {
			t.Errorf("secretGetResult(`[\"probe\"]`) logged %q, want a line containing %q", got, wantLine)
		}
	})

	t.Run("well_formed_params", func(t *testing.T) {
		logs := captureLogs(t)
		secretGetResult(nil, 0, rawParams(t, map[string]string{"key": probeKey}))
		if got := logs.String(); strings.Contains(got, wantLine) {
			t.Errorf("secretGetResult(well-formed params) logged %q, want no %q line", got, wantLine)
		}
	})
}

// startedChatEngine opens a chat and returns the engine its session opened on.
func startedChatEngine(t *testing.T, opts ...Option) *fakeEngine {
	t.Helper()
	cs := newTestChatStore(t)
	br := newFakeBridge()
	src := fakeEngineOf(func() engineSession { return br }, br)
	h := newRuntimeOn(context.Background(), t.TempDir(), src, cs, opts...)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		return true
	}); err != nil {
		t.Fatalf("seed the chat: %v", err)
	}
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	if br.lastSessionOpts() == nil {
		t.Fatal("the session was never opened, so there is nothing to assert on")
	}
	return src.current()
}

// TestEngineSpawn_DeclaresSecretStorageOnlyWhenThisProcessHoldsAStore pins both directions:
// declared without a store loses every credential; withheld with one re-runs OAuth.
func TestEngineSpawn_DeclaresSecretStorageOnlyWhenThisProcessHoldsAStore(t *testing.T) {
	t.Parallel()
	t.Run("a runtime with a credential store declares the capability", func(t *testing.T) {
		e := startedChatEngine(t, WithConfigDir(t.TempDir()), WithStore(testsupport.SetupDB(t, secretstore.Part)))
		if !e.opts.SecretStorage {
			t.Error("a runtime holding a credential store did not declare secretStorage, " +
				"so KAS never asks it to persist one and MCP OAuth re-registers per spawn")
		}
	})

	t.Run("a runtime without one declares it off", func(t *testing.T) {
		e := startedChatEngine(t)
		if e.opts.SecretStorage {
			t.Error("a runtime with no credential store declared secretStorage, so KAS " +
				"hands it credentials that go nowhere")
		}
	})
}

// secretRequest is one `_kiro/secret/*` request on the engine lane.
func secretRequest(t *testing.T, id int64, method string, params map[string]string) *marotte.RPCResponse {
	t.Helper()
	return &marotte.RPCResponse{Method: method, ID: &id, Params: rawParams(t, params)}
}

// gotSecret is the value the engine lane answered request id with, nil for null.
func gotSecret(t *testing.T, src *fakeEngineSource, id int64) *string {
	t.Helper()
	r, ok := src.lane.responseTo(id)
	if !ok {
		t.Fatalf("request %d was never answered", id)
	}
	if r.err != nil {
		t.Fatalf("request %d answered %v, want a value", id, r.err)
	}
	body, ok := r.result.(secretGetBody)
	if !ok {
		t.Fatalf("request %d answered %T, want secretGetBody", id, r.result)
	}
	return body.Value
}

// ownerEngine is the handle the owner holds for its ready generation, the guardedEngine attach received.
func ownerEngine(t *testing.T, h *Runtime) engineHandle {
	t.Helper()
	eng, _ := h.engine.current()
	if _, ok := eng.(guardedEngine); !ok {
		t.Fatalf("the owner's engine is %T, want guardedEngine", eng)
	}
	return eng
}

// guardedChatSession opens chatID and returns the guarded session its shared bridge leases.
func guardedChatSession(t *testing.T, h *Runtime, chatID marotte.ChatID) guardedSession {
	t.Helper()
	openChat(t, h, chatID)
	sb := h.bridge.mgr.get(chatID)
	if sb == nil {
		t.Fatalf("chat %s has no shared bridge", chatID)
	}
	g, ok := sb.session().(guardedSession)
	if !ok {
		t.Fatalf("chat %s's session is %T, want guardedSession", chatID, sb.session())
	}
	return g
}

// chatSecretRequest sends one `_kiro/secret/*` request from origin on chat g's lane and returns its answer.
func chatSecretRequest(t *testing.T, h *Runtime, chatID marotte.ChatID, g guardedSession, origin acpResponder,
	id int64, method string, params map[string]string,
) fakeResponse {
	t.Helper()
	if !h.inbound.handleKiroSecretRequest(t.Context(), chatID, origin, secretRequest(t, id, method, params)) {
		t.Fatalf("request %d from %T was not claimed", id, origin)
	}
	r, ok := g.engineSession.(*fakeBridge).responseTo(id)
	if !ok {
		t.Fatalf("request %d from %T was never answered", id, origin)
	}
	return r
}

// TestSecretSignInStateDiesWithTheEngineGeneration pins that the runtime's own store answers the engine and that a
// verifier stored by one engine generation is gone for the next, while the grant survives.
func TestSecretSignInStateDiesWithTheEngineGeneration(t *testing.T) {
	t.Parallel()
	src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
	cs := newTestChatStore(t)
	h := newRuntimeOn(context.Background(), t.TempDir(), src, cs, WithConfigDir(t.TempDir()), WithStore(testsupport.SetupDB(t, secretstore.Part)))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	awaitBoot(h)

	const verifierKey = "kiro.mcp.2a0a3d1d4672ffaff77fcbe95f21be210e2e444f1b152fb537773dd72a3ddf3a.verifier"
	first := ownerEngine(t, h)
	before := len(src.lane.answeredIDs())
	h.engineFrame(first, secretRequest(t, 1, methodKiroSecretStore, map[string]string{"key": probeKey, "value": "grant"}))
	h.engineFrame(first, secretRequest(t, 2, methodKiroSecretStore, map[string]string{"key": verifierKey, "value": "pkce"}))
	awaitAnswers(t, src, before, 1, 2)
	for _, id := range []int64{1, 2} {
		if r, _ := src.lane.responseTo(id); r.err != nil {
			t.Fatalf("store %d answered %v, want {}", id, r.err)
		}
	}
	before = len(src.lane.answeredIDs())
	h.engineFrame(first, secretRequest(t, 3, methodKiroSecretGet, map[string]string{"key": verifierKey}))
	awaitAnswers(t, src, before, 3)
	if v := gotSecret(t, src, 3); v == nil || *v != "pkce" {
		t.Fatalf("the verifier within its generation = %v, want %q", v, "pkce")
	}

	rec := httptest.NewRecorder()
	h.handleEngineRestart(rec, httptest.NewRequest(http.MethodPost, "/api/engine/restart", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restart = %d, want 202", rec.Code)
	}
	waitGenerations(t, src, 2)
	waitReady(t, h.engine, 2)

	next := ownerEngine(t, h)
	before = len(src.lane.answeredIDs())
	h.engineFrame(next, secretRequest(t, 4, methodKiroSecretGet, map[string]string{"key": verifierKey}))
	h.engineFrame(next, secretRequest(t, 5, methodKiroSecretGet, map[string]string{"key": probeKey}))
	awaitAnswers(t, src, before, 4, 5)
	if v := gotSecret(t, src, 4); v != nil {
		t.Errorf("the next generation was served the previous one's verifier %q, want null", *v)
	}
	if v := gotSecret(t, src, 5); v == nil || *v != "grant" {
		t.Errorf("the grant after a restart = %v, want %q", v, "grant")
	}
}

// TestSecretRequestFromAnEndedGenerationTouchesNothing pins that a request an ended generation answers after the next
// one began, on its engine lane or a chat session it opened, neither reads nor writes the store: the next generation's
// verifier and the client secret it stored stay its own.
func TestSecretRequestFromAnEndedGenerationTouchesNothing(t *testing.T) {
	t.Parallel()
	src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
	cs := newTestChatStore(t)
	h := newRuntimeOn(context.Background(), t.TempDir(), src, cs, WithConfigDir(t.TempDir()), WithStore(testsupport.SetupDB(t, secretstore.Part)))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	awaitBoot(h)

	const (
		verifierKey     = "kiro.mcp.2a0a3d1d4672ffaff77fcbe95f21be210e2e444f1b152fb537773dd72a3ddf3a.verifier"
		clientSecretKey = "kiro.mcp.client-secret.2a0a3d1d4672ffaff77fcbe95f21be210e2e444f1b152fb537773dd72a3ddf3a"
	)
	ended := ownerEngine(t, h)
	endedChat := guardedChatSession(t, h, "c1")
	rec := httptest.NewRecorder()
	h.handleEngineRestart(rec, httptest.NewRequest(http.MethodPost, "/api/engine/restart", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restart = %d, want 202", rec.Code)
	}
	waitGenerations(t, src, 2)
	waitReady(t, h.engine, 2)
	next := ownerEngine(t, h)
	nextChat := guardedChatSession(t, h, "c2")

	before := len(src.lane.answeredIDs())
	h.engineFrame(next, secretRequest(t, 1, methodKiroSecretStore, map[string]string{"key": verifierKey, "value": "pkce-next"}))
	h.engineFrame(next, secretRequest(t, 2, methodKiroSecretStore, map[string]string{"key": clientSecretKey, "value": "rotated"}))
	awaitAnswers(t, src, before, 1, 2)

	before = len(src.lane.answeredIDs())
	h.engineFrame(ended, secretRequest(t, 3, methodKiroSecretGet, map[string]string{"key": verifierKey}))
	h.engineFrame(ended, secretRequest(t, 4, methodKiroSecretStore, map[string]string{"key": verifierKey, "value": "pkce-ended"}))
	h.engineFrame(ended, secretRequest(t, 5, methodKiroSecretStore, map[string]string{"key": clientSecretKey, "value": "stale"}))
	h.engineFrame(ended, secretRequest(t, 6, methodKiroSecretDelete, map[string]string{"key": clientSecretKey}))
	awaitAnswers(t, src, before, 3, 4, 5, 6)
	if v := gotSecret(t, src, 3); v != nil {
		t.Errorf("the ended generation read the next one's verifier %q, want null", *v)
	}
	for _, id := range []int64{4, 5, 6} {
		if r, _ := src.lane.responseTo(id); r.err == nil {
			t.Errorf("the ended generation's write %d answered {}, want an error", id)
		}
	}

	if r := chatSecretRequest(t, h, "c1", endedChat, endedChat, 20, methodKiroSecretGet, map[string]string{"key": verifierKey}); r.err != nil {
		t.Errorf("the ended chat session's get answered %v, want null", r.err)
	} else if body, _ := r.result.(secretGetBody); body.Value != nil {
		t.Errorf("the ended chat session read the next generation's verifier %q, want null", *body.Value)
	}
	for id, p := range map[int64]map[string]string{
		21: {"key": verifierKey, "value": "pkce-ended-chat"},
		22: {"key": clientSecretKey, "value": "stale-chat"},
	} {
		if r := chatSecretRequest(t, h, "c1", endedChat, endedChat, id, methodKiroSecretStore, p); r.err == nil {
			t.Errorf("the ended chat session's write %d answered {}, want an error", id)
		}
	}
	r := chatSecretRequest(t, h, "c2", nextChat, nextChat, 30, methodKiroSecretGet, map[string]string{"key": clientSecretKey})
	if body, _ := r.result.(secretGetBody); r.err != nil || body.Value == nil || *body.Value != "rotated" {
		t.Errorf("the next generation's chat read %v (%v), want %q", body.Value, r.err, "rotated")
	}

	before = len(src.lane.answeredIDs())
	h.engineFrame(next, secretRequest(t, 7, methodKiroSecretGet, map[string]string{"key": verifierKey}))
	h.engineFrame(next, secretRequest(t, 8, methodKiroSecretGet, map[string]string{"key": clientSecretKey}))
	awaitAnswers(t, src, before, 7, 8)
	if v := gotSecret(t, src, 7); v == nil || *v != "pkce-next" {
		t.Errorf("the next generation's verifier = %v, want %q", v, "pkce-next")
	}
	if v := gotSecret(t, src, 8); v == nil || *v != "rotated" {
		t.Errorf("the next generation's client secret = %v, want %q", v, "rotated")
	}
}

// TestSecretRequestWhileTheEngineIsDownTouchesNothing pins that a generation's request handled after its engine
// exited, or after its Start failed, while the supervisor backs off and no engine runs, reads and writes nothing, so
// no durable change of an ended engine reaches the next one.
func TestSecretRequestWhileTheEngineIsDownTouchesNothing(t *testing.T) {
	t.Parallel()
	for _, failedStart := range []bool{false, true} {
		t.Run(map[bool]string{false: "exited", true: "start failed"}[failedStart], func(t *testing.T) {
			t.Parallel()
			src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
			cs := newTestChatStore(t)
			h := newRuntimeOn(context.Background(), t.TempDir(), src, cs, WithConfigDir(t.TempDir()), WithStore(testsupport.SetupDB(t, secretstore.Part)))
			cs.wire(h)
			t.Cleanup(func() { shutdownHub(t, h) })
			awaitBoot(h)

			before := len(src.lane.answeredIDs())
			h.engineFrame(ownerEngine(t, h), secretRequest(t, 1, methodKiroSecretStore, map[string]string{"key": probeKey, "value": "grant"}))
			awaitAnswers(t, src, before, 1)
			slept, wake := make(chan struct{}, 1), make(chan struct{})
			h.engine.sleep = func(ctx context.Context, _ time.Duration) bool {
				slept <- struct{}{}
				select {
				case <-wake:
					return true
				case <-ctx.Done():
					return false
				}
			}
			// The first generation's end respawns at once; the second end backs off.
			var ended engineHandle
			if failedStart {
				src.mu.Lock()
				src.startErr = errors.New("initialize failed")
				src.mu.Unlock()
				src.current().crash()
				ended = guardedEngine{waitGenerations(t, src, 2)}
			} else {
				src.current().crash()
				waitGenerations(t, src, 2)
				waitReady(t, h.engine, 2)
				ended = ownerEngine(t, h)
				src.current().crash()
			}
			select {
			case <-slept:
			case <-time.After(5 * time.Second):
				t.Fatal("Setup: the supervisor never backed off")
			}

			before = len(src.lane.answeredIDs())
			h.engineFrame(ended, secretRequest(t, 2, methodKiroSecretStore, map[string]string{"key": probeKey, "value": "stale"}))
			h.engineFrame(ended, secretRequest(t, 3, methodKiroSecretGet, map[string]string{"key": probeKey}))
			awaitAnswers(t, src, before, 2, 3)
			if r, _ := src.lane.responseTo(2); r.err == nil {
				t.Error("the down engine's store answered {}, want an error")
			}
			if v := gotSecret(t, src, 3); v != nil {
				t.Errorf("the down engine read the grant %q, want null", *v)
			}

			src.mu.Lock()
			src.startErr = nil
			src.mu.Unlock()
			n := src.generations()
			close(wake)
			waitGenerations(t, src, n+1)
			waitReady(t, h.engine, uint64(n+1))
			before = len(src.lane.answeredIDs())
			h.engineFrame(ownerEngine(t, h), secretRequest(t, 4, methodKiroSecretGet, map[string]string{"key": probeKey}))
			awaitAnswers(t, src, before, 4)
			if v := gotSecret(t, src, 4); v == nil || *v != "grant" {
				t.Errorf("the next generation's grant = %v, want %q", v, "grant")
			}
		})
	}
}

// TestSecretRequestThroughTheOwnersHandlesAnswersItsGeneration pins that the handles the owner hands out, the
// guarded engine attach receives and a chat's guarded session, ask the store as their own generation: a grant stored
// through them is read back.
func TestSecretRequestThroughTheOwnersHandlesAnswersItsGeneration(t *testing.T) {
	t.Parallel()
	src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
	cs := newTestChatStore(t)
	h := newRuntimeOn(context.Background(), t.TempDir(), src, cs, WithConfigDir(t.TempDir()), WithStore(testsupport.SetupDB(t, secretstore.Part)))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	awaitBoot(h)

	eng := ownerEngine(t, h)
	before := len(src.lane.answeredIDs())
	h.engineFrame(eng, secretRequest(t, 1, methodKiroSecretStore, map[string]string{"key": probeKey, "value": "grant"}))
	awaitAnswers(t, src, before, 1)
	if r, _ := src.lane.responseTo(1); r.err != nil {
		t.Fatalf("the engine lane's store answered %v, want {}", r.err)
	}
	before = len(src.lane.answeredIDs())
	h.engineFrame(eng, secretRequest(t, 2, methodKiroSecretGet, map[string]string{"key": probeKey}))
	awaitAnswers(t, src, before, 2)
	if v := gotSecret(t, src, 2); v == nil || *v != "grant" {
		t.Fatalf("the engine lane read %v, want %q", v, "grant")
	}

	const chatID marotte.ChatID = "c1"
	g := guardedChatSession(t, h, chatID)
	r := chatSecretRequest(t, h, chatID, g, g, 10, methodKiroSecretGet, map[string]string{"key": probeKey})
	if body, _ := r.result.(secretGetBody); body.Value == nil || *body.Value != "grant" {
		t.Errorf("the chat lane read %v, want %q", body.Value, "grant")
	}
}

// changeIdentityProvider runs one provider change through the runtime's hook, as mcp.Store's save does.
func changeIdentityProvider(t *testing.T, h *Runtime) {
	t.Helper()
	change, err := h.IdentityProviderChange()(true)
	if err != nil {
		t.Fatalf("begin the change: %v", err)
	}
	if err := change.DeleteSessions(t.Context()); err != nil {
		t.Fatalf("DeleteSessions: %v", err)
	}
	change.End()
}

// idpSessionKey is an organization provider's session key in KAS's form.
const idpSessionKey = "kiro.mcp.idp.abababababababababababababababababababababababababababababababab.session"

// A provider change ends the organization sign-in of the engine that ran before it, whose late store the secret store
// refuses, and restarts the engine at once, a busy one included: the browser confirmed what the restart interrupts
// before it saved. The next generation signs in and stores.
func TestIdentityProviderChange_RestartsTheEngine(t *testing.T) {
	t.Parallel()
	for _, busy := range []bool{false, true} {
		t.Run(map[bool]string{false: "quiescent", true: "busy"}[busy], func(t *testing.T) {
			t.Parallel()
			h, _, src := restartFixture(t)
			if busy {
				executingLease(t, h, "wf_1")
			}
			changeIdentityProvider(t, h)
			if err := h.inbound.secrets.Load().Set(t.Context(), 1, idpSessionKey, "late"); err == nil {
				t.Error("the engine that ran before the change stored an organization key, want it refused")
			}
			assertOneRestart(t, h, src)
			if h.engine.restartPending() {
				t.Errorf("restart pending for %v after the restart, want none", h.engine.status().Restart.Reasons)
			}
			if err := h.inbound.secrets.Load().Set(t.Context(), 2, idpSessionKey, "new-grant"); err != nil {
				t.Errorf("the next generation's organization store = %v, want it stored", err)
			}
		})
	}
}

// A provider change while a restart cannot apply (one already under way began its generation before the change ended)
// keeps the fenced generation's restart pending under its own reason.
func TestIdentityProviderChange_AFencedGenerationIsARestartReason(t *testing.T) {
	t.Parallel()
	h, _, _ := restartFixture(t)
	executingLease(t, h, "wf_1")
	if !h.engine.restartMu.TryLock() {
		t.Fatal("a restart is already running")
	}
	defer h.engine.restartMu.Unlock()
	changeIdentityProvider(t, h)
	want := []marotte.EngineReason{marotte.EngineReasonIdentityProvider}
	if st := h.engine.status(); !st.Restart.Pending || !slices.Equal(st.Restart.Reasons, want) {
		t.Errorf("status = %+v, want a restart pending for %v alone", st.Restart, want)
	}
}

// Once the key file is another one, the engine that started without the store is restarted to get it: at once when it is
// idle, else when its work is over.
func TestReopenSecretStore_RestartsTheEngine(t *testing.T) {
	t.Parallel()
	db := withoutItsKey(t)
	h, _ := reopenFixture(t, WithStore(db))
	awaitBoot(h)
	if _, err := db.Keys().BeginAnew(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.ReopenSecretStore(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertOneRestart(t, h, fakeSourceOf(t, h))
}

// withoutItsKey is a store with a saved secret whose key file is gone.
func withoutItsKey(t *testing.T) *store.DB {
	t.Helper()
	dir := t.TempDir()
	open := func() *store.DB {
		db, err := store.Open(t.Context(), dir, "test", secretstore.Part)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close(context.Background()) })
		return db
	}
	db := open()
	s, err := secretstore.New(t.Context(), db.Setup(), db.Keys())
	if err == nil {
		s.BeginGeneration(1)
		err = s.Set(t.Context(), 1, probeKey, "grant")
	}
	if err == nil {
		err = errors.Join(os.Remove(db.Keys().Path()), db.Close(t.Context()))
	}
	if err != nil {
		t.Fatal(err)
	}

	return open()
}

func TestReopenSecretStore_IsARestartReason(t *testing.T) {
	t.Parallel()
	db := withoutItsKey(t)
	h, _ := reopenFixture(t, WithStore(db))
	awaitBoot(h)
	executingLease(t, h, "wf_1")
	if err := h.ReopenSecretStore(t.Context()); err == nil || h.engine.status().Restart.Pending || h.inbound.secrets.Load() != nil {
		t.Fatalf("while the key file is missing = %v, %+v; want its error and nothing new", err, h.engine.status().Restart)
	}
	if _, err := db.Keys().BeginAnew(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.ReopenSecretStore(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []marotte.EngineReason{marotte.EngineReasonSecretStore}
	if st := h.engine.status(); !st.Restart.Pending || !slices.Equal(st.Restart.Reasons, want) {
		t.Errorf("status = %+v, want a restart pending for %v alone", st.Restart, want)
	}
}
