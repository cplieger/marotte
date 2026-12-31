package server

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/store"
)

// handleKeyFile serves GET /api/key-file: whether the key file fits what is saved, and what a new one costs.
func (s *Server) handleKeyFile(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodGet) {
		return
	}
	state, err := s.keyFile.State(r.Context())
	if err != nil {
		slog.Error("what is sealed with the key file could not be counted", "error", err)
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSON("what is saved encrypted could not be counted; the server log says why"))
		return
	}
	httpserver.WriteJSON(w, state)
}

// handleNewKey serves POST /api/key-file/new: a person says that the key file of before is lost.
func (s *Server) handleNewKey(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	if refuseProgram(w, r, "a new key file is made from marotte's page; a program cannot make one") {
		return
	}
	switch err := s.keyFile.BeginAnew(r.Context()); {
	case errors.Is(err, store.ErrKeyFits):
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON(err.Error()))
	case err != nil:
		slog.Error("no new key file was made", "error", err)
		httpserver.WriteJSONStatus(w, http.StatusInternalServerError, httpreply.ErrorJSON(err.Error()))
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
