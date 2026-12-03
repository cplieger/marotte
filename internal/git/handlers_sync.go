package git

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/go/httpserver"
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
	defer h.locks.lock(dir)()
	slog.Info("git commit", "repo", body.Repo)
	out, refused, err := commitOnClaim(r.Context(), dir, body.Snapshot, body.Message)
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
	defer h.locks.lock(dir)()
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
	defer h.locks.lock(dir)()
	slog.Info("git pull", "repo", logsafe.Field(body.Repo))
	ctx := r.Context()
	// The fetch touches no index or worktree, so it runs before the index lock is taken.
	if out, err := gitCmdWithCreds(ctx, h.timeouts.Push, dir, "", subFetch, "--quiet"); err != nil {
		writeCmdResult(w, out, err)
		return
	}
	oid, ok := upstreamCommit(ctx, dir)
	if !ok {
		httpserver.WriteJSON(w, httpreply.ErrorJSON("This branch tracks no upstream to pull from."))
		return
	}
	out, refused, err := onClaim(ctx, dir, body.Snapshot, func(_ *porcelainStatus, env []string) (string, error) {
		return fastForwardTo(ctx, h.timeouts.Push, dir, oid, env)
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
func fastForwardTo(ctx context.Context, timeout time.Duration, dir, oid string, env []string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return gitCmdEnv(tctx, dir, env, "merge", "--ff-only", "--no-overwrite-ignore", oid)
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
	defer h.locks.lock(dir)()
	slog.Info("git stash", "repo", body.Repo)
	ctx := r.Context()
	out, refused, err := onClaim(ctx, dir, body.Snapshot, func(_ *porcelainStatus, env []string) (string, error) {
		return gitCmdEnv(ctx, dir, env, "stash", "push", "-m", "marotte auto-stash")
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
	defer h.locks.lock(dir)()
	slog.Info("git stash-pop", "repo", body.Repo)
	ctx := r.Context()
	out, refused, err := popClaimed(ctx, dir, body.Stash)
	writeClaimResult(w, out, refused, err)
}

// popClaimed applies the stash commit claim and drops it, holding git's index lock so no stash
// push lands in between. The tree snapshot leaves the stash out, so Pop claims the stash it
// showed by its commit; the stash is dropped only while it is still the newest, else kept.
func popClaimed(ctx context.Context, dir, claim string) (out string, refused bool, err error) {
	if claim == "" {
		return "", true, nil
	}
	return underIndexLock(ctx, dir, func(env []string) (string, error) {
		if stashTip(ctx, dir) != claim {
			return "", errClaimRefused
		}
		applied, err := gitCmdEnv(ctx, dir, env, "stash", "apply", claim)
		if err != nil {
			return applied, err
		}
		if stashTip(ctx, dir) != claim {
			return applied + "\nThe stash was applied and kept: a newer one was stashed meanwhile.", nil
		}
		dropped, err := gitCmdEnv(ctx, dir, env, "stash", "drop", "-q", "stash@{0}")
		if err != nil {
			return applied + "\n" + dropped, err
		}
		return applied, nil
	})
}

// stashTip is the newest stash's commit, "" when there is none or it cannot be read.
func stashTip(ctx context.Context, dir string) string {
	tip, err := gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil {
		return ""
	}
	return tip
}
