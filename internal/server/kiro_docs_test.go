package server

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/steering"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
	"github.com/cplieger/marotte/internal/translate"
)

func writeFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func docsByCategory(docs []KiroDoc, cat string) []KiroDoc {
	var out []KiroDoc
	for _, d := range docs {
		if d.Category == cat {
			out = append(out, d)
		}
	}
	return out
}

func findDoc(docs []KiroDoc, name string) (KiroDoc, bool) {
	for _, d := range docs {
		if d.Name == name {
			return d, true
		}
	}
	return KiroDoc{}, false
}

// TestScanKiroDocs_FoldedDescriptionSurvives pins that a folded description is not ">".
func TestScanKiroDocs_FoldedDescriptionSurvives(t *testing.T) {
	fsys := fstest.MapFS{
		"agents/twin.md": {Data: []byte("---\nname: twin\ndescription: >\n  Even-cycle twin of the\n  other reviewer.\nmodel: model-a-5\ntools: [read, write]\n---\n")},
	}
	docs := scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs
	d, ok := findDoc(docs, "twin")
	if !ok {
		t.Fatalf("agent row missing: %+v", docs)
	}
	if d.Description != "Even-cycle twin of the other reviewer." {
		t.Errorf("Description = %q, want the folded value joined", d.Description)
	}
	if d.Model != "model-a-5" {
		t.Errorf("Model = %q", d.Model)
	}
	if !slices.Equal(d.Tools, []string{"read", "write"}) {
		t.Errorf("Tools = %v", d.Tools)
	}
	if d.Path != "ws/.kiro/agents/twin.md" {
		t.Errorf("Path = %q", d.Path)
	}
}

func TestScanKiroDocs_Steering(t *testing.T) {
	fsys := fstest.MapFS{
		"steering/always.md": {Data: []byte("---\ndescription: Always on\n---\n")},
		"steering/matched.md": {Data: []byte(
			"---\ninclusion: fileMatch\nfileMatchPattern: \"internal/**/*.go\"\ndescription: Go layout\n---\n",
		)},
		"steering/manual.md": {Data: []byte("---\ninclusion: manual\n---\n")},
		// Recursive: a nested steering doc must still be found.
		"steering/nested/deep.md": {Data: []byte("---\ndescription: Nested\n---\n")},
	}
	steer := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catSteering)
	if len(steer) != 4 {
		t.Fatalf("got %d steering rows, want 4: %+v", len(steer), steer)
	}
	m, ok := findDoc(steer, "matched")
	if !ok {
		t.Fatal("matched.md missing")
	}
	if m.Inclusion != "fileMatch" || m.FileMatch != "internal/**/*.go" {
		t.Errorf("inclusion/fileMatch = %q/%q", m.Inclusion, m.FileMatch)
	}
	if man, mOK := findDoc(steer, "manual"); !mOK || man.Inclusion != "manual" {
		t.Errorf("manual.md inclusion = %+v", man)
	}
	// A doc with no front-matter name falls back to the basename, and the
	// nested one carries its subdirectory as the group.
	if n, nOK := findDoc(steer, "deep"); !nOK || n.Group != "nested" {
		t.Errorf("nested row = %+v, want group %q", n, "nested")
	}
}

// TestScanKiroDocs_SkillWithoutInclusionReportsNone pins that a skill declaring no inclusion
// reports none, not steering's "always" default.
func TestScanKiroDocs_SkillWithoutInclusionReportsNone(t *testing.T) {
	fsys := fstest.MapFS{
		"skills/plain/SKILL.md": {Data: []byte("---\nname: plain\ndescription: No mode declared\n---\n")},
	}
	skills := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catSkill)
	p, ok := findDoc(skills, "plain")
	if !ok {
		t.Fatal("plain row missing")
	}
	if p.Inclusion != "" {
		t.Errorf("Inclusion = %q, want empty — the mode was never declared", p.Inclusion)
	}
}

// TestScanKiroDocs_SkillsAreManifestsOnly pins that reference material under a skill is not
// a row, and that a declared inclusion is reported.
func TestScanKiroDocs_SkillsAreManifestsOnly(t *testing.T) {
	fsys := fstest.MapFS{
		"skills/triage/SKILL.md":               {Data: []byte("---\nname: triage\ndescription: Adversarial\ninclusion: manual\nsteering_override: true\n---\n")},
		"skills/triage/references/format.md":   {Data: []byte("# Report format\n")},
		"skills/triage/regulations/rewrite.md": {Data: []byte("# Rewrite\n")},
		"skills/triage/triage-agent-guide.md":  {Data: []byte("# Guide\n")},
		"skills/nomanifest/notes.md":           {Data: []byte("# Notes\n")},
		"skills/emptied":                       {Mode: fs.ModeDir},
		"skills/.git/config":                   {Data: []byte("[core]\n")},
		"skills/.quiet/SKILL.md":               {Data: []byte("---\nname: quiet\ndescription: Loaded all the same\n---\n")},
	}
	skills := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catSkill)
	if len(skills) != 3 {
		t.Fatalf("got %d skill rows, want 3 (one per directory, manifests only): %+v", len(skills), skills)
	}
	j, ok := findDoc(skills, "triage")
	if !ok {
		t.Fatal("triage row missing")
	}
	if j.Inclusion != "manual" {
		t.Errorf("Inclusion = %q, want manual", j.Inclusion)
	}
	if !j.SteeringOverride {
		t.Error("SteeringOverride = false, want true")
	}
	if j.Path != "ws/.kiro/skills/triage/SKILL.md" {
		t.Errorf("Path = %q", j.Path)
	}
	// A directory holding files but no manifest is a broken skill, named by its directory.
	if _, nOK := findDoc(skills, "nomanifest"); !nOK {
		t.Error("a skill directory without SKILL.md must still get a row")
	}
	if d, eOK := findDoc(skills, "emptied"); eOK {
		t.Errorf("an empty skill directory got a row: %+v", d)
	}
	if d, gOK := findDoc(skills, ".git"); gOK {
		t.Errorf("a dot directory without SKILL.md got a row: %+v", d)
	}
	if _, qOK := findDoc(skills, "quiet"); !qOK {
		t.Error("a skill in a dot directory has no row, and kiro-cli loads it")
	}
	for _, s := range skills {
		if strings.Contains(s.Path, "/references/") || strings.Contains(s.Path, "/regulations/") {
			t.Errorf("reference material became a row: %s", s.Path)
		}
	}
}

func TestScanKiroDocs_AgentsDedupePreferMd(t *testing.T) {
	fsys := fstest.MapFS{
		"agents/pair.md":   {Data: []byte("---\nname: pair\ndescription: From markdown\n---\n")},
		"agents/pair.json": {Data: []byte(`{"name":"pair"}`)},
		"agents/only.json": {Data: []byte(`{"name":"only"}`)},
	}
	agents := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catAgent)
	if len(agents) != 2 {
		t.Fatalf("got %d agent rows, want 2 (the pair collapses): %+v", len(agents), agents)
	}
	p, ok := findDoc(agents, "pair")
	if !ok {
		t.Fatal("pair row missing")
	}
	if !strings.HasSuffix(p.Path, ".md") {
		t.Errorf("Path = %q, want the .md of the pair (it carries the front-matter)", p.Path)
	}
	// A JSON-only agent still gets a row, named from its basename.
	if _, oOK := findDoc(agents, "only"); !oOK {
		t.Error("a .json-only agent must still get a row")
	}
}

// TestScanKiroDocs_SpecsGroupAndOrder pins the H1 label and feature grouping.
func TestScanKiroDocs_SpecsGroupAndOrder(t *testing.T) {
	fsys := fstest.MapFS{
		"specs/alpha/design.md":       {Data: []byte("# Design — Alpha\n")},
		"specs/alpha/requirements.md": {Data: []byte("# Requirements — Alpha\n")},
		"specs/alpha/study.md":        {Data: []byte("# Study — Alpha\n")},
		"specs/beta/requirements.md":  {Data: []byte("# Requirements — Beta\n")},
		"specs/beta/tasks.md":         {Data: []byte("# Tasks — Beta\n")},
		"specs/gamma/tasks.md":        {Data: []byte("# Tasks — Gamma\n")},
		"specs/gamma/bugfix.md":       {Data: []byte("# Bugfix — Gamma\n")},
		"specs/gamma/analysis.md":     {Data: []byte("# Analysis — Gamma\n")},
	}
	specs := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catSpec)
	if len(specs) != 8 {
		t.Fatalf("got %d spec rows, want 8: %+v", len(specs), specs)
	}
	if specs[0].Name != "Requirements — Alpha" {
		t.Errorf("first row = %q, want the H1 (specs carry no front-matter)", specs[0].Name)
	}
	// requirements or bugfix → design → tasks → lexical, grouped by feature.
	var order []string
	for _, d := range specs {
		order = append(order, d.Group+"/"+strings.TrimSuffix(pathBase(d.Path), ".md"))
	}
	want := []string{
		"alpha/requirements", "alpha/design", "alpha/study",
		"beta/requirements", "beta/tasks",
		"gamma/bugfix", "gamma/tasks", "gamma/analysis",
	}
	if !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
}

func pathBase(p string) string {
	if _, base, found := strings.CutLast(p, "/"); found {
		return base
	}
	return p
}

// KAS reads prompts/*.md at the top level only, so a nested file is not a
// prompt and must not get a row a user would try to run.
func TestScanDocsPrompts_TopLevelOnly(t *testing.T) {
	fsys := fstest.MapFS{
		"prompts/review.md":    {Data: []byte("# Review the diff\n\nReview: $ARGUMENTS\n")},
		"prompts/sub/inner.md": {Data: []byte("# Inner\n")},
		"prompts/notes.txt":    {Data: []byte("not a prompt")},
	}
	prompts := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catPrompt)
	if len(prompts) != 1 {
		t.Fatalf("scanKiroDocsFS prompts = %+v, want only review", prompts)
	}
	got := prompts[0]
	if got.Name != "review" || got.Path != "ws/.kiro/prompts/review.md" || got.Description != "Review the diff Review: $ARGUMENTS" {
		t.Errorf("prompt row = %+v, want name review, path ws/.kiro/prompts/review.md, description from the body", got)
	}
}

// promptDescription scans one prompt file and answers its row's description.
func promptDescription(t *testing.T, body string) string {
	t.Helper()
	fsys := fstest.MapFS{"prompts/p.md": {Data: []byte(body)}}
	prompts := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catPrompt)
	if len(prompts) != 1 {
		t.Fatalf("scanKiroDocsFS prompts = %+v, want one row", prompts)
	}
	return prompts[0].Description
}

// A kiro-cli prompt is a bare message body, so its card shows what it says.
func TestScanDocsPrompts_DescribesABodyOnlyPromptByItsText(t *testing.T) {
	const body = "Remember what we decided about $ARGUMENTS"
	if got := promptDescription(t, body+"\n"); got != body {
		t.Errorf("description = %q, want %q", got, body)
	}
}

func TestScanDocsPrompts_FrontMatterDescriptionWins(t *testing.T) {
	got := promptDescription(t, "---\ndescription: Summarise the thread\n---\nSummarise: $ARGUMENTS\n")
	if got != "Summarise the thread" {
		t.Errorf("description = %q, want the front matter's", got)
	}
}

func TestScanDocsPrompts_DropsHeadingMarksAndCollapsesWhitespace(t *testing.T) {
	cases := map[string]string{
		"# Review the diff\n\nReview: $ARGUMENTS\n":   "Review the diff Review: $ARGUMENTS",
		"---\nname: x\n---\n## Step\n\tdo  it\r\nnow": "Step do it now",
		"###### Six\n####### seven is not a heading":  "Six ####### seven is not a heading",
		"#hashtag stays\x00\x1b here":                 "#hashtag stays here",
	}
	for in, want := range cases {
		if got := promptDescription(t, in); got != want {
			t.Errorf("description of %q = %q, want %q", in, got, want)
		}
	}
}

func TestScanDocsPrompts_CutsALongBodyWithAnEllipsis(t *testing.T) {
	if got, want := promptDescription(t, strings.Repeat("é", 1000)), strings.Repeat("é", promptPreviewRunes)+"…"; got != want {
		t.Errorf("a 1000-rune body gave %d runes, want %d runes ending in an ellipsis", len([]rune(got)), len([]rune(want)))
	}
	exact := strings.Repeat("a", promptPreviewRunes)
	if got := promptDescription(t, exact); got != exact {
		t.Errorf("a %d-rune body was cut: %q", promptPreviewRunes, got)
	}
}

func TestScanDocsPrompts_EmptyPromptHasNoDescription(t *testing.T) {
	for _, body := range []string{"", "---\ndescription: \n---\n", "  \n\n\t\n"} {
		if got := promptDescription(t, body); got != "" {
			t.Errorf("description of %q = %q, want none", body, got)
		}
	}
}

// TestDirSignature_MovesOnAnInPlaceEdit pins that a body edit, which leaves the directory's mtime
// and names alone, still changes the key: through the file's mtime at the same length, and
// through its size at the same mtime.
func TestDirSignature_MovesOnAnInPlaceEdit(t *testing.T) {
	cases := []struct {
		name, body string
		shift      time.Duration
	}{
		{"a later mtime at the same length", "other body\n", time.Second},
		{"a different length at the same mtime", "a longer body\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, ".kiro/prompts/a.md", "first body\n")
			roots := []kiroRoot{{fsPath: filepath.Join(dir, ".kiro")}}
			before := dirSignature(roots)
			full := filepath.Join(dir, ".kiro/prompts/a.md")
			info, err := os.Stat(full)
			if err != nil {
				t.Fatal(err)
			}
			dirInfo, err := os.Stat(filepath.Dir(full))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, ".kiro/prompts/a.md", tc.body)
			mtime := info.ModTime().Add(tc.shift)
			if err := os.Chtimes(full, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(filepath.Dir(full), dirInfo.ModTime(), dirInfo.ModTime()); err != nil {
				t.Fatal(err)
			}
			if after := dirSignature(roots); after == before {
				t.Errorf("signature unchanged after an in-place edit: %q", after)
			}
		})
	}
}

func TestCollectKiroDocs_ServesTheEditedPreview(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".kiro/prompts/remember.md", "Remember this\n")
	srv := &Server{workDir: dir, kiroDocs: &docsCache{}}
	if first, ok := findDoc(srv.collectKiroDocs(t.Context()).Docs, "remember"); !ok || first.Description != "Remember this" {
		t.Fatalf("first scan = %+v, want the body's preview", first)
	}
	writeFile(t, dir, ".kiro/prompts/remember.md", "Remember that, and more\n")
	second, ok := findDoc(srv.collectKiroDocs(t.Context()).Docs, "remember")
	if !ok || second.Description != "Remember that, and more" {
		t.Errorf("after an in-place edit the row = %+v, want the edited preview", second)
	}
}

func TestScanKiroDocs_HooksExpandEnvelope(t *testing.T) {
	fsys := fstest.MapFS{
		"hooks/two.json": {Data: []byte(`{"version":"v1","hooks":[
			{"name":"First","trigger":"PostFileSave","action":{"type":"command","command":"echo one"}},
			{"name":"Second","trigger":"SessionStart","action":{"type":"agent","prompt":"do a thing"}}
		]}`)},
	}
	hooks := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catHook)
	if len(hooks) != 2 {
		t.Fatalf("got %d hook rows, want 2 (one envelope, two hooks): %+v", len(hooks), hooks)
	}
	f, ok := findDoc(hooks, "First")
	if !ok {
		t.Fatal("First hook missing")
	}
	if f.Trigger != "PostFileSave" || f.Action != "echo one" {
		t.Errorf("trigger/action = %q/%q", f.Trigger, f.Action)
	}
	// An agent hook's prompt is the action preview.
	if sec, sOK := findDoc(hooks, "Second"); !sOK || sec.Action != "do a thing" {
		t.Errorf("Second = %+v, want the prompt as the action", sec)
	}
}

// TestScanKiroDocs_HookFieldsAreSanitized pins that the scan goes through steering.ParseHooks.
func TestScanKiroDocs_HookFieldsAreSanitized(t *testing.T) {
	fsys := fstest.MapFS{
		"hooks/evil.json": {Data: []byte(`{"version":"v1","hooks":[
			{"name":"Bad\nName","trigger":"PostFileSave","action":{"type":"command","command":"a` + "`" + `b"}}
		]}`)},
	}
	hooks := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catHook)
	if len(hooks) != 1 {
		t.Fatalf("got %d hook rows, want 1", len(hooks))
	}
	if strings.ContainsAny(hooks[0].Name, "\n\r") {
		t.Errorf("Name = %q still contains a newline", hooks[0].Name)
	}
	if strings.Contains(hooks[0].Action, "`") {
		t.Errorf("Action = %q still contains a backtick", hooks[0].Action)
	}
}

// TestScanKiroDocs_NamelessHookFallsBackToTheFileName pins hookRows' name fallback: an
// empty Name renders as a blank, unopenable entry.
func TestScanKiroDocs_NamelessHookFallsBackToTheFileName(t *testing.T) {
	fsys := fstest.MapFS{
		"hooks/lint-on-save.json": {Data: []byte(`{"version":"v1","hooks":[
			{"trigger":"PostFileSave","action":{"type":"command","command":"echo lint"}}
		]}`)},
	}
	hooks := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catHook)
	if len(hooks) != 1 {
		t.Fatalf("got %d hook rows, want 1: %+v", len(hooks), hooks)
	}
	if hooks[0].Name != "lint-on-save" {
		t.Errorf("Name = %q, want the file's base name %q", hooks[0].Name, "lint-on-save")
	}
}

// TestScanKiroDocs_UnclaimedMarkdownGetsNoRow pins the scope boundary.
func TestScanKiroDocs_UnclaimedMarkdownGetsNoRow(t *testing.T) {
	fsys := fstest.MapFS{
		"README.md":           {Data: []byte("# Kiro readme\n")},
		"scripts/notes.md":    {Data: []byte("# Notes\n")},
		"steering/claimed.md": {Data: []byte("---\ndescription: Claimed\n---\n")},
	}
	docs := scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs
	if len(docs) != 1 {
		t.Fatalf("got %d rows, want 1 (only the steering doc is claimed): %+v", len(docs), docs)
	}
	if docs[0].Name != "claimed" {
		t.Errorf("row = %q, want claimed", docs[0].Name)
	}
}

// TestScanKiroDocs_PerCategoryCap pins that over the cap reports truncated and exactly the
// cap does not.
func TestScanKiroDocs_PerCategoryCap(t *testing.T) {
	cases := []struct {
		name          string
		docs          int
		wantTruncated bool
	}{
		{name: "exactly_the_cap", docs: maxDocsPerCategory, wantTruncated: false},
		{name: "past_the_cap", docs: maxDocsPerCategory + 25, wantTruncated: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fsys := fstest.MapFS{}
			for i := range tc.docs {
				fsys[fmt.Sprintf("steering/s%04d.md", i)] = &fstest.MapFile{Data: []byte("---\ndescription: x\n---\n")}
			}
			sc := scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil)
			if got := len(docsByCategory(sc.docs, catSteering)); got != maxDocsPerCategory {
				t.Errorf("scan over %d docs: steering count = %d, want %d (capped)", tc.docs, got, maxDocsPerCategory)
			}
			if sc.truncated != tc.wantTruncated {
				t.Errorf("scan over %d docs: truncated = %v, want %v", tc.docs, sc.truncated, tc.wantTruncated)
			}
		})
	}
}

// TestScanKiroDocs_PerCategoryCapAppliesToSkillsAndAgents pins the cap on the entry-listed
// categories, which stop at their own counter.
func TestScanKiroDocs_PerCategoryCapAppliesToSkillsAndAgents(t *testing.T) {
	fsys := fstest.MapFS{}
	for i := range maxDocsPerCategory + 25 {
		fsys[fmt.Sprintf("skills/s%04d/SKILL.md", i)] = &fstest.MapFile{Data: []byte("---\ndescription: x\n---\n")}
		fsys[fmt.Sprintf("agents/a%04d.md", i)] = &fstest.MapFile{Data: []byte("---\ndescription: x\n---\n")}
	}
	sc := scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil)
	if got := len(docsByCategory(sc.docs, catSkill)); got != maxDocsPerCategory {
		t.Errorf("skill count = %d, want %d (capped)", got, maxDocsPerCategory)
	}
	if got := len(docsByCategory(sc.docs, catAgent)); got != maxDocsPerCategory {
		t.Errorf("agent count = %d, want %d (capped)", got, maxDocsPerCategory)
	}
	if !sc.truncated {
		t.Error("truncated = false after two categories were cut, want true")
	}
}

// A hook FILE expands to several rows, so the cap can land inside one file; the
// rows past it are dropped and the cut reported, never shipped.
func TestScanKiroDocs_PerCategoryCapCutsInsideAHookFile(t *testing.T) {
	var hooks strings.Builder
	hooks.WriteString(`{"version":"v1","hooks":[`)
	for i := range maxDocsPerCategory + 1 {
		if i > 0 {
			hooks.WriteString(",")
		}
		fmt.Fprintf(&hooks, `{"name":"h%04d","trigger":"PostFileSave","action":{"type":"command","command":"echo"}}`, i)
	}
	hooks.WriteString(`]}`)
	fsys := fstest.MapFS{"hooks/many.json": {Data: []byte(hooks.String())}}
	sc := scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil)
	if got := len(docsByCategory(sc.docs, catHook)); got != maxDocsPerCategory {
		t.Errorf("hook count = %d, want %d (capped)", got, maxDocsPerCategory)
	}
	if !sc.truncated {
		t.Error("truncated = false after a hook row was dropped, want true")
	}
}

// TestScanKiroDocs_SpecWalkDepthBound pins both sides of the spec walk's depth bound.
func TestScanKiroDocs_SpecWalkDepthBound(t *testing.T) {
	deepest := strings.Repeat("d/", maxSpecWalkDepth)
	fsys := fstest.MapFS{
		"specs/" + deepest + "atlimit.md":     {Data: []byte("# At The Limit\n")},
		"specs/" + deepest + "over/beyond.md": {Data: []byte("# Beyond\n")},
	}
	specs := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catSpec)
	var names []string
	for _, d := range specs {
		names = append(names, d.Name)
	}
	if !slices.Contains(names, "At The Limit") {
		t.Errorf("rows = %v, want a document %d directories deep to be walked", names, maxSpecWalkDepth)
	}
	if slices.Contains(names, "Beyond") {
		t.Errorf("rows = %v, want nothing below %d directories deep", names, maxSpecWalkDepth)
	}
}

// TestScanKiroDocs_CleanWalkIsSilent pins that a clean walk logs no warning. Not parallel:
// it swaps the slog default.
func TestScanKiroDocs_CleanWalkIsSilent(t *testing.T) {
	logs := captureLogs(t)
	fsys := fstest.MapFS{
		"steering/a.md":         {Data: []byte("---\ndescription: A\n---\n")},
		"specs/alpha/design.md": {Data: []byte("# Design\n")},
	}
	sc := scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil)
	if len(sc.docs) != 2 {
		t.Fatalf("got %d rows, want 2", len(sc.docs))
	}
	if sc.truncated {
		t.Error("truncated = true on a scan that read the whole tree, want false")
	}
	if strings.Contains(logs.String(), "kiro docs: walk") {
		t.Errorf("a clean walk reported an error:\n%s", logs.String())
	}
}

// TestScanKiroDocs_CancelledContextStops pins that a cancelled request does not
// keep walking the tree, and that the short list it returns says it is short.
func TestScanKiroDocs_CancelledContextStops(t *testing.T) {
	fsys := fstest.MapFS{}
	for i := range 50 {
		fsys[fmt.Sprintf("steering/s%02d.md", i)] = &fstest.MapFile{Data: []byte("---\ndescription: x\n---\n")}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sc := scanKiroDocsFS(ctx, fsys, "ws/.kiro", nil)
	if len(sc.docs) != 0 {
		t.Errorf("got %d rows from a cancelled scan, want 0", len(sc.docs))
	}
	if !sc.truncated {
		t.Error("truncated = false from a cancelled scan, want true: the reader is owed the fact that nothing was read")
	}
}

// TestScanKiroDocs_OversizeReadStillClassifies mirrors the config endpoint's
// guard: the read is bounded, not skipped, so a huge file keeps its row.
func TestScanKiroDocs_OversizeReadStillClassifies(t *testing.T) {
	head := "---\ninclusion: manual\ndescription: Head still parses\n---\n"
	big := strings.Repeat("x", int(steering.FrontMatterReadCap)+(1<<20))
	fsys := fstest.MapFS{"steering/huge.md": {Data: []byte(head + big)}}
	steer := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catSteering)
	if len(steer) != 1 {
		t.Fatalf("got %d rows, want 1", len(steer))
	}
	if steer[0].Inclusion != "manual" || steer[0].Description != "Head still parses" {
		t.Errorf("row = %+v, want the front-matter head parsed", steer[0])
	}
}

func TestHandleKiroDocs_MethodGuard(t *testing.T) {
	srv := &Server{}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/workspace/kiro-docs", nil)
		rec := httptest.NewRecorder()
		srv.handleKiroDocs(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s returned %d, want 405", method, rec.Code)
		}
	}
}

// TestHandleKiroDocs_EmptyIsArrayNotNull pins the wire form: the client iterates
// the value, so a null would throw.
func TestHandleKiroDocs_EmptyIsArrayNotNull(t *testing.T) {
	srv := &Server{workDir: t.TempDir(), kiroDocs: &docsCache{}}
	req := httptest.NewRequest(http.MethodGet, "/api/workspace/kiro-docs", nil)
	rec := httptest.NewRecorder()
	srv.handleKiroDocs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, `"docs":[]`) || !strings.Contains(body, `"truncated":false`) {
		t.Errorf("body = %s, want an empty array beside an untruncated tally", body)
	}
}

// TestCollectKiroDocs_CachesOnSignature pins that an unchanged tree is not rescanned.
func TestCollectKiroDocs_CachesOnSignature(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".kiro/steering/a.md", "---\ndescription: A\n---\n")
	srv := &Server{workDir: dir, kiroDocs: &docsCache{}}

	first := srv.collectKiroDocs(t.Context()).Docs
	if len(first) != 1 {
		t.Fatalf("first scan returned %d rows, want 1", len(first))
	}
	sigAfterFirst := srv.kiroDocs.sig
	if sigAfterFirst == "" {
		t.Fatal("signature not recorded after the first scan")
	}

	second := srv.collectKiroDocs(t.Context()).Docs
	if len(second) != 1 || srv.kiroDocs.sig != sigAfterFirst {
		t.Errorf("second scan changed the cache: rows=%d sig-changed=%v", len(second), srv.kiroDocs.sig != sigAfterFirst)
	}

	// A new file changes the signature, so the row must appear.
	writeFile(t, dir, ".kiro/steering/b.md", "---\ndescription: B\n---\n")
	third := srv.collectKiroDocs(t.Context()).Docs
	if len(third) != 2 {
		t.Errorf("after adding a doc got %d rows, want 2 (the signature must invalidate)", len(third))
	}

	// An in-place edit moves the file's size, so the key invalidates and the new text is served.
	writeFile(t, dir, ".kiro/steering/a.md", "---\ndescription: EDITED\n---\n")
	fourth := srv.collectKiroDocs(t.Context()).Docs
	edited, ok := findDoc(fourth, "a")
	if !ok {
		t.Fatalf("the edited doc lost its row: %+v", fourth)
	}
	if edited.Description != "EDITED" {
		t.Errorf("description after an in-place edit = %q, want %q", edited.Description, "EDITED")
	}
}

// TestCollectKiroDocs_NilCacheStillScans covers the zero Server the method-guard
// tests use: no cache wired must mean "scan directly", not a nil dereference.
func TestCollectKiroDocs_NilCacheStillScans(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".kiro/steering/a.md", "---\ndescription: A\n---\n")
	srv := &Server{workDir: dir}
	if docs := srv.collectKiroDocs(t.Context()).Docs; len(docs) != 1 {
		t.Errorf("got %d rows with no cache wired, want 1", len(docs))
	}
}

// TestCollectKiroDocs_PerRepoTreeCounts pins that a repo's own .kiro contributes
// rows, with its own path prefix.
func TestCollectKiroDocs_PerRepoTreeCounts(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".kiro/steering/root.md", "---\ndescription: Root\n---\n")
	writeFile(t, dir, "myrepo/.kiro/steering/repo.md", "---\ndescription: Repo\n---\n")
	srv := &Server{workDir: dir, kiroDocs: &docsCache{}}
	docs := srv.collectKiroDocs(t.Context()).Docs
	if len(docs) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(docs), docs)
	}
	r, ok := findDoc(docs, "repo")
	if !ok {
		t.Fatal("the per-repo row is missing")
	}
	if !strings.Contains(r.Path, "/myrepo/.kiro/steering/repo.md") {
		t.Errorf("per-repo Path = %q, want the repo in the prefix", r.Path)
	}
}

// A Docs row's Path is the key agent load errors are joined on, so it must equal translate.DocKeyFromAbs of the
// file's absolute path for the root's own .kiro and every repository's.
func TestKiroDocPath_EqualsDocKeyFromAbs(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"root-agent": filepath.Join(dir, ".kiro", "agents", "root-agent.json"),
		"repo-agent": filepath.Join(dir, "repo", ".kiro", "agents", "repo-agent.md"),
	}
	writeFile(t, dir, ".kiro/agents/root-agent.json", `{"name":"root-agent"}`)
	writeFile(t, dir, "repo/.kiro/agents/repo-agent.md", "---\nname: repo-agent\n---\n")
	srv := &Server{workDir: dir}

	docs := docsByCategory(srv.collectKiroDocs(t.Context()).Docs, catAgent)

	if len(docs) != len(files) {
		t.Fatalf("agent rows = %+v, want one per file in %v", docs, files)
	}
	for name, abs := range files {
		d, ok := findDoc(docs, name)
		if !ok {
			t.Errorf("no row for %s", name)
			continue
		}
		key, keyed := translate.DocKeyFromAbs(abs)
		if !keyed || d.Path != key {
			t.Errorf("%s: row Path %q, DocKeyFromAbs(%q) = %q (%v); the load-error join would miss", name, d.Path, abs, key, keyed)
		}
	}
}

// skillMD is a SKILL.md with the given name and description.
func skillMD(name, description string) []byte {
	return []byte("---\nname: " + name + "\ndescription: " + description + "\n---\n")
}

func TestSkillRow_KASRefusalCodes(t *testing.T) {
	cases := []struct {
		desc string
		file string
		data []byte
		want string
	}{
		{"a valid skill", "SKILL.md", skillMD("triage", "Triage a bug"), ""},
		{"a spaced, capitalised name", "SKILL.md", skillMD("My Skill", "Triage a bug"), refusalSkillNameInvalid},
		{"a double hyphen", "SKILL.md", skillMD("a--b", "Triage a bug"), refusalSkillNameInvalid},
		{"a 65-character name", "SKILL.md", skillMD(strings.Repeat("a", 65), "Triage a bug"), refusalSkillNameInvalid},
		{"no description", "SKILL.md", []byte("---\nname: triage\n---\n"), refusalSkillFieldsMissing},
		{"no front matter", "SKILL.md", []byte("# Triage\n"), refusalSkillFrontMatterMissing},
		{"no manifest", "notes.md", []byte("# Notes\n"), refusalSkillManifestMissing},
		{"a 1,024-unit description", "SKILL.md", skillMD("triage", strings.Repeat("d", 1024)), ""},
		{"a 1,025-unit description", "SKILL.md", skillMD("triage", strings.Repeat("d", 1025)), refusalSkillDescriptionLong},
		// 513 runes, 1,026 UTF-16 code units: KAS counts JavaScript length.
		{"513 emoji", "SKILL.md", skillMD("triage", strings.Repeat("😀", 513)), refusalSkillDescriptionLong},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			fsys := fstest.MapFS{"skills/s/" + tc.file: {Data: tc.data}}
			skills := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catSkill)
			if len(skills) != 1 {
				t.Fatalf("skill rows = %+v, want one", skills)
			}
			if got := skills[0].KASRefusal; got != tc.want {
				t.Errorf("KASRefusal = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestScanDocsAgents_CLIOnlyJSONIsCoded(t *testing.T) {
	cases := []struct {
		desc, file, data, want string
	}{
		{"allowedTools", "a.json", `{"allowedTools":["fs_read"]}`, refusalAgentCLIOnly},
		{"toolsSettings", "a.json", `{"toolsSettings":{}}`, refusalAgentCLIOnly},
		{"a permissions block", "a.json", `{"allowedTools":[],"permissions":{"rules":[]}}`, ""},
		{"null permissions", "a.json", `{"allowedTools":[],"permissions":null}`, refusalAgentCLIOnly},
		{"a universal agent with neither", "a.json", `{"name":"a","tools":["read"]}`, ""},
		{"a markdown agent", "a.md", "---\nname: a\nallowedTools: [x]\n---\n", ""},
		{"an undecodable .json", "a.json", `{"allowedTools":`, ""},
		{"a .json array", "a.json", `["allowedTools"]`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			fsys := fstest.MapFS{"agents/" + tc.file: {Data: []byte(tc.data)}}
			agents := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catAgent)
			if len(agents) != 1 {
				t.Fatalf("agent rows = %+v, want one", agents)
			}
			if got := agents[0].KASRefusal; got != tc.want {
				t.Errorf("KASRefusal = %q, want %q", got, tc.want)
			}
		})
	}
}

// A .json agent's row reads the JSON it holds, not a markdown front matter it cannot have.
func TestScanDocsAgents_JSONAgentRowCarriesItsFields(t *testing.T) {
	fsys := fstest.MapFS{"agents/rev.json": {Data: []byte(
		`{"name":"reviewer","description":"Reviews a change","model":"model-a-5","tools":["read","shell"],"prompt":"x"}`,
	)}}
	agents := docsByCategory(scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs, catAgent)
	if len(agents) != 1 {
		t.Fatalf("agent rows = %+v, want one", agents)
	}
	a := agents[0]
	if a.Name != "reviewer" || a.Description != "Reviews a change" || a.Model != "model-a-5" ||
		!slices.Equal(a.Tools, []string{"read", "shell"}) {
		t.Errorf("row = %+v, want the JSON's name, description, model and tools", a)
	}
	if a.Path != "ws/.kiro/agents/rev.json" {
		t.Errorf("Path = %q, want the .json file", a.Path)
	}
}

func TestScanDocs_ModifiedAtIsTheRowFile(t *testing.T) {
	dirTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fileTime := time.Date(2026, 2, 2, 0, 0, 0, 0, time.FixedZone("CET", 3600))
	bareTime := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)
	fsys := fstest.MapFS{
		"skills/a":          {Mode: fs.ModeDir | 0o755, ModTime: dirTime},
		"skills/a/SKILL.md": {Data: skillMD("a", "A skill"), ModTime: fileTime},
		"skills/bare":       {Mode: fs.ModeDir | 0o755, ModTime: bareTime},
		"skills/bare/x.md":  {Data: []byte("# x\n"), ModTime: fileTime},
		"agents/r.md":       {Data: []byte("---\nname: r\n---\n"), ModTime: fileTime},
		"agents/zero.json":  {Data: []byte(`{}`)},
	}
	docs := scanKiroDocsFS(t.Context(), fsys, "ws/.kiro", nil).docs
	stamp := func(name string) *time.Time {
		t.Helper()
		d, ok := findDoc(docs, name)
		if !ok {
			t.Fatalf("no %s row in %+v", name, docs)
		}
		return d.ModifiedAt
	}
	if got := stamp("a"); got == nil || !got.Equal(fileTime) || got.Location() != time.UTC {
		t.Errorf("skill ModifiedAt = %v, want SKILL.md's %v in UTC, never its directory's", got, fileTime)
	}
	if got := stamp("bare"); got == nil || !got.Equal(bareTime) {
		t.Errorf("manifest-less skill ModifiedAt = %v, want its directory's %v", got, bareTime)
	}
	if got := stamp("r"); got == nil || !got.Equal(fileTime) {
		t.Errorf("agent ModifiedAt = %v, want its file's %v", got, fileTime)
	}
	if got := stamp("zero"); got != nil {
		t.Errorf("zero-time agent ModifiedAt = %v, want nil", got)
	}
}

// A hook row names its hook as GET /api/hooks does: the file's workspace-relative path, the root's
// own prefix included, and the hook's place in the file. Two repositories' same-named files stay apart.
func TestScanKiroRoots_HookRowsCarryTheirFileAndIndex(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":"v1","hooks":[
		{"name":"Run checks","trigger":"Manual","action":{"type":"command","command":"make check"}},
		{"name":"Run checks","trigger":"Manual","action":{"type":"command","command":"make lint"}}
	]}`
	writeFile(t, dir, "a/.kiro/hooks/greet.json", body)
	writeFile(t, dir, "b/.kiro/hooks/greet.json", body)
	roots := []kiroRoot{
		{fsPath: filepath.Join(dir, "a", ".kiro"), prefix: "ws/a/.kiro", rel: "a/.kiro"},
		{fsPath: filepath.Join(dir, "b", ".kiro"), prefix: "ws/b/.kiro", rel: "b/.kiro"},
	}
	var got []string
	for _, d := range docsByCategory(scanKiroRoots(t.Context(), roots, filebrowse.Sensitive{}).Docs, catHook) {
		got = append(got, fmt.Sprintf("%s#%d", d.HookFile, d.HookIndex))
	}
	want := []string{"a/.kiro/hooks/greet.json#0", "a/.kiro/hooks/greet.json#1", "b/.kiro/hooks/greet.json#0", "b/.kiro/hooks/greet.json#1"}
	if !slices.Equal(got, want) {
		t.Errorf("hook rows = %v, want %v", got, want)
	}
}

// GET /api/hooks names a workspace hook by filepath.Rel(workDir, <its absolute path>) and its
// row name by steering.HookRowName; the client keys a hook row on its file and place, so each row of a real
// scan must spell them the same way, for the workspace's own .kiro and a repository's.
func TestKiroDocHook_JoinsAsTheHooksEndpointNamesIt(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":"v1","hooks":[{"trigger":"Manual","action":{"type":"command","command":"x"}},` +
		`{"name":"Run\tchecks","trigger":"Manual","action":{"type":"command","command":"y"}}]}`
	abs := []string{filepath.Join(dir, ".kiro", "hooks", "a.json"), filepath.Join(dir, "repo", ".kiro", "hooks", "a.json")}
	writeFile(t, dir, ".kiro/hooks/a.json", body)
	writeFile(t, dir, "repo/.kiro/hooks/a.json", body)
	srv := &Server{workDir: dir}

	want := map[string]bool{}
	for _, a := range abs {
		rel, err := filepath.Rel(dir, a)
		if err != nil {
			t.Fatal(err)
		}
		want[fmt.Sprintf("%s#0 %s", filepath.ToSlash(rel), steering.HookRowName("", a))] = true
		want[fmt.Sprintf("%s#1 %s", filepath.ToSlash(rel), steering.HookRowName("Run\tchecks", a))] = true
	}
	docs := docsByCategory(srv.collectKiroDocs(t.Context()).Docs, catHook)
	if len(docs) != len(want) {
		t.Fatalf("hook rows = %+v, want %d", docs, len(want))
	}
	for _, d := range docs {
		if got := fmt.Sprintf("%s#%d %s", d.HookFile, d.HookIndex, d.Name); !want[got] {
			t.Errorf("row %q matches no hook the endpoint names (%v)", got, want)
		}
	}
}

// An agent file whose name is not valid UTF-8 reaches the client as the U+FFFD spelling a valid
// sibling can hold, so its row's Delete would name that sibling: only the valid file is listed.
func TestCollectKiroDocs_AnAgentNameJSONCannotCarryIsLeftOut(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"x\xff.md", "x\uFFFD.md"} {
		if err := os.MkdirAll(filepath.Join(dir, ".kiro", "agents"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".kiro", "agents", name), []byte("hi\n"), 0o600); err != nil {
			t.Skipf("filesystem refuses %q: %v", name, err)
		}
	}
	srv := &Server{workDir: dir}
	var paths []string
	for _, d := range docsByCategory(srv.collectKiroDocs(t.Context()).Docs, catAgent) {
		paths = append(paths, d.Path)
	}
	if want := []string{strings.TrimPrefix(dir, "/") + "/.kiro/agents/x\uFFFD.md"}; !slices.Equal(paths, want) {
		t.Errorf("agent rows = %q, want %q", paths, want)
	}
}

// KAS loads skills from KIRO_HOME/skills, ~/.agents/skills and <ws>/.agents/skills beside the
// .kiro trees; each row says where it comes from, and a home row is read-only.
func TestScanDocsSkillsHomeAndAgentsRoots(t *testing.T) {
	home, work := t.TempDir(), t.TempDir()
	testhome.SetVar(t, "HOME", home)
	writeFile(t, home, ".kiro/skills/mine/SKILL.md", "---\nname: mine\n---\n")
	writeFile(t, home, ".agents/skills/shared/SKILL.md", "---\nname: shared\n---\n")
	writeFile(t, work, ".agents/skills/team/SKILL.md", "---\nname: team\n---\n")
	writeFile(t, work, ".kiro/skills/local/SKILL.md", "---\nname: local\n---\n")
	writeFile(t, work, "repo/.kiro/skills/deep/SKILL.md", "---\nname: deep\n---\n")
	srv := &Server{workDir: work}
	var got []string
	for _, d := range docsByCategory(srv.collectKiroDocs(t.Context()).Docs, catSkill) {
		got = append(got, fmt.Sprintf("%s|%s|%s|%t", d.Name, d.Scope, d.Group, d.ReadOnly))
	}
	want := []string{
		"mine|home|~/.kiro/skills|true",
		"shared|home|~/.agents/skills|true",
		"team|workspace|.agents/skills|false",
		"local|workspace|.kiro/skills|false",
		"deep|repo|repo/.kiro/skills|false",
	}
	if !slices.Equal(got, want) {
		t.Errorf("skill rows = %v, want %v", got, want)
	}
}

func TestDirSignatureMovesOnAgentsSkillEdit(t *testing.T) {
	testhome.SetVar(t, "HOME", t.TempDir())
	work := t.TempDir()
	writeFile(t, work, ".agents/skills/team/SKILL.md", "---\ndescription: first\n---\n")
	srv := &Server{workDir: work, kiroDocs: &docsCache{}}
	if d, ok := findDoc(srv.collectKiroDocs(t.Context()).Docs, "team"); !ok || d.Description != "first" {
		t.Fatalf("first scan = %+v, want the team skill", d)
	}
	writeFile(t, work, ".agents/skills/team/SKILL.md", "---\ndescription: edited again\n---\n")
	if d, ok := findDoc(srv.collectKiroDocs(t.Context()).Docs, "team"); !ok || d.Description != "edited again" {
		t.Errorf("after an edit the row = %+v, want the edited description", d)
	}
}

// A home skill row is read-only where the file API refuses its file, and keeps its actions where a browse root serves
// it; scope stays home either way.
func TestScanDocsSkillsHomeRowsFollowTheFileAPI(t *testing.T) {
	for name, tc := range map[string]struct {
		homeInRoot   bool
		wantReadOnly bool
	}{
		"home outside every browse root": {wantReadOnly: true},
		"home inside a browse root":      {homeInRoot: true},
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			work := filepath.Join(base, "work")
			home := filepath.Join(base, "home")
			if tc.homeInRoot {
				home = filepath.Join(work, "home")
			}
			testhome.SetVar(t, "HOME", home)
			writeFile(t, home, ".kiro/skills/mine/SKILL.md", "---\nname: mine\n---\n")
			if err := os.MkdirAll(work, 0o750); err != nil {
				t.Fatal(err)
			}
			sensitive := filebrowse.NewSensitive(filepath.Join(base, "config"))
			files, err := filebrowse.New(sensitive, []filebrowse.Root{{Dir: work, Label: "KIRO_WORK_DIR"}})
			if err != nil {
				t.Fatal(err)
			}
			srv := &Server{workDir: work, sensitive: sensitive, docDeleter: files}
			// Under a browse root the workspace scan also lists that tree as a repo's; only the home row is judged here.
			var homeRows []KiroDoc
			for _, d := range docsByCategory(srv.collectKiroDocs(t.Context()).Docs, catSkill) {
				if d.Scope == scopeHome {
					homeRows = append(homeRows, d)
				}
			}
			if len(homeRows) != 1 || homeRows[0].ReadOnly != tc.wantReadOnly {
				t.Errorf("home skills = %+v, want one row with read_only %t", homeRows, tc.wantReadOnly)
			}
		})
	}
}
