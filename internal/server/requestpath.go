package server

import (
	"strings"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
)

// apiPathPrefix is the API subtree: every route but the "/" SPA/static mount.
const apiPathPrefix = "/api/"

// isAPIPath reports whether p is the API subtree, its bare root included.
func isAPIPath(p string) bool {
	return p == "/api" || strings.HasPrefix(p, apiPathPrefix)
}

// canonicalPaths answers in marotte's envelope: ServeMux's 307 is success to a non-following
// client (`curl -sf http://host//healthz` would read healthy unconsulted).
var canonicalPaths = httpserver.CanonicalPaths(httpreply.Refuse)
