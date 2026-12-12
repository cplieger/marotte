package push

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
)

// RegisterRoutes wires /api/push/vapid-key, /api/push/subscribe, and
// /api/push/unsubscribe onto mux.
func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/push/vapid-key", s.handleVAPIDKey)
	mux.HandleFunc("/api/push/subscribe", s.handleSubscribe)
	mux.HandleFunc("/api/push/unsubscribe", s.handleUnsubscribe)
}

type vapidKeyResponse struct {
	PublicKey string `json:"publicKey"`
}

// handleVAPIDKey answers the public key, or 503 while this boot holds none to sign with.
func (s *Service) handleVAPIDKey(w http.ResponseWriter, _ *http.Request) {
	key := s.publicKey()
	if key == "" {
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable,
			httpreply.ErrorJSON("push is off: the VAPID keys could not be read or generated; see the server log"))
		return
	}
	httpserver.WriteJSON(w, vapidKeyResponse{PublicKey: key})
}

// subscribeRequest is the browser's PushSubscription.toJSON() (W3C Push API PushSubscriptionJSON). marotte keeps no
// expiry, so expirationTime is taken and dropped.
type subscribeRequest struct {
	marotte.PushSubscription

	ExpirationTime json.RawMessage `json:"expirationTime"`
}

func (s *Service) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req subscribeRequest
	if err := httpserver.DecodeJSONInto(w, r, &req, httpserver.MaxJSONBody); err != nil || req.Endpoint == "" {
		httpreply.BadRequest(w, "invalid subscription")
		return
	}
	sub := req.PushSubscription
	if !isAllowedPushEndpoint(sub.Endpoint) {
		httpreply.BadRequest(w, "push endpoint not from a recognised browser push service")
		return
	}
	// Validate key material at the ingress boundary so Send's hot
	// path doesn't have to defend against structurally bad keys.
	// RFC 8291: p256dh is the 65-byte uncompressed P-256 point
	// (0x04 || X(32) || Y(32)); auth is 16 random bytes.
	pub, err := base64.RawURLEncoding.DecodeString(sub.Keys.P256dh)
	if err != nil || len(pub) != 65 || pub[0] != 0x04 {
		httpreply.BadRequest(w, "invalid p256dh key")
		return
	}
	auth, err := base64.RawURLEncoding.DecodeString(sub.Keys.Auth)
	if err != nil || len(auth) != 16 {
		httpreply.BadRequest(w, "invalid auth secret")
		return
	}
	if err := s.Subscribe(sub); err != nil {
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSON(err.Error()))
		return
	}
	httpserver.OK(w)
}

func (s *Service) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	if err := httpserver.DecodeJSONInto(w, r, &body, httpserver.MaxJSONBody); err != nil || body.Endpoint == "" {
		httpreply.BadRequest(w, "invalid endpoint")
		return
	}
	s.unsubscribe(body.Endpoint)
	httpserver.OK(w)
}
