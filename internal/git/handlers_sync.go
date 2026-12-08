package git

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/go/httpserver/v2"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
)

func (h *Handler) handleCommit(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		claimBody

		Message string `json:"message"`
	}
	if !decodePostBody(w, r, &body, "message required") {
		return
	}
	if strings.TrimSpace(body.Message) == "" {
		httpreply.BadRequest(w, "message required")
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	slog.Info("git commit", "repo", body.Repo)
	ctx := r.Context()
	out, refused, err := onClaim(ctx, dir, body.Snapshot, func(*porcelainStatus) (string, error) {
		return gitCmd(ctx, dir, "commit", "-m", body.Message)
	})
	writeClaimResult(w, out, refused, err)
}

// writeClaimResult answers an onClaim action: a refused claim as status_changed, otherwise git's
// result.
func writeClaimResult(w http.ResponseWriter, out string, refused bool, err error) {
	if refused {
		writeStatusChanged(w)
		return
	}
	writeCmdResult(w, out, err)
}

// handlePush runs `git push` with git's defaults: no --force, --set-upstream or --tags. Force-push
// is not exposed (use the shell), and an unconfigured upstream fails cleanly rather than being
// guessed.
func (h *Handler) handlePush(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body repoBody
	if !decodePostBodyOptional(w, r, &body) {
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	slog.Info("git push", "repo", logsafe.Field(body.Repo))
	out, err := gitCmdWithCreds(r.Context(), h.timeouts.Push, dir, "", "push")
	writeCmdResult(w, out, err)
}

func (h *Handler) handlePull(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body claimBody
	if !decodePostBodyOptional(w, r, &body) {
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	slog.Info("git pull", "repo", logsafe.Field(body.Repo))
	ctx := r.Context()
	// The fetch touches no index or worktree, so it runs before the claim is checked.
	if out, err := gitCmdWithCreds(ctx, h.timeouts.Push, dir, "", subFetch, "--quiet"); err != nil {
		writeCmdResult(w, out, err)
		return
	}
	oid, ok := upstreamCommit(ctx, dir)
	if !ok {
		httpserver.WriteJSON(w, httpreply.ErrorJSON("This branch tracks no upstream to pull from."))
		return
	}
	out, refused, err := onClaim(ctx, dir, body.Snapshot, func(*porcelainStatus) (string, error) {
		return fastForwardTo(ctx, h.timeouts.Push, dir, oid)
	})
	writeClaimResult(w, out, refused, err)
}

// upstreamCommit is the commit the branch's upstream names now; ok is false when it tracks none.
// A pull merges this one commit, so what it takes is what it checked, never a later fetch's.
func upstreamCommit(ctx context.Context, dir string) (string, bool) {
	oid, err := gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", "@{upstream}^{commit}")
	return oid, err == nil && oid != ""
}

// fastForwardTo moves the branch to oid by fast-forward only. --no-overwrite-ignore refuses an
// oid that starts tracking a file the worktree ignores, which a plain pull writes over.
func fastForwardTo(ctx context.Context, timeout time.Duration, dir, oid string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return gitCmd(tctx, dir, "merge", "--ff-only", "--no-overwrite-ignore", oid)
}

func (h *Handler) handleStash(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body claimBody
	if !decodePostBodyOptional(w, r, &body) {
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	slog.Info("git stash", "repo", body.Repo)
	ctx := r.Context()
	out, refused, err := onClaim(ctx, dir, body.Snapshot, func(*porcelainStatus) (string, error) {
		return gitCmd(ctx, dir, "stash", "push", "-m", "marotte auto-stash")
	})
	writeClaimResult(w, out, refused, err)
}

func (h *Handler) handleStashPop(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		repoBody

		Stash string `json:"stash"`
	}
	if !decodePostBodyOptional(w, r, &body) {
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	slog.Info("git stash-pop", "repo", body.Repo)
	ctx := r.Context()
	out, refused, err := popClaimed(ctx, dir, body.Stash)
	writeClaimResult(w, out, refused, err)
}

// popClaimed pops the newest stash if it is still claim, the stash the page showed by its commit:
// the tree snapshot leaves the stash out, so one pushed since would otherwise be popped in its
// place. Call it holding dir's lock.
func popClaimed(ctx context.Context, dir, claim string) (out string, refused bool, err error) {
	if claim == "" || stashTip(ctx, dir) != claim {
		return "", true, nil
	}
	out, err = gitCmd(ctx, dir, "stash", "pop")
	return out, false, err
}

// stashTip is the newest stash's commit, "" when there is none or it cannot be read.
func stashTip(ctx context.Context, dir string) string {
	tip, err := gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil {
		return ""
	}
	return tip
}
