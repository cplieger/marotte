// The document-oriented `.kiro` inventory behind GET /api/workspace/kiro-docs: one row per
// file with its front-matter. Each category names its own root, so markdown no category claims
// gets no row.

package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/go/pathinside"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/spec"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/marotte/internal/workspace"
)

// Document categories, matching the page's sub-tabs. Wire values the client keys tabs off.
const (
	catSteering = "steering"
	catSkill    = "skill"
	catAgent    = "agent"
	catSpec     = "spec"
	catHook     = "hook"
	catPrompt   = "prompt"
)

const skillsDir = "skills"

// Per-category and overall bounds, set above any real corpus while still refusing an
// unbounded tree.
const (
	maxDocsPerCategory = 500
	maxDocsTotal       = 2000
	// maxSpecWalkDepth bounds the specs walk: `.kiro/specs/<feature>/<file>.md`
	// is two levels, so three allows one unexpected nesting level and no more.
	maxSpecWalkDepth = 3
	// mdSigDepth is sigDepth for a walkMarkdown category: the walk enters directories down to
	// maxSpecWalkDepth, so its files sit one level deeper.
	mdSigDepth = maxSpecWalkDepth + 1
)

// KiroDoc is one row on the configuration browser. Fields are per-category and mostly
// omitempty; the client shapes each tab's columns.
type KiroDoc struct {
	Category string `json:"category"`
	// Name is the row label: front-matter `name`, else the first H1, else the basename.
	Name string `json:"name"`
	Path string `json:"path"`
	// Group is the parent label for a nested category: a spec's feature
	// directory, a skill's skills directory. Three files named requirements.md in a flat list
	// identify nothing.
	Group string `json:"group,omitempty"`
	// Scope is a skill row's source: home, workspace or repo, as KAS's skill scan orders them.
	Scope string `json:"scope,omitempty"`

	Description string `json:"description,omitempty"`
	Inclusion   string `json:"inclusion,omitempty"`
	FileMatch   string `json:"file_match,omitempty"`
	Model       string `json:"model,omitempty"`

	// Trigger and Action carry a hook row (hooks are JSON, not markdown).
	Trigger string `json:"trigger,omitempty"`
	Action  string `json:"action,omitempty"`
	// HookFile and HookIndex name a hook row's hook as GET /api/hooks does: the hook file's
	// workspace-relative path and the hook's place in its hooks array, which KAS's hook id
	// carries as `#hook-<index>`. Absent HookIndex is 0.
	HookFile string `json:"hook_file,omitempty"`
	// HookEntry is the hook entry's steering.HookDefinition.ID identity, which GET /api/hooks sends as
	// entry and a toggle presents.
	HookEntry string `json:"hook_entry,omitempty"`

	// KASRefusal is a skill or agent row's refusal code (the refusal* constants): the kiro-cli load rule its bytes
	// break, a hint the client shows only once kiro-cli's own read left the file unloaded.
	KASRefusal string `json:"kas_refusal,omitempty"`

	// ModifiedAt is a skill or agent row's file mtime (a manifest-less skill's directory), absent when unknown. The
	// client judges a row against a kiro-cli read only when the file predates that read.
	ModifiedAt *time.Time `json:"modified_at,omitempty"`

	Tools []string `json:"tools,omitempty"`

	SteeringOverride bool `json:"steering_override,omitempty"`

	// ReadOnly says this row is not writable, so it renders without edit or delete. omitempty, so
	// read-only is only ever asserted by the server, never produced by a field failing to arrive.
	ReadOnly bool `json:"read_only,omitempty"`

	// DeleteProtected says this row renders without DELETE but keeps its edit: set for an entry
	// reached through a symlink, where the delete route would unlink the link's TARGET.
	DeleteProtected bool `json:"delete_protected,omitempty"`

	HookIndex int `json:"hook_index,omitempty"`
}

// KiroDocsResponse is GET /api/workspace/kiro-docs's reply. Truncated says a cap
// or a cancelled request stopped the scan before it read the whole tree, so a
// short list is not read as the whole inventory.
type KiroDocsResponse struct {
	Docs      []KiroDoc `json:"docs"`
	Truncated bool      `json:"truncated"`
}

// docScan accumulates one scan: the rows kept and whether anything was left unread.
type docScan struct {
	docs      []KiroDoc
	truncated bool
}

// add keeps a row while the category has room and reports whether it did. A
// row past the cap is dropped and the cut recorded, so exactly the cap's worth
// of rows is not a cut and one more is.
func (sc *docScan) add(d *KiroDoc) bool {
	if len(sc.docs) >= maxDocsPerCategory {
		sc.truncated = true
		return false
	}
	sc.docs = append(sc.docs, *d)
	return true
}

func (sc *docScan) absorb(part docScan) {
	sc.docs = append(sc.docs, part.docs...)
	sc.truncated = sc.truncated || part.truncated
}

// docsCache memoizes one scan behind a cheap directory signature (the page refetches on every
// settings_updated). The mutex also serializes concurrent requests into one scan.
type docsCache struct {
	sig string
	res KiroDocsResponse
	mu  sync.Mutex
}

func (s *Server) handleKiroDocs(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodGet) {
		return
	}
	res := s.collectKiroDocs(r.Context())
	if res.Docs == nil {
		res.Docs = []KiroDoc{}
	}
	httpserver.WriteJSON(w, res)
}

func (s *Server) collectKiroDocs(ctx context.Context) KiroDocsResponse {
	roots, rootsErr := s.kiroRoots()
	if rootsErr != nil {
		// A tree left unread is a cut list, never cached: the next read retries it.
		slog.Warn("kiro docs: roots unread", "error", logsafe.Field(rootsErr.Error()))
		res := s.scanRoots(ctx, roots)
		res.Truncated = true
		return res
	}
	sig := dirSignature(roots)

	if s.kiroDocs == nil {
		// No cache wired (the zero Server in tests): scan directly.
		return s.scanRoots(ctx, roots)
	}
	s.kiroDocs.mu.Lock()
	defer s.kiroDocs.mu.Unlock()
	if s.kiroDocs.sig == sig && s.kiroDocs.res.Docs != nil {
		return s.kiroDocs.res
	}
	res := s.scanRoots(ctx, roots)
	// A cancelled scan is partial; caching it would serve a truncated list.
	if ctx.Err() != nil {
		return res
	}
	s.kiroDocs.sig = sig
	s.kiroDocs.res = res
	return res
}

// scanRoots is scanKiroRoots with each home row's file actions given back where the file API serves its file: the
// scan marks a home row read-only because the deny list covers the container HOME, which a KIRO_HOME under a
// browse root is not.
func (s *Server) scanRoots(ctx context.Context, roots []kiroRoot) KiroDocsResponse {
	res := scanKiroRoots(ctx, roots, s.sensitive)
	if s.docDeleter == nil {
		return res
	}
	for i := range res.Docs {
		if d := &res.Docs[i]; d.Scope == scopeHome && d.ReadOnly && s.docDeleter.CheckDelete(d.Path) == nil {
			d.ReadOnly = false
		}
	}
	return res
}

// kiroRoot is one `.kiro` tree, or a directory holding only a skills/ directory: where it lives
// and the path prefix its rows carry (which is what the client opens in the editor).
type kiroRoot struct {
	fsPath string
	prefix string
	// rel is the tree's workspace-relative path (spec.Root.Rel), which a hook row's HookFile
	// starts with; a skill row's Group is rel/skills.
	rel   string
	scope string
	// skillsOnly scans skills/ alone, confined to it.
	skillsOnly bool
}

const (
	scopeHome      = "home"
	scopeWorkspace = "workspace"
	scopeRepo      = "repo"
)

// kiroRoots enumerates the skill sources in KAS's scan order (home, then the workspace's), then
// the `.kiro` trees: the workspace root's plus one per non-dot subdirectory. Its error names a
// tree it could not inspect, beside the trees it did.
func (s *Server) kiroRoots() ([]kiroRoot, error) {
	home, _ := os.UserHomeDir()
	roots := skillSources(s.workDir, workspace.KiroHome(), home)
	workBase := strings.TrimPrefix(s.workDir, "/")
	specRoots, err := spec.Roots(s.workDir)
	for _, r := range specRoots {
		scope := scopeRepo
		if r.Rel == ".kiro" {
			scope = scopeWorkspace
		}
		roots = append(roots, kiroRoot{fsPath: r.Dir, prefix: workBase + "/" + r.Rel, rel: r.Rel, scope: scope})
	}
	return roots, err
}

// skillSources lists the skills-only sources KAS loads that hold a skills/ directory:
// kiroHome/skills and home/.agents/skills, then workDir/.agents/skills.
func skillSources(workDir, kiroHome, home string) []kiroRoot {
	var out []kiroRoot
	add := func(dir, rel, scope string) {
		if !filepath.IsAbs(dir) {
			return
		}
		if fi, err := os.Stat(filepath.Join(dir, skillsDir)); err != nil || !fi.IsDir() {
			return
		}
		out = append(out, kiroRoot{fsPath: dir, prefix: strings.TrimPrefix(dir, "/"), rel: rel, scope: scope, skillsOnly: true})
	}
	add(kiroHome, homeLabel(kiroHome, home), scopeHome)
	if home != "" {
		add(filepath.Join(home, ".agents"), "~/.agents", scopeHome)
	}
	add(filepath.Join(workDir, ".agents"), ".agents", scopeWorkspace)
	return out
}

// homeLabel spells dir under home as ~/..., else as itself.
func homeLabel(dir, home string) string {
	if rest, ok := strings.CutPrefix(dir, home+"/"); ok && home != "" {
		return "~/" + rest
	}
	return dir
}

// sigDepth is how many directory levels below each category the signature reads: the levels a
// scan builds rows from. A change deeper than its category's depth here would serve a stale scan.
var sigDepth = map[string]int{
	"": 1, "steering": mdSigDepth, skillsDir: 2, "agents": 1,
	"specs": mdSigDepth, "hooks": 1, "prompts": 1,
}

// dirSignature builds a cache key from each root's category directories: the mtime, the entry
// names down to sigDepth with each regular file's mtime and size, and one stat of each link's
// target. Names are load-bearing: Linux stamps mtimes from a coarse clock, so two changes inside
// one tick (a write then the settings_updated refetch) give identical mtimes. A same-size rewrite
// of a file inside one tick stays undetected.
func dirSignature(roots []kiroRoot) string {
	var b strings.Builder
	for _, root := range roots {
		subs := []string{"", "steering", skillsDir, "agents", "specs", "hooks", "prompts"}
		if root.skillsOnly {
			subs = []string{skillsDir}
		}
		for _, sub := range subs {
			p := root.fsPath
			if sub != "" {
				p = filepath.Join(p, sub)
			}
			info, err := os.Stat(p)
			if err != nil {
				b.WriteString(p + "=-;")
				continue
			}
			b.WriteString(p + "=" + info.ModTime().UTC().Format(sigTimeLayout))
			// Only skills builds a row through a linked directory; the markdown walks never descend one.
			writeEntryNames(&b, p, sigDepth[sub], sub == skillsDir)
			b.WriteString(";")
		}
	}
	return b.String()
}

const sigTimeLayout = "20060102150405.000000000"

// writeEntryNames appends dir's entry names, each regular file's mtime and size, each link's
// target stat, and subdirectories' entries while depth allows, descending through a link only with
// followLinks.
func writeEntryNames(b *strings.Builder, dir string, depth int, followLinks bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		b.WriteString("#?")
	}
	for _, e := range entries {
		b.WriteString("#" + e.Name())
		if e.Type().IsRegular() {
			writeFileStat(b, e)
		}
		if e.Type()&fs.ModeSymlink != 0 {
			writeLinkTarget(b, filepath.Join(dir, e.Name()))
		}
		if depth > 1 && (e.IsDir() || followLinks && e.Type()&fs.ModeSymlink != 0) {
			b.WriteString("{")
			writeEntryNames(b, filepath.Join(dir, e.Name()), depth-1, followLinks)
			b.WriteString("}")
		}
	}
}

// writeLinkTarget appends one stat of what link resolves to. A row built through a link comes and
// goes with its target, and creating or removing the target changes nothing in the link's directory.
// A directory target's mtime is left out: only skills builds rows behind one, and it descends.
func writeLinkTarget(b *strings.Builder, link string) {
	fi, err := os.Stat(link)
	if err != nil {
		b.WriteString("@absent")
		return
	}
	b.WriteString("@" + fi.Mode().Type().String())
	if !fi.IsDir() {
		b.WriteString(fi.ModTime().UTC().Format(sigTimeLayout) + ":" + strconv.FormatInt(fi.Size(), 10))
	}
}

// writeFileStat appends a regular file's mtime and size, so an in-place edit moves the key.
func writeFileStat(b *strings.Builder, e fs.DirEntry) {
	fi, err := e.Info()
	if err != nil {
		b.WriteString("@?")
		return
	}
	b.WriteString("@" + fi.ModTime().UTC().Format(sigTimeLayout) + ":" + strconv.FormatInt(fi.Size(), 10))
}

// scanKiroRoots scans every root in category order, applying the total cap. A
// root left unread because the cap was already reached counts as a cut, whatever
// it would have held.
func scanKiroRoots(ctx context.Context, roots []kiroRoot, sensitive filebrowse.Sensitive) KiroDocsResponse {
	var sc docScan
	for _, root := range roots {
		if ctx.Err() != nil || len(sc.docs) >= maxDocsTotal {
			sc.truncated = true
			break
		}
		sc.absorb(scanKiroRoot(ctx, root, sensitive))
	}
	if len(sc.docs) > maxDocsTotal {
		sc.docs = sc.docs[:maxDocsTotal]
		sc.truncated = true
	}
	return KiroDocsResponse{Docs: sc.docs, Truncated: sc.truncated}
}

// scanKiroRoot scans one root and stamps what its rows carry from it.
func scanKiroRoot(ctx context.Context, root kiroRoot, sensitive filebrowse.Sensitive) docScan {
	var part docScan
	if root.skillsOnly {
		part = scanDocsSkills(ctx, kiroDirFS(root.fsPath), root.prefix, newSkillsGuard(root, sensitive))
	} else {
		part = scanKiroDocsFS(ctx, kiroDirFS(root.fsPath), root.prefix,
			newRootGuard(root.fsPath, root.prefix, sensitive))
	}
	for i := range part.docs {
		switch d := &part.docs[i]; d.Category {
		case catHook:
			d.HookFile = root.rel + strings.TrimPrefix(d.Path, root.prefix)
		case catSkill:
			d.Scope = root.scope
			if root.rel != "" {
				d.Group = root.rel + "/" + skillsDir
			}
			// The file API denies the container HOME, so a home row has no editor to open (Server.scanRoots lifts it).
			d.ReadOnly = d.ReadOnly || root.scope == scopeHome
		}
	}
	return part
}

// scanKiroDocsFS scans one `.kiro` tree over fs.FS, so it is unit-testable with
// fstest.MapFS. Category order here is the page's fixed tab order.
func scanKiroDocsFS(ctx context.Context, root fs.FS, prefix string, guard pathGuard) docScan {
	var sc docScan
	for _, scan := range []func(context.Context, fs.FS, string, pathGuard) docScan{
		scanDocsSteering, scanDocsSkills, scanDocsAgents, scanDocsSpecs, scanDocsHooks, scanDocsPrompts,
	} {
		if ctx.Err() != nil {
			sc.truncated = true
			return sc
		}
		sc.absorb(scan(ctx, root, prefix, guard))
	}
	return sc
}

// scanDocsSteering walks `steering/` recursively for markdown.
func scanDocsSteering(ctx context.Context, root fs.FS, prefix string, guard pathGuard) docScan {
	return walkMarkdown(ctx, root, "steering", catSteering, guard, func(rel string, fm steering.FrontMatter, data []byte, v docVerdict) KiroDoc {
		return KiroDoc{
			Category:         catSteering,
			Name:             docLabel(&fm, data, rel),
			Path:             prefix + "/steering/" + rel,
			Group:            path.Dir(rel), // "." for the flat common case
			Description:      fm.Description,
			Inclusion:        fm.Inclusion,
			FileMatch:        fm.FileMatch,
			SteeringOverride: fm.SteeringOverride,
			DeleteProtected:  v.deleteProtected,
		}
	})
}

// scanDocsSkills emits one row per skill directory; other markdown under one is reference material.
func scanDocsSkills(ctx context.Context, root fs.FS, prefix string, guard pathGuard) docScan {
	entries, err := readGuardedDir(root, skillsDir, guard)
	if err != nil {
		return docScan{}
	}
	sc := docScan{docs: make([]KiroDoc, 0, len(entries))}
	skills := guard.verdict(skillsDir).resolved
	for _, e := range entries {
		if ctx.Err() != nil {
			sc.truncated = true
			return sc
		}
		// A linked directory too, as KAS loads one; the guard refuses a link out of the tree. A dot
		// directory is skipped, as steering's skill list skips it.
		if (!e.IsDir() && e.Type()&fs.ModeSymlink == 0) || strings.HasPrefix(e.Name(), ".") ||
			strings.ContainsRune(e.Name(), 0) {
			continue
		}
		doc, ok := skillRow(root, prefix, e.Name(), skills, guard)
		if ok && !sc.add(&doc) {
			return sc
		}
	}
	return sc
}

// skillRow builds the row for skills/<name>, or reports there is no skill there. skills is
// skills/' resolved path, empty when the guard cannot tell.
func skillRow(root fs.FS, prefix, name, skills string, guard pathGuard) (KiroDoc, bool) {
	dir := "skills/" + name
	v := guard.verdict(dir)
	// A link back to skills/ or a directory holding it would list that tree as a skill.
	if !v.allowed || pathinside.Root(v.resolved).Contains(skills) {
		return KiroDoc{}, false
	}
	manifest := dir + "/SKILL.md"
	data, _, modified, rErr := readGuardedFS(root, manifest, guard)
	if rErr != nil && !holdsFiles(root, dir, guard) {
		return KiroDoc{}, false
	}
	fm := steering.Parse(data)
	if rErr != nil {
		// No manifest to stamp; adding one moves the directory's mtime, read from the directory judged.
		modified = dirStamp(root, dir, v.resolved)
	}
	// A DECLARED mode only, never steering.Parse's "always" default: KAS's skill schema declares
	// no `inclusion`, so the default badged every skill always-loaded. A declared `manual` or
	// `auto` does make a skill a slash command, so that is shown.
	inclusion := ""
	if fm.HasInclusion {
		inclusion = fm.Inclusion
	}
	return KiroDoc{
		Category:         catSkill,
		Name:             cmp.Or(fm.Name, name),
		Path:             prefix + "/" + dir + "/SKILL.md",
		Description:      fm.Description,
		Inclusion:        inclusion,
		SteeringOverride: fm.SteeringOverride,
		KASRefusal:       skillRefusal(rErr, &fm),
		ModifiedAt:       modified,
		// The delete removes the directory, so a linked directory is what must not offer it.
		DeleteProtected: v.deleteProtected,
	}, true
}

// KiroDoc.KASRefusal codes, the client's to word. Each mirrors one kiro-cli load rule; kiro-cli's read decides
// whether a file loaded, so a rule this copy misses shows a generic reason and one kiro-cli relaxed shows nothing.
const (
	refusalSkillManifestMissing    = "skill_manifest_missing"
	refusalSkillFrontMatterMissing = "skill_front_matter_missing"
	refusalSkillFieldsMissing      = "skill_fields_missing"
	refusalSkillNameInvalid        = "skill_name_invalid"
	refusalSkillDescriptionLong    = "skill_description_too_long"
	refusalAgentCLIOnly            = "agent_cli_only"
)

// skillRefusal is the first KAS skill rule (parseSkillMd, validateSkillMd) a SKILL.md breaks, or "". rErr is the
// manifest's read error.
func skillRefusal(rErr error, fm *steering.FrontMatter) string {
	switch {
	case rErr != nil:
		return refusalSkillManifestMissing
	case !fm.HasFrontMatter:
		return refusalSkillFrontMatterMissing
	case fm.Name == "" || fm.Description == "":
		return refusalSkillFieldsMissing
	case len(fm.Name) > maxSkillName || !skillNameRe.MatchString(fm.Name):
		return refusalSkillNameInvalid
	case utf16Len(fm.Description) > maxSkillDescription:
		return refusalSkillDescriptionLong
	}
	return ""
}

// dirStamp is the mtime of the directory a verdict resolved to, never of a name looked up again; a nil guard's
// verdict has no resolved path, so the name is stat'd in root.
func dirStamp(root fs.FS, dir, resolved string) *time.Time {
	var fi fs.FileInfo
	var err error
	if resolved != "" {
		fi, err = os.Lstat(resolved)
	} else {
		fi, err = fs.Stat(root, dir)
	}
	if err != nil {
		return nil
	}
	return stamp(fi)
}

// holdsFiles reports whether a manifest-less skill directory is a broken skill to repair or
// delete (it holds something) rather than nothing at all. KAS loads no skill without a readable
// SKILL.md, so an empty directory has nothing to show.
func holdsFiles(root fs.FS, dir string, guard pathGuard) bool {
	entries, err := readGuardedDir(root, dir, guard)
	return err == nil && len(entries) > 0
}

// scanDocsAgents emits one row per agent, de-duplicating the `.json`/`.md` pair
// and preferring the markdown (which is what carries the front-matter).
func scanDocsAgents(ctx context.Context, root fs.FS, prefix string, guard pathGuard) docScan {
	entries, err := readGuardedDir(root, "agents", guard)
	if err != nil {
		return docScan{}
	}
	stat := func(name string) (fs.FileInfo, error) { return fs.Stat(root, "agents/"+name) }
	agents := steering.DedupeAgentFiles(entries, stat)
	linked, regular := agentFileKinds(entries, stat)
	sc := docScan{docs: make([]KiroDoc, 0, len(agents))}
	for _, a := range agents {
		if ctx.Err() != nil {
			sc.truncated = true
			return sc
		}
		base, file, twin := a.Base, a.File, agentTwin(a.File)
		data, verdict, modified, rErr := readGuardedFS(root, "agents/"+file, guard)
		if rErr != nil {
			slog.Warn("kiro docs: read agent", "name", logsafe.Field(file), "error", logsafe.Field(rErr.Error()))
			data = nil
		}
		fm, refusal := agentFields(file, data)
		kept := sc.add(&KiroDoc{
			Category:    catAgent,
			Name:        cmp.Or(fm.Name, base),
			Path:        prefix + "/agents/" + file,
			Description: fm.Description,
			Model:       fm.Model,
			Tools:       fm.Tools,
			KASRefusal:  refusal,
			ModifiedAt:  modified,
			// Withheld for each shape presentDocTargets refuses: a refused or linked own file, a linked
			// twin, a regular twin the guard refuses.
			DeleteProtected: !verdict.allowed || verdict.deleteProtected || linked[file] || linked[twin] ||
				(regular[twin] && !guard.allows("agents/"+twin)),
		})
		if !kept {
			return sc
		}
	}
	return sc
}

// agentFields reads an agent file's row fields and its refusal code: a markdown agent's front matter, or a .json
// agent's top-level name, description, model and tools. A .json that is no object yields no fields and no code.
func agentFields(file string, data []byte) (fm steering.FrontMatter, refusal string) {
	if !strings.HasSuffix(file, ".json") {
		return steering.Parse(data), ""
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil || doc == nil {
		return steering.FrontMatter{}, ""
	}
	var tools []string
	if json.Unmarshal(doc["tools"], &tools) == nil {
		fm.Tools = tools
	}
	fm.Name, fm.Description, fm.Model = jsonText(doc, "name"), jsonText(doc, "description"), jsonText(doc, "model")
	return fm, cliOnlyRefusal(doc)
}

// jsonText is doc[key] when it is a JSON string, else "".
func jsonText(doc map[string]json.RawMessage, key string) string {
	var v string
	_ = json.Unmarshal(doc[key], &v)
	return v
}

// cliOnlyRefusal mirrors KAS's profile loader, which drops a .json agent carrying allowedTools or toolsSettings (any
// value: it tests `in`) and no non-null permissions as cli_only_agent, and never reports it in config_error.
func cliOnlyRefusal(doc map[string]json.RawMessage) string {
	_, allowed := doc["allowedTools"]
	_, settings := doc["toolsSettings"]
	perms, hasPerms := doc["permissions"]
	if (allowed || settings) && (!hasPerms || string(perms) == "null") {
		return refusalAgentCLIOnly
	}
	return ""
}

// agentFileKinds answers which agents/ entries are links to a regular file and which are regular
// files. A link to no regular file is in neither: it is no agent spelling, and presentDocTargets
// skips it as a twin.
func agentFileKinds(entries []fs.DirEntry, stat func(string) (fs.FileInfo, error)) (linked, regular map[string]bool) {
	linked, regular = make(map[string]bool), make(map[string]bool)
	for _, e := range entries {
		switch {
		case e.Type().IsRegular():
			regular[e.Name()] = true
		case e.Type()&fs.ModeSymlink != 0:
			if fi, err := stat(e.Name()); err == nil && fi.Mode().IsRegular() {
				linked[e.Name()] = true
			}
		}
	}
	return linked, regular
}

// scanDocsSpecs walks `specs/` and groups each document under its feature directory. Specs
// carry no front-matter (the label is the H1) and no fixed document trio, so a feature is a
// group with arbitrary children, ordered requirements → design → tasks → lexical.
func scanDocsSpecs(ctx context.Context, root fs.FS, prefix string, guard pathGuard) docScan {
	sc := walkMarkdown(ctx, root, "specs", catSpec, guard, func(rel string, fm steering.FrontMatter, data []byte, v docVerdict) KiroDoc {
		group := path.Dir(rel)
		if group == "." {
			group = "" // a doc loose in specs/ has no feature
		}
		return KiroDoc{
			Category:        catSpec,
			Name:            docLabel(&fm, data, rel),
			Path:            prefix + "/specs/" + rel,
			Group:           group,
			Description:     fm.Description,
			DeleteProtected: v.deleteProtected,
		}
	})
	sortSpecDocs(sc.docs)
	return sc
}

// specFileRank orders the conventional spec documents ahead of anything else,
// so a feature group reads requirements → design → tasks → whatever it added.
// It is spec.Rank so /docs/specs and GET /api/specs/{dir} list one order.
func specFileRank(p string) int {
	return spec.Rank(p)
}

// sortSpecDocs groups by feature, then applies specFileRank, then lexical.
func sortSpecDocs(docs []KiroDoc) {
	slices.SortStableFunc(docs, func(a, b KiroDoc) int {
		return cmp.Or(
			cmp.Compare(a.Group, b.Group),
			cmp.Compare(specFileRank(a.Path), specFileRank(b.Path)),
			cmp.Compare(a.Path, b.Path),
		)
	})
}

// scanDocsHooks emits one row per hook, expanding a v1 envelope. steering.ParseHooks keeps
// the fields sanitized (hook files are workspace content).
func scanDocsHooks(ctx context.Context, root fs.FS, prefix string, guard pathGuard) docScan {
	entries, err := readGuardedDir(root, "hooks", guard)
	if err != nil {
		return docScan{}
	}
	var sc docScan
	for _, e := range entries {
		if ctx.Err() != nil {
			sc.truncated = true
			return sc
		}
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.ContainsRune(e.Name(), 0) {
			continue
		}
		data, verdict, _, rErr := readGuardedFS(root, "hooks/"+e.Name(), guard)
		if rErr != nil {
			slog.Warn("kiro docs: read hook", "name", logsafe.Field(e.Name()), "error", logsafe.Field(rErr.Error()))
			continue
		}
		rows := hookRows(data, prefix, e.Name(), verdict.deleteProtected)
		for i := range rows {
			if !sc.add(&rows[i]) {
				return sc
			}
		}
	}
	return sc
}

// promptPreviewRunes is more than two lines of the widest docs panel hold, so the client's
// two-line clamp, not this cut, decides what shows.
const promptPreviewRunes = 400

// promptPreview is a prompt's body as one line of plain text: heading marks dropped, whitespace
// runs collapsed, control characters removed, cut at promptPreviewRunes with an ellipsis.
func promptPreview(data []byte) string {
	lines := strings.Split(steering.Body(data), "\n")
	for i, line := range lines {
		lines[i] = stripHeadingMark(line)
	}
	text := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.Join(lines, "\n"))
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= promptPreviewRunes {
		return text
	}
	return strings.TrimRightFunc(string([]rune(text)[:promptPreviewRunes]), unicode.IsSpace) + "…"
}

// stripHeadingMark drops an ATX heading's opening `#`..`######` and its space.
func stripHeadingMark(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	marks := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
	if marks < 1 || marks > 6 {
		return line
	}
	if rest, ok := strings.CutPrefix(trimmed[marks:], " "); ok {
		return rest
	}
	return line
}

// scanDocsPrompts reads `prompts/*.md` at the top level only, which is all KAS
// reads; the row name is the basename, the slash command a user types.
func scanDocsPrompts(ctx context.Context, root fs.FS, prefix string, guard pathGuard) docScan {
	entries, err := readGuardedDir(root, "prompts", guard)
	if err != nil {
		return docScan{}
	}
	var sc docScan
	for _, e := range entries {
		if ctx.Err() != nil {
			sc.truncated = true
			return sc
		}
		if e.IsDir() || !isMarkdownEntry(e) {
			continue
		}
		data, verdict, _, rErr := readGuardedFS(root, "prompts/"+e.Name(), guard)
		if rErr != nil {
			slog.Warn("kiro docs: read prompt", "name", e.Name(), "error", rErr)
			continue
		}
		fm := steering.Parse(data)
		doc := KiroDoc{
			Category:        catPrompt,
			Name:            strings.TrimSuffix(e.Name(), ".md"),
			Path:            prefix + "/prompts/" + e.Name(),
			Description:     cmp.Or(fm.Description, promptPreview(data)),
			DeleteProtected: verdict.deleteProtected,
		}
		if !sc.add(&doc) {
			return sc
		}
	}
	return sc
}

// hookRows expands one v1 hook envelope into its rows. A file may carry several
// hooks, and each is its own row.
func hookRows(data []byte, prefix, file string, deleteProtected bool) []KiroDoc {
	parsed := steering.ParseHooks(data)
	out := make([]KiroDoc, 0, len(parsed))
	for i, h := range parsed {
		name := steering.HookRowName(h.Name, file)
		out = append(out, KiroDoc{
			HookIndex:       i,
			HookEntry:       h.ID,
			Category:        catHook,
			Name:            name,
			Path:            prefix + "/hooks/" + file,
			Group:           file,
			Trigger:         h.Trigger,
			Action:          h.Command,
			DeleteProtected: deleteProtected,
		})
	}
	return out
}

func walkMarkdown(
	ctx context.Context,
	root fs.FS,
	sub, category string,
	guard pathGuard,
	mk func(rel string, fm steering.FrontMatter, data []byte, v docVerdict) KiroDoc,
) docScan {
	w := &mdWalker{ctx: ctx, root: root, sub: sub, category: category, guard: guard, mk: mk}
	err := fs.WalkDir(root, sub, w.step)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("kiro docs: walk", "category", category, "error", logsafe.Field(err.Error()))
	}
	return w.sc
}

// mdWalker carries the markdown walk's accounting so the visitor is a named method.
type mdWalker struct {
	ctx      context.Context
	root     fs.FS
	mk       func(rel string, fm steering.FrontMatter, data []byte, v docVerdict) KiroDoc
	guard    pathGuard
	sub      string
	category string
	sc       docScan
}

// A single unreadable directory is skipped rather than aborting the category: one bad permission
// must not empty the page.
func (w *mdWalker) step(p string, d fs.DirEntry, walkErr error) error {
	if walkErr != nil {
		return nil //nolint:nilerr // deliberate: skip this entry and keep walking
	}
	if w.ctx.Err() != nil {
		w.sc.truncated = true
		return fs.SkipAll
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(p, w.sub), "/")
	if d.IsDir() {
		if strings.Count(rel, "/")+1 > maxSpecWalkDepth {
			return fs.SkipDir
		}
		// Refused at the DIRECTORY, so a symlinked `steering/` cannot cause a walk of its target.
		if !w.guard.allows(p) {
			return fs.SkipDir
		}
		return nil
	}
	if !isMarkdownEntry(d) {
		return nil
	}
	data, verdict, _, err := readGuardedFS(w.root, p, w.guard)
	if err != nil {
		slog.Warn("kiro docs: read", "category", w.category, "path", logsafe.Field(p), "error", logsafe.Field(err.Error()))
		return nil
	}
	doc := w.mk(rel, steering.Parse(data), data, verdict)
	if !w.sc.add(&doc) {
		return fs.SkipAll
	}
	return nil
}

// isMarkdownEntry reports whether a walked entry is a document this scan reads:
// a `.md` file, not a dotfile, with no NUL in its name.
func isMarkdownEntry(d fs.DirEntry) bool {
	name := d.Name()
	return strings.HasSuffix(name, ".md") &&
		!strings.HasPrefix(name, ".") &&
		!strings.ContainsRune(name, 0)
}

// docLabel implements the universal fallback chain: front-matter `name`, else the first H1,
// else the basename without its extension.
func docLabel(fm *steering.FrontMatter, data []byte, rel string) string {
	if fm.Name != "" {
		return fm.Name
	}
	if h := steering.FirstHeading(data); h != "" {
		return h
	}
	return strings.TrimSuffix(path.Base(rel), ".md")
}
