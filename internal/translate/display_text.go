package translate

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/cplieger/go/textsafe"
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

// decisionText is displayText for a surface a person decides on: what does not show as itself stands there as its code
// point (markHidden), so what they read is what they allow. A line feed or tab is a space.
func decisionText(s string) string {
	return textsafe.SanitizeSingleLineBounded(markHidden(strings.NewReplacer("\r\n", " ", "\n", " ", "\t", " ").Replace(s)), maxDisplayTextBytes)
}

// displayLines is decisionText's multi-line twin for a command: LF survives because a shell runs each line as its own
// command, so folding it would show two commands as one, and a tab stays. CRLF becomes LF. Uncapped: the caller bounds it.
func displayLines(s string) string { return markHidden(strings.ReplaceAll(s, "\r\n", "\n")) }

// markHidden writes each character that does not show as itself as its code point, "<U+202E>": controls but LF and tab,
// direction and zero-width characters, every space but the plain one, fillers, tags and private use. The two that only
// join or colour an emoji stay beside one, since it shows them. The page's twin is hidden-chars.ts.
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
	return r != ' ' && r != '\n' && r != '\t' &&
		unicode.In(r, unicode.C, unicode.Z, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}

// inEmoji reports a colour selector right after a symbol, or a joiner between two.
func inEmoji(runes []rune, i int) bool {
	if i == 0 {
		return false
	}
	const colour, joiner = '\ufe0f', '\u200d'
	before := unicode.IsSymbol(runes[i-1])
	switch runes[i] {
	case colour:
		return before
	case joiner:
		return (before || runes[i-1] == colour) && i+1 < len(runes) && unicode.IsSymbol(runes[i+1])
	}
	return false
}
