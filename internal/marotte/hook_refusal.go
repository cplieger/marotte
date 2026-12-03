package marotte

import (
	"regexp"
	"strings"
)

// HookRefusal is a tool call a hook refused, read off kiro-cli's intercept text: the wire names no hook
// (kirodotdev/Kiro#11369, #12284), so Hook is what the hook's own message says it is. The refusal's full text is
// the call's own output, which the card shows as it shows any output.
type HookRefusal struct {
	// Hook names the refusing hook from its message's first line, empty when the hook gave no reason.
	Hook string `json:"hook,omitempty"`
}

var (
	// interceptHeadRE is kiro-cli's one intercept sentence, alone on the field's first line: only a PreToolUse hook
	// can stop a call before it runs.
	interceptHeadRE = regexp.MustCompile(`^Tool "([^"\n]*)" was intercepted by PreToolUse hooks before execution\.\n`)
	// guardNameRE is a guard that names itself and its rule ("destructive-guard: blocked [git-commit] ...").
	guardNameRE = regexp.MustCompile(`^([\w.-]+): blocked (\[[^\]\n]+\])`)
	noReasonRE  = regexp.MustCompile(`^A \w+ hook blocked tool "[^"]*" without giving a reason\.$`)
)

const (
	interceptPreamble = "Each <HOOK_INSTRUCTION> block below is a separate request that you must address:"
	// interceptFooter opens kiro-cli's closing paragraph, which always ends the intercept text.
	interceptFooter = "\n\nThe tool was NOT executed."
	hookBlockOpen   = "<HOOK_INSTRUCTION>"
	hookBlockClose  = "</HOOK_INSTRUCTION>"
	// hookNameMax bounds every hook label, in runes.
	hookNameMax = 80
)

// HookRefusalOf reads a hook refusal off one engine result field, with the tool its header names; nil unless the
// field is kiro-cli's whole intercept envelope: the header sentence alone on the first line and the closing paragraph
// last. The caller owns the failed-status, terminal and tool-identity checks.
func HookRefusalOf(text string) (refusal *HookRefusal, tool string) {
	m := interceptHeadRE.FindStringSubmatch(text)
	if m == nil {
		return nil, ""
	}
	cut := strings.LastIndex(text, interceptFooter)
	if cut < len(m[0])-1 || strings.Contains(text[cut+len(interceptFooter):], "\n\n") {
		return nil, ""
	}
	body := strings.TrimSpace(text[len(m[0]):cut])
	body = strings.TrimSpace(strings.TrimPrefix(body, interceptPreamble))
	if inner, ok := strings.CutPrefix(body, hookBlockOpen); ok {
		if block, _, closed := strings.Cut(inner, hookBlockClose); closed {
			body = strings.TrimSpace(block)
		}
	}
	return &HookRefusal{Hook: hookNameOf(body)}, m[1]
}

// hookNameOf is the refusing hook as its message's first line names it.
func hookNameOf(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	first = strings.TrimSpace(first)
	if m := guardNameRE.FindStringSubmatch(first); m != nil {
		return boundedLabel(m[1] + " " + m[2])
	}
	if noReasonRE.MatchString(first) {
		return ""
	}
	return boundedLabel(strings.TrimSuffix(first, ":"))
}

// boundedLabel is s cut to hookNameMax runes with an ellipsis, decoding no further than the cut.
func boundedLabel(s string) string {
	n, cut := 0, 0
	for i := range s {
		if n == hookNameMax-1 {
			cut = i
		}
		if n == hookNameMax {
			return s[:cut] + "…"
		}
		n++
	}
	return s
}
