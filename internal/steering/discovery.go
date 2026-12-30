package steering

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/core/pathinside"
	"github.com/cplieger/marotte/internal/sanitize"
)

// docEntry is one classified per-repo steering markdown file: basename plus front-matter fields.
type docEntry struct {
	Filename    string // basename, e.g. "notes.md"
	Inclusion   string // "always" | "fileMatch" | "manual" | "auto"; defaults to "always"
	FileMatch   string // glob pattern when Inclusion == "fileMatch"; empty otherwise
	Description string // human-readable description from the description field
}

func writeRepoSteering(b *strings.Builder, repo string, docs []docEntry) {
	always := make([]docEntry, 0, len(docs))
	matched := make([]docEntry, 0, len(docs))
	manual := make([]docEntry, 0, len(docs))
	for _, d := range docs {
		switch d.Inclusion {
		case inclusionFileMatch:
			matched = append(matched, d)
		case inclusionManual, inclusionAuto:
			// "auto" is on demand like "manual": KAS offers both as slash commands.
			manual = append(manual, d)
		default:
			always = append(always, d)
		}
	}
	if len(always) > 0 {
		fmt.Fprintf(b, "  - **Always-loaded steering** (read these as soon as you start working in `%s/`):\n", repo)
		for _, d := range always {
			writeSteeringEntry(b, repo, d)
		}
	}
	if len(matched) > 0 {
		fmt.Fprintf(b, "  - **File-match steering** (read when touching matching paths in `%s/`):\n", repo)
		for _, d := range matched {
			writeSteeringEntry(b, repo, d)
		}
	}
	if len(manual) > 0 {
		fmt.Fprintf(b, "  - **Manual steering** (read on demand or when invoked via `#name`):\n")
		for _, d := range manual {
			writeSteeringEntry(b, repo, d)
		}
	}
}

func writeSteeringEntry(b *strings.Builder, repo string, d docEntry) {
	fmt.Fprintf(b, "    - `%s/.kiro/steering/%s`", repo, d.Filename)
	writeEntryTail(b, d)
}

// writeEntryTail writes an entry's pattern and description, each bounded: both are untrusted
// front matter sent on every model call.
func writeEntryTail(b *strings.Builder, d docEntry) {
	switch {
	case len(d.FileMatch) > maxFileMatchBytes:
		b.WriteString(" (matches the `fileMatchPattern` in its front matter)")
	case d.FileMatch != "":
		fmt.Fprintf(b, " (matches `%s`)", d.FileMatch)
	}
	if d.Description != "" {
		fmt.Fprintf(b, " — %s", capWords(d.Description, maxDescWords))
	}
	b.WriteString("\n")
}

// writeRepoSteeringInstructions tells the agent to read per-repo steering: the agent boots
// in workDir, so kiro-cli auto-loads steering only at that level.
func writeRepoSteeringInstructions(b *strings.Builder, workDir string) {
	b.WriteString("### Per-repo .kiro protocol\n\n")
	b.WriteString("kiro-cli loads `.kiro/` only from `" + workDir + "`, so the repos' `.kiro/` content listed above ")
	b.WriteString("is not loaded. Use the list as a routing table:\n\n")
	b.WriteString("- When you start working in a repo (a prompt names it, or you read, edit or cd into it), ")
	b.WriteString("read its \"Always-loaded steering\" files.\n")
	b.WriteString("- Before opening or editing a file that matches a \"File-match\" pattern, read that doc or skill.\n")
	b.WriteString("- Read a \"Manual\" steering doc or a skill when the task or the user calls for it.\n")
	// KAS loads agents and hooks only from a session root's .kiro/, and no nested repo is one.
	b.WriteString("- Custom agents are listed for awareness: this session cannot load or switch to them.\n")
	b.WriteString("- Hooks do not run for nested repos: when you perform a hook's trigger action, run its command ")
	b.WriteString("yourself (for an agent hook, act on its prompt).\n")
	b.WriteString("- One read per session is enough. The list is a snapshot from session start: read a doc added ")
	b.WriteString("or edited since then directly with read_file.\n\n")
}

// writeRepoSkills renders the per-repo skills inventory: file-match skills apart, since a path
// triggers them, and every other skill read when its description matches the task.
func writeRepoSkills(b *strings.Builder, repo string, docs []docEntry) {
	matched := make([]docEntry, 0, len(docs))
	other := make([]docEntry, 0, len(docs))
	for _, d := range docs {
		if d.Inclusion == inclusionFileMatch {
			matched = append(matched, d)
		} else {
			other = append(other, d)
		}
	}
	if len(matched) > 0 {
		fmt.Fprintf(b, "  - **File-match skills** (`%s/.kiro/skills/`):\n", repo)
		for _, d := range matched {
			writeSkillEntry(b, repo, d)
		}
	}
	if len(other) > 0 {
		fmt.Fprintf(b, "  - **Skills** (`%s/.kiro/skills/`; read a SKILL.md when its description matches the task):\n", repo)
		for _, d := range other {
			writeSkillEntry(b, repo, d)
		}
	}
}

func writeSkillEntry(b *strings.Builder, repo string, d docEntry) {
	fmt.Fprintf(b, "    - `%s/.kiro/skills/%s`", repo, d.Filename)
	writeEntryTail(b, d)
}

// capWords keeps s's first n words and at most maxDescBytes of them, marking a cut with " …".
func capWords(s string, n int) string {
	cut := false
	if f := strings.Fields(s); len(f) > n {
		s, cut = strings.Join(f[:n], " "), true
	}
	if len(s) > maxDescBytes {
		s, cut = strings.TrimRight(truncateUTF8(s, maxDescBytes), " "), true
	}
	if cut {
		return s + " …"
	}
	return s
}

// findRepoDocs returns a repo's `.kiro/steering/` markdown files classified by inclusion
// mode (default "always"), within findMdDocsInDir's caps, and the directory's dirCount.
func findRepoDocs(repoDir string) (docs []docEntry, seen dirCount) {
	return findMdDocsInDir(filepath.Join(repoDir, ".kiro", "steering"))
}

// Parse is the one front-matter parser. The free-text fields are defused HERE, in the one consumer
// that writes them into agent-authoritative markdown (internal/server's JSON needs no defuse).
func parseSteeringFrontmatter(data []byte) docEntry {
	fm := Parse(data)
	return docEntry{
		Inclusion:   fm.Inclusion,
		FileMatch:   defuse(fm.FileMatch),
		Description: defuse(fm.Description),
	}
}

// normalizeInclusion validates an inclusion value, folding unknown or empty to "always". FOUR
// values: KAS's schema declares "auto" too, an ON-DEMAND mode; folding it to "always" would
// claim the opposite about token cost.
func normalizeInclusion(v string) string {
	switch v {
	case inclusionFileMatch:
		return inclusionFileMatch
	case inclusionManual:
		return inclusionManual
	case inclusionAuto:
		return inclusionAuto
	default:
		return inclusionAlways
	}
}

// findRepoSkills scans `.kiro/skills/` for skills (isSkillDir; one with no SKILL.md renders with
// no description) and returns keepByRank's share of the first maxScannedEntries, with the
// directory's dirCount.
func findRepoSkills(repoDir string) (skills []docEntry, seen dirCount) {
	dir := filepath.Join(repoDir, ".kiro", "skills")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, dirCount{}
	}
	out := make([]docEntry, 0, min(len(entries), maxScannedEntries))
	total := 0
	for _, e := range entries {
		if !isSkillDir(dir, e) {
			continue
		}
		data, _ := readCappedFile(filepath.Join(dir, e.Name(), "SKILL.md"), FrontMatterReadCap)
		total++
		if len(out) >= maxScannedEntries {
			continue
		}
		doc := parseSteeringFrontmatter(data)
		doc.Filename = defuse(e.Name()) + "/SKILL.md"
		out = append(out, doc)
	}
	seen = countRanks(out, skillRank, total)
	return keepByRank(out, skillRank), seen
}

// agentEntry is a custom agent config found in `.kiro/agents/`.
type agentEntry struct {
	Name string // from JSON "name" field
}

// findRepoAgents scans `.kiro/agents/` for agent configs, collapsing each
// `.json`/`.md` pair to ONE agent through DedupeAgentFiles. It returns the first
// 10 distinct agents and how many there are.
func findRepoAgents(repoDir string) (agents []agentEntry, total int) {
	all := readAgentFiles(filepath.Join(repoDir, ".kiro", "agents"))
	if len(all) == 0 {
		return nil, 0
	}
	out := make([]agentEntry, 0, min(len(all), 10))
	for _, a := range all[:min(len(all), 10)] {
		out = append(out, agentEntry{Name: defuse(a.Base)})
	}
	return out, len(all)
}

// readAgentFiles is DedupeAgentFiles over the agents directory dir; an unreadable dir has none.
func readAgentFiles(dir string) []AgentFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	return DedupeAgentFiles(entries, func(name string) (fs.FileInfo, error) {
		return os.Stat(filepath.Join(dir, name))
	})
}

// HookEntry is one hook from a `.kiro/hooks/*.json` document.
type HookEntry struct {
	Filename string
	Name     string // hook name from the v1 envelope
	Trigger  string // PascalCase trigger: "SessionStart", "PreToolUse", "PostFileSave", …
	Command  string // truncated action preview (command, or prompt for agent hooks)
	ID       string // the entry's HookDefinition.ID, empty when it is not a JSON value
}

// hookArray is a hook document's "hooks" array, read by its exact key as KAS reads it: an
// encoding/json struct tag matches any case, so a "Hooks" key would pass for an array KAS ignores.
func hookArray(data []byte) ([]json.RawMessage, bool) {
	var doc map[string]json.RawMessage
	var hooks []json.RawMessage
	if json.Unmarshal(data, &doc) != nil || json.Unmarshal(doc["hooks"], &hooks) != nil {
		return nil, false
	}
	return hooks, true
}

// HookEntryParsedIDs is each entry's HookDefinition.ID with every number read as kiro-cli's JSON.parse reads it, an
// identity kiro-cli's own rewrite of the file keeps while it respells the numbers (30.0 as 30).
func HookEntryParsedIDs(data []byte) []string {
	hooks, ok := hookArray(data)
	if !ok {
		return nil
	}
	out := make([]string, len(hooks))
	for i, raw := range hooks {
		out[i] = entryDigest(raw, false)
	}
	return out
}

// hookEntryID is one raw hooks-array entry's identity, "" when it is not JSON: the hex SHA-256 of
// the entry with `enabled` removed and its keys sorted at every level, values compacted. Every
// field the file holds counts, timeout and any field KAS does not list included; enabled is left
// out because it is the field a toggle writes. The docs scan and GET /api/hooks both send it, and a
// toggle presents it so the write reaches the entry the page showed.
func hookEntryID(raw json.RawMessage) string {
	// Numbers as written (json.Number): a float64 would round integers past 2^53 together.
	return entryDigest(raw, true)
}

// entryDigest hashes raw with enabled removed and its keys sorted; asWritten keeps each number's
// spelling, otherwise each number is the value kiro-cli's JSON.parse then JSON.stringify gives it.
func entryDigest(raw json.RawMessage, asWritten bool) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var entry any
	if dec.Decode(&entry) != nil {
		return ""
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ""
	}
	if m, ok := entry.(map[string]any); ok {
		delete(m, "enabled")
	}
	if !asWritten {
		entry = asJSONParsed(entry)
	}
	// encoding/json writes map keys sorted, so equal entries encode to equal bytes.
	canon, err := json.Marshal(entry)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:16])
}

// asJSONParsed is v with every number as JSON.stringify writes it back after JSON.parse: a float64,
// -0 as 0, and one past float64's range as null (a non-finite number). encoding/json writes the
// rest of a float64 as ECMAScript does.
func asJSONParsed(v any) any {
	switch t := v.(type) {
	case json.Number:
		// A decoder's json.Number always parses; past float64's range ParseFloat answers ±Inf.
		f, _ := strconv.ParseFloat(t.String(), 64)
		switch {
		case math.IsInf(f, 0):
			return nil
		case f == 0:
			return 0.0
		}
		return f
	case map[string]any:
		for k, x := range t {
			t[k] = asJSONParsed(x)
		}
	case []any:
		for i, x := range t {
			t[i] = asJSONParsed(x)
		}
	}
	return v
}

// findRepoHooks scans `.kiro/hooks/` for JSON hook documents. Each file
// is a v1 envelope carrying one or more hooks; every enabled hook renders as
// its own entry, and a disabled one is left out, as KAS never runs it. It
// returns the first 10, and more reports an 11th.
func findRepoHooks(repoDir string) (hooks []HookEntry, more bool) {
	dir := filepath.Join(repoDir, ".kiro", "hooks")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var out []HookEntry
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, _ := readCappedFile(path, 16<<10)
		defs := HookDefinitions(data)
		for i := range defs {
			if !defs[i].Enabled {
				continue
			}
			if len(out) >= 10 {
				return out, true
			}
			h := hookEntryFor(&defs[i])
			h.Filename = defuse(e.Name())
			out = append(out, h)
		}
	}
	return out, false
}

// ParseHooks parses a v1 hook document into its entries, every field defused. Exported for
// the REST docs scanner.
func ParseHooks(data []byte) []HookEntry {
	return parseHookDoc(data)
}

// parseHookDoc parses a v1 hook document:
//
//	{"version":"v1","hooks":[{name, trigger, matcher?,
//	  action:{type:"command"|"agent", command|prompt}, timeout?}]}
//
// the format Kiro's createHook tool writes. Malformed JSON or an empty hooks array yields nil.
func parseHookDoc(data []byte) []HookEntry {
	defs := HookDefinitions(data)
	if defs == nil {
		return nil
	}
	out := make([]HookEntry, 0, len(defs))
	for i := range defs {
		out = append(out, hookEntryFor(&defs[i]))
	}
	return out
}

// hookEntryFor is d's entry, every field defused, with no Filename.
func hookEntryFor(d *HookDefinition) HookEntry {
	preview := d.Command
	if d.ActionType == hookActionAgent {
		preview = d.Prompt
	}
	return HookEntry{
		Name:    defuse(d.Name),
		Trigger: defuse(d.Trigger),
		Command: capPreview(defuse(preview)),
		ID:      d.ID,
	}
}

// hookActionAgent is the v1 action type of a hook that prompts the agent.
const hookActionAgent = "agent"

// HookDefinition is one hooks-array entry as its file holds it, every field read by its exact
// key as KAS reads it, with no cap or defusing.
type HookDefinition struct {
	Name       string
	Trigger    string
	ActionType string // command | agent
	Command    string
	Prompt     string
	ID         string // the entry's identity (hookEntryID)
	// Enabled is the entry's flag, true when it sets none or null (KAS reads `enabled ?? true`).
	Enabled bool
}

// HookDefinitions are a v1 hook document's entries by index; nil when it is not a JSON object
// with a hooks array. An entry of another shape reads as empty fields.
func HookDefinitions(data []byte) []HookDefinition {
	hooks, ok := hookArray(data)
	if !ok {
		return nil
	}
	out := make([]HookDefinition, 0, len(hooks))
	for _, raw := range hooks {
		var entry, action map[string]json.RawMessage
		_ = json.Unmarshal(raw, &entry)
		_ = json.Unmarshal(entry["action"], &action)
		enabled := true
		if v, set := entry["enabled"]; set && string(v) != "null" {
			enabled = false
			_ = json.Unmarshal(v, &enabled)
		}
		out = append(out, HookDefinition{
			Name:       exactString(entry, "name"),
			Trigger:    exactString(entry, "trigger"),
			ActionType: exactString(action, "type"),
			Command:    exactString(action, "command"),
			Prompt:     exactString(action, "prompt"),
			ID:         hookEntryID(raw),
			Enabled:    enabled,
		})
	}
	return out
}

// exactString is m's string at exactly key k, "" when it is absent or not a string.
func exactString(m map[string]json.RawMessage, k string) string {
	var v string
	_ = json.Unmarshal(m[k], &v)
	return v
}

// HookRowName is the name the docs scan shows for a hook named name in hook file file: its
// defused name, or the file's stem when it has none.
func HookRowName(name, file string) string {
	return cmp.Or(defuse(name), strings.TrimSuffix(filepath.Base(file), ".json"))
}

// capPreview keeps at most 80 bytes of s, marking a cut with "...".
func capPreview(s string) string {
	if len(s) > 80 {
		return truncateUTF8(s, 77) + "..."
	}
	return s
}

// defuse flattens control characters, strips hidden Unicode, swaps backticks for quotes and splits
// Kiro's `#[[` file-reference opener: every workspace-derived string must pass it before landing in
// environment.md, which kiro-cli treats as authoritative. A raw newline could forge a line, a
// backtick close a span, and `#[[file:x]]` inline a file. The split runs last so a stripped rune
// cannot rejoin an opener.
func defuse(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		case '`':
			return '\''
		}
		return r
	}, s)
	return strings.ReplaceAll(sanitize.Unicode(s), "#[[", "#[ [")
}

// findMdDocsInDir classifies a flat directory's `.md` files by their front matter, reading the
// first maxScannedEntries, and returns keepByRank's share with the directory's dirCount.
func findMdDocsInDir(dir string) (docs []docEntry, seen dirCount) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, dirCount{}
	}
	out := make([]docEntry, 0, min(len(entries), maxScannedEntries))
	total := 0
	for _, e := range entries {
		if !isSteeringDoc(e) {
			continue
		}
		total++
		if len(out) >= maxScannedEntries {
			continue
		}
		data, _ := readCappedFile(filepath.Join(dir, e.Name()), FrontMatterReadCap)
		doc := parseSteeringFrontmatter(data)
		doc.Filename = defuse(e.Name())
		out = append(out, doc)
	}
	seen = countRanks(out, docRank, total)
	return keepByRank(out, docRank), seen
}

// Discovery reads front matter for up to maxScannedEntries of a directory's entries, each read
// capped at FrontMatterReadCap, and keeps maxRepoEntries of them, ranked, so an entry among the
// first maxScannedEntries by filename is kept before any lower-ranked one; past that window only
// the overflow count shows it.
const (
	maxScannedEntries = 100
	maxRepoEntries    = 20
)

// dirCount is how many entries a directory holds, and how many of each routing rank discovery
// read: the entries past maxScannedEntries have no rank.
type dirCount struct {
	byRank [routingRanks]int
	total  int
}

func countRanks(read []docEntry, rankOf func(docEntry) int, total int) dirCount {
	c := dirCount{total: total}
	for _, d := range read {
		c.byRank[rankOf(d)]++
	}
	return c
}

// keepByRank keeps the first maxRepoEntries of entries by routing rank, each rank in the
// directory's filename order.
func keepByRank(entries []docEntry, rankOf func(docEntry) int) []docEntry {
	slices.SortStableFunc(entries, func(a, b docEntry) int { return cmp.Compare(rankOf(a), rankOf(b)) })
	return entries[:min(len(entries), maxRepoEntries)]
}

func isSteeringDoc(e os.DirEntry) bool {
	return !e.IsDir() && !strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), ".md")
}

// isEmptyDir reports whether dir lists no entries; an unreadable one counts as empty.
func isEmptyDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err != nil || len(entries) == 0
}

// isSkillDir reports whether skills/<e> is a skill: a non-dot directory, or a link to one inside
// `.kiro` (KAS follows a linked skill directory), that holds anything. KAS skips one with no
// SKILL.md, but it is listed as a broken skill to repair; an empty one has nothing to show.
func isSkillDir(skills string, e os.DirEntry) bool {
	if strings.HasPrefix(e.Name(), ".") {
		return false
	}
	p := filepath.Join(skills, e.Name())
	switch {
	case e.Type()&os.ModeSymlink != 0:
		if !linksToSkill(p, skills) {
			return false
		}
	case !e.IsDir():
		return false
	}
	return !isEmptyDir(p)
}

// linksToSkill reports whether link resolves beneath skills' `.kiro` and neither to skills nor to
// a directory holding it, which would list that tree as a skill. All three are resolved first,
// since `.kiro` or skills may itself be a link.
func linksToSkill(link, skills string) bool {
	target, err := filepath.EvalSymlinks(link)
	if err != nil {
		return false
	}
	resolvedKiro, err := filepath.EvalSymlinks(filepath.Dir(skills))
	if err != nil {
		return false
	}
	resolvedSkills, err := filepath.EvalSymlinks(skills)
	if err != nil {
		return false
	}
	return strings.HasPrefix(target, resolvedKiro+string(filepath.Separator)) &&
		!pathinside.Root(target).Contains(resolvedSkills)
}
