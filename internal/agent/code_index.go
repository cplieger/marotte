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
// long as the engine generation that sent it: from is the first generation whose statuses are still taken. pull reads
// the roots' stores (code_index_pull.go).
type codeIndexStatuses struct {
	byRoot map[string]*codeIndexRoot
	pull   codeIndexPull
	from   uint64
	mu     sync.Mutex
}

// codeIndexRoot is a root's shown status, the rank of its build's newest accepted state, the latest startedAt
// accepted, the ids of the builds refused from now on (ended, or started before started), oldest first, and the
// generation that sent shown.
type codeIndexRoot struct {
	started time.Time
	shown   marotte.CodeIndexStatusPayload
	ended   []string
	rank    int
	gen     uint64
}

// codeIndexFrameIn is one indexStatus frame: the generation and session it arrived on, its status, its build's
// startedAt (zero when KAS sent none), and, held for a pass not yet bound, whether its store marked the root dirty.
type codeIndexFrameIn struct {
	started time.Time
	st      marotte.CodeIndexStatusPayload
	session marotte.SessionID
	gen     uint64
	dirty   bool
}

// set takes in's build as its root's latest and reports whether that changed what is shown, and whether in's store
// differs from the shown one. Only a frame on the running pull's own session writes the store: KAS pushes every store
// to every session and lanes read at their own pace, so pushes on different lanes cannot be ordered. The first frame
// of a root shows whole, and a retired generation's frame is refused.
//
// Builds are ordered by startedAt (KAS runs one build per store at a time and build ids are random). take refuses an
// ended build's frame, an earlier state of the shown build, an older-started build, and a build-less frame while a
// build is shown (KAS never clears its finished build). A frame without startedAt of an unseen build is taken as newer.
func (c *codeIndexStatuses) set(in *codeIndexFrameIn) (changed, dirty bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if in.gen < c.from {
		return false, false
	}
	if p := &c.pull; p.running && p.session == "" && in.session != "" {
		// It may be the opening pass's own replay, so whether its store marks the root dirty waits for the bind.
		changed, in.dirty = c.applyPush(in)
		p.held = append(p.held, *in)
		return changed, false
	}
	if c.pull.session != "" && in.session == c.pull.session {
		return c.applyAnswer(in), false
	}
	return c.applyPush(in)
}

// root is st's root, made from st when it is the first frame of it; made reports that. c.mu held.
func (c *codeIndexStatuses) root(in *codeIndexFrameIn) (r *codeIndexRoot, made bool) {
	st := &in.st
	if shown := c.byRoot[st.WorkspaceRoot]; shown != nil {
		return shown, false
	}
	if c.byRoot == nil {
		c.byRoot = map[string]*codeIndexRoot{}
	}
	r = &codeIndexRoot{shown: marotte.CodeIndexStatusPayload{WorkspaceRoot: st.WorkspaceRoot, Store: st.Store}, gen: in.gen}
	c.byRoot[st.WorkspaceRoot] = r
	r.take(st, in.started)
	return r, true
}

// applyPush takes a pushed frame's build. A build the push ends while its store differs is held back with the store
// for the pull's answer, so the line never shows a finished build against the store it replaced. c.mu held.
func (c *codeIndexStatuses) applyPush(in *codeIndexFrameIn) (changed, dirty bool) {
	r, made := c.root(in)
	if made {
		return true, false
	}
	st := &in.st
	before := r.shown
	took := r.take(st, in.started)
	dirty = !codeIndexStoreEqual(&r.shown.Store, &st.Store)
	if took {
		delete(c.pull.pending, st.WorkspaceRoot)
		if dirty && codeIndexBuildEnded(st.Build.State) {
			c.pull.hold(st.WorkspaceRoot, r.shown.Build)
			r.shown.Build = before.Build
		}
		r.gen = in.gen
	}
	return !codeIndexStatusEqual(&before, &r.shown), dirty
}

// applyAnswer writes a frame on the pull's own session, store and build together, and reports whether that changed
// what is shown. c.mu held.
func (c *codeIndexStatuses) applyAnswer(in *codeIndexFrameIn) bool {
	r, made := c.root(in)
	root := in.st.WorkspaceRoot
	before := r.shown
	if !made {
		took := r.take(&in.st, in.started)
		if b, held := c.pull.pending[root]; held && !took {
			r.shown.Build = b
		}
		r.shown.Store = in.st.Store
		r.gen = in.gen
	}
	delete(c.pull.pending, root)
	c.pull.answered(root)
	return made || !codeIndexStatusEqual(&before, &r.shown)
}

// retire refuses every status a generation before next sends from now on and forgets the roots one of them set, so
// the next engine's first replay shows.
func (c *codeIndexStatuses) retire(next uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.from = max(c.from, next)
	maps.DeleteFunc(c.byRoot, func(root string, r *codeIndexRoot) bool {
		if r.gen >= next {
			return false
		}
		delete(c.pull.pending, root)
		delete(c.pull.unknown, root)
		return true
	})
}

// take moves the shown build to st's when st's is newer and reports whether it did; the store is set's to write.
func (r *codeIndexRoot) take(st *marotte.CodeIndexStatusPayload, started time.Time) bool {
	shown, b := r.shown.Build, st.Build
	if b == nil {
		return false
	}
	rank := codeIndexBuildRank(b)
	same := shown != nil && shown.BuildID == b.BuildID
	if slices.Contains(r.ended, b.BuildID) || (same && rank < r.rank) || (same && *shown == *b) {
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
	nb := *b
	r.shown.Build, r.rank = &nb, rank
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

// shownOf is root's shown status.
func (c *codeIndexStatuses) shownOf(root string) (marotte.CodeIndexStatusPayload, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.byRoot[root]; r != nil {
		return r.shown, true
	}
	return marotte.CodeIndexStatusPayload{}, false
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
	if a.WorkspaceRoot != b.WorkspaceRoot || (a.Build == nil) != (b.Build == nil) || !codeIndexStoreEqual(&a.Store, &b.Store) {
		return false
	}
	return a.Build == nil || *a.Build == *b.Build
}

func codeIndexStoreEqual(a, b *marotte.CodeIndexStore) bool {
	if a.State != b.State || (a.Summary == nil) != (b.Summary == nil) || (a.Staleness == nil) != (b.Staleness == nil) {
		return false
	}
	return (a.Summary == nil || *a.Summary == *b.Summary) && (a.Staleness == nil || *a.Staleness == *b.Staleness)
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
	SessionID     marotte.SessionID `json:"sessionId"`
	WorkspaceRoot string            `json:"workspaceRoot"`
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

// onCodeIndexStatus keeps a status generation gen sent, announces it when it changed what is shown, and pulls the
// root's store when the frame's differs.
func (rt *Runtime) onCodeIndexStatus(ctx context.Context, _ marotte.ChatID, gen uint64, msg *marotte.RPCResponse) {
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
	changed, dirty := rt.codeIndex.set(&codeIndexFrameIn{gen: gen, session: p.SessionID, st: st, started: started})
	if changed {
		rt.broadcastCodeIndex(ctx, st.WorkspaceRoot)
	}
	if dirty {
		rt.pullCodeIndex(st.WorkspaceRoot)
	}
}

// broadcastCodeIndex announces root's shown status.
func (rt *Runtime) broadcastCodeIndex(ctx context.Context, root string) {
	if st, ok := rt.codeIndex.shownOf(root); ok {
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
