package forges

import (
	"cmp"
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
)

var kindStatus = map[forgeapi.ErrorKind]int{
	forgeapi.KindUnauthorized: http.StatusUnauthorized,
	forgeapi.KindForbidden:    http.StatusForbidden,
	forgeapi.KindNotFound:     http.StatusNotFound,
	forgeapi.KindNotMergeable: http.StatusConflict,
	forgeapi.KindConflict:     http.StatusConflict,
	forgeapi.KindRateLimited:  http.StatusTooManyRequests,
	forgeapi.KindDeferred:     http.StatusTooManyRequests,
	forgeapi.KindTransient:    http.StatusServiceUnavailable,
	forgeapi.KindUpstream:     http.StatusBadGateway,
	forgeapi.KindMoved:        http.StatusNotFound,
	forgeapi.KindUnsupported:  http.StatusNotImplemented,
}

// localRefusals are the library's refusals of a request it never sent because
// the caller's input was wrong, which carry no kind. statusFor reads the kind
// first, so a listed code the library also raises on a forge's answer
// (strategy_not_allowed from a GitLab project that always squashes) answers
// its kind's status.
var localRefusals = map[string]bool{
	forgeapi.CodeRequestInvalid:        true,
	forgeapi.CodeRepoRefInvalid:        true,
	forgeapi.CodeRefInvalid:            true,
	forgeapi.CodeMissingSHA:            true,
	forgeapi.CodeStrategyNotAllowed:    true,
	forgeapi.CodeCursorInvalid:         true,
	forgeapi.CodeListStateInvalid:      true,
	forgeapi.CodeListOwnerInvalid:      true,
	forgeapi.CodePageBoundInvalid:      true,
	forgeapi.CodeConnectionInvalid:     true,
	forgeapi.CodeHeaderReserved:        true,
	forgeapi.CodePlaintextRefused:      true,
	forgeapi.CodePrivateAddressRefused: true,
	forgeapi.CodeAnonymousRefused:      true,
	forgeapi.CodeBudgetInvalid:         true,
}

func statusFor(e *forgeapi.Error) int {
	switch e.Code {
	// capability_unsupported arrives as KindForbidden, but it says the instance
	// cannot do this, which must not read as a permission refusal.
	case forgeapi.CodeCapabilityUnsupported, forgeapi.CodeGrantUnsupported:
		return http.StatusNotImplemented
	// family_undetected carries the last family's kind, but its remedy is a
	// corrected address, not whatever that one read failed on.
	case forgeapi.CodeFamilyUndetected:
		return http.StatusUnprocessableEntity
	}
	if status, ok := kindStatus[e.Kind]; ok {
		return status
	}
	if localRefusals[e.Code] {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

type errorEnvelope struct {
	Successor   *RepoSuccessor  `json:"successor,omitempty"`
	Capability  *capabilityWire `json:"capability,omitempty"`
	Error       string          `json:"error"`
	Code        string          `json:"code"`
	Kind        string          `json:"kind"`
	DiagID      string          `json:"diag_id,omitempty"`
	Needs       string          `json:"needs,omitempty"`
	RetryAfterS int64           `json:"retry_after_s,omitempty"`
}

// capabilityWire is the capability a refused operation needed and what
// detection read it from.
type capabilityWire struct {
	Name    string `json:"name"`
	Support string `json:"support"`
	Source  string `json:"source"`
	Detail  string `json:"detail"`
}

// The message carries upstream text, so it is sanitized and bounded before it reaches a client.
func envelopeFor(e *forgeapi.Error) errorEnvelope {
	env := errorEnvelope{
		Error:       logsafe.Field(sentenceOf(e)),
		Code:        e.Code,
		Kind:        e.Kind.String(),
		DiagID:      e.DiagID,
		Needs:       logsafe.Field(needsOf(e)),
		RetryAfterS: retryAfterSeconds(e),
		Successor:   successorOf(e.Moved),
	}
	if e.Code == forgeapi.CodeCapabilityUnsupported && e.Capability != "" {
		env.Capability = &capabilityWire{
			Name:    string(e.Capability),
			Support: forgeapi.SupportNo.String(),
			Source:  e.Evidence.Source.String(),
			Detail:  e.Evidence.Detail,
		}
	}
	return env
}

// sentenceOf is what e tells a person. Its code and kind travel beside it.
func sentenceOf(e *forgeapi.Error) string { return cmp.Or(e.Message, e.Error()) }

// needsOf names the rights the site says are missing.
func needsOf(e *forgeapi.Error) string { return strings.Join(e.Needs, ", ") }

// retryAfterSeconds is the wait e asks for in whole seconds, rounded up so a
// client never retries early.
func retryAfterSeconds(e *forgeapi.Error) int64 {
	if e.RetryAfter <= 0 {
		return 0
	}
	return int64(math.Ceil(e.RetryAfter.Seconds()))
}

// The wait also travels as Retry-After, but the client's action layer cannot read a header off a
// non-2xx, so the body carries it too.
func writeForgeAPIError(w http.ResponseWriter, e *forgeapi.Error) {
	env := envelopeFor(e)
	if env.RetryAfterS > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(env.RetryAfterS, 10))
	}
	httpserver.WriteJSONStatus(w, statusFor(e), env)
}

// writeContextError answers a context sentinel the library returned on a live
// request, reporting whether err was one. Only the request's own context says
// the client walked away, so this is reached after that check.
func writeContextError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		httpserver.WriteJSONStatus(w, http.StatusGatewayTimeout,
			httpreply.ErrorJSON("the forge did not answer in time"))
	case errors.Is(err, context.Canceled):
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable,
			httpreply.ErrorJSON("the forge request was cancelled"))
	default:
		return false
	}
	return true
}

// statusOf is a failed check's status, decided from forgeapi's Kind and Code
// alone: a dead token is reconnect, the forge refusing the account is refused,
// and every other answer (an outage, a rate limit, a TLS or address-policy
// refusal, anything forgeapi cannot classify) is retrying. at is the check's
// end, which a Retry-After counts from.
func statusOf(err error, at time.Time) status {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		return status{kind: statusRetrying, checkedAt: at, fault: &fault{message: err.Error()}}
	}
	f := &fault{message: sentenceOf(fe), code: fe.Code, kind: fe.Kind.String(), needs: needsOf(fe)}
	if fe.RetryAfter > 0 {
		f.retryAt = at.Add(fe.RetryAfter)
	}
	s := status{kind: statusRetrying, checkedAt: at, fault: f}
	switch {
	case fe.Kind == forgeapi.KindUnauthorized, fe.Code == forgeapi.CodeReconnectRequired:
		s.kind = statusReconnect
	case fe.Kind == forgeapi.KindForbidden, fe.Kind == forgeapi.KindNotFound:
		s.kind = statusRefused
	}
	return s
}
