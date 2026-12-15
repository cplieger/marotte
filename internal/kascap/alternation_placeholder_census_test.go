package kascap

import (
	"regexp"
	"testing"

	"github.com/cplieger/marotte/internal/turnlog"
)

// alternationPlaceholderRe is the assistant message KAS's ensureAlternatingMessages inserts,
// `G2r={assistantResponseMessage:{content:hGl}}`; group 1 names the constant holding its text.
var alternationPlaceholderRe = shortRe(
	identStart + jsIdent + `=\{assistantResponseMessage:\{content:(` + jsIdent + `)\}\}`,
)

// alternationPlaceholders answers the text of every placeholder constant src declares, and how many
// placeholder messages it found.
func alternationPlaceholders(t *testing.T, src string) (texts []string, messages int) {
	t.Helper()
	ms := allSubmatches(src, findAround(alternationPlaceholderRe, `={assistantResponseMessage:{content:`, src))
	for _, m := range ms {
		declRe := shortRe(identStart + regexp.QuoteMeta(m[1]) + `=("(?:[^"\\]|\\.)*")`)
		decls := allSubmatches(src, findAround(declRe, m[1]+`="`, src))
		if len(decls) != 1 {
			t.Fatalf("found %d string declarations of %s, want exactly 1", len(decls), m[1])
		}
		text, ok := jsStaticString(jsToken{text: decls[0][1], kind: jsString})
		if !ok {
			t.Fatalf("cannot decode %s's string %s", m[1], decls[0][1])
		}
		texts = append(texts, text)
	}
	return texts, len(ms)
}

func TestAlternationPlaceholderExtractor(t *testing.T) {
	src := `mGl="x";hGl="(No assistant response was recorded. Inserted \u2014 not a reply.)",` +
		`G2r={assistantResponseMessage:{content:hGl}},nhGl="(other)"`
	texts, n := alternationPlaceholders(t, src)
	if n != 1 || len(texts) != 1 {
		t.Fatalf("found %d placeholders (%q), want 1", n, texts)
	}
	if want := "(No assistant response was recorded. Inserted \u2014 not a reply.)"; texts[0] != want {
		t.Errorf("placeholder text is %q, want %q", texts[0], want)
	}
}

// TestAlternationPlaceholderMatchesBundle pins the premise of turnlog's placeholder grammar: the
// pinned bundle declares one placeholder, and IsAlternationEcho accepts its text.
func TestAlternationPlaceholderMatchesBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		texts, n := alternationPlaceholders(t, b.src)
		if n != 1 {
			t.Fatalf("found %d assistantResponseMessage placeholders, want exactly 1; re-anchor on ensureAlternatingMessages", n)
		}
		if !turnlog.IsAlternationEcho(texts[0]) {
			t.Errorf("turnlog.IsAlternationEcho refuses KAS's placeholder %q, so a model repeating it shows it", texts[0])
		}
	})
}
