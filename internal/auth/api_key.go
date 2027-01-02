package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/signin"
)

// User text about the API key.
const (
	textKeySignsIn = "An API key signs marotte in. Remove the key to sign in or out with an account."
	textKeyShape   = "An API key is one line of letters, digits and signs without spaces. Copy it again from your Kiro account."
	// maxAPIKey is far above any key Kiro issues.
	maxAPIKey = 4096
)

// keyed reports that an API key is saved, so sign-in and sign-out here would change nothing the engine uses.
func (h *Handler) keyed() bool {
	saved, _ := h.vault.APIKey(h.backend)
	return saved
}

// APIKeyRequest is PUT /api/login/key's body.
type APIKeyRequest struct {
	Key string `json:"key"`
}

// handleAPIKey saves (PUT) or removes (DELETE) the API key that signs the engine in, and answers 204. No answer ever
// holds the key.
func (h *Handler) handleAPIKey(w http.ResponseWriter, r *http.Request) {
	var key string
	switch r.Method {
	case http.MethodPut:
		var body APIKeyRequest
		if !httpreply.DecodeJSON(w, r, &body) {
			return
		}
		key = strings.TrimSpace(body.Key)
		if key == "" || len(key) > maxAPIKey || strings.ContainsFunc(key, func(c rune) bool { return c <= ' ' || c > '~' }) {
			httpreply.BadRequest(w, textKeyShape)
			return
		}
	case http.MethodDelete:
	default:
		httpreply.MethodNotAllowed(w, http.MethodPut, http.MethodDelete)
		return
	}
	slog.Info("login: API key change received", "client_ip", h.clientIP(r), "removed", key == "",
		"user_agent", logsafe.Field(r.Header.Get("User-Agent")))
	if err := h.vault.SaveAPIKey(r.Context(), h.backend, key); err != nil {
		text := "marotte could not save the API key."
		if fe, ok := errors.AsType[*signin.FailureError](err); ok {
			text = fe.Text
		}
		httpreply.ServerError(w, text, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
