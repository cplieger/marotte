package git

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/kirorelease"
)

// setCredentials puts one credential of each kind marotte withholds into the environment, and one
// KEPT_TOKEN the allow list names.
func setCredentials(t *testing.T) (allow kirorelease.EnvAllow) {
	t.Helper()
	for _, name := range []string{"X_TOKEN", "X_SECRET", kirorelease.KiroAPIKeyVar, "KEPT_TOKEN"} {
		t.Setenv(name, "test-value")
	}
	return func(name string) bool { return name == "KEPT_TOKEN" }
}

// assertScreened checks an `env` listing written by a program git started.
func assertScreened(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("Setup: the program recorded nothing: %v", err)
	}
	var names []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		name, _, _ := strings.Cut(line, "=")
		names = append(names, name)
	}
	for _, name := range []string{"X_TOKEN", "X_SECRET", kirorelease.KiroAPIKeyVar} {
		if slices.Contains(names, name) {
			t.Errorf("git's child reads %s", name)
		}
	}
	for _, name := range []string{"KEPT_TOKEN", "HOME"} {
		if !slices.Contains(names, name) {
			t.Errorf("git's child does not get %s", name)
		}
	}
}

func TestCommit_HooksGetNoCredentials(t *testing.T) {
	allow := setCredentials(t)
	dir, seen := t.TempDir(), filepath.Join(t.TempDir(), "env")
	initFixtureRepo(t, dir)
	commitIdentity(t, dir)
	writeFileT(t, dir, "new.txt", "new\n")
	runGit(t, dir, "add", "new.txt")
	writeHook(t, dir, "pre-commit", "env > '"+seen+"'")
	h := newTestHandler(t, dir, WithEnvAllow(allow))
	shown := h.collectStatus(t.Context(), dir, false)

	postClaim(t, routed(h).ServeHTTP, "/api/git/commit", map[string]any{"message": "m", "snapshot": shown.Snapshot})

	assertScreened(t, seen)
}

func TestWorkingDiff_FiltersGetNoCredentials(t *testing.T) {
	allow := setCredentials(t)
	ws, seen := t.TempDir(), filepath.Join(t.TempDir(), "env")
	dir := filepath.Join(ws, "repo")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	initFixtureRepo(t, dir)
	writeCommit(t, dir, ".gitattributes", "*.md filter=spy\n", "attributes")
	runGit(t, dir, "config", "filter.spy.clean", "env > '"+seen+"'; cat")
	// A new time on the same bytes has git compare the content, through the filter.
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "README.md"), at, at); err != nil {
		t.Fatal(err)
	}

	if _, _, err := WorkingDiff(t.Context(), openTestRoot(t, ws), "repo", allow, 1<<20, hidesNothing, refusesNothing); err != nil {
		t.Fatal(err)
	}

	assertScreened(t, seen)
}
