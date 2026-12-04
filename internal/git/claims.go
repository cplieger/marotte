// Whole-tree actions act on the tree the page showed, never on whatever it holds now: each presents
// the snapshot of the status it rendered, checked under the repository's lock against a fresh read.

package git

import (
	"context"
	"net/http"
	"os"
	"syscall"

	"github.com/cplieger/go/httpserver"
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

func (l *repoLocks) lock(dir string) func() {
	return l.l.Lock(repoKeyOf(dir))
}

// lockContext is lock giving up when ctx ends first.
func (l *repoLocks) lockContext(ctx context.Context, dir string) (func(), error) {
	return l.l.LockContext(ctx, repoKeyOf(dir))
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

// claimStatus reports whether snapshot names dir's tree now. An empty claim, a failed read or a
// different tree never satisfies it. Call it holding dir's lock.
func claimStatus(ctx context.Context, dir, snapshot string) bool {
	_, ok := claimedStatus(ctx, dir, snapshot)
	return ok
}

// claimedStatus is claimStatus answering the status it checked, so an action reads the tree it
// claimed rather than a second read that may fail or differ.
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
