package agent

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// standingFetchTimeout bounds one workspace getState read.
const standingFetchTimeout = 30 * time.Second

// standingRetryShortest and standingRetryLongest bound the backoff of a retry owed for an announced rescan whose read
// failed: no later trigger may come, so the service retries it itself, doubling from the first to the second.
const (
	standingRetryShortest = 2 * time.Second
	standingRetryLongest  = time.Minute
)

// configStanding caches what kiro-cli loaded but does not use (the standing of each displaced or disabled item), the
// skill and agent files it loaded at all, and the load errors it reported for agent files, all keyed by the Docs
// row's Path. A load error clears once its file changed or went away.
type configStanding struct {
	fetch     func(ctx context.Context) (json.RawMessage, error)
	broadcast func(ctx context.Context)
	lifetime  *lifetime
	lstat     func(name string) (fs.FileInfo, error)
	now       func() time.Time
	errors    map[string]agentLoadError
	// retryTimer is the one owed retry's timer, nil when none is armed, and retryGen the generation it fires for:
	// any read requested since supersedes it, so an outage keeps one retry chain.
	retryTimer *time.Timer `wiring:"optional"`
	loadedAt   time.Time
	scope      string
	standing   []marotte.ConfigStanding
	loaded     []string
	// retry is the delay of the next owed retry, 0 after a read that landed; retryMin and retryMax bound it.
	retry, retryMin, retryMax time.Duration
	retryGen                  uint64
	mu                        sync.Mutex
	running                   bool
	again                     bool
	// scanned is a KAS rescan announced since the last read began: that read publishes even when nothing moved,
	// because its newer read_at is what judges a file edited since the previous read.
	scanned bool
	// loadedKnown is false until a read decoded, so an empty loaded set is never mistaken for "nothing loaded".
	loadedKnown bool
}

// agentLoadError is one cached load error with the file's size and mtime when it was reported.
type agentLoadError struct {
	mtime time.Time
	marotte.AgentLoadError
	size int64
}

// newConfigStanding reads through fetch, whose getState roots scope names as a doc key ("" when it has none, which
// judges no row).
func newConfigStanding(lt *lifetime, scope string, fetch func(ctx context.Context) (json.RawMessage, error), broadcast func(context.Context)) *configStanding {
	return &configStanding{
		fetch: fetch, broadcast: broadcast, lifetime: lt, scope: scope,
		lstat: os.Lstat, now: time.Now, errors: map[string]agentLoadError{},
		retryMin: standingRetryShortest, retryMax: standingRetryLongest,
	}
}

// scanMoved is refetchSoon for KAS's announcement that it rescanned the workspace's files.
func (c *configStanding) scanMoved() {
	c.mu.Lock()
	c.scanned = true
	c.mu.Unlock()
	c.refetchSoon()
}

// refetchSoon coalesces standing reads: one in flight, at most one more queued. It supersedes an armed retry: the
// read it requests owes its own if it fails.
func (c *configStanding) refetchSoon() {
	c.mu.Lock()
	start := c.claimReadLocked()
	c.mu.Unlock()
	if start {
		c.startLoop()
	}
}

// claimReadLocked supersedes an armed retry and claims a read: true when it starts the loop, false when it queues
// behind the read in flight. Caller holds mu.
func (c *configStanding) claimReadLocked() bool {
	c.cancelRetryLocked()
	if c.running {
		c.again = true
		return false
	}
	c.running = true
	return true
}

// startLoop runs the loop claimReadLocked claimed, releasing the claim when the runtime is draining.
func (c *configStanding) startLoop() {
	if !c.lifetime.goUnlessDraining(c.refetchLoop) {
		c.mu.Lock()
		c.running = false
		c.mu.Unlock()
	}
}

func (c *configStanding) refetchLoop() {
	ctx := c.lifetime.shutdownCtx
	for {
		landed := c.refetch(ctx)
		c.mu.Lock()
		if landed {
			c.retry = 0
		}
		if !c.again || ctx.Err() != nil {
			// Armed under the lock that ends the loop, so a read requested after it supersedes the retry.
			c.running = false
			if delay, owed := c.nextRetryLocked(landed); owed && ctx.Err() == nil {
				c.armRetryLocked(delay)
			}
			c.mu.Unlock()
			return
		}
		c.again = false
		c.mu.Unlock()
	}
}

// armRetryLocked arms the owed retry after delay. Its firing checks its generation and claims the read in one critical
// section, so a read requested in between either retired it or queues behind it. Caller holds mu.
func (c *configStanding) armRetryLocked(delay time.Duration) {
	if c.retryTimer != nil {
		return
	}
	gen := c.retryGen
	c.retryTimer = c.lifetime.afterUnlessDraining(delay, func() {
		c.mu.Lock()
		start := gen == c.retryGen && c.claimReadLocked()
		c.mu.Unlock()
		if start {
			c.startLoop()
		}
	})
}

// cancelRetryLocked stops the armed retry and retires its generation, so one already firing does nothing. Caller
// holds mu.
func (c *configStanding) cancelRetryLocked() {
	if c.retryTimer != nil {
		c.retryTimer.Stop()
		c.retryTimer = nil
	}
	c.retryGen++
}

// nextRetryLocked is the delay of the retry a failed read owes when an announced rescan is still unpublished, and
// whether one is owed. Caller holds mu.
func (c *configStanding) nextRetryLocked(landed bool) (time.Duration, bool) {
	if landed || !c.scanned {
		return 0, false
	}
	c.retry = min(max(2*c.retry, c.retryMin), c.retryMax)
	return c.retry, true
}

// refetch reads the workspace's standing once, broadcasts config_standing_changed when it moved, and reports whether
// the read landed.
func (c *configStanding) refetch(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, standingFetchTimeout)
	defer cancel()
	// The announcement is claimed and the read stamped together, before the call: an edit announced after the claim
	// is owed to the next read, and a file written while this one runs may be missing from its answer.
	c.mu.Lock()
	scanned := c.scanned
	c.scanned = false
	start := c.now().UTC()
	c.mu.Unlock()
	// A read that publishes nothing leaves its announced rescan for the next one.
	keepScan := func() {
		c.mu.Lock()
		c.scanned = c.scanned || scanned
		c.mu.Unlock()
	}
	raw, err := c.fetch(ctx)
	if err != nil {
		keepScan()
		slog.Warn("configuration standing: the workspace read failed; the previous standing stands", rpcFailureAttrs(err)...)
		return false
	}
	next, ok := translate.DecodeConfigurationStanding(raw)
	loaded, loadedOK := translate.DecodeLoadedFileKeys(raw)
	if !ok || !loadedOK {
		keepScan()
		slog.Warn("configuration standing: the workspace read did not decode")
		return false
	}
	c.mu.Lock()
	changed := scanned || !slices.Equal(c.standing, next) || !c.loadedKnown || !slices.Equal(c.loaded, loaded)
	c.standing = next
	c.loaded, c.loadedAt, c.loadedKnown = loaded, start, true
	c.mu.Unlock()
	if changed {
		c.broadcast(ctx)
	}
	return true
}

// noteAgentFrame records an agent load error from any lane: KAS sends one at every session creation and agent
// refresh. A relative path joins no row and is not kept.
func (c *configStanding) noteAgentFrame(msg *marotte.RPCResponse) {
	path, code, text, ok := translate.DecodeAgentLoadError(msg.Method, msg.Params)
	if !ok {
		return
	}
	key, ok := translate.DocKeyFromAbs(path)
	if !ok {
		slog.Debug("configuration standing: an agent load error names a relative path", "path", logsafe.Field(path))
		return
	}
	e := agentLoadError{At: c.now().UTC(), ReasonCode: code, Error: text}
	if fi, err := c.lstat("/" + key); err == nil {
		e.size, e.mtime = fi.Size(), fi.ModTime()
	}
	c.mu.Lock()
	prev, had := c.errors[key]
	c.errors[key] = e
	c.mu.Unlock()
	if !had || prev.ReasonCode != e.ReasonCode || prev.Error != e.Error {
		c.broadcast(c.lifetime.shutdownCtx)
	}
}

// response is GET /api/config/standing's answer; it first drops each load error whose file is gone or changed.
func (c *configStanding) response() marotte.ConfigStandingResponse {
	c.mu.Lock()
	keys := slices.Collect(maps.Keys(c.errors))
	c.mu.Unlock()
	var stale []string
	for _, key := range keys {
		c.mu.Lock()
		e := c.errors[key]
		c.mu.Unlock()
		fi, err := c.lstat("/" + key)
		if err != nil || fi.Size() != e.size || !fi.ModTime().Equal(e.mtime) {
			stale = append(stale, key)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, key := range stale {
		delete(c.errors, key)
	}
	out := marotte.ConfigStandingResponse{
		Standing:   slices.Clone(c.standing),
		LoadErrors: make(map[string]marotte.AgentLoadError, len(c.errors)),
	}
	if out.Standing == nil {
		out.Standing = []marotte.ConfigStanding{}
	}
	for k, e := range c.errors {
		out.LoadErrors[k] = e.AgentLoadError
	}
	if c.loadedKnown {
		out.Loaded = &marotte.LoadedFiles{Scope: c.scope, Keys: slices.Clone(c.loaded), ReadAt: c.loadedAt}
	}
	return out
}

func (c *configStanding) handle(w http.ResponseWriter, _ *http.Request) {
	httpserver.WriteJSON(w, c.response())
}
