package server

import (
	"net/http"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
)

// WithConditions sets what is wrong with marotte itself, for GET /api/conditions, and the checks of /healthz on it and on
// marotte's own jobs.
func WithConditions(now func() []health.Condition, checks []health.Check) Option {
	return func(s *Server) { s.conditions, s.standing = now, checks }
}

// WithSetupUnavailable sets what says that the database of what was set up is not open.
func WithSetupUnavailable(unavailable func() bool) Option {
	return func(s *Server) { s.setupUnavailable = unavailable }
}

// handleConditions serves GET /api/conditions: what is wrong with marotte itself now.
func (s *Server) handleConditions(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodGet) {
		return
	}
	httpserver.WriteJSON(w, marotte.ConditionsOf(s.conditions()))
}
