package git

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pullAllRepos presses Pull all as the page does: with each repository's snapshot as it reads now.
func pullAllRepos(t *testing.T, workDir string) map[string]pullResult {
	t.Helper()
	h := newTestHandler(t, workDir)
	snapshots := map[string]string{}
	for _, e := range discoverRepos(t.Context(), workDir) {
		if st, err := readStatus(t.Context(), e.Dir); err == nil {
			snapshots[e.Name] = st.Snapshot
		}
	}
	return pullAllWith(t, h, snapshots)
}

func pullAllWith(t *testing.T, h *Handler, snapshots map[string]string) map[string]pullResult {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"snapshots": snapshots})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.handlePullAll(rec, httptest.NewRequest(http.MethodPost, "/api/git/pull-all", strings.NewReader(string(raw))))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body struct {
		Repos []pullResult `json:"repos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v\n%s", err, rec.Body.String())
	}
	out := make(map[string]pullResult, len(body.Repos))
	for _, r := range body.Repos {
		out[r.Repo] = r
	}
	return out
}

// The remote is dumb HTTP rather than a local path because the pull runs through the production
// exec path, which sets GIT_PROTOCOL_FROM_USER=0 and so makes git refuse the `file` transport. The
// seed and the served bare repo live OUTSIDE workDir, so discovery finds exactly one repo.
func behindClone(t *testing.T) (workDir, repoDir string) {
	t.Helper()
	skipNoGit(t)
	base := t.TempDir()
	remote := serveFixtureRepo(t, base)
	seed := filepath.Join(base, "src")
	bare := filepath.Join(base, "srv.git")

	workDir = filepath.Join(base, "ws")
	if err := os.Mkdir(workDir, 0o750); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	runGit(t, workDir, "clone", "-q", remote, "work")
	repoDir = filepath.Join(workDir, "work")

	writeCommit(t, seed, "upstream.txt", "from upstream\n", "add upstream file")
	runGit(t, seed, "push", "-q", bare, "HEAD:main")
	runGit(t, bare, "update-server-info")
	return workDir, repoDir
}

func TestPullAll_FastForwardsARepoThatIsOnlyBehind(t *testing.T) {
	workDir, repoDir := behindClone(t)

	rows := pullAllRepos(t, workDir)
	got, ok := rows["work"]
	if !ok {
		t.Fatalf("no row for the clone; rows = %+v", rows)
	}
	if got.Verdict != verdictPulled {
		t.Fatalf("verdict = %q (reason %q, detail %q), want pulled", got.Verdict, got.Reason, got.Detail)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "upstream.txt")); err != nil {
		t.Errorf("upstream file absent after a pulled verdict: %v", err)
	}
}

// The pass is idempotent: the second run is driven, never hand-merged, so what is
// checked is the transition the pass itself produces.
func TestPullAll_SkipsARepoItHasAlreadyPulled(t *testing.T) {
	workDir, _ := behindClone(t)
	if first := pullAllRepos(t, workDir)["work"]; first.Verdict != verdictPulled {
		t.Fatalf("first pass verdict = %q (reason %q, detail %q), want pulled",
			first.Verdict, first.Reason, first.Detail)
	}

	got := pullAllRepos(t, workDir)["work"]
	if got.Verdict != verdictSkipped || got.Reason != reasonUpToDate {
		t.Errorf("second pass verdict/reason = %q/%q, want skipped/up_to_date", got.Verdict, got.Reason)
	}
}

// `--ff-only` refuses a diverged repo, so the pass owes a reason rather than a
// silently un-pulled repo.
func TestPullAll_BlocksADivergedRepoAndNamesTheCommitCount(t *testing.T) {
	workDir, repoDir := behindClone(t)
	writeCommit(t, repoDir, "local.txt", "mine\n", "local work")

	got := pullAllRepos(t, workDir)["work"]
	if got.Verdict != verdictBlocked || got.Reason != reasonDiverged {
		t.Fatalf("verdict/reason = %q/%q, want blocked/diverged", got.Verdict, got.Reason)
	}
	if !strings.Contains(got.Detail, "1 local commit") {
		t.Errorf("detail = %q, want it to name the one local commit", got.Detail)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "upstream.txt")); err == nil {
		t.Error("a blocked repo was pulled anyway")
	}
}

// The reason must name the file, which is why the pass computes the intersection
// instead of letting the pull fail.
func TestPullAll_BlocksWhenALocalEditWouldBeOverwritten(t *testing.T) {
	workDir, repoDir := behindClone(t)
	if err := os.WriteFile(filepath.Join(repoDir, "upstream.txt"), []byte("mine\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := pullAllRepos(t, workDir)["work"]
	if got.Verdict != verdictBlocked || got.Reason != reasonLocalChanges {
		t.Fatalf("verdict/reason = %q/%q, want blocked/local_changes", got.Verdict, got.Reason)
	}
	if !strings.Contains(got.Detail, "upstream.txt") {
		t.Errorf("detail = %q, want it to name upstream.txt", got.Detail)
	}
}

// The case the intersection exists to keep pullable: git fast-forwards happily
// with unrelated work in the tree.
func TestPullAll_PullsWithALocalEditTheIncomingCommitsDoNotTouch(t *testing.T) {
	workDir, repoDir := behindClone(t)
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("edited\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := pullAllRepos(t, workDir)["work"]
	if got.Verdict != verdictPulled {
		t.Fatalf("verdict = %q (reason %q, detail %q), want pulled", got.Verdict, got.Reason, got.Detail)
	}
}

// The pass pre-checks because git's own refusal here names the symptom, not the
// cause.
func TestPullAll_BlocksWhileAnOperationIsInProgress(t *testing.T) {
	workDir, repoDir := behindClone(t)
	gitDir, err := gitCmd(t.Context(), repoDir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatalf("rev-parse: %v", err)
	}
	head, err := gitCmd(t.Context(), repoDir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	if werr := os.WriteFile(filepath.Join(gitDir, "MERGE_HEAD"), []byte(head+"\n"), 0o600); werr != nil {
		t.Fatalf("write MERGE_HEAD: %v", werr)
	}

	got := pullAllRepos(t, workDir)["work"]
	if got.Verdict != verdictBlocked || got.Reason != reasonInProgress {
		t.Errorf("verdict/reason = %q/%q, want blocked/in_progress", got.Verdict, got.Reason)
	}
}

// A status read answers (0, 0) both for no upstream and for being in sync, which
// is why upstreamDivergence reports ok separately.
func TestPullAll_SkipsARepoWithNoUpstream(t *testing.T) {
	skipNoGit(t)
	workDir := t.TempDir()
	repoDir := filepath.Join(workDir, "solo")
	if err := os.Mkdir(repoDir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	initFixtureRepo(t, repoDir)

	got := pullAllRepos(t, workDir)["solo"]
	if got.Verdict != verdictSkipped || got.Reason != reasonNoUpstream {
		t.Errorf("verdict/reason = %q/%q, want skipped/no_upstream", got.Verdict, got.Reason)
	}
}

// A row with no verdict reaches the client as an unclassifiable repo, so the zero
// value must be a real answer. The context is pre-cancelled because that is the
// only way the early return is reachable: a fixture going through the handler
// always reassigns the verdict on its way out, and would pass without it.
func TestPullOne_CarriesAVerdictWhenTheBudgetIsAlreadySpent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	h := newTestHandler(t, t.TempDir())
	got := h.pullOne(ctx, repoEntry{Name: "work", Dir: t.TempDir()}, "")
	if got.Verdict != verdictSkipped || got.Reason != reasonOutOfTime {
		t.Errorf("verdict/reason = %q/%q, want skipped/out_of_time", got.Verdict, got.Reason)
	}
}

// The same invariant one layer out: every discovered repo carries a verdict.
func TestPullAll_EveryRowCarriesAVerdict(t *testing.T) {
	workDir, _ := behindClone(t)
	if err := os.Mkdir(filepath.Join(workDir, "notrepo"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	rows := pullAllRepos(t, workDir)
	if len(rows) == 0 {
		t.Fatal("no rows at all")
	}
	for name, r := range rows {
		if r.Verdict == "" {
			t.Errorf("%s: empty verdict", name)
		}
	}
}

func TestPullAll_RefusesANonPOST(t *testing.T) {
	h := newTestHandler(t, t.TempDir())
	rec := httptest.NewRecorder()
	h.handlePullAll(rec, httptest.NewRequest(http.MethodGet, "/api/git/pull-all", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
}

func TestNameSome_CountsThePathsItDoesNotName(t *testing.T) {
	tests := []struct {
		name  string
		paths []string
		want  string
	}{
		{"one", []string{"a"}, "a"},
		{"at the cap", []string{"a", "b", "c"}, "a, b, c"},
		{"over the cap", []string{"a", "b", "c", "d", "e"}, "a, b, c and 2 more"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := nameSome(tc.paths); got != tc.want {
				t.Errorf("nameSome(%v) = %q, want %q", tc.paths, got, tc.want)
			}
		})
	}
}

func TestPlural_AgreesWithTheCount(t *testing.T) {
	if got := plural(1, "local commit", "local commits"); got != "1 local commit" {
		t.Errorf("plural(1) = %q", got)
	}
	if got := plural(3, "local commit", "local commits"); got != "3 local commits" {
		t.Errorf("plural(3) = %q", got)
	}
}

// A rename's ORIGIN path counts as dirty too, and it arrives as its own NUL field
// rather than in the record the status letters are on.
func TestWorktreeState_TakesBothEndsOfARenameAsDirty(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	writeCommit(t, dir, "old.txt", "content\n", "add old")
	runGit(t, dir, "mv", "old.txt", "new.txt")

	dirty, conflicted, ok := worktreeState(t.Context(), dir)
	if !ok {
		t.Fatal("worktreeState reported the tree unreadable")
	}
	if conflicted {
		t.Error("a rename was reported as a conflict")
	}
	for _, want := range []string{"old.txt", "new.txt"} {
		if _, hit := dirty[want]; !hit {
			t.Errorf("%s missing from the dirty set: %v", want, dirty)
		}
	}
}

// The identity goes in the repo's OWN config because the merge below runs through
// the production exec path, which carries no identity env: on a machine with no
// global git identity the merge would abort at 128 before touching the index, so
// no conflict would exist. `runGit`'s per-invocation identity cannot reach it.
func TestWorktreeState_ReportsARealMergeConflict(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "test")
	writeCommit(t, dir, "shared.txt", "base\n", "base")
	runGit(t, dir, "checkout", "-b", "other")
	writeCommit(t, dir, "shared.txt", "theirs\n", "theirs")
	runGit(t, dir, "checkout", "main")
	writeCommit(t, dir, "shared.txt", "ours\n", "ours")
	out, err := gitCmd(t.Context(), dir, "merge", "other")
	if err == nil {
		t.Fatalf("merge succeeded; the fixture produced no conflict:\n%s", out)
	}
	if runGitOut(t, dir, "ls-files", "-u") == "" {
		t.Fatalf("merge failed without conflicting, so the fixture is not armed:\n%s", out)
	}

	_, conflicted, ok := worktreeState(t.Context(), dir)
	if !ok {
		t.Fatal("worktreeState reported the tree unreadable")
	}
	if !conflicted {
		t.Error("a conflicted index was not reported as conflicted")
	}
}

// A both-added conflict is the case a per-side letter parse loses: git's short
// format spells it `AA` with no U on either side, while porcelain v2 gives an
// unmerged path its own record type. The repo-config identity below is the same
// requirement as TestWorktreeState_ReportsARealMergeConflict.
func TestWorktreeState_ReportsABothAddedConflict(t *testing.T) {
	skipNoGit(t)
	dir := t.TempDir()
	initFixtureRepo(t, dir)
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "test")
	runGit(t, dir, "checkout", "-b", "other")
	writeCommit(t, dir, "added.txt", "theirs\n", "theirs adds it")
	runGit(t, dir, "checkout", "main")
	writeCommit(t, dir, "added.txt", "ours\n", "ours adds it")
	out, err := gitCmd(t.Context(), dir, "merge", "other")
	if err == nil {
		t.Fatalf("merge succeeded; the fixture produced no conflict:\n%s", out)
	}
	if runGitOut(t, dir, "ls-files", "-u") == "" {
		t.Fatalf("merge failed without conflicting, so the fixture is not armed:\n%s", out)
	}

	dirty, conflicted, ok := worktreeState(t.Context(), dir)
	if !ok {
		t.Fatal("worktreeState reported the tree unreadable")
	}
	if !conflicted {
		t.Error("a both-added conflict was not reported as conflicted")
	}
	if _, hit := dirty["added.txt"]; !hit {
		t.Errorf("the conflicted path is missing from the dirty set: %v", dirty)
	}
}

// A repository whose tree is not the one the page showed is never pulled: a stale or missing
// snapshot blocks it.
func TestPullAll_BlocksARepoWhoseTreeIsNotTheOneShown(t *testing.T) {
	workDir, repoDir := behindClone(t)
	h := newTestHandler(t, workDir)
	st, err := readStatus(t.Context(), repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "unseen.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, snaps := range map[string]map[string]string{"stale": {"work": st.Snapshot}, "missing": {}} {
		got := pullAllWith(t, h, snaps)["work"]
		if got.Verdict != verdictBlocked || got.Reason != reasonStatusChanged {
			t.Errorf("%s: verdict/reason = %q/%q, want blocked/status_changed", name, got.Verdict, got.Reason)
		}
	}
	if head := runGitOut(t, repoDir, "log", "-1", "--format=%s"); strings.Contains(head, "upstream") {
		t.Error("the repository was pulled")
	}
}

// An incoming rename moves a file away from under a local edit: the edit's path is the rename's
// source, which a rename-detecting name list leaves out, so the pre-flight reads both sides.
func TestPullAll_BlocksWhenAnIncomingRenameTakesALocallyEditedFile(t *testing.T) {
	workDir, repoDir := behindClone(t)
	base := filepath.Dir(workDir)
	seed, bare := filepath.Join(base, "src"), filepath.Join(base, "srv.git")
	runGit(t, seed, "mv", "README.md", "moved.md")
	runGit(t, seed, "commit", "-q", "-m", "move readme")
	runGit(t, seed, "push", "-q", bare, "HEAD:main")
	runGit(t, bare, "update-server-info")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := pullAllRepos(t, workDir)["work"]
	if got.Verdict != verdictBlocked || got.Reason != reasonLocalChanges || !strings.Contains(got.Detail, "README.md") {
		t.Fatalf("verdict/reason/detail = %q/%q/%q, want blocked/local_changes naming README.md", got.Verdict, got.Reason, got.Detail)
	}
	if b, _ := os.ReadFile(filepath.Join(repoDir, "README.md")); string(b) != "mine\n" {
		t.Errorf("README.md = %q, want the edit kept", b)
	}
}

// A path that is not valid UTF-8 is named in the refusal escaped, not as U+FFFD.
func TestNameSome_EscapesAPathJSONCannotCarry(t *testing.T) {
	if got := nameSome([]string{"bad\xff"}); !strings.Contains(got, `\xff`) {
		t.Errorf("nameSome = %q, want the byte escaped", got)
	}
}

// behindCloneTrackingAnIgnoredFile is behindClone whose incoming commit starts tracking local.env,
// a file the clone ignores and holds its own copy of.
func behindCloneTrackingAnIgnoredFile(t *testing.T) (workDir, repoDir, head string) {
	t.Helper()
	skipNoGit(t)
	base := t.TempDir()
	remote := serveFixtureRepo(t, base)
	seed := filepath.Join(base, "src")
	bare := filepath.Join(base, "srv.git")
	workDir = filepath.Join(base, "ws")
	if err := os.Mkdir(workDir, 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, workDir, "clone", "-q", remote, "work")
	repoDir = filepath.Join(workDir, "work")
	if err := os.WriteFile(filepath.Join(repoDir, ".git", "info", "exclude"), []byte("local.env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, repoDir, "local.env", "mine\n")
	head = runGitOut(t, repoDir, "rev-parse", "HEAD")
	writeCommit(t, seed, "local.env", "theirs\n", "track local.env")
	runGit(t, seed, "push", "-q", bare, "HEAD:main")
	runGit(t, bare, "update-server-info")
	return workDir, repoDir, head
}

// Neither Pull nor Pull all writes over a file the clone ignores: its bytes and HEAD stay.
func TestPull_KeepsAnIgnoredFileTheIncomingCommitTracks(t *testing.T) {
	check := func(t *testing.T, repoDir, head string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(repoDir, "local.env")); string(b) != "mine\n" {
			t.Errorf("local.env = %q, want the local copy kept", b)
		}
		if now := runGitOut(t, repoDir, "rev-parse", "HEAD"); now != head {
			t.Errorf("HEAD moved to %s, want %s", now, head)
		}
	}
	t.Run("pull", func(t *testing.T) {
		workDir, repoDir, head := behindCloneTrackingAnIgnoredFile(t)
		h := newTestHandler(t, workDir)
		got := postClaim(t, h.handlePull, "/api/git/pull", map[string]any{"repo": "work", "snapshot": snapshotOf(t, repoDir)})
		if !strings.Contains(got, `"error"`) {
			t.Errorf("pull: %s, want a refusal", got)
		}
		check(t, repoDir, head)
	})
	t.Run("pull all", func(t *testing.T) {
		workDir, repoDir, head := behindCloneTrackingAnIgnoredFile(t)
		row := pullAllRepos(t, workDir)["work"]
		if row.Verdict == verdictPulled {
			t.Errorf("verdict = pulled, want the pull refused")
		}
		check(t, repoDir, head)
	})
}

// Two Pull all presses with different claims never share a pass: a stale claim is refused even
// while a fresh one for the same repository is being pulled.
func TestClaimsKey_SeparatesDifferentClaims(t *testing.T) {
	a := claimsKey(map[string]string{"x": "1", "y": "2"})
	if b := claimsKey(map[string]string{"y": "2", "x": "1"}); a != b {
		t.Errorf("the same claims in another order keyed %q and %q", a, b)
	}
	if c := claimsKey(map[string]string{"x": "1", "y": "3"}); a == c {
		t.Error("different claims keyed alike")
	}
	if d := claimsKey(map[string]string{"x1": "", "y": "2"}); a == d {
		t.Error("a name and a claim split differently keyed alike")
	}
}

// A branch read the pass's ended time cut short is out of time, not a detached head.
func TestPullOne_ARepositoryWhoseFetchUsesUpItsTimeIsOutOfTime(t *testing.T) {
	workDir, repoDir := behindClone(t)
	h := newTestHandler(t, workDir)
	snapshot := snapshotOf(t, repoDir)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	// pullOne's fetch joins this one, which ends only once the pass's time is up.
	inFlight := make(chan struct{})
	go h.fetchFlight.Do(repoDir, func() (any, error) {
		close(inFlight)
		<-ctx.Done()
		return nil, nil
	})
	<-inFlight
	got := h.pullOne(ctx, repoEntry{Name: "work", Dir: repoDir}, snapshot)
	if got.Verdict != verdictSkipped || got.Reason != reasonOutOfTime {
		t.Errorf("verdict/reason = %q/%q, want skipped/out_of_time", got.Verdict, got.Reason)
	}
}

// A repository whose lock another writer holds past the pass's budget is reported out of time,
// never pulled late.
func TestPullOne_GivesUpOnAHeldLock(t *testing.T) {
	workDir, repoDir := behindClone(t)
	h := newTestHandler(t, workDir)
	unlock, err := h.locks.lockContext(t.Context(), repoDir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	got := h.pullOne(ctx, repoEntry{Name: "work", Dir: repoDir}, snapshotOf(t, repoDir))
	if got.Verdict != verdictSkipped || got.Reason != reasonOutOfTime {
		t.Errorf("verdict/reason = %q/%q, want skipped/out_of_time", got.Verdict, got.Reason)
	}
}
