// `_kiro/secret/{get,store,delete}`, answered from internal/secretstore. KAS keeps MCP OAuth
// results only in memory and asks the client to hold them, gated on
// `_meta.kiro.secretStorage`, declared only when a store exists: KAS rethrows a store failure
// into MCP connect. Values are never logged; log lines carry the key, KAS's digest of the
// server config, which names no credential. One store serves the engine's every session
// because KAS's key namespace is global.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/secretstore"
)

// openSecretStore opens the one store every engine generation's sessions share, nil without a config dir or when
// it cannot open: then the engine is not offered `_meta.kiro.secretStorage` and MCP OAuth re-registers per spawn.
func openSecretStore(configDir string) *secretstore.Store {
	if configDir == "" {
		return nil
	}
	s, err := secretstore.New(configDir)
	if err != nil {
		slog.Error("secretstore: open failed; MCP credentials will not persist", "error", err)
		return nil
	}
	return s
}

// IdentityProviderSessionReset is what deletes every stored organization session, nil without a secret store.
func (rt *Runtime) IdentityProviderSessionReset() func(context.Context) error {
	if rt.inbound.secrets == nil {
		return nil
	}
	return rt.inbound.secrets.ForgetIdentityProviderSessions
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
		in.respondBridge(ctx, chatID, origin, msg, secretGetResult(in.secrets, gen, msg.Params), nil)
		return true
	case methodKiroSecretStore:
		result, err := secretStoreResult(ctx, in.secrets, gen, msg.Params)
		in.respondBridge(ctx, chatID, origin, msg, result, err)
		return true
	case methodKiroSecretDelete:
		result, err := secretDeleteResult(ctx, in.secrets, gen, msg.Params)
		in.respondBridge(ctx, chatID, origin, msg, result, err)
		return true
	default:
		return false
	}
}

// A miss and a nil store both answer null, never an error.
func secretGetResult(store *secretstore.Store, gen uint64, params json.RawMessage) secretGetBody {
	p := decodeSecretKey(params)
	if store == nil || p.Key == "" {
		return secretGetBody{}
	}
	v, ok := store.Get(gen, p.Key)
	if !ok {
		return secretGetBody{}
	}
	return secretGetBody{Value: &v}
}

// secretStoreResult answers `_kiro/secret/store` with `{}`, or an error: KAS rethrows it into
// MCP connect, so a full disk surfaces instead of an empty read-back.
func secretStoreResult(ctx context.Context, store *secretstore.Store, gen uint64, params json.RawMessage) (map[string]any, error) {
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
	if store == nil {
		// Unreachable unless the peer calls a method it was not offered: answered as a protocol error.
		slog.Warn("v3 secret store: no store configured, credential not persisted", "key", p.Key)
		return nil, &marotte.RPCError{Code: -32603, Message: "secret/store: no credential store configured"}
	}
	if err := store.Set(ctx, gen, p.Key, p.Value); err != nil {
		// Key only: the value is a secret.
		logSecretWriteFailure("v3 secret store: persist failed", p.Key, err)
		return nil, &marotte.RPCError{Code: -32603, Message: "secret/store: " + err.Error()}
	}
	slog.Debug("v3 secret store: persisted", "key", p.Key)
	return map[string]any{}, nil
}

// secretDeleteResult answers `_kiro/secret/delete` with `{}`, or an error KAS rethrows. An absent key succeeds.
func secretDeleteResult(ctx context.Context, store *secretstore.Store, gen uint64, params json.RawMessage) (map[string]any, error) {
	p := decodeSecretKey(params)
	if p.Key == "" {
		return nil, &marotte.RPCError{Code: -32602, Message: "secret/delete: key is required"}
	}
	if store == nil {
		// Nothing was stored, so the key is already absent.
		return map[string]any{}, nil
	}
	if err := store.Delete(ctx, gen, p.Key); err != nil {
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
