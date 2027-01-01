// Package rpcerr turns a JSON-RPC error from kiro-cli into text a person can read.
//
// It is shared by internal/command, internal/agent and internal/workflow, none of which
// owns the rule. It imports no other marotte package: the one shape it needs is reached
// through detailer, so errors.AsType finds it at any wrapping depth.
package rpcerr

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cplieger/go/core/textsafe"
)

// maxTextBytes bounds one error string on its way to a user surface: Details' last
// fallback returns the raw `error.data`, which is unbounded on a Zod failure.
const maxTextBytes = 2048

// detailer is satisfied by an error carrying KAS's `error.data`; an interface rather than
// *RPCError so a wrapped error is found at any depth. It embeds error because
// errors.AsType's type parameter is constrained to error.
type detailer interface {
	error
	ErrorData() json.RawMessage
}

// A future widening of detailer past error fails here.
var _ error = detailer(nil)

// Details extracts the text KAS put in `error.data`, or "" when there is none. Callers
// want Text; Details stays exported for workflow.Classify, which wants the data half only.
func Details(err error) string {
	d, ok := errors.AsType[detailer](err)
	if !ok {
		return ""
	}
	raw := d.ErrorData()
	if len(raw) == 0 || slices.Contains(saysNothing, string(raw)) {
		return ""
	}
	// A typed KAS error's data is a machine envelope; its prose is in message.
	if _, ok := mappedOf(raw); ok {
		return ""
	}
	var obj struct {
		Details string `json:"details"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Details != "" {
		return obj.Details
	}
	// The other shape: a Zod issue array. Only Message is decoded.
	var issues []struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &issues) == nil && len(issues) > 0 {
		msgs := make([]string, 0, len(issues))
		for _, is := range issues {
			if is.Message != "" {
				msgs = append(msgs, is.Message)
			}
		}
		if len(msgs) > 0 {
			return strings.Join(msgs, "; ")
		}
	}
	// Neither shape parsed: the raw JSON beats an empty string. maxTextBytes exists for this.
	return string(raw)
}

// Text is the one function a user-facing surface should call on an ACP error: the most
// specific text it carries (`error.data`, else `error.message`), sanitized single-line
// and capped on a rune boundary at maxTextBytes.
func Text(err error) string {
	return sanitize(rawText(err), maxTextBytes)
}

// TextWithout is Text with every occurrence of each secret the request carried redacted, raw and JSON-escaped (the
// form Details' raw `error.data` fallback carries), for a method whose refusal could echo its input.
func TextWithout(err error, secrets ...string) string {
	return StringWithout(rawText(err), secrets...)
}

// StringWithout is text sanitized single-line, with every occurrence of each secret redacted, raw and JSON-escaped,
// and capped as Text caps.
func StringWithout(text string, secrets ...string) string {
	needles := slices.Clone(secrets)
	for _, s := range secrets {
		if esc := jsonEscaped(s); esc != s {
			needles = append(needles, esc)
			// Go always escapes U+2028 and U+2029; another encoder may leave them literal.
			if lit := jsonEscapedLineSepsLiteral(s); lit != esc {
				needles = append(needles, lit)
			}
		}
	}
	out, _ := textsafe.SanitizeSingleLineCapped(text, maxTextBytes, "...", needles...)
	return out
}

// jsonEscapedLineSepsLiteral is jsonEscaped(s) with U+2028 and U+2029 left raw. It escapes the pieces between them,
// because rewriting `\u2028` in jsonEscaped(s) would also rewrite the tail of a secret's own text `\u2028` (escaped
// `\\u2028`).
func jsonEscapedLineSepsLiteral(s string) string {
	var b strings.Builder
	start := 0
	for i, r := range s {
		if r == '\u2028' || r == '\u2029' {
			b.WriteString(jsonEscaped(s[start:i]))
			b.WriteRune(r)
			start = i + utf8.RuneLen(r)
		}
	}
	b.WriteString(jsonEscaped(s[start:]))
	return b.String()
}

// jsonEscaped is s as it appears between the quotes of a JSON string.
func jsonEscaped(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes; invalid UTF-8 becomes U+FFFD
	quoted := strings.TrimSuffix(b.String(), "\n")
	return quoted[1 : len(quoted)-1]
}

// saysNothing is the data KAS sends with an error it has no words for.
var saysNothing = []string{`{}`, `[]`, `null`, `""`, `{"details":""}`}

func rawText(err error) string {
	if err == nil {
		return ""
	}
	text := Details(err)
	if text == "" {
		text = err.Error()
		if d, ok := errors.AsType[detailer](err); ok {
			if _, mapped := mappedOf(d.ErrorData()); mapped || slices.Contains(saysNothing, string(d.ErrorData())) {
				text = d.Error()
			}
		}
	}
	if before, bare := strings.CutSuffix(text, "Internal error"); bare {
		return before + "kiro-cli reported an internal error and gave no reason."
	}
	return text
}

// Mapped is KAS's typed-error envelope, `error.data` = {errorType,
// retryErrorType, requestId}. It is independent of the JSON-RPC code, and its
// prose is always in `error.message`.
type Mapped struct {
	ErrorType      string `json:"errorType"`
	RetryErrorType string `json:"retryErrorType"`
	RequestID      string `json:"requestId"`
}

// The KAS class names and retry types marotte keys a remedy on.
const (
	clientThrottleError            = "ClientThrottleError"
	modelThrottleError             = "ModelThrottleError"
	serviceThrottleError           = "ServiceThrottleError"
	RetryThrottling                = "THROTTLING"
	retryTransient                 = "TRANSIENT"
	gatewayError                   = "GatewayError"
	contextWindowExceededError     = "ContextWindowExceededError"
	genericValidationError         = "GenericValidationError"
	bedrockValidationError         = "BedrockValidationError"
	modelRegistryUnavailableError  = "ModelRegistryUnavailableError"
	mappedProseCap                 = 1024
	mappedRequestIDCap             = 128
	contextLimitSentence           = "This chat reached the model's context limit. Compact the context, then send the prompt again."
	requestSizeSentence            = "This chat is larger than the model service accepts in one request, usually because of earlier images. Compact the context, then send the prompt again."
	malformedRequestSentence       = "The model service refused this chat's request (Improperly formed request). Sending it again fails the same way, and so does compacting, which sends the same conversation to be summarized. Start a new chat with /clear."
	modelRegistryUnavailableRemedy = " Sign in to Kiro from the account menu, then send the prompt again."
	throttledRemedy                = " kiro-cli already retried. Wait before sending again."
	mappedFallbackProse            = "the model backend refused the request"
	overageLimitReachedError       = "OverageLimitReachedError"
	usageLimitReachedError         = "UsageLimitReachedError"
	promptBlockedSentence          = "A UserPromptSubmit hook in this workspace blocked this prompt. Its output is on the Hook fired card; change the prompt or the hook, then send again."
)

// The classes of a session-addressed _kiro/mcp/* refusal.
const (
	// McpServerNotDeclaredError: the addressed session's agent does not bind the named MCP server.
	McpServerNotDeclaredError = "McpServerNotDeclaredError"
	// McpServerNotConnectedError: the session binds the server but holds no connected instance of it.
	McpServerNotConnectedError = "McpServerNotConnectedError"
)

// userPromptBlockedError is KAS's refusal of a prompt a UserPromptSubmit hook blocked, before any model call;
// the hook's own output arrives on its hook_update frames, not in this error.
const userPromptBlockedError = "UserPromptBlockedError"

// The organization gateway's turn classes whose remedy is entering a key; its other classes' sentences are their
// own remedy.
const (
	gatewayKeyMissingError  = "GatewayKeyMissingError"
	gatewayKeyRejectedError = "GatewayKeyRejectedError"
)

// GatewayKeyClass reports whether name is a turn refused for a missing or rejected organization gateway key.
func GatewayKeyClass(name string) bool {
	return name == gatewayKeyMissingError || GatewayKeyRejected(name)
}

// GatewayKeyRejected reports whether name is the gateway's refusal of the stored key.
func GatewayKeyRejected(name string) bool {
	return name == gatewayKeyRejectedError
}

// knownClasses are KAS error class names worth showing a reader: the classes
// marotte keys a remedy on, every model-call class (kascap's
// TestModelCallClassesAreKnown), every gateway class (TestGatewayClassesAreKnown), and the ones measured on real
// session logs. Any
// other errorType is an unmapped error whose class name the bundle minified.
var knownClasses = map[string]struct{}{
	contextWindowExceededError:          {},
	modelRegistryUnavailableError:       {},
	"ModelRegistryUnauthenticatedError": {},
	"ModelRegistryAccessDeniedError":    {},
	clientThrottleError:                 {},
	modelThrottleError:                  {},
	serviceThrottleError:                {},
	overageLimitReachedError:            {},
	"InternalServerException":           {},
	"ServerConnectionResetError":        {},
	"ConnectionResetError":              {},
	"StreamIdleTimeoutError":            {},
	"ModelRefreshTimeoutError":          {},
	genericValidationError:              {},
	bedrockValidationError:              {},
	"InvalidModelError":                 {},
	"TokenInvalidError":                 {},
	"TokenExpiredError":                 {},
	"CredentialAbsentError":             {},
	"AuthRefreshFailedError":            {},
	"SignInRequiredError":               {},
	"AccessDeniedError":                 {},
	"AbortedError":                      {},
	"AccountNotSupportedError":          {},
	"ClientNetworkError":                {},
	"DocumentValidationError":           {},
	"ImageValidationError":              {},
	"InternalServerError":               {},
	"InvalidToolFormatError":            {},
	"NetworkUnreachableError":           {},
	"NewUserAccessPausedError":          {},
	"NoResponseError":                   {},
	"OutputParseError":                  {},
	"ProxyAuthenticationRequiredError":  {},
	"SeatUnavailableError":              {},
	"StreamLineTooLongError":            {},
	"TemporarilySuspendedError":         {},
	"TlsCertificateError":               {},
	"TlsProtocolError":                  {},
	"UnsupportedClientVersionError":     {},
	"UnsupportedMessageTypeError":       {},
	usageLimitReachedError:              {},
	"SessionHeldElsewhereError":         {},
	"SubagentSessionAgentNotFoundError": {},
	userPromptBlockedError:              {},
	gatewayKeyMissingError:              {},
	gatewayKeyRejectedError:             {},
	"GatewayKeySwitchedError":           {},
	"GatewayConfigurationError":         {},
	"GatewayKeyFileUnreadableError":     {},
	"GatewayKeyFileUnwritableError":     {},
	gatewayError:                        {},
	"GatewayAttestationError":           {},
	"GatewayAttestationNoIdentityError": {},
	"GatewayNoReplyError":               {},
}

// transientClasses are the model-call classes KAS's step error classifier retries or pauses as transient (a
// throttle, a stalled stream, a network or service fault), not the ones it fails a step on (acp-server.js
// classifyStepError; kascap's TestTransientClassesMatchBundle).
var transientClasses = map[string]struct{}{
	clientThrottleError:                {},
	modelThrottleError:                 {},
	serviceThrottleError:               {},
	"StreamIdleTimeoutError":           {},
	"StreamLineTooLongError":           {},
	"InternalServerError":              {},
	"InternalServerException":          {},
	"NetworkUnreachableError":          {},
	"ProxyAuthenticationRequiredError": {},
	"TlsProtocolError":                 {},
	"ServerConnectionResetError":       {},
	"ConnectionResetError":             {},
	"ClientNetworkError":               {},
	"GatewayNoReplyError":              {},
}

// Transient reports whether the envelope names a model error that a retry of the same request can clear.
// A GatewayError is graded by its retry type alone, as KAS's step classifier does from kiro-cli 3.9.0:
// a 5xx reply is transient, a 429 a throttle.
func (m Mapped) Transient() bool {
	_, ok := transientClasses[m.ErrorType]
	return ok || m.RetryErrorType == RetryThrottling || (m.ErrorType == gatewayError && m.RetryErrorType == retryTransient)
}

// Throttle reports whether the envelope names the account's model rate limit.
func (m Mapped) Throttle() bool {
	switch m.ErrorType {
	case clientThrottleError, modelThrottleError, serviceThrottleError:
		return true
	}
	return m.RetryErrorType == RetryThrottling
}

// AccountLimit reports whether a model error says the account's usage limit is reached, which no retry clears soon, and
// whether it is the limit for overages.
func AccountLimit(errorType string) (reached, overage bool) {
	overage = errorType == overageLimitReachedError
	return overage || errorType == usageLimitReachedError, overage
}

// authErrorNames are the backend's own names for a request refused because
// the credential was not usable; kascap.TestAuthClassesMatchBundle pins them
// to the pinned bundle's auth classes.
//
// ModelRegistryAccessDeniedError is deliberately absent: upstream tells
// that user the account lacks model access, which no sign-in fixes.
var authErrorNames = []string{
	"TokenInvalidError",
	"TokenExpiredError",
	"CredentialAbsentError",
	"AuthRefreshFailedError",
	"SignInRequiredError",
	"ModelRegistryUnauthenticatedError",
	"AccessDeniedError",
	"MISSING_TOKEN",
	"MALFORMED_TOKEN",
	"INVALID_AUTH",
	"INVALID_SSO_AUTH",
	"INVALID_IDC_AUTH",
}

// AuthClass reports whether name is a KAS class or token code for a refused credential.
func AuthClass(name string) bool {
	return slices.Contains(authErrorNames, name)
}

// NamesAuthClass reports whether text contains the name of a KAS class or token code for a refused credential.
func NamesAuthClass(text string) bool {
	return slices.ContainsFunc(authErrorNames, func(name string) bool { return strings.Contains(text, name) })
}

// KnownClass reports whether name is a KAS error class a reader can be shown.
func KnownClass(name string) bool {
	_, ok := knownClasses[name]
	return ok
}

// MappedOf finds the typed-error envelope at any wrapping depth. ok is false for
// an error with no data, or whose data is not an object naming a class.
func MappedOf(err error) (Mapped, bool) {
	d, ok := errors.AsType[detailer](err)
	if !ok {
		return Mapped{}, false
	}
	return mappedOf(d.ErrorData())
}

// PromptBlocked reports whether err is KAS's UserPromptBlockedError at any wrapping depth.
func PromptBlocked(err error) bool {
	m, ok := MappedOf(err)
	return ok && m.ErrorType == userPromptBlockedError
}

func mappedOf(raw json.RawMessage) (Mapped, bool) {
	if len(raw) == 0 {
		return Mapped{}, false
	}
	var m Mapped
	if json.Unmarshal(raw, &m) != nil || (m.ErrorType == "" && m.RetryErrorType == "") {
		return Mapped{}, false
	}
	return m, true
}

// requestSizeRe is the model service's refusal of a request over its byte cap, which KAS
// types GenericValidationError (no reason, not on its own overflow list). Anchored, so a
// message that only quotes the phrase further in is not taken for it.
var requestSizeRe = regexp.MustCompile(`(?i)^Request exceeds the maximum allowed size\b`)

// malformedRequestRe is the model service's refusal of a request body it cannot parse, which KAS types
// GenericValidationError when a ValidationException carries no reason and BedrockValidationError for
// REQUEST_BODY_INVALID. Anchored as requestSizeRe is.
var malformedRequestRe = regexp.MustCompile(`(?i)^Improperly formed request\b`)

// kasRequestIDRe is the request id KAS's withRequestId appends to a model-call message.
var kasRequestIDRe = regexp.MustCompile(`\(Request ID: ([^()\s]+)\)\s*$`)

// Account is what a typed KAS error says on a turn card, and whether it is a context
// overflow (the Compact remedy): KAS's message plus marotte's remedy for its class,
// keyed on exact class names only, so a minified errorType gets the message alone.
// The request id is named once, last: KAS's own "(Request ID: …)" tail is lifted off the
// message, so a live failure and its replay read the same. Each half has its own budget,
// so a long message cannot cut off the remedy or the request id.
func Account(m Mapped, message string) (text string, contextLimit bool) {
	id := requestIDOf(m, message)
	switch {
	case m.ErrorType == contextWindowExceededError:
		// KAS's own sentence names a setting the reader cannot reach.
		return withRequestID(contextLimitSentence, id), true
	case m.ErrorType == genericValidationError && requestSizeRe.MatchString(strings.TrimSpace(message)):
		return withRequestID(requestSizeSentence, id), true
	case (m.ErrorType == genericValidationError || m.ErrorType == bedrockValidationError) && malformedRequestRe.MatchString(strings.TrimSpace(message)):
		return withRequestID(malformedRequestSentence, id), false
	case m.ErrorType == userPromptBlockedError:
		// KAS's sentence points at hook output without saying where marotte shows it.
		return withRequestID(promptBlockedSentence, id), false
	}
	msg := strings.TrimSpace(sanitize(kasRequestIDRe.ReplaceAllString(message, ""), mappedProseCap))
	if msg == "" {
		msg = strings.TrimSpace(sanitize(m.ErrorType, mappedProseCap))
		if msg == "" {
			msg = mappedFallbackProse
		}
	}
	switch {
	case m.ErrorType == modelRegistryUnavailableError:
		msg += modelRegistryUnavailableRemedy
	case m.RetryErrorType == RetryThrottling:
		msg += throttledRemedy
	}
	return withRequestID(msg, id), false
}

// requestIDOf is the envelope's request id, else the one KAS wrote into the message (a
// display_error carries no requestId of its own).
func requestIDOf(m Mapped, message string) string {
	if m.RequestID != "" {
		return m.RequestID
	}
	if sub := kasRequestIDRe.FindStringSubmatch(message); sub != nil {
		return sub[1]
	}
	return ""
}

func withRequestID(msg, id string) string {
	if id = strings.TrimSpace(sanitize(id, mappedRequestIDCap)); id != "" {
		msg += " (request " + id + ")"
	}
	return msg
}

// sanitize is Text's treatment without the compose: one upstream string made safe for a
// user surface and bounded to maxBytes (a parameter so a caller can leave room for a remedy).
func sanitize(s string, maxBytes int) string {
	if s == "" {
		return ""
	}
	// Capped, not Bounded: Bounded puts the marker OUTSIDE the cap (n+3 bytes).
	capped, _ := textsafe.SanitizeSingleLineCapped(s, maxBytes, "...")
	return capped
}
