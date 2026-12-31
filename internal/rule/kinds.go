package rule

import "slices"

// kindDef is one trigger kind's validation, the event fields it carries and what the catalogue says of it.
type kindDef struct {
	// check validates the kind's own payload field, adding each error under path (the payload's JSON path).
	check func(t *Trigger, path string, add addFunc)
	// phrases are triggerPhrase's templates by variant; sample is the kind's own fields of its catalogue sample.
	phrases map[string]string
	sample  map[string]any
	// payload is the Trigger field the kind sets, by its JSON name; "" for a kind with none.
	payload string
	group   string
	label   string
	// fields are the kind's own event fields beside baseFields; lists are those holding a list of strings and
	// numbers those holding a number.
	fields  []string
	lists   []string
	numbers []string
	params  []Param
	// time marks a kind that paces itself: it refuses limits and holds one waiting event.
	time bool
}

// The JSON names of the payload fields a trigger or a leaf sets.
const (
	payloadEvery = "every"
	payloadAt    = "at"
	payloadGit   = "git"
	payloadEvent = "event"
	payloadTime  = "time"
	payloadRule  = "rule"
	payloadBy    = "by"
)

// The keys of a leaf's phrases, LeafEntry's.
const (
	phraseIs      = "is"
	phraseNot     = "not"
	phraseNever   = "never"
	phraseUnknown = "unknown"
)

// The keys of a git trigger's phrases, KindEntry's.
const (
	phraseAny    = "any"
	phraseOne    = "one"
	phraseRepo   = "repo"
	phraseOwner  = "owner"
	phraseBranch = "branch"
)

// groupGit is the catalogue's group of the kinds on git accounts.
const groupGit = "Git"

// runResults is every RunResult, in the editor's order.
var runResults = []RunResult{ResultFailure, ResultSuccess, ResultCancelled, ResultSkipped}

// PacesItself reports whether trigger is one of times, which come again by themselves.
func (s *Spec) PacesItself(trigger string) bool {
	return slices.ContainsFunc(s.Triggers, func(t Trigger) bool { return t.ID == trigger && kinds[t.Kind].time })
}

// kindOrder is the catalogue's order of the built kinds, the editor's.
var kindOrder = []TriggerKind{
	KindEvery, KindAt,
	KindRunConcluded, KindPROpened, KindPRLabeled, KindIssueOpened, KindIssueLabeled, KindReleasePublished, KindForgeReconnect,
}

// sampleAt is the instant every catalogue sample is stamped with.
const sampleAt = "2026-11-16T09:00:00+01:00"

// What every git sample is about.
const (
	sampleForge  = "github"
	sampleLogin  = "octocat"
	sampleRepo   = sampleLogin + "/hello"
	sampleBranch = "main"
	sampleLabel  = "docs"
)

// kinds is every built trigger kind; Validate refuses any other.
var kinds = map[TriggerKind]kindDef{
	KindEvery: {
		payload: payloadEvery, time: true, fields: []string{fieldDueAt, fieldAnchor}, check: checkEvery,
		group: groupTime, label: "Every few minutes or hours",
		phrases: map[string]string{string(AnchorLast): "every {minutes}", string(AnchorIdle): "{minutes} after the Bot's last turn"},
		params: []Param{
			{Name: paramMinutes, Min: MinEveryMinutes, Max: MaxEveryMinutes},
			{Name: fieldAnchor, Choices: []string{string(AnchorLast), string(AnchorIdle)}},
		},
		sample: map[string]any{fieldTriggerName: "every 1 h", fieldDueAt: sampleAt, fieldAnchor: string(AnchorLast)},
	},
	KindAt: {
		payload: payloadAt, time: true, fields: []string{fieldDueAt}, check: checkAt,
		group: groupTime, label: "At a time of day",
		phrases: map[string]string{
			string(DaysDaily): "every day at {time}", string(DaysWeekdays): "{weekdays} at {time}",
			string(DaysMonthly): "on {month_day} of the month at {time}",
		},
		params: []Param{
			{Name: "days", Choices: []string{string(DaysDaily), string(DaysWeekdays), string(DaysMonthly)}},
			{Name: "time"},
			{Name: paramWeekdays, Min: 0, Max: 6},
			{Name: "month_day", Min: 1, Max: 31, Named: map[string]int{"last": MonthDayLast}},
		},
		sample: map[string]any{fieldTriggerName: "every day at 09:00", fieldDueAt: sampleAt},
	},
	KindRunConcluded: {
		payload: payloadGit, check: checkRunConcluded,
		fields: []string{
			fieldForge, fieldConnection, fieldRepo, fieldURL, fieldTitle, fieldBranch, fieldResult, fieldWorkflow,
			fieldWorkflowName, fieldRunTrigger, fieldRunID, fieldHeadSHA,
		},
		group: groupGit, label: "A workflow or pipeline finishes",
		phrases: map[string]string{
			phraseAny: "{workflow} {results} in {repo}", phraseBranch: "{workflow} {results} on {branch} in {repo}",
		},
		params: []Param{
			{Name: fieldConnection},
			{Name: fieldRepo},
			{Name: "results", Choices: resultNames()},
			{Name: fieldWorkflow},
			{Name: fieldBranch},
			{Name: "outsiders"},
			{Name: paramMinutes, Min: minLookMinutes, Max: maxLookMinutes},
		},
		sample: map[string]any{
			fieldTriggerName: "weekly.yaml fails on main in " + sampleRepo,
			fieldForge:       sampleForge, fieldConnection: sampleForge + ":github.com", fieldRepo: sampleRepo,
			fieldURL: "https://github.com/" + sampleRepo + "/actions/runs/1", fieldTitle: "Weekly", fieldBranch: sampleBranch,
			fieldResult: string(ResultFailure), fieldWorkflow: ".github/workflows/weekly.yaml", fieldWorkflowName: "Weekly",
			fieldRunTrigger: "schedule", fieldRunID: "1", fieldHeadSHA: "0123456789abcdef0123456789abcdef01234567",
		},
	},
	KindPROpened: {
		payload: payloadGit, check: checkOpened, lists: []string{fieldLabels}, numbers: []string{fieldPRNumber},
		fields: []string{
			fieldForge, fieldConnection, fieldRepo, fieldURL, fieldPRNumber, fieldTitle, fieldAuthor, fieldAuthorKind,
			fieldSourceBranch, fieldTargetBranch, fieldDraft, fieldLabels,
		},
		group: groupGit, label: "A pull request opens",
		phrases: map[string]string{
			phraseRepo: "a pull request opens in {repo}", phraseOwner: "a pull request opens in a repository of {owner}",
		},
		params: []Param{
			{Name: fieldConnection},
			{Name: fieldRepo},
			{Name: phraseOwner},
			{Name: "authors", Max: maxAuthors},
			{Name: paramMinutes, Min: minLookMinutes, Max: maxLookMinutes},
		},
		sample: map[string]any{
			fieldTriggerName: "a pull request opens in " + sampleRepo,
			fieldForge:       sampleForge, fieldConnection: sampleForge + ":github.com", fieldRepo: sampleRepo,
			fieldURL: "https://github.com/" + sampleRepo + "/pull/7", fieldPRNumber: 7, fieldTitle: "Update the docs",
			fieldAuthor: sampleLogin, fieldAuthorKind: "user", fieldSourceBranch: sampleLabel, fieldTargetBranch: sampleBranch,
			fieldDraft: false, fieldLabels: []string{sampleLabel},
		},
	},
	KindPRLabeled: {
		payload: payloadGit, check: checkLabeled, lists: []string{fieldLabels}, numbers: []string{fieldPRNumber},
		fields: []string{
			fieldForge, fieldConnection, fieldRepo, fieldURL, fieldPRNumber, fieldTitle, fieldAuthor, fieldAuthorKind, fieldLabel,
			fieldSourceBranch, fieldTargetBranch, fieldDraft, fieldLabels,
		},
		group: groupGit, label: "A pull request gets a label",
		phrases: map[string]string{
			phraseRepo:  "a pull request gets the label {label} in {repo}",
			phraseOwner: "a pull request gets the label {label} in a repository of {owner}",
		},
		params: []Param{
			{Name: fieldConnection},
			{Name: fieldRepo},
			{Name: phraseOwner},
			{Name: fieldLabel},
			{Name: paramMinutes, Min: minLookMinutes, Max: maxLookMinutes},
		},
		sample: map[string]any{
			fieldTriggerName: "a pull request gets the label docs in " + sampleRepo,
			fieldForge:       sampleForge, fieldConnection: sampleForge + ":github.com", fieldRepo: sampleRepo,
			fieldURL: "https://github.com/" + sampleRepo + "/pull/7", fieldPRNumber: 7, fieldTitle: "Update the docs",
			fieldAuthor: sampleLogin, fieldAuthorKind: "user", fieldLabel: sampleLabel, fieldSourceBranch: sampleLabel, fieldTargetBranch: sampleBranch,
			fieldDraft: false, fieldLabels: []string{sampleLabel},
		},
	},
	KindIssueOpened: {
		payload: payloadGit, check: checkOpened, lists: []string{fieldLabels}, numbers: []string{fieldIssueNumber},
		fields: []string{
			fieldForge, fieldConnection, fieldRepo, fieldURL, fieldIssueNumber, fieldTitle, fieldAuthor, fieldAuthorKind, fieldLabels,
		},
		group: groupGit, label: "An issue opens",
		phrases: map[string]string{
			phraseRepo: "an issue opens in {repo}", phraseOwner: "an issue opens in a repository of {owner}",
		},
		params: []Param{
			{Name: fieldConnection},
			{Name: fieldRepo},
			{Name: phraseOwner},
			{Name: "authors", Max: maxAuthors},
			{Name: paramMinutes, Min: minLookMinutes, Max: maxLookMinutes},
		},
		sample: map[string]any{
			fieldTriggerName: "an issue opens in " + sampleRepo,
			fieldForge:       sampleForge, fieldConnection: sampleForge + ":github.com", fieldRepo: sampleRepo,
			fieldURL: "https://github.com/" + sampleRepo + "/issues/8", fieldIssueNumber: 8, fieldTitle: "The docs are out of date",
			fieldAuthor: sampleLogin, fieldAuthorKind: "user", fieldLabels: []string{sampleLabel},
		},
	},
	KindIssueLabeled: {
		payload: payloadGit, check: checkLabeled, lists: []string{fieldLabels}, numbers: []string{fieldIssueNumber},
		fields: []string{
			fieldForge, fieldConnection, fieldRepo, fieldURL, fieldIssueNumber, fieldTitle, fieldAuthor, fieldAuthorKind, fieldLabel,
			fieldLabels,
		},
		group: groupGit, label: "An issue gets a label",
		phrases: map[string]string{
			phraseRepo:  "an issue gets the label {label} in {repo}",
			phraseOwner: "an issue gets the label {label} in a repository of {owner}",
		},
		params: []Param{
			{Name: fieldConnection},
			{Name: fieldRepo},
			{Name: phraseOwner},
			{Name: fieldLabel},
			{Name: paramMinutes, Min: minLookMinutes, Max: maxLookMinutes},
		},
		sample: map[string]any{
			fieldTriggerName: "an issue gets the label docs in " + sampleRepo,
			fieldForge:       sampleForge, fieldConnection: sampleForge + ":github.com", fieldRepo: sampleRepo,
			fieldURL: "https://github.com/" + sampleRepo + "/issues/8", fieldIssueNumber: 8, fieldTitle: "The docs are out of date",
			fieldAuthor: sampleLogin, fieldAuthorKind: "user", fieldLabel: sampleLabel, fieldLabels: []string{sampleLabel},
		},
	},
	KindReleasePublished: {
		payload: payloadGit, check: checkRelease,
		fields: []string{fieldForge, fieldConnection, fieldRepo, fieldURL, fieldTag, fieldName, fieldPrerelease},
		group:  groupGit, label: "A release comes out",
		phrases: map[string]string{phraseRepo: "a release comes out in {repo}"},
		params: []Param{
			{Name: fieldConnection},
			{Name: fieldRepo},
			{Name: "prereleases"},
			{Name: paramMinutes, Min: minLookMinutes, Max: maxLookMinutes},
		},
		sample: map[string]any{
			fieldTriggerName: "a release comes out in " + sampleRepo,
			fieldForge:       sampleForge, fieldConnection: sampleForge + ":github.com", fieldRepo: sampleRepo,
			fieldURL: "https://github.com/" + sampleRepo + "/releases/tag/v1.2.0", fieldTag: "v1.2.0", fieldName: "Version 1.2",
			fieldPrerelease: false,
		},
	},
	KindForgeReconnect: {
		payload: payloadGit, fields: []string{fieldForge, fieldConnection, fieldAccount}, check: checkGit,
		group: groupGit, label: "An account has to sign in again",
		phrases: map[string]string{
			phraseAny: "a git account has to sign in again", phraseOne: "the account at {site} has to sign in again",
		},
		params: []Param{{Name: fieldConnection}},
		sample: map[string]any{
			fieldTriggerName: "a git account has to sign in again",
			fieldForge:       sampleForge, fieldConnection: sampleForge + ":github.com", fieldAccount: sampleLogin,
		},
	},
}

// The event fields marotte itself writes.
const (
	fieldEventID     = "event_id"
	fieldTrigger     = "trigger"
	fieldTriggerName = "trigger_name"
	fieldRule        = "rule"
	fieldAt          = "at"
	fieldLateBy      = "late_by"
	fieldDueAt       = "due_at"
	fieldAnchor      = "anchor"
	fieldForge       = "forge"
	fieldConnection  = "connection"
	fieldAccount     = "account"

	fieldRepo         = "repo"
	fieldURL          = "url"
	fieldTitle        = "title"
	fieldBranch       = "branch"
	fieldResult       = "result"
	fieldWorkflow     = "workflow"
	fieldWorkflowName = "workflow_name"
	fieldRunTrigger   = "run_trigger"
	fieldRunID        = "run_id"
	fieldHeadSHA      = "head_sha"
	fieldPRNumber     = "pr_number"
	fieldAuthor       = "author"
	fieldAuthorKind   = "author_kind"
	fieldSourceBranch = "source_branch"
	fieldTargetBranch = "target_branch"
	fieldDraft        = "draft"
	fieldLabels       = "labels"
	fieldLabel        = "label"
	fieldIssueNumber  = "issue_number"
	fieldTag          = "tag"
	fieldName         = "name"
	fieldPrerelease   = "prerelease"
)

// baseFields are the fields every event carries; baseNumbers are those holding a number.
var (
	baseFields  = []string{fieldEventID, fieldTrigger, fieldTriggerName, fieldRule, fieldAt, fieldLateBy}
	baseNumbers = []string{fieldLateBy}
)

// The catalogue's group of the time kinds and the time leaf, and the names of a weekday set's and a time's param.
const (
	groupTime     = "Time"
	paramWeekdays = "weekdays"
	paramMinutes  = "minutes"
)

// leafDef is one built leaf kind.
type leafDef struct {
	// phrases are keyed by the phrase keys above.
	phrases map[string]string
	check   func(l *Leaf, path string, add addFunc)
	group   string
	// payload is the Leaf field the kind sets, by its JSON name; "" for a kind with none.
	payload string
	params  []Param
}

// leafOrder is the catalogue's order of the state items, the editor's.
var leafOrder = []LeafKind{LeafBotBusy, LeafBotWaiting, leafTimeWindow, leafEventField, LeafRuleLastRan}

var leafDefs = map[LeafKind]leafDef{
	LeafBotBusy: {group: "This Bot", phrases: map[string]string{
		phraseIs: "this Bot is working", phraseNot: "this Bot is not working",
	}},
	LeafBotWaiting: {group: "This Bot", phrases: map[string]string{
		phraseIs: "this Bot is waiting on you", phraseNot: "this Bot is not waiting on you",
	}},
	leafTimeWindow: {
		group: groupTime, payload: payloadTime, check: checkTimeLeaf, phrases: map[string]string{
			phraseIs: "the time is between {from} and {to} {days}", phraseNot: "the time is not between {from} and {to} {days}",
		},
		params: []Param{{Name: "from"}, {Name: "to"}, {Name: paramWeekdays, Min: 0, Max: 6}},
	},
	leafEventField: {
		group: "What happened", payload: payloadEvent, phrases: map[string]string{
			phraseIs: "the event's {field} {op}", phraseNot: "the event's {field} {op}", phraseUnknown: "the event's {field} could not be read",
		},
		params: []Param{{Name: "field"}, {Name: "op", Choices: opNames()}, {Name: "value", Max: maxValueBytes}, {Name: "values", Max: maxOneOfValues}},
	},
	LeafRuleLastRan: {
		group: "This rule", payload: payloadRule, check: checkRuleLeaf, phrases: map[string]string{
			phraseIs: "this rule last ran more than {minutes} ago", phraseNot: "this rule ran in the last {minutes}",
			phraseNever: "this rule has never run",
		},
		params: []Param{{Name: paramMinutes, Min: minLastRanMinutes, Max: maxLastRanMinutes}},
	},
	// triggered_by is the flow's, never an item, so it has no group and no phrase: a skip reason never names it.
	LeafTriggeredBy: {payload: payloadBy},
}

// opDef is one event field operator, in the editor's order.
type opDef struct {
	op       FieldOp
	phrase   string
	negative string
	// types are the field types the operator compares; value says it reads Value.
	types []FieldType
	value bool
}

var (
	anyType  = []FieldType{typeText, typeNumber, typeList}
	textType = []FieldType{typeText, typeList}
)

var opDefs = []opDef{
	{op: fieldIs, phrase: "is {value}", negative: "is not {value}", value: true, types: anyType},
	{op: fieldOneOf, phrase: "is one of {values}", negative: "is not one of {values}", types: anyType},
	{op: fieldContains, phrase: "contains {value}", negative: "does not contain {value}", value: true, types: textType},
	{op: fieldStartsWith, phrase: "starts with {value}", negative: "does not start with {value}", value: true, types: textType},
	{op: fieldMatches, phrase: "matches {value}", negative: "does not match {value}", value: true, types: textType},
	{op: fieldAbove, phrase: "is above {value}", negative: "is at most {value}", value: true, types: []FieldType{typeNumber}},
	{op: fieldBelow, phrase: "is below {value}", negative: "is at least {value}", value: true, types: []FieldType{typeNumber}},
	{op: fieldIsSet, phrase: "is set", negative: "is not set", types: anyType},
}

func findOp(op FieldOp) (opDef, bool) {
	for _, d := range opDefs {
		if d.op == op {
			return d, true
		}
	}
	return opDef{}, false
}

func resultNames() []string {
	out := make([]string, len(runResults))
	for i, r := range runResults {
		out[i] = string(r)
	}
	return out
}

func opNames() []string {
	out := make([]string, len(opDefs))
	for i, d := range opDefs {
		out[i] = string(d.op)
	}
	return out
}
