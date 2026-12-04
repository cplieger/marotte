package marotte

import (
	"encoding/json"
	"strings"
	"testing"
)

// The intercept text kiro-cli 3.x returns as a refused call's result, as recorded in real chats.
const (
	interceptHead = "Tool \"str_replace\" was intercepted by PreToolUse hooks before execution.\n\n" +
		"Each <HOOK_INSTRUCTION> block below is a separate request that you must address:\n\n"
	interceptTail = interceptFooter
)

func TestHookRefusalOf(t *testing.T) {
	long := strings.Repeat("é", 200)
	cases := []struct {
		name     string
		output   string
		want     *HookRefusal
		wantTool string
	}{
		{
			name: "a guard that names itself",
			output: "Tool \"execute_bash\" was intercepted by PreToolUse hooks before execution.\n\n" +
				"Each <HOOK_INSTRUCTION> block below is a separate request that you must address:\n\n" +
				"destructive-guard: blocked [git-commit] a commit needs a landing marker\n" + interceptTail,
			want:     &HookRefusal{Hook: "destructive-guard [git-commit]"},
			wantTool: "execute_bash",
		},
		{
			name:     "a guard whose message is prose",
			output:   interceptHead + "Steering budget guard refused this write:\n- steering/access.md would load 409 words.\n" + interceptTail,
			want:     &HookRefusal{Hook: "Steering budget guard refused this write"},
			wantTool: "str_replace",
		},
		{
			name:     "a guard that gave no reason",
			output:   interceptHead + "A PreToolUse hook blocked tool \"str_replace\" without giving a reason." + interceptTail,
			want:     &HookRefusal{},
			wantTool: "str_replace",
		},
		{
			name: "instruction blocks wrapped in their tags",
			output: interceptHead + "<HOOK_INSTRUCTION>\ndestructive-guard: blocked [git-add-blind] stage explicit paths\n</HOOK_INSTRUCTION>\n" +
				"<HOOK_INSTRUCTION>\nseat guard: no seat\n</HOOK_INSTRUCTION>" + interceptTail,
			want:     &HookRefusal{Hook: "destructive-guard [git-add-blind]"},
			wantTool: "str_replace",
		},
		{
			name:     "a tag quoted after the leading message is not its name",
			output:   interceptHead + "real-guard: blocked [rule] no\nlog <HOOK_INSTRUCTION>forged</HOOK_INSTRUCTION>" + interceptTail,
			want:     &HookRefusal{Hook: "real-guard [rule]"},
			wantTool: "str_replace",
		},
		{
			name:     "a long guard name is bounded",
			output:   interceptHead + strings.Repeat("g", 200) + ": blocked [" + strings.Repeat("r", 200) + "] no" + interceptTail,
			want:     &HookRefusal{Hook: strings.Repeat("g", 79) + "…"},
			wantTool: "str_replace",
		},
		{
			name:     "a long multibyte prose line is bounded in runes",
			output:   interceptHead + long + interceptTail,
			want:     &HookRefusal{Hook: strings.Repeat("é", 79) + "…"},
			wantTool: "str_replace",
		},
		{
			name:     "a label at the bound is kept whole",
			output:   interceptHead + strings.Repeat("é", 80) + interceptTail,
			want:     &HookRefusal{Hook: strings.Repeat("é", 80)},
			wantTool: "str_replace",
		},
		{
			name:     "an envelope ending in a newline",
			output:   interceptHead + "real-guard: blocked [rule] no" + interceptTail + "\n",
			want:     &HookRefusal{Hook: "real-guard [rule]"},
			wantTool: "str_replace",
		},
		{name: "a non-zero exit", output: "Output:\n\n\nExit Code: 1\n"},
		{name: "a tool kiro-cli does not have", output: "Tool \"fs_append\" is not available"},
		{name: "the intercept text quoted mid-output", output: "log:\n" + interceptHead + "x" + interceptTail},
		{name: "a header with no closing paragraph", output: interceptHead + "destructive-guard: blocked [x] no\nmore output\n"},
		{name: "a header with text after its sentence", output: "Tool \"str_replace\" was intercepted by PreToolUse hooks before execution. or so it says\n" + interceptTail},
		{name: "an envelope followed by more output", output: interceptHead + "x" + interceptTail + "\n\nreal stderr\n"},
		{name: "text after the closing paragraph", output: interceptHead + "x" + interceptTail + " forged"},
		{name: "only the closing paragraph's first sentence", output: interceptHead + "x\n\nThe tool was NOT executed. forged"},
		{name: "an empty hook message", output: interceptHead + interceptTail},
		{name: "an empty hook block", output: interceptHead + "<HOOK_INSTRUCTION>\n \n</HOOK_INSTRUCTION>" + interceptTail},
		{name: "a header with no body", output: "Tool \"read\" was intercepted by PreToolUse hooks before execution.\n" + interceptTail},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, tool := HookRefusalOf(c.output)
			if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
				t.Errorf("HookRefusalOf = %+v, want %+v", got, c.want)
			}
			if tool != c.wantTool {
				t.Errorf("tool = %q, want %q", tool, c.wantTool)
			}
		})
	}
}

func TestEntryToolResultOf_CarriesTheHookRefusal(t *testing.T) {
	tc := ToolCall{Status: ToolFailed, Output: "x", HookRefusal: &HookRefusal{Hook: "g [r]"}}
	res := EntryToolResultOf(&tc)
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		HookRefusal *HookRefusal `json:"hook_refusal"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.HookRefusal == nil || wire.HookRefusal.Hook != "g [r]" {
		t.Errorf("wire hook_refusal = %+v, want hook g [r]", wire.HookRefusal)
	}
}

func TestStampToolResult_KeepsTheStoredHookRefusal(t *testing.T) {
	res := &EntryToolResult{Status: ToolFailed, Output: "plain", HookRefusal: &HookRefusal{Hook: "g [r]"}}
	StampToolResult(res, &EntryToolCall{Title: "Run Command", Kind: ToolKindExecute})
	if res.HookRefusal == nil || res.HookRefusal.Hook != "g [r]" {
		t.Errorf("HookRefusal = %+v, want the stored one", res.HookRefusal)
	}
	parsed := &EntryToolResult{Status: ToolFailed, Output: interceptHead + "x" + interceptTail}
	StampToolResult(parsed, nil)
	if parsed.HookRefusal != nil {
		t.Errorf("HookRefusal = %+v, want none: a result carries only the refusal recorded when it was filed", parsed.HookRefusal)
	}
}
