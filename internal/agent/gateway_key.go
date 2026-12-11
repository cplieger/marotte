package agent

// The organization gateway's key: kiro-cli keeps it in its own key file, keyed by the gateway URL; marotte only
// hands it over or removes it, and never logs, echoes or writes it.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

const gatewayKeyCallTimeout = 30 * time.Second

// gatewayKeyRefusalMax bounds kiro-cli's validation sentence on the 400, as rpcerr bounds its other text.
const gatewayKeyRefusalMax = 2048

// gatewayKeyReq carries the URL the client painted, so a key is never stored for a gateway the user did not see.
type gatewayKeyReq struct {
	URL string `json:"url"`
	Key string `json:"key"`
}

// handleGatewayKey serves PUT (store {url, key}) and DELETE (remove {url}) on /api/governance/gateway-key: 204 once
// kiro-cli did it, 409 when no gateway is in force, url is not the one it names or a removal meets an enforced
// gateway, 400 for a key kiro-cli refuses, 503 while no engine runs, 502 for a key file kiro-cli cannot use or any
// other failure.
func (st *Settings) handleGatewayKey(w http.ResponseWriter, r *http.Request) {
	var body gatewayKeyReq
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	method, params := methodKiroGatewayRemoveKey, map[string]any{"url": body.URL}
	if r.Method == http.MethodPut {
		if body.Key == "" {
			httpreply.BadRequest(w, "key required")
			return
		}
		method, params["key"] = methodKiroGatewaySetKey, body.Key
	}
	g := st.governance.peek().Gateway
	if g == nil || g.URL != body.URL {
		httpreply.Conflict(w, "The organization's gateway changed. Reload Settings, then try again.")
		return
	}
	// kiro-cli removes a key in any state; an enforced gateway would then refuse every call.
	if method == methodKiroGatewayRemoveKey && g.State == marotte.GatewayStateEnforced {
		httpreply.Conflict(w, "Your organization requires a gateway key, so it can’t be removed.")
		return
	}
	h, release, ok := st.engine.tryDoor()
	if !ok {
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable,
			httpreply.ErrorJSON("The agent engine is not running. Try again once it is back."))
		return
	}
	defer release()
	cctx, cancel := context.WithTimeout(r.Context(), gatewayKeyCallTimeout)
	defer cancel()
	if _, err := h.Call(cctx, method, params); err != nil {
		writeGatewayKeyErr(w, method, err, body.Key)
		return
	}
	st.publishGovernance(st.lifecycle.shutdownCtx, st.governance.setGatewayKey(body.URL, method == methodKiroGatewaySetKey))
	if st.onGatewayKeyChanged != nil {
		st.onGatewayKeyChanged()
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeGatewayKeyErr answers kiro-cli's refusal of a request that carried key ("" for a removal) with key redacted.
func writeGatewayKeyErr(w http.ResponseWriter, method string, err error, key string) {
	text := rpcerr.TextWithout(err, key)
	rpc, ok := errors.AsType[*marotte.RPCError](err)
	if ok && !marotte.ReplyUnread(err) {
		switch m, _ := rpcerr.MappedOf(err); {
		case rpc.Code == rpcInvalidParams:
			msg, _ := textsafe.RedactSingleLineCapped(strings.TrimPrefix(rpc.Message, "Invalid params: "), gatewayKeyRefusalMax, "...", key)
			httpreply.BadRequest(w, sentenceCase(msg)+".")
			return
		case m.ErrorType == "GatewayKeyFileUnreadableError" || m.ErrorType == "GatewayKeyFileUnwritableError":
			httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON(text))
			return
		}
	}
	slog.Warn("governance: kiro-cli refused or did not answer a gateway key request", "method", method, "error", text)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("kiro-cli did not change the gateway key"))
}
