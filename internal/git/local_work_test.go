package git

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// clonedWithLocalWork is a clone holding one of each kind of work the remote lacks: a commit, a
// stash, an uncommitted file and an ignored one.
func clonedWithLocalWork(t *testing.T) (workDir, repoDir string) {
	t.Helper()
	skipNoGit(t)
	base := t.TempDir()
	remote := serveFixtureRepo(t, base)
	workDir = filepath.Join(base, "ws")
	if err := os.Mkdir(workDir, 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, workDir, "clone", "-q", remote, "work")
	repoDir = filepath.Join(workDir, "work")
	writeCommit(t, repoDir, "local.txt", "mine\n", "local commit")
	writeFileT(t, repoDir, "README.md", "stashed\n")
	runGit(t, repoDir, "stash", "push", "-q")
	writeFileT(t, repoDir, "draft.txt", "draft\n")
	if err := os.WriteFile(filepath.Join(repoDir, ".git", "info", "exclude"), []byte(".env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, repoDir, ".env", "secret\n")
	return workDir, repoDir
}

func getLocalWork(t *testing.T, h *Handler, repo string) (LocalWork, int) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.handleLocalWork(rec, httptest.NewRequest(http.MethodGet, "/api/git/local-work?repo="+repo, nil))
	var lw LocalWork
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &lw); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
	}
	return lw, rec.Code
}

func postRemove(t *testing.T, h *Handler, repo, token string) string {
	t.Helper()
	return postClaim(t, h.handleRemove, "/api/git/remove", map[string]any{"repo": repo, "token": token})
}

// The local-work answer names what only the local copy holds, so the confirm can say what goes.
func TestHandleLocalWork_NamesWhatOnlyTheLocalCopyHolds(t *testing.T) {
	workDir, _ := clonedWithLocalWork(t)
	h := newTestHandler(t, workDir)
	lw, code := getLocalWork(t, h, "work")
	if code != http.StatusOK {
		t.Fatalf("code = %d", code)
	}
	if lw.Unpushed != 1 || lw.Stashes != 1 || lw.Uncommitted != 1 || lw.Ignored != 1 {
		t.Errorf("local work = %+v, want one each of unpushed, stash, uncommitted and ignored", lw)
	}
	if len(lw.IgnoredNames) != 1 || lw.IgnoredNames[0] != ".env" {
		t.Errorf("ignored names = %q, want [.env]", lw.IgnoredNames)
	}
	if lw.Token == "" {
		t.Error("no token to present")
	}
	if _, code := getLocalWork(t, h, "nope"); code != http.StatusBadRequest {
		t.Errorf("an unlisted repository answered %d, want 400", code)
	}
}

// Remove deletes the repository whose local work the page showed, and refuses once it changed or
// with no token, keeping every file.
func TestHandleRemove_DeletesOnlyTheLocalWorkItShowed(t *testing.T) {
	workDir, repoDir := clonedWithLocalWork(t)
	h := newTestHandler(t, workDir)
	shown, _ := getLocalWork(t, h, "work")
	writeCommit(t, repoDir, "later.txt", "later\n", "a commit made after the confirm")
	for name, token := range map[string]string{"a changed repository": shown.Token, "no token": ""} {
		if got := postRemove(t, h, "work", token); !strings.Contains(got, codeStatusChanged) {
			t.Errorf("remove with %s: %s, want %s", name, got, codeStatusChanged)
		}
	}
	if _, err := os.Stat(filepath.Join(repoDir, "later.txt")); err != nil {
		t.Fatalf("the repository was removed: %v", err)
	}
	now, _ := getLocalWork(t, h, "work")
	if got := postRemove(t, h, "work", now.Token); strings.Contains(got, `"error"`) {
		t.Fatalf("remove with the current token: %s", got)
	}
	if _, err := os.Lstat(repoDir); !os.IsNotExist(err) {
		t.Errorf("the repository survived its removal: %v", err)
	}
}

// Commits on a detached HEAD, or held only by a tag, count as history only this copy has.
func TestReadLocalWork_CountsDetachedAndTagOnlyCommits(t *testing.T) {
	workDir, repoDir := clonedWithLocalWork(t)
	_ = workDir
	runGit(t, repoDir, "stash", "drop", "-q")
	runGit(t, repoDir, "switch", "-q", "--detach", "origin/main")
	writeCommit(t, repoDir, "detached.txt", "d\n", "detached work")
	runGit(t, repoDir, "tag", "keep")
	runGit(t, repoDir, "switch", "-q", "--detach", "origin/main")
	writeCommit(t, repoDir, "head.txt", "h\n", "head work")
	lw, err := readLocalWork(t.Context(), repoDir)
	if err != nil {
		t.Fatal(err)
	}
	// The branch's local commit, the tag-only one and the detached HEAD's.
	if lw.Unpushed != 3 {
		t.Errorf("unpushed = %d, want 3", lw.Unpushed)
	}
}

// The remove token holds from the confirm to the remove however long the reader takes.
func TestReadLocalWork_TheTokenHoldsOverTime(t *testing.T) {
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeFileT(t, dir, "README.md", "edited\n")
	now, err := readLocalWork(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	prev := racyWindow
	racyWindow = 0
	t.Cleanup(func() { racyWindow = prev })
	later, err := readLocalWork(t.Context(), dir)
	if err != nil || later.Token != now.Token {
		t.Errorf("token %q then %q (%v), want it unchanged", now.Token, later.Token, err)
	}
}
