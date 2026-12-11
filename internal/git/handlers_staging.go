package git

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/httpserver/v3"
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

// conflictPlan is how Discard takes each conflicted path back to HEAD: one HEAD has as a file is
// checked out from HEAD, which also clears its unmerged index entries; one HEAD lacks (added on
// one side, or deleted by us) is dropped from the index, then its file removed.
type conflictPlan struct {
	inHEAD, notInHEAD []string
}

// planConflicted plans the discard of files, and refuses every path whose discard would be no
// single-file write: a submodule, a directory in the worktree, or something other than a file
// in HEAD. A refusal names the path; nothing has changed when there is one.
func planConflicted(ctx context.Context, dir string, files []gitFile) (plan conflictPlan, refused []string) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return plan, []string{"cannot open the repository: " + err.Error()}
	}
	defer func() { _ = root.Close() }()
	for _, f := range files {
		if f.submodule {
			refused = append(refused, f.Path+" is a submodule; resolve its conflict in a shell")
			continue
		}
		if why := leafRefusal(root, f.Path); why != "" {
			refused = append(refused, why)
			continue
		}
		oid, found, err := headEntry(ctx, dir, f.Path)
		switch {
		case err != nil:
			refused = append(refused, "cannot read "+f.Path+" in HEAD: "+err.Error())
		case !found:
			plan.notInHEAD = append(plan.notInHEAD, f.Path)
		case !isBlob(ctx, dir, oid):
			refused = append(refused, "the last commit holds a directory or submodule at "+f.Path+"; resolve it in a shell")
		default:
			plan.inHEAD = append(plan.inHEAD, f.Path)
		}
	}
	return plan, refused
}

// leafRefusal is why the worktree entry at p is no file Discard may replace or remove, "" when it
// is a file, a symlink or absent. The walk refuses a symlinked folder on the way.
func leafRefusal(root *os.Root, p string) string {
	parent, base, err := filesafe.OpenParentInRoot(root, p)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		return "cannot reach " + p + ": " + err.Error()
	}
	defer func() { _ = parent.Close() }()
	fi, err := parent.Lstat(base)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ""
	case err != nil:
		return "cannot read " + p + ": " + err.Error()
	case fi.IsDir():
		return p + " is a folder now; resolve its conflict in a shell"
	}
	return ""
}

// headEntry is the object HEAD holds at p. found is false only when git answers that HEAD has no
// such path; any other failure is an error, never a missing path.
func headEntry(ctx context.Context, dir, p string) (oid string, found bool, err error) {
	out, err := gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", refHEAD+":"+p)
	if err == nil {
		return out, true, nil
	}
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	// --verify --quiet exits 1 with no output for a name that resolves to nothing.
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == 1 && out == "" {
		return "", false, nil
	}
	return "", false, err
}

func isBlob(ctx context.Context, dir, oid string) bool {
	_, err := gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", oid+"^{blob}")
	return err == nil
}

// run carries out the plan and answers each failure.
func (plan conflictPlan) run(ctx context.Context, dir string) []string {
	var errs []string
	run := func(what string, args ...string) bool {
		out, err := gitCmd(ctx, dir, args...)
		if err != nil {
			slog.Warn("git discard conflicted path failed", "step", what, "error", err, "out", logField(out))
			errs = append(errs, what+": "+cmdFailure(out, err))
		}
		return err == nil
	}
	if len(plan.inHEAD) > 0 {
		run(subCheckout, append([]string{subCheckout, refHEAD, "--"}, literalPaths(plan.inHEAD)...)...)
	}
	if len(plan.notInHEAD) == 0 || !run(subReset, append([]string{subReset, "-q", refHEAD, "--"}, literalPaths(plan.notInHEAD)...)...) {
		return errs
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return append(errs, "remove: "+err.Error())
	}
	defer func() { _ = root.Close() }()
	for _, p := range plan.notInHEAD {
		if err := removeLeaf(root, p); err != nil {
			slog.Warn("git discard conflicted path: remove failed", "error", err)
			errs = append(errs, "remove "+p+": "+err.Error())
		}
	}
	return errs
}

// removeLeaf removes the file or symlink at p through its pinned parent, never a folder: one put
// there since the plan was made is refused, so nothing inside it goes.
func removeLeaf(root *os.Root, p string) error {
	parent, base, err := filesafe.OpenParentInRoot(root, p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	fi, err := parent.Lstat(base)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case fi.IsDir():
		return errors.New("it is a folder now")
	}
	return parent.Remove(base)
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
	// git given no pathspec acts on the whole index.
	if len(files) == 0 {
		httpreply.BadRequest(w, "files required")
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	slog.Info("git stage", "repo", body.Repo, "files", len(files))
	args := append([]string{subAdd, "--"}, literalPaths(files)...)
	if out, err := gitCmd(r.Context(), dir, args...); err != nil {
		httpserver.WriteJSON(w, httpreply.ErrorJSON(clientBlock(cmdFailure(out, err))))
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
	// git given no pathspec resets the whole index.
	if len(files) == 0 {
		httpreply.BadRequest(w, "files required")
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	slog.Info("git unstage", "repo", body.Repo, "files", len(files))
	args := append([]string{subReset, refHEAD, "--"}, literalPaths(files)...)
	if out, err := gitCmd(r.Context(), dir, args...); err != nil {
		httpserver.WriteJSON(w, httpreply.ErrorJSON(clientBlock(cmdFailure(out, err))))
		return
	}
	httpserver.OK(w)
}

// discardRun is one Discard's outcome: refused names the paths that stopped it before anything
// changed, errs the steps that failed once it ran.
type discardRun struct {
	errs, refused []string
}

// run discards files' unstaged side as st lists it. Only the unstaged side goes, as the page's
// confirm says: `checkout --` restores the worktree from the index, so a staged change, a staged
// rename the page cannot list included, stays.
func (d *discardRun) run(ctx context.Context, dir string, st *porcelainStatus, files []string) {
	tracked, untracked, conflicted := splitTrackedUntracked(st, files)
	slog.Info("git discard", "tracked_count", len(tracked), "untracked_count", len(untracked),
		"conflicted_count", len(conflicted))
	plan, why := planConflicted(ctx, dir, conflicted)
	if len(why) > 0 {
		d.refused = why
		return
	}
	d.errs = plan.run(ctx, dir)
	step := func(what string, paths []string, args ...string) {
		if len(paths) == 0 {
			return
		}
		args = append(args, literalPaths(paths)...)
		if out, err := gitCmd(ctx, dir, args...); err != nil {
			slog.Warn("git discard step failed", "step", what, "count", len(paths), "error", err, "out", logField(out))
			d.errs = append(d.errs, what+": "+cmdFailure(out, err))
		}
	}
	step(subCheckout, tracked, subCheckout, "--")
	step(subClean, untracked, subClean, "-fd", "--")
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
	if len(files) == 0 {
		httpreply.BadRequest(w, "files required")
		return
	}
	ctx := r.Context()
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	var d discardRun
	_, refused, err := onClaim(ctx, dir, body.Snapshot, func(st *porcelainStatus) (string, error) {
		d.run(ctx, dir, st, files)
		return "", nil
	})
	errs, refusedPaths := d.errs, d.refused
	switch {
	case refused:
		writeStatusChanged(w)
	case err != nil:
		writeCmdResult(w, "", err)
	case len(refusedPaths) > 0:
		httpserver.WriteJSON(w, httpreply.ErrorJSON(clientBlock("Nothing was discarded. "+strings.Join(refusedPaths, "\n"))))
	case len(errs) > 0:
		httpserver.WriteJSON(w, httpreply.ErrorJSON(clientBlock(strings.Join(errs, "\n"))))
	default:
		httpserver.OK(w)
	}
}
