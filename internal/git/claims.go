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

// repoLocks holds one mutex per repository directory. Every marotte write to a repository holds
// it from its claim check through its git command, so two of marotte's own writes never
// interleave between a check and the command it guards.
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
	if snapshot == "" {
		return false
	}
	st, err := readStatus(ctx, dir)
	return err == nil && st.Snapshot == snapshot
}

// writeStatusChanged answers a refused claim in the git envelope (HTTP 200 with an error), with a
// code the page reads to refresh the repository.
func writeStatusChanged(w http.ResponseWriter) {
	httpserver.WriteJSON(w, httpreply.ErrorJSONWithCode(statusChangedText, codeStatusChanged))
}
