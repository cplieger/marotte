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

// codeIndexStatuses is the latest status per workspace root, as the latest pull read it. KAS keeps it in its process
// memory, so a status lives as long as the engine generation that sent it: from is the first generation whose frames
// are still taken. pull reads the roots (code_index_pull.go).
type codeIndexStatuses struct {
	byRoot map[string]*codeIndexRoot
	pull   codeIndexPull
	from   uint64
	mu     sync.Mutex
}

// codeIndexRoot is a root's shown status and the generation that sent it.
type codeIndexRoot struct {
	shown marotte.CodeIndexStatusPayload
	gen   uint64
}

// codeIndexFrameIn is one indexStatus frame: the generation and session it arrived on and its status.
type codeIndexFrameIn struct {
	st      marotte.CodeIndexStatusPayload
	session marotte.SessionID
	gen     uint64
}

// set takes in and reports whether it changed what is shown. A frame on the running pull's own session is KAS's
// answer for its root and replaces the whole status; any other frame, a push, only marks its root for the next pull
// (dirty): KAS pushes every status to every session and lanes read at their own pace, so pushes on different lanes
// cannot be ordered. A frame of a retired generation is refused.
func (c *codeIndexStatuses) set(in *codeIndexFrameIn) (changed, dirty bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if in.gen < c.from {
		return false, false
	}
	p := &c.pull
	switch {
	case p.running && p.session == "" && in.session != "":
		// It may be the opening pass's own replay, known once the pass names its session.
		p.held = append(p.held, *in)
		return false, false
	case p.running && in.session == p.session:
		return c.answer(in), false
	}
	if r := c.byRoot[in.st.WorkspaceRoot]; r != nil && codeIndexStatusEqual(&r.shown, &in.st) {
		return false, false
	}
	p.mark(in.st.WorkspaceRoot)
	return false, true
}

// answer writes a frame of the pull's own session as its root's status and reports whether that changed what is
// shown. c.mu held.
func (c *codeIndexStatuses) answer(in *codeIndexFrameIn) bool {
	root := in.st.WorkspaceRoot
	c.pull.answered(root)
	r := c.byRoot[root]
	if r == nil {
		if c.byRoot == nil {
			c.byRoot = map[string]*codeIndexRoot{}
		}
		r = &codeIndexRoot{}
		c.byRoot[root] = r
	}
	changed := !codeIndexStatusEqual(&r.shown, &in.st)
	r.shown, r.gen = in.st, in.gen
	return changed
}

// retire refuses every frame a generation before next sends from now on and forgets the roots one of them set, so
// the next engine's first replay shows.
func (c *codeIndexStatuses) retire(next uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.from = max(c.from, next)
	maps.DeleteFunc(c.byRoot, func(_ string, r *codeIndexRoot) bool { return r.gen < next })
	// The next engine's replay marks what it reports.
	c.pull.dirty = nil
	clear(c.pull.missed)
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

// codeIndexBuildFailed is startBuild's status for a folder whose build did not start.
const codeIndexBuildFailed = "failed"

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
		BuildID string `json:"buildId"`
		State   string `json:"state"`
		Message string `json:"message"`
		Reason  string `json:"reason"`
		Detail  string `json:"detail"`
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

// onCodeIndexStatus keeps a status generation gen sent, announces it when it changed what is shown, and marks the
// root for the next pull when the frame differs from what is shown.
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
	if b := p.Build; b != nil {
		st.Build = &marotte.CodeIndexBuild{
			BuildID: b.BuildID, State: codeIndexText(b.State), Message: codeIndexText(b.Message), Reason: codeIndexText(b.Reason), Detail: codeIndexText(b.Detail),
		}
	}
	changed, dirty := rt.codeIndex.set(&codeIndexFrameIn{gen: gen, session: p.SessionID, st: st})
	if changed {
		rt.broadcastCodeIndex(ctx, st.WorkspaceRoot)
	}
	if dirty {
		rt.pullCodeIndex()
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
