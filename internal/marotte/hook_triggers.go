package marotte

import (
	"slices"
	"strings"
)

// The hook trigger vocabulary: the sixteen canonical trigger names, the spellings marotte accepts
// for each (case-folded), and what each trigger's matcher tests.

// HookMatcherSubject is what a trigger's matcher is tested against, and it is
// the fact that decides whether a matcher means anything for that trigger.
//
// The six values mirror KAS's own matcherSubjectForTrigger, spelling included,
// and TestHookTriggersMatchBundle pins them to the bundle. Keeping the spellings
// identical is deliberate: the classification is upstream's, so a divergence here
// would be marotte inventing a rule and attributing it to KAS.
type HookMatcherSubject string

const (
	// HookMatcherSubjectToolName means the matcher is tested against the tool
	// (its name, shell alias or tags; KAS owns that grammar). A hook with no
	// matcher runs on every tool call, which is legitimate and worth saying out
	// loud rather than refusing.
	HookMatcherSubjectToolName HookMatcherSubject = "toolName"
	// hookMatcherSubjectFilePath means the matcher is tested against the file
	// PATH. A matcher here is fully effective, so neither presence nor absence
	// is a defect.
	hookMatcherSubjectFilePath HookMatcherSubject = "filePath"
	// HookMatcherSubjectAgentName means the matcher is tested against the name
	// of the sub-agent that stopped; KAS reads `*` as every sub-agent.
	HookMatcherSubjectAgentName HookMatcherSubject = "agentName"
	// HookMatcherSubjectReason means the matcher is tested against why the
	// context is being compacted, KAS's compaction reason; KAS reads `*` as every reason.
	HookMatcherSubjectReason HookMatcherSubject = "reason"
	// HookMatcherSubjectSessionType means the matcher names the sessions the hook runs in: an object,
	// `{"session_type": "main"}` or a list of `main`, `subagent` and `workflow_step`. Without one the hook runs in
	// main chats alone, and a text matcher is IGNORED.
	HookMatcherSubjectSessionType HookMatcherSubject = "sessionType"
	// HookMatcherSubjectNone means the trigger carries nothing to match on, so a
	// matcher is IGNORED. Upstream warns to its own log and tells no client, which
	// is why marotte badges the pairing on the Hooks tab.
	HookMatcherSubjectNone HookMatcherSubject = "none"
)

// The sixteen canonical trigger names, as KAS's hook loader spells them.
//
// Constants rather than repeated literals because the spelling table below points
// many spellings at ONE canonical name, and that is the file's invariant: a typo
// in an alias would otherwise mint a silent seventeenth trigger that KAS then drops.
// Unexported — nothing outside this package names a trigger, it normalizes one.
const (
	triggerSessionStart      = "SessionStart"
	triggerSessionEnd        = "SessionEnd"
	triggerStop              = "Stop"
	triggerSubagentStop      = "SubagentStop"
	triggerPreToolUse        = "PreToolUse"
	triggerPermissionRequest = "PermissionRequest"
	triggerPostToolUse       = "PostToolUse"
	triggerPreTaskExec       = "PreTaskExec"
	triggerPostTaskExec      = "PostTaskExec"
	triggerUserPromptSubmit  = "UserPromptSubmit"
	triggerPostFileCreate    = "PostFileCreate"
	triggerPostFileSave      = "PostFileSave"
	triggerPostFileDelete    = "PostFileDelete"
	triggerPreCompact        = "PreCompact"
	triggerPostCompact       = "PostCompact"
	triggerManual            = "Manual"
)

// triggerFacts is what marotte reads off one canonical trigger.
type triggerFacts struct {
	subject HookMatcherSubject
	// commandOnly is a trigger whose agent-action hooks KAS never runs.
	commandOnly bool
}

// triggerTable gives each canonical trigger its facts, so an alias, which names a canonical
// trigger, cannot disagree about one. The set is CLOSED, which makes the pairing check total
// (TestEveryCanonicalTriggerHasASubject).
var triggerTable = map[string]triggerFacts{
	triggerSessionStart:      {subject: HookMatcherSubjectSessionType},
	triggerSessionEnd:        {subject: HookMatcherSubjectSessionType, commandOnly: true},
	triggerStop:              {subject: HookMatcherSubjectNone},
	triggerSubagentStop:      {subject: HookMatcherSubjectAgentName, commandOnly: true},
	triggerPreToolUse:        {subject: HookMatcherSubjectToolName},
	triggerPermissionRequest: {subject: HookMatcherSubjectToolName, commandOnly: true},
	triggerPostToolUse:       {subject: HookMatcherSubjectToolName},
	triggerPreTaskExec:       {subject: HookMatcherSubjectNone},
	triggerPostTaskExec:      {subject: HookMatcherSubjectNone},
	triggerUserPromptSubmit:  {subject: HookMatcherSubjectNone},
	triggerPostFileCreate:    {subject: hookMatcherSubjectFilePath},
	triggerPostFileSave:      {subject: hookMatcherSubjectFilePath},
	triggerPostFileDelete:    {subject: hookMatcherSubjectFilePath},
	triggerPreCompact:        {subject: HookMatcherSubjectReason},
	triggerPostCompact:       {subject: HookMatcherSubjectReason},
	triggerManual:            {subject: HookMatcherSubjectNone},
}

// hookTriggerNames maps trigger spellings (canonical names plus v2 / Kiro-IDE camelCase
// aliases), lowercased for lookup, to the canonical trigger.
var hookTriggerNames = map[string]string{
	// Canonical PascalCase names (self-map via their lowercase key).
	"sessionstart":      triggerSessionStart,
	"sessionend":        triggerSessionEnd,
	"stop":              triggerStop,
	"subagentstop":      triggerSubagentStop,
	"pretooluse":        triggerPreToolUse,
	"permissionrequest": triggerPermissionRequest,
	"posttooluse":       triggerPostToolUse,
	"pretaskexec":       triggerPreTaskExec,
	"posttaskexec":      triggerPostTaskExec,
	"userpromptsubmit":  triggerUserPromptSubmit,
	"postfilecreate":    triggerPostFileCreate,
	"postfilesave":      triggerPostFileSave,
	"postfiledelete":    triggerPostFileDelete,
	"precompact":        triggerPreCompact,
	"postcompact":       triggerPostCompact,
	"manual":            triggerManual,
	// v2 / Kiro-IDE camelCase aliases.
	"agentstop":         triggerStop,
	"promptsubmit":      triggerUserPromptSubmit,
	"userprompt":        triggerUserPromptSubmit,
	"pretaskexecution":  triggerPreTaskExec,
	"posttaskexecution": triggerPostTaskExec,
	"filecreate":        triggerPostFileCreate,
	"filecreated":       triggerPostFileCreate,
	"filesave":          triggerPostFileSave,
	"filesaved":         triggerPostFileSave,
	"fileedit":          triggerPostFileSave,
	"fileedited":        triggerPostFileSave,
	"filedelete":        triggerPostFileDelete,
	"filedeleted":       triggerPostFileDelete,
	"usertriggered":     triggerManual,
	// Two more spellings KAS itself accepts.
	"agentspawn":    triggerSessionStart,
	"afterfileedit": triggerPostFileSave,
}

// pluginHookEvents are the triggers an Agent Plugin's hooks.json handles, spelled as KAS mints them into a handler's id.
var pluginHookEvents = []string{triggerSessionStart, triggerUserPromptSubmit, triggerPreToolUse, triggerPostToolUse, triggerStop}

// IsPluginHookEvent reports whether event is an Agent Plugin handler's event, in KAS's exact spelling.
func IsPluginHookEvent(event string) bool { return slices.Contains(pluginHookEvents, event) }

// CanonicalHookTrigger maps a trigger name to its canonical spelling, false for a name that is no
// trigger. Callers pass a trigger KAS listed (_kiro/hooks/list sends a loaded hook's canonical name)
// or one of marotte's own, so its case-folded lookup never decides whether KAS loads a hook file.
func CanonicalHookTrigger(eventType string) (string, bool) {
	name, ok := hookTriggerNames[strings.ToLower(strings.TrimSpace(eventType))]
	return name, ok
}

// HookTriggerSubject is what a trigger's matcher is tested against, false for a name that is no
// trigger (CanonicalHookTrigger).
func HookTriggerSubject(eventType string) (HookMatcherSubject, bool) {
	name, ok := CanonicalHookTrigger(eventType)
	if !ok {
		return "", false
	}
	return triggerTable[name].subject, true
}

// HookTriggerRunsCommandsOnly reports whether KAS runs only the Run Command hooks of a trigger
// spelling, so an Ask Kiro hook on it never runs.
func HookTriggerRunsCommandsOnly(eventType string) bool {
	name, _ := CanonicalHookTrigger(eventType)
	return triggerTable[name].commandOnly
}

// HookMatcherDefect is what is wrong with a trigger-and-matcher pairing, shown as
// a Hooks-tab badge.
type HookMatcherDefect string

const (
	// hookMatcherOK means the pairing is fine.
	hookMatcherOK HookMatcherDefect = ""
	// hookMatcherIneffective means a matcher was supplied for a trigger that has
	// nothing to match on, or a text one where only a session type counts, so it is IGNORED. Always a mistake.
	hookMatcherIneffective HookMatcherDefect = "ineffective"
	// hookMatcherMissingToolName means a tool-name trigger carries no matcher, so
	// the hook runs on EVERY tool call: possibly deliberate, but worth a badge.
	hookMatcherMissingToolName HookMatcherDefect = "missing_tool_matcher"
)

// ClassifyHookMatcher reports what is wrong with a trigger-and-matcher pairing. Both defects
// mirror diagnostics KAS keeps to itself (reportMatcherDiagnostics). An unknown trigger returns
// hookMatcherOK: KAS drops that hook, so a matcher complaint would name the wrong problem.
func ClassifyHookMatcher(trigger, matcher string) HookMatcherDefect {
	subject, ok := HookTriggerSubject(trigger)
	if !ok {
		return hookMatcherOK
	}
	hasMatcher := strings.TrimSpace(matcher) != ""
	switch subject {
	case HookMatcherSubjectToolName:
		if !hasMatcher {
			return hookMatcherMissingToolName
		}
	case HookMatcherSubjectNone:
		if hasMatcher {
			return hookMatcherIneffective
		}
	case HookMatcherSubjectSessionType:
		// KAS lists an object matcher as its JSON text.
		if hasMatcher && !strings.HasPrefix(strings.TrimSpace(matcher), "{") {
			return hookMatcherIneffective
		}
	case hookMatcherSubjectFilePath, HookMatcherSubjectAgentName, HookMatcherSubjectReason:
		// A path, agent-name or reason matcher is fully effective and its absence is a
		// legitimate "every file", "every sub-agent" or "every compaction". This arm keeps
		// the switch exhaustive over the subject enum.
	}
	return hookMatcherOK
}
