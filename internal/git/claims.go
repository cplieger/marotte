// Whole-tree actions act on the tree the page showed, never on whatever it holds now: each presents
// the snapshot of the status it rendered, checked under the repository's lock against a fresh read.

package git

import (
	"context"
	"net/http"
	"sync"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/httpreply"
)

// codeStatusChanged answers a claim that no longer names the tree, so the page reads it again.
const codeStatusChanged = "status_changed"

// statusChangedText is what the page shows beside the pressed control.
const statusChangedText = "This repository changed since it was shown. Check the new status, then try again."

// repoLocks holds one mutex per repository directory. Every marotte route that writes to a
// repository holds it through its git command, and a whole-tree action from its claim check on,
// so two of marotte's own writes never interleave between a check and the command it guards.
// Removing a local copy or switching branches checks no claim: they act on the repository, not on
// a status the page showed.
type repoLocks struct {
	m sync.Map // dir -> *sync.Mutex
}

func (l *repoLocks) lock(dir string) func() {
	v, _ := l.m.LoadOrStore(dir, &sync.Mutex{})
	mu, _ := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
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
	st, err := readStatus(ctx, dir)
	return st, err == nil && st.Snapshot == snapshot
}

// writeStatusChanged answers a refused claim in the git envelope (HTTP 200 with an error), with a
// code naming the refusal; the page reads the repository again after every press.
func writeStatusChanged(w http.ResponseWriter) {
	httpserver.WriteJSON(w, httpreply.ErrorJSONWithCode(statusChangedText, codeStatusChanged))
}
