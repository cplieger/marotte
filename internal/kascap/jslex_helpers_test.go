package kascap

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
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

// jsToken is one JavaScript token; text is its source span, quotes and delimiters included, except that a name's
// is the name its escapes spell.
type jsToken struct {
	text string
	kind jsTokKind
}

func (t jsToken) is(punct string) bool { return t.kind == jsPunct && t.text == punct }

func isMemberAccess(before jsToken) bool { return before.is(".") || before.is("?.") }

// regexKeywords are the reserved words after which a `/` opens a regular expression.
var regexKeywords = map[string]bool{
	"return": true, "typeof": true, "instanceof": true, "in": true, "new": true, "delete": true, "void": true,
	"throw": true, "case": true, "do": true, "else": true, "yield": true, "await": true,
}

// headKeywords open a parenthesised head that a statement follows; a for head is openForHead.
var headKeywords = map[string]bool{"if": true, "while": true, "with": true, "switch": true, "catch": true}

// statementKeywords are the words a statement follows.
var statementKeywords = map[string]bool{
	"else": true, "do": true, "try": true, "catch": true, "finally": true, "export": true, "default": true,
}

// escapeRefusedWords are the words an escaped name may not spell: ECMA-262 forbids an escaped reserved word, and a
// decoded let, async, of or static would read as the keyword the code never wrote.
var escapeRefusedWords = map[string]bool{
	"await": true, "break": true, "case": true, "catch": true, "class": true, "const": true, "continue": true,
	"debugger": true, "default": true, "delete": true, "do": true, "else": true, "enum": true, "export": true,
	"extends": true, "false": true, "finally": true, "for": true, "function": true, "if": true, "import": true,
	"in": true, "instanceof": true, "new": true, "null": true, "return": true, "super": true, "switch": true,
	"this": true, "throw": true, "true": true, "try": true, "typeof": true, "var": true, "void": true, "while": true,
	"with": true, "yield": true, "let": true, "async": true, "of": true, "static": true,
}

// jsOpen is what an open bracket on jsLexer.stack opened.
type jsOpen byte

const (
	openParen   jsOpen = '('
	openHead    jsOpen = 'k' // an if, while, with, switch or catch head
	openForHead jsOpen = 'f' // a for or for await head before its own `of`, if any
	openForOf   jsOpen = 'g' // a for-of head after its `of`
	openFnDecl  jsOpen = 'd' // a function declaration's parameters
	openFnExpr  jsOpen = 'e' // a function expression's parameters
	openFnOther jsOpen = 'x' // the parameters of a function whose position is unsure
	openBracket jsOpen = '['
	openSubst   jsOpen = 't' // a template's ${
	braceBlock  jsOpen = 'b' // a statement block: a `/` after it opens a regex
	braceFnExpr jsOpen = 'F' // a function expression's body: a `/` after it divides
	braceObject jsOpen = 'o' // an object literal: a `/` after it divides
	braceBody   jsOpen = 'A' // an arrow's or a method's body, which no `/` may follow
	braceUnsure jsOpen = 'u' // a class body, a labelled block or another brace a `/` may follow either way
)

func (o jsOpen) paren() bool {
	return o == openParen || o.head() || o == openFnDecl || o == openFnExpr || o == openFnOther
}

func (o jsOpen) head() bool { return o == openHead || o == openForHead || o == openForOf }

func (o jsOpen) brace() bool {
	return o == braceBlock || o == braceFnExpr || o == braceObject || o == braceBody || o == braceUnsure
}

// jsPos is where a token sits: where a statement starts, where an operand is due, or unsure.
type jsPos uint8

const (
	posUnsure jsPos = iota
	posStatement
	posExpression
)

// lexJS emits src's tokens in order, comments and whitespace dropped, and returns an error when src does not end
// as a whole script or holds what it cannot read for certain: an unterminated literal or comment, an unbalanced
// bracket, an HTML-like comment (a comment in a script, code in a module), a `/` after a `}` that may end a block or
// an expression, or a character or escape no token holds. The regex-or-division choice follows the previous token
// and the brace it closes, as a parser would see them.
func lexJS(src string, emit func(jsToken)) error {
	lx := jsLexer{src: src, emit: emit, regexOK: true, lineStart: true}
	if strings.HasPrefix(src, "#!") {
		lx.i = lineEnd(src, 0)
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
	emit        func(jsToken)
	src         string
	prev, last  jsToken
	stack       []jsOpen
	i           int
	closedParen jsOpen // what the last `)` closed
	closedBrace jsOpen // what the last `}` closed
	fn          jsOpen // what a pending `function` keyword's `(` opens, 0 when none
	regexOK     bool
	slashUnsure bool // a `/` here may divide or open a regex
	lineStart   bool // no token yet on this line
}

// lineEnd returns the index of the first line terminator in s at or after from, else len(s).
func lineEnd(s string, from int) int {
	if n := strings.IndexAny(s[from:], "\n\r\u2028\u2029"); n >= 0 {
		return from + n
	}
	return len(s)
}

func (lx *jsLexer) step() error {
	src, i := lx.src, lx.i
	c := src[i]
	next := byte(0)
	if i+1 < len(src) {
		next = src[i+1]
	}
	switch {
	case c == '\n' || c == '\r':
		lx.i++
		lx.lineStart = true
	case c == ' ' || c == '\t' || c == '\f' || c == '\v':
		lx.i++
	case c >= utf8.RuneSelf:
		return lx.nonASCII(i)
	case c == '/' && next == '/':
		lx.i = lineEnd(src, i)
	case c == '/' && next == '*':
		end := strings.Index(src[i+2:], "*/")
		if end < 0 {
			return fmt.Errorf("byte %d: unterminated block comment", i)
		}
		if strings.ContainsAny(src[i+2:i+2+end], "\n\r\u2028\u2029") {
			lx.lineStart = true
		}
		lx.i = i + 2 + end + 2
	case c == '"' || c == '\'':
		return lx.quoted(i, c)
	case c == '`':
		return lx.template(i, i+1)
	case c == '/' && lx.slashUnsure:
		return fmt.Errorf("byte %d: a `/` after a `}` that may end a block or an expression", i)
	case c == '/' && lx.regexOK:
		return lx.regex(i)
	case '0' <= c && c <= '9' || c == '.' && '0' <= next && next <= '9':
		lx.number(i)
	case isIdentByte(c, false) || c == '#' || c == '\\':
		return lx.name(i)
	default:
		return lx.punct(i, c, next)
	}
	return nil
}

// nonASCII reads the space, line terminator or name a non-ASCII character starts.
func (lx *jsLexer) nonASCII(i int) error {
	r, size := utf8.DecodeRuneInString(lx.src[i:])
	switch {
	case r == '\u2028' || r == '\u2029':
		lx.lineStart = true
	case r == '\ufeff' || unicode.Is(unicode.Zs, r):
	case jsIdentRune(r, false):
		return lx.name(i)
	default:
		return fmt.Errorf("byte %d: %q starts no JavaScript token", i, r)
	}
	lx.i = i + size
	return nil
}

// jsIdentRune reports whether r is an ID_Start character, or with notFirst an ID_Continue one (ECMA-262
// IdentifierName).
func jsIdentRune(r rune, notFirst bool) bool {
	if r < utf8.RuneSelf {
		return isIdentByte(byte(r), notFirst)
	}
	if unicode.In(r, unicode.L, unicode.Nl, unicode.Other_ID_Start) {
		return true
	}
	return notFirst && (r == '\u200c' || r == '\u200d' ||
		unicode.In(r, unicode.Mn, unicode.Mc, unicode.Nd, unicode.Pc, unicode.Other_ID_Continue))
}

func (lx *jsLexer) push(kind jsTokKind, start, end int) {
	lx.pushTok(jsToken{text: lx.src[start:end], kind: kind}, end)
}

func (lx *jsLexer) pushTok(tok jsToken, end int) {
	lx.emit(tok)
	pending := lx.fn
	lx.fn = 0
	switch {
	case tok.kind == jsName && tok.text == "function" && !isMemberAccess(lx.last):
		lx.fn = lx.fnParams()
	case pending != 0 && (tok.is("*") || tok.kind == jsName):
		lx.fn = pending
	}
	lx.regexOK = regexAfter(tok, lx.last)
	lx.slashUnsure, lx.lineStart = false, false
	if tok.kind == jsName && tok.text == "of" && len(lx.stack) > 0 && lx.stack[len(lx.stack)-1] == openForHead {
		lx.forOf()
	}
	lx.prev, lx.last = lx.last, tok
	lx.i = end
}

// forOf reads an `of` after lx.last at a for head's own level: after a left-hand side's name or closing bracket it is
// the keyword a regex may follow, after a reserved word (`var of of`, `x in of`) it may be either, else a name.
func (lx *jsLexer) forOf() {
	switch t := lx.last; {
	case t.kind == jsName && escapeRefusedWords[t.text]:
		lx.slashUnsure = true
	case t.kind == jsName, t.is(")"), t.is("]"), t.is("}"):
		lx.stack[len(lx.stack)-1] = openForOf
		lx.regexOK = true
	}
}

// regexAfter reports whether a `/` after tok, which follows before, opens a regular expression.
func regexAfter(tok, before jsToken) bool {
	switch tok.kind {
	case jsPunct:
		return tok.text != ")" && tok.text != "]" && tok.text != "++" && tok.text != "--"
	case jsName:
		return regexKeywords[tok.text] && !isMemberAccess(before)
	case jsTemplateHead, jsTemplateMiddle:
		return true
	case jsNumber, jsString, jsTemplate, jsTemplateTail, jsRegex:
	}
	return false
}

// inStatements reports whether the innermost open bracket holds statements.
func (lx *jsLexer) inStatements() bool {
	if len(lx.stack) == 0 {
		return true
	}
	top := lx.stack[len(lx.stack)-1]
	return top == braceBlock || top == braceFnExpr || top == braceBody
}

// position returns where the token after t, which follows before, sits; t is lx.last or the token before it.
func (lx *jsLexer) position(t, before jsToken) jsPos {
	switch {
	case t.kind == jsPunct && t.text == "":
		return posStatement
	case t.is(";"), t.is("{"):
		if lx.inStatements() {
			return posStatement
		}
		return posUnsure
	case t.is("}"):
		if lx.closedBrace == braceBlock {
			return posStatement
		}
		return posUnsure
	case t.is(")"):
		if lx.closedParen.head() {
			return posStatement
		}
		return posUnsure
	case t.is(":"):
		if lx.inStatements() {
			return posUnsure
		}
		return posExpression
	case t.kind == jsName && statementKeywords[t.text] && !isMemberAccess(before):
		return posStatement
	case regexAfter(t, before):
		return posExpression
	}
	return posUnsure
}

// fnParams returns what the `(` of a `function` keyword after lx.last opens.
func (lx *jsLexer) fnParams() jsOpen {
	t, before := lx.last, lx.prev
	if t.kind == jsName && t.text == "async" && !isMemberAccess(before) {
		t, before = lx.prev, jsToken{text: "?"}
	}
	switch lx.position(t, before) {
	case posStatement:
		return openFnDecl
	case posExpression:
		return openFnExpr
	case posUnsure:
	}
	return openFnOther
}

// braceKind returns what a `{` after lx.last opens.
func (lx *jsLexer) braceKind() jsOpen {
	switch {
	case lx.last.is(")"):
		switch {
		case lx.closedParen.head(), lx.closedParen == openFnDecl:
			return braceBlock
		case lx.closedParen == openFnExpr:
			return braceFnExpr
		}
		return braceBody
	case lx.last.is("=>"):
		return braceBody
	}
	switch lx.position(lx.last, lx.prev) {
	case posStatement:
		return braceBlock
	case posExpression:
		return braceObject
	case posUnsure:
	}
	return braceUnsure
}

func (lx *jsLexer) quoted(start int, q byte) error {
	for j := start + 1; j < len(lx.src); j++ {
		switch lx.src[j] {
		case '\\':
			j++
			if strings.HasPrefix(lx.src[j:], "\r\n") {
				j++
			}
		case '\n', '\r':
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
				lx.stack = append(lx.stack, openSubst)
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
		if rest := lx.src[j:]; strings.HasPrefix(rest, "\u2028") || strings.HasPrefix(rest, "\u2029") {
			return fmt.Errorf("byte %d: newline inside a regular expression", j)
		}
		switch lx.src[j] {
		case '\\':
			j++
		case '\n', '\r':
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

// name reads the name or private name at start, decoding its escapes.
func (lx *jsLexer) name(start int) error {
	src := lx.src
	j := start
	if src[j] == '#' {
		j++
	}
	body := j
	var decoded *strings.Builder
	for j < len(src) {
		r, size := utf8.DecodeRuneInString(src[j:])
		if r == '\\' {
			var err error
			if r, size, err = jsIdentEscape(src, j); err != nil {
				return err
			}
			if !jsIdentRune(r, j > body) {
				return fmt.Errorf("byte %d: %s escapes no identifier character", j, src[j:j+size])
			}
			if decoded == nil {
				decoded = &strings.Builder{}
				decoded.WriteString(src[start:j])
			}
		} else if !jsIdentRune(r, j > body) {
			break
		}
		if decoded != nil {
			decoded.WriteRune(r)
		}
		j += size
	}
	if j == body {
		return fmt.Errorf("byte %d: %q starts no name", start, src[start])
	}
	text := src[start:j]
	if decoded != nil {
		if text = decoded.String(); escapeRefusedWords[text] {
			return fmt.Errorf("byte %d: an escape spells the keyword %q", start, text)
		}
	}
	lx.pushTok(jsToken{text: text, kind: jsName}, j)
	return nil
}

// jsIdentEscape decodes the \uXXXX or \u{X...} escape at src[j] and returns its rune and length.
func jsIdentEscape(src string, j int) (r rune, size int, err error) {
	rest := src[j:]
	var hex string
	switch {
	case strings.HasPrefix(rest, `\u{`):
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			return 0, 0, fmt.Errorf("byte %d: unterminated \\u{ escape", j)
		}
		hex, size = rest[3:end], end+1
	case strings.HasPrefix(rest, `\u`) && len(rest) >= 6:
		hex, size = rest[2:6], 6
	default:
		return 0, 0, fmt.Errorf("byte %d: a name holds an escape other than \\u", j)
	}
	v, perr := strconv.ParseUint(hex, 16, 32)
	if perr != nil || v > unicode.MaxRune {
		return 0, 0, fmt.Errorf("byte %d: malformed escape %s", j, rest[:size])
	}
	return rune(v), size, nil
}

func (lx *jsLexer) punct(i int, c, next byte) error {
	switch c {
	case '(':
		open := openParen
		switch w := lx.last; {
		case lx.fn != 0:
			open = lx.fn
		case w.kind == jsName && headKeywords[w.text] && !isMemberAccess(lx.prev):
			open = openHead
		case w.kind == jsName && w.text == "for" && !isMemberAccess(lx.prev),
			w.kind == jsName && w.text == "await" && lx.prev.kind == jsName && lx.prev.text == "for":
			open = openForHead
		}
		lx.stack = append(lx.stack, open)
	case '[':
		lx.stack = append(lx.stack, openBracket)
	case '{':
		lx.stack = append(lx.stack, lx.braceKind())
	case ')', ']', '}':
		return lx.closer(i, c)
	case '?':
		if next == '.' && (i+2 >= len(lx.src) || lx.src[i+2] < '0' || lx.src[i+2] > '9') {
			lx.push(jsPunct, i, i+2)
			return nil
		}
	case '<':
		if strings.HasPrefix(lx.src[i:], "<!--") {
			return fmt.Errorf("byte %d: `<!--` is a comment in a script and code in a module", i)
		}
	case '+', '-':
		if c == '-' && lx.lineStart && strings.HasPrefix(lx.src[i:], "-->") {
			return fmt.Errorf("byte %d: `-->` opening a line is a comment in a script and code in a module", i)
		}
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

// closer reads the `)`, `]` or `}` at i and records what it closed.
func (lx *jsLexer) closer(i int, c byte) error {
	if len(lx.stack) == 0 {
		return fmt.Errorf("byte %d: %q closes nothing", i, c)
	}
	top := lx.stack[len(lx.stack)-1]
	lx.stack = lx.stack[:len(lx.stack)-1]
	switch {
	case c == '}' && top == openSubst:
		return lx.template(i, i+1)
	case c == ')' && !top.paren(), c == ']' && top != openBracket, c == '}' && !top.brace():
		return fmt.Errorf("byte %d: %q closes %q", i, c, top)
	}
	lx.push(jsPunct, i, i+1)
	switch c {
	case ')':
		lx.closedParen = top
		lx.regexOK = top.head()
	case '}':
		lx.closedBrace = top
		lx.regexOK = top == braceBlock
		lx.slashUnsure = top == braceBody || top == braceUnsure
	}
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
