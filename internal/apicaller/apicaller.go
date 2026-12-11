// Package apicaller tells a request from marotte's own page apart from one another program sent.
package apicaller

import (
	"context"
	"net/http"
)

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

type programKey struct{}

// Context is r's context recording Is(r), for an owner that sees only the context.
func Context(r *http.Request) context.Context {
	return context.WithValue(r.Context(), programKey{}, Is(r))
}

// ProgramIn reports whether ctx is a program's request as Context recorded it; a context Context never marked is
// in-process work, not a program's.
func ProgramIn(ctx context.Context) bool {
	program, _ := ctx.Value(programKey{}).(bool)
	return program
}

// RefusalError is an owner-only refusal of a program's request, worded for the program's author. An HTTP handler answers
// it as 403 with ReasonOwnerOnly.
type RefusalError struct{ Msg string }

func (r RefusalError) Error() string { return r.Msg }
