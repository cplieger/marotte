// Package htmlinject places a script into an untrusted HTML document so it runs before any of the
// document's own scripts, without changing the document's rendering mode.
package htmlinject

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
)

// Insert returns body with script placed at offset(body).
func Insert(body []byte, script string) []byte {
	off := offset(body)
	out := make([]byte, 0, len(body)+len(script))
	out = append(out, body[:off]...)
	out = append(out, script...)
	return append(out, body[off:]...)
}

// offset picks where an injected script goes: right after a <head> start tag met
// before any other element, else after an <html> start tag, else after the
// doctype, else at 0. It is never before a doctype anywhere in the document,
// because a script ahead of one puts the page into quirks mode. A tokenizer
// rather than a byte search, so a "<head>" inside a comment, a script string or
// an attribute value cannot match.
func offset(body []byte) int {
	z := html.NewTokenizer(bytes.NewReader(body))
	pos, chosen, decided := 0, 0, false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return chosen
		}
		pos += len(z.Raw())
		switch {
		case tt == html.DoctypeToken:
			chosen = pos
		case decided:
		case tt == html.CommentToken:
		case tt == html.TextToken:
			if strings.TrimLeft(string(z.Text()), " \t\r\n\f\ufeff") != "" {
				decided = true
			}
		case tt == html.StartTagToken || tt == html.SelfClosingTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "html":
				chosen = pos
			case "head":
				chosen, decided = pos, true
			default:
				decided = true
			}
		}
	}
}
