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
	// interceptFooter is kiro-cli's closing paragraph, verbatim, which always ends the intercept text.
	interceptFooter = "\n\nThe tool was NOT executed. Address each hook instruction, then decide whether to proceed with " +
		"the original tool call, modify your approach, or take a different action. If the instructions show an " +
		"ExitCode that is not 0, it means that the hook failed and you should not process with the origin tool call."
	hookBlockOpen  = "<HOOK_INSTRUCTION>"
	hookBlockClose = "</HOOK_INSTRUCTION>"
	// hookNameMax bounds every hook label, in runes.
	hookNameMax = 80
)

// HookRefusalOf reads a hook refusal off one engine result field, with the tool its header names; nil unless the
// field is kiro-cli's whole intercept envelope: the header sentence alone on the first line, a non-empty hook
// message, and the closing paragraph verbatim at the end. The caller owns the failed-status, terminal and
// tool-identity checks.
func HookRefusalOf(field string) (refusal *HookRefusal, tool string) {
	// Trailing whitespace is the field's transport, not the envelope's: it is trimmed to validate only.
	text := strings.TrimRight(field, " \t\r\n")
	m := interceptHeadRE.FindStringSubmatch(text)
	if m == nil || !strings.HasSuffix(text, interceptFooter) || len(text)-len(interceptFooter) < len(m[0])-1 {
		return nil, ""
	}
	body := strings.TrimSpace(text[len(m[0])-1 : len(text)-len(interceptFooter)])
	body = strings.TrimSpace(strings.TrimPrefix(body, interceptPreamble))
	if inner, ok := strings.CutPrefix(body, hookBlockOpen); ok {
		if block, _, closed := strings.Cut(inner, hookBlockClose); closed {
			body = strings.TrimSpace(block)
		}
	}
	if body == "" {
		return nil, ""
	}
	return &HookRefusal{Hook: hookNameOf(body)}, m[1]
}

// InterceptedTool is the tool an intercept text's header names; false when text does not open with the header.
func InterceptedTool(text string) (string, bool) {
	m := interceptHeadRE.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// shellToolPrefix opens every kiro-cli shell tool's id (execute_bash, and its Windows sibling).
const shellToolPrefix = "execute_"

// InterceptFits reports whether an intercept naming named refuses a call the engine stamped toolID on, the transcript
// names toolName, or of kind when neither is known: a shell call's intercept names a shell tool, so a quoted edit
// intercept on a command card is not its refusal.
func InterceptFits(named, toolID, toolName string, kind ToolKind) bool {
	switch {
	case toolID != "":
		return named == toolID
	case toolName != "":
		return named == toolName
	case kind == ToolKindExecute:
		return strings.HasPrefix(named, shellToolPrefix)
	default:
		return true
	}
}

// hookNameOf is the refusing hook as its message's first line names it.
func hookNameOf(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	first = strings.TrimSpace(first)
	if m := guardNameRE.FindStringSubmatch(first); m != nil {
		return boundedLabel(m[1], " ", m[2])
	}
	if noReasonRE.MatchString(first) {
		return ""
	}
	return boundedLabel(strings.TrimSuffix(first, ":"))
}

// boundedLabel is parts joined and cut to hookNameMax runes with an ellipsis, copying and decoding no further than
// the cut.
func boundedLabel(parts ...string) string {
	var b strings.Builder
	n, cut := 0, 0
	for _, part := range parts {
		for _, r := range part {
			if n == hookNameMax-1 {
				cut = b.Len()
			}
			if n == hookNameMax {
				return b.String()[:cut] + "…"
			}
			b.WriteRune(r)
			n++
		}
	}
	return b.String()
}
