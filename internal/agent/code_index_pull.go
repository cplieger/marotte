package agent

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// codeIndexPullGap is the least time between the end of one store pull and the start of the next, so a stream of
// file edits costs at most one observer pass per gap. A var for tests.
var codeIndexPullGap = 10 * time.Second

// codeIndexAnswerWait bounds how long a pull's pass waits for KAS's replay of the roots it reads. A var for tests.
var codeIndexAnswerWait = 15 * time.Second

// codeIndexStoreUnknown is the store state marotte shows for a root a pull's replay did not report; kiro-cli's own
// states are none, ready, stale and unreadable.
const codeIndexStoreUnknown = "unknown"

// codeIndexPull reads the roots' stores from KAS, the one authority on them. KAS offers no indexStatus request, only
// the replay of every folder it sends a session it opens (replayCodeIndexStatus), so a pull is one observer pass
// opened on every root shown, and only the frames on that pass's own session write a store. One pass runs at a time
// for every root; a root dirtied during it queues one more pass, no sooner than codeIndexPullGap after it ends.
type codeIndexPull struct {
	ended time.Time
	// answer is closed once every root in waiting has answered.
	answer chan struct{}
	// dirty is the roots the next pass reads; waiting is the running pass's roots not yet answered.
	dirty, waiting map[string]bool
	// pending is each root's ended build held back until its store is read.
	pending map[string]*marotte.CodeIndexBuild
	// unknown is the roots already logged as missing from a replay, until one reports them again.
	unknown map[string]bool
	session marotte.SessionID
	// held is the running pass's frames that arrived before it named its session.
	held    []codeIndexFrameIn
	running bool
	queued  bool
}

// hold keeps root's ended build b back until root's store is read.
func (p *codeIndexPull) hold(root string, b *marotte.CodeIndexBuild) {
	if p.pending == nil {
		p.pending = map[string]*marotte.CodeIndexBuild{}
	}
	p.pending[root] = b
}

// mark adds root to the next pass's roots.
func (p *codeIndexPull) mark(root string) {
	if p.dirty == nil {
		p.dirty = map[string]bool{}
	}
	p.dirty[root] = true
}

// answered records root's answer, waking the pass once every root it reads has answered.
func (p *codeIndexPull) answered(root string) {
	delete(p.unknown, root)
	delete(p.waiting, root)
	if len(p.waiting) == 0 && p.answer != nil {
		close(p.answer)
		p.answer = nil
	}
}

// pullCodeIndex marks root for the next pull and schedules one unless it is queued; a running pass queues it after.
func (rt *Runtime) pullCodeIndex(root string) {
	c := &rt.codeIndex
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pull.mark(root)
	rt.scheduleCodeIndexPull()
}

// scheduleCodeIndexPull starts the next pass after the gap unless one is queued or running. c.mu held.
func (rt *Runtime) scheduleCodeIndexPull() {
	p := &rt.codeIndex.pull
	if p.running || p.queued || len(p.dirty) == 0 {
		return
	}
	p.queued = true
	rt.lifecycle.afterUnlessDraining(max(0, codeIndexPullGap-time.Since(p.ended)), rt.runCodeIndexPull)
}

// runCodeIndexPull runs one pass reading every dirty root, then shows each root it did not answer as unknown.
func (rt *Runtime) runCodeIndexPull() {
	c := &rt.codeIndex
	c.mu.Lock()
	p := &c.pull
	p.queued, p.running = false, true
	p.waiting, p.dirty = p.dirty, nil
	answer := make(chan struct{})
	p.answer = answer
	folders := slices.Sorted(maps.Keys(c.byRoot))
	c.mu.Unlock()

	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	err := rt.observeFolders(ctx, folders, func(ctx context.Context, s engineSession) error {
		rt.broadcastCodeIndexRoots(ctx, c.bind(s.SessionID()))
		t := time.NewTimer(codeIndexAnswerWait)
		defer t.Stop()
		select {
		case <-answer:
		case <-t.C:
		case <-ctx.Done():
		}
		return nil
	})
	if err != nil {
		slog.Warn("code index: the status read failed, so the folders it read show their status as unknown", "error", err)
	}
	rt.broadcastCodeIndexRoots(ctx, c.endPull())
}

// bind names session as the running pass's and writes its held frames on that session; another session's held frame
// whose store differed marks its root for the next pass, since this pass may have read before it. It returns the
// roots whose line changed.
func (c *codeIndexStatuses) bind(session marotte.SessionID) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := &c.pull
	p.session = session
	held := p.held
	p.held = nil
	var changed []string
	for i := range held {
		in := &held[i]
		if in.session != session {
			if in.dirty {
				p.mark(in.st.WorkspaceRoot)
			}
			continue
		}
		if c.applyAnswer(in) {
			changed = append(changed, in.st.WorkspaceRoot)
		}
	}
	return changed
}

// endPull ends the running pass: each root it read and did not answer shows its status as unknown, with any build
// held back for it, and is logged once until a replay reports it again. It schedules the next pass when a root was
// dirtied meanwhile and returns the roots whose line changed.
func (c *codeIndexStatuses) endPull() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := &c.pull
	var changed []string
	for _, root := range slices.Sorted(maps.Keys(p.waiting)) {
		r := c.byRoot[root]
		if r == nil {
			continue
		}
		if b, held := p.pending[root]; held {
			r.shown.Build = b
			delete(p.pending, root)
		}
		r.shown.Store = marotte.CodeIndexStore{State: codeIndexStoreUnknown}
		changed = append(changed, root)
		if !p.unknown[root] {
			if p.unknown == nil {
				p.unknown = map[string]bool{}
			}
			p.unknown[root] = true
			slog.Warn("code index: kiro-cli did not report the folder's index, so its status shows as unknown", "root", root)
		}
	}
	p.running, p.session, p.ended, p.waiting, p.held = false, "", time.Now(), nil, nil
	if p.answer != nil {
		close(p.answer)
		p.answer = nil
	}
	return changed
}

// broadcastCodeIndexRoots announces each of roots' shown status, then schedules the next pass if one is owed.
func (rt *Runtime) broadcastCodeIndexRoots(ctx context.Context, roots []string) {
	for _, root := range roots {
		rt.broadcastCodeIndex(ctx, root)
	}
	rt.codeIndex.mu.Lock()
	defer rt.codeIndex.mu.Unlock()
	rt.scheduleCodeIndexPull()
}
