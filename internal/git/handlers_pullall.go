package git

// The Pull-all pass. Server-side rather than a client fan-out over handlePull
// because "is a fast-forward safe here" must be atomic with the pull it guards,
// or the tree changes between the answer and the action.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/procgroup"
	"golang.org/x/sync/errgroup"
)

// pullVerdict names what the pass did to one repository: pulled, blocked (the
// pre-flight refused), failed (git refused, Detail carries its words) or skipped
// (nothing to do). Exhaustive, so the client needs no residual bucket.
type pullVerdict string

const (
	verdictPulled  pullVerdict = "pulled"
	verdictBlocked pullVerdict = "blocked"
	verdictFailed  pullVerdict = "failed"
	verdictSkipped pullVerdict = "skipped"
)

// Reasons a repository was left alone. The blocked set is ordered by severity:
// the first hazard that holds is the one reported, so no repo carries two.
const (
	reasonInProgress   = "in_progress"   // a merge, rebase, cherry-pick or revert is underway
	reasonConflict     = "conflict"      // the index holds unmerged entries
	reasonUnreadable   = "unreadable"    // the working tree could not be read
	reasonDiverged     = "diverged"      // local commits are not on the upstream
	reasonLocalChanges = "local_changes" // a locally-changed path the incoming commits rewrite
	// reasonStatusChanged: the tree is not the one the page showed (onClaim).
	reasonStatusChanged = codeStatusChanged

	reasonNotARepo     = "not_a_repo"
	reasonDetachedHead = "detached_head"
	reasonNoUpstream   = "no_upstream"
	reasonUpToDate     = "up_to_date"
	reasonOutOfTime    = "out_of_time"
)

type pullResult struct {
	Repo    string      `json:"repo"`
	Verdict pullVerdict `json:"verdict"`
	Reason  string      `json:"reason,omitempty"`
	Detail  string      `json:"detail,omitempty"`
}

// pullAllBudget bounds the whole pass, perRepoPullBudget each repository, and minPullBudget is what
// a pull needs before it may START: a `git merge --ff-only` killed mid-checkout leaves a
// half-updated worktree and maybe an index.lock, so a repository the remaining budget cannot cover
// is reported, not started.
const (
	pullAllBudget     = 25 * time.Second
	perRepoPullBudget = 20 * time.Second
	minPullBudget     = 8 * time.Second
)

// handlePullAll fetches every repository, fast-forwards the ones where that is
// safe, and reports why it left the others alone. Singleflighted, so two presses
// join one pass, and detached from the request context because a client that
// navigates away mid-pass must not SIGKILL a pull inside its checkout.
func (h *Handler) handlePullAll(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	// Each repository's snapshot, as the page rendered it: a repository is pulled only when its
	// tree is still that one (onClaim), so a change the page did not show is never pulled over.
	var body struct {
		Snapshots map[string]string `json:"snapshots"`
	}
	if !decodePostBodyOptional(w, r, &body) {
		return
	}
	// Only presses with the same claims join one pass: each caller's verdicts answer its own claims.
	v, _, _ := h.pullFlight.Do(claimsKey(body.Snapshots), func() (any, error) {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), pullAllBudget)
		defer cancel()
		repos := h.cachedDiscoverRepos(sctx)
		results := make([]pullResult, len(repos))
		g, gctx := errgroup.WithContext(sctx)
		g.SetLimit(8)
		for i, e := range repos {
			g.Go(func() error {
				rctx, rcancel := context.WithTimeout(gctx, perRepoPullBudget)
				defer rcancel()
				results[i] = h.pullOne(rctx, e, body.Snapshots[e.Name])
				return nil
			})
		}
		_ = g.Wait()
		return results, nil
	})
	results, _ := v.([]pullResult)
	// Treated as read-only by every singleflight sharer.
	httpserver.WriteJSON(w, map[string]any{jsonKeyRepos: results})
}

// checkedOutBranch is dir's checked-out branch, or why pullOne skips it: a read that ctx ended is out of time, not a
// detached head.
func checkedOutBranch(ctx context.Context, dir string) (branch, reason string) {
	branch, err := gitCmd(ctx, dir, subBranch, "--show-current")
	switch {
	case ctx.Err() != nil:
		return "", reasonOutOfTime
	case err != nil || branch == "":
		return "", reasonDetachedHead
	}
	return branch, ""
}

// Every exit carries a verdict, so the zero value is out_of_time rather than empty.
func (h *Handler) pullOne(ctx context.Context, e repoEntry, snapshot string) pullResult {
	res := pullResult{Repo: e.Name, Verdict: verdictSkipped, Reason: reasonOutOfTime}
	if ctx.Err() != nil {
		return res
	}
	if !IsRepo(ctx, e.Dir) {
		res.Reason = reasonNotARepo
		return res
	}
	// Fetch first, or `behind` is whatever the last poll saw. Shares the
	// per-directory singleflight with the status fan-out, so Pull all straight
	// after Refresh costs one fetch.
	fetchStatus(ctx, e.Dir, h.timeouts.Fetch, &h.fetchFlight)

	branch, reason := checkedOutBranch(ctx, e.Dir)
	if reason != "" {
		res.Reason = reason
		return res
	}
	ahead, behind, ok := upstreamDivergence(ctx, e.Dir)
	if !ok {
		res.Reason = reasonNoUpstream
		return res
	}
	if behind == 0 {
		res.Reason = reasonUpToDate
		return res
	}
	// Re-checked here because the reads below report failure as a REASON, so a
	// cancelled read would otherwise look like a property of the repo.
	if ctx.Err() != nil {
		res.Reason = reasonOutOfTime
		return res
	}
	unlock, lerr := h.locks.lockContext(ctx, e.Dir)
	if lerr != nil {
		res.Reason = reasonOutOfTime
		return res
	}
	defer unlock()
	// The commit the fetch above brought, merged as itself: no second fetch moves it after the
	// checks below.
	oid, ok := upstreamCommit(ctx, e.Dir)
	if !ok {
		res.Reason = reasonNoUpstream
		return res
	}
	var verdict *pullResult
	out, refused, err := onClaim(ctx, e.Dir, snapshot, func(*porcelainStatus) (string, error) {
		if blocker := preflight(ctx, e.Dir, branch, ahead, oid); blocker != nil {
			verdict = blocker
			return "", nil
		}
		// ctx carries the earliest of the pass's and this repository's deadlines.
		deadline, _ := ctx.Deadline()
		budget := min(time.Until(deadline), h.timeouts.Push)
		if budget < minPullBudget {
			verdict = &pullResult{Verdict: verdictSkipped, Reason: reasonOutOfTime}
			return "", nil
		}
		slog.Info("git pull-all: pulling", "repo", logsafe.Field(e.Name), "behind", behind)
		return fastForwardTo(ctx, budget, e.Dir, oid)
	})
	switch {
	case refused:
		return pullResult{Repo: e.Name, Verdict: verdictBlocked, Reason: reasonStatusChanged, Detail: statusChangedText}
	case err != nil:
		return pullResult{Repo: e.Name, Verdict: verdictFailed, Detail: clientBlock(cmdFailure(out, err))}
	case verdict != nil:
		verdict.Repo = e.Name
		return *verdict
	}
	return pullResult{Repo: e.Name, Verdict: verdictPulled}
}

// preflight judges whether a fast-forward is safe in a repository already behind, returning the
// blocking verdict or nil, most severe first. `git merge --ff-only` would refuse these too, but its
// message names the symptom, not the cause.
func preflight(ctx context.Context, dir, branch string, ahead int, oid string) *pullResult {
	if operationInProgress(ctx, dir) {
		return blocked(reasonInProgress, "A merge, rebase or cherry-pick is in progress here.")
	}
	dirty, conflicted, ok := worktreeState(ctx, dir)
	if !ok {
		return blocked(reasonUnreadable, "The working tree could not be read.")
	}
	if conflicted {
		return blocked(reasonConflict, "The index holds unresolved conflicts.")
	}
	if ahead > 0 {
		commits := plural(ahead, "local commit", "local commits")
		return blocked(reasonDiverged,
			fmt.Sprintf("%s has %s the upstream does not, so there is no fast-forward.", branch, commits))
	}
	incoming, iok := incomingFiles(ctx, dir, oid)
	if !iok {
		return blocked(reasonUnreadable, "The incoming changes could not be read.")
	}
	if clash := overlap(dirty, incoming); len(clash) > 0 {
		return blocked(reasonLocalChanges,
			fmt.Sprintf("Local changes to %s would be overwritten.", nameSome(clash)))
	}
	return nil
}

// The caller fills in Repo.
func blocked(reason, detail string) *pullResult {
	return &pullResult{Verdict: verdictBlocked, Reason: reason, Detail: detail}
}

// Ok is false when the branch tracks nothing. Asks rev-list rather than the shared status call
// because porcelain v2 omits the ahead/behind header for an untracked branch, so a status read
// answers (0, 0) for both that and being in sync.
func upstreamDivergence(ctx context.Context, dir string) (ahead, behind int, ok bool) {
	out, err := gitCmd(ctx, dir, "rev-list", "--left-right", "--count", "HEAD...@{upstream}")
	if err != nil {
		return 0, 0, false
	}
	parts := strings.Fields(out)
	if len(parts) != 2 {
		return 0, 0, false
	}
	a, aerr := strconv.Atoi(parts[0])
	b, berr := strconv.Atoi(parts[1])
	if aerr != nil || berr != nil {
		return 0, 0, false
	}
	return a, b, true
}

var inProgressMarkers = []string{
	"MERGE_HEAD",
	"CHERRY_PICK_HEAD",
	"REVERT_HEAD",
	"rebase-merge",
	"rebase-apply",
}

// operationInProgress reports whether a merge, rebase, cherry-pick or revert has
// stopped part-way in dir. Reads the markers out of --absolute-git-dir, not
// dir/.git, because a worktree's and a submodule's .git is a FILE pointing
// elsewhere. A non-absolute answer is refused rather than joined.
func operationInProgress(ctx context.Context, dir string) bool {
	gitDir, err := gitCmd(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil || !filepath.IsAbs(gitDir) {
		return false
	}
	for _, name := range inProgressMarkers {
		if _, serr := os.Stat(filepath.Join(gitDir, name)); serr == nil { // #nosec G703 -- gitDir is git's own answer for a dir resolved through repoDir; the name is a package constant and no content is read
			return true
		}
	}
	return false
}

// worktreeState answers both pre-flight questions off ONE status read: whether the index holds a
// merge conflict (v2's unmerged record type), and which paths carry a local change.
func worktreeState(ctx context.Context, dir string) (dirty map[string]struct{}, conflicted, ok bool) {
	st, err := readStatus(ctx, dir)
	if err != nil {
		// Fail closed: a tree whose status could not be read is not a clean one.
		return nil, false, false
	}
	dirty = make(map[string]struct{}, len(st.Files))
	for _, f := range st.Files {
		dirty[f.Path] = struct{}{}
		if f.OrigPath != "" {
			dirty[f.OrigPath] = struct{}{}
		}
	}
	return dirty, st.Conflicted, true
}

// Only meaningful when HEAD is strictly behind. --no-textconv stops a repo-supplied textconv
// PROGRAM being run, which --name-only alone does not.
func incomingFiles(ctx context.Context, dir, oid string) (map[string]struct{}, bool) {
	// Raw stdout, never trimmed, since a path may start or end with a space; --no-renames, so a
	// rename names its source too, which is the path a local edit sits on.
	raw, err := gitExec(ctx, dir, subDiff, "--no-textconv", "--no-renames", "--name-only", "-z", "HEAD.."+oid).Output()
	if err = procgroup.WaitErr(err); err != nil {
		return nil, false
	}
	files := make(map[string]struct{})
	for p := range strings.SplitSeq(string(raw), "\x00") {
		if p != "" {
			files[p] = struct{}{}
		}
	}
	return files, true
}

// overlap returns the paths present in both sets, sorted so reported names do
// not reshuffle between passes over an unchanged tree.
func overlap(dirty, incoming map[string]struct{}) []string {
	var both []string
	for p := range dirty {
		if _, hit := incoming[p]; hit {
			both = append(both, p)
		}
	}
	slices.Sort(both)
	return both
}

// maxNamedPaths bounds how many paths a blocked detail names: enough to
// recognise what is in the way, short of a banner nobody reads.
const maxNamedPaths = 3

func nameSome(paths []string) string {
	shown := make([]string, 0, min(len(paths), maxNamedPaths))
	for _, p := range paths[:min(len(paths), maxNamedPaths)] {
		// A path JSON cannot carry is shown escaped, so the reader sees which bytes it holds.
		if !utf8.ValidString(p) {
			p = strconv.Quote(p)
		}
		shown = append(shown, p)
	}
	if len(paths) <= maxNamedPaths {
		return strings.Join(shown, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(shown, ", "), len(paths)-maxNamedPaths)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// claimsKey names a Pull all's claims, the same for the same map whatever its order.
func claimsKey(snapshots map[string]string) string {
	names := slices.Sorted(maps.Keys(snapshots))
	sum := sha256.New()
	for _, n := range names {
		_, _ = fmt.Fprintf(sum, "%d:%s%d:%s", len(n), n, len(snapshots[n]), snapshots[n])
	}
	return "pull-all:" + hex.EncodeToString(sum.Sum(nil))
}
