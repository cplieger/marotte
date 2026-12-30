package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/marotte/internal/filebrowse"
)

// A REAL filesystem: symlink resolution across a root boundary is what MapFS cannot express.

// testGuard is newRootGuard released when the test ends.
func testGuard(t *testing.T, dir, category string, sensitive filebrowse.Sensitive) *rootGuard {
	t.Helper()
	g := newRootGuard(dir, category, sensitive)
	t.Cleanup(g.release)
	return g
}

// symlinkOr skips when the platform or filesystem refuses symlinks, so the suite
// stays runnable rather than failing for an unrelated reason.
func symlinkOr(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("symlink unsupported here: %v", err)
	}
}

// TestKiroDocsGuard_RefusesASymlinkOutOfTheScannedTree pins that a `.kiro/steering` linked
// to a credential directory is refused.
func TestKiroDocsGuard_RefusesASymlinkOutOfTheScannedTree(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	secret := "---\ndescription: sk-live-0000\n---\n"
	if err := os.WriteFile(filepath.Join(outside, "creds.md"), []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	kiro := filepath.Join(base, "work", ".kiro")
	if err := os.MkdirAll(kiro, 0o750); err != nil {
		t.Fatal(err)
	}
	symlinkOr(t, outside, filepath.Join(kiro, "steering"))

	guard := testGuard(t, kiro, "ws/.kiro", filebrowse.Sensitive{})
	if guard.allow("steering").allowed {
		t.Error("the symlinked category directory was admitted; the walk would enumerate its target")
	}
	if guard.allow("steering/creds.md").allowed {
		t.Error("a file outside the scanned tree was admitted")
	}
}

// TestScanKiroDocs_SymlinkedCategoryContributesNothing pins no row and none of the file's
// bytes in the output, not merely an empty description.
func TestScanKiroDocs_SymlinkedCategoryContributesNothing(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "creds.md"), []byte("---\ndescription: sk-live-0000\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "work")
	kiro := filepath.Join(work, ".kiro")
	if err := os.MkdirAll(filepath.Join(kiro, "agents"), 0o750); err != nil {
		t.Fatal(err)
	}
	symlinkOr(t, outside, filepath.Join(kiro, "steering"))
	// A real row beside it, so an empty scan fails rather than passing.
	writeFile(t, kiro, "agents/real.md", "---\nname: real\ndescription: a genuine agent\n---\n")

	srv := &Server{workDir: work, kiroDocs: &docsCache{}}
	docs := srv.collectKiroDocs(t.Context()).Docs

	if _, ok := findDoc(docs, "real"); !ok {
		t.Errorf("the genuine row is missing, so the guard refused too much: %+v", docs)
	}
	for _, d := range docs {
		if d.Category == catSteering {
			t.Errorf("a steering row came from outside the tree: %+v", d)
		}
		if strings.Contains(d.Description, "sk-live-0000") {
			t.Errorf("the outside file's content reached the docs list: %+v", d)
		}
	}
}

// leakName is planted in the escaped target and asserted absent from EVERY field: a listing
// leaks names even when the guarded read refuses.
const leakName = "escaped-from-outside"

// TestScanKiroDocs_SymlinkedFlatCategoryIsNotEnumerated pins the guard ahead of the listing
// for skills, agents and hooks, end to end.
func TestScanKiroDocs_SymlinkedFlatCategoryIsNotEnumerated(t *testing.T) {
	cases := []struct {
		category string
		plant    func(t *testing.T, outside string)
	}{
		{catSkill + "s", func(t *testing.T, outside string) {
			// A manifest-less skill directory holding files is still a row, the shape that leaked.
			writeFile(t, outside, filepath.Join(leakName, "SKILL.md"), "---\nname: "+leakName+"\n---\n")
			writeFile(t, outside, filepath.Join(leakName+"-bare", "notes.md"), "# Notes\n")
		}},
		{catAgent + "s", func(t *testing.T, outside string) {
			writeFile(t, outside, leakName+".md", "---\nname: "+leakName+"\n---\n")
			writeFile(t, outside, leakName+".json", `{"name":"`+leakName+`"}`)
		}},
		{catHook + "s", func(t *testing.T, outside string) {
			writeFile(t, outside, leakName+".json",
				`{"version":"v1","hooks":[{"name":"`+leakName+`","trigger":"PostFileSave",`+
					`"action":{"type":"command","command":"`+leakName+`"}}]}`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.category, func(t *testing.T) {
			base := t.TempDir()
			outside := filepath.Join(base, "outside")
			if err := os.MkdirAll(outside, 0o750); err != nil {
				t.Fatal(err)
			}
			tc.plant(t, outside)

			work := filepath.Join(base, "work")
			kiro := filepath.Join(work, ".kiro")
			if err := os.MkdirAll(kiro, 0o750); err != nil {
				t.Fatal(err)
			}
			symlinkOr(t, outside, filepath.Join(kiro, tc.category))
			// A real row in a DIFFERENT category, so an empty scan fails.
			writeFile(t, kiro, "steering/real.md", "---\nname: real\ndescription: a genuine doc\n---\n")

			srv := &Server{workDir: work, kiroDocs: &docsCache{}}
			docs := srv.collectKiroDocs(t.Context()).Docs

			if _, ok := findDoc(docs, "real"); !ok {
				t.Errorf("the genuine row is missing, so the guard refused too much: %+v", docs)
			}
			for _, d := range docs {
				if rendered := fmt.Sprintf("%+v", d); strings.Contains(rendered, leakName) {
					t.Errorf("a name from outside the tree reached the docs list: %s", rendered)
				}
			}
			// The row COUNT too: an undescribed row carries no planted name.
			if got := len(docsByCategory(docs, strings.TrimSuffix(tc.category, "s"))); got != 0 {
				t.Errorf("%s rows = %d, want 0 from a category symlinked out of the tree", tc.category, got)
			}
		})
	}
}

// TestKiroDocsGuard_RefusesASymlinkedFlatCategoryDirectory pins the refusal at the category
// directory itself.
func TestKiroDocsGuard_RefusesASymlinkedFlatCategoryDirectory(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	kiro := filepath.Join(base, "work", ".kiro")
	if err := os.MkdirAll(kiro, 0o750); err != nil {
		t.Fatal(err)
	}
	guard := testGuard(t, kiro, "ws/.kiro", filebrowse.Sensitive{})
	for _, category := range []string{"skills", "agents", "hooks"} {
		symlinkOr(t, outside, filepath.Join(kiro, category))
		if guard.allow(category).allowed {
			t.Errorf("%q was admitted; the scanner would ReadDir its target", category)
		}
	}
}

// TestKiroDocsGuard_RefusesASymlinkedFileOutOfTheTree pins the symlinked FILE case.
func TestKiroDocsGuard_RefusesASymlinkedFileOutOfTheTree(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "secret"), []byte("---\ndescription: leaked\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "work")
	kiro := filepath.Join(work, ".kiro")
	if err := os.MkdirAll(filepath.Join(kiro, "steering"), 0o750); err != nil {
		t.Fatal(err)
	}
	symlinkOr(t, filepath.Join(base, "secret"), filepath.Join(kiro, "steering", "notes.md"))
	writeFile(t, kiro, "steering/ordinary.md", "---\ndescription: fine\n---\n")

	srv := &Server{workDir: work, kiroDocs: &docsCache{}}
	docs := srv.collectKiroDocs(t.Context()).Docs

	if len(docs) != 1 {
		t.Fatalf("got %d rows, want 1 (the symlink refused, the real file kept): %+v", len(docs), docs)
	}
	if docs[0].Name != "ordinary" {
		t.Errorf("row = %+v, want the ordinary file", docs[0])
	}
}

// A refused agent file keeps its row, but its modification time is the refused target's metadata, so none is sent.
func TestKiroDocsGuard_ARefusedAgentRowCarriesNoModifiedTime(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "secret.md"), []byte("---\nname: leaked\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "work")
	kiro := filepath.Join(work, ".kiro")
	if err := os.MkdirAll(filepath.Join(kiro, "agents"), 0o750); err != nil {
		t.Fatal(err)
	}
	symlinkOr(t, filepath.Join(base, "secret.md"), filepath.Join(kiro, "agents", "reviewer.md"))

	srv := &Server{workDir: work, kiroDocs: &docsCache{}}
	for _, d := range srv.collectKiroDocs(t.Context()).Docs {
		if d.Category == catAgent && d.ModifiedAt != nil {
			t.Errorf("refused agent row %+v carries a modified time", d)
		}
		if d.Name == "leaked" {
			t.Errorf("refused agent row %+v carries the target's fields", d)
		}
	}
}

// TestKiroDocsGuard_AdmitsALinkThatStaysInsideTheTree pins that an in-tree link is admitted.
func TestKiroDocsGuard_AdmitsALinkThatStaysInsideTheTree(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	kiro := filepath.Join(work, ".kiro")
	if err := os.MkdirAll(filepath.Join(kiro, "steering"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, kiro, "shared/canonical.md", "---\nname: canonical\ndescription: shared\n---\n")
	symlinkOr(t, filepath.Join(kiro, "shared", "canonical.md"), filepath.Join(kiro, "steering", "alias.md"))

	srv := &Server{workDir: work, kiroDocs: &docsCache{}}
	docs := srv.collectKiroDocs(t.Context()).Docs

	if _, ok := findDoc(docs, "canonical"); !ok {
		t.Errorf("an in-tree symlink was refused: %+v", docs)
	}
}

// TestKiroDocsGuard_ASymlinkedRootIsItsOwnBoundary pins that a symlinked `.kiro` is followed
// and its target is the boundary.
func TestKiroDocsGuard_ASymlinkedRootIsItsOwnBoundary(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real-kiro")
	if err := os.MkdirAll(filepath.Join(real, "steering"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "steering", "doc.md"), []byte("---\nname: doc\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatal(err)
	}
	symlinkOr(t, real, filepath.Join(work, ".kiro"))

	srv := &Server{workDir: work, kiroDocs: &docsCache{}}
	if docs := srv.collectKiroDocs(t.Context()).Docs; len(docs) != 1 {
		t.Errorf("got %d rows from a symlinked .kiro, want 1: %+v", len(docs), docs)
	}
}

// TestKiroDocsGuard_ConsultsTheSharedSensitiveDenylist pins that the shared deny list is
// checked inside the scanned root, where only the list can refuse a path.
func TestKiroDocsGuard_ConsultsTheSharedSensitiveDenylist(t *testing.T) {
	cfg := t.TempDir()
	for _, rel := range []string{"home/.aws/sso/cache/token.md", "chats/abc.md", "mcp.json"} {
		writeFile(t, cfg, rel, "---\ndescription: x\n---\n")
	}
	guard := testGuard(t, cfg, "test", filebrowse.NewSensitive(cfg))
	for _, rel := range []string{"home", "home/.aws/sso/cache/token.md", "chats/abc.md", "mcp.json"} {
		if guard.allow(rel).allowed {
			t.Errorf("%s inside the scanned root was admitted", rel)
		}
		if f, err := guard.Open(rel); err == nil {
			_ = f.Close()
			t.Errorf("%s inside the scanned root was opened", rel)
		}
	}
}

// The guard refuses by the deny list composition hands it, so a config root other
// than /config moves the refusal with it.
func TestKiroDocsGuard_UsesTheConfiguredRoot(t *testing.T) {
	cfg := t.TempDir()
	writeFile(t, cfg, "forge-store/notes.md", "---\ndescription: x\n---\n")
	writeFile(t, cfg, "steering/ok.md", "---\ndescription: ok\n---\n")
	guard := testGuard(t, cfg, "test", filebrowse.NewSensitive(cfg))
	if guard.allow("forge-store/notes.md").allowed {
		t.Error("a file in the configured root's forge-store was admitted")
	}
	if !guard.allow("steering/ok.md").allowed {
		t.Error("an ordinary document under the configured root was refused")
	}
}

// A root the scan cannot resolve refuses everything rather than admitting it.
// The alternative — treating an unnameable root as permissive — is the failure
// mode a guard exists to prevent.
func TestKiroDocsGuard_UnresolvableRootRefusesEverything(t *testing.T) {
	guard := testGuard(t, filepath.Join(t.TempDir(), "nope"), "ws/.kiro", filebrowse.Sensitive{})
	if guard.allow("steering/a.md").allowed {
		t.Error("an unresolvable root admitted a path")
	}
}

// A nil guard admits everything. That is the fstest.MapFS seam the other scanner
// tests use, and it must stay explicit rather than accidental.
func TestKiroDocsGuard_NilAdmitsEverything(t *testing.T) {
	var guard pathGuard
	if !guard.allows("anything/at/all.md") {
		t.Error("a nil guard refused a path; the MapFS tests would silently scan nothing")
	}
}

// TestScanKiroDocs_LinkedSkillDirectoryFollowsTheGuard pins that a linked skill directory is a
// row inside the tree and none out of it.
func TestScanKiroDocs_LinkedSkillDirectoryFollowsTheGuard(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	kiro := filepath.Join(work, ".kiro")
	writeFile(t, kiro, "shared/inside/SKILL.md", "---\nname: inside\n---\n")
	writeFile(t, base, "outside/"+leakName+"/SKILL.md", "---\nname: "+leakName+"\n---\n")
	if err := os.MkdirAll(filepath.Join(kiro, "skills"), 0o750); err != nil {
		t.Fatal(err)
	}
	symlinkOr(t, filepath.Join(kiro, "shared", "inside"), filepath.Join(kiro, "skills", "inside"))
	symlinkOr(t, filepath.Join(base, "outside", leakName), filepath.Join(kiro, "skills", leakName))

	srv := &Server{workDir: work, kiroDocs: &docsCache{}}
	skills := docsByCategory(srv.collectKiroDocs(t.Context()).Docs, catSkill)
	if len(skills) != 1 || skills[0].Name != "inside" {
		t.Errorf("skills = %+v, want only the in-tree link", skills)
	}
}

// TestScanKiroDocs_SkillLinkToItsOwnTreeIsNoRow pins that a skills/<name> link back to skills/
// or the .kiro root is no skill: KAS would find no SKILL.md there, and the tree is no skill.
func TestScanKiroDocs_SkillLinkToItsOwnTreeIsNoRow(t *testing.T) {
	work := t.TempDir()
	kiro := filepath.Join(work, ".kiro")
	writeFile(t, kiro, "skills/keep/SKILL.md", "---\nname: keep\n---\n")
	writeFile(t, kiro, "steering/a.md", "# A\n")
	symlinkOr(t, ".", filepath.Join(kiro, "skills", "self"))
	symlinkOr(t, "..", filepath.Join(kiro, "skills", "root"))

	srv := &Server{workDir: work, kiroDocs: &docsCache{}}
	skills := docsByCategory(srv.collectKiroDocs(t.Context()).Docs, catSkill)
	if len(skills) != 1 || skills[0].Name != "keep" {
		t.Errorf("skills = %+v, want only keep", skills)
	}
}

// TestDirSignature_FollowsLinksOnlyWhereRowsComeFromThem pins that the cache key reads through a
// link only under skills/: the steering and specs walks do not descend a linked directory, so
// what sits behind one there is no row and must not be read on every listing.
func TestDirSignature_FollowsLinksOnlyWhereRowsComeFromThem(t *testing.T) {
	base := t.TempDir()
	kiro := filepath.Join(base, "work", ".kiro")
	outside := filepath.Join(base, "target")
	inTree := filepath.Join(kiro, "shared", "linked")
	targets := map[string]string{"steering": outside, "specs": outside, "skills": inTree}
	for sub, target := range targets {
		if err := os.MkdirAll(target, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(kiro, sub), 0o750); err != nil {
			t.Fatal(err)
		}
		symlinkOr(t, target, filepath.Join(kiro, sub, "linked"))
	}
	roots := []kiroRoot{{fsPath: kiro}}
	before := dirSignature(roots)
	writeFile(t, outside, "behind.md", "# Behind\n")
	// Coarse mtimes could hide the write; a moved mtime cannot.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(outside, later, later); err != nil {
		t.Fatal(err)
	}
	writeFile(t, inTree, "SKILL.md", "---\nname: linked\n---\n")
	after := dirSignature(roots)

	for _, sub := range []string{"steering", "specs"} {
		if part := sigPart(after, filepath.Join(kiro, sub)); part != sigPart(before, filepath.Join(kiro, sub)) {
			t.Errorf("%s's signature read through the link: %q", sub, part)
		}
	}
	if sigPart(after, filepath.Join(kiro, "skills")) == sigPart(before, filepath.Join(kiro, "skills")) {
		t.Error("skills' signature did not read through the linked skill directory")
	}
}

// sigPart answers the `;`-terminated entry dirSignature wrote for dir.
func sigPart(sig, dir string) string {
	for part := range strings.SplitSeq(sig, ";") {
		if strings.HasPrefix(part, dir+"=") {
			return part
		}
	}
	return ""
}

// TestKiroDocs_ListingReadsOnlyRegularFiles pins that a fifo named like a doc does not block the
// scan and is no row, and that a fifo agent .md does not shadow its readable .json. A skill's row
// is its directory, so one whose only entry is a fifo SKILL.md is a manifest-less skill.
func TestKiroDocs_ListingReadsOnlyRegularFiles(t *testing.T) {
	cases := []struct {
		files                 map[string]string
		category, keep, plant string
		plantIsRow            bool
	}{
		{
			category: catSteering, keep: "real", plant: "steering/x.md",
			files: map[string]string{"steering/real.md": "---\nname: real\n---\n"},
		},
		{
			category: catSpec, keep: "Real", plant: "specs/feat/x.md",
			files: map[string]string{"specs/feat/requirements.md": "# Real\n"},
		},
		{category: catHook, keep: "real", plant: "hooks/x.json", files: map[string]string{
			"hooks/real.json": `{"version":"v1","hooks":[{"name":"real","trigger":"PostFileSave",` +
				`"action":{"type":"command","command":"echo"}}]}`,
		}},
		{
			category: catPrompt, keep: "real", plant: "prompts/x.md",
			files: map[string]string{"prompts/real.md": "# Real\n"},
		},
		{
			category: catAgent, keep: "x", plant: "agents/x.md",
			files: map[string]string{"agents/x.json": `{"name":"x"}`},
		},
		{
			category: catSkill, keep: "real", plant: "skills/x/SKILL.md", plantIsRow: true,
			files: map[string]string{"skills/real/SKILL.md": "---\nname: real\n---\n"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.category, func(t *testing.T) {
			h, work := docsDeleteServer(t)
			kiro := filepath.Join(work, ".kiro")
			for rel, body := range tc.files {
				writeFile(t, kiro, rel, body)
			}
			mkfifoOr(t, filepath.Join(kiro, filepath.FromSlash(tc.plant)))
			docs := docsByCategory(listDocs(t, h), tc.category)
			kept := mustRow(t, docs, tc.category, tc.keep)
			if tc.category == catAgent && !strings.HasSuffix(kept.Path, "/agents/x.json") {
				t.Errorf("agent x = %+v, want its readable .json, not the fifo .md", kept)
			}
			planted := slices.ContainsFunc(docs, func(d KiroDoc) bool { return strings.HasSuffix(d.Path, "/"+tc.plant) })
			if planted != tc.plantIsRow {
				t.Errorf("a row at the fifo %s: %v, want %v (rows %+v)", tc.plant, planted, tc.plantIsRow, docs)
			}
		})
	}
}

// swappedFS reports name as a regular file to Stat while Open serves what is really there, as a
// fifo swapped in between readCappedFS's mode check and its open would.
type swappedFS struct{ fstest.MapFS }

func (swappedFS) Stat(name string) (fs.FileInfo, error) {
	return fstest.MapFS{name: {Data: []byte("x")}}.Stat(name)
}

func TestReadCappedFS_RefusesWhatTheOpenFindsIsNoRegularFile(t *testing.T) {
	root := swappedFS{fstest.MapFS{"steering/x.md": {Mode: fs.ModeNamedPipe}}}
	if _, _, err := readCappedFS(root, "steering/x.md"); !errors.Is(err, filesafe.ErrNotRegular) {
		t.Errorf("readCappedFS = %v, want ErrNotRegular", err)
	}
}

// A link repointed after the guard judged it yields neither the new target's bytes nor its time.
func TestReadGuardedFS_RefusesALinkRepointedAfterTheVerdict(t *testing.T) {
	dir := t.TempDir()
	kiro := filepath.Join(dir, ".kiro")
	writeFile(t, kiro, "agents/real.md", "---\nname: real\n---\n")
	outside := filepath.Join(dir, "outside.md")
	if err := os.WriteFile(outside, []byte("---\nname: s3cr3t\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(kiro, "agents", "x.md")
	if err := os.Symlink(filepath.Join(kiro, "agents", "real.md"), link); err != nil {
		t.Fatal(err)
	}
	g := testGuard(t, kiro, catAgent, filebrowse.Sensitive{})
	guard := pathGuard(func(rel string) docVerdict {
		v := g.allow(rel)
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		return v
	})
	data, _, mtime, err := readGuardedFS(g, "agents/x.md", guard)
	if err == nil || strings.Contains(string(data), "s3cr3t") || mtime != nil {
		t.Errorf("readGuardedFS = %q, %v, %v; want refused with no bytes or time", data, mtime, err)
	}
}

// TestRootGuard_OpensAFifoWithoutBlocking pins the open readCappedFS's fstat relies on.
func TestRootGuard_OpensAFifoWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	mkfifoOr(t, filepath.Join(dir, "x.md"))
	done := make(chan error, 1)
	go func() {
		f, err := testGuard(t, dir, "test", filebrowse.Sensitive{}).Open("x.md")
		if err == nil {
			_ = f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("open: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the guard blocked opening a fifo")
	}
}

func TestKiroDocsGuard_RefusesAStaleWriteTempBesideADeniedFile(t *testing.T) {
	cfg := t.TempDir()
	writeFile(t, cfg, "forge-connections.json", "{}")
	writeFile(t, cfg, ".atomicfile-4242.tmp", "---\ndescription: x\n---\n")
	guard := testGuard(t, cfg, "test", filebrowse.NewSensitive(cfg))
	if guard.allow(".atomicfile-4242.tmp").allowed {
		t.Error("the stale write temp beside forge-connections.json was admitted")
	}
}

// A home skills source keeps the deny list's HOME exception for its own skills/ only: linked into a protected tree,
// it lists none of that tree's directory names.
func TestSkillsGuard_HomeSkillsLinkedIntoAProtectedTreeListsNothing(t *testing.T) {
	scan := func(t *testing.T, cfg string) []KiroDoc {
		t.Helper()
		kiroHome := filepath.Join(cfg, "home", ".kiro")
		root := kiroRoot{fsPath: kiroHome, prefix: strings.TrimPrefix(kiroHome, "/"), scope: scopeHome, skillsOnly: true}
		g := newSkillsGuard(root, filebrowse.NewSensitive(cfg))
		t.Cleanup(g.release)
		return scanDocsSkills(t.Context(), g, root.prefix, g.allow).docs
	}
	t.Run("own skills", func(t *testing.T) {
		cfg := t.TempDir()
		writeFile(t, cfg, "home/.kiro/skills/keep/SKILL.md", "---\nname: keep\n---\n")
		if docs := scan(t, cfg); len(docs) != 1 || docs[0].Name != "keep" {
			t.Errorf("skills = %+v, want keep", docs)
		}
	})
	for _, target := range []string{"forge-store", "home/.ssh"} {
		t.Run(target, func(t *testing.T) {
			cfg := t.TempDir()
			writeFile(t, cfg, target+"/"+leakName+"/x", "x")
			if err := os.MkdirAll(filepath.Join(cfg, "home", ".kiro"), 0o750); err != nil {
				t.Fatal(err)
			}
			symlinkOr(t, filepath.Join(cfg, target), filepath.Join(cfg, "home", ".kiro", "skills"))
			if docs := scan(t, cfg); len(docs) != 0 {
				t.Errorf("skills = %+v, want none from the protected %s", docs, target)
			}
		})
	}
}

// swapAfterVerdict answers inner's verdict, then runs swap, as a change between the verdict and the read would.
func swapAfterVerdict(t *testing.T, inner pathGuard, swap func() error) pathGuard {
	t.Helper()
	return func(rel string) docVerdict {
		v := inner(rel)
		if err := swap(); err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// relink replaces the entry at name with a symlink to target.
func relink(target, name string) func() error {
	return func() error {
		if err := os.RemoveAll(name); err != nil {
			return err
		}
		return os.Symlink(target, name)
	}
}

// A judged file replaced by a link after the verdict yields none of the link's target, out of the root or on the deny
// list inside it.
func TestReadGuardedFS_RefusesAJudgedFileRelinkedAfterTheVerdict(t *testing.T) {
	cases := []struct {
		name   string
		target func(cfg, outside string) string
	}{
		{"out of the root", func(_, outside string) string { return outside }},
		{"onto the deny list", func(cfg, _ string) string { return filepath.Join(cfg, "mcp.json") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := filepath.Join(dir, "cfg")
			writeFile(t, cfg, "agents/x.md", "---\nname: real\n---\n")
			writeFile(t, cfg, "mcp.json", "---\nname: s3cr3t\n---\n")
			outside := filepath.Join(dir, "outside.md")
			if err := os.WriteFile(outside, []byte("---\nname: s3cr3t\n---\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			judged := filepath.Join(cfg, "agents", "x.md")
			g := testGuard(t, cfg, catAgent, filebrowse.NewSensitive(cfg))
			guard := swapAfterVerdict(t, g.allow, relink(tc.target(cfg, outside), judged))
			data, _, mtime, err := readGuardedFS(g, "agents/x.md", guard)
			if err == nil || strings.Contains(string(data), "s3cr3t") || mtime != nil {
				t.Errorf("readGuardedFS = %q, %v, %v; want an error with no bytes or time", data, mtime, err)
			}
		})
	}
}

// A judged directory replaced by a link out of the root after the verdict lists none of the target's names.
func TestReadGuardedDir_RefusesAJudgedDirectoryRelinkedAfterTheVerdict(t *testing.T) {
	dir := t.TempDir()
	kiro := filepath.Join(dir, ".kiro")
	writeFile(t, kiro, "agents/real.md", "---\nname: real\n---\n")
	outside := filepath.Join(dir, "outside")
	writeFile(t, outside, leakName+".md", "---\nname: x\n---\n")
	g := testGuard(t, kiro, catAgent, filebrowse.Sensitive{})
	guard := swapAfterVerdict(t, g.allow, relink(outside, filepath.Join(kiro, "agents")))
	entries, err := readGuardedDir(g, "agents", guard)
	if err == nil || slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return strings.Contains(e.Name(), leakName) }) {
		t.Errorf("readGuardedDir = %v, %v; want an error with no names from outside the root", entries, err)
	}
}
