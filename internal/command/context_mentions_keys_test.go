package command

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/filebrowse"
)

// A KIRO_HOME relocated into the workspace keeps its key folder out of a prompt's file, folder and spec mentions and
// out of an attachment, as the file browser does.
func TestBuildPromptBlocks_MentionRefusesTheKiroHomeKeys(t *testing.T) {
	ws := testWorkspace(t)
	home := filepath.Join(ws.Dir, "kiro-state")
	deny := filebrowse.NewSensitive(ws.ConfigDir).WithProtectedDirs(filepath.Join(home, "keys"))
	ws.Sensitive = &deny
	writeFile(t, ws.Dir, "kiro-state/keys/gateway.json", "SENTINEL-KEY")
	writeFile(t, ws.Dir, "kiro-state/settings.json", "{}")

	for _, token := range []string{
		"#[[file:kiro-state/keys/gateway.json]]",
		"#[[file:" + filepath.Join(home, "keys", "gateway.json") + "]]",
		"#[[folder:kiro-state/keys]]",
	} {
		got := mentionText(t, BuildPromptBlocks(t.Context(), "see "+token, nil, 0, ws, nil), token)
		if strings.Contains(got, "SENTINEL") || !strings.Contains(got, "(a protected path)") {
			t.Errorf("%s = %q, want the key refused", token, got)
		}
	}
	token := "#[[folder:kiro-state]]"
	got := mentionText(t, BuildPromptBlocks(t.Context(), "see "+token, nil, 0, ws, nil), token)
	if strings.Contains(got, "keys") || !strings.Contains(got, "settings.json") {
		t.Errorf("%s = %q, want settings.json listed and keys/ left out", token, got)
	}
	if _, _, _, err := ws.openAttachment(filepath.Join(home, "keys", "gateway.json")); err == nil {
		t.Error("openAttachment opened the gateway key")
	}
}

// A git mention diffs the rest of the repository but never a path the deny list protects, whether staged, tracked,
// renamed in or out, reached through a link, under a home that was a tracked file, or in a key folder moved in the
// tree. A row's reject, the key's own strings when unset, lists what must never appear.
func TestBuildPromptBlocks_GitMentionLeavesTheKiroHomeKeysOutOfTheDiff(t *testing.T) {
	for _, tc := range []struct {
		name    string
		section string
		change  func(t *testing.T, dir string)
		reject  []string
		keep    string
	}{
		{name: "staged key", section: "Staged", change: func(t *testing.T, dir string) {
			writeFile(t, dir, "kiro-state/keys/gateway.json", "SENTINEL-STAGED\n")
			writeFile(t, dir, "notes.txt", "visible\n")
			gitAddAll(t, dir)
		}},
		{name: "tracked key changed", section: "Unstaged", change: func(t *testing.T, dir string) {
			writeFile(t, dir, "kiro-state/keys/gateway.json", "SENTINEL-UNSTAGED\n")
			writeFile(t, dir, "README.md", "visible\n")
		}},
		{name: "file renamed into the key folder", section: "Staged", change: func(t *testing.T, dir string) {
			gitRun(t, dir, "mv", "README.md", "kiro-state/keys/renamed.json")
			writeFile(t, dir, "kiro-state/keys/renamed.json", "MARKER-RENAMED\n")
			writeFile(t, dir, "notes.txt", "visible\n")
			gitAddAll(t, dir)
		}, reject: []string{"SENTINEL", "OLD-KEY", "gateway.json", "MARKER-RENAMED", "renamed.json"}},
		{name: "key renamed out of the key folder", section: "Staged", change: func(t *testing.T, dir string) {
			gitRun(t, dir, "mv", "kiro-state/keys/gateway.json", "out.json")
			writeFile(t, dir, "notes.txt", "visible\n")
			gitAddAll(t, dir)
		}, reject: []string{"SENTINEL", "kiro-state/keys"}, keep: "b/out.json"},
		{name: "staged link to the key", section: "Staged", change: func(t *testing.T, dir string) {
			if err := os.Symlink("kiro-state/keys/gateway.json", filepath.Join(dir, "gateway-link")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "notes.txt", "visible\n")
			gitAddAll(t, dir)
		}},
		{name: "staged link to the key replaced in the work tree", section: "Staged", change: func(t *testing.T, dir string) {
			if err := os.Symlink("kiro-state/keys/gateway.json", filepath.Join(dir, "gateway-link")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "notes.txt", "visible\n")
			gitAddAll(t, dir)
			if err := os.Remove(filepath.Join(dir, "gateway-link")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "gateway-link", "plain\n")
		}},
		{name: "tracked file turned into a link to the key", section: "Unstaged", change: func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("kiro-state/keys/gateway.json", filepath.Join(dir, "README.md")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "kiro-state/settings.json", "visible\n")
			gitRun(t, dir, "add", "-N", "kiro-state/settings.json")
		}},
		{name: "tracked file at the home turned into its folder", section: "Staged", change: func(t *testing.T, dir string) {
			gitRun(t, dir, "rm", "-rq", "kiro-state")
			writeFile(t, dir, "kiro-state", "placeholder\n")
			gitAddAll(t, dir)
			gitRun(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-qm", "placeholder")
			if err := os.Remove(filepath.Join(dir, "kiro-state")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "kiro-state/keys/gateway.json", "SENTINEL-TYPECHANGE\n")
			writeFile(t, dir, "notes.txt", "visible\n")
			gitAddAll(t, dir)
		}},
		{name: "key folder moved in the tree", section: "Staged", change: func(t *testing.T, dir string) {
			if err := os.Rename(filepath.Join(dir, "kiro-state/keys"), filepath.Join(dir, "moved")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "moved/gateway.json", "SENTINEL-MOVED\n")
			writeFile(t, dir, "kiro-state/keys/.keep", "")
			writeFile(t, dir, "notes.txt", "visible\n")
			gitAddAll(t, dir)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := testWorkspace(t)
			writeFile(t, ws.Dir, "README.md", "r\n")
			writeFile(t, ws.Dir, "kiro-state/keys/gateway.json", "OLD-KEY\n")
			gitInit(t, ws.Dir)
			deny := filebrowse.NewSensitive(ws.ConfigDir).WithProtectedDirs(filepath.Join(ws.Dir, "kiro-state", "keys"))
			ws.Sensitive = &deny
			tc.change(t, ws.Dir)
			token := "#[[git:.]]"

			got := mentionText(t, BuildPromptBlocks(t.Context(), "see "+token, nil, 0, ws, nil), token)

			reject := tc.reject
			if reject == nil {
				reject = []string{"SENTINEL", "OLD-KEY", "gateway.json"}
			}
			for _, s := range reject {
				if strings.Contains(got, s) {
					t.Errorf("%s = %q, want %q left out", token, got, s)
				}
			}
			if !strings.Contains(got, tc.section+":\n```diff") || !strings.Contains(got, "+visible") || !strings.Contains(got, tc.keep) {
				t.Errorf("%s = %q, want the %s change to the other files kept", token, got, tc.section)
			}
		})
	}
}

// A key folder inside a submodule stays out of a git mention, under a diff.submodule=diff config too.
func TestBuildPromptBlocks_GitMentionLeavesASubmodulesKeysOutOfTheDiff(t *testing.T) {
	src := t.TempDir()
	writeFile(t, src, "README.md", "s\n")
	writeFile(t, src, "kiro-state/keys/gateway.json", "OLD-KEY\n")
	gitInit(t, src)
	ws := testWorkspace(t)
	writeFile(t, ws.Dir, "README.md", "r\n")
	gitInit(t, ws.Dir)
	for _, args := range [][]string{
		{"-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "sm"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-qm", "sm"},
		{"config", "diff.submodule", "diff"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", ws.Dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	deny := filebrowse.NewSensitive(ws.ConfigDir).WithProtectedDirs(filepath.Join(ws.Dir, "sm", "kiro-state", "keys"))
	ws.Sensitive = &deny
	writeFile(t, ws.Dir, "sm/kiro-state/keys/gateway.json", "SENTINEL-SUBMODULE\n")
	writeFile(t, ws.Dir, "README.md", "visible\n")
	token := "#[[git:.]]"

	got := mentionText(t, BuildPromptBlocks(t.Context(), "see "+token, nil, 0, ws, nil), token)

	if strings.Contains(got, "SENTINEL") || strings.Contains(got, "OLD-KEY") || strings.Contains(got, "gateway.json") {
		t.Errorf("%s = %q, want the submodule's key left out", token, got)
	}
	if !strings.Contains(got, "Unstaged:\n```diff") || !strings.Contains(got, "+visible") {
		t.Errorf("%s = %q, want the README change kept", token, got)
	}
}

func gitAddAll(t *testing.T, repo string) {
	t.Helper()
	gitRun(t, repo, "add", "-A")
}

func gitRun(t *testing.T, repo string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}
