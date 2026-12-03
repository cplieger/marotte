package kascap

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type jsTokKind uint8

const (
	jsPunct jsTokKind = iota
	jsName
	jsNumber
	jsString
	jsTemplate       // a whole template with no substitution
	jsTemplateHead   // `...${
	jsTemplateMiddle // }...${
	jsTemplateTail   // }...`
	jsRegex
)

// jsToken is one JavaScript token; text is its source span, quotes and delimiters included.
type jsToken struct {
	text string
	kind jsTokKind
}

func (t jsToken) is(punct string) bool { return t.kind == jsPunct && t.text == punct }

// regexKeywords are the reserved words after which a `/` opens a regular expression.
var regexKeywords = map[string]bool{
	"return": true, "typeof": true, "instanceof": true, "in": true, "new": true, "delete": true, "void": true,
	"throw": true, "case": true, "do": true, "else": true, "yield": true, "await": true,
}

// lexJS emits src's tokens in order, comments and whitespace dropped, and returns an error when src does not end
// as a whole script: an unterminated literal or comment, or an unbalanced bracket. The regex-or-division choice
// follows the previous token, as a parser would see it, except that a `/` after `}` opens a regex.
func lexJS(src string, emit func(jsToken)) error {
	lx := jsLexer{src: src, emit: emit, regexOK: true}
	if strings.HasPrefix(src, "#!") {
		lx.i = len(src)
		if nl := strings.IndexByte(src, '\n'); nl >= 0 {
			lx.i = nl
		}
	}
	for lx.i < len(src) {
		if err := lx.step(); err != nil {
			return err
		}
	}
	if len(lx.stack) > 0 {
		return fmt.Errorf("%d brackets still open at the end, innermost %q", len(lx.stack), lx.stack[len(lx.stack)-1])
	}
	return nil
}

type jsLexer struct {
	emit       func(jsToken)
	src        string
	prev, last jsToken
	stack      []byte // '(', '[', '{', 'k' for a keyword head's `(`, 't' for a template's `${`
	i          int
	regexOK    bool
}

func (lx *jsLexer) step() error {
	src, i := lx.src, lx.i
	c := src[i]
	next := byte(0)
	if i+1 < len(src) {
		next = src[i+1]
	}
	switch {
	case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
		lx.i++
	case c == '/' && next == '/':
		lx.i = len(src)
		if nl := strings.IndexByte(src[i:], '\n'); nl >= 0 {
			lx.i = i + nl
		}
	case c == '/' && next == '*':
		end := strings.Index(src[i+2:], "*/")
		if end < 0 {
			return fmt.Errorf("byte %d: unterminated block comment", i)
		}
		lx.i = i + 2 + end + 2
	case c == '"' || c == '\'':
		return lx.quoted(i, c)
	case c == '`':
		return lx.template(i, i+1)
	case c == '/' && lx.regexOK:
		return lx.regex(i)
	case '0' <= c && c <= '9' || c == '.' && '0' <= next && next <= '9':
		lx.number(i)
	case isIdentByte(c, false) || c == '#' || c == '\\' || c >= utf8.RuneSelf:
		lx.name(i)
	default:
		return lx.punct(i, c, next)
	}
	return nil
}

func (lx *jsLexer) push(kind jsTokKind, start, end int) {
	tok := jsToken{text: lx.src[start:end], kind: kind}
	lx.emit(tok)
	lx.regexOK = regexAfter(tok, lx.last)
	lx.prev, lx.last = lx.last, tok
	lx.i = end
}

// regexAfter reports whether a `/` after tok, which follows before, opens a regular expression.
func regexAfter(tok, before jsToken) bool {
	switch tok.kind {
	case jsPunct:
		return tok.text != ")" && tok.text != "]" && tok.text != "++" && tok.text != "--"
	case jsName:
		return regexKeywords[tok.text] && !before.is(".") && !before.is("?.")
	case jsTemplateHead, jsTemplateMiddle:
		return true
	}
	return false
}

func (lx *jsLexer) quoted(start int, q byte) error {
	for j := start + 1; j < len(lx.src); j++ {
		switch lx.src[j] {
		case '\\':
			j++
		case '\n':
			return fmt.Errorf("byte %d: newline inside a string", j)
		case q:
			lx.push(jsString, start, j+1)
			return nil
		}
	}
	return fmt.Errorf("byte %d: unterminated string", start)
}

// template scans a template from start, whose text resumes at from, to its closing backtick or next `${`.
func (lx *jsLexer) template(start, from int) error {
	head := lx.src[start] == '`'
	for j := from; j < len(lx.src); j++ {
		switch lx.src[j] {
		case '\\':
			j++
		case '`':
			kind := jsTemplateTail
			if head {
				kind = jsTemplate
			}
			lx.push(kind, start, j+1)
			return nil
		case '$':
			if j+1 < len(lx.src) && lx.src[j+1] == '{' {
				lx.stack = append(lx.stack, 't')
				kind := jsTemplateMiddle
				if head {
					kind = jsTemplateHead
				}
				lx.push(kind, start, j+2)
				return nil
			}
		}
	}
	return fmt.Errorf("byte %d: unterminated template", start)
}

func (lx *jsLexer) regex(start int) error {
	class := false
	for j := start + 1; j < len(lx.src); j++ {
		switch lx.src[j] {
		case '\\':
			j++
		case '\n':
			return fmt.Errorf("byte %d: newline inside a regular expression", j)
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if !class {
				end := j + 1
				for end < len(lx.src) && isIdentByte(lx.src[end], true) {
					end++
				}
				lx.push(jsRegex, start, end)
				return nil
			}
		}
	}
	return fmt.Errorf("byte %d: unterminated regular expression", start)
}

func (lx *jsLexer) number(start int) {
	hex := len(lx.src) > start+1 && lx.src[start] == '0' && (lx.src[start+1] == 'x' || lx.src[start+1] == 'X')
	j := start + 1
	for ; j < len(lx.src); j++ {
		c := lx.src[j]
		exponentSign := (c == '+' || c == '-') && !hex && (lx.src[j-1] == 'e' || lx.src[j-1] == 'E')
		if !isIdentByte(c, true) && c != '.' && !exponentSign {
			break
		}
	}
	lx.push(jsNumber, start, j)
}

func (lx *jsLexer) name(start int) {
	j := start + 1
	for j < len(lx.src) {
		c := lx.src[j]
		if c == '\\' && j+2 < len(lx.src) && lx.src[j+1] == 'u' && lx.src[j+2] == '{' {
			if end := strings.IndexByte(lx.src[j:], '}'); end >= 0 {
				j += end + 1
				continue
			}
		}
		if !isIdentByte(c, true) && c != '\\' && c < utf8.RuneSelf {
			break
		}
		j++
	}
	lx.push(jsName, start, j)
}

func (lx *jsLexer) punct(i int, c, next byte) error {
	switch c {
	case '(':
		open := byte('(')
		if w := lx.last.text; lx.last.kind == jsName && (w == "if" || w == "while" || w == "for" || w == "with") {
			open = 'k'
		}
		lx.stack = append(lx.stack, open)
	case '[', '{':
		lx.stack = append(lx.stack, c)
	case ')', ']', '}':
		if len(lx.stack) == 0 {
			return fmt.Errorf("byte %d: %q closes nothing", i, c)
		}
		top := lx.stack[len(lx.stack)-1]
		lx.stack = lx.stack[:len(lx.stack)-1]
		switch {
		case c == '}' && top == 't':
			return lx.template(i, i+1)
		case c == ')' && top == 'k':
			lx.push(jsPunct, i, i+1)
			lx.regexOK = true
			return nil
		case c == ')' && top != '(', c == ']' && top != '[', c == '}' && top != '{':
			return fmt.Errorf("byte %d: %q closes %q", i, c, top)
		}
	case '?':
		if next == '.' && (i+2 >= len(lx.src) || lx.src[i+2] < '0' || lx.src[i+2] > '9') {
			lx.push(jsPunct, i, i+2)
			return nil
		}
	case '+', '-':
		if next == c {
			lx.push(jsPunct, i, i+2)
			return nil
		}
	case '=':
		if next == '>' {
			lx.push(jsPunct, i, i+2)
			return nil
		}
	}
	lx.push(jsPunct, i, i+1)
	return nil
}

// jsStaticString returns the value of a string or substitution-free template token, false for any other token
// or an escape it cannot decode.
func jsStaticString(tok jsToken) (string, bool) {
	if tok.kind != jsString && tok.kind != jsTemplate {
		return "", false
	}
	body := tok.text[1 : len(tok.text)-1]
	if !strings.Contains(body, `\`) {
		return body, true
	}
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' {
			b.WriteByte(body[i])
			continue
		}
		if i++; i == len(body) {
			return "", false
		}
		switch e := body[i]; e {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'v':
			b.WriteByte('\v')
		case '0':
			b.WriteByte(0)
		case '\n':
		case '\r':
			if i+1 < len(body) && body[i+1] == '\n' {
				i++
			}
		case 'x', 'u':
			var hex string
			width := 2
			switch {
			case e == 'u' && strings.HasPrefix(body[i+1:], "{"):
				end := strings.IndexByte(body[i:], '}')
				if end < 0 {
					return "", false
				}
				hex, i = body[i+2:i+end], i+end
			default:
				if e == 'u' {
					width = 4
				}
				if i+1+width > len(body) {
					return "", false
				}
				hex, i = body[i+1:i+1+width], i+width
			}
			r, err := strconv.ParseUint(hex, 16, 32)
			if err != nil {
				return "", false
			}
			b.WriteRune(rune(r))
		default:
			b.WriteByte(e)
		}
	}
	return b.String(), true
}
