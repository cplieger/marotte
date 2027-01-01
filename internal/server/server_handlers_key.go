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
		if httpreply.WriteAway(w, "what is saved encrypted could not be counted", err) {
			return
		}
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

// handleStartFresh serves POST /api/store/start-fresh: a person says that marotte begins with nothing in the place of the
// data that is gone. marotte starts again after it.
func (s *Server) handleStartFresh(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	if refuseProgram(w, r, "whether marotte begins with nothing is chosen on marotte's page; a program cannot choose it") {
		return
	}
	switch err := s.startFresh(r.Context()); {
	case errors.Is(err, store.ErrNotLost):
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON("marotte has its data, so there is nothing to choose"))
	case errors.Is(err, store.ErrBack):
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON("the data may be back in its place, so nothing was changed; restart marotte to go on with it"))
	case err != nil:
		httpreply.ServerError(w, "marotte could not begin afresh; the server log says why", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
