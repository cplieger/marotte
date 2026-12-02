package marotte

import (
	"encoding/json"
	"testing"
)

// The intercept text kiro-cli 3.x returns as a refused call's result, as recorded in real chats.
const (
	interceptHead = "Tool \"str_replace\" was intercepted by PreToolUse hooks before execution.\n\n" +
		"Each <HOOK_INSTRUCTION> block below is a separate request that you must address:\n\n"
	interceptTail = "\n\nThe tool was NOT executed. Address each hook instruction, then decide whether to proceed " +
		"with the original tool call, modify your approach, or take a different action. If the instructions show " +
		"an ExitCode that is not 0, it means that the hook failed and you should not process with the origin tool call."
)

func TestHookRefusalOf(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   *HookRefusal
	}{
		{
			name: "a guard that names itself",
			output: "Tool \"execute_bash\" was intercepted by PreToolUse hooks before execution.\n\n" +
				"Each <HOOK_INSTRUCTION> block below is a separate request that you must address:\n\n" +
				"destructive-guard: blocked [git-commit] a commit needs a landing marker\n" + interceptTail,
			want: &HookRefusal{
				Hook: "destructive-guard [git-commit]",
			},
		},
		{
			name:   "a guard whose message is prose",
			output: interceptHead + "Steering budget guard refused this write:\n- steering/access.md would load 409 words.\n" + interceptTail,
			want: &HookRefusal{
				Hook: "Steering budget guard refused this write",
			},
		},
		{
			name:   "a guard that gave no reason",
			output: interceptHead + "A PreToolUse hook blocked tool \"str_replace\" without giving a reason." + interceptTail,
			want:   &HookRefusal{},
		},
		{
			name: "instruction blocks wrapped in their tags",
			output: interceptHead + "<HOOK_INSTRUCTION>\ndestructive-guard: blocked [git-add-blind] stage explicit paths\n</HOOK_INSTRUCTION>\n" +
				"<HOOK_INSTRUCTION>\nseat guard: no seat\n</HOOK_INSTRUCTION>" + interceptTail,
			want: &HookRefusal{
				Hook: "destructive-guard [git-add-blind]",
			},
		},
		{name: "a non-zero exit", output: "Output:\n\n\nExit Code: 1\n"},
		{name: "a tool kiro-cli does not have", output: "Tool \"fs_append\" is not available"},
		{name: "the intercept text quoted mid-output", output: "log:\n" + interceptHead + "x" + interceptTail},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := HookRefusalOf(c.output)
			if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
				t.Errorf("HookRefusalOf = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestStampToolResult_HookRefusal(t *testing.T) {
	refused := interceptHead + "destructive-guard: blocked [git-commit] no marker" + interceptTail
	cases := []struct {
		name   string
		status ToolStatus
		output string
		want   bool
	}{
		{name: "a failed call a hook intercepted carries the refusal", status: ToolFailed, output: refused, want: true},
		{name: "a plain failure carries none", status: ToolFailed, output: "Output:\n\n\nExit Code: 1\n"},
		{name: "a completed read of the intercept text carries none", status: ToolCompleted, output: refused},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			call := &EntryToolCall{Title: "Run Command", Kind: ToolKindExecute, Status: ToolInProgress}
			res := &EntryToolResult{Status: c.status, Output: c.output}
			StampToolResult(res, call)
			if got := res.HookRefusal != nil; got != c.want {
				t.Errorf("HookRefusal = %+v, want set %v", res.HookRefusal, c.want)
			}
			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(raw, &wire); err != nil {
				t.Fatal(err)
			}
			if _, on := wire["hook_refusal"]; on != c.want {
				t.Errorf("wire hook_refusal present = %v, want %v", on, c.want)
			}
		})
	}
}
