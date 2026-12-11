package auth

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/signin"
)

// textSignOutNotSaved is the logout answer when the saved sign-in could not be removed: nothing is signed out.
const textSignOutNotSaved = "marotte could not remove the saved sign-in, so you are still signed in. The server log has the details."

// textSignOutInDoubt is the logout answer when the removal was not confirmed in time.
const textSignOutInDoubt = "marotte could not confirm the sign-out yet. Check the account menu again in a moment."

// The logout refusals' codes, which the client reads to tell a sign-out that removed nothing from one in doubt.
const (
	codeSignOutNotSaved = "sign_out_not_saved"
	codeSignOutInDoubt  = "sign_out_in_doubt"
)

// handleLogout signs the backend out of the vault. The engine keeps a token it was answered until its lease ends, so
// the sign-out queues an engine restart, which runs once nothing is running.
func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	slog.Info("logout: request received",
		"client_ip", httpserver.ClientIP(r, h.trusted...),
		"user_agent", logsafe.Field(r.Header.Get("User-Agent")))
	if h.apiKey {
		httpreply.Conflict(w, textAPIKeyActive)
		return
	}
	err := h.vault.SignOut(h.backend)
	switch {
	case err == nil:
		httpserver.WriteJSON(w, map[string]string{"output": "Signed out"})
	case errors.Is(err, signin.ErrInDoubt):
		slog.Error("logout: the sign-out was not confirmed in time", "error", err)
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSONWithCode(textSignOutInDoubt, codeSignOutInDoubt))
	default:
		slog.Error("logout: the saved sign-in could not be removed", "error", err)
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError, httpreply.ErrorJSONWithCode(textSignOutNotSaved, codeSignOutNotSaved))
	}
}
