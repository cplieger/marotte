package agent

import (
	"context"
	"log/slog"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// codeIndexPullGap is the least time between the end of one store pull of a root and the start of the next, so a
// stream of file edits costs at most one observer pass per gap. A var for tests.
var codeIndexPullGap = 10 * time.Second

// codeIndexAnswerWait bounds how long a pull's pass waits for KAS's replay of the root. A var for tests.
var codeIndexAnswerWait = 15 * time.Second

// codeIndexPull reads a root's store from KAS, the one authority on it. KAS offers no indexStatus request, only the
// replay it sends a session it opens (replayCodeIndexStatus), so a pull is an observer pass, and only the frames on
// that pass's own session write the store: they are KAS's answer read after every push that marked the root dirty.
// One pass runs at a time; a store change seen during it queues one more, no sooner than codeIndexPullGap after it.
type codeIndexPull struct {
	ended   time.Time
	answer  chan struct{}
	session marotte.SessionID
	running bool
	queued  bool
	again   bool
}

// answered wakes the pass waiting for its replay, once.
func (p *codeIndexPull) answered() {
	if p.answer != nil {
		close(p.answer)
		p.answer = nil
	}
}

// hold keeps a frame that arrived on a session while a pull's pass is still opening: it may be that pass's replay,
// which is only known once the pass names its session. c.mu held.
func (c *codeIndexStatuses) hold(in *codeIndexFrameIn) {
	if c.held == nil {
		c.held = map[marotte.SessionID][]codeIndexFrameIn{}
	}
	c.held[in.session] = append(c.held[in.session], *in)
}

// pullCodeIndex schedules a pull of root's store unless one is running or queued, in which case it runs once more.
func (rt *Runtime) pullCodeIndex(root string) {
	c := &rt.codeIndex
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pulls == nil {
		c.pulls = map[string]*codeIndexPull{}
	}
	p := c.pulls[root]
	if p == nil {
		p = &codeIndexPull{}
		c.pulls[root] = p
	}
	if p.running {
		p.again = true
		return
	}
	if p.queued {
		return
	}
	p.queued = true
	rt.lifecycle.afterUnlessDraining(max(0, codeIndexPullGap-time.Since(p.ended)), func() { rt.runCodeIndexPull(root) })
}

// runCodeIndexPull runs one pull of root and queues the next when a store change arrived during it.
func (rt *Runtime) runCodeIndexPull(root string) {
	c := &rt.codeIndex
	c.mu.Lock()
	p := c.pulls[root]
	p.queued, p.running, p.again = false, true, false
	answer := make(chan struct{})
	p.answer = answer
	c.mu.Unlock()

	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()
	err := rt.observe(ctx, func(ctx context.Context, s engineSession) error {
		rt.bindCodeIndexPull(ctx, root, s.SessionID())
		t := time.NewTimer(codeIndexAnswerWait)
		defer t.Stop()
		select {
		case <-answer:
		case <-t.C:
			slog.Warn("code index: kiro-cli replayed no status for the folder, so its line keeps the last", "root", root)
		case <-ctx.Done():
		}
		return nil
	})
	if err != nil {
		slog.Warn("code index: the status read failed, so the line keeps the last", "root", root, "error", err)
	}

	c.mu.Lock()
	p.running, p.session, p.ended = false, "", time.Now()
	p.answered()
	clear(c.held)
	again := p.again
	c.mu.Unlock()
	if again {
		rt.pullCodeIndex(root)
	}
}

// bindCodeIndexPull names session as root's pull's answer and writes the frames held for it. Another session's held
// frame whose store differed queues one more pull, since this pass may have read before it.
func (rt *Runtime) bindCodeIndexPull(ctx context.Context, root string, session marotte.SessionID) {
	c := &rt.codeIndex
	c.mu.Lock()
	p := c.pulls[root]
	p.session = session
	held := c.held
	c.held = nil
	changed := false
	for s, frames := range held {
		for i := range frames {
			in := &frames[i]
			if s != session {
				p.again = p.again || in.dirty
				continue
			}
			ch, _ := c.apply(in)
			changed = changed || ch
		}
	}
	c.mu.Unlock()
	if changed {
		rt.broadcastCodeIndex(ctx, root)
	}
}
