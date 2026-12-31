// `_kiro/secret/{get,store,delete}`, answered from internal/secretstore. KAS keeps MCP OAuth
// results only in memory and asks the client to hold them, gated on
// `_meta.kiro.secretStorage`, declared only when a store exists: KAS rethrows a store failure
// into MCP connect. The store reports each server's sign-in transitions (internal/secretstore);
// these handlers report only bad params and failures, both naming the key, KAS's digest of the
// server config, never a value. One store serves the engine's every session because KAS's key
// namespace is global.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp"
	"github.com/cplieger/marotte/internal/secretstore"
	"github.com/cplieger/marotte/internal/store"
)

// openSecretStore opens the one store every engine generation's sessions share, nil without a database or when
// it cannot open: then the engine is not offered `_meta.kiro.secretStorage` and MCP OAuth re-registers per spawn.
func openSecretStore(ctx context.Context, db *store.DB) *secretstore.Store {
	if db == nil {
		return nil
	}
	s, err := secretstore.New(ctx, db.Setup(), db.Keys())
	if err != nil {
		slog.Error("secretstore: open failed; MCP credentials will not persist", "error", err)
		return nil
	}
	return s
}

// ReopenSecretStore opens the store that could not be opened, once the key file is another one. The engine is offered it
// at its next start, which waits until it is idle.
func (rt *Runtime) ReopenSecretStore(ctx context.Context) {
	if rt.inbound.secrets.Load() != nil {
		return
	}
	if s := openSecretStore(ctx, rt.db); s != nil {
		rt.inbound.secrets.Store(s)
		rt.engine.refresh(ctx)
	}
}

// IdentityProviderChange is what fences every stored organization session for a provider change, nil without a
// database. A change from a configured or held provider restarts the engine as it ends (engineGrantChange). After a failed
// open it refuses every change, a first set-up included: the file may still hold the previous provider's grant, which the next start that
// opens it would serve beside the new provider.
func (rt *Runtime) IdentityProviderChange() func(hadProvider bool) (mcp.GrantChange, error) {
	if rt.db == nil {
		return nil
	}
	return func(hadProvider bool) (mcp.GrantChange, error) {
		secrets := rt.inbound.secrets.Load()
		if secrets == nil {
			return nil, mcp.ErrGrantStoreUnopened
		}
		change := secrets.BeginIdentityProviderChange(hadProvider)
		if !hadProvider {
			return change, nil
		}
		return &engineGrantChange{IdentityProviderChange: change, rt: rt}, nil
	}
}

// engineGrantChange is a provider change that restarts the engine once it deleted the stored sessions: the running
// engine may hold a sign-in begun under the previous provider, and the store now refuses its organization keys
// (secretstore.Store.IdentityProviderFenced). The browser confirms what the restart interrupts before it saves.
type engineGrantChange struct {
	*secretstore.IdentityProviderChange
	rt      *Runtime
	deleted bool
}

func (c *engineGrantChange) DeleteSessions(ctx context.Context) error {
	err := c.IdentityProviderChange.DeleteSessions(ctx)
	c.deleted = err == nil
	return err
}

// End lifts the fence, then restarts the engine after a deletion. The refresh comes first so the fenced generation's
// reason is queued whatever the restart answers: when one is under way already whose next generation began before the
// fence ended, it applies when the engine is next idle.
func (c *engineGrantChange) End() {
	c.IdentityProviderChange.End()
	if !c.deleted {
		return
	}
	ctx := c.rt.lifecycle.shutdownCtx
	c.rt.engine.refresh(ctx)
	if err := c.rt.engine.confirmRestart(); err != nil {
		slog.Info("organization provider changed; the agent engine restarts once it can", "error", err)
	}
}

// identityProviderFenced reports whether the engine generation running or starting began before a provider change
// ended (EngineReasonIdentityProvider).
func (rt *Runtime) identityProviderFenced() bool {
	_, gen := rt.engine.current()
	return rt.inbound.secrets.Load().IdentityProviderFenced(gen)
}

// secretKeyParams is the shape of a get/delete request: `{key}`.
type secretKeyParams struct {
	Key string `json:"key"`
}

// secretStoreParams is the shape of a store request: `{key, value}`.
type secretStoreParams struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// A pointer, so a miss marshals as `null`: KAS reads that as no credential yet.
type secretGetBody struct {
	Value *string `json:"value"`
}

// Synchronous: KAS can store and immediately get on the connect path. The store answers for origin's engine
// generation only, since a request can be handled after the next generation began; an origin naming none (a test's
// bare responder) asks as generation 0, which the engine owner never starts.
func (in *inbound) handleKiroSecretRequest(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) bool {
	var gen uint64
	if g, ok := origin.(generationOrigin); ok {
		gen = g.Generation()
	}
	switch msg.Method {
	case methodKiroSecretGet:
		in.respondBridge(ctx, chatID, origin, msg, secretGetResult(in.secrets.Load(), gen, msg.Params), nil)
		return true
	case methodKiroSecretStore:
		result, err := secretStoreResult(ctx, in.secrets.Load(), gen, msg.Params)
		in.respondBridge(ctx, chatID, origin, msg, result, err)
		return true
	case methodKiroSecretDelete:
		result, err := secretDeleteResult(ctx, in.secrets.Load(), gen, msg.Params)
		in.respondBridge(ctx, chatID, origin, msg, result, err)
		return true
	default:
		return false
	}
}

// A miss and a nil store both answer null, never an error.
func secretGetResult(secrets *secretstore.Store, gen uint64, params json.RawMessage) secretGetBody {
	p := decodeSecretKey(params)
	if secrets == nil || p.Key == "" {
		return secretGetBody{}
	}
	v, ok := secrets.Get(gen, p.Key)
	if !ok {
		return secretGetBody{}
	}
	return secretGetBody{Value: &v}
}

// secretStoreResult answers `_kiro/secret/store` with `{}`, or an error: KAS rethrows it into
// MCP connect, so a full disk surfaces instead of an empty read-back.
func secretStoreResult(ctx context.Context, secrets *secretstore.Store, gen uint64, params json.RawMessage) (map[string]any, error) {
	var p secretStoreParams
	if params != nil {
		if err := json.Unmarshal(params, &p); err != nil {
			slog.Warn("v3 secret store: undecodable params", "error", err)
			return nil, &marotte.RPCError{Code: -32602, Message: "secret/store: params must be {key, value}"}
		}
	}
	if p.Key == "" {
		return nil, &marotte.RPCError{Code: -32602, Message: "secret/store: key is required"}
	}
	if secrets == nil {
		// Unreachable unless the peer calls a method it was not offered: answered as a protocol error.
		slog.Warn("v3 secret store: no store configured, credential not persisted", "key", p.Key)
		return nil, &marotte.RPCError{Code: -32603, Message: "secret/store: no credential store configured"}
	}
	if err := secrets.Set(ctx, gen, p.Key, p.Value); err != nil {
		// Key only: the value is a secret.
		logSecretWriteFailure("v3 secret store: persist failed", p.Key, err)
		return nil, &marotte.RPCError{Code: -32603, Message: "secret/store: " + err.Error()}
	}
	return map[string]any{}, nil
}

// secretDeleteResult answers `_kiro/secret/delete` with `{}`, or an error KAS rethrows. An absent key succeeds.
func secretDeleteResult(ctx context.Context, secrets *secretstore.Store, gen uint64, params json.RawMessage) (map[string]any, error) {
	p := decodeSecretKey(params)
	if p.Key == "" {
		return nil, &marotte.RPCError{Code: -32602, Message: "secret/delete: key is required"}
	}
	if secrets == nil {
		// Nothing was stored, so the key is already absent.
		return map[string]any{}, nil
	}
	if err := secrets.Delete(ctx, gen, p.Key); err != nil {
		logSecretWriteFailure("v3 secret delete: persist failed", p.Key, err)
		return nil, &marotte.RPCError{Code: -32603, Message: "secret/delete: " + err.Error()}
	}
	return map[string]any{}, nil
}

// logSecretWriteFailure reports a failed write at Error, an ended generation's refused one at Debug: its engine is
// gone and reads no answer.
func logSecretWriteFailure(msg, key string, err error) {
	if errors.Is(err, secretstore.ErrEndedGeneration) {
		slog.Debug("v3 secret: an ended engine generation's write refused", "key", key)
		return
	}
	slog.Error(msg, "key", key, "error", err)
}

func decodeSecretKey(params json.RawMessage) secretKeyParams {
	var p secretKeyParams
	if params != nil {
		if err := json.Unmarshal(params, &p); err != nil {
			slog.Warn("v3 secret: undecodable params", "error", err)
		}
	}
	return p
}
