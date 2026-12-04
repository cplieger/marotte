// Package logsafe binds textsafe's single-line preset to this app's log surface, so every untrusted
// string reaches slog through one policy. Its durable value is the BOUND: no slog handler caps an
// attribute, so a hostile value pushes useful attributes off the line and balloons the record.
// The rune half is insurance: the Text handler marotte installs already escapes every class
// (go1.27.1), but JSONHandler passes C1 and bidi runes raw, and a non-slog sink escapes nothing.
// One surface, so one constant bound here rather than per caller. Multi-line agent output is
// internal/sanitize's.
package logsafe

import (
	"regexp"
	"strings"

	"github.com/cplieger/go/textsafe"
)

// MaxFieldBytes bounds one sanitized attribute. Long enough for a workspace
// path or an upstream error sentence, short enough that a hostile value cannot
// push the useful attributes off the end of a log line.
const MaxFieldBytes = 256

// Field prepares one untrusted string for a slog attribute: textsafe's single-line preset, then a
// rune-boundary cap with a "..." marker. Route every untrusted attribute through it, so no reader
// has to prove which ones are safe.
func Field(s string) string {
	return textsafe.SanitizeSingleLineBounded(s, MaxFieldBytes)
}

// urlCredPattern matches `scheme://user:pwd@host` or `scheme://token@host`
// embedded in error strings. Applies to any RFC 3986 scheme (not
// just http(s)), so ssh and git:// URLs with credential-helper
// rewrites are also scrubbed.
var urlCredPattern = regexp.MustCompile(`(://)[^/]*@`)

// urlQueryTokenPattern matches secret-bearing query parameters (?token=, ?access_token=,
// ?private_token=, ?api_key=, ?apikey=) that self-hosted Gitea/Forgejo and GitHub's legacy OAuth
// app flow sometimes emit. The replacement keeps the key name so debug context survives.
var urlQueryTokenPattern = regexp.MustCompile(`([?&](?:token|access_token|private_token|api_key|apikey)=)[^&\s]+`)

// privateHeaderPattern matches a credential-bearing header or field name, bare (`X-Api-Key: v`) or JSON-quoted
// (`"x-api-key":"v"`) or an environment assignment (`KIRO_API_KEY=v`), and its value up to an unescaped quote, a `&`
// (a query's next pair) or the line's end: Authorization and Proxy-Authorization under any scheme, Cookie and
// Set-Cookie, and any name ending in -token, _token, -key or _key or containing secret. Case-insensitive.
var privateHeaderPattern = regexp.MustCompile(
	`(?i)((?:^|[^\w-])"?(?:proxy-authorization|authorization|set-cookie|cookie|[\w-]*[-_]token|[\w-]*[-_]key|[\w-]*secret[\w-]*)"?[ \t]*[:=][ \t]*"?)((?:\\.|[^"\\\r\n&])*)`,
)

// authSchemePattern is an Authorization value's leading scheme word, kept so a reader still sees which kind of
// credential was redacted.
var authSchemePattern = regexp.MustCompile(`^[A-Za-z][\w-]*\s+`)

// Credentials strips credentials from subprocess output (a URL's userinfo, a token query parameter, a private
// header's value), repeating until chained userinfo (`http://a@b@c@host`) stabilises; each match shrinks the string,
// so the loop is bounded. Every pattern matches within one LINE, so a caller that truncates must cut on a line
// boundary, or redact first. It is unbounded and keeps newlines: Field follows it for a log attribute.
func Credentials(s string) string {
	if s == "" {
		return ""
	}
	// Headers first: a header value runs to a quote, so redacting it after the userinfo pass could leave a
	// `://..."@` span the userinfo pattern then matches, and a second call would change the output.
	s = privateHeaderPattern.ReplaceAllStringFunc(s, redactHeader)
	for {
		out := urlCredPattern.ReplaceAllString(s, "${1}")
		if out == s {
			break
		}
		s = out
	}
	return urlQueryTokenPattern.ReplaceAllString(s, "${1}[REDACTED]")
}

func redactHeader(m string) string {
	sub := privateHeaderPattern.FindStringSubmatch(m)
	prefix, value := sub[1], sub[2]
	if value == "" {
		return m
	}
	if strings.Contains(strings.ToLower(prefix), "authorization") {
		prefix += authSchemePattern.FindString(value)
	}
	return prefix + "[REDACTED]"
}
