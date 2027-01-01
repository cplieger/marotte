package translate

// Dropping KAS's alternation placeholder from a say's head: ensureAlternatingMessages puts a fixed
// assistant message (turnlog.AlternationEchoOpener) after a prompt whose turn produced no reply, and a
// model can repeat it as the start of a later reply. It is never the model's words, so the head of
// every say is withheld while it could still be the placeholder, cut once it is one, and a carry that
// is only the placeholder is dropped at the seal (turnlog.SealDropsCarry).

import (
	"strings"

	"github.com/cplieger/marotte/internal/turnlog"
)

// couldBeAlternationEcho reports whether prose, a say's text so far, is placeholders and nothing else, the
// last of them finished or not.
func couldBeAlternationEcho(prose string) bool {
	prose = prose[turnlog.AlternationEchoLen(prose):]
	if len(prose) > turnlog.MaxAlternationEcho {
		return false
	}
	s := strings.TrimLeft(prose, echoSpace)
	opener := turnlog.AlternationEchoOpener
	if len(s) <= len(opener) {
		return strings.HasPrefix(opener, s)
	}
	return strings.HasPrefix(s, opener) && !strings.ContainsAny(s[len(opener):], "()")
}

// echoSpace is RE2's `\s`, which the placeholder's grammar trims around it.
const echoSpace = "\t\n\f\r "

// holdHeadEcho filters splitSteerAcks's output for a delta at its say's head: the say's first prose
// is withheld whole while it could still be the placeholder, and otherwise loses the placeholder it
// opens with and the whitespace after it. held stays a suffix of the input.
func holdHeadEcho(texts []string, held string) (out []string, stillHeld string) {
	last := len(texts) - 1
	for i, seg := range texts[:last] {
		if seg != "" {
			texts[i] = cutAlternationEcho(seg)
			return texts, held
		}
	}
	prose := texts[last] + held
	if couldBeAlternationEcho(prose) {
		texts[last] = ""
		return texts, prose
	}
	cut := cutAlternationEcho(prose)
	if len(cut) < len(held) {
		texts[last] = ""
		return texts, cut
	}
	texts[last] = cut[:len(cut)-len(held)]
	return texts, held
}

// cutAlternationEcho is s without the placeholders it opens with and the whitespace after them.
func cutAlternationEcho(s string) string {
	n := turnlog.AlternationEchoLen(s)
	if n == 0 {
		return s
	}
	return strings.TrimLeft(s[n:], echoSpace)
}

// filterText is the text filter both the live fold and the replay projection run: steer ack markers
// lifted out, and at a say's head (head) the placeholder dropped.
func filterText(head bool, carry, incoming string) (texts []string, acks []steerAck, held string) {
	texts, acks, held = splitSteerAcks(carry, incoming)
	if head {
		texts, held = holdHeadEcho(texts, held)
	}
	return texts, acks, held
}
