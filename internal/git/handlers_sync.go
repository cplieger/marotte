package git

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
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
			// A conflicting apply wrote its markers and recorded the conflict in the index, which
			// stays; the stash is kept, as git stash pop keeps it.
			return applied + "\nThe stash was kept.", keepIndexError{err}
		}
		return applied + dropStash(ctx, dir, env, claim), nil
	})
}

// stashDropping runs before Pop drops the stash it applied. A var for tests, which store another
// stash there as an outside writer could.
var stashDropping = func(string) {}

// dropStash drops the newest stash if it is claim, and answers a note for the page when it kept
// one. git stash drop takes no expected stash, so the entry dropped is read off its answer and put
// back when it was another writer's.
func dropStash(ctx context.Context, dir string, env []string, claim string) string {
	if stashTip(ctx, dir) != claim {
		return "\nThe stash was applied and kept: a newer one was stashed meanwhile."
	}
	stashDropping(dir)
	// git's own wording, which the dropped commit is read off: a translation can move or reshape it.
	out, err := gitCmdEnv(ctx, dir, append(slices.Clone(env), "LC_ALL=C"), "stash", "drop", "stash@{0}")
	if err != nil {
		return "\nThe stash was applied, and dropping it failed: " + cmdFailure(out, err)
	}
	dropped := droppedStash(out)
	if dropped == "" {
		return "\nThe stash was applied, and which stash was dropped could not be read: " + out
	}
	if strings.HasPrefix(claim, dropped) {
		return ""
	}
	full, err := gitCmd(ctx, dir, "rev-parse", "--verify", dropped+"^{commit}")
	if err == nil {
		// The dropped stash's own description: its commit's subject, which git stash wrote.
		subject, _ := gitCmd(ctx, dir, "log", "-1", "--format=%s", full)
		_, err = gitCmd(ctx, dir, "stash", "store", "-m", subject, full)
	}
	if err != nil {
		return "\nThe stash was applied, and another stash stored meanwhile was dropped: " + dropped
	}
	list, lerr := gitCmd(ctx, dir, "stash", "list", "--format=%H")
	if lerr != nil {
		return "\nThe stash was applied; whether it was kept could not be read: " + cmdFailure(list, lerr)
	}
	if !strings.Contains(list, claim) {
		return "\nThe stash was applied; another writer dropped it meanwhile."
	}
	return "\nThe stash was applied and kept: a newer one was stashed meanwhile."
}

// stashTip is the newest stash's commit, "" when there is none or it cannot be read.
func stashTip(ctx context.Context, dir string) string {
	tip, err := gitCmd(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil {
		return ""
	}
	return tip
}

// droppedStash is the commit git stash drop's "Dropped <ref> (<oid>)" names, "" for any other line.
func droppedStash(out string) string {
	for line := range strings.SplitSeq(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Dropped ")
		if !ok {
			continue
		}
		_, inParens, found := strings.Cut(rest, " (")
		oid, closed := strings.CutSuffix(inParens, ")")
		if found && closed && len(oid) >= 4 && strings.Trim(oid, "0123456789abcdef") == "" {
			return oid
		}
	}
	return ""
}
