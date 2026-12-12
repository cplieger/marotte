package kascap

import (
	"regexp"
	"slices"
	"testing"
)

var (
	// deviceMemoryGrantRe is one memoryMode or memoryReflection row of the grant table _kiro/configuration/set checks
	// a client's write against.
	deviceMemoryGrantRe = regexp.MustCompile(`\{kind:"setting",setting:[\w$]+\.(memoryMode|memoryReflection),layer:"([a-z-]+)"`)
	// deviceMemoryFallbackRe is the frozen config the device read falls back to for an unstated row.
	deviceMemoryFallbackRe = regexp.MustCompile(`([\w$]+)=Object\.freeze\(\{mode:"disabled",reflection:!1\}\)`)
	// deviceMemoryReadRe is deviceMemorySettings' read: the two rows' composed values, each unstated one the
	// fallback's, explicit when a layer other than kiro-agent-defaults decides either row.
	deviceMemoryReadRe = regexp.MustCompile(`let ([\w$]+)=([\w$]+)\.value\(([\w$]+)\.memoryMode\),([\w$]+)=([\w$]+)\.value\(` +
		`([\w$]+)\.memoryReflection\),([\w$]+)=\[[\w$]+\.memoryMode,[\w$]+\.memoryReflection\]\.some\(([\w$]+)=>([\w$]+)\.` +
		`decidedBy\(([\w$]+)\)!=="kiro-agent-defaults"\);return\{config:[\w$]+\(\{mode:([\w$]+)\?\?([\w$]+)\.mode,` +
		`reflection:([\w$]+)===void 0\?([\w$]+)\.reflection:([\w$]+)==="on"\}\),source:([\w$]+)\?"explicit":"legacy"\}`)
	// chooseSessionMemoryRe is chooseSessionMemory: an explicit request, then an opt-out, then the device read.
	chooseSessionMemoryRe = regexp.MustCompile(`async function [\w$]+\(([\w$]+),([\w$]+)\)\{if\(([\w$]+)\.source==="explicit"\)return` +
		`\{choice:\{config:[\w$]+\(([\w$]+)\.config\),source:"explicit"\},origin:"request"\};if\(([\w$]+)\.optsOut\)return` +
		`\{choice:\{config:[\w$]+\(\{\.\.\.([\w$]+)\.config,mode:"disabled"\}\),source:"explicit"\},origin:"optOut"\};` +
		`let ([\w$]+)=await ([\w$]+)\.read\(\);return\{choice:([\w$]+),`)
	// recordedMemoryChoiceRe is session/load's memory choice: the record's config and source, replaced by the request's
	// own memory as an explicit choice when the request states one, both handed to forRecord.
	recordedMemoryChoiceRe = regexp.MustCompile(`async recordedMemoryChoice\(([\w$]+),([\w$]+),([\w$]+),([\w$]+)\)\{` +
		`let ([\w$]+)=\{config:[\w$]+\(([\w$]+)\.memoryConfig\),source:([\w$]+)\.memoryConfigSource\?\?"legacy"\},` +
		`([\w$]+)=([\w$]+)===void 0\?this\.captureMemoryConfig\(([\w$]+)\):void 0,([\w$]+)=([\w$]+)\?\.requestHasPreference===!0\?` +
		`\{config:([\w$]+)\.config,source:"explicit"\}:([\w$]+);return await this\.memoryChoices\.forRecord\(([\w$]+),([\w$]+),([\w$]+)\)\}`)
	// forRecordRe is MemoryChoiceSource.forRecord: an explicit record keeps its own config whatever the request says.
	forRecordRe = regexp.MustCompile(`async forRecord\(([\w$]+),([\w$]+),([\w$]+)\)\{return ([\w$]+)\.source==="explicit"\?` +
		`\{kind:"known",choice:([\w$]+)\}:await this\.withoutDecision\(([\w$]+),([\w$]+)\)\}`)
	// clientWithoutDecisionRe is MemoryChoiceSource.client's withoutDecision: a local session's record that is not
	// explicit takes the choice forRecord hands it, which is the load request's memory when the request states one.
	clientWithoutDecisionRe = regexp.MustCompile(`static client\(\)\{return new [\w$]+\(async\([\w$]+,[\w$]+\)=>\{.{0,200}?\},` +
		`([\w$]+)=>Promise\.resolve\(\{kind:"known",choice:([\w$]+)\}\)\)\}`)
	// memoryReflectionIDRe names the memoryReflection config option's constant.
	memoryReflectionIDRe = regexp.MustCompile(`[,;]([\w$]+)="memoryReflection"`)
	// reflectionArmRe is setSessionConfigOptionAdmitted's memoryReflection arm: an on or off value reaches
	// changeReflection.
	reflectionArmRe = regexp.MustCompile(`let ([\w$]+)=[\w$]+\.configId===([\w$]+),([\w$]+)=([\w$]+)&&\([\w$]+\.value==="on"\|\|` +
		`[\w$]+\.value==="off"\)\?[\w$]+\.value==="on":void 0;.{0,300}?([\w$]+)!==void 0\?await [\w$]+\.memory\.changeReflection\(([\w$]+)\)`)
	// changeReflectionRe is the session memory's changeReflection: it keeps the record's mode, sets the reflection and
	// decides the record explicit.
	changeReflectionRe = regexp.MustCompile(`async changeReflection\(([\w$]+)\)\{.{0,100}?await this\.writeRecord\([^,]+,` +
		`([\w$]+)=>\(\{config:\{\.\.\.([\w$]+)\.config,reflection:([\w$]+)\},source:"explicit"\}\)\)`)
	// memoryPolicyRe is deriveMemoryPolicy: a deny permission gives the frozen all-off policy, whatever the mode.
	memoryPolicyRe = regexp.MustCompile(`function ([\w$]+)\(([\w$]+),([\w$]+),([\w$]+)="allow"\)\{if\(!([\w$]+)\|\|` +
		`([\w$]+)\.mode==="disabled"\|\|([\w$]+)==="deny"\)return\{\.\.\.([\w$]+),permission:([\w$]+)\}`)
	// memoryOffPolicyRe is that frozen policy: no index, no tool, no writes, no extraction.
	memoryOffPolicyRe = regexp.MustCompile(`([\w$]+)=Object\.freeze\(\{injectIndex:!1,toolEnabled:!1,allowWrites:!1,` +
		`autoExtraction:!1,permission:"deny"\}\)`)
	// memoryPermissionRe is the session's memory permission: the policy's effect on context/<the memory resource>.
	memoryPermissionRe = regexp.MustCompile(`function ([\w$]+)\(([\w$]+)\)\{return ([\w$]+)\.mayRestrict\("context"\)\?` +
		`([\w$]+)\.resourceEffect\("context",([\w$]+)\):"allow"\}`)
	// memoryResourceRe names the memory resource's constant.
	memoryResourceRe = regexp.MustCompile(`[,;]([\w$]+)="memory";`)
	// resolveMemoryPolicyRe is a session's live policy read: deriveMemoryPolicy over the record's config and the
	// session policy's memory permission, evaluated at each call.
	resolveMemoryPolicyRe = regexp.MustCompile(`resolveMemoryPolicy:[\w$]+\(\(\)=>([\w$]+)\([\w$]+\.memoryEnabled&&` +
		`[\w$]+\.memory\.storeReadable,[\w$]+\.memory\.choice\.config,([\w$]+)\([\w$]+\.policySession\)\)`)
	// memoryWriteCheckRe is the check before each memory write: a resolved policy whose tool is off or whose permission
	// is deny refuses it.
	memoryWriteCheckRe = regexp.MustCompile(`let ([\w$]+)=[\w$]+\?\.resolveMemoryPolicy\?\.\(\);if\(!this\.allowWrites\|\|` +
		`([\w$]+)!==void 0&&!([\w$]+)\.allowWrites\)throw [\w$]+\("add"\);if\(([\w$]+)!==void 0&&\(!([\w$]+)\.toolEnabled\|\|` +
		`([\w$]+)\.permission==="deny"\)\)throw`)
	// stepMemoryRe is a workflow step's session options: its memory is the run state's, fixed when the run was created.
	stepMemoryRe = regexp.MustCompile(`memoryConfig:[\w$]+\(([\w$]+)\.state\.memoryConfig\),memoryConfigSource:([\w$]+)\.state\.memoryConfigSource`)
)

// TestRetainedMemoryChoiceMatchesBundle pins the premise of the upgrade note on memory (README "Privacy",
// docs/hardening.md): a session marotte loads keeps the memory its record holds when that record is explicit, whatever
// the load sends, and a run's steps take the memory its state was created with. So a run started before the upgrade
// with memory on keeps it, steps included, until it ends, and no marotte door can turn it off.
func TestRetainedMemoryChoiceMatchesBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		loaded := false
		for _, m := range recordedMemoryChoiceRe.FindAllStringSubmatch(b.src, -1) {
			rec, meta, parent, fallback, record := m[1], m[2], m[3], m[4], m[5]
			captured, chosen := m[8], m[11]
			loaded = loaded || (m[6] == rec && m[7] == rec && m[9] == parent && m[10] == meta && m[12] == captured &&
				m[13] == captured && m[14] == record && m[15] == chosen && m[16] == record && m[17] == fallback)
		}
		if !loaded {
			t.Error("session/load no longer hands forRecord the record's memory choice beside the request's; re-judge " +
				"the upgrade note that a run started before the upgrade keeps its memory choice")
		}
		kept := false
		for _, m := range forRecordRe.FindAllStringSubmatch(b.src, -1) {
			request, record, fallback := m[1], m[2], m[3]
			kept = kept || (m[4] == record && m[5] == record && m[6] == request && m[7] == fallback)
		}
		if !kept {
			t.Error("forRecord no longer keeps an explicit record's memory over the request's; re-judge the upgrade " +
				"note and whether a host reload's memory off now reaches a retained run")
		}
		if steps := stepMemoryRe.FindAllStringSubmatch(b.src, -1); len(steps) == 0 ||
			!slices.ContainsFunc(steps, func(m []string) bool { return m[1] == m[2] }) {
			t.Error("a workflow step no longer takes its memory from the run state; re-judge the upgrade note's " +
				"\"steps included\"")
		}
	})
}

// TestLoadMemoryRouteMatchesBundle pins the premises of a chat load stating a device memory that writes nothing
// (SessionSpawn.LoadStatesMemory) and of the bridge turning reflection off on a record that kept memory on: a record
// that is not explicit takes the load's memory, a memoryReflection set reaches changeReflection, and that change keeps
// the mode and decides the record explicit, so it must never reach a record a load could still replace.
func TestLoadMemoryRouteMatchesBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		if !slices.ContainsFunc(clientWithoutDecisionRe.FindAllStringSubmatch(b.src, -1), func(m []string) bool { return m[1] == m[2] }) {
			t.Error("a local session's record that is not explicit no longer takes the load's memory; re-judge whether a " +
				"load stating memory off reaches a chat recorded before the device choice")
		}
		ids := map[string]bool{}
		for _, m := range memoryReflectionIDRe.FindAllStringSubmatch(b.src, -1) {
			ids[m[1]] = true
		}
		if !slices.ContainsFunc(reflectionArmRe.FindAllStringSubmatch(b.src, -1), func(m []string) bool {
			return ids[m[2]] && m[1] == m[4] && m[3] == m[5] && m[3] == m[6]
		}) {
			t.Error("a memoryReflection set_config_option no longer reaches changeReflection; re-judge the bridge's " +
				"reflection off on a record that kept memory on")
		}
		if !slices.ContainsFunc(changeReflectionRe.FindAllStringSubmatch(b.src, -1), func(m []string) bool {
			return m[2] == m[3] && m[4] == m[1]
		}) {
			t.Error("changeReflection no longer keeps the mode and decides the record explicit; re-judge when the bridge " +
				"may turn reflection off")
		}
	})
}

// TestDeviceMemoryDefaultMatchesBundle pins the premises of the Memory setting (internal/agent/memory_mode.go and
// the withheld memory row): KAS grants a client memoryMode and memoryReflection at user-local only, a session/new
// with no memory field and no opt-out takes the device read, and that read takes each row's composed value, an
// unstated one falling back to {disabled, false}, which is what translate.DeviceMemoryView reads from the view.
func TestDeviceMemoryDefaultMatchesBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		grants := map[string][]string{}
		for _, m := range deviceMemoryGrantRe.FindAllStringSubmatch(b.src, -1) {
			grants[m[1]] = append(grants[m[1]], m[2])
		}
		for _, setting := range []string{"memoryMode", "memoryReflection"} {
			if !slices.Equal(grants[setting], []string{"user-local"}) {
				t.Errorf("KAS grants %s at %v, want [user-local]; re-judge configurationDeviceLayer in internal/agent", setting, grants[setting])
			}
		}

		fallbacks := map[string]bool{}
		for _, m := range deviceMemoryFallbackRe.FindAllStringSubmatch(b.src, -1) {
			fallbacks[m[1]] = true
		}
		read := false
		for _, m := range deviceMemoryReadRe.FindAllStringSubmatch(b.src, -1) {
			mode, view, rows, reflection, explicit := m[1], m[2], m[3], m[4], m[7]
			read = read || (m[5] == view && m[6] == rows && m[9] == view && m[8] == m[10] && m[11] == mode &&
				m[13] == reflection && m[15] == reflection && m[12] == m[14] && fallbacks[m[12]] && m[16] == explicit)
		}
		if !read {
			t.Fatal("deviceMemorySettings no longer reads the composed memoryMode and memoryReflection rows with " +
				"{mode: disabled, reflection: false} for an unstated one; re-judge what an unset Memory reads as in " +
				"translate.DeviceMemoryView and which rows PUT /api/memory/mode writes")
		}

		chosen := false
		for _, m := range chooseSessionMemoryRe.FindAllStringSubmatch(b.src, -1) {
			req := m[1]
			chosen = chosen || (m[3] == req && m[4] == req && m[5] == req && m[6] == req && m[8] == m[2] && m[9] == m[7])
		}
		if !chosen {
			t.Error("chooseSessionMemory no longer takes the device read for a request with no memory and no opt-out; " +
				"re-judge withholding the memory row on chat and host doors")
		}
	})
}

// TestMemoryOffRuleMatchesBundle pins the premises of internal/agent's memoryOffRule, a user-scope deny on context/memory
// held while the device mode is Off: each memory write reads the session's policy again, that policy takes the session
// policy's effect on context/memory, and a deny gives the all-off policy whatever mode the session's record holds, so
// the rule stops a session KAS decided read_write explicitly without a reload.
func TestMemoryOffRuleMatchesBundle(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		off := map[string]bool{}
		for _, m := range memoryOffPolicyRe.FindAllStringSubmatch(b.src, -1) {
			off[m[1]] = true
		}
		derive := map[string]bool{}
		for _, m := range memoryPolicyRe.FindAllStringSubmatch(b.src, -1) {
			if m[5] == m[2] && m[6] == m[3] && m[7] == m[4] && off[m[8]] && m[9] == m[4] {
				derive[m[1]] = true
			}
		}
		resources := map[string]bool{}
		for _, m := range memoryResourceRe.FindAllStringSubmatch(b.src, -1) {
			resources[m[1]] = true
		}
		permission := map[string]bool{}
		for _, m := range memoryPermissionRe.FindAllStringSubmatch(b.src, -1) {
			if m[3] == m[2] && m[4] == m[2] && resources[m[5]] {
				permission[m[1]] = true
			}
		}
		if !slices.ContainsFunc(resolveMemoryPolicyRe.FindAllStringSubmatch(b.src, -1), func(m []string) bool {
			return derive[m[1]] && permission[m[2]]
		}) {
			t.Error("a session's memory policy no longer turns everything off under a context/memory deny; re-judge " +
				"whether the Memory Off rule still stops a chat KAS decided read_write")
		}
		if !slices.ContainsFunc(memoryWriteCheckRe.FindAllStringSubmatch(b.src, -1), func(m []string) bool {
			return m[2] == m[1] && m[3] == m[1] && m[4] == m[1] && m[5] == m[1] && m[6] == m[1]
		}) {
			t.Error("a memory write no longer re-reads the session's policy and refuses a deny; re-judge whether the " +
				"Memory Off rule reaches an open chat without a reload")
		}
	})
}
