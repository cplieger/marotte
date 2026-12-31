package rpcerr

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// rpcErr builds the error shape a KAS failure arrives as.
func rpcErr(message, data string) error {
	e := &marotte.RPCError{Code: -32603, Message: message}
	if data != "" {
		e.Data = json.RawMessage(data)
	}
	return e
}

// TestDetails pins that `error.data` is read at all: a -32603 puts its cause there and sets
// message to the literal "Internal error".
func TestDetails(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"an error carrying no data", rpcErr("boom", ""), ""},
		{"a non-RPC error", errors.New("boom"), ""},
		{"the details shape", rpcErr("Internal error", `{"details":"the real cause"}`), "the real cause"},
		{
			// A Zod issue array: its messages are what a caller wants.
			"a Zod issue array",
			rpcErr("Internal error", `[{"message":"workspacePaths is required","path":["workspacePaths"]},{"message":"inputs must be an object","path":["inputs"]}]`),
			"workspacePaths is required; inputs must be an object",
		},
		{
			"an unrecognised shape falls back to the raw JSON",
			rpcErr("Internal error", `{"weird":true}`),
			`{"weird":true}`,
		},
		{"an empty details string", rpcErr("Internal error", `{"details":""}`), ""},
		{"an empty object", rpcErr("Internal error", `{}`), ""},
		{"an empty array", rpcErr("Internal error", `[]`), ""},
		{"null", rpcErr("Internal error", `null`), ""},
		{
			// A Zod array with no message text: the raw JSON still beats "".
			"a Zod issue array with no messages falls back to the raw JSON",
			rpcErr("Internal error", `[{"path":["workspacePaths"]},{"message":""}]`),
			`[{"path":["workspacePaths"]},{"message":""}]`,
		},
		{"a typed-error envelope carries no text", rpcErr("Your network proxy refused the connection.", `{"errorType":"ProxyAuthenticationRequiredError","retryErrorType":"TRANSIENT","requestId":"r"}`), ""},
		{"an envelope with extra members carries no text", rpcErr("m", `{"errorType":"SessionOwnsLiveWorkflowsError","sessionId":"s","workflowIds":["w"]}`), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := Details(c.err); got != c.want {
				t.Errorf("Details() = %q, want %q", got, c.want)
			}
		})
	}
}

// TestText pins the composition: data wins when present, and the error string is the
// fallback rather than an empty result.
func TestText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil is empty rather than a literal", nil, ""},
		{
			"data wins over a boilerplate message",
			rpcErr("Internal error", `{"details":"The monthly usage limit has been reached"}`),
			"The monthly usage limit has been reached",
		},
		{
			// The case where Details alone answers "".
			"a message-only error falls back to the message",
			rpcErr("workspacePaths is not iterable", ""),
			"workspacePaths is not iterable",
		},
		{"an ordinary Go error passes through", errors.New("boom"), "boom"},
		{
			"an internal error without a word gets a sentence",
			fmt.Errorf("prompt: %w", rpcErr("Internal error", `{}`)),
			"kiro-cli reported an internal error and gave no reason.",
		},
		{
			"one without data keeps what stands before it",
			fmt.Errorf("load the session: %w", rpcErr("Internal error", "")),
			"load the session: kiro-cli reported an internal error and gave no reason.",
		},
		{"an empty object leaves the message", rpcErr("Session is busy", `{}`), "Session is busy"},
		{
			"a typed error renders its message, not the envelope",
			fmt.Errorf("ACP error -32000: %w", rpcErr("Your network proxy refused the connection.", `{"errorType":"ProxyAuthenticationRequiredError","retryErrorType":"TRANSIENT","requestId":"r"}`)),
			"Your network proxy refused the connection.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := Text(c.err); got != c.want {
				t.Errorf("Text() = %q, want %q", got, c.want)
			}
		})
	}
}

// TestTextBoundsAndSanitizes pins the cap (covering Details' unbounded raw-JSON fallback)
// and the control-character stripping of provider text.
func TestTextBoundsAndSanitizes(t *testing.T) {
	t.Parallel()

	huge := strings.Repeat("x", maxTextBytes*3)
	got := Text(rpcErr("Internal error", `{"details":"`+huge+`"}`))
	if len(got) > maxTextBytes {
		t.Errorf("Text() returned %d bytes, want <= %d", len(got), maxTextBytes)
	}

	// A newline would forge a second log record and U+202E reorders a line; neither survives.
	dirty := rpcErr("Internal error", `{"details":"first\nSECOND\u202ereordered"}`)
	got = Text(dirty)
	if strings.ContainsAny(got, "\n\r") {
		t.Errorf("Text() = %q, want no newline or carriage return", got)
	}
	if strings.Contains(got, "\u202e") {
		t.Errorf("Text() = %q, want the Bidi override removed", got)
	}
	if !strings.Contains(got, "first") || !strings.Contains(got, "SECOND") {
		t.Errorf("Text() = %q, want the real words preserved", got)
	}
}

// FuzzDetails pins that unwrapping an arbitrary `error.data` cannot panic and
// never invents content. Data is untrusted input from another process, and this
// is the only function that interprets it.
func FuzzDetails(f *testing.F) {
	f.Add(`{"details":"x"}`)
	f.Add(`[{"message":"a"}]`)
	f.Add(`[]`)
	f.Add(`null`)
	f.Add(`"a string"`)
	f.Add(`{`)
	f.Add(``)
	f.Add(`{"details":123}`)
	f.Fuzz(func(t *testing.T, data string) {
		got := Details(rpcErr("Internal error", data))
		if data == "" && got != "" {
			t.Fatalf("Details() = %q for absent data, want \"\"", got)
		}
		if len(got) > len(data)+2*len(data) {
			t.Fatalf("Details() grew %d bytes of data into %d", len(data), len(got))
		}
	})
}

// FuzzText pins the bound on the value that reaches a user surface; Text owns the cap.
func FuzzText(f *testing.F) {
	f.Add(`{"details":"x"}`, "Internal error")
	f.Add(`[{"message":"a"}]`, "Internal error")
	f.Add(``, "workspacePaths is not iterable")
	f.Add(`{"details":"\u202e\n\u0000"}`, "Internal error")
	f.Fuzz(func(t *testing.T, data, message string) {
		got := Text(rpcErr(message, data))
		if len(got) > maxTextBytes {
			t.Fatalf("Text() = %d bytes, want <= %d", len(got), maxTextBytes)
		}
		if strings.ContainsAny(got, "\n\r") {
			t.Fatalf("Text() = %q, want no line break", got)
		}
	})
}

// A refusal whose `error.data` matches no known shape reaches the reader as raw JSON, where a secret holding a quote, a
// backslash or a control character is escaped; neither spelling survives.
func TestTextWithout_RedactsTheEscapedSecretInRawData(t *testing.T) {
	t.Parallel()
	secret := "pa\"ss\\wo\trd"
	err := rpcErr("Internal error", `{"input":{"clientSecret":"pa\"ss\\wo\trd"},"reason":"refused"}`)
	got := TextWithout(err, secret)
	if strings.Contains(got, `pa\"ss\\wo\trd`) || strings.Contains(got, secret) {
		t.Errorf("TextWithout = %q, still carries the secret", got)
	}
	if !strings.Contains(got, "refused") {
		t.Errorf("TextWithout = %q, want the raw data's other fields kept", got)
	}
}

// An encoder other than Go's (Node's JSON.stringify) may leave U+2028 and U+2029 literal while escaping the quote or
// backslash beside them. The last case's secret also holds the six-character text `\u2028`, which Go escapes to
// `\\u2028`.
func TestTextWithout_RedactsAnEscapedSecretWithALiteralLineSeparator(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, secret, data string }{
		{"U+2028 beside a quote", "pa\"ss\u2028word", "{\"input\":{\"clientSecret\":\"pa\\\"ss\u2028word\"},\"reason\":\"refused\"}"},
		{"U+2029 beside a quote", "pa\"ss\u2029word", "{\"input\":{\"clientSecret\":\"pa\\\"ss\u2029word\"},\"reason\":\"refused\"}"},
		{"both and a control character", "a\u2028b\"c\u0001\u2029word", "{\"k\":\"a\u2028b\\\"c\\u0001\u2029word\",\"reason\":\"refused\"}"},
		{"the text \\u2028 and a raw U+2028", "x\\u2028y\u2028word", "{\"k\":\"x\\\\u2028y\u2028word\",\"reason\":\"refused\"}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := TextWithout(rpcErr("Internal error", tc.data), tc.secret)
			if strings.Contains(got, "word") {
				t.Errorf("TextWithout = %q, still carries the secret", got)
			}
			if !strings.Contains(got, "refused") {
				t.Errorf("TextWithout = %q, want the raw data's other fields kept", got)
			}
		})
	}
}

func TestMappedOf(t *testing.T) {
	t.Parallel()
	env := `{"errorType":"ProxyAuthenticationRequiredError","retryErrorType":"TRANSIENT","requestId":"req-407"}`
	want := Mapped{ErrorType: "ProxyAuthenticationRequiredError", RetryErrorType: "TRANSIENT", RequestID: "req-407"}
	if got, ok := MappedOf(fmt.Errorf("a: %w", fmt.Errorf("b: %w", rpcErr("m", env)))); !ok || got != want {
		t.Errorf("MappedOf(envelope wrapped twice) = (%+v, %v), want (%+v, true)", got, ok, want)
	}
	for name, err := range map[string]error{
		"details shape":     rpcErr("m", `{"details":"x"}`),
		"no data":           rpcErr("m", ""),
		"unrelated object":  rpcErr("m", `{"weird":true}`),
		"a non-RPC error":   errors.New("boom"),
		"a Zod issue array": rpcErr("m", `[{"message":"x"}]`),
	} {
		if got, ok := MappedOf(err); ok {
			t.Errorf("MappedOf(%s) = (%+v, true), want not found", name, got)
		}
	}
}

// TestMappedTransient pins the classes KAS's own step error classifier treats as a throttle, a stall, a network
// fault or a service fault (acp-server.js classifyStepError), against the ones it fails a step on.
func TestMappedTransient(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		m    Mapped
		want bool
	}{
		{"a client throttle", Mapped{ErrorType: "ClientThrottleError", RetryErrorType: RetryThrottling}, true},
		{"a model throttle", Mapped{ErrorType: "ModelThrottleError"}, true},
		{"a service throttle", Mapped{ErrorType: "ServiceThrottleError"}, true},
		{"a minified class the backend throttled", Mapped{ErrorType: "ge", RetryErrorType: RetryThrottling}, true},
		{"a stream idle timeout", Mapped{ErrorType: "StreamIdleTimeoutError"}, true},
		{"a service 5xx", Mapped{ErrorType: "InternalServerException", RetryErrorType: "SERVER_ERROR"}, true},
		{"a reset connection", Mapped{ErrorType: "ConnectionResetError"}, true},
		{"a reset server connection", Mapped{ErrorType: "ServerConnectionResetError"}, true},
		{"a client network fault", Mapped{ErrorType: "ClientNetworkError"}, true},
		{"an unreachable network", Mapped{ErrorType: "NetworkUnreachableError"}, true},
		{"a TLS protocol fault", Mapped{ErrorType: "TlsProtocolError"}, true},
		{"a stream line over the buffer", Mapped{ErrorType: "StreamLineTooLongError"}, true},
		{"a proxy that asks for a sign-in", Mapped{ErrorType: "ProxyAuthenticationRequiredError"}, true},
		{"a model service fault", Mapped{ErrorType: "InternalServerError"}, true},
		{"a refused certificate", Mapped{ErrorType: "TlsCertificateError"}, false},
		{"a gateway 5xx", Mapped{ErrorType: "GatewayError", RetryErrorType: "TRANSIENT"}, true},
		{"a gateway 429", Mapped{ErrorType: "GatewayError", RetryErrorType: RetryThrottling}, true},
		{"a gateway 4xx", Mapped{ErrorType: "GatewayError", RetryErrorType: "CLIENT_ERROR"}, false},
		{"a gateway that gave no reply", Mapped{ErrorType: "GatewayNoReplyError", RetryErrorType: "CLIENT_ERROR"}, true},
		{"a transient retry type on another class", Mapped{ErrorType: "TlsCertificateError", RetryErrorType: "TRANSIENT"}, false},
		{"an expired token", Mapped{ErrorType: "TokenExpiredError", RetryErrorType: "CLIENT_ERROR"}, false},
		{"a context overflow", Mapped{ErrorType: contextWindowExceededError}, false},
		{"a usage limit", Mapped{ErrorType: "UsageLimitReachedError"}, false},
		{"a validation error", Mapped{ErrorType: genericValidationError, RetryErrorType: "CLIENT_ERROR"}, false},
		{"no class at all", Mapped{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := c.m.Transient(); got != c.want {
				t.Errorf("%+v.Transient() = %v, want %v", c.m, got, c.want)
			}
		})
	}
}

func TestAccount(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		m       Mapped
		message string
		want    string
		limit   bool
	}{
		{
			"a context overflow names the compact remedy",
			Mapped{ErrorType: contextWindowExceededError, RequestID: "r1"},
			"Context limit exceeded unexpectedly. Please try again.",
			"This chat reached the model's context limit. Compact the context, then send the prompt again. (request r1)",
			true,
		},
		{
			"context limit keeps the request id from the message",
			Mapped{ErrorType: contextWindowExceededError},
			"Context limit exceeded unexpectedly. Please try again. (Request ID: 7f3a-b2)",
			"This chat reached the model's context limit. Compact the context, then send the prompt again. (request 7f3a-b2)",
			true,
		},
		{
			"request size cap is a context limit",
			Mapped{ErrorType: "GenericValidationError", RetryErrorType: "CLIENT_ERROR"},
			"Request exceeds the maximum allowed size (Request ID: 9c1e)",
			"This chat is larger than the model service accepts in one request, usually because of earlier images. Compact the context, then send the prompt again. (request 9c1e)",
			true,
		},
		{
			"an echoed size-cap phrase is not a context limit",
			Mapped{ErrorType: "GenericValidationError", RetryErrorType: "CLIENT_ERROR"},
			"Tool output said: Request exceeds the maximum allowed size",
			"Tool output said: Request exceeds the maximum allowed size",
			false,
		},
		{
			"the size-cap phrase on another class is not a context limit",
			Mapped{ErrorType: "BedrockValidationError", RetryErrorType: "CLIENT_ERROR"},
			"Request exceeds the maximum allowed size",
			"Request exceeds the maximum allowed size",
			false,
		},
		{
			"an improperly formed request names a new chat",
			Mapped{ErrorType: "GenericValidationError", RetryErrorType: "CLIENT_ERROR"},
			"Improperly formed request. (Request ID: 9c1e)",
			"The model service refused this chat's request (Improperly formed request). Sending it again fails the same way, and so does compacting, which sends the same conversation to be summarized. Start a new chat with /clear. (request 9c1e)",
			false,
		},
		{
			"a Bedrock improperly formed request names a new chat",
			Mapped{ErrorType: "BedrockValidationError", RetryErrorType: "CLIENT_ERROR"},
			"Improperly formed request.",
			"The model service refused this chat's request (Improperly formed request). Sending it again fails the same way, and so does compacting, which sends the same conversation to be summarized. Start a new chat with /clear.",
			false,
		},
		{
			"an echoed malformed phrase keeps KAS's prose",
			Mapped{ErrorType: "GenericValidationError", RetryErrorType: "CLIENT_ERROR"},
			"Tool output said: Improperly formed request",
			"Tool output said: Improperly formed request",
			false,
		},
		{
			"the malformed phrase on another class keeps KAS's prose",
			Mapped{ErrorType: "InvalidToolFormatError", RetryErrorType: "CLIENT_ERROR"},
			"Improperly formed request.",
			"Improperly formed request.",
			false,
		},
		{
			"another generic validation error keeps KAS's prose",
			Mapped{ErrorType: "GenericValidationError", RetryErrorType: "CLIENT_ERROR"},
			"A validation error occurred. (Request ID: 9c1e)",
			"A validation error occurred. (request 9c1e)",
			false,
		},
		{
			"a hook's block names where its output is",
			Mapped{ErrorType: "UserPromptBlockedError", RetryErrorType: "CLIENT_ERROR"},
			"A UserPromptSubmit hook blocked this prompt. See the hook output for details.",
			"A UserPromptSubmit hook in this workspace blocked this prompt. Its output is on the Hook fired card; change the prompt or the hook, then send again.",
			false,
		},
		{
			"a throttle says kiro-cli already retried",
			Mapped{ErrorType: "ClientThrottleError", RetryErrorType: RetryThrottling},
			"Too many requests.",
			"Too many requests. kiro-cli already retried. Wait before sending again.",
			false,
		},
		{
			"a per-user rate limit gets no model advice",
			Mapped{ErrorType: "ClientThrottleError", RetryErrorType: RetryThrottling},
			"You're sending requests faster than your rate limit allows. Wait a moment before trying again, or run fewer sessions at the same time.",
			"You're sending requests faster than your rate limit allows. Wait a moment before trying again, or run fewer sessions at the same time. kiro-cli already retried. Wait before sending again.",
			false,
		},
		{
			"a model throttle keeps KAS's model advice",
			Mapped{ErrorType: "ModelThrottleError", RetryErrorType: RetryThrottling},
			"Claude is experiencing high traffic. Try again, or select another model.",
			"Claude is experiencing high traffic. Try again, or select another model. kiro-cli already retried. Wait before sending again.",
			false,
		},
		{
			"a live throttle names its request id once, after the remedy",
			Mapped{ErrorType: "ClientThrottleError", RetryErrorType: RetryThrottling, RequestID: "r1"},
			"Too many requests. (Request ID: r1)",
			"Too many requests. kiro-cli already retried. Wait before sending again. (request r1)",
			false,
		},
		{
			"a replayed throttle reads as the live one",
			Mapped{ErrorType: "ClientThrottleError", RetryErrorType: RetryThrottling},
			"Too many requests. (Request ID: r1)",
			"Too many requests. kiro-cli already retried. Wait before sending again. (request r1)",
			false,
		},
		{
			"an unreachable model registry puts its request id after the remedy",
			Mapped{ErrorType: "ModelRegistryUnavailableError", RetryErrorType: "SERVER_ERROR"},
			"Kiro could not load the available models. (Request ID: r2)",
			"Kiro could not load the available models. Sign in to Kiro from the account menu, then send the prompt again. (request r2)",
			false,
		},
		{
			"an unreachable model registry names the sign-in remedy",
			Mapped{ErrorType: "ModelRegistryUnavailableError", RetryErrorType: "SERVER_ERROR"},
			"Kiro could not load the available models.",
			"Kiro could not load the available models. Sign in to Kiro from the account menu, then send the prompt again.",
			false,
		},
		{
			"a transient class keeps KAS's prose alone",
			Mapped{ErrorType: "ProxyAuthenticationRequiredError", RetryErrorType: "TRANSIENT", RequestID: "req-407"},
			"Your network proxy refused the connection.",
			"Your network proxy refused the connection. (request req-407)",
			false,
		},
		{
			"a minified class name gets the message alone",
			Mapped{ErrorType: "ge"},
			"Your connection was interrupted.",
			"Your connection was interrupted.",
			false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, limit := Account(c.m, c.message)
			if got != c.want {
				t.Errorf("Account(%+v, %q) text = %q, want %q", c.m, c.message, got, c.want)
			}
			if limit != c.limit {
				t.Errorf("Account(%+v, %q) contextLimit = %v, want %v", c.m, c.message, limit, c.limit)
			}
		})
	}
}

// TestKnownClassSessionHeldElsewhere pins the class KAS refuses a write with while another program holds the
// session's lease, so a broken turn's record names it.
func TestKnownClassSessionHeldElsewhere(t *testing.T) {
	t.Parallel()
	if !KnownClass("SessionHeldElsewhereError") {
		t.Error(`KnownClass("SessionHeldElsewhereError") = false, want true`)
	}
}

// TestKnownClassUserPromptBlocked pins the class KAS 3.8.0 refuses a prompt with when a UserPromptSubmit hook
// blocks it, so the blocked turn's record names it.
func TestKnownClassUserPromptBlocked(t *testing.T) {
	t.Parallel()
	if !KnownClass("UserPromptBlockedError") {
		t.Error(`KnownClass("UserPromptBlockedError") = false, want true`)
	}
}

func TestAccountLimit(t *testing.T) {
	t.Parallel()
	for class, want := range map[string][2]bool{
		"OverageLimitReachedError": {true, true},
		"UsageLimitReachedError":   {true, false},
		"ClientThrottleError":      {false, false},
	} {
		if reached, overage := AccountLimit(class); [2]bool{reached, overage} != want {
			t.Errorf("AccountLimit(%q) = %v, %v; want %v", class, reached, overage, want)
		}
	}
}

// Only the account's rate limit is a throttle: a stalled stream or a service fault is transient but no throttle.
func TestMapped_Throttle(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		m    Mapped
		want bool
	}{
		{"a client throttle", Mapped{ErrorType: "ClientThrottleError", RetryErrorType: RetryThrottling}, true},
		{"a model throttle", Mapped{ErrorType: "ModelThrottleError"}, true},
		{"a service throttle", Mapped{ErrorType: "ServiceThrottleError"}, true},
		{"a minified class the backend throttled", Mapped{ErrorType: "ge", RetryErrorType: RetryThrottling}, true},
		{"a stream idle timeout", Mapped{ErrorType: "StreamIdleTimeoutError"}, false},
		{"a service 5xx", Mapped{ErrorType: "InternalServerException", RetryErrorType: "SERVER_ERROR"}, false},
		{"no class at all", Mapped{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := c.m.Throttle(); got != c.want {
				t.Errorf("%+v.Throttle() = %v, want %v", c.m, got, c.want)
			}
		})
	}
}
