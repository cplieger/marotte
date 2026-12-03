package git

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"golang.org/x/sync/singleflight"
)

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dir := h.repoDir(repoFromQuery(r))
	if !IsRepo(ctx, dir) {
		httpserver.WriteJSON(w, gitStatusResp{IsRepo: false, Files: []gitFile{}})
		return
	}
	st := collectStatus(ctx, dir, h.timeouts, &h.fetchFlight, r.URL.Query().Get("quick") == "")
	httpserver.WriteJSON(w, st)
}

// doFetch=false skips the network fetch for the dashboard. The fetch runs BEFORE status, so
// ahead/behind is measured against the refreshed remote ref.
func collectStatus(ctx context.Context, dir string, timeouts gitTimeouts, fetchFlight *singleflight.Group, doFetch bool) gitStatusResp {
	if !IsRepo(ctx, dir) {
		return gitStatusResp{IsRepo: false, Files: []gitFile{}}
	}
	st := gitStatusResp{IsRepo: true}
	if rem, err := gitCmd(ctx, dir, subRemote, "get-url", remoteOrigin); err == nil {
		st.Remote = clientLine(rem)
	}
	if doFetch {
		fetchStatus(ctx, dir, timeouts.Fetch, fetchFlight)
	}
	// A failed status leaves the zero counts, so one wedged repository cannot blank
	// the dashboard; readStatus still reports the branch, read off .git/HEAD.
	ps, err := readStatus(ctx, dir)
	st.Unreadable = err != nil
	st.Snapshot = ps.Snapshot
	st.Branch = ps.Branch
	st.Ahead = ps.Ahead
	st.Behind = ps.Behind
	st.Stashes = ps.Stashes
	if ps.Stashes > 0 {
		st.Stash = stashTip(ctx, dir)
	}
	st.Files, st.Unlisted = clientFiles(ps.Files)
	st.HasDirty = len(ps.Files) > 0
	return st
}

// discardConflicted takes unmerged paths back to HEAD: one HEAD has is checked out from HEAD,
// which also clears its unmerged index entries; one HEAD lacks (added on one side, or deleted by
// us) is dropped from the index, then removed from the worktree, with -x since our ignore rules may
// cover it once it is out of the index. It answers each failure.
func discardConflicted(ctx context.Context, dir string, paths []string) []string {
	var inHEAD, notInHEAD []string
	for _, p := range paths {
		if _, err := gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", refHEAD+":"+p); err == nil {
			inHEAD = append(inHEAD, p)
		} else {
			notInHEAD = append(notInHEAD, p)
		}
	}
	var errs []string
	run := func(what string, args ...string) bool {
		out, err := gitCmd(ctx, dir, args...)
		if err != nil {
			slog.Warn("git discard conflicted path failed", "step", what, "count", len(paths), "error", err, "out", logField(out))
			errs = append(errs, what+": "+cmdFailure(out, err))
		}
		return err == nil
	}
	if len(inHEAD) > 0 {
		run(subCheckout, append([]string{subCheckout, refHEAD, "--"}, literalPaths(inHEAD)...)...)
	}
	if len(notInHEAD) > 0 && run(subReset, append([]string{subReset, "-q", refHEAD, "--"}, literalPaths(notInHEAD)...)...) {
		run(subClean, append([]string{subClean, "-f", "-x", "--"}, literalPaths(notInHEAD)...)...)
	}
	return errs
}

// literalPaths marks each repository path as a literal pathspec, so a name such as '*.txt' matches
// only itself. Per argument, not GIT_LITERAL_PATHSPECS: git hands its environment to the
// repository's hooks, whose own globs would then match nothing.
func literalPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = ":(literal)" + p
	}
	return out
}

// unlisted reports whether f's path, or its rename origin, is not valid UTF-8, which JSON cannot carry.
func unlisted(f gitFile) bool {
	return !utf8.ValidString(f.Path) || !utf8.ValidString(f.OrigPath)
}

// unlistedCounts are the changed paths a status leaves out of Files, counted as distinct paths.
type unlistedCounts struct {
	// Paths is every left-out path once, whichever sides of the index it changed on.
	Paths int `json:"paths"`
	// Staged is those with a staged change, which a commit writes.
	Staged int `json:"staged"`
	// Tracked is those with a change to a tracked file, which Stash saves.
	Tracked int `json:"tracked"`
}

// clientFiles is files without the rows whose path is not valid UTF-8, with counts of the paths it
// left out, nil when none. JSON would carry such a path as the U+FFFD spelling a valid sibling can
// hold, so an action on its row would reach that sibling. listed is never nil: the wire contract
// is a non-nullable array, and the Changes tab's `for (const f of r.files)` throws on `null`.
func clientFiles(files []gitFile) (listed []gitFile, left *unlistedCounts) {
	if !slices.ContainsFunc(files, unlisted) {
		// Every path is listable, which is every repository but a rare one: no copy, no counts.
		if files == nil {
			files = []gitFile{}
		}
		return files, nil
	}
	listed = make([]gitFile, 0, len(files))
	paths, staged, tracked := map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}
	for _, f := range files {
		if !unlisted(f) {
			listed = append(listed, f)
			continue
		}
		paths[f.Path] = struct{}{}
		if f.Staged {
			staged[f.Path] = struct{}{}
		}
		if f.Status != "?" {
			tracked[f.Path] = struct{}{}
		}
	}
	return listed, &unlistedCounts{Paths: len(paths), Staged: len(staged), Tracked: len(tracked)}
}

// fetchStatus runs a best-effort `git fetch --quiet`, deduped per-dir. A failure is
// logged at debug and ignored: a status read must not fail on an unreachable remote.
func fetchStatus(ctx context.Context, dir string, timeout time.Duration, fetchFlight *singleflight.Group) {
	fetchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, _, _ = fetchFlight.Do(dir, func() (any, error) {
		if out, err := gitCmd(fetchCtx, dir, "fetch", "--quiet"); err != nil {
			slog.Debug("git fetch during status failed", "repo", logsafe.Field(dir), "error", logsafe.Field(err.Error()), "out", logField(out))
		}
		return nil, nil
	})
}

func (h *Handler) handleStage(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		repoBody

		Files []string `json:"files"`
	}
	if !decodePostBody(w, r, &body, "bad request") {
		return
	}
	files, perr := sanitizeRepoPaths(body.Files)
	if perr != nil {
		httpreply.BadRequest(w, perr.Error())
		return
	}
	dir := h.repoDir(body.Repo)
	defer h.locks.lock(dir)()
	slog.Info("git stage", "repo", body.Repo, "files", len(files))
	args := append([]string{subAdd, "--"}, literalPaths(files)...)
	if out, err := gitCmd(r.Context(), dir, args...); err != nil {
		httpserver.WriteJSON(w, httpreply.ErrorJSON(clientBlock(out)))
		return
	}
	httpserver.OK(w)
}

func (h *Handler) handleUnstage(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		repoBody

		Files []string `json:"files"`
	}
	if !decodePostBody(w, r, &body, "bad request") {
		return
	}
	files, perr := sanitizeRepoPaths(body.Files)
	if perr != nil {
		httpreply.BadRequest(w, perr.Error())
		return
	}
	dir := h.repoDir(body.Repo)
	defer h.locks.lock(dir)()
	slog.Info("git unstage", "repo", body.Repo, "files", len(files))
	args := append([]string{subReset, refHEAD, "--"}, literalPaths(files)...)
	if out, err := gitCmd(r.Context(), dir, args...); err != nil {
		httpserver.WriteJSON(w, httpreply.ErrorJSON(clientBlock(out)))
		return
	}
	httpserver.OK(w)
}

func (h *Handler) handleDiscard(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		claimBody

		Files []string `json:"files"`
	}
	if !decodePostBody(w, r, &body, "files required") {
		return
	}
	if len(body.Files) == 0 {
		httpreply.BadRequest(w, "files required")
		return
	}
	files, perr := sanitizeRepoPaths(body.Files)
	if perr != nil {
		httpreply.BadRequest(w, perr.Error())
		return
	}
	ctx := r.Context()
	dir := h.repoDir(body.Repo)
	defer h.locks.lock(dir)()
	if !claimStatus(ctx, dir, body.Snapshot) {
		writeStatusChanged(w)
		return
	}
	// Only the unstaged side goes, as the page's confirm says: `checkout --` restores the worktree
	// from the index, so a staged change, a staged rename the page cannot list included, stays.
	tracked, untracked, conflicted := splitTrackedUntracked(ctx, dir, files)
	slog.Info("git discard", "repo", body.Repo, "tracked_count", len(tracked), "untracked_count", len(untracked),
		"conflicted_count", len(conflicted))
	var errs []string
	if len(conflicted) > 0 {
		errs = append(errs, discardConflicted(ctx, dir, conflicted)...)
	}
	if len(tracked) > 0 {
		args := append([]string{subCheckout, "--"}, literalPaths(tracked)...)
		if out, err := gitCmd(ctx, dir, args...); err != nil {
			slog.Warn("git discard checkout failed", "repo", body.Repo, "count", len(tracked), "error", err, "out", logField(out))
			errs = append(errs, subCheckout+": "+cmdFailure(out, err))
		}
	}
	if len(untracked) > 0 {
		args := append([]string{subClean, "-fd", "--"}, literalPaths(untracked)...)
		if out, err := gitCmd(ctx, dir, args...); err != nil {
			slog.Warn("git discard clean failed", "repo", body.Repo, "count", len(untracked), "error", err, "out", logField(out))
			errs = append(errs, subClean+": "+cmdFailure(out, err))
		}
	}
	if len(errs) > 0 {
		httpserver.WriteJSON(w, httpreply.ErrorJSON(clientBlock(strings.Join(errs, "\n"))))
		return
	}
	httpserver.OK(w)
}
