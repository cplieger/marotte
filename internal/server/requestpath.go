package server

import "strings"

// apiPathPrefix is the API subtree: every route but the "/" SPA/static mount.
const apiPathPrefix = "/api/"

// isAPIPath reports whether p is the API subtree, its bare root included.
func isAPIPath(p string) bool {
	return p == "/api" || strings.HasPrefix(p, apiPathPrefix)
}
