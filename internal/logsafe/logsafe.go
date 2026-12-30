// Package logsafe binds textsafe's single-line preset to this app's log surface, so every untrusted
// string reaches slog through one policy. Its durable value is the BOUND: no slog handler caps an
// attribute, so a hostile value pushes useful attributes off the line and balloons the record.
// The rune half is insurance: the Text handler marotte installs already escapes every class
// (go1.27.1), but JSONHandler passes C1 and bidi runes raw, and a non-slog sink escapes nothing.
// One surface, so one constant bound here rather than per caller. Multi-line agent output is
// internal/sanitize's.
package logsafe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/cplieger/go/core/textsafe"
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

// redacted replaces a secret value.
const redacted = "[REDACTED]"

// nameIgnorable is Unicode 15.0's Default_Ignorable_Code_Point, written as code points so a Unicode upgrade cannot
// move the policy: a reader does not see these runes, so a name judged with them in reads differently from the screen.
var nameIgnorable = [...][2]rune{
	{0x00AD, 0x00AD},
	{0x034F, 0x034F},
	{0x061C, 0x061C},
	{0x115F, 0x1160},
	{0x17B4, 0x17B5},
	{0x180B, 0x180F},
	{0x200B, 0x200F},
	{0x202A, 0x202E},
	{0x2060, 0x206F},
	{0x3164, 0x3164},
	{0xFE00, 0xFE0F},
	{0xFEFF, 0xFEFF},
	{0xFFA0, 0xFFA0},
	{0xFFF0, 0xFFF8},
	{0x1BCA0, 0x1BCA3},
	{0x1D173, 0x1D17A},
	{0xE0000, 0xE0FFF},
}

// The full-width ASCII block reads as ASCII: wideFirst+i is ASCII wideFirst-wideOffset+i.
const (
	wideFirst  = 0xFF01
	wideLast   = 0xFF5E
	wideOffset = 0xFEE0
)

// ignorableClass is nameIgnorable as the body of a regexp character class.
func ignorableClass() string {
	var b strings.Builder
	for _, r := range nameIgnorable {
		fmt.Fprintf(&b, `\x{%X}-\x{%X}`, r[0], r[1])
	}
	return b.String()
}

func isNameIgnorable(r rune) bool {
	for _, span := range nameIgnorable {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

// canonicalName is a name as a reader reads it: ignorables removed, full-width ASCII forms read as ASCII.
func canonicalName(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= wideFirst && r <= wideLast:
			return r - wideOffset
		case isNameIgnorable(r):
			return -1
		}
		return r
	}, name)
}

// URLUserinfo matches the userinfo of `scheme://user:pwd@host` or `scheme://token@host` in text, keeping `://` as
// group 1, an ignorable inside `://` included. Any RFC 3986 scheme, so ssh and git:// URLs with credential-helper
// rewrites are scrubbed too.
var URLUserinfo = regexp.MustCompile(`(:[` + ignorableClass() + `]*/[` + ignorableClass() + `]*/)[^/]*@`)

// namedValuePattern is a candidate `name: value` or `name=value` in text: the name bare, quoted, single-quoted or
// JSON-escaped (`\"name\"`), then the separator. The name, quotes and separator also match their full-width
// forms and carry ignorables, and the blanks are Unicode's, so the match indexes the text as written; SecretName
// judges the name it captures.
var namedValuePattern = regexp.MustCompile(fmt.Sprintf(
	`(\\?["'\x{FF02}\x{FF07}]?)([\w.\-\x{FF0D}\x{FF0E}\x{FF10}-\x{FF19}\x{FF21}-\x{FF3A}\x{FF3F}\x{FF41}-\x{FF5A}%[1]s]+)(\\?["'\x{FF02}\x{FF07}]?)`+
		`[\t\f\v\x{85}\pZ%[1]s]*[:=\x{FF1A}\x{FF1D}][\t\f\v\x{85}\pZ%[1]s]*`, ignorableClass(),
))

// authSchemePattern is an Authorization value that is a known scheme word and one credential token; the scheme word is
// kept so a reader still sees which kind of credential was redacted. Any other value is replaced whole, since a first
// word that is not a scheme may be the credential itself.
var authSchemePattern = regexp.MustCompile(`^((?i:basic|bearer|token|digest|negotiate|ntlm|bot|aws4-hmac-sha256)[ \t]+)\S+[ \t]*$`)

// nonSecretKeyQualifiers are the segments that keep a final "key" segment readable (sort_key, primary_key); after any
// other segment it names a credential (STRIPE_KEY, X-Functions-Key).
var nonSecretKeyQualifiers = map[string]bool{
	"sort": true, "primary": true, "foreign": true, "partition": true, "cache": true, "map": true, "group": true,
	"lookup": true, "idempotency": true, "object": true, "row": true, "hash": true, "routing": true,
}

// SecretName reports whether a header, field, variable or query parameter name names a credential, the one rule for
// every path that judges a name. The name is judged as a reader reads it (canonicalName: ignorables removed, full-width
// forms as ASCII), then splits into lower-cased segments at '-', '_', '.' and camelCase boundaries; it is secret when
// a segment contains "secret", the last segment ends in "token", "password" or "apikey" or is
// "passwd", "authorization", "cookie", "credential" or "credentials", or the last segment is "key" after a segment
// that is not in nonSecretKeyQualifiers. Whole segments keep sort_key and token_count readable.
func SecretName(name string) bool {
	segs := nameSegments(name)
	if len(segs) == 0 {
		return false
	}
	for _, s := range segs {
		if strings.Contains(s, "secret") {
			return true
		}
	}
	last := segs[len(segs)-1]
	switch {
	case strings.HasSuffix(last, "token"), strings.HasSuffix(last, "password"), strings.HasSuffix(last, "apikey"),
		last == "passwd", last == "authorization", last == "cookie", last == "credential", last == "credentials":
		return true
	case last == "key" && len(segs) > 1:
		return !nonSecretKeyQualifiers[segs[len(segs)-2]]
	}
	return false
}

func nameSegments(name string) []string {
	name = canonicalName(name)
	var segs []string
	start := 0
	flush := func(end int) {
		if end > start {
			segs = append(segs, strings.ToLower(name[start:end]))
		}
	}
	for i := range len(name) {
		c := name[i]
		if c == '-' || c == '_' || c == '.' {
			flush(i)
			start = i + 1
			continue
		}
		// camelCase splits before an upper after a lower or digit; an acronym (APIKey) splits before its last upper.
		if i > start && isUpper(c) &&
			(!isUpper(name[i-1]) || i+1 < len(name) && name[i+1] >= 'a' && name[i+1] <= 'z') {
			flush(i)
			start = i
		}
	}
	flush(len(name))
	return segs
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }

// secretValue is a secret value's replacement: an Authorization value keeps its scheme word (authSchemePattern).
func secretValue(name, value string) string {
	if segs := nameSegments(name); segs[len(segs)-1] == "authorization" {
		if m := authSchemePattern.FindStringSubmatch(value); m != nil {
			return m[1] + redacted
		}
	}
	return redacted
}

// Credentials strips credentials from subprocess output: a URL's userinfo, and the value of every SecretName-named
// field. Text that is one JSON document, and each line that is one, is redacted structurally first: every secret key's
// value at any depth (arrays and objects whole) and every string leaf through the text rule. The text rule takes a
// value quoted to its closing quote, bracketed to its matching close, in a query to the next `&`, or bare to the line's
// end. A JSON document the decoder rejects takes the text rule. A second call changes nothing. A quoted or bare value
// ends at its line's end, so a caller that truncates must cut on a line boundary, or redact first; a bracket left open
// by a cut redacts to the text's end. It is unbounded and keeps newlines: Field follows it for a log attribute.
func Credentials(s string) string {
	if doc := strings.TrimSpace(s); isJSONDocument(doc) {
		if out, ok := redactJSON(doc); ok {
			lead := strings.Index(s, doc)
			return s[:lead] + out + s[lead+len(doc):]
		}
	}
	if !strings.ContainsAny(s, "{[") {
		return redactText(s)
	}
	// Each JSON line is redacted once, structurally; the text rule runs only over the runs of other lines, since it
	// would read a redacted line's string leaf again and can cut its closing quote and brace.
	var b strings.Builder
	var text strings.Builder
	var open openSecret
	for line := range strings.Lines(s) {
		// A JSON line inside a secret's still-open bracketed value (`secret=[`) is part of that value, not a document.
		if doc := strings.TrimSpace(line); isJSONDocument(doc) && open.depth == 0 {
			if out, ok := redactJSON(doc); ok {
				b.WriteString(redactText(text.String()))
				text.Reset()
				lead := strings.Index(line, doc)
				b.WriteString(line[:lead] + out + line[lead+len(doc):])
				continue
			}
		}
		text.WriteString(line)
		open.add(line)
	}
	b.WriteString(redactText(text.String()))
	return b.String()
}

// redactText strips userinfo before the named values too: `https://token:x@host` would otherwise read as a token
// field whose value runs to the line's end and takes the host with it.
func redactText(s string) string {
	s = URLUserinfo.ReplaceAllString(s, "${1}")
	return URLUserinfo.ReplaceAllString(redactNamedValues(s), "${1}")
}

func isJSONDocument(s string) bool {
	return s != "" && (s[0] == '{' || s[0] == '[') && json.Valid([]byte(s))
}

type jsonEdit struct {
	text       string
	start, end int
}

// redactJSON rewrites only the spans it redacts, so the rest of the document keeps its bytes and a second pass finds
// nothing to change. It reports false on a decode error, leaving the document to the text rule. UseNumber keeps a
// number json.Valid accepts but float64 cannot hold (1e999999) from failing the decode.
func redactJSON(doc string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.UseNumber()
	var edits []jsonEdit
	if redactJSONValue(dec, doc, &edits) != nil {
		return "", false
	}
	// Data after the value is not one JSON document: the text rule reads it.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "", false
	}
	var b strings.Builder
	done := 0
	for _, e := range edits {
		b.WriteString(doc[done:e.start])
		b.WriteString(e.text)
		done = e.end
	}
	b.WriteString(doc[done:])
	return b.String(), true
}

func redactJSONValue(dec *json.Decoder, doc string, edits *[]jsonEdit) error {
	before := int(dec.InputOffset())
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			err = redactJSONObject(dec, doc, edits)
		} else {
			err = redactJSONArray(dec, doc, edits)
		}
		if err != nil {
			return err
		}
		_, err = dec.Token()
		return err
	case string:
		if out := redactText(t); out != t {
			*edits = append(*edits, jsonEdit{start: skipJSONSeparators(doc, before), end: int(dec.InputOffset()), text: jsonString(out)})
		}
	}
	return nil
}

func redactJSONArray(dec *json.Decoder, doc string, edits *[]jsonEdit) error {
	for dec.More() {
		if err := redactJSONValue(dec, doc, edits); err != nil {
			return err
		}
	}
	return nil
}

// redactJSONObject reads an object's members up to its closing brace, which the caller consumes.
func redactJSONObject(dec *json.Decoder, doc string, edits *[]jsonEdit) error {
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := key.(string)
		if !SecretName(name) {
			if vErr := redactJSONValue(dec, doc, edits); vErr != nil {
				return vErr
			}
			continue
		}
		keyEnd := int(dec.InputOffset())
		var raw json.RawMessage
		if dErr := dec.Decode(&raw); dErr != nil {
			return dErr
		}
		if text, ok := secretJSONValue(name, raw); ok {
			*edits = append(*edits, jsonEdit{start: skipJSONSeparators(doc, keyEnd), end: int(dec.InputOffset()), text: text})
		}
	}
	return nil
}

// secretJSONValue is the replacement for a secret key's value; null and the empty string carry nothing.
func secretJSONValue(name string, raw json.RawMessage) (string, bool) {
	var v string
	switch {
	case string(raw) == "null":
		return "", false
	case json.Unmarshal(raw, &v) == nil:
		if v == "" {
			return "", false
		}
		return jsonString(secretValue(name, v)), true
	}
	return jsonString(redacted), true
}

func skipJSONSeparators(doc string, i int) int {
	for i < len(doc) && strings.IndexByte(" \t\r\n,:", doc[i]) >= 0 {
		i++
	}
	return i
}

func jsonString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}

// redactNamedValues redacts the value of every SecretName-named candidate in text. It walks candidates left to right
// and resumes after each redacted value, so a value's own text is never read as a further name.
func redactNamedValues(s string) string {
	out, _ := scanNamedValues(s)
	return out
}

// openSecret follows a text run line by line and tells, as scanNamedValues over the whole run would, whether the run
// ends inside a secret's bracketed value that has not closed. It reads each line once, so the check stays linear in
// the run: every line but the run's last ends in a newline, which ends every quoted, bare and query value, every
// quote inside a bracket and every name match, so the scan picks up at the line's start, or inside the open value at
// the depth it reached.
type openSecret struct {
	depth int // the open value's bracket depth; 0 when no value is open
}

// add takes the next line of the run.
func (o *openSecret) add(line string) {
	if o.depth > 0 {
		end, depth := bracketWalk(line, 0, o.depth)
		if o.depth = depth; depth > 0 {
			return
		}
		line = line[end:]
	}
	if !strings.ContainsAny(line, "[{") {
		return
	}
	if _, at := scanNamedValues(line); at >= 0 {
		_, o.depth = bracketWalk(line, at, 0)
	}
}

// scanNamedValues is redactNamedValues, also reporting where the last redacted value starts when it is a bracket
// left open, or -1.
func scanNamedValues(s string) (out string, openAt int) {
	var b strings.Builder
	pos, done := 0, 0
	openAt = -1
	for pos < len(s) {
		m := namedValuePattern.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		start, name, sep, sepEnd := pos+m[0], s[pos+m[4]:pos+m[5]], s[pos+m[7]:pos+m[1]], pos+m[1]
		pos = sepEnd
		if !SecretName(name) {
			continue
		}
		vStart, vEnd, next := namedSpan(s, start, sepEnd, sep, m[2] == m[3])
		if vEnd == vStart {
			continue
		}
		b.WriteString(s[done:vStart])
		b.WriteString(secretValue(name, s[vStart:vEnd]))
		openAt = -1
		if vEnd == len(s) && (s[vStart] == '[' || s[vStart] == '{') && !bracketCloses(s, vStart) {
			openAt = vStart
		}
		done, pos = vEnd, next
	}
	if done == 0 {
		return s, -1
	}
	b.WriteString(s[done:])
	return b.String(), openAt
}

// namedSpan is the value a name matched at start names, its separator sep ending at sepEnd; bare is a name with no
// quote of its own. A quoted query value (?token="S", ?token=\"S\") takes valueSpan: querySpan stops at the opening
// quote. The quote test is valueSpan's, so a bare value starting with a backslash still ends at the next `&`.
func namedSpan(s string, start, sepEnd int, sep string, bare bool) (vStart, vEnd, next int) {
	if bare && start > 0 && (s[start-1] == '?' || s[start-1] == '&') && strings.Contains(sep, "=") &&
		!opensQuote(s, sepEnd) {
		return querySpan(s, sepEnd)
	}
	return valueSpan(s, sepEnd)
}

// querySpan is a query parameter's value starting at i, up to the next pair, fragment, quote or blank. A form feed or
// vertical tab inside it belongs to it, so no part of a credential stays readable after one; those at its end do not.
func querySpan(s string, i int) (start, end, next int) {
	end = i
	for end < len(s) && strings.IndexByte("&#\"' \t\r\n", s[end]) < 0 {
		end++
	}
	next = end
	for end > i && (s[end-1] == '\f' || s[end-1] == '\v') {
		end--
	}
	return i, end, next
}

// valueSpan is the value starting at i: its [start, end) and where scanning resumes. A bracketed value's span keeps
// its brackets, so the whole array or object becomes one marker.
func valueSpan(s string, i int) (start, end, next int) {
	if i >= len(s) {
		return i, i, i
	}
	switch c := s[i]; {
	case c == '[' || c == '{':
		end = bracketEnd(s, i)
		return i, end, end
	case opensQuote(s, i):
		if c == '\\' {
			return quotedSpan(s, i, s[i:i+2])
		}
		return quotedSpan(s, i, s[i:i+1])
	}
	end = i
	for end < len(s) && s[end] != '\n' && s[end] != '\r' {
		end++
	}
	return i, end, end
}

// opensQuote reports whether a quote, single, double or JSON-escaped (`\"`), opens at i.
func opensQuote(s string, i int) bool {
	if i >= len(s) {
		return false
	}
	c := s[i]
	return c == '"' || c == '\'' || c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\'')
}

// quotedSpan is a value opened by quote at i, up to its closing quote or the line's end.
func quotedSpan(s string, i int, quote string) (start, end, next int) {
	start = i + len(quote)
	for end = start; end < len(s) && s[end] != '\n' && s[end] != '\r'; end++ {
		if strings.HasPrefix(s[end:], quote) {
			return start, end, end + len(quote)
		}
		if len(quote) == 1 && s[end] == '\\' && end+1 < len(s) && s[end+1] != '\n' && s[end+1] != '\r' {
			end++
		}
	}
	return start, end, end
}

// bracketEnd is the index after the bracket at i's match, skipping quoted text, or the text's end: a bracketed value
// may span lines, and an unclosed one redacts the rest.
func bracketEnd(s string, i int) int {
	end, _ := bracketMatch(s, i)
	return end
}

func bracketCloses(s string, i int) bool {
	_, closed := bracketMatch(s, i)
	return closed
}

func bracketMatch(s string, i int) (end int, closed bool) {
	end, depth := bracketWalk(s, i, 0)
	return end, depth == 0
}

// bracketWalk walks s from i, which is a bracket or a line's start, with depth brackets already open, skipping quoted
// text: it returns the index after the bracket that closes the last open one, or the text's end and the depth left.
func bracketWalk(s string, i, depth int) (end, open int) {
	var quote byte
	for j := i; j < len(s); j++ {
		c := s[j]
		if quote != 0 {
			switch {
			case c == '\\' && j+1 < len(s) && s[j+1] != '\n':
				j++
			case c == quote || c == '\n':
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '[', '{':
			depth++
		case ']', '}':
			depth--
			if depth == 0 {
				return j + 1, 0
			}
		}
	}
	return len(s), depth
}
