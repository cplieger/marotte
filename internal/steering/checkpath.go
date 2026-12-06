package steering

import (
	"errors"
	"fmt"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/sanitize"
)

// CheckPath reports why dir cannot be written verbatim into a generated document, or nil. The
// generator writes every directory New takes inside a Markdown code span, unchanged, so each must
// pass: a line break could forge a line kiro-cli treats as authoritative, a backtick close the
// span, and a hidden rune say something the reader cannot see.
func CheckPath(dir string) error {
	if !utf8.ValidString(dir) {
		return errors.New("is not valid UTF-8")
	}
	for _, r := range dir {
		if class := unfitClass(r); class != "" {
			return fmt.Errorf("holds %s, which the generated steering documents cannot carry", class)
		}
	}
	return nil
}

// unfitClass names the class of rune r that CheckPath refuses, or "": the class, never the rune, since the path is
// operator input.
func unfitClass(r rune) string {
	switch {
	case r == '`':
		return "a backtick"
	case unicode.IsControl(r):
		return "a control character"
	case unicode.In(r, unicode.Zl, unicode.Zp):
		return "a line or paragraph separator"
	case unicode.In(r, unicode.Cf) || sanitize.Unicode(string(r)) == "":
		return "an invisible formatting character"
	}
	return ""
}
