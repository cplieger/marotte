// Package httpreply writes what marotte answers an HTTP request with: the
// named status responses, the error envelope they carry, and the request
// guards whose failure IS one of those responses.
//
// httpserver owns the headers, the status and the encode; this package owns
// marotte's error taxonomy. Every helper writes marotte's {"error": msg}
// envelope, with code and request_id where the helper takes them, so a
// handler must use these helpers rather than hand-roll the envelope.
package httpreply

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
)

// jsonKeyError is the standard JSON error response key.
const jsonKeyError = "error"

type envelope struct {
	Error     string       `json:"error"`
	Code      errcode.Code `json:"code,omitempty"`
	RequestID string       `json:"request_id,omitempty"`
}

// Refuse writes marotte's envelope {"error": msg, "code": code, "request_id": id} as an
// httpserver.ErrorResponder, the request id read from r's context and both omitted when empty.
func Refuse(w http.ResponseWriter, r *http.Request, status int, code errcode.Code, msg string) {
	httpserver.WriteJSONStatus(w, status, envelope{Error: msg, Code: code, RequestID: httpserver.RequestIDFromContext(r.Context())})
}

// codeTimeout is RouteTimeout's code, the one httpserver.RouteTimeout answers.
const codeTimeout errcode.Code = "timeout"

// RouteTimeout is httpserver.RouteTimeout answering in marotte's envelope: 503 with code
// "timeout" and msg once h has run longer than d. h keeps running with its context cancelled and
// its late answer is dropped, so h must not change state.
func RouteTimeout(h http.Handler, d time.Duration, msg string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := json.Marshal(envelope{Error: msg, Code: codeTimeout, RequestID: httpserver.RequestIDFromContext(r.Context())})
		http.TimeoutHandler(h, d, string(body)).ServeHTTP(timeoutWriter{w}, r)
	})
}

// timeoutWriter labels http.TimeoutHandler's 503, which carries no Content-Type, as JSON.
type timeoutWriter struct{ http.ResponseWriter }

func (w timeoutWriter) WriteHeader(code int) {
	if code == http.StatusServiceUnavailable && w.Header().Get("Content-Type") == "" {
		httpserver.JSONHeaders(w)
	}
	w.ResponseWriter.WriteHeader(code)
}

// AllowedHostsSetting names the setting the Host allowlist is read from, which the refusal names.
const AllowedHostsSetting = "ALLOWED_HOSTS"

// codeHostNotAllowed is the code HostPolicy refuses a Host with.
const codeHostNotAllowed errcode.Code = "host_not_allowed"

// MsgHostNotAllowed is the ALLOWED_HOSTS refusal's text, its remediation httpserver's sentence for
// that setting, so the 403 reads as every other app's.
var MsgHostNotAllowed = "host not allowed. " + httpserver.HostRefusalSpecs(AllowedHostsSetting)[codeHostNotAllowed].Remediation

// RefuseHost is the HostPolicy responder: Refuse with MsgHostNotAllowed in place of httpserver's text.
func RefuseHost(w http.ResponseWriter, r *http.Request, status int, code errcode.Code, _ string) {
	Refuse(w, r, status, code, MsgHostNotAllowed)
}

// CanonicalPaths is httpserver's canonical-path gate answering in marotte's envelope: ServeMux's 307
// is success to a non-following client (`curl -sf http://host//healthz` would read healthy unconsulted).
var CanonicalPaths = httpserver.CanonicalPaths(Refuse)

// QueryValue returns the request's one non-empty name query parameter, decoded once. A selector that
// can hold "/" or "\" rides here, since CanonicalPaths refuses either inside a path segment. A query
// that does not parse, or holds name missing, empty or twice, is answered 400 and reports false.
func QueryValue(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if vals := q[name]; err == nil && len(vals) == 1 && vals[0] != "" {
		return vals[0], true
	}
	BadRequest(w, "the query must carry exactly one non-empty "+name)
	return "", false
}

// ParseAllowedHosts builds the Host gate from ALLOWED_HOSTS' raw value. The gate is active whatever the
// value holds: it admits any IP-literal Host and localhost, neither a name a rebinding page can hold,
// and each listed name. Give its Middleware RefuseHost. It also returns the zero-based positions of the
// malformed entries it dropped.
func ParseAllowedHosts(raw string) (policy *httpserver.HostPolicy, dropped []int) {
	policy, refusals := httpserver.ParseHostSetting(AllowedHostsSetting, httpserver.SplitHostSetting(raw),
		httpserver.WithDirectHosts(true))
	return policy, refusals.Setting
}

// ErrorJSON returns the canonical error response map for JSON encoding.
// Use with httpserver.WriteJSONStatus to write error responses consistently.
func ErrorJSON(msg string) map[string]string {
	return map[string]string{jsonKeyError: msg}
}

// ErrorJSONWithCode returns an error response map with an additional
// machine-readable "code" field beside the human-readable message.
func ErrorJSONWithCode(msg, code string) map[string]string {
	return map[string]string{jsonKeyError: msg, "code": code}
}

// JSONKeyOutput is the standard JSON response key for successful
// command output. Used by git/ and server/ packages.
const JSONKeyOutput = "output"

// MIMETypeJSON is the standard MIME type for JSON content.
const MIMETypeJSON = "application/json"

const msgInternalError = "internal error"

// WriteRawJSON writes pre-marshalled JSON bytes with the standard
// Content-Type + X-Content-Type-Options headers. Use for pass-through
// of cached command replies and upstream JSON bodies (e.g. kiro-cli
// slash-command results) where json.Marshal would be a redundant
// round-trip. Write errors are best-effort (client may have hung up).
func WriteRawJSON(w http.ResponseWriter, data []byte) {
	httpserver.JSONHeaders(w)
	if _, err := w.Write(data); err != nil {
		slog.Debug("httpreply: raw json write failed", "error", err)
	}
}

// Named error responses: the bare {"error": "msg"} shape with the right status and Content-Type,
// for handlers to use instead of http.Error.

// BadRequest writes a 400 with {"error": msg}.
func BadRequest(w http.ResponseWriter, msg string) {
	httpserver.WriteJSONStatus(w, http.StatusBadRequest, envelope{Error: msg})
}

// Forbidden writes a 403 with {"error": msg}.
func Forbidden(w http.ResponseWriter, msg string) {
	httpserver.WriteJSONStatus(w, http.StatusForbidden, envelope{Error: msg})
}

// NotFound writes a 404 with {"error": msg}.
func NotFound(w http.ResponseWriter, msg string) {
	httpserver.WriteJSONStatus(w, http.StatusNotFound, envelope{Error: msg})
}

// Conflict writes a 409 with {"error": msg}.
func Conflict(w http.ResponseWriter, msg string) {
	httpserver.WriteJSONStatus(w, http.StatusConflict, envelope{Error: msg})
}

// headerAllow is the response-header name RFC 9110 §10.2.1 reserves for the
// set of methods a resource supports.
const headerAllow = "Allow"

// setAllow sets the Allow header to the methods the addressed resource supports (RFC 9110 §10.2.1):
// tokens verbatim (case-sensitive, §9.1), empty arguments dropped (§5.6.1.1), joined with ", ".
func setAllow(w http.ResponseWriter, method string, more ...string) {
	methods := make([]string, 0, 1+len(more))
	if method != "" {
		methods = append(methods, method)
	}
	for _, m := range more {
		if m != "" {
			methods = append(methods, m)
		}
	}
	if len(methods) == 0 {
		return
	}
	w.Header().Set(headerAllow, strings.Join(methods, ", "))
}

// MethodNotAllowed writes a 405 plus the Allow header RFC 9110 §15.5.6 requires. Pass exactly the
// methods the addressed resource dispatches: an over-promising Allow makes a client retry a method
// that 405s again. HEAD is not implied by GET, because these handlers compare r.Method for equality
// and HEAD also lands here.
func MethodNotAllowed(w http.ResponseWriter, method string, more ...string) {
	setAllow(w, method, more...)
	httpserver.WriteJSONStatus(w, http.StatusMethodNotAllowed, envelope{Error: "method not allowed"})
}

// InternalError writes a 500 with {"error": "internal error"} and logs
// the actual error at slog.Error for correlation. Never exposes internal
// error details to HTTP clients. One that is Away is answered as that.
func InternalError(w http.ResponseWriter, err error) {
	if WriteAway(w, "", err) {
		return
	}
	if err != nil {
		slog.Error("httpreply: internal error", "error", err)
	}
	httpserver.WriteJSONStatus(w, http.StatusInternalServerError, envelope{Error: msgInternalError})
}

// ServerError writes a 500 with a caller-specified client-visible message
// and logs the actual error at slog.Error. Use when the handler wants to
// surface a safe, specific message (e.g. "save failed") while still
// logging the raw error for debugging. One that is Away is answered as that.
func ServerError(w http.ResponseWriter, clientMsg string, err error) {
	if WriteAway(w, clientMsg, err) {
		return
	}
	if err != nil {
		slog.Error("httpreply: server error", "client_msg", clientMsg, "error", err)
	}
	httpserver.WriteJSONStatus(w, http.StatusInternalServerError, envelope{Error: clientMsg})
}

// Unavailable writes a retryable 503 with Retry-After and logs err at slog.Warn. Use for a read that failed, so the
// caller keeps what it holds rather than reading the answer as absence. One that is Away is answered as that.
func Unavailable(w http.ResponseWriter, clientMsg string, err error) {
	if WriteAway(w, clientMsg, err) {
		return
	}
	if err != nil {
		slog.Warn("httpreply: unavailable", "client_msg", clientMsg, "error", err)
	}
	w.Header().Set("Retry-After", retryAfterSeconds)
	httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, envelope{Error: clientMsg})
}

// codeEngineDown marks EngineDown's 503: no agent engine ran, so the request reached nothing.
const codeEngineDown = "engine_down"

// EngineDown writes the 503 for a request no agent engine was running to take: nothing reached kiro-cli, so the
// client may send it again once the engine is back.
func EngineDown(w http.ResponseWriter) {
	httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable,
		ErrorJSONWithCode("The agent engine is not running. Try again once it is back.", codeEngineDown))
}

// retryAfterSeconds is short: a read fault is usually a transient storage error.
const retryAfterSeconds = "1"

// RequireMethod returns true if r.Method matches method; otherwise it
// writes a 405 response — with Allow set to that single method, which is
// by construction the resource's whole permitted set — and returns false.
func RequireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		MethodNotAllowed(w, method)
		return false
	}
	return true
}

// DecodeBody caps + decodes exactly one JSON value into v via
// httpserver.DecodeJSONInto (rejecting trailing data), returning true on success.
// On any decode failure it writes marotte's bare {"error":errMsg} 400 and
// returns false.
func DecodeBody(w http.ResponseWriter, r *http.Request, v any, errMsg string) bool {
	if err := httpserver.DecodeJSONInto(w, r, v, httpserver.MaxJSONBody); err != nil {
		BadRequest(w, errMsg)
		return false
	}
	return true
}

// DecodeBodyOptional caps the body and decodes JSON into v, reporting whether the caller may
// proceed. An absent or null body proceeds with v at its zero value; an oversize body writes a 413
// and any other refused body a 400 "invalid json", since the zero value would act on a request the
// client did not send.
func DecodeBodyOptional(w http.ResponseWriter, r *http.Request, v any) bool {
	err := httpserver.DecodeJSONInto(w, r, v, httpserver.MaxJSONBody)
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	if !refuseTooLarge(w, r, err) {
		BadRequest(w, "invalid json")
	}
	return false
}
