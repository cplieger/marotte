package server

import (
	"net/http"

	"github.com/cplieger/marotte/internal/httpreply"
)

// fetchMetadataGate refuses any /api request a browser marks as cross-site or same-site
// (https://web.dev/articles/fetch-metadata), which keeps a sandboxed preview frame's opaque
// origin away from side-effecting GETs and the shell WebSocket. An absent header passes.
func fetchMetadataGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAPIPath(r.URL.Path) {
			switch r.Header.Get("Sec-Fetch-Site") {
			case "cross-site", "same-site":
				logOriginRefusal(r, "fetch-metadata", "cross-site API request")
				httpreply.Forbidden(w, "cross-site requests to the API are refused")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
