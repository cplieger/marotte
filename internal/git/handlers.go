package git

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/pathinside"
	"github.com/cplieger/marotte/internal/httpreply"
	"golang.org/x/sync/singleflight"
)

// Option configures a Handler at construction time.
type Option func(*Handler)

// Handler implements git HTTP endpoints (non-AI operations).
type Handler struct {
	fetchFlight singleflight.Group
	repoFlight  singleflight.Group
	pullFlight  singleflight.Group
	// lifetime is the status scans' own, ended only by Shutdown; scanMu orders each scan's
	// scans.Go before Shutdown's cancel, so none is added once Wait may have begun.
	lifetime    context.Context
	end         context.CancelFunc
	statusCache statusCache
	// locks orders marotte's own writes to one repository (claims.go).
	locks    repoLocks
	workDir  string
	scans    sync.WaitGroup
	timeouts gitTimeouts
	// showMax caps the blob /api/git/show serves.
	showMax int64
	scanMu  sync.Mutex
}

// defaultShowMax is the show cap when no WithShowMax is given; the composition root passes
// the viewer's own cap so the two cannot drift.
const defaultShowMax = 2 << 20

// NewHandler returns a Handler scoped to workDir. Shutdown ends the status scans it runs behind
// its answers.
func NewHandler(workDir string, opts ...Option) *Handler {
	lifetime, end := context.WithCancel(context.Background())
	h := &Handler{workDir: workDir, timeouts: defaultTimeouts(), showMax: defaultShowMax, lifetime: lifetime, end: end}
	for _, o := range opts {
		o(h)
	}
	return h
}

// Shutdown cancels the status scans in flight, refuses any later one, and returns once those in
// flight have, or with ctx's error when ctx ends first. It may be called more than once.
func (h *Handler) Shutdown(ctx context.Context) error {
	h.scanMu.Lock()
	h.end()
	h.scanMu.Unlock()
	done := make(chan struct{})
	go func() {
		h.scans.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("git: status scans still running: %w", ctx.Err())
	}
}

// WithShowMax caps the blob /api/git/show serves at n bytes; a larger revision answers 413.
// Non-positive keeps the default.
func WithShowMax(n int64) Option {
	return func(h *Handler) {
		if n > 0 {
			h.showMax = n
		}
	}
}

// RegisterRoutes installs the /api/git/* mux entries.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/git/repos", h.handleRepos)
	mux.HandleFunc("/api/git/status", h.handleStatus)
	mux.HandleFunc("/api/git/status-all", h.handleStatusAll)
	mux.HandleFunc("/api/git/stage", h.handleStage)
	mux.HandleFunc("/api/git/unstage", h.handleUnstage)
	mux.HandleFunc("/api/git/discard", h.handleDiscard)
	mux.HandleFunc("/api/git/commit", h.handleCommit)
	mux.HandleFunc("/api/git/push", h.handlePush)
	mux.HandleFunc("/api/git/pull", h.handlePull)
	mux.HandleFunc("/api/git/pull-all", h.handlePullAll)
	mux.HandleFunc("/api/git/show", h.handleShow)
	mux.HandleFunc("/api/git/clone", h.handleClone)
	mux.HandleFunc("/api/git/log", h.handleLog)
	mux.HandleFunc("/api/git/branch-commits", h.handleBranchCommits)
	mux.HandleFunc("/api/git/branches", h.handleBranches)
	mux.HandleFunc("/api/git/checkout", h.handleCheckout)
	mux.HandleFunc("/api/git/stash", h.handleStash)
	mux.HandleFunc("/api/git/stash-pop", h.handleStashPop)
	mux.HandleFunc("/api/git/remove", h.handleRemove)
	mux.HandleFunc("/api/git/local-work", h.handleLocalWork)
	mux.HandleFunc("/api/git/pr-fetch", h.handlePRFetch)
}

// Empty, "." and rejected inputs fall back to workDir. HasDotDot judges the name as written, before
// any join.
func resolveRepoDir(workDir, repo string) string {
	if repo == "" || repo == "." || pathinside.HasDotDot(repo) || filepath.IsAbs(repo) {
		return workDir
	}
	return filepath.Join(workDir, filepath.Clean(repo))
}

// LEXICAL-ONLY on purpose: a symlinked repo addressed by its link name is a feature here, which an
// os.Root would refuse.
func (h *Handler) repoDir(repo string) string {
	return resolveRepoDir(h.workDir, repo)
}

func repoFromQuery(r *http.Request) string { return r.URL.Query().Get("repo") }

type repoBody struct {
	Repo string `json:"repo"`
}

// claimBody is a whole-tree action's request: the repository and the snapshot of the status the
// page rendered (onClaim).
type claimBody struct {
	repoBody

	Snapshot string `json:"snapshot"`
}

type gitStatusResp struct {
	// Unlisted counts what Files leaves out (clientFiles), so a commit's count, the dirty state,
	// Stash and the page's note still name it. Absent when there is none, which is every
	// repository without such a path.
	Unlisted *unlistedCounts `json:"unlisted,omitempty"`
	// Snapshot names the tree this answer describes; every whole-tree action presents it
	// (onClaim). Absent when the status could not be read.
	Snapshot string `json:"snapshot,omitempty"`
	// Stash is the newest stash's commit, which Pop presents (handleStashPop). Absent when there
	// is none.
	Stash   string    `json:"stash,omitempty"`
	Branch  string    `json:"branch"`
	Remote  string    `json:"remote"`
	Files   []gitFile `json:"files"`
	Ahead   int       `json:"ahead"`
	Behind  int       `json:"behind"`
	Stashes int       `json:"stashes"`
	// Unreadable says the status read failed, so the empty Files claims nothing about the tree.
	Unreadable bool `json:"unreadable,omitempty"`
	IsRepo     bool `json:"is_repo"`
	HasDirty   bool `json:"has_dirty"`
}

// handlePRFetch fetches a pull request's head ref into a local branch named
// "pr-<number>", or body.Head when set. prRefShape owns which ref shape the
// remote uses.
func (h *Handler) handlePRFetch(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	var body struct {
		Repo   string `json:"repo"`
		Head   string `json:"head"`
		Number int    `json:"number"`
	}
	if !decodePostBody(w, r, &body, "bad request") {
		return
	}
	if body.Number <= 0 || body.Number > 10_000_000 {
		slog.Warn("git pr-fetch: invalid PR number rejected", "repo", body.Repo, "number", body.Number)
		httpreply.BadRequest(w, "invalid PR number")
		return
	}
	// body.Head becomes a local branch name, so it needs handleCheckout's ref
	// validation against flag smuggling and ref injection.
	if body.Head != "" && !isValidGitRef(body.Head) {
		slog.Warn("git pr-fetch: invalid head rejected", "repo", body.Repo, "number", body.Number, "head", body.Head)
		httpreply.BadRequest(w, "invalid head name")
		return
	}
	dir := h.repoDir(body.Repo)
	unlock, locked := h.lockRepo(w, r, dir)
	if !locked {
		return
	}
	defer unlock()
	remote, err := gitCmd(r.Context(), dir, subRemote, "get-url", remoteOrigin)
	if err != nil {
		slog.Warn("git pr-fetch: origin lookup failed", "repo", body.Repo, "pr", body.Number, "error", err)
		writeCmdResult(w, remote, err)
		return
	}
	refShape := prRefShape(remote)
	local := "pr-" + strconv.Itoa(body.Number)
	if body.Head != "" {
		local = body.Head
	}
	args := []string{subFetch, remoteOrigin, fmt.Sprintf(refShape, body.Number) + ":" + local}
	slog.Info("git pr-fetch", "repo", body.Repo, "number", body.Number, "local", local)
	out, err := gitCmdWithCreds(r.Context(), h.timeouts.Push, dir, remote, args...)
	writeCmdResult(w, out, err)
}

// prRefShape picks the ref-spec template for the origin URL's host: GitLab uses
// "refs/merge-requests/<n>/head", the GitHub and Gitea family "refs/pull/<n>/head",
// which is also the default for an unknown or unparseable remote. Matching the host
// segment only keeps a GitHub-hosted repo whose path contains "gitlab" on the
// GitHub shape.
func prRefShape(remote string) string {
	r, _ := forgeapi.ParseRemote(remote)
	if strings.Contains(r.Host, "gitlab") {
		return "refs/merge-requests/%d/head"
	}
	return "refs/pull/%d/head"
}
