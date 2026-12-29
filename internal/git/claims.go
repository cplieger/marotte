// Whole-tree actions act on the tree the page showed, never on whatever it holds now: each presents
// the snapshot of the status it rendered, checked under the repository's lock against a fresh read.

package git

import (
	"context"
	"errors"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/keyedlock"
)

// codeStatusChanged answers a claim that no longer names the tree, so the page reads it again.
const codeStatusChanged = "status_changed"

// statusChangedText is what the page shows beside the pressed control.
const statusChangedText = "This repository changed since it was shown. Check the new status, then try again."

// repoLocks holds one mutex per repository worktree. Every marotte route that writes to a
// repository holds it through its git command, and a whole-tree action from its claim check on,
// so two of marotte's own writes never interleave between a check and the command it guards.
// The key is the directory's device and inode, so two spellings of one worktree (a symlink, a
// path through one) share a lock; one that cannot be stat'ed is keyed by its path.
type repoLocks struct {
	l keyedlock.Locks[repoKey]
}

type repoKey struct {
	path     string
	dev, ino uint64
}

// lockContext takes dir's lock, giving up when ctx ends first.
func (l *repoLocks) lockContext(ctx context.Context, dir string) (func(), error) {
	return l.l.LockContext(ctx, repoKeyOf(dir))
}

// repoLockWait bounds how long a write waits behind another in the same repository. A var for tests.
var repoLockWait = 2 * time.Minute

// errRepoBusy is a write that waited repoLockWait for the repository's lock.
var errRepoBusy = errors.New("another git action is still running in this repository; try again when it finishes")

// lockWait is lockContext also giving up after repoLockWait, with errRepoBusy. The bound ends the
// wait of a hook git runs that calls back into a route for the same repository, which would
// otherwise wait on the action that ran it.
func (l *repoLocks) lockWait(ctx context.Context, dir string) (func(), error) {
	wctx, cancel := context.WithTimeout(ctx, repoLockWait)
	defer cancel()
	unlock, err := l.lockContext(wctx, dir)
	if err != nil && ctx.Err() == nil {
		return nil, errRepoBusy
	}
	return unlock, err
}

// actionLimit bounds what one action does in a repository, its hooks and filters included. A var for
// tests.
var actionLimit = 10 * time.Minute

// lockAction takes dir's lock (lockWait), a wait that ends with ctx, and gives back the context the
// action runs on until unlock (detach): a page that closes never stops git in the middle.
func (h *Handler) lockAction(ctx context.Context, dir string, limit time.Duration) (own context.Context, unlock func(), err error) {
	release, err := h.locks.lockWait(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	own, done := h.detach(ctx, limit)
	return own, func() { release(); done() }, nil
}

// lockRepo is lockAction for r, answering a failure in the git envelope. The action uses the context
// it gives back, not r's.
func (h *Handler) lockRepo(w http.ResponseWriter, r *http.Request, dir string) (ctx context.Context, unlock func(), ok bool) {
	ctx, unlock, err := h.lockAction(r.Context(), dir, actionLimit)
	if err != nil {
		httpserver.WriteJSON(w, httpreply.ErrorJSON(err.Error()))
		return nil, nil, false
	}
	return ctx, unlock, true
}

func repoKeyOf(dir string) repoKey {
	fi, err := os.Stat(dir) // #nosec G703 -- dir is resolved through repoDir; only stat'ed for its identity
	if err != nil {
		return repoKey{path: dir}
	}
	sys, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return repoKey{path: dir}
	}
	return repoKey{dev: sys.Dev, ino: sys.Ino}
}

// claimedStatus is dir's status if snapshot still names its tree; ok is false otherwise. An empty
// claim, a failed read or a different tree never satisfies it. The status is answered so an action
// reads the tree it claimed rather than a second read that may fail or differ. Call it holding
// dir's lock.
func claimedStatus(ctx context.Context, dir, snapshot string) (porcelainStatus, bool) {
	if snapshot == "" {
		return porcelainStatus{}, false
	}
	// The page's read hashed the recently written files; this one hashes exactly those, so the
	// clock moving on between the two reads never changes the token.
	set, ok := hashedSetOf(snapshot)
	if !ok {
		return porcelainStatus{}, false
	}
	st, err := readStatusHashing(ctx, dir, set)
	return st, err == nil && st.Snapshot == snapshot
}

// claimAction runs inside onClaim with st, the status the claim was checked against.
type claimAction func(st *porcelainStatus) (string, error)

// onClaim runs act on dir if its status still has snapshot; refused is true when it does not, and
// act has not run. Call it holding dir's lock.
func onClaim(ctx context.Context, dir, snapshot string, act claimAction) (out string, refused bool, err error) {
	st, ok := claimedStatus(ctx, dir, snapshot)
	if !ok {
		return "", true, nil
	}
	out, err = act(&st)
	return out, false, err
}

// writeStatusChanged answers a refused claim in the git envelope (HTTP 200 with an error), with a
// code naming the refusal; the page reads the repository again after every press.
func writeStatusChanged(w http.ResponseWriter) {
	httpserver.WriteJSON(w, httpreply.ErrorJSONWithCode(statusChangedText, codeStatusChanged))
}
