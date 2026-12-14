// What a repository's local copy holds that its remotes do not, which removing the copy loses.
// Remove presents the token of the inventory its confirm showed, checked again under the lock.

package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/wirenum"
)

// LocalWork is GET /api/git/local-work's reply.
type LocalWork struct {
	// Token names this inventory; POST /api/git/remove presents it.
	Token string `json:"token"`
	// IgnoredNames is up to maxNamedPaths of the ignored paths, for the confirm to name.
	IgnoredNames []string `json:"ignored_names,omitempty"`
	// Uncommitted counts the changed paths, staged or not.
	Uncommitted wirenum.Int `json:"uncommitted"`
	Stashes     wirenum.Int `json:"stashes"`
	// Unpushed counts the commits a local ref or HEAD holds that no remote-tracking ref does.
	Unpushed wirenum.Int `json:"unpushed"`
	// Ignored counts the paths the ignore rules cover, a collapsed folder as one.
	Ignored wirenum.Int `json:"ignored"`
}

// errNotListedRepo is a remove or inventory naming no repository the workspace lists.
var errNotListedRepo = errors.New("that is not a repository the workspace lists")

// listedRepo is the top-level repository named repo, never the workspace root.
func (h *Handler) listedRepo(ctx context.Context, repo string) (repoEntry, bool) {
	if repo == "" || repo == "." {
		return repoEntry{}, false
	}
	for _, e := range discoverRepos(ctx, h.workDir) {
		if e.Name == repo && e.Dir != h.workDir {
			return e, true
		}
	}
	return repoEntry{}, false
}

func (h *Handler) handleLocalWork(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodGet) {
		return
	}
	e, ok := h.listedRepo(r.Context(), repoFromQuery(r))
	if !ok {
		httpreply.BadRequest(w, errNotListedRepo.Error())
		return
	}
	lw, err := readLocalWork(r.Context(), e.Dir)
	if err != nil {
		slog.Warn("git local-work: read failed", "repo", e.Name, "error", err)
		httpserver.WriteJSON(w, httpreply.ErrorJSON("Could not read what the local copy holds."))
		return
	}
	httpserver.WriteJSON(w, lw)
}

// readLocalWork inventories dir. Any read that fails is an error: an inventory that missed
// something would let the confirm promise less than the removal takes.
func readLocalWork(ctx context.Context, dir string) (LocalWork, error) {
	// No content hash: the token must hold from the confirm to the remove whatever the clock
	// does, and stat facts already catch new work.
	st, err := readStatusHashing(ctx, dir, map[int]bool{})
	if err != nil {
		return LocalWork{}, err
	}
	refs, err := gitRaw(ctx, dir, "for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil {
		return LocalWork{}, err
	}
	// Every local ref and HEAD (a detached HEAD, a tag, another worktree's HEAD): only stashes,
	// counted on their own, and the remote-tracking refs are left out.
	unpushed, err := gitCmd(ctx, dir, "rev-list", "--count", "--exclude=refs/stash", "--exclude=refs/remotes/*", "--all", "--not", "--remotes")
	if err != nil {
		return LocalWork{}, err
	}
	ignored, err := gitRaw(ctx, dir, "status", "--porcelain=v2", "-z", "--ignored", "--untracked-files=normal")
	if err != nil {
		return LocalWork{}, err
	}
	lw := LocalWork{Stashes: wirenum.Int(st.Stashes)}
	paths := make(map[string]struct{}, len(st.Files))
	for _, f := range st.Files {
		paths[f.Path] = struct{}{}
	}
	lw.Uncommitted = wirenum.Int(len(paths))
	n, err := strconv.Atoi(unpushed)
	if err != nil {
		return LocalWork{}, err
	}
	lw.Unpushed = wirenum.Int(n)
	for rec := range bytes.SplitSeq(ignored, []byte{0}) {
		if len(rec) > 2 && rec[0] == '!' {
			lw.Ignored++
			if len(lw.IgnoredNames) < maxNamedPaths {
				lw.IgnoredNames = append(lw.IgnoredNames, clientLine(string(rec[2:])))
			}
		}
	}
	sum := sha256.New()
	for _, part := range [][]byte{[]byte(st.Snapshot), refs, ignored} {
		sum.Write(part)
		sum.Write([]byte{0})
	}
	lw.Token = hex.EncodeToString(sum.Sum(nil)[:16])
	return lw, nil
}

// gitRaw is git's stdout untrimmed, for -z and ref listings whose bytes are the data.
func gitRaw(ctx context.Context, dir string, args ...string) ([]byte, error) {
	out, err := gitExec(ctx, dir, args...).Output()
	return out, gitWaitErr(err)
}
