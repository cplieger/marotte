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
	// interceptHeadRE is kiro-cli's one intercept sentence: only a PreToolUse hook can stop a call before it runs.
	interceptHeadRE = regexp.MustCompile(`^Tool "[^"]*" was intercepted by PreToolUse hooks [^\n]*\n`)
	// guardNameRE is a guard that names itself and its rule ("destructive-guard: blocked [git-commit] ...").
	guardNameRE = regexp.MustCompile(`^([\w.-]+): blocked (\[[^\]\n]+\])`)
	noReasonRE  = regexp.MustCompile(`^A \w+ hook blocked tool "[^"]*" without giving a reason\.$`)
	// hookBlockRE is a tag-wrapped hook message; kiro-cli 3.x writes the messages bare.
	hookBlockRE = regexp.MustCompile(`(?s)<HOOK_INSTRUCTION>(.*?)</HOOK_INSTRUCTION>`)
)

const (
	interceptPreamble = "Each <HOOK_INSTRUCTION> block below is a separate request that you must address:"
	interceptEnd      = "\n\nThe tool was NOT executed."
	// hookNameMax bounds a hook name taken from prose, in runes.
	hookNameMax = 80
)

// HookRefusalOf reads a hook refusal off a failed call's output, nil when the output is not kiro-cli's intercept
// text from its first line.
func HookRefusalOf(output string) *HookRefusal {
	head := interceptHeadRE.FindString(output)
	if head == "" {
		return nil
	}
	body := output[len(head):]
	body, _, _ = strings.Cut(body, interceptEnd)
	body = strings.TrimSpace(body)
	body = strings.TrimSpace(strings.TrimPrefix(body, interceptPreamble))
	if first := hookBlockRE.FindStringSubmatch(body); first != nil {
		body = strings.TrimSpace(first[1])
	}
	return &HookRefusal{Hook: hookNameOf(body)}
}

// hookNameOf is the refusing hook as its message's first line names it.
func hookNameOf(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	first = strings.TrimSpace(first)
	if m := guardNameRE.FindStringSubmatch(first); m != nil {
		return m[1] + " " + m[2]
	}
	if noReasonRE.MatchString(first) {
		return ""
	}
	first = strings.TrimSuffix(first, ":")
	if r := []rune(first); len(r) > hookNameMax {
		return string(r[:hookNameMax-1]) + "…"
	}
	return first
}
