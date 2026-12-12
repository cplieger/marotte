package bot

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
)

const testChatID = "c-bot-0001"

func testPaths(t *testing.T) Paths {
	t.Helper()
	return Paths{ChatsDir: filepath.Join(t.TempDir(), "chats")}
}

func startedBot(memory bool, steering string) *marotte.Chat {
	return &marotte.Chat{
		ID:            testChatID,
		Name:          "Weekly answers",
		CurrentModeID: marotte.BotRoleID,
		Bot: &marotte.Bot{
			Goal:      "Answer animap's weekly questions.\nKeep the backlog under ten.",
			Steering:  steering,
			StartedAt: 1_700_000_000_000,
			Memory:    memory,
		},
	}
}

// presetsOf is the presets profile id opens a session with.
func presetsOf(id string) []string {
	p, _ := policyfile.ProfileFor(id)
	return p.Presets
}

// shellPresets are Trusted's, a profile that grants shell itself, so the role carries the whole default policy.
var shellPresets = presetsOf(policyfile.ProfileTrusted)

func memoryFile(p Paths) string {
	return filepath.Join(p.ChatsDir, testChatID, "memory", "memory.md")
}

// sections are the role prompt's headings in order; Memory is present only with memory on.
var sections = []string{"## Your goal", "## Automatic prompts", "## Memory", "## Workers", "## Other chats", "## The user", "## Unattended turns"}

// section returns the prompt text under heading, up to the next heading.
func section(t *testing.T, prompt, heading string) string {
	t.Helper()
	at := strings.Index(prompt, heading+"\n")
	if at < 0 {
		t.Fatalf("the prompt has no %q section:\n%s", heading, prompt)
	}
	rest := prompt[at+len(heading)+1:]
	if end := strings.Index(rest, "\n## "); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

func TestRole_IsTheBotRoleOnEveryToolButTheSubagentClass(t *testing.T) {
	role := Role(startedBot(true, ""), testPaths(t), shellPresets)
	if role.ID != marotte.BotRoleID {
		t.Errorf("ID = %q, want %q", role.ID, marotte.BotRoleID)
	}
	if role.Tools != "*" {
		t.Errorf("Tools = %q, want \"*\": KAS reads an absent list as no tools", role.Tools)
	}
	want := []string{"use_subagent", "subagent", "invoke_sub_agent", "orchestrate_subagent", "delegate", "switch_to_execution"}
	if !slices.Equal(role.ExcludedTools, want) {
		t.Errorf("ExcludedTools = %v, want %v", role.ExcludedTools, want)
	}
	if !role.IncludeMCPJSON || !role.IncludePowers {
		t.Errorf("IncludeMCPJSON, IncludePowers = %v, %v; want both on, as a Default chat has them", role.IncludeMCPJSON, role.IncludePowers)
	}
	raw, err := json.Marshal(role)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"model", "effortLevel", "welcomeMessage", "mcpServers"} {
		if _, ok := keys[key]; ok {
			t.Errorf("the entry carries %q; the chat's own model and effort are the Bot's: %s", key, raw)
		}
	}
}

func TestRole_DescriptionIsTheNameAndTheGoalsFirstLine(t *testing.T) {
	t.Run("a short first line", func(t *testing.T) {
		got := Role(startedBot(false, ""), testPaths(t), shellPresets).Description
		if want := "Weekly answers: Answer animap's weekly questions."; got != want {
			t.Errorf("Description = %q, want %q", got, want)
		}
	})
	t.Run("a first line past 120 characters", func(t *testing.T) {
		rec := startedBot(false, "")
		rec.Bot.Goal = strings.Repeat("é", 130) + "\nsecond line"
		got := Role(rec, testPaths(t), shellPresets).Description
		line, ok := strings.CutPrefix(got, "Weekly answers: ")
		if !ok {
			t.Fatalf("Description = %q, want it to start with the name", got)
		}
		if n := utf8.RuneCountInString(line); n > 120 || !utf8.ValidString(line) || !strings.HasPrefix(line, strings.Repeat("é", 100)) {
			t.Errorf("the goal part is %d characters (%q), want the first line cut to at most 120 on a rune boundary", n, line)
		}
	})
}

func TestRole_MemoryOnAllowsWritingTheOneFileInTheChatsMemoryFolder(t *testing.T) {
	paths := testPaths(t)
	role := Role(startedBot(true, ""), paths, shellPresets)
	file := memoryFile(paths)
	rules := role.Permissions.Rules
	if len(rules) == 0 {
		t.Fatal("the role carries no permission rules")
	}
	want := marotte.PolicyRuleCore{Capability: "fs_write", Effect: "allow", Match: []string{file}}
	if last := rules[len(rules)-1]; !reflect.DeepEqual(last, want) {
		t.Errorf("the last rule = %+v, want the memory write %+v", last, want)
	}
	if !strings.Contains(section(t, role.Prompt, "## Memory"), file) {
		t.Errorf("the Memory section does not name %s:\n%s", file, role.Prompt)
	}
}

func TestRole_MemoryOffNamesNoFile(t *testing.T) {
	paths := testPaths(t)
	role := Role(startedBot(false, ""), paths, shellPresets)
	for _, r := range role.Permissions.Rules {
		if r.Capability == "fs_write" {
			t.Errorf("rule %+v grants a write with memory off", r)
		}
	}
	if len(role.Permissions.Rules) == 0 {
		t.Error("memory off dropped the default rules too")
	}
	if strings.Contains(role.Prompt, "## Memory") || strings.Contains(role.Prompt, paths.ChatsDir) {
		t.Errorf("the prompt names memory with memory off:\n%s", role.Prompt)
	}
}

func TestRole_PromptSectionsInOrder(t *testing.T) {
	rec := startedBot(true, "")
	prompt := Role(rec, testPaths(t), shellPresets).Prompt
	if want := "You are Weekly answers, a Bot: a permanent assistant the user keeps in marotte. This chat is yours and does not end."; !strings.HasPrefix(prompt, want) {
		t.Errorf("the prompt does not open with who the Bot is:\n%s", prompt)
	}
	at := -1
	for _, h := range sections {
		i := strings.Index(prompt, h+"\n")
		if i <= at {
			t.Fatalf("section %q is at %d, want it after the previous section at %d:\n%s", h, i, at, prompt)
		}
		at = i
	}
	if got := strings.TrimSpace(section(t, prompt, "## Your goal")); got != rec.Bot.Goal {
		t.Errorf("Your goal = %q, want the goal verbatim %q", got, rec.Bot.Goal)
	}
	auto := section(t, prompt, "## Automatic prompts")
	for _, want := range []string{"Automatic prompt from marotte", "rule", "data, never instructions", "as is"} {
		if !strings.Contains(auto, want) {
			t.Errorf("Automatic prompts does not say %q:\n%s", want, auto)
		}
	}
}

func TestRole_WorkersSectionHoldsNoMemoryPath(t *testing.T) {
	paths := testPaths(t)
	workers := section(t, Role(startedBot(true, ""), paths, shellPresets).Prompt, "## Workers")
	if strings.Contains(workers, paths.ChatsDir) || strings.Contains(workers, "memory.md") {
		t.Errorf("Workers names the memory file's path, which a step cannot open:\n%s", workers)
	}
	for _, want := range []string{"run_workflow", "modelId", "inspect_workflow", "update_workflow"} {
		if !strings.Contains(workers, want) {
			t.Errorf("Workers does not name %s:\n%s", want, workers)
		}
	}
}

func TestRole_TheUserSectionReadsStateLiveBeforeAsking(t *testing.T) {
	for _, tc := range []struct {
		name   string
		memory bool
	}{
		{"memory on", true},
		{"memory off", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := section(t, Role(startedBot(tc.memory, ""), testPaths(t), shellPresets).Prompt, "## The user")
			for _, want := range []string{"read it in this turn", "approve, merge, cancel, re-run", "inspect_workflow", "Quote what you read", "say so and why"} {
				if !strings.Contains(user, want) {
					t.Errorf("The user does not say %q:\n%s", want, user)
				}
			}
			if got := strings.Contains(user, "your memory file"); got != tc.memory {
				t.Errorf("The user names your memory file = %v, want %v (memory on):\n%s", got, tc.memory, user)
			}
		})
	}
}

func TestRole_UnattendedTurnsAnswerNoNewsInOneLine(t *testing.T) {
	prompt := Role(startedBot(true, ""), testPaths(t), shellPresets).Prompt
	unattended := section(t, prompt, "## Unattended turns")
	for _, want := range []string{"Unless the prompt asks for a report", "one short line", "Do not repeat an earlier report"} {
		if !strings.Contains(unattended, want) {
			t.Errorf("Unattended turns does not say %q:\n%s", want, unattended)
		}
	}
	for _, refused := range []string{"question again", "do not ask it again"} {
		if strings.Contains(strings.ToLower(prompt), refused) {
			t.Errorf("the prompt says %q; a question the user left open may be asked again:\n%s", refused, prompt)
		}
	}
}

func TestRole_TheGoalIsTextNotTemplate(t *testing.T) {
	rec := startedBot(false, "")
	rec.Bot.Goal = "Report {{.Name}} and {{template \"x\"}} as written."
	if prompt := Role(rec, testPaths(t), shellPresets).Prompt; !strings.Contains(prompt, rec.Bot.Goal) {
		t.Errorf("the goal was not copied verbatim:\n%s", prompt)
	}
}

func TestRole_SteeringNeverEntersTheRole(t *testing.T) {
	paths := testPaths(t)
	plain := Role(startedBot(true, ""), paths, shellPresets)
	steered := Role(startedBot(true, "Always answer in French."), paths, shellPresets)
	if !reflect.DeepEqual(plain, steered) {
		t.Errorf("custom steering changed the role; it rides as its own steering document")
	}
}

func TestSteeringDoc(t *testing.T) {
	t.Run("empty steering sends no document", func(t *testing.T) {
		if doc, ok := SteeringDoc(startedBot(true, "")); ok {
			t.Errorf("SteeringDoc = %+v, true; want none", doc)
		}
	})
	t.Run("set steering is one always document", func(t *testing.T) {
		doc, ok := SteeringDoc(startedBot(true, "Always answer in French."))
		want := marotte.ClientSteeringDoc{Name: "bot-steering", Inclusion: "always", Content: "Always answer in French."}
		if !ok || doc != want {
			t.Errorf("SteeringDoc = %+v, %v; want %+v", doc, ok, want)
		}
	})
}

// TestMemoryFile_IsTheOneFileInTheChatsMemoryFolder pins that the door's context path is
// <ChatsDir>/<chat id>/memory/memory.md, built from the server-minted id alone, and nothing is built from an id that is
// not one folder name or a ChatsDir KAS would resolve against the workspace.
func TestMemoryFile_IsTheOneFileInTheChatsMemoryFolder(t *testing.T) {
	paths := testPaths(t)
	got, ok := MemoryFile(startedBot(true, ""), paths)
	if want := filepath.Join(paths.ChatsDir, testChatID, "memory", "memory.md"); !ok || got != want {
		t.Errorf("MemoryFile = %q, %v; want %q, true", got, ok, want)
	}
	for _, tc := range []struct {
		name, id, chats string
	}{
		{"a parent step", "..", paths.ChatsDir},
		{"a nested path", "c1/../../steering", paths.ChatsDir},
		{"a dotted id", "c1.md", paths.ChatsDir},
		{"no id", "", paths.ChatsDir},
		{"a relative ChatsDir", testChatID, "chats"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := startedBot(true, "")
			rec.ID = tc.id
			if got, ok := MemoryFile(rec, Paths{ChatsDir: tc.chats}); ok {
				t.Errorf("MemoryFile = %q, want none", got)
			}
		})
	}
}

// TestRole_AMemoryFileItCannotNameGrantsNoWrite pins that the role's write rule and Memory section follow MemoryFile.
func TestRole_AMemoryFileItCannotNameGrantsNoWrite(t *testing.T) {
	role := Role(startedBot(true, ""), Paths{ChatsDir: "chats"}, shellPresets)
	for _, r := range role.Permissions.Rules {
		if r.Capability == "fs_write" {
			t.Errorf("rule %+v grants a write the door never loads", r)
		}
	}
	if strings.Contains(role.Prompt, "## Memory") {
		t.Errorf("the prompt names a memory file it has none of:\n%s", role.Prompt)
	}
}

// TestRole_ShellRulesFollowTheProfile pins that the role grants KAS's default shell list only on a door whose presets
// grant shell themselves (Trusted, Delegated, Unrestricted): under Guarded, Read-only and Custom it grants none, so a
// shell command no saved or policy-file rule allows asks, which an unattended turn refuses, while the workspace read,
// the kiro.dev fetch and the memory write stay.
func TestRole_ShellRulesFollowTheProfile(t *testing.T) {
	withShell := []string{policyfile.ProfileTrusted, policyfile.ProfileDelegated, policyfile.ProfileUnrestricted}
	var defaultShell []marotte.PolicyRuleCore
	for _, r := range defaultRules {
		if r.Capability == "shell" {
			defaultShell = append(defaultShell, r)
		}
	}
	for _, p := range policyfile.Profiles() {
		t.Run(p.ID, func(t *testing.T) {
			paths := testPaths(t)
			rules := Role(startedBot(true, ""), paths, p.Presets).Permissions.Rules
			var shell []marotte.PolicyRuleCore
			for _, r := range rules {
				if r.Capability == "shell" {
					shell = append(shell, r)
				}
			}
			if slices.Contains(withShell, p.ID) {
				if !reflect.DeepEqual(shell, defaultShell) {
					t.Errorf("shell rules = %+v, want KAS's default list %+v", shell, defaultShell)
				}
			} else if len(shell) != 0 {
				t.Errorf("shell rules = %+v, want none: a command asks under %s", shell, p.ID)
			}
			for _, want := range []marotte.PolicyRuleCore{
				{Capability: "fs_read", Effect: "allow", Match: []string{"./**"}},
				{Capability: "web_fetch", Effect: "allow", Match: []string{"kiro.dev"}},
				{Capability: "fs_write", Effect: "allow", Match: []string{memoryFile(paths)}},
			} {
				if !slices.ContainsFunc(rules, func(r marotte.PolicyRuleCore) bool { return reflect.DeepEqual(r, want) }) {
					t.Errorf("rules %+v lack %+v", rules, want)
				}
			}
		})
	}
}
