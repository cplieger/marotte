package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/filebrowse"
)

func diffFixtureRepo(t *testing.T, dir, change string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(dir, "f.txt"), "base\n")
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "init")
	writeFixture(t, filepath.Join(dir, "f.txt"), change+"\n")
}

func hidesNothing(string) bool { return false }

func refusesNothing(int) bool { return false }

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func openTestRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// outsideRepo is a repository outside every test root, whose change must never
// appear in a diff WorkingDiff produces.
func outsideRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "other")
	diffFixtureRepo(t, dir, "outside change")
	return dir
}

func TestWorkingDiff_RunsInTheOpenedDirectoryAfterItsPathIsSwapped(t *testing.T) {
	ws := t.TempDir()
	inside := filepath.Join(ws, "repo")
	diffFixtureRepo(t, inside, "inside change")
	outside := outsideRepo(t)
	prev := repoOpened
	t.Cleanup(func() { repoOpened = prev })
	repoOpened = func() {
		if err := os.Rename(inside, filepath.Join(ws, "moved")); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(outside, inside); err != nil {
			t.Error(err)
		}
	}

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hidesNothing, refusesNothing)
	if err != nil {
		t.Fatalf("WorkingDiff on the opened directory: %v", err)
	}
	if !strings.Contains(unstaged, "+inside change") || strings.Contains(unstaged, "outside") {
		t.Errorf("WorkingDiff after the path swap = %q, want the opened repository's change only", unstaged)
	}
}

func TestWorkingDiff_RefusesADirectoryWithoutAGitDir(t *testing.T) {
	ws := t.TempDir()
	if err := os.Mkdir(filepath.Join(ws, "plain"), 0o750); err != nil {
		t.Fatal(err)
	}

	if _, _, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "plain", nil, 1<<20, hidesNothing, refusesNothing); !errors.Is(err, ErrNotARepo) {
		t.Errorf("WorkingDiff on a plain directory: err = %v, want ErrNotARepo", err)
	}
}

func TestWorkingDiff_RefusesAGitSymlinkLeavingTheRoot(t *testing.T) {
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	if err := os.Mkdir(repo, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outsideRepo(t), ".git"), filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hidesNothing, refusesNothing)
	if !errors.Is(err, ErrNotARepo) {
		t.Errorf("WorkingDiff with .git linked outside the root: err = %v, unstaged %q, want ErrNotARepo", err, unstaged)
	}
}

func TestWorkingDiff_FollowsAGitSymlinkInsideTheRoot(t *testing.T) {
	ws := t.TempDir()
	store := filepath.Join(ws, "store")
	diffFixtureRepo(t, store, "store change")
	repo := filepath.Join(ws, "repo")
	if err := os.Mkdir(repo, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "store", ".git"), filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(repo, "f.txt"), "linked change\n")

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hidesNothing, refusesNothing)
	if err != nil {
		t.Fatalf("WorkingDiff with .git linked inside the root: %v", err)
	}
	if !strings.Contains(unstaged, "+linked change") {
		t.Errorf("WorkingDiff with .git linked inside the root = %q, want the repo directory's change", unstaged)
	}
}

func TestWorkingDiff_RefusesAGitfileLeavingTheRoot(t *testing.T) {
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	if err := os.Mkdir(repo, 0o750); err != nil {
		t.Fatal(err)
	}
	target, err := filepath.Rel(repo, filepath.Join(outsideRepo(t), ".git"))
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(repo, ".git"), "gitdir: "+target+"\n")

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hidesNothing, refusesNothing)
	if !errors.Is(err, ErrNotARepo) {
		t.Errorf("WorkingDiff with a gitfile naming a directory outside the root: err = %v, unstaged %q, want ErrNotARepo", err, unstaged)
	}
}

func TestWorkingDiff_IgnoresACoreWorktreeOutsideTheRoot(t *testing.T) {
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	diffFixtureRepo(t, repo, "inside change")
	runGit(t, repo, "config", "core.worktree", outsideRepo(t))

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hidesNothing, refusesNothing)
	if err != nil {
		t.Fatalf("WorkingDiff with core.worktree outside the root: %v", err)
	}
	if !strings.Contains(unstaged, "+inside change") || strings.Contains(unstaged, "outside") {
		t.Errorf("WorkingDiff with core.worktree outside the root = %q, want the opened directory's change only", unstaged)
	}
}

func linkedWorktree(t *testing.T, ws string) string {
	t.Helper()
	diffFixtureRepo(t, filepath.Join(ws, "main"), "main change")
	runGit(t, filepath.Join(ws, "main"), "worktree", "add", "-q", filepath.Join(ws, "wt"))
	writeFixture(t, filepath.Join(ws, "wt", "f.txt"), "worktree change\n")
	return filepath.Join(ws, "main", ".git", "worktrees", "wt")
}

func TestWorkingDiff_DiffsALinkedWorktreeInsideTheRoot(t *testing.T) {
	ws := t.TempDir()
	linkedWorktree(t, ws)

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "wt", nil, 1<<20, hidesNothing, refusesNothing)
	if err != nil {
		t.Fatalf("WorkingDiff on a linked worktree inside the root: %v", err)
	}
	if !strings.Contains(unstaged, "+worktree change") || strings.Contains(unstaged, "main change") {
		t.Errorf("WorkingDiff on a linked worktree = %q, want the worktree's own change", unstaged)
	}
}

func TestWorkingDiff_UsesTheCommonDirItCheckedAfterCommondirIsRewritten(t *testing.T) {
	ws := t.TempDir()
	gitDir := linkedWorktree(t, ws)
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.Mkdir(empty, 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, empty, "init", "-q")
	outside := filepath.Join(empty, ".git")
	prev := repoOpened
	t.Cleanup(func() { repoOpened = prev })
	repoOpened = func() { writeFixture(t, filepath.Join(gitDir, "commondir"), outside+"\n") }

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "wt", nil, 1<<20, hidesNothing, refusesNothing)
	if err != nil {
		t.Fatalf("WorkingDiff after its commondir is rewritten: %v", err)
	}
	if !strings.Contains(unstaged, "+worktree change") {
		t.Errorf("WorkingDiff after its commondir is rewritten = %q, want the worktree's own change", unstaged)
	}
}

func TestWorkingDiff_RefusesACommondirLeavingTheRoot(t *testing.T) {
	ws := t.TempDir()
	gitDir := linkedWorktree(t, ws)
	writeFixture(t, filepath.Join(gitDir, "commondir"), filepath.Join(outsideRepo(t), ".git")+"\n")

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "wt", nil, 1<<20, hidesNothing, refusesNothing)
	if !errors.Is(err, ErrNotARepo) {
		t.Errorf("WorkingDiff with a commondir outside the root: err = %v, unstaged %q, want ErrNotARepo", err, unstaged)
	}
}

func TestWorkingDiff_RefusesAChangedPathListOverItsBound(t *testing.T) {
	ws := t.TempDir()
	diffFixtureRepo(t, filepath.Join(ws, "repo"), "change")
	prev := maxChangedPathBytes
	t.Cleanup(func() { maxChangedPathBytes = prev })
	maxChangedPathBytes = len("f.txt")

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hidesNothing, refusesNothing)
	if !errors.Is(err, errTooManyChanges) {
		t.Errorf("WorkingDiff over the path-list bound: err = %v, unstaged %q, want errTooManyChanges", err, unstaged)
	}
}

func TestWorkingDiff_LeavesOutAPathChangedAfterTheListing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stage bool
	}{
		{name: "unstaged", stage: false},
		{name: "staged", stage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			repo := filepath.Join(ws, "repo")
			diffFixtureRepo(t, repo, "change")
			writeFixture(t, filepath.Join(repo, "key.txt"), "OLD-KEY\n")
			runGit(t, repo, "add", "key.txt")
			runGit(t, repo, "commit", "-qm", "key")
			if tc.stage {
				runGit(t, repo, "add", "f.txt")
			}
			written := false
			hides := func(p string) bool {
				if !written {
					written = true
					writeFixture(t, filepath.Join(repo, "key.txt"), "SENTINEL-KEY\n")
					if tc.stage {
						runGit(t, repo, "add", "key.txt")
					}
				}
				return p == "key.txt"
			}

			staged, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hides, refusesNothing)
			if err != nil {
				t.Fatalf("WorkingDiff: %v", err)
			}
			if strings.Contains(staged+unstaged, "key.txt") || strings.Contains(staged+unstaged, "KEY") {
				t.Errorf("WorkingDiff = staged %q, unstaged %q, want key.txt changed after the listing left out", staged, unstaged)
			}
			if kept := map[bool]string{true: staged, false: unstaged}[tc.stage]; !strings.Contains(kept, "+change") {
				t.Errorf("WorkingDiff = staged %q, unstaged %q, want the listed f.txt change kept", staged, unstaged)
			}
		})
	}
}

func TestWorkingDiff_DiffsNothingWhenEveryChangedPathIsHidden(t *testing.T) {
	ws := t.TempDir()
	diffFixtureRepo(t, filepath.Join(ws, "repo"), "change")

	staged, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, func(string) bool { return true }, refusesNothing)
	if err != nil || staged != "" || unstaged != "" {
		t.Errorf("WorkingDiff with every changed path hidden = (%q, %q, %v), want empty diffs", staged, unstaged, err)
	}
}

// A key under a name that was a tracked file, staged before the listing or turned into a folder between the listing
// and the diff, never reaches the diff through its ancestor's entry.
func TestWorkingDiff_LeavesOutAKeyUnderAnAncestorThatChangedType(t *testing.T) {
	toFolder := func(t *testing.T, repo string) {
		t.Helper()
		if err := os.Remove(filepath.Join(repo, "kh")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, "kh", "keys"), 0o750); err != nil {
			t.Fatal(err)
		}
		writeFixture(t, filepath.Join(repo, "kh", "keys", "gateway.json"), "SENTINEL-KEY\n")
		writeFixture(t, filepath.Join(repo, "kh", "notes"), "notes\n")
		runGit(t, repo, "add", "-A")
	}
	for _, tc := range []struct {
		name  string
		inGap bool
	}{
		{name: "staged before the listing", inGap: false},
		{name: "turned into a folder in the gap", inGap: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			repo := filepath.Join(ws, "repo")
			diffFixtureRepo(t, repo, "change")
			writeFixture(t, filepath.Join(repo, "kh"), "plainfile\n")
			runGit(t, repo, "add", "kh")
			runGit(t, repo, "commit", "-qm", "kh")
			writeFixture(t, filepath.Join(repo, "kh"), "plainfile edited\n")
			runGit(t, repo, "add", "-A")
			if !tc.inGap {
				toFolder(t, repo)
			}
			moved := false
			hides := func(p string) bool {
				if tc.inGap && !moved {
					moved = true
					toFolder(t, repo)
				}
				return strings.HasPrefix(p, "kh/keys/")
			}

			staged, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hides, refusesNothing)
			if err != nil {
				t.Fatalf("WorkingDiff: %v", err)
			}
			if strings.Contains(staged+unstaged, "gateway.json") || strings.Contains(staged+unstaged, "SENTINEL") {
				t.Errorf("WorkingDiff = staged %q, unstaged %q, want the key under kh left out", staged, unstaged)
			}
			if !strings.Contains(staged, "+change") {
				t.Errorf("WorkingDiff staged = %q, want the f.txt change kept", staged)
			}
		})
	}
}

// A work-tree symlink diffs as the path it names, never as the bytes of the file it reaches.
func TestWorkingDiff_DiffsAWorkTreeSymlinkAsItsTarget(t *testing.T) {
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	diffFixtureRepo(t, repo, "change")
	writeFixture(t, filepath.Join(repo, "secret.txt"), "SENTINEL-KEY\n")
	if err := os.Remove(filepath.Join(repo, "f.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("secret.txt", filepath.Join(repo, "f.txt")); err != nil {
		t.Fatal(err)
	}

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hidesNothing, refusesNothing)
	if err != nil {
		t.Fatalf("WorkingDiff: %v", err)
	}
	if strings.Contains(unstaged, "SENTINEL") || !strings.Contains(unstaged, "+secret.txt") {
		t.Errorf("WorkingDiff unstaged = %q, want the link's target name and none of its bytes", unstaged)
	}
}

// The patch of an edit, binary change and deletion reads as git's own, without its index lines and hunk-header
// function context.
func TestWorkingDiff_WritesTheChangesAsGitDoes(t *testing.T) {
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	diffFixtureRepo(t, repo, "base")
	var before, after strings.Builder
	for i := range 30 {
		fmt.Fprintf(&before, "line %d\n", i)
		if i == 3 || i == 20 {
			fmt.Fprintf(&after, "changed %d\n", i)
		} else {
			fmt.Fprintf(&after, "line %d\n", i)
		}
	}
	writeFixture(t, filepath.Join(repo, "edit.txt"), before.String())
	writeFixture(t, filepath.Join(repo, "bin"), "a\x00b")
	writeFixture(t, filepath.Join(repo, "gone.txt"), "gone\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "files")
	writeFixture(t, filepath.Join(repo, "edit.txt"), after.String()+"tail without newline")
	writeFixture(t, filepath.Join(repo, "bin"), "a\x00c")
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatal(err)
	}

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hidesNothing, refusesNothing)
	if err != nil {
		t.Fatalf("WorkingDiff: %v", err)
	}
	var want []string
	for _, l := range strings.SplitAfter(runGitOut(t, repo, "diff", "--no-color"), "\n") {
		if rng, _, ok := strings.Cut(strings.TrimPrefix(l, "@@ "), " @@"); ok && strings.HasPrefix(l, "@@ ") {
			l = "@@ " + rng + " @@\n"
		}
		if !strings.HasPrefix(l, "index ") {
			want = append(want, l)
		}
	}
	if w := strings.Join(want, ""); unstaged != w {
		t.Errorf("WorkingDiff unstaged =\n%s\nwant git's patch\n%s", unstaged, w)
	}
}

// A listed file swapped for a link between the listing and the read is not shown, so the name it now points at
// never reaches the diff.
func TestWorkingDiff_LeavesOutAFileTurnedIntoALinkAfterTheListing(t *testing.T) {
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	diffFixtureRepo(t, repo, "change")
	swapped := false
	hides := func(string) bool {
		if !swapped {
			swapped = true
			if err := os.Remove(filepath.Join(repo, "f.txt")); err != nil {
				t.Error(err)
			}
			if err := os.Symlink("SENTINEL-TARGET", filepath.Join(repo, "f.txt")); err != nil {
				t.Error(err)
			}
		}
		return false
	}

	_, unstaged, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", nil, 1<<20, hides, refusesNothing)
	if err != nil {
		t.Fatalf("WorkingDiff: %v", err)
	}
	if strings.Contains(unstaged, "SENTINEL") || !strings.Contains(unstaged, "(contents could not be read)") {
		t.Errorf("WorkingDiff unstaged = %q, want the swapped file's contents withheld", unstaged)
	}
}

// A protected folder renamed onto an admitted folder between the listing and the read is refused by the object
// opened, so the key's bytes never reach the diff under the admitted name.
func TestWorkingDiff_LeavesOutAKeyFolderMovedOverAnAdmittedFolderAfterTheListing(t *testing.T) {
	ws := t.TempDir()
	repo := filepath.Join(ws, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(repo, "docs", "gateway.json"), "public\n")
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-qm", "init")
	writeFixture(t, filepath.Join(repo, "docs", "gateway.json"), "public edited\n")
	keys := filepath.Join(repo, "kiro-state", "keys")
	if err := os.MkdirAll(keys, 0o750); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(keys, "gateway.json"), "SENTINEL-KEY\n")
	deny := filebrowse.NewSensitive(filepath.Join(ws, "cfg")).WithProtectedDirs(keys).Now()
	root := openTestRoot(t, ws)
	moved := false
	hides := func(p string) bool {
		refused := deny.RefusesInRoot(root, ws, filepath.Join("repo", p))
		if !moved && p == "docs/gateway.json" {
			moved = true
			if err := os.Rename(filepath.Join(repo, "docs"), filepath.Join(repo, "docs.old")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(keys, filepath.Join(repo, "docs")); err != nil {
				t.Fatal(err)
			}
		}
		return refused
	}

	refusesDir := func(fd int) bool {
		protected, err := deny.UnderProtectedObject(fd)
		return err != nil || protected
	}

	_, unstaged, err := WorkingDiff(t.Context(), root, "repo", nil, 1<<20, hides, refusesDir)
	if err != nil {
		t.Fatalf("WorkingDiff: %v", err)
	}
	if strings.Contains(unstaged, "SENTINEL") || !strings.Contains(unstaged, "(contents could not be read)") {
		t.Errorf("WorkingDiff unstaged = %q, want the moved key folder's file withheld", unstaged)
	}
}
