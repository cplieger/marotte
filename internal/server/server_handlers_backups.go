package server

import (
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
)

// handleChatBackups serves GET /api/backups: which backups of the chats there are, and what is wrong.
func (s *Server) handleChatBackups(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodGet) {
		return
	}
	httpserver.WriteJSON(w, s.chatBackups(r.Context()))
}
