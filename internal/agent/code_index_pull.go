package agent

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// codeIndexPullGap is the least time between the end of one pull and the start of the next, so a stream of file
// edits costs at most one observer pass per gap. A var for tests.
var codeIndexPullGap = 10 * time.Second

// codeIndexAnswerWait bounds how long a pull's pass waits for KAS's replay of the roots it reads. A var for tests.
var codeIndexAnswerWait = 15 * time.Second

// codeIndexMissesUnknown is how many passes in a row must run without reporting a root before its line says its
// status is unknown: one miss can be a replay that arrived late.
const codeIndexMissesUnknown = 2

// codeIndexStoreUnknown is the store state marotte shows for a root kiro-cli stopped reporting; kiro-cli's own states
// are none, ready, stale and unreadable.
const codeIndexStoreUnknown = "unknown"

// codeIndexPull reads the roots' statuses from KAS, the one authority on them. KAS offers no indexStatus request,
// only the replay of every folder it sends a session it opens (replayCodeIndexStatus), so a pull is one observer
// pass opened on the roots it reads, and only the frames on that pass's own session write a status. One pass runs at
// a time for every root; a root dirtied during it, or not answered by it once, is read by the next pass, no sooner than
// codeIndexPullGap after this one ends.
type codeIndexPull struct {
	ended time.Time
	// answer is closed once every root in waiting has answered.
	answer chan struct{}
	// dirty is the roots the next pass reads; waiting is the running pass's roots not yet answered.
	dirty, waiting map[string]bool
	// missed counts, per root, the passes in a row that ran without reporting it.
	missed  map[string]int
	session marotte.SessionID
	// held is the running pass's frames that arrived before it named its session; pushed is the pushes among them,
	// compared with the pass's answers once it ends.
	held, pushed []codeIndexFrameIn
	running      bool
	queued       bool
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
	delete(p.missed, root)
	delete(p.waiting, root)
	if len(p.waiting) == 0 && p.answer != nil {
		close(p.answer)
		p.answer = nil
	}
}

// pullCodeIndex schedules a pass for the roots set marked, unless one is queued; a running pass leaves them to the
// next.
func (rt *Runtime) pullCodeIndex() {
	rt.codeIndex.mu.Lock()
	defer rt.codeIndex.mu.Unlock()
	rt.scheduleCodeIndexPull()
}

// scheduleCodeIndexPull starts the next pass after the gap unless one is queued or running. codeIndex.mu held.
func (rt *Runtime) scheduleCodeIndexPull() {
	p := &rt.codeIndex.pull
	if p.running || p.queued || len(p.dirty) == 0 {
		return
	}
	p.queued = true
	rt.lifecycle.afterUnlessDraining(max(0, codeIndexPullGap-time.Since(p.ended)), rt.runCodeIndexPull)
}

// runCodeIndexPull runs one pass reading every dirty root.
func (rt *Runtime) runCodeIndexPull() {
	c := &rt.codeIndex
	c.mu.Lock()
	p := &c.pull
	p.queued, p.running = false, true
	p.waiting, p.dirty = p.dirty, nil
	answer := make(chan struct{})
	p.answer = answer
	roots := slices.Sorted(maps.Keys(p.waiting))
	c.mu.Unlock()

	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	bound := false
	err := rt.observeFoldersAttached(ctx, roots, rt.codeIndexPassForward, func(ctx context.Context, s engineSession) error {
		bound = true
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
		slog.Warn("code index: the status read failed; the next read retries it", "error", err)
	}
	rt.broadcastCodeIndexRoots(ctx, c.endPull(bound && err == nil))
}

// codeIndexPassForward consumes a pull pass's frames: its indexStatus replay, and the requests a session's door can
// send, answered as on any observer pass. Its other notifications are dropped, so the wider folder set it opens on
// reaches nothing else.
func (rt *Runtime) codeIndexPassForward(s engineSession) error {
	started := rt.lifecycle.goUnlessDraining(func() {
		ctx, cancel := rt.lifecycle.derivedContext()
		defer cancel()
		for n := range s.NotifCh() {
			switch msg := n.Msg; {
			case msg == nil:
			case msg.ID != nil && msg.Method != "":
				if !rt.answerConnectionRequest(s, msg) {
					rt.answerUnknownSession(s, msg)
				}
			case msg.Method == methodKiroCodeIndexStatus:
				rt.dispatchWorkspace(ctx, "", s, msg)
			}
		}
	})
	if !started {
		return errRuntimeDraining
	}
	return nil
}

// bind names session as the running pass's and writes its held frames on that session as answers; a frame held from
// another session is a push, kept for endPull. It returns the roots whose line changed.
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
			p.pushed = append(p.pushed, *in)
			continue
		}
		if c.answer(in) {
			changed = append(changed, in.st.WorkspaceRoot)
		}
	}
	return changed
}

// endPull ends the running pass. A push held during it, bound or not, that differs from what is shown marks its root,
// and a root it read and did not answer is read again by the next pass. A pass that ran
// (ran) and still did not report a root counts a miss: the second in a row shows the root's status as unknown, logged
// once, and the root is read again only when a push marks it. It returns the roots whose line changed.
func (c *codeIndexStatuses) endPull(ran bool) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := &c.pull
	var changed []string
	// An unbound pass's held frames are all pushes; a bound one moved its pushes to pushed and left held empty.
	c.markDiffering(p.pushed)
	c.markDiffering(p.held)
	for _, root := range slices.Sorted(maps.Keys(p.waiting)) {
		if !ran {
			p.mark(root)
			continue
		}
		if p.missed == nil {
			p.missed = map[string]int{}
		}
		p.missed[root]++
		if p.missed[root] < codeIndexMissesUnknown {
			p.mark(root)
			continue
		}
		if r := c.byRoot[root]; r != nil && p.missed[root] == codeIndexMissesUnknown {
			r.shown.Build, r.shown.Store = nil, marotte.CodeIndexStore{State: codeIndexStoreUnknown}
			changed = append(changed, root)
			slog.Warn("code index: kiro-cli did not report the folder's index, so its status shows as unknown", "root", root)
		}
	}
	p.running, p.session, p.ended, p.waiting, p.held, p.pushed = false, "", time.Now(), nil, nil, nil
	if p.answer != nil {
		close(p.answer)
		p.answer = nil
	}
	return changed
}

// markDiffering marks the root of each of frames that differs from what is shown. c.mu held.
func (c *codeIndexStatuses) markDiffering(frames []codeIndexFrameIn) {
	for i := range frames {
		in := &frames[i]
		if r := c.byRoot[in.st.WorkspaceRoot]; r == nil || !codeIndexStatusEqual(&r.shown, &in.st) {
			c.pull.mark(in.st.WorkspaceRoot)
		}
	}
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
