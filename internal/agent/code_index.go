// The code index's status and controls. KAS broadcasts _kiro/codeIntelligence/indexStatus to every session on a
// workspace root and replays it on session/new and attach, so the latest per root is held in memory only.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

// codeIndexCallBudget bounds one Build or Cancel, its observer pass's door included.
const codeIndexCallBudget = time.Minute

// maxCodeIndexText bounds each line of kiro-cli's text the row shows.
const maxCodeIndexText = 512

// maxCodeIndexBuilds bounds the ended build ids a root remembers; a lane lagging further behind than this many
// builds could show a long-ended one again until the next frame arrives.
const maxCodeIndexBuilds = 16

// codeIndexStatuses is the latest status per workspace root. KAS keeps it in its process memory, so a status lives as
// long as the engine generation that sent it: from is the first generation whose statuses are still taken.
type codeIndexStatuses struct {
	byRoot map[string]*codeIndexRoot
	from   uint64
	mu     sync.Mutex
}

// maxCodeIndexStores bounds the store snapshots and lanes a root's store order remembers; past it the order restarts
// from the shown store.
const maxCodeIndexStores = 64

// codeIndexRoot is a root's shown status, the rank of its build's shown state, the latest startedAt accepted, the ids
// of ended builds and of builds started before started, oldest first, whose frames are refused unless the build is the
// shown one, the order of the shown build's stores, and the generation that sent shown.
type codeIndexRoot struct {
	started time.Time
	order   codeIndexStoreOrder
	shown   marotte.CodeIndexStatusPayload
	ended   []string
	rank    int
	gen     uint64
}

// codeIndexStoreOrder orders the stores KAS sends under one build state, which carry no stamp of their own: KAS writes
// each status to every session before the next, and each lane keeps that order, so a store a lane delivers after
// another ranks above it. A lane running behind repeats stores already ranked and cannot raise any above the shown
// one; the lane that delivers a store first ranks it above the one it last delivered. step is the shown store's rank.
type codeIndexStoreOrder struct {
	rank map[string]int
	last map[marotte.ChatID]string
	top  int
	step int
}

// reset starts the order at shown, delivered by lane.
func (o *codeIndexStoreOrder) reset(lane marotte.ChatID, shown string) {
	o.rank, o.last = map[string]int{shown: 0}, map[marotte.ChatID]string{lane: shown}
	o.top, o.step = 0, 0
}

// see records that lane delivered store and reports whether it ranks above the shown store.
func (o *codeIndexStoreOrder) see(lane marotte.ChatID, store string) bool {
	if len(o.rank) >= maxCodeIndexStores || len(o.last) >= maxCodeIndexStores {
		o.rank, o.last = map[string]int{}, map[marotte.ChatID]string{}
	}
	rank, seen := o.rank[store]
	if prev, ok := o.last[lane]; ok && prev != store {
		rank = max(rank, o.rank[prev]+1)
	} else if !seen {
		rank = o.top + 1
	}
	o.rank[store], o.last[lane] = rank, store
	o.top = max(o.top, rank)
	if rank <= o.step {
		return false
	}
	o.step = rank
	return true
}

// codeIndexStoreKey identifies a store snapshot within one order.
func codeIndexStoreKey(s *marotte.CodeIndexStore) string {
	b, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	return string(b)
}

// set keeps st, whose build started at started (zero when KAS sent none), as its root's latest and reports whether
// it changed what is shown. Every lane delivers its own copy of KAS's ordered sequence and build ids are random, so
// builds are ordered by startedAt, KAS running one build per store at a time. set refuses a frame of an ended build
// other than the shown one, an earlier state of the shown build, an older-started build's frame, a build-less frame
// while a build is shown (KAS never clears its finished build) and a retired generation's frame. The shown build's
// frame in its shown state, or a build-less frame while none is shown, is taken when its store ranks above the shown
// one in the lanes' order (codeIndexStoreOrder): KAS reports an index stale under the build that made it. A frame
// without startedAt (queued, or canceled before it started) of a build not seen before is taken as newer.
func (c *codeIndexStatuses) set(gen uint64, lane marotte.ChatID, st *marotte.CodeIndexStatusPayload, started time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen < c.from {
		return false
	}
	r := c.byRoot[st.WorkspaceRoot]
	if r == nil {
		if c.byRoot == nil {
			c.byRoot = map[string]*codeIndexRoot{}
		}
		r = &codeIndexRoot{}
		c.byRoot[st.WorkspaceRoot] = r
	} else if r.sameState(st) {
		if !r.order.see(lane, codeIndexStoreKey(&st.Store)) || codeIndexStatusEqual(&r.shown, st) {
			return false
		}
		r.shown, r.gen = *st, gen
		return true
	}
	if !r.take(st, started) {
		return false
	}
	r.order.reset(lane, codeIndexStoreKey(&st.Store))
	r.gen = gen
	return true
}

// sameState reports whether st is a frame of the shown build in its shown state, or a build-less frame while none
// is shown, so only its store can be newer.
func (r *codeIndexRoot) sameState(st *marotte.CodeIndexStatusPayload) bool {
	shown, b := r.shown.Build, st.Build
	if shown == nil || b == nil {
		return shown == nil && b == nil
	}
	return shown.BuildID == b.BuildID && codeIndexBuildRank(b) == r.rank && *shown == *b
}

// retire refuses every status a generation before next sends from now on and forgets the roots one of them set, so
// the next engine's first replay shows.
func (c *codeIndexStatuses) retire(next uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.from = max(c.from, next)
	maps.DeleteFunc(c.byRoot, func(_ string, r *codeIndexRoot) bool { return r.gen < next })
}

func (r *codeIndexRoot) take(st *marotte.CodeIndexStatusPayload, started time.Time) bool {
	shown, b := r.shown.Build, st.Build
	if b == nil {
		if shown != nil {
			return false
		}
		r.shown = *st
		return true
	}
	rank := codeIndexBuildRank(b)
	same := shown != nil && shown.BuildID == b.BuildID
	if slices.Contains(r.ended, b.BuildID) || (same && rank < r.rank) {
		return false
	}
	if !same && !started.IsZero() && started.Before(r.started) {
		r.refuse(b.BuildID)
		return false
	}
	if started.After(r.started) {
		r.started = started
	}
	if codeIndexBuildEnded(b.State) {
		r.refuse(b.BuildID)
	}
	r.shown, r.rank = *st, rank
	return true
}

// refuse remembers id among the last maxCodeIndexBuilds builds whose frames are refused.
func (r *codeIndexRoot) refuse(id string) {
	if len(r.ended) == maxCodeIndexBuilds {
		r.ended = slices.Delete(r.ended, 0, 1)
	}
	r.ended = append(r.ended, id)
}

// codeIndexBuildRank orders a build's states: queued, then running, then any terminal state.
func codeIndexBuildRank(b *marotte.CodeIndexBuild) int {
	switch {
	case codeIndexBuildEnded(b.State):
		return 2
	case b.State == codeIndexBuildQueued:
		return 0
	}
	return 1
}

// view is every root's latest, sorted by root.
func (c *codeIndexStatuses) view() []marotte.CodeIndexStatusPayload {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]marotte.CodeIndexStatusPayload, 0, len(c.byRoot))
	for _, root := range slices.Sorted(maps.Keys(c.byRoot)) {
		out = append(out, c.byRoot[root].shown)
	}
	return out
}

// KAS's queued and terminal build states.
const (
	codeIndexBuildQueued    = "queued"
	codeIndexBuildSucceeded = "succeeded"
	codeIndexBuildFailed    = "failed"
	codeIndexBuildCanceled  = "canceled"
)

var codeIndexBuildEndStates = []string{codeIndexBuildSucceeded, codeIndexBuildFailed, codeIndexBuildCanceled}

func codeIndexBuildEnded(state string) bool {
	return slices.Contains(codeIndexBuildEndStates, state)
}

func codeIndexStatusEqual(a, b *marotte.CodeIndexStatusPayload) bool {
	if a.WorkspaceRoot != b.WorkspaceRoot || a.Store.State != b.Store.State ||
		(a.Store.Summary == nil) != (b.Store.Summary == nil) || (a.Build == nil) != (b.Build == nil) {
		return false
	}
	if a.Store.Summary != nil && *a.Store.Summary != *b.Store.Summary {
		return false
	}
	if (a.Store.Staleness == nil) != (b.Store.Staleness == nil) || a.Store.Staleness != nil && *a.Store.Staleness != *b.Store.Staleness {
		return false
	}
	return a.Build == nil || *a.Build == *b.Build
}

// kasCodeIndexStatus is indexStatus's params.
type kasCodeIndexStatus struct {
	Build *struct {
		BuildID   string `json:"buildId"`
		State     string `json:"state"`
		Message   string `json:"message"`
		Reason    string `json:"reason"`
		Detail    string `json:"detail"`
		StartedAt string `json:"startedAt"`
	} `json:"build"`
	Store struct {
		Summary   *marotte.CodeIndexSummary   `json:"summary"`
		Staleness *marotte.CodeIndexStaleness `json:"staleness"`
		State     string                      `json:"state"`
	} `json:"store"`
	WorkspaceRoot string `json:"workspaceRoot"`
}

func codeIndexText(s string) string {
	return textsafe.SanitizeSingleLineBounded(s, maxCodeIndexText)
}

// codeIndexStaleness is in with its reason made safe to display, nil for nil.
func codeIndexStaleness(in *marotte.CodeIndexStaleness) *marotte.CodeIndexStaleness {
	if in == nil {
		return nil
	}
	out := *in
	out.Reason = codeIndexText(in.Reason)
	return &out
}

// onCodeIndexStatus keeps a status generation gen sent and announces it when it changed what is shown.
func (rt *Runtime) onCodeIndexStatus(ctx context.Context, lane marotte.ChatID, gen uint64, msg *marotte.RPCResponse) {
	var p kasCodeIndexStatus
	if err := json.Unmarshal(msg.Params, &p); err != nil || p.WorkspaceRoot == "" {
		slog.Warn("code index status: kiro-cli sent one marotte cannot read, so the row keeps the last", "error", err)
		return
	}
	st := marotte.CodeIndexStatusPayload{
		WorkspaceRoot: filepath.Clean(p.WorkspaceRoot),
		Store: marotte.CodeIndexStore{
			State: codeIndexText(p.Store.State), Summary: p.Store.Summary, Staleness: codeIndexStaleness(p.Store.Staleness),
		},
	}
	var started time.Time
	if b := p.Build; b != nil {
		st.Build = &marotte.CodeIndexBuild{
			BuildID: b.BuildID, State: codeIndexText(b.State), Message: codeIndexText(b.Message), Reason: codeIndexText(b.Reason), Detail: codeIndexText(b.Detail),
		}
		if t, err := time.Parse(time.RFC3339Nano, b.StartedAt); err == nil {
			started = t
		}
	}
	if rt.codeIndex.set(gen, lane, &st, started) {
		rt.Broadcast(ctx, marotte.NewEvent(marotte.EventCodeIndexStatus, "", st))
	}
}

func (rt *Runtime) handleCodeIndex(w http.ResponseWriter, _ *http.Request) {
	httpserver.WriteJSON(w, marotte.CodeIndexView{Root: filepath.Clean(rt.lifecycle.workDir), Statuses: rt.codeIndex.view()})
}

// handleCodeIndexBuild starts a build of the work dir's index with kiro-cli's default scope. The build is detached:
// it outlives the observer pass, and its progress arrives as statuses. kiro-cli builds every session folder unless
// workspaceRoots names some, and answers a folder it could not start with a failed entry instead of an error.
func (rt *Runtime) handleCodeIndexBuild(w http.ResponseWriter, r *http.Request) {
	var out struct {
		Builds []struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"builds"`
	}
	root := filepath.Clean(rt.lifecycle.workDir)
	err := rt.codeIndexCall(r.Context(), "code index build", methodKiroCodeIndexStartBuild,
		map[string]any{"workspaceRoots": []string{root}}, &out)
	if err == nil {
		for _, b := range out.Builds {
			if b.Status == codeIndexBuildFailed {
				httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON(codeIndexText(b.Reason)))
				return
			}
		}
	}
	rt.answerCodeIndexCall(w, r, err, "kiro-cli did not start the build.")
}

type codeIndexCancelReq struct {
	BuildID string `json:"build_id"`
}

func (rt *Runtime) handleCodeIndexCancel(w http.ResponseWriter, r *http.Request) {
	var body codeIndexCancelReq
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.BuildID) == "" {
		httpreply.BadRequest(w, "build_id names the build to cancel.")
		return
	}
	var out struct {
		Status string `json:"status"`
	}
	err := rt.codeIndexCall(r.Context(), "code index cancel", methodKiroCodeIndexCancelBuild, map[string]any{"buildId": body.BuildID}, &out)
	if err == nil && out.Status != "canceled" {
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON("No index build is running."))
		return
	}
	rt.answerCodeIndexCall(w, r, err, "kiro-cli did not cancel the build.")
}

// codeIndexCall runs one verb on an observer pass and decodes its result into out when out is not nil.
func (rt *Runtime) codeIndexCall(ctx context.Context, label, method string, extra map[string]any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, codeIndexCallBudget)
	defer cancel()
	return rt.observe(ctx, func(ctx context.Context, s engineSession) error {
		raw, err := observerCall(ctx, s, label, method, extra)
		if err != nil || out == nil {
			return err
		}
		return json.Unmarshal(raw, out)
	})
}

// answerCodeIndexCall answers a verb: kiro-cli's own refusal (the switch is on but the engine has not restarted, no
// workspace) is shown as it wrote it.
func (*Runtime) answerCodeIndexCall(w http.ResponseWriter, r *http.Request, err error, failed string) {
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if rpc, ok := errors.AsType[*marotte.RPCError](err); ok {
		httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSON(rpcerr.Text(rpc)))
		return
	}
	if r.Context().Err() != nil {
		return
	}
	slog.Warn("code index: "+failed, "error", err)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON(failed))
}
