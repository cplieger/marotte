package kascap

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/settings"
)

// The registry rows and wire entries the Agent capabilities rows stand on, each a shape the 3.2.0 agent server
// declares: the setting's name, its kiro-cli default and the member marotte writes.
var (
	sessionToolSwitchRe = scanRe(`new (` + jsIdent + `)\("([A-Za-z]+)","(sessionTools[A-Za-z]+)","([A-Za-z]+)"\)`)
	toolSwitchClassRe   = shortRe(`(` + jsIdent + `)=class\{constructor\((` + jsIdent + `),(` + jsIdent + `),(` +
		jsIdent + `)\)\{[^{}]*this\.setting=` + jsIdent + `\((` + jsIdent + `),"([a-z]+)"`)
	deliveryLimitRowRe = scanRe(`sendMessageDeliveryLimit:` + jsIdent + `\("sendMessageDeliveryLimit",` + jsIdent +
		`,(` + jsIdent + `),`)
	deliveryLimitWireRe = scanRe(`\{key:` + jsIdent + `\.sendMessageDeliveryLimit,wire:` + jsIdent +
		`\("sendMessage","deliveryLimit",\{min:(` + jsIdent + `),max:(` + jsIdent + `)\}\)\}`)
	creatorEffortRowRe     = scanRe(`workflowsCreatorEffort:` + jsIdent + `\("workflowsCreatorEffort",(` + jsIdent + `),`)
	creatorEffortWireRe    = shortRe(`=` + jsIdent + `\("workflows","creatorEffort"\)`)
	codeReviewLaunchWireRe = shortRe(`=` + jsIdent + `\("codeReview","launch"\)`)
	codeReviewLaunchRe     = scanRe(`="codeReviewLaunch",(` + jsIdent + `)=\[[^\]]*\],` + jsIdent + `="([a-z-]+)"`)
	infraSafetyRowRe       = scanRe(`infraSafety:` + jsIdent + `\("infraSafety",(` + jsIdent + `),`)
	knowledgeWireRe        = scanRe(`\{key:` + jsIdent + `\.knowledge([A-Za-z]+),wire:` + jsIdent + `\("knowledge","([A-Za-z]+)"\)\}`)
	knowledgeChunkWire     = scanRe(`\{keys:\["knowledge"\],read:` + jsIdent + `\(` + jsIdent + `=>\{let ` + jsIdent + `=` + jsIdent +
		`\.knowledge;if\(!` + jsIdent + `\(` + jsIdent + `\)\)return ` + jsIdent + `;let\{chunkSize:` + jsIdent + `,chunkOverlap:` + jsIdent + `\}=`)
	knowledgeTableRe    = shortRe(`(` + jsIdent + `)=\[\{key:` + jsIdent + `\.knowledge,wire:`)
	knowledgeChunkRowRe = scanRe(`knowledgeChunking:` + jsIdent + `\("knowledgeChunking",(` + jsIdent + `),(` + jsIdent + `),`)
	knowledgeIndexRowRe = scanRe(`knowledgeIndexType:` + jsIdent + `\("knowledgeIndexType",(` + jsIdent + `),`)
	maxFilesFallbackRe  = scanRe(`typeof ` + jsIdent + `=="number"&&Number\.isFinite\(` + jsIdent + `\)&&` + jsIdent +
		`>=1\?Math\.floor\(` + jsIdent + `\):(` + jsIdent + `)\}`)
	indexNormalizeRe = scanRe(`function ` + jsIdent + `\((` + jsIdent + `)\)\{return (` + jsIdent + `)==="fast"\?"fast":"best"\}`)
	matchesIncludeRe = scanRe(`function ` + jsIdent + `\(` + jsIdent + `,(` + jsIdent + `)\)\{return!(` + jsIdent + `)\|\|(` +
		jsIdent + `)\.some\(`)
	memoryOptInReadRe = scanRe(`resolveMemoryEnabled\((` + jsIdent + `)\)\{return (` + jsIdent + `)\(\{userOptIn:(` +
		jsIdent + `)==="legacy"&&(` + jsIdent + `)\(this\.clientMeta\?\.settings\)\?!1:void 0\}\)\}`)
	memoryOptOutRe = scanRe(`function (` + jsIdent + `)\((` + jsIdent + `)\)\{return typeof (` + jsIdent +
		`)!="object"\|\|(` + jsIdent + `)===null\|\|!Object\.hasOwn\((` + jsIdent + `),"userMemoryOptIn"\)\?!1:!` + jsIdent +
		`\((` + jsIdent + `),"userMemoryOptIn"\)\}`)
	memoryChoiceOrderRe = scanRe(`function ` + jsIdent + `\((` + jsIdent + `),(` + jsIdent + `)\)\{if\((` + jsIdent +
		`)\.source==="explicit"\)return\{[^;]*origin:"request"\};if\((` + jsIdent + `)\.optsOut\)return\{choice:\{config:` + jsIdent +
		`\(\{\.\.\.(` + jsIdent + `)\.config,mode:"disabled"\}\),source:"explicit"\},origin:"optOut"\};let (` + jsIdent + `)=` +
		`await (` + jsIdent + `)\.read\(\);return\{choice:(` + jsIdent + `),origin:`)
	memoryOptInVetoRe = scanRe(`function (` + jsIdent + `)\((` + jsIdent + `)\)\{return (` + jsIdent +
		`)\.userOptIn===!1\?\(` + jsIdent + `\("disabledByOptOut"\),!1\):\(` + jsIdent + `\("enabled"\),!0\)\}`)
	memorySourceRe = scanRe(`captureMemoryConfig\((` + jsIdent + `)\)\{let (` + jsIdent + `)=typeof (` + jsIdent +
		`)=="object"&&[^,]*\?(` + jsIdent + `)\.settings:void 0,.*?,(` + jsIdent + `)=` + jsIdent + `\((` + jsIdent +
		`)=>\{[^{}]*let (` + jsIdent + `)=(` + jsIdent + `)\.memory;[^{}]*hasOwnProperty\.call\((` + jsIdent +
		`),"mode"\)[^{}]*\},"hasPreference"\);return\{[^{}]*\b(?:memoryConfigS|s)ource:(` + jsIdent + `)\((` + jsIdent +
		`)\)\|\|` + jsIdent + `\(` + jsIdent + `\)\?"explicit":"legacy"`)
	sessionlessMemoryGateRe = shortRe(`\?` + jsIdent + `\.memoryEnabled:this\.resolveMemoryEnabled\("legacy"\)\)\)throw new ` +
		jsIdent + `\("Memory is not enabled\."\)`)
	memorySyncWantedRe = scanRe(`wanted:` + jsIdent + `\(\(\)=>(` + jsIdent + `)\(\{userOptIn:` + jsIdent +
		`\.optsOut\(\)\?!1:void 0\}\)&&` + jsIdent + `\.value\(` + jsIdent + `\.memoryMode\)!=="disabled","wanted"\)`)
	memoryEnableRowRe = scanRe(`memoryEnable:` + jsIdent + `\("memoryEnable","off",\{hidden:!0\}\)`)
	autoMoveReaderRe  = scanRe(`function (` + jsIdent + `)\(` + jsIdent + `\)\{let (` + jsIdent + `)=` + jsIdent +
		`\.data\.universalBackgroundTool;return (` + jsIdent + `)\?\.enabled===!0\?(` + jsIdent +
		`)\.autoMoveToBackground:void 0\}`)
	autoMoveDefaultRe = scanRe(`autoMoveToBackground:` + jsIdent + `\.autoMoveToBackgroundSetting!==!1[,}]`)
	lspServerRowRe    = shortRe(`([a-z]+):\{name:"([a-z-]+)",command:"[a-z-]+",args:`)
	languageLabelRe   = shortRe(`(?m)^  \["([a-z-]+)", "[^"]+"\],$`)
)

// takes reports whether marotte saves value as key.
func takes(t *testing.T, key string, value any) bool {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	_, err = settings.InMemory(settings.AgentDirs{}).Patch(t.Context(), settings.ByPage, map[string]json.RawMessage{key: raw})
	return err == nil
}

// TestSessionToolSwitchesMatchTheBundle pins sessionTools' five members: KAS's SessionToolSwitch rows named
// messaging, awareness, cloud, local and conductor, settings sessionToolsMessaging, sessionToolsAwareness,
// sessionToolsCloud, sessionToolsLocal and sessionToolsConductor, all default off, as the Messages between chats, Search
// other chats and Chats can start chats defaults are. A switch KAS adds fails it, since only a stated member overrides the other settings layers.
func TestSessionToolSwitchesMatchTheBundle(t *testing.T) {
	want := map[string]string{
		"messaging": "sessionToolsMessaging", "awareness": "sessionToolsAwareness",
		"cloud": "sessionToolsCloud", "local": "sessionToolsLocal", "conductor": "sessionToolsConductor",
	}
	defaults := map[string]bool{
		"messaging": settings.InMemory(settings.AgentDirs{}).Now().ChatMessaging,
		"awareness": settings.InMemory(settings.AgentDirs{}).Now().ChatAwareness,
		"local":     settings.InMemory(settings.AgentDirs{}).Now().ChatLocalSessions,
	}
	forEachBundle(t, func(t *testing.T, b bundle) {
		classes := map[string]bool{}
		got := map[string]string{}
		for _, m := range findAround(sessionToolSwitchRe, `","sessionTools`, b.src) {
			classes[b.src[m[2]:m[3]]] = true
			got[b.src[m[4]:m[5]]] = b.src[m[6]:m[7]]
		}
		for member, setting := range got {
			if _, ok := want[member]; !ok {
				t.Errorf("KAS has a SessionToolSwitch %q (%s) the sessionTools row does not state; judge it there", member, setting)
			}
		}
		for member, setting := range want {
			if got[member] != setting {
				t.Errorf("SessionToolSwitch %q is %q in the bundle, want %q; settings.sessionTools.%s would name a switch KAS does not read",
					member, got[member], setting, member)
			}
		}
		if len(classes) != 1 {
			t.Fatalf("the tool switches are built by %d classes %v, want 1", len(classes), slices.Sorted(maps.Keys(classes)))
		}
		def, err := toolSwitchDefault(b.src, slices.Collect(maps.Keys(classes))[0])
		if err != nil {
			t.Fatal(err)
		}
		for member, on := range defaults {
			if (def == "on") != on {
				t.Errorf("kiro-cli's SessionToolSwitch default is %q, marotte's %s default is on=%v", def, member, on)
			}
		}
	})
}

// toolSwitchDefault returns the default the switch class passes for its setting (the second constructor parameter).
func toolSwitchDefault(src, class string) (string, error) {
	for _, m := range findAround(toolSwitchClassRe, class+"=class{", src) {
		if src[m[2]:m[3]] == class && src[m[6]:m[7]] == src[m[10]:m[11]] {
			return src[m[12]:m[13]], nil
		}
	}
	return "", fmt.Errorf("no `%s=class{constructor(...){...this.setting=f(<name>,\"<default>\"` in the bundle", class)
}

// TestDeliveryLimitMatchesTheBundle pins sendMessageDeliveryLimit's default and bounds against marotte's, and its wire
// member on the initialize table: the default withholds the key, and the bounds are what the setting accepts.
func TestDeliveryLimitMatchesTheBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		defIdent := discoverOneAround(t, "sendMessageDeliveryLimit registry row", deliveryLimitRowRe, `"sendMessageDeliveryLimit",`, b.src)
		wires := findAround(deliveryLimitWireRe, `("sendMessage","deliveryLimit"`, b.src)
		if len(wires) != 1 {
			t.Fatalf("found %d `{key:<r>.sendMessageDeliveryLimit,wire:<f>(\"sendMessage\",\"deliveryLimit\",{min,max})}` entries, want 1", len(wires))
		}
		w := wires[0]
		for _, c := range []struct {
			name  string
			ident string
			want  int
		}{
			{"default", defIdent, settings.DefaultChatMessageDeliveryLimit},
			{"min", b.src[w[2]:w[3]], 1},
			{"max", b.src[w[4]:w[5]], 500},
		} {
			got, err := numberBinding(b.src, c.ident)
			if err != nil {
				t.Fatalf("sendMessageDeliveryLimit %s: %v", c.name, err)
			}
			if got != c.want {
				t.Errorf("sendMessageDeliveryLimit %s is %d in the bundle, want %d (settings' delivery limit)", c.name, got, c.want)
			}
		}
		for _, n := range []int{0, 1, 500, 501} {
			if takes(t, settings.KeyChatMessageDeliveryLimit, n) != (n >= 1 && n <= 500) {
				t.Errorf("whether chat_message_delivery_limit takes %d disagrees with the bundle's 1..500", n)
			}
		}
	})
}

// TestCreatorEffortVocabularyMatchesTheBundle pins the workflowsCreatorEffort vocabulary and its wire member
// settings.workflows.creatorEffort: KAS drops any value outside the vocabulary to no effort.
func TestCreatorEffortVocabularyMatchesTheBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		ident := discoverOneAround(t, "workflowsCreatorEffort registry row", creatorEffortRowRe, `"workflowsCreatorEffort",`, b.src)
		levels, err := stringArrayBinding(b.src, ident)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range levels {
			if !takes(t, settings.KeyWorkflowCreatorEffort, l) {
				t.Errorf("kiro-cli's creator effort %q is not a value workflow_creator_effort accepts", l)
			}
		}
		for _, l := range settings.WorkflowCreatorEfforts() {
			if !slices.Contains(levels, l) {
				t.Errorf("workflow_creator_effort accepts %q, which kiro-cli's %v does not", l, levels)
			}
		}
		if len(findAround(creatorEffortWireRe, `("workflows","creatorEffort")`, b.src)) != 1 {
			t.Error(`the bundle has no one wire reader <f>("workflows","creatorEffort"); creatorEffort would ride a member KAS does not read`)
		}
	})
}

// TestCensus_CodeReviewLaunchVocabularyMatchesTheBundle pins the codeReviewLaunch option's values and its default
// against the bundle's own list, since KAS ignores a value outside it and the session keeps its own, and the one
// wire reader of settings.codeReview.launch the session doors send.
func TestCensus_CodeReviewLaunchVocabularyMatchesTheBundle(t *testing.T) {
	defaults := settings.InMemory(settings.AgentDirs{}).Now()
	forEachBundle(t, func(t *testing.T, b bundle) {
		ms := findAround(codeReviewLaunchRe, `="codeReviewLaunch",`, b.src)
		if len(ms) != 1 {
			t.Fatalf(`found %d codeReviewLaunch option declarations <id>="codeReviewLaunch",<values>=[...],<default>="..." in the bundle, want 1`, len(ms))
		}
		values, err := stringArrayBinding(b.src, b.src[ms[0][2]:ms[0][3]])
		if err != nil {
			t.Fatal(err)
		}
		if got := settings.CodeReviewLaunches(); !slices.Equal(got, values) {
			t.Errorf("code_review_launch accepts %v, kiro-cli's codeReviewLaunch offers %v", got, values)
		}
		if def := b.src[ms[0][4]:ms[0][5]]; def != defaults.CodeReviewLaunch {
			t.Errorf("kiro-cli's codeReviewLaunch default is %q, marotte's %q", def, defaults.CodeReviewLaunch)
		}
		if len(findAround(codeReviewLaunchWireRe, `("codeReview","launch")`, b.src)) != 1 {
			t.Error(`the bundle has no one wire reader <f>("codeReview","launch"); launch would ride a member KAS does not read`)
		}
	})
}

// TestBackgroundJobsAutoMoveMatchesTheBundle pins autoMoveToBackground: KAS reads it from universalBackgroundTool only
// with enabled true, records it with that key, and an unstated value moves commands, as the default-on setting does.
func TestBackgroundJobsAutoMoveMatchesTheBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		readers := 0
		for _, m := range findAround(autoMoveReaderRe, `.data.universalBackgroundTool;`, b.src) {
			if v := b.src[m[4]:m[5]]; b.src[m[6]:m[7]] == v && b.src[m[8]:m[9]] == v &&
				strings.Contains(b.src[m[1]:min(len(b.src), m[1]+80)], "("+b.src[m[2]:m[3]]+`,"statedAutoMoveToBackground")`) {
				readers++
			}
		}
		if readers != 1 {
			t.Errorf("found %d enabled-gated universalBackgroundTool.autoMoveToBackground readers, want 1; "+
				"background_jobs_auto_move would send a member KAS does not read", readers)
		}
		if !strings.Contains(b.src, `["universalBackgroundTool",["universalBackgroundTool","autoMoveToBackground"]]`) {
			t.Error("KAS no longer records autoMoveToBackground with universalBackgroundTool; re-read why the member is always stated")
		}
		if n := len(findAround(autoMoveDefaultRe, `.autoMoveToBackgroundSetting!==!1`, b.src)); n != 1 {
			t.Errorf("found %d `autoMoveToBackground:<s>.autoMoveToBackgroundSetting!==!1` job shells, want 1 (kiro-cli's default on)", n)
		}
	})
	if !settings.InMemory(settings.AgentDirs{}).Now().BackgroundJobsAutoMove {
		t.Error("background_jobs_auto_move defaults off; kiro-cli's default is on")
	}
}

// TestInfraSafetyEnforceMatchesTheBundle pins the CloudFormation check's enforce value: the infraSafety registry
// enum carries enforce, initialize reads infraSafetyEnforce, and an enforce block asks through the override shape
// internal/agent's unattended floor refuses by its stamped askKind.
func TestInfraSafetyEnforceMatchesTheBundle(t *testing.T) {
	agentSrc, err := os.ReadFile("../agent/unattended_ask.go")
	if err != nil {
		t.Fatal(err)
	}
	forEachBundle(t, func(t *testing.T, b bundle) {
		ident := discoverOneAround(t, "infraSafety registry row", infraSafetyRowRe, `"infraSafety",`, b.src)
		modes, err := stringArrayBinding(b.src, ident)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(modes, []string{"off", "monitor", "enforce"}) {
			t.Errorf("kiro-cli's infraSafety modes are %v, want [off monitor enforce]", modes)
		}
		if !strings.Contains(b.src, `("infraSafetyEnforce")`) {
			t.Error(`initialize no longer reads ("infraSafetyEnforce"); the enforce row would send a key nothing reads`)
		}
		for _, lit := range []string{
			`kind:"safety_override"`,
			`safety_override:"safety_override"`,
			`[{optionId:"reject",name:"Keep blocked",kind:"reject_once"},{optionId:"accept",name:"Allow anyway",kind:"allow_once"}]`,
		} {
			if !strings.Contains(b.src, lit) {
				t.Errorf("the CloudFormation override ask no longer carries %s; re-read requestSafetyOverridePermission and "+
					"internal/agent's askerOf, whose CloudFormation arm reads that askKind", lit)
			}
		}
	})
	if !strings.Contains(string(agentSrc), `"safety_override"`) {
		t.Error(`internal/agent/run_unattended.go no longer matches the "safety_override" askKind`)
	}
}

// TestKnowledgeTuningMatchesTheBundle pins the Knowledge base indexing rows against kiro-cli's knowledge rows: the
// members settings.knowledge carries on the initialize table, each default marotte withholds, the two index types
// (accurate is best), and the empty include list KAS reads as including nothing, which is why marotte withholds one.
func TestKnowledgeTuningMatchesTheBundle(t *testing.T) {
	defaults := settings.InMemory(settings.AgentDirs{}).Now()
	forEachBundle(t, func(t *testing.T, b bundle) {
		members := map[string]string{}
		for _, m := range findAround(knowledgeWireRe, `("knowledge","`, b.src) {
			members[b.src[m[2]:m[3]]] = b.src[m[4]:m[5]]
		}
		for row, member := range map[string]string{
			"IncludePatterns": "includePatterns", "ExcludePatterns": "excludePatterns",
			"MaxFiles": "maxFiles", "IndexType": "indexType",
		} {
			if members[row] != member {
				t.Errorf("knowledge%s rides settings.knowledge.%q in the bundle, want %q (kascap knowledgeValue)", row, members[row], member)
			}
		}
		if len(findAround(knowledgeChunkWire, `{chunkSize:`, b.src)) != 1 {
			t.Error("the bundle has no one knowledge reader taking {chunkSize, chunkOverlap} off settings.knowledge")
		}
		table := discoverOneAround(t, "knowledge wire table", knowledgeTableRe, `.knowledge,wire:`, b.src)
		if !scanRe(`kiroAgent:\[\.\.\.` + regexp.QuoteMeta(table) + `[,\]]`).MatchString(b.src) {
			t.Errorf("the knowledge entries %s are not on the kiroAgent (initialize) table; the members would ride the wrong door", table)
		}

		fallback := discoverOneAround(t, "resolveMaxFiles fallback", maxFilesFallbackRe, `?Math.floor(`, b.src)
		if got, err := numberLiteralBinding(b.src, fallback); err != nil || got != float64(defaults.KnowledgeMaxFiles) {
			t.Errorf("resolveMaxFiles falls back to %s = %v (%v), want %d (settings.DefaultKnowledgeMaxFiles)",
				fallback, got, err, defaults.KnowledgeMaxFiles)
		}

		rows := findAround(knowledgeChunkRowRe, `"knowledgeChunking",`, b.src)
		if len(rows) != 1 {
			t.Fatalf("found %d knowledgeChunking registry rows, want 1", len(rows))
		}
		schema, def := b.src[rows[0][2]:rows[0][3]], b.src[rows[0][4]:rows[0][5]]
		wantDef := fmt.Sprintf("%s={size:%d,overlap:%d}", def, defaults.KnowledgeChunking.Size, defaults.KnowledgeChunking.Overlap)
		if !containsBinding(b.src, wantDef) {
			t.Errorf("the knowledgeChunking default is not %s", wantDef)
		}
		schemaRe := shortRe(`(?:^|[^A-Za-z0-9_$.])` + regexp.QuoteMeta(schema) + `=` + jsIdent + `\.object\(\{size:` + jsIdent +
			`\.number\(\)\.min\(64\),overlap:` + jsIdent + `\.number\(\)\.min\(0\)\}\)\.refine\(` + jsIdent + `=>` + jsIdent +
			`\.overlap<` + jsIdent + `\.size\)`)
		if len(findAround(schemaRe, schema+"=", b.src)) == 0 {
			t.Errorf("the knowledgeChunking schema %s is no longer {size >= 64, overlap >= 0, overlap < size}, which "+
				"the rule of knowledge_chunking mirrors", schema)
		}

		ident := discoverOneAround(t, "knowledgeIndexType registry row", knowledgeIndexRowRe, `"knowledgeIndexType",`, b.src)
		types, err := stringArrayBinding(b.src, ident)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(types, []string{"fast", "best", "accurate"}) {
			t.Errorf("kiro-cli's knowledge index types are %v, want [fast best accurate]", types)
		}
		for _, v := range types {
			if takes(t, settings.KeyKnowledgeIndexType, v) == (v == "accurate") {
				t.Errorf("knowledge_index_type is wrong about %q; marotte offers fast and best, never the legacy alias", v)
			}
		}
		normalized := false
		for _, m := range findAround(indexNormalizeRe, `==="fast"?"fast":"best"}`, b.src) {
			normalized = normalized || b.src[m[2]:m[3]] == b.src[m[4]:m[5]]
		}
		if !normalized {
			t.Error(`normalizeIndexType no longer reads every type but "fast" as "best"; "accurate" may now differ from best`)
		}

		empty := false
		for _, m := range findAround(matchesIncludeRe, `.some(`, b.src) {
			p := b.src[m[2]:m[3]]
			empty = empty || (b.src[m[4]:m[5]] == p && b.src[m[6]:m[7]] == p)
		}
		if !empty {
			t.Error("matchesInclude no longer has the shape `return!e||e.some(`; re-read whether an empty include list still " +
				"includes nothing, which agent.knowledgePatterns withholds for")
		}
	})
}

// TestUserMemoryOptInIsALegacyVeto pins why userMemoryOptIn stays withheld with no Settings row. A chat or run session
// sends no settings.memory, so captureMemoryConfig marks it legacy and chooseSessionMemory reaches the opt-out, where
// false would replace the device Memory choice with disabled, before the device read. True grants nothing:
// resolveMemoryEnabled reads the key for a legacy source only as false, and its gate enables memory for anything else.
// The sessionless _kiro/memory gate the Memories tab passes resolves as legacy, so false would refuse that tab, and
// cloud sync is wanted only through the same gate, so false would force sync off. The gate is the opt-out alone: a
// bundle that adds an eligibility term fails the gate match, the cue to give marotte a refusal arm again.
func TestUserMemoryOptInIsALegacyVeto(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		gates := map[string]bool{}
		for _, m := range findAround(memoryOptInReadRe, `==="legacy"&&`, b.src) {
			if b.src[m[2]:m[3]] == b.src[m[6]:m[7]] && optsOutOfMemory(b.src, b.src[m[8]:m[9]]) {
				gates[b.src[m[4]:m[5]]] = true
			}
		}
		if len(gates) != 1 {
			t.Error(`resolveMemoryEnabled no longer reads userMemoryOptIn from clientMeta.settings only when the source is "legacy", ` +
				"and only as false when the key is present and off; re-read what the key now does to a marotte chat, which is legacy")
		}

		ordered := false
		for _, m := range findAround(memoryChoiceOrderRe, `origin:"optOut"`, b.src) {
			request, device := b.src[m[2]:m[3]], b.src[m[4]:m[5]]
			ordered = ordered || (b.src[m[6]:m[7]] == request && b.src[m[8]:m[9]] == request && b.src[m[10]:m[11]] == request &&
				b.src[m[14]:m[15]] == device && b.src[m[12]:m[13]] == b.src[m[16]:m[17]])
		}
		if !ordered {
			t.Error("chooseSessionMemory no longer takes the userMemoryOptIn opt-out after an explicit request and before the " +
				"device Memory choice; re-read whether the opt-out still overrides the device choice a marotte chat reaches")
		}

		veto := false
		for _, m := range findAround(memoryOptInVetoRe, `("disabledByOptOut")`, b.src) {
			veto = veto || (gates[b.src[m[2]:m[3]]] && b.src[m[4]:m[5]] == b.src[m[6]:m[7]])
		}
		if !veto {
			t.Error("resolveMemoryEnabled's gate no longer reads the opt-in only as `userOptIn===!1`, enabling memory otherwise; " +
				"re-read whether userMemoryOptIn can now turn memory on or off another way")
		}

		explicit := false
		for _, m := range findAround(memorySourceRe, `?"explicit":"legacy"`, b.src) {
			param, request := b.src[m[2]:m[3]], b.src[m[4]:m[5]]
			hasPref, prefArg, memVar := b.src[m[10]:m[11]], b.src[m[12]:m[13]], b.src[m[14]:m[15]]
			explicit = explicit || (b.src[m[6]:m[7]] == param && b.src[m[8]:m[9]] == param &&
				b.src[m[16]:m[17]] == prefArg && b.src[m[18]:m[19]] == memVar &&
				b.src[m[20]:m[21]] == hasPref && b.src[m[22]:m[23]] == request)
		}
		if !explicit {
			t.Error("captureMemoryConfig no longer marks the source explicit only for a settings.memory with a preference; " +
				"re-read whether a marotte chat, which sends none, still resolves as legacy")
		}

		if len(findAround(sessionlessMemoryGateRe, `("Memory is not enabled.")`, b.src)) != 1 {
			t.Error(`requireMemoryEnabled no longer resolves a sessionless _kiro/memory call as "legacy"; re-read whether ` +
				"sending userMemoryOptIn false would still refuse the Memories tab")
		}

		synced := false
		for _, m := range findAround(memorySyncWantedRe, `!=="disabled","wanted")`, b.src) {
			synced = synced || gates[b.src[m[2]:m[3]]]
		}
		if !synced {
			t.Error("memorySyncDecision no longer wants sync exactly when the opt-out gate passes and the device memoryMode " +
				"is not disabled; re-read what Memories' Cloud sync line shows")
		}
	})
}

// optsOutOfMemory reports whether fn is the function that is true only when userMemoryOptIn is present and off.
func optsOutOfMemory(src, fn string) bool {
	for _, m := range findAround(memoryOptOutRe, `"userMemoryOptIn")?!1:!`, src) {
		param := src[m[4]:m[5]]
		if src[m[2]:m[3]] == fn && src[m[6]:m[7]] == param && src[m[8]:m[9]] == param &&
			src[m[10]:m[11]] == param && src[m[12]:m[13]] == param {
			return true
		}
	}
	return false
}

// TestMemoryEnableHasNoReader pins why the table has no memoryEnable row: kiro-cli keeps it as a hidden registry row
// and a declared settings-wire key, and nothing reads it, so sending it changes nothing.
func TestMemoryEnableHasNoReader(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		if n := len(findAround(memoryEnableRowRe, `("memoryEnable","off",`, b.src)); n != 1 {
			t.Fatalf("found %d memoryEnable registry rows, want 1; re-read what the key now does", n)
		}
		if !strings.Contains(b.src, `,"memoryEnable",`) {
			t.Error("memoryEnable left the declared settings-wire key list; re-read where KAS takes it")
		}
		// The row's key and name and the declared list are its only three sites.
		if n := len(memberSites(b.src, "", "memoryEnable")); n != 3 {
			t.Errorf("memoryEnable occurs %d times, want 3 (registry key, registry name, declared list); a reader may "+
				"gate memory on it again", n)
		}
	})
}

// TestTangentModeAndCheckpointHaveNoReader pins why the table has no row for tangentMode and checkpoint, the TUI's
// tangent and checkpoint switches (both default off): KAS takes both on the session door and reads neither, so
// marotte's fork (session/fork, createdReason tangent) and Rewind (_kiro/checkpoint/revertMultiple) work without them.
// A reader is a get through the registry row, a read of the raw settings object, or a call naming the key.
func TestTangentModeAndCheckpointHaveNoReader(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		for _, key := range []string{"tangentMode", "checkpoint"} {
			t.Run(key, func(t *testing.T) {
				wire := scanRe(`\{key:(` + jsIdent + `)\.` + key + `,wire:(` + jsIdent + `)\("` + key + `"\),messages:`)
				ms := findAround(wire, "."+key+",wire:", b.src)
				if len(ms) != 1 {
					t.Fatalf("found %d session-door wire entries for %s, want 1; re-read where KAS takes it", len(ms), key)
				}
				registry, wireFn := b.src[ms[0][2]:ms[0][3]], b.src[ms[0][4]:ms[0][5]]

				if n := len(memberSites(b.src, registry, key)); n != 1 {
					t.Errorf("%s.%s occurs %d times, want only the wire entry; a new reader may gate fork or Rewind",
						registry, key, n)
				}

				for _, read := range []string{".data." + key, ".data?." + key, `["` + key + `"]`, "." + key + ".enabled", "." + key + "?.enabled"} {
					if n := len(memberSites(b.src, "", read)); n != 0 {
						t.Errorf("found %d reads %s; a new reader may gate fork or Rewind", n, read)
					}
				}

				named := shortRe(`(new )?(` + jsIdent + `)\((?:[^()]*,)?"` + key + `"\)`)
				for _, m := range findAround(named, `"`+key+`")`, b.src) {
					if m[2] < 0 && b.src[m[4]:m[5]] != wireFn {
						t.Errorf("%s names %q; a new reader may gate fork or Rewind", b.src[m[0]:m[1]], key)
					}
				}
			})
		}
	})
}

// memberSites returns where src holds obj followed by member, with no identifier byte after it and, for a named
// obj, none before it. An empty obj matches member wherever it ends a name.
func memberSites(src, obj, member string) []int {
	lit := member
	if obj != "" {
		lit = obj + "." + member
	}
	var sites []int
	for _, at := range indexesOf(src, lit) {
		end := at + len(lit)
		if obj != "" && at > 0 && (isIdentByte(src[at-1], true) || src[at-1] == '.') {
			continue
		}
		if end == len(src) || !isIdentByte(src[end], true) {
			sites = append(sites, at)
		}
	}
	return sites
}

// numberLiteralBinding returns the numeric literal, exponent forms included, assigned to ident, failing unless there
// is exactly one.
func numberLiteralBinding(src, ident string) (float64, error) {
	re := shortRe(`(?:^|[^A-Za-z0-9_$.])` + regexp.QuoteMeta(ident) + `=([0-9]+(?:\.[0-9]+)?(?:e[0-9]+)?)[,;)]`)
	ms := allSubmatches(src, findAround(re, ident+"=", src))
	if len(ms) != 1 {
		return 0, fmt.Errorf("%s: found %d numeric assignments, want exactly 1", ident, len(ms))
	}
	return strconv.ParseFloat(ms[0][1], 64)
}

// containsBinding reports whether src assigns exactly the text binding, with no identifier byte before its name.
func containsBinding(src, binding string) bool {
	for _, at := range indexesOf(src, binding) {
		if at == 0 || !isIdentByte(src[at-1], true) {
			return true
		}
	}
	return false
}

// discoverOneAround returns the one distinct group-1 match of re around lit.
func discoverOneAround(t *testing.T, what string, re *regexp.Regexp, lit, src string) string {
	t.Helper()
	seen := map[string]bool{}
	for _, m := range findAround(re, lit, src) {
		seen[src[m[2]:m[3]]] = true
	}
	if len(seen) != 1 {
		t.Fatalf("%s: found %d candidates %v in the bundle, want exactly 1", what, len(seen), slices.Sorted(maps.Keys(seen)))
	}
	return slices.Collect(maps.Keys(seen))[0]
}

// numberBinding returns the integer literal assigned to ident, failing unless there is exactly one.
func numberBinding(src, ident string) (int, error) {
	var vals []int
	for _, at := range literalSites(src, ident+"=", false) {
		rest := src[at+len(ident)+1:]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end == 0 || end < len(rest) && isIdentByte(rest[end], true) {
			continue
		}
		n, err := strconv.Atoi(rest[:end])
		if err != nil {
			return 0, err
		}
		vals = append(vals, n)
	}
	if len(vals) != 1 {
		return 0, fmt.Errorf("%s: found %d integer assignments %v, want exactly 1", ident, len(vals), vals)
	}
	return vals[0], nil
}

// stringArrayBinding returns the array of string literals assigned to ident, failing unless there is exactly one.
func stringArrayBinding(src, ident string) ([]string, error) {
	var found [][]string
	for _, at := range literalSites(src, ident+`=["`, false) {
		arr := jsBracketed(src, at+len(ident)+1)
		var vals []string
		for item := range strings.SplitSeq(strings.Trim(arr, "[]"), ",") {
			v, err := strconv.Unquote(item)
			if err != nil {
				return nil, fmt.Errorf("%s: %q is not a string literal", ident, item)
			}
			vals = append(vals, v)
		}
		found = append(found, vals)
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("%s: found %d string-array assignments, want exactly 1", ident, len(found))
	}
	return found[0], nil
}

// TestBundledLanguageServersAreKiroServers pins the Code intelligence row's claim: every language server
// bundled-tools.json marks lsp is a server in kiro-cli's language table, so installing it turns on the code tool's
// language-server operations for that language, and the row names its language (code-intel-status.ts LANGUAGE_OF).
func TestBundledLanguageServersAreKiroServers(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "bundled-tools.json"))
	if err != nil {
		t.Fatal(err)
	}
	ts, err := os.ReadFile(filepath.Join("..", "..", "static-src", "code-intel-status.ts"))
	if err != nil {
		t.Fatal(err)
	}
	labelled := map[string]bool{}
	for _, m := range languageLabelRe.FindAllStringSubmatch(string(ts), -1) {
		labelled[m[1]] = true
	}
	var doc struct {
		Entries map[string]struct {
			Lsp bool `json:"lsp"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode bundled-tools.json: %v", err)
	}
	var bundled []string
	for name, e := range doc.Entries {
		if e.Lsp {
			bundled = append(bundled, name)
		}
	}
	if len(bundled) == 0 {
		t.Fatal("bundled-tools.json marks no entry lsp")
	}
	for _, name := range slices.Sorted(slices.Values(bundled)) {
		if !labelled[name] {
			t.Errorf("bundled language server %s has no language in code-intel-status.ts LANGUAGE_OF %v", name, labelled)
		}
	}
	forEachBundle(t, func(t *testing.T, b bundle) {
		servers := map[string]string{}
		for _, m := range allSubmatches(b.src, findAround(lspServerRowRe, `",command:"`, b.src)) {
			servers[m[2]] = m[1]
		}
		if servers["gopls"] != "go" {
			t.Fatalf("kiro-cli's language table maps gopls to %q, want go: the table's shape moved (%d rows read)",
				servers["gopls"], len(servers))
		}
		for _, name := range slices.Sorted(slices.Values(bundled)) {
			if _, ok := servers[name]; !ok {
				t.Errorf("bundled language server %s is not in kiro-cli's language table %v", name, servers)
			}
		}
	})
}
