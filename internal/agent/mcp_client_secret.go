package agent

// A confidential OAuth client's secret for a remote MCP server: kiro-cli keeps it (through _kiro/secret/store), pins
// it to its authorization server and reconnects the servers that use it; marotte only hands it over or clears it,
// keyed by the stored server's url and client ID when they and its issuer are the ones the form named, and never
// logs, echoes or writes it.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp"
)

// mcpOAuthClients is *mcp.Store: a configured server's url, OAuth client ID and issuer by name.
type mcpOAuthClients interface {
	OAuthClient(name string) (client mcp.OAuthClient, found bool)
}

var _ mcpOAuthClients = (*mcp.Store)(nil)

var errNoSecretStore = errors.New("marotte holds no credential store, so kiro-cli has nowhere to keep a client secret")

// authorizationServerMismatch is kiro-cli's data.errorCode for a secret it refused because the issuer the server's
// sign-in shows is not the one named.
const authorizationServerMismatch = "authorization_server_mismatch"

// SetMCPOAuthClients installs what resolves a server named in a client-secret request.
func (rt *Runtime) SetMCPOAuthClients(c mcpOAuthClients) {
	rt.mcpRegistry.mu.Lock()
	rt.mcpRegistry.oauthClients = c
	rt.mcpRegistry.mu.Unlock()
}

// SetMCPClientSecret hands a pasted server's client secret to kiro-cli (mcp's clientSecretSetter); the error is the
// reason a person reads.
func (rt *Runtime) SetMCPClientSecret(ctx context.Context, client mcp.OAuthClient, secret string) error {
	err := rt.mcpRegistry.callClientSecret(ctx, methodKiroMCPSetClientSecret, client, secret)
	if err == nil || errors.Is(err, errNoSecretStore) || errors.Is(err, errMCPResetNoEngine) {
		return err
	}
	slog.Warn("mcp: kiro-cli refused or did not answer a pasted client secret", rpcFailureAttrs(err)...)
	return errors.New(clientSecretRefusal(err))
}

// clientSecretRefusal is the reason a person reads for a refused client secret: kiro-cli's text can echo a credential
// beside the secret, so it is a fixed sentence, naming the issuer from a mismatch's data when that is a plain https URL.
func clientSecretRefusal(err error) string {
	if kiroErrorCode(err) != authorizationServerMismatch {
		return "kiro-cli did not take the client secret"
	}
	if issuer := mismatchIssuer(err); issuer != "" {
		return "kiro-cli found that this server signs in through " + issuer + ", not the authorization server the secret is for, so nothing was stored"
	}
	return "kiro-cli found that this server signs in through another authorization server than the one the secret is for, so nothing was stored"
}

// mismatchIssuer is a mismatch's data.authorizationServer when it is a plain https URL (plainHTTPSURL), its secret
// query values masked; "" otherwise.
func mismatchIssuer(err error) string {
	rpc, _ := errors.AsType[*marotte.RPCError](err)
	var data struct {
		AuthorizationServer string `json:"authorizationServer"`
	}
	if rpc == nil || json.Unmarshal(rpc.Data, &data) != nil {
		return ""
	}
	if issuer := plainHTTPSURL(data.AuthorizationServer, maxIssuerBytes); issuer != "" {
		return mcp.MaskedURL(issuer)
	}
	return ""
}

// maxIssuerBytes bounds the issuer a refusal names.
const maxIssuerBytes = 512

// callClientSecret sends set (with secret) or clear for client. A set names the record's issuer as kiro-cli's
// authorizationServer pin, expanded as kiro-cli expands the running config's issuer: kiro-cli compares the parameter
// unexpanded, so a literal ${VAR} pin would refuse every later connect and set.
func (reg *mcpRegistry) callClientSecret(ctx context.Context, method string, client mcp.OAuthClient, secret string) error {
	if !reg.clientSecrets {
		return errNoSecretStore
	}
	h, release, ok := reg.engine.tryDoor()
	if !ok {
		return errMCPResetNoEngine
	}
	defer release()
	params := map[string]any{"url": client.URL, "clientId": client.ClientID}
	if secret != "" {
		params["clientSecret"] = secret
		if client.Issuer != "" {
			params["authorizationServer"] = mcp.ExpandLikeKAS(client.Issuer, reg.kiroCLIEnv)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, mcpReconnectTimeout)
	defer cancel()
	_, err := h.Call(cctx, method, params)
	return err
}

// kiroCLIEnv reads name as kiro-cli inherits it: from this process, after the bridge's credential screen. The
// variables the bridge sets on top (PATH, locale, kiro-cli's own settings) are not read.
func (reg *mcpRegistry) kiroCLIEnv(name string) (string, bool) {
	if bridge.Withholds(name, reg.engine.source.EnvAllow()) {
		return "", false
	}
	return os.LookupEnv(name)
}

// clientSecretReq names the url, client ID and issuer the form saved or opened, so a secret never reaches a client
// or authorization server the server was repointed to since.
type clientSecretReq struct {
	Server   string `json:"server"`
	URL      string `json:"url"`
	ClientID string `json:"clientId"`
	Issuer   string `json:"issuer"`
	Secret   string `json:"secret"`
}

// handleClientSecret serves PUT (store {server, url, clientId, issuer, secret}) and DELETE (clear {server, url,
// clientId, issuer}) on /api/mcp/client-secret: 204 once kiro-cli did it, 404 for a server marotte does not
// configure, 400 for one with no url or OAuth client ID, 409 when the server now holds another url, client ID or
// issuer, without a credential store or when kiro-cli pins the client to another authorization server, 503 while no
// engine runs, 502 for any other refusal.
func (reg *mcpRegistry) handleClientSecret(w http.ResponseWriter, r *http.Request) {
	method := methodKiroMCPSetClientSecret
	switch r.Method {
	case http.MethodPut:
	case http.MethodDelete:
		method = methodKiroMCPClearClientSecret
	default:
		httpreply.MethodNotAllowed(w, http.MethodPut, http.MethodDelete)
		return
	}
	var body clientSecretReq
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if r.Method == http.MethodDelete {
		body.Secret = ""
	} else if strings.TrimSpace(body.Secret) == "" {
		httpreply.BadRequest(w, "secret required")
		return
	}
	reg.mu.RLock()
	clients := reg.oauthClients
	reg.mu.RUnlock()
	var client mcp.OAuthClient
	found := false
	if clients != nil {
		client, found = clients.OAuthClient(body.Server)
	}
	switch {
	case !found:
		httpreply.NotFound(w, "unknown MCP server")
		return
	case client.URL == "" || client.ClientID == "":
		httpreply.BadRequest(w, "Only a remote server with an OAuth client ID takes a client secret.")
		return
	case !client.Names(body.URL, body.ClientID, body.Issuer):
		httpreply.Conflict(w, "This server's address, OAuth client ID or authorization server changed. Reopen it, then try again.")
		return
	}
	err := reg.callClientSecret(r.Context(), method, client, body.Secret)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errNoSecretStore):
		httpreply.Conflict(w, "marotte holds no credential store, so kiro-cli cannot keep a client secret.")
	case errors.Is(err, errMCPResetNoEngine):
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable,
			httpreply.ErrorJSON("The agent engine is not running. Try again once it is back."))
	case kiroErrorCode(err) == authorizationServerMismatch:
		httpreply.Conflict(w, clientSecretRefusal(err)+".")
	default:
		slog.Warn("mcp: kiro-cli refused or did not answer a client secret request",
			rpcFailureAttrs(err, "server", logsafe.Field(body.Server), "method", method)...)
		httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON(clientSecretRefusal(err)+"."))
	}
}

// kiroErrorCode is the data.errorCode of a refusal kiro-cli sent, "" for any other error.
func kiroErrorCode(err error) string {
	rpc, ok := errors.AsType[*marotte.RPCError](err)
	if !ok || marotte.ReplyUnread(err) {
		return ""
	}
	var data struct {
		ErrorCode string `json:"errorCode"`
	}
	if json.Unmarshal(rpc.Data, &data) != nil {
		return ""
	}
	return data.ErrorCode
}
