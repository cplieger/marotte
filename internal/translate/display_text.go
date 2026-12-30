package translate

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/cplieger/go/core/textsafe"
)

// maxDisplayTextBytes bounds one upstream string on its way to a banner, card or tooltip:
// nothing on the wire bounds them. Above the widest legitimate value measured (303 bytes),
// below the point where one card pushes the dock off screen.
const maxDisplayTextBytes = 512

// displayText prepares one upstream string for a single-line human-read surface: textsafe's
// single-line preset, capped on a rune boundary. The preset REPLACES controls, Bidi_Control
// runes and separators with a space, so a deception becomes visible rather than vanishing;
// sanitize.Output (which deletes) is wrong here. The one cost: mixed-script labels relying on
// explicit direction marks lose them. Sibling: auth.identityText.
func displayText(s string) string {
	return textsafe.SanitizeSingleLineBounded(s, maxDisplayTextBytes)
}

// displayLines is displayText's multi-line twin: LF stays, CRLF becomes LF. Uncapped: the caller bounds it.
func displayLines(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && textsafe.IsUnsafeSingleLine(r) {
			return ' '
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
}

// decisionText is displayText for a surface a person decides on: what does not show as itself stands there as its code
// point (markHidden), so what they read is what they allow. A line feed or tab is a space.
func decisionText(s string) string {
	return textsafe.SanitizeSingleLineBounded(markHidden(strings.NewReplacer("\n", " ", "\t", " ").Replace(s)), maxDisplayTextBytes)
}

// decisionPath is decisionText for a path, where a line feed or tab is one more character that hides.
func decisionPath(s string) string {
	marked := strings.NewReplacer("\n", "<U+000A>", "\t", "<U+0009>").Replace(markHidden(s))
	return textsafe.SanitizeSingleLineBounded(marked, maxDisplayTextBytes)
}

// markHidden writes each character that does not show as itself as its code point, "<U+202E>": controls, direction and
// zero-width characters, every space but the plain one, blanks, tags and private use. LF and tab stay: a shell runs each
// line as its own command, so folding LF would show two as one. The two that only join or colour an emoji stay beside
// one, since it shows them. The page's twin is hidden-chars.ts.
func markHidden(s string) string {
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		if hiddenRune(r) && !inEmoji(runes, i) {
			fmt.Fprintf(&b, "<U+%04X>", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hiddenRune(r rune) bool {
	const brailleBlank = '\u2800'
	return r != ' ' && r != '\n' && r != '\t' && (r == brailleBlank ||
		unicode.In(r, unicode.C, unicode.Z, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point))
}

// pictured reports a symbol beyond those of a keyboard, whose `~`, `$` and `>` a shell reads.
func pictured(r rune) bool { return r > unicode.MaxASCII && unicode.IsSymbol(r) }

// inEmoji reports a colour selector right after a pictured symbol, or a joiner between two, the first with its colour
// or without.
func inEmoji(runes []rune, i int) bool {
	const colour, joiner = '\ufe0f', '\u200d'
	if i == 0 {
		return false
	}
	switch runes[i] {
	case colour:
		return pictured(runes[i-1])
	case joiner:
		return (pictured(runes[i-1]) || inEmoji(runes, i-1)) && i+1 < len(runes) && pictured(runes[i+1])
	}
	return false
}
