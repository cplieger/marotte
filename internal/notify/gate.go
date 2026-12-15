// Package notify serves POST /api/sessions/{session}/notify, the door an outside service uses to
// wake a chat: it places the message on the chat's run order and answers once it is accepted.
package notify

import (
	"errors"
	"net/http"
	"strings"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/httpreply"
)

// TokenEnv names the bearer token the route admits; envx also reads it from TokenEnv+"_FILE".
const TokenEnv = "MAROTTE_NOTIFY_TOKEN"

// A configured token is a generated secret sent in an Authorization header, so it must be an
// RFC 6750 b64token, long enough not to be guessed and short enough for one header line.
const (
	minTokenBytes = 32
	maxTokenBytes = 512
)

const (
	routePrefix = "/api/sessions/"
	routeSuffix = "/notify"
)

// Gate decides who may call the notify route. Its zero value is the door off: every request
// answers 401 naming TokenEnv.
type Gate struct {
	token httpserver.StaticTokenVerifier
	on    bool
}

// ParseToken builds the Gate for a configured token, keeping only its digest. A malformed token
// is an error naming TokenEnv, never echoing the value.
func ParseToken(value string) (Gate, error) {
	if len(value) < minTokenBytes || len(value) > maxTokenBytes || !isB64Token(value) {
		return Gate{}, errors.New(TokenEnv + " is malformed: want 32 to 512 characters of A-Z a-z 0-9 - . _ ~ + / with optional trailing =")
	}
	return Gate{token: httpserver.NewStaticTokenVerifier(value), on: true}, nil
}

// On reports whether a token is configured.
func (g Gate) On() bool { return g.on }

// authorize is the route's one credential check: it reports whether r may call the notify verb,
// and on false has written the 401. Every other credential is refused here; this method and
// Carries, which the server's token confinement calls, are the whole change when the route moves
// to a scoped key.
func (g Gate) authorize(w http.ResponseWriter, r *http.Request) bool {
	if !g.on {
		w.Header().Set("WWW-Authenticate", "Bearer") // RFC 9110 section 15.5.2: every 401 carries it.
		httpserver.WriteJSONStatus(w, http.StatusUnauthorized,
			httpreply.ErrorJSON("notify is off: set "+TokenEnv+" (or "+TokenEnv+"_FILE) to enable it"))
		return false
	}
	if !g.Carries(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		httpserver.WriteJSONStatus(w, http.StatusUnauthorized, httpreply.ErrorJSON("missing or wrong bearer token"))
		return false
	}
	return true
}

// Carries reports whether r presents the configured token. The server refuses such a request on
// every route but this one, so the token opens nothing else.
func (g Gate) Carries(r *http.Request) bool {
	if !g.on {
		return false
	}
	scheme, presented, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || presented == "" {
		return false
	}
	return g.token.Verify(presented)
}

// IsRoute reports whether path is the notify route's shape with a valid session segment. The
// server lifts the Host allowlist on this shape, so a dot segment or separator never matches.
func IsRoute(path string) bool {
	rest, ok := strings.CutPrefix(path, routePrefix)
	if !ok {
		return false
	}
	session, ok := strings.CutSuffix(rest, routeSuffix)
	if _, err := kirocli.ParseSessionID(session); err != nil {
		return false
	}
	return ok
}

// isB64Token reports whether s matches RFC 6750 section 2.1's b64token.
func isB64Token(s string) bool {
	body := strings.TrimRight(s, "=")
	if body == "" {
		return false
	}
	for i := range len(body) {
		c := body[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-', c == '.', c == '_', c == '~', c == '+', c == '/':
		default:
			return false
		}
	}
	return true
}
