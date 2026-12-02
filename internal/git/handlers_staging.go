package git

import (
	"context"
	"log/slog"
	"net/http"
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
	ps, _ := readStatus(ctx, dir)
	st.Branch = ps.Branch
	st.Ahead = ps.Ahead
	st.Behind = ps.Behind
	st.Stashes = ps.Stashes
	st.Files, st.UnlistedStaged, st.UnlistedUnstaged = clientFiles(ps.Files)
	st.HasDirty = len(ps.Files) > 0
	return st
}

// clientFiles is files without the rows whose path is not valid UTF-8, with how many distinct
// paths it left out on each side of the index. JSON would carry such a path as the U+FFFD
// spelling a valid sibling can hold, so an action on its row would reach that sibling. Never nil:
// the wire contract is a non-nullable array, and the Changes tab's `for (const f of r.files)`
// throws on `null`.
func clientFiles(files []gitFile) (listed []gitFile, staged, unstaged int) {
	listed = make([]gitFile, 0, len(files))
	left := map[bool]map[string]struct{}{true: {}, false: {}}
	for _, f := range files {
		if utf8.ValidString(f.Path) && utf8.ValidString(f.OrigPath) {
			listed = append(listed, f)
			continue
		}
		left[f.Staged][f.Path] = struct{}{}
	}
	return listed, len(left[true]), len(left[false])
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
	slog.Info("git stage", "repo", body.Repo, "files", len(files))
	args := append([]string{subAdd, "--"}, files...)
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
	slog.Info("git unstage", "repo", body.Repo, "files", len(files))
	args := append([]string{subReset, refHEAD, "--"}, files...)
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
		repoBody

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
	// Unstage first: `checkout --` restores the worktree FROM THE INDEX, so a staged
	// modification survives the discard and a staged NEW file makes checkout error.
	if out, err := gitCmd(ctx, dir, append([]string{subReset, "-q", refHEAD, "--"}, files...)...); err != nil {
		slog.Debug("git discard: reset before discard failed (continuing)",
			"repo", body.Repo, "error", err, "out", logField(out))
	}
	tracked, untracked := splitTrackedUntracked(ctx, dir, files)
	slog.Info("git discard", "repo", body.Repo, "tracked_count", len(tracked), "untracked_count", len(untracked))
	var errs []string
	if len(tracked) > 0 {
		args := append([]string{subCheckout, "--"}, tracked...)
		if out, err := gitCmd(ctx, dir, args...); err != nil {
			slog.Warn("git discard checkout failed", "repo", body.Repo, "count", len(tracked), "error", err, "out", logField(out))
			errs = append(errs, subCheckout+": "+cmdFailure(out, err))
		}
	}
	if len(untracked) > 0 {
		args := append([]string{subClean, "-fd", "--"}, untracked...)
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
