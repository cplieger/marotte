// Package apicaller tells a request from marotte's own page apart from one another program sent.
package apicaller

import "net/http"

// ReasonOwnerOnly is the error envelope's reason when a program sends a request only marotte's page may send: a
// person's approval or a guardrail change.
const ReasonOwnerOnly = "owner_only"

// Is reports whether r came from a program other than a browser page. A browser sends Sec-Fetch-Site only to a
// potentially trustworthy URL (https://www.w3.org/TR/fetch-metadata/), so a plain-HTTP LAN origin gets none, but it
// sends Origin on every non-GET fetch (https://fetch.spec.whatwg.org/#origin-header), and curl sends neither. It
// attributes a request and gates the owner-only ones under the accident model (marotte/settings-decisions.md): a
// program that forges either header gets through, which that model accepts.
func Is(r *http.Request) bool {
	return r.Header.Get("Sec-Fetch-Site") == "" && r.Header.Get("Origin") == ""
}
