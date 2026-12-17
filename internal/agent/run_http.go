package agent

// The run surface: two reads, and routes that forward to KAS's own control verbs. The run read
// passes `state` and `nodePlan` through, each step's capture as its summary (summarizedRead).

// The step read loads a step's own KAS session and projects the replay: `inspect` carries only what a step declared.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"
	"unicode"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/schedule"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/workflow"
)

// handleRun serves GET /api/runs/{workflowId}: the run's full state, or its ?since, ?view=header and
// ?view=glance forms (serveRunView). It grades a failed read two ways, since the client treats 404 as final.
func (rr *runRoutes) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	if rr.runs.absentOnDisk(id) {
		httpreply.NotFound(w, "run not found")
		return
	}
	if rr.serveRunView(w, r, id) {
		return
	}
	raw, extras, err := rr.runs.wholeRead(r.Context(), id)
	if err != nil {
		writeInspectErr(w, id, err)
		return
	}
	extras.starts = rr.runs.withLiveRows(id, extras.starts)
	out, err := withRunExtras(raw, extras)
	if err != nil {
		slog.Warn("workflow inspect: the reply could not carry the run's open asks, step ends, step starts, plan update and controls",
			"workflow_id", logsafe.Field(id), "error", err)
		httpreply.WriteRawJSON(w, raw)
		return
	}
	httpreply.WriteRawJSON(w, out)
}

// wholeRead is the run read handleRun serves and the extras it splices in.
func (rs *Runs) wholeRead(ctx context.Context, id string) (raw json.RawMessage, extras *runExtras, err error) {
	read, err := rs.positionedRead(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if errors.Is(read.inErr, workflow.ErrOtherRun) {
		return nil, nil, read.inErr
	}
	raw = read.rev.served
	if raw == nil {
		raw = summarizedOrWhole(id, read.raw)
	}
	if read.turnsErr != nil {
		return nil, nil, fmt.Errorf("%w: %w", errRunLogUnread, read.turnsErr)
	}
	position, err := read.position()
	if err != nil {
		slog.Warn("workflow inspect: the run's read position could not be computed",
			"workflow_id", logsafe.Field(id), "error", err)
	}
	ends, starts, err := rs.readStepExtras(ctx, id, &read.runRead)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errRunLogUnread, err)
	}
	pending := -1
	if read.in.OK {
		pending = read.in.Pending
	}
	plan := rs.servedPlan(id, pending)
	extras = &runExtras{
		asks: read.asks, asksReachable: read.reachable, ends: ends, starts: starts, plan: plan, readPosition: position,
		displayName: rs.runName(id), rev: read.rev.rev,
	}
	if l, held := rs.lease(id); held {
		extras.autoResumeStoppedAt = l.AutoResumeStoppedAt
	}
	extras.silentSince = rs.silentSince(id)
	if head, hErr := headOf(raw); hErr == nil && head.Status != "" {
		ctl := rs.controls(id, &head)
		extras.controls = &ctl
	}
	return raw, extras, nil
}

// errRunLogUnread is a run read whose log could not be read: a client replaces its held step facts with a 200's
// step_ends and step_starts, so the read answers 503 rather than empty maps.
var errRunLogUnread = errors.New("the run's log could not be read")

// readStepExtras is the run log's step ends and starts for read: its revision's, else read afresh
// (recording the grades due under read's state). A failed read is an error, never empty maps.
func (rs *Runs) readStepExtras(ctx context.Context, id string, read *runRead) (
	ends map[string]marotte.RunStepEnd, starts map[string]marotte.RunStepStart, err error,
) {
	if read.rev.ok {
		return read.rev.ends, read.rev.starts, read.rev.factsErr
	}
	if rs.log == nil {
		return nil, nil, nil
	}
	if ends, err = rs.stepEnds(ctx, id, kasSteps(read.in)); err != nil {
		return nil, nil, err
	}
	if starts, err = rs.log.stepStarts(ctx, id); err != nil {
		return nil, nil, err
	}
	return ends, starts, nil
}

// summarizedOrWhole is raw as the run read serves it (summarizedRead), or raw whole when it cannot be
// summarized: the client still reads a whole capture.
func summarizedOrWhole(id string, raw json.RawMessage) json.RawMessage {
	served, err := summarizedRead(raw)
	if err != nil {
		slog.Warn("workflow inspect: the reply's captures could not be summarized; it goes out whole",
			"workflow_id", logsafe.Field(id), "error", err)
		return raw
	}
	return served
}

// writeInspectErr grades a failed `inspect`, since a client treats 404 as final: 404 only when KAS proves the run
// absent (workflowNotFound), 503 when the run's log could not be read (errRunLogUnread), else 502, because any
// other refusal or an unread answer says nothing about the run.
func writeInspectErr(w http.ResponseWriter, id string, err error) {
	if errors.Is(err, errRunLogUnread) {
		httpreply.Unavailable(w, "the run's log could not be read", err)
		return
	}
	if !workflowNotFound(err) {
		slog.Warn("workflow inspect did not establish the run", "workflow_id", logsafe.Field(id),
			"error", err, "detail", rpcerr.Details(err))
		httpserver.WriteJSONStatus(w, http.StatusBadGateway,
			map[string]string{"error": "the workflow run could not be read"})
		return
	}
	httpreply.NotFound(w, "run not found")
}

// runRead is GET /api/runs/{id}'s reads: the run's state as KAS sent it and as decoded (inErr says
// why it did not decode), and its asks with whether they were read.
type runRead struct {
	inErr     error
	raw       json.RawMessage
	asks      []marotte.RunAsk
	in        workflow.Inspect
	rev       revSnapshot
	reachable bool
}

// openRun reads a leased run's state and asks together, from one engine read, so one reply can never pair a step
// paused on its question with no asks. An unleased run (a TUI launch) has no cell, so its asks are none, read only
// when the run is over.
func (rs *Runs) openRun(ctx context.Context, workflowID string) (runRead, error) {
	c := rs.cellFor(workflowID)
	if c == nil {
		r, err := rs.rawInspect(ctx, workflowID)
		if err != nil {
			return runRead{}, err
		}
		return runRead{
			raw: r.raw, in: r.in, inErr: r.undecoded,
			reachable: r.undecoded == nil && marotte.RunStatus(r.in.State.Status).Terminal(),
		}, nil
	}
	r, err := rs.readAsks(ctx, c)
	switch {
	case err == nil:
		return runRead{raw: r.raw, in: r.in, asks: wireAsks(r.asks), rev: r.rev, reachable: true}, nil
	case r.raw != nil:
		// A reply about this run that this build cannot parse goes out as KAS gave it; wholeRead refuses one about
		// another run or none.
		return runRead{raw: r.raw, inErr: err, asks: rs.lastAsks(c), reachable: false}, nil
	}
	return runRead{}, err
}

func (rs *Runs) lastAsks(c *askCell) []marotte.RunAsk {
	rs.asks.mu.Lock()
	defer rs.asks.mu.Unlock()
	return c.last.Asks
}

// runExtras are marotte's top-level keys on GET /api/runs/{id}.
type runExtras struct {
	autoResumeStoppedAt time.Time
	silentSince         time.Time
	ends                map[string]marotte.RunStepEnd
	starts              map[string]marotte.RunStepStart
	plan                *marotte.RunPlanUpdate
	controls            *marotte.RunControlsResponse
	displayName         string
	asks                []marotte.RunAsk
	readPosition        uint64
	// rev is the run read's revision (run_rev.go), written when not 0.
	rev           uint64
	asksReachable bool
	// noLog leaves out step_ends and step_starts: the header view carries no per-step facts.
	noLog bool
}

// runReadPosition is a run's read position: the turns its own log holds plus one once KAS reports
// it terminal, else 0. The plus one gives a run that settled with no step turn a position, so it
// lights once; a retry's step turns raise it, so a retried run lights again when it settles.
func runReadPosition(status marotte.RunStatus, turns uint64) uint64 {
	if !status.Terminal() {
		return 0
	}
	return turns + 1
}

// positionedRead is a run read with its log's turn count, taken BEFORE the state: a retry's step
// turn opened after a terminal state was read cannot pair with that state into a position no reply
// describes.
type positionedRead struct {
	turnsErr error
	runRead
	turns uint64
}

func (rs *Runs) positionedRead(ctx context.Context, workflowID string) (positionedRead, error) {
	var p positionedRead
	if rs.log != nil {
		p.turns, p.turnsErr = rs.log.turnHighWater(ctx, workflowID)
	}
	read, err := rs.openRun(ctx, workflowID)
	p.runRead = read
	return p, err
}

// position is the read's runReadPosition; an unreadable state or turn count is an error.
func (p *positionedRead) position() (uint64, error) {
	if err := errors.Join(p.inErr, p.turnsErr); err != nil {
		return 0, err
	}
	return runReadPosition(marotte.RunStatus(p.in.State.Status), p.turns), nil
}

// RunReadBound is the run's read position now, read as GET /api/runs/{id} reads it: the clamp for an
// acknowledgement (command.runOwner). It errors when the run's state or log cannot be read.
func (rs *Runs) RunReadBound(ctx context.Context, workflowID string) (uint64, error) {
	read, err := rs.positionedRead(ctx, workflowID)
	if err != nil {
		return 0, err
	}
	return read.position()
}

// withRunExtras splices marotte's top-level keys before the closing brace of KAS's reply, which stays byte-identical
// and is never decoded: `open_asks`, `step_ends` and `step_starts`, never null because an agent could not tell "none"
// from "unsupported", `asks_reachable`, false when `open_asks` is not a statement that nothing waits, `read_position`
// (runReadPosition), `display_name` (Runs.runName, "" when nothing names the run), `plan_update` when servedPlan
// answers one, `controls` (Runs.controls) when the reply's state carries a status, `auto_resume_stopped_at` when
// marotte stopped resuming the run on its own (runlease.Lease.AutoResumeStoppedAt), `silent_since` when a step's open
// turn has sent nothing past runSilenceBound (Runs.silentSince), and `rev` when a revision describes the read
// (run_rev.go). A reply that is not one JSON object (null aside) is an error.
func withRunExtras(raw json.RawMessage, x *runExtras) (json.RawMessage, error) {
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		body = []byte("{}")
	}
	if body[0] != '{' || !json.Valid(body) {
		return nil, errReplyNotObject
	}
	keys := x.keys()
	head := bytes.TrimRightFunc(body[:len(body)-1], unicode.IsSpace)
	var out bytes.Buffer
	out.Grow(len(body))
	out.Write(head)
	sep := len(head) > 1
	for _, k := range keys {
		v, err := json.Marshal(k.v)
		if err != nil {
			return nil, err
		}
		if sep {
			out.WriteByte(',')
		}
		sep = true
		out.WriteString(`"` + k.name + `":`)
		out.Write(v)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// keys is what withRunExtras writes of x, in order.
func (x *runExtras) keys() []extraKey {
	asks, ends, starts := x.asks, x.ends, x.starts
	if asks == nil {
		asks = []marotte.RunAsk{}
	}
	if ends == nil {
		ends = map[string]marotte.RunStepEnd{}
	}
	if starts == nil {
		starts = map[string]marotte.RunStepStart{}
	}
	keys := []extraKey{
		{name: "open_asks", v: asks},
		{name: "asks_reachable", v: x.asksReachable},
	}
	if !x.noLog {
		keys = append(keys, extraKey{name: "step_ends", v: ends}, extraKey{name: "step_starts", v: starts})
	}
	keys = append(keys,
		extraKey{name: "read_position", v: x.readPosition},
		extraKey{name: "display_name", v: x.displayName},
	)
	if x.rev != 0 {
		keys = append(keys, extraKey{name: "rev", v: x.rev})
	}
	if x.plan != nil {
		keys = append(keys, extraKey{name: "plan_update", v: x.plan})
	}
	if x.controls != nil {
		keys = append(keys, extraKey{name: "controls", v: x.controls})
	}
	if !x.autoResumeStoppedAt.IsZero() {
		keys = append(keys, extraKey{name: "auto_resume_stopped_at", v: x.autoResumeStoppedAt.UTC()})
	}
	if !x.silentSince.IsZero() {
		keys = append(keys, extraKey{name: "silent_since", v: x.silentSince.UTC()})
	}
	return keys
}

// extraKey is one key withRunExtras writes, its name already a JSON string's contents.
type extraKey struct {
	v    any
	name string
}

// errReplyNotObject refuses a KAS reply withRunExtras cannot splice into.
var errReplyNotObject = errors.New("workflow inspect: the reply is not a JSON object")

// handleStepTranscript serves GET /api/runs/{id}/steps?path=: one step's transcript, path one
// workflow.PathKey. A step outside run {id} is a 404 (StepTranscript). Every 4xx is
// settled, so `gone` and `unavailable` are 200s.
func (rr *runRoutes) handleStepTranscript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	nodePath, ok := httpreply.QueryValue(w, r, "path")
	if !ok {
		return
	}
	out, err := rr.runs.stepTranscript(r.Context(), id, nodePath)
	if err != nil {
		if errors.Is(err, errStepUnknown) {
			httpreply.NotFound(w, errStepUnknown.Error())
			return
		}
		slog.Warn("step transcript failed", "workflow_id", logsafe.Field(id), "node_path", logsafe.Field(nodePath),
			"error", err, "detail", rpcerr.Details(err))
		httpreply.InternalError(w, errors.New("step transcript unavailable"))
		return
	}
	httpserver.WriteJSON(w, out)
}

// handleTurnRange serves GET /api/runs/{id}/turns/{turn}?after=<seq>: one step turn's tail from the run's
// log, its open tails and its run_turn stamp. Addressed by turn: a parallel node holds several open turns.
// An unknown turn is 404.
func (rr *runRoutes) handleTurnRange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	turn := r.PathValue("turn")
	if turn == "" {
		httpreply.BadRequest(w, "missing turn id")
		return
	}
	from, ok := parseAfterSeq(r)
	if !ok {
		httpreply.BadRequest(w, "invalid after seq")
		return
	}
	entries, open, stamps, found, err := rr.runs.turnRange(r.Context(), id, turn, from)
	if err != nil {
		slog.Warn("run turn range failed", "workflow_id", logsafe.Field(id),
			"turn", logsafe.Field(turn), "error", err)
		httpreply.InternalError(w, errors.New("run turn unavailable"))
		return
	}
	if !found {
		httpreply.NotFound(w, "this run has no turn with that id")
		return
	}
	httpserver.WriteJSON(w, map[string]any{
		"entries":      nonNilRunEntries(entries),
		"open_entries": nonNilOpenEntries(open),
		"subject":      nonNilStamps(stamps),
	})
}

// parseAfterSeq maps the exclusive ?after= to the log's inclusive lower bound (after+1, or 0 for the
// whole turn including turn_open). Twin of the chat router's parseAfterParam. The type's ceiling is
// refused: it would wrap.
func parseAfterSeq(r *http.Request) (from uint64, ok bool) {
	v := r.URL.Query().Get("after")
	if v == "" {
		return 0, true
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil || n == math.MaxUint64 {
		return 0, false
	}
	return n + 1, true
}

// The three lists travel as `[]`: a null fails the client's array decode and loses the page.
func nonNilRunEntries(e []marotte.Entry) []marotte.Entry {
	if e == nil {
		return []marotte.Entry{}
	}
	return e
}

func nonNilOpenEntries(o []marotte.OpenEntry) []marotte.OpenEntry {
	if o == nil {
		return []marotte.OpenEntry{}
	}
	return o
}

func nonNilStamps(s []marotte.SubjectStamp) []marotte.SubjectStamp {
	if s == nil {
		return []marotte.SubjectStamp{}
	}
	return s
}

// handleLiveRuns serves GET /api/runs/live: every live lease as `{workflow_id, chat_id, executing, started_at}`.
// Presence over local state, no KAS call; staleness errs to keeping.
func (rr *runRoutes) handleLiveRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	rows, stamp := rr.runs.liveRunRowsStamped()
	stamp.Epoch = rr.epoch()
	httpserver.WriteJSON(w, marotte.LiveRunsResponse{Runs: rows, Subject: stamp})
}

// liveRunRowsStamped projects every held lease with the lease store's `runs` version, paired under its lock;
// shared by this route and the SSE connect so they agree. Cannot fail.
func (rs *Runs) liveRunRowsStamped() ([]marotte.LiveRun, *marotte.SubjectStamp) {
	held, version := rs.leaseStore().ListStamped()
	out := make([]marotte.LiveRun, 0, len(held))
	for i := range held {
		out = append(out, liveRunOf(held[i].Row()))
	}
	return out, marotte.NewSubjectStamp(string(subject.KindRuns), "", version)
}

func liveRunOf(r runlease.Row) marotte.LiveRun {
	return marotte.LiveRun{
		WorkflowID: r.WorkflowID, ChatID: r.ChatID, Executing: r.Executing, StartedAt: startMillis(r),
	}
}

// startMillis is the row's start in unix ms, 0 for a row that names none (a removal's).
func startMillis(r runlease.Row) int64 {
	if r.StartedAt.IsZero() {
		return 0
	}
	return r.StartedAt.UnixMilli()
}

// announceLiveRun is the lease store's announcer: one stamped live_run frame per row change. The store calls
// it under its own lock, and Broadcast takes no lock the store's callers hold.
func (b *bus) announceLiveRun(r runlease.Row, live bool, version string) {
	frame := marotte.NewEvent(marotte.EventLiveRun, "", marotte.LiveRunPayload{
		WorkflowID: r.WorkflowID, ChatID: r.ChatID, Live: live, Executing: r.Executing,
		StartedAt: startMillis(r),
	})
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindRuns), "", version)
	b.Broadcast(context.Background(), frame)
}

// head reads one run's current state head, a zero head (status "") only for a run KAS proved unknown (the
// caller's 404): control decisions use the state as of now. A reply with no state, or naming another run or
// none, is an error, never that zero head.
func (rr *runRoutes) head(ctx context.Context, workflowID string) (runHead, error) {
	if rr.runs.absentOnDisk(workflowID) {
		return runHead{}, nil
	}
	r, err := rr.runs.rawInspect(ctx, workflowID)
	if err != nil {
		if workflowNotFound(err) {
			return runHead{}, nil
		}
		return runHead{}, err
	}
	if nErr := workflow.NamesRun(workflowID, r.raw); nErr != nil {
		return runHead{}, nErr
	}
	head, err := headOf(r.raw)
	if err == nil && head.Status == "" {
		return runHead{}, errRunStateUndecodable
	}
	return head, err
}

// absentOnDisk reports a run no run location holds and marotte never removed, which the run reads answer as not found
// before asking the engine, as rawInspect does a removed one: an inspect the engine does not answer spends its whole
// budget, past the browser's own.
func (rs *Runs) absentOnDisk(workflowID string) bool {
	return rs.store != nil && rs.store.Resolve(workflowID) == kirosession.PresenceAbsent
}

// goneOnDisk reports a run absent from disk or recorded as removed by marotte.
func (rs *Runs) goneOnDisk(workflowID string) bool {
	if rs.store == nil {
		return false
	}
	p := rs.store.Resolve(workflowID)
	return p == kirosession.PresenceAbsent || p == kirosession.PresenceRemoved
}

// handleRecipes: GET /api/recipes → the launchable recipe list, bundled + workspace.
func (rr *runRoutes) handleRecipes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	recipes, stale, err := rr.runs.recipeList(r.Context())
	if err != nil {
		slog.Warn("recipe list failed", "error", err, "detail", rpcerr.Details(err))
		if writeEngineSlow(w, err) {
			return
		}
		httpreply.InternalError(w, errors.New("recipe list unavailable"))
		return
	}
	httpserver.WriteJSON(w, marotte.RecipesResponse{Recipes: recipes, Stale: stale})
}

// handleLaunch serves POST /api/runs: one run attached to the request's chat_id; a refusal of the chat or of a recipe
// with a live run answers its marotte.RunLaunchRefusal code.
func (rr *runRoutes) handleLaunch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	var req marotte.RunLaunchRequest
	if !httpreply.DecodeJSON(w, r, &req) {
		return
	}
	if req.ChatID == "" {
		writeLaunchRefusal(w, refuseAttach(marotte.RunLaunchChatRequired))
		return
	}
	defaults := marotte.RunDefaults{Model: req.Model, Effort: req.Effort}
	// Off the request: a browser that gives up must not abandon a run KAS may already have created.
	sent := make(chan struct{})
	rr.runs.lifecycle.answerEngineMutation(w, r, engineMutation{
		verb: "run launch",
		sent: sent,
		call: func(ctx context.Context) engineReply {
			id, name, warnings, err := rr.runs.launch(ctx, req.Source, req.Inputs, defaults,
				marotte.ChatID(req.ChatID), func() { close(sent) })
			if err != nil {
				return engineReply{err: launchLogErr(err), write: func(w http.ResponseWriter) { writeLaunchErr(w, err) }}
			}
			body := marotte.RunLaunchedResponse{WorkflowID: id, Name: name, Warnings: warnings}
			return engineReply{write: func(w http.ResponseWriter) { httpserver.WriteJSON(w, body) }, applied: true}
		},
	})
}

// launchFailures answers each launch failure of the request's own making with its code and the sentence naming its
// fix; none repeats the request or kiro-cli's words, since a source or an engine's text can carry a credential.
var launchFailures = []struct {
	err  error
	text string
	code marotte.RunLaunchRefusal
}{
	{err: errMissingRecipeSource, code: marotte.RunLaunchSourceRequired, text: "The request names no recipe, so no " +
		"run was created. Pass source, a recipe's source from GET /api/recipes."},
	{err: errUnknownRecipe, code: marotte.RunLaunchRecipeUnknown, text: "No recipe has this source, so no run was " +
		"created. Pass a recipe's source from GET /api/recipes."},
	{err: errAgentNameInvalid, code: marotte.RunLaunchAgentNameInvalid, text: "The agent:// source names no agent " +
		"kiro-cli accepts, so no run was created. Pass agent://<name>, the name in letters, digits, '.', '_' or '-'."},
	{err: errAgentPromptRequired, code: marotte.RunLaunchAgentPromptRequired, text: "An agent run needs a prompt, so " +
		"no run was created. Pass inputs.prompt."},
}

const launchRefusedText = "kiro-cli refused to launch the recipe, so no run was created. Check the recipe and its " +
	"inputs in GET /api/recipes, then launch again."

// writeLaunchErr answers a failed launch. A failure past the refusals marotte names is logged by its kind and engine
// class only, for the reason launchFailures gives.
func writeLaunchErr(w http.ResponseWriter, err error) {
	if writeDefaultsErr(w, err) || writeLaunchRefusal(w, err) || writeStatusErr(w, err) {
		return
	}
	if busy, ok := errors.AsType[*schedule.BusyError](err); ok {
		httpserver.WriteJSONStatus(w, http.StatusConflict,
			httpreply.ErrorJSONWithCode(busy.Error(), string(marotte.RunLaunchRecipeBusy)))
		return
	}
	for _, f := range launchFailures {
		if errors.Is(err, f.err) {
			slog.Info("run launch refused", "code", f.code)
			httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(f.text, string(f.code)))
			return
		}
	}
	m, _ := rpcerr.MappedOf(err)
	for _, lost := range launchUnconfirmed {
		if errors.Is(err, lost) {
			slog.Warn("run launch failed", "kind", "unconfirmed", "engine_class", m.ErrorType)
			httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON(lost.Error()))
			return
		}
	}
	if writeEngineSlow(w, err) {
		return
	}
	slog.Warn("run launch failed", "code", marotte.RunLaunchRefused, "engine_class", m.ErrorType)
	httpserver.WriteJSONStatus(w, http.StatusBadRequest,
		httpreply.ErrorJSONWithCode(launchRefusedText, string(marotte.RunLaunchRefused)))
}

// launchUnconfirmed are the launch failures that leave whether a run exists unknown (502).
var launchUnconfirmed = []error{errLaunchUnconfirmed, errLaunchNewUnconfirmed, errLaunchUnremoved}

// launchLogErr is a failed launch as the log holds it once its request was answered still_applying
// (engineReply.err): the code writeLaunchErr would answer and kiro-cli's error class, for the reason launchFailures
// gives.
func launchLogErr(err error) error {
	m, _ := rpcerr.MappedOf(err)
	return fmt.Errorf("the run launch failed: %s (engine class %q)", launchErrCode(err), m.ErrorType)
}

// launchErrCode names err as writeLaunchErr answers it, in the same order.
func launchErrCode(err error) string {
	switch {
	case errors.Is(err, errDefaultsRefused):
		return "defaults_refused"
	case errors.Is(err, errDefaultsUncheckable):
		return modelListUnreadableCode
	}
	if r, ok := errors.AsType[*attachRefusalError](err); ok {
		return string(r.code)
	}
	if status, reason, ok := command.StatusOf(err); ok {
		if reason != "" {
			return reason
		}
		return strconv.Itoa(status)
	}
	if _, ok := errors.AsType[*schedule.BusyError](err); ok {
		return string(marotte.RunLaunchRecipeBusy)
	}
	for _, f := range launchFailures {
		if errors.Is(err, f.err) {
			return string(f.code)
		}
	}
	if slices.ContainsFunc(launchUnconfirmed, func(lost error) bool { return errors.Is(err, lost) }) {
		return "unconfirmed"
	}
	switch {
	case errors.Is(err, errRecipeListSlow):
		return recipeListSlowCode
	case errors.Is(err, errEngineSlow):
		return engineSlowCode
	}
	return string(marotte.RunLaunchRefused)
}

// The reply confirms the ask; the terminal frame follows the stop.
func (rr *runRoutes) handleCancel(w http.ResponseWriter, r *http.Request) {
	rr.controlHandler(w, r, runVerbCancel)
}

// handleControls serves GET /api/runs/{id}/controls: what may be done and why not
// (marotte.RunControlsResponse), the `controls` the run read carries, for a caller that wants no more.
func (rr *runRoutes) handleControls(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	head, err := rr.head(r.Context(), id)
	if err != nil {
		slog.Warn("run controls: status read failed",
			"workflow_id", logsafe.Field(id), "error", err, "detail", rpcerr.Details(err))
		httpreply.InternalError(w, errors.New("run controls unavailable"))
		return
	}
	if head.Status == "" {
		httpreply.NotFound(w, "run not found")
		return
	}
	httpserver.WriteJSON(w, rr.runs.controls(id, &head))
}

func (rr *runRoutes) handleExtend(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	var body marotte.RunExtendRequest
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if body.NodeID == "" {
		httpreply.BadRequest(w, "missing node id")
		return
	}
	if body.Iterations < 1 || body.Iterations > maxExtendIterations {
		httpreply.BadRequest(w, "iterations must be between 1 and 1000")
		return
	}
	if _, ok := rr.permits(w, r, verbExtend, id); !ok {
		return
	}
	rr.writeRepeatResult(w, verbExtend, id,
		rr.runs.extendRepeat(r.Context(), id, body.NodeID, body.Iterations, callerOf(r)))
}

func (rr *runRoutes) handleFinishLoop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	var body marotte.RunFinishLoopRequest
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if body.NodeID == "" {
		httpreply.BadRequest(w, "missing node id")
		return
	}
	if _, ok := rr.permits(w, r, verbFinishLoop, id); !ok {
		return
	}
	rr.writeRepeatResult(w, verbFinishLoop, id, rr.runs.finishRepeat(r.Context(), id, body.NodeID, callerOf(r)))
}

// writeRepeatResult answers the repeat verbs: an {updated:false} decline 409 with KAS's reason, anything else as a run
// control.
func (rr *runRoutes) writeRepeatResult(w http.ResponseWriter, verb, id string, err error) {
	switch {
	case err == nil:
		httpserver.OK(w)
	case errors.Is(err, errStepStatusRefused):
		httpreply.Conflict(w, rpcerr.Text(err))
	default:
		rr.writeControlErr(w, verb, id, err)
	}
}

// handlePause and handleResume share cancel's shape; the affordance table gates them.
func (rr *runRoutes) handlePause(w http.ResponseWriter, r *http.Request) {
	rr.controlHandler(w, r, runVerbPause)
}

func (rr *runRoutes) handleResume(w http.ResponseWriter, r *http.Request) {
	rr.controlHandler(w, r, runVerbResume)
}

// handleRetry serves POST /api/runs/{id}/retry and reports what was reset, so its own handler: runVerb
// answers `error` alone.
func (rr *runRoutes) handleRetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	// The gate's read sits inside the retry's own deadline, so the whole retry answers inside the client's budget.
	ctx, cancel := context.WithTimeout(r.Context(), retryTimeout)
	defer cancel()
	// Read before the gate's read, so a retry sent during that read counts as one that overtook this one.
	sent := rr.runs.retrySends.at(id)
	aff, ok := rr.permits(w, r.WithContext(ctx), verbRetry, id)
	if !ok {
		return
	}
	out, err := rr.runs.retry(ctx, id, aff, sent)
	if err != nil {
		rr.writeControlErr(w, verbRetry, id, err)
		return
	}
	httpserver.WriteJSON(w, out)
}

// handleDelete serves DELETE /api/runs/{id}: removes the run from KAS and drops marotte's lease, timer and reason. Unrecoverable.
func (rr *runRoutes) handleDelete(w http.ResponseWriter, r *http.Request) {
	rr.controlHandler(w, r, runVerbDelete)
}

// REST: a parentless run's ask has no chat id.
func (rr *runRoutes) handleAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	var body marotte.RunAnswerRequest
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if !rr.reportsSomewhere(w, r, "answer", id, nil) {
		return
	}
	err := rr.runs.answerInput(r.Context(), id, body.AskID, body.Text, apiCaller(r))
	switch {
	case err == nil:
		httpserver.OK(w)
	case writeStatusErr(w, err):
	case errors.Is(err, errStepUnrecorded):
		// placeStepMessage logged the fault.
		httpreply.ServerError(w, errStepUnrecorded.Error(), nil)
	case errors.Is(err, errStepUnconfirmed):
		// sendStepWords logged the fault.
		httpreply.ServerError(w, errStepUnconfirmed.Error(), nil)
	case errors.Is(err, errRunNotListed):
		httpreply.NotFound(w, errRunNotListed.Error())
	case errors.Is(err, errRunHostSlow), errors.Is(err, errRunUnread), engineHoldsSession(err),
		errors.Is(err, runlease.ErrNoHostSecurity), errors.Is(err, errLaunchSessionUnavailable),
		errors.Is(err, errSessionKeptForRuns):
		rr.writeControlErr(w, "answer", id, err)
	case errors.Is(err, errRunHostStart):
		// A failed host session is this server's fault.
		slog.Warn("run answer: could not host the run", "workflow_id", logsafe.Field(id),
			"ask_id", logsafe.Field(body.AskID), "error", err)
		httpreply.InternalError(w, errors.New("answer failed"))
	default:
		slog.Warn("run answer failed", "workflow_id", logsafe.Field(id), "ask_id", logsafe.Field(body.AskID),
			"error", err, "detail", rpcerr.Details(err))
		httpreply.BadRequest(w, rpcerr.Text(err))
	}
}

// stepAddress reads a step verb's run id and its path query parameter, one workflow.PathKey. The
// workflow id and the node path are independent: the run's own inspect, read by each verb, decides
// whether the path is one of its steps.
func stepAddress(w http.ResponseWriter, r *http.Request) (id, nodePath string, ok bool) {
	nodePath, ok = httpreply.QueryValue(w, r, "path")
	return r.PathValue("id"), nodePath, ok
}

// handleStepMessage serves POST /api/runs/{id}/steps/message?path=.
func (rr *runRoutes) handleStepMessage(w http.ResponseWriter, r *http.Request) {
	id, nodePath, ok := stepAddress(w, r)
	if !ok {
		return
	}
	var body marotte.RunStepMessageRequest
	if !httpreply.DecodeJSON(w, r, &body) || !rr.reportsSomewhere(w, r, "message", id, nil) {
		return
	}
	out, err := rr.runs.messageStep(r.Context(), rr.runs.residentUntil(rr.runs.lifecycle.answerDeadline()),
		id, nodePath, body.Text, body.MessageID, body.AskID, apiCaller(r))
	if err != nil {
		rr.writeStepErr(w, "message", id, nodePath, err)
		return
	}
	httpserver.WriteJSON(w, out)
}

// handleStepSteerRemove serves POST /api/runs/{id}/steps/steer-remove?path=.
func (rr *runRoutes) handleStepSteerRemove(w http.ResponseWriter, r *http.Request) {
	id, nodePath, ok := stepAddress(w, r)
	if !ok {
		return
	}
	var body marotte.RunStepSteerRequest
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	if err := rr.runs.removeStepSteer(r.Context(), id, nodePath, body.SteerID); err != nil {
		rr.writeStepErr(w, "steer remove", id, nodePath, err)
		return
	}
	httpserver.WriteJSON(w, map[string]string{"deleted": body.SteerID})
}

// handleStepSteerClear serves POST /api/runs/{id}/steps/steer-clear?path=.
func (rr *runRoutes) handleStepSteerClear(w http.ResponseWriter, r *http.Request) {
	id, nodePath, ok := stepAddress(w, r)
	if !ok {
		return
	}
	if err := rr.runs.clearStepSteers(r.Context(), id, nodePath); err != nil {
		rr.writeStepErr(w, "steer clear", id, nodePath, err)
		return
	}
	httpserver.OK(w)
}

// handleStepEnd serves POST /api/runs/{id}/steps/end?path=.
func (rr *runRoutes) handleStepEnd(w http.ResponseWriter, r *http.Request) {
	id, nodePath, ok := stepAddress(w, r)
	if !ok {
		return
	}
	var body marotte.RunStepEndRequest
	if !httpreply.DecodeJSON(w, r, &body) || !rr.reportsSomewhere(w, r, verbEndStep, id, nil) {
		return
	}
	if err := rr.runs.endStep(r.Context(), id, nodePath, string(body.Status), body.Reason, callerOf(r)); err != nil {
		rr.writeStepErr(w, verbEndStep, id, nodePath, err)
		return
	}
	httpserver.OK(w)
}

// writeStatusErr answers an error that names its own status, with its machine reason as `code`,
// reporting whether it did.
func writeStatusErr(w http.ResponseWriter, err error) bool {
	status, reason, ok := command.StatusOf(err)
	if !ok {
		return false
	}
	body := httpreply.ErrorJSON(rpcerr.Text(err))
	if reason != "" {
		// `code`, the key a REST client's error reads its machine reason from.
		body = httpreply.ErrorJSONWithCode(rpcerr.Text(err), reason)
	}
	httpserver.WriteJSONStatus(w, status, body)
	return true
}

// A refusal keeps its status and reason; a failed read or host load is graded as the run verbs grade it.
func (rr *runRoutes) writeStepErr(w http.ResponseWriter, verb, id, nodePath string, err error) {
	if writeStatusErr(w, err) {
		return
	}
	switch {
	case errors.Is(err, errStepUnknown):
		httpreply.NotFound(w, errStepUnknown.Error())
	case errors.Is(err, errStepUnreadable):
		writeInspectErr(w, id, err)
	case errors.Is(err, errStepUnrecorded):
		// placeStepMessage logged the fault.
		httpreply.ServerError(w, errStepUnrecorded.Error(), nil)
	case errors.Is(err, errStepUnconfirmed):
		httpreply.ServerError(w, errStepUnconfirmed.Error(), nil)
	case errors.Is(err, errStepStatusRefused):
		httpreply.Conflict(w, rpcerr.Text(err))
	default:
		slog.Info("run step "+verb+" failed", "workflow_id", logsafe.Field(id), "node_path", logsafe.Field(nodePath))
		rr.writeControlErr(w, verb, id, err)
	}
}

// runVerb describes one run-control verb: how to issue it and its legal statuses. The gate exists because
// KAS refuses with -32603 throws; it is one trip stale.
type runVerb struct {
	name  string
	issue func(*Runs, context.Context, string, controlCaller) error
	// method is explicit on every verb.
	method string
	// from lists legal statuses; empty is unrestricted.
	from []marotte.RunStatus
	// advances marks a verb that restarts work, which only a run something live reports on takes (reportingChat).
	advances bool
}

var (
	runVerbCancel = runVerb{
		name: verbCancel,
		// Unrestricted: cancel is the tab-close gesture; KAS is idempotent on a terminal run.
		issue:  (*Runs).cancel,
		method: http.MethodPost,
	}
	runVerbPause = runVerb{
		name:   verbPause,
		issue:  (*Runs).pause,
		method: http.MethodPost,
		from:   []marotte.RunStatus{marotte.RunStatusRunning},
	}
	runVerbResume = runVerb{
		name:     verbResume,
		issue:    (*Runs).resume,
		method:   http.MethodPost,
		from:     []marotte.RunStatus{marotte.RunStatusPaused},
		advances: true,
	}
	// Unrestricted, and the only way a row leaves History.
	runVerbDelete = runVerb{
		name: verbDelete,
		issue: func(rs *Runs, ctx context.Context, id string, _ controlCaller) error {
			return rs.delete(ctx, id)
		},
		method: http.MethodDelete,
	}
)

// verbUnavailableText refuses verb for a run in status.
func verbUnavailableText(verb, status string) string {
	return verb + " is not available for a " + status + " run"
}

// verbDelete is the History row's delete, kept out of run_affordance.go's table since it is never drawn as a control.
const verbDelete = "delete"

// permits gates one verb that restarts or advances the run on what reports on it (reportsSomewhere) and on the run's
// affordance, writing the refusal (its sentence, else the status), and returns the affordance for the verb to act on.
func (rr *runRoutes) permits(
	w http.ResponseWriter, r *http.Request, verb, id string,
) (*runAffordance, bool) {
	head, err := rr.head(r.Context(), id)
	if err != nil {
		writeHeadErr(w, verb, id, err)
		return nil, false
	}
	status := head.Status
	if status == "" {
		httpreply.NotFound(w, "run not found")
		return nil, false
	}
	// A retry asks under the one owner scan it hosts the run from (retryOrigin).
	if verb != verbRetry && !rr.reportsSomewhere(w, r, verb, id, &head) {
		return nil, false
	}
	aff := rr.runs.affordance(id, &head)
	if aff.permits(verb) {
		return aff, true
	}
	slog.Info("run control refused", "verb", verb, "workflow_id", logsafe.Field(id), "status", status)
	if sentence := aff.refusal(verb); sentence != "" {
		httpreply.Conflict(w, sentence)
		return aff, false
	}
	httpreply.Conflict(w, verbUnavailableText(verb, status))
	return aff, false
}

const runClaimInFlightText = "Another action on this run is already under way. Refresh to see the result."

const deleteUnconfirmedText = "The delete was sent, but its answer was lost. " +
	"The run takes no messages until marotte confirms whether it is gone."

const controlUnreadText = "The run control was sent but its answer could not be read. " +
	"Refresh the run to see where it is."

// codeRunNotReached is the code of every answer to a verb that never reached its run, which the client reads as a
// write that ran nothing.
const codeRunNotReached = "run_not_reached"

// writeHeadErr answers a verb whose gate read of the run failed: 503 when kiro-cli did not answer it, since a later
// try usually reads it, else 500.
func writeHeadErr(w http.ResponseWriter, verb, id string, err error) {
	slog.Warn("run control: status read failed",
		"verb", verb, "workflow_id", logsafe.Field(id), "error", err, "detail", rpcerr.Details(err))
	if rErr := runReadErr(err); errors.Is(rErr, errRunUnread) {
		writeNotReached(w, http.StatusServiceUnavailable, errRunUnread.Error())
		return
	}
	writeNotReached(w, http.StatusInternalServerError, verb+" failed")
}

func writeNotReached(w http.ResponseWriter, status int, text string) {
	httpserver.WriteJSONStatus(w, status, httpreply.ErrorJSONWithCode(text, codeRunNotReached))
}

// gaveUpText is the sentence a verb that gave up waiting answers: on the run's read, else on its session or another
// verb holding it.
func gaveUpText(err error) string {
	if errors.Is(err, errRunUnread) {
		return errRunUnread.Error()
	}
	return errRunHostSlow.Error()
}

// launchRefusalText is what verb answers when its run's launching session cannot be loaded here: the cause (the
// missing security profile, or the chat having left that session, when that is it), then the controls the run still
// offers. Retry is the one verb a failed or aborted run offers, and that run offers no cancel (runStatusVerbs).
func launchRefusalText(verb string, err error) string {
	cause := launchSessionUnavailableText
	switch {
	case errors.Is(err, runlease.ErrNoHostSecurity):
		cause = runlease.ErrNoHostSecurity.Error() + "."
	case errors.Is(err, errLaunchedFromEarlierSession):
		cause = launchedEarlierText
	}
	if verb == verbRetry {
		return cause + " Delete still works."
	}
	return cause + " Cancel and delete still work."
}

// writeControlErr answers a verb that reached KAS and failed: a refusal forwards KAS's actionable sentence;
// InternalError is for faults that are not the reader's.
func (*runRoutes) writeControlErr(w http.ResponseWriter, verb, id string, err error) {
	if writeStatusErr(w, err) || writeUnsentControlErr(w, verb, id, err) {
		return
	}
	switch {
	case errors.Is(err, errRunNotListed):
		httpreply.NotFound(w, errRunNotListed.Error())
	case workflowNotFound(err):
		httpreply.NotFound(w, "run not found")
	case errors.Is(err, errLaunchSessionUnavailable), errors.Is(err, runlease.ErrNoHostSecurity):
		// A state of the run.
		slog.Info("run control unavailable: the run's launching session cannot be loaded here",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err)
		httpreply.Conflict(w, launchRefusalText(verb, err))
	case errors.Is(err, errRunDeleting):
		httpreply.Conflict(w, "This run is already being deleted.")
	case errors.Is(err, errDeleteUnconfirmed):
		slog.Warn("run control sent but its answer was lost",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err)
		httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON(deleteUnconfirmedText))
	case errors.Is(err, errRetryOutcomeUnknown):
		slog.Warn("run control sent but not answered in time; it may still apply",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err)
		httpserver.WriteJSONStatus(w, http.StatusGatewayTimeout,
			httpreply.ErrorJSONWithCode(errRetryOutcomeUnknown.Error(), stillApplyingCode))
	case errors.Is(err, errRetryOutcomeUnreadable):
		// KAS accepted the verb and only its report is unusable: 502, sending the reader to a refresh.
		slog.Warn("run control landed but its report could not be read",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err)
		httpserver.WriteJSONStatus(w, http.StatusBadGateway,
			httpreply.ErrorJSON(errRetryOutcomeUnreadable.Error()))
	case errors.Is(err, workflow.ErrJustClaimed):
		// KAS says "another process", but on one engine it queues a second claim and refuses only once the holder
		// overstayed its 30 s claim TTL (kiro-cli 2.31.0 takeLocalClaimTurn).
		slog.Info("run control refused: another claim on the run is in flight",
			"verb", verb, "workflow_id", logsafe.Field(id), "detail", rpcerr.Details(err))
		httpreply.Conflict(w, runClaimInFlightText)
	case marotte.ReplyUnread(err):
		slog.Warn("run control sent but its answer could not be read",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err)
		httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON(controlUnreadText))
	case isRPCRefusal(err):
		// KAS's sentence names the reason, and the fix is often the reader's.
		slog.Info("run control refused by the workflow engine",
			"verb", verb, "workflow_id", logsafe.Field(id), "detail", rpcerr.Details(err))
		httpreply.Conflict(w, rpcerr.Text(err))
	default:
		slog.Warn("run control failed",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err, "detail", rpcerr.Details(err))
		httpreply.InternalError(w, errors.New(verb+" failed"))
	}
}

// writeUnsentControlErr answers a verb that never reached the run (a busy schedule, a run host that timed out or
// failed to start, a launching session kiro-cli still holds or the chat keeps for its runs) and reports whether err
// was one. It runs before writeControlErr's own arms: a host load KAS refused wraps an *RPCError under
// errRunHostStart.
func writeUnsentControlErr(w http.ResponseWriter, verb, id string, err error) bool {
	busy, isBusy := errors.AsType[*schedule.BusyError](err)
	switch {
	case isBusy:
		httpreply.Conflict(w, busy.Error())
	case errors.Is(err, errRunHostSlow), errors.Is(err, errRunUnread):
		slog.Warn("run control timed out waiting for the run, so nothing was sent",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err)
		writeNotReached(w, http.StatusServiceUnavailable, gaveUpText(err))
	case errors.Is(err, errSessionKeptForRuns):
		slog.Warn("run control not sent: kiro-cli refused to load the run's launching session",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err, "detail", rpcerr.Details(err))
		writeNotReached(w, http.StatusServiceUnavailable, keptForRunsText)
	case engineHoldsSession(err):
		slog.Warn("run control refused: kiro-cli has not released the run's launching session",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err)
		writeNotReached(w, http.StatusServiceUnavailable, marotte.ErrSessionClosing.Error())
	case errors.Is(err, errRunHostStart):
		slog.Warn("run control failed",
			"verb", verb, "workflow_id", logsafe.Field(id), "error", err, "detail", rpcerr.Details(err))
		writeNotReached(w, http.StatusInternalServerError, verb+" failed")
	default:
		return false
	}
	return true
}

// keptForRunsText answers a verb whose launching chat's session kiro-cli refused to load while its runs keep it.
const keptForRunsText = "kiro-cli could not reopen the session of the chat that launched this run, so nothing was " +
	"sent. The chat keeps that session for its runs; try again."

// engineHoldsSession reports a session kiro-cli has not let go of, whose remedy is an engine restart; a chat's close
// also matches ErrSessionClosing and is excluded.
func engineHoldsSession(err error) bool {
	return errors.Is(err, marotte.ErrSessionClosing) && !errors.Is(err, marotte.ErrChatClosedDuringCall)
}

// isRPCRefusal reports whether the failure is KAS's answer rather than a local fault, at any wrapping depth.
func isRPCRefusal(err error) bool {
	_, ok := errors.AsType[*marotte.RPCError](err)
	return ok
}

// apiCaller is the caller a run route records on the words r sends a step: an unnamed API caller for a request
// apicaller.Is reads as a program's, nil for the user's page. A run route takes no label.
func apiCaller(r *http.Request) *marotte.Caller {
	if apicaller.Is(r) {
		return &marotte.Caller{}
	}
	return nil
}

// callerOf is who sent r, as apicaller.Is reads the request.
func callerOf(r *http.Request) controlCaller {
	if apicaller.Is(r) {
		return callerAPI
	}
	return callerPage
}

func (rr *runRoutes) controlHandler(w http.ResponseWriter, r *http.Request, verb runVerb) {
	if r.Method != verb.method {
		httpreply.MethodNotAllowed(w, verb.method)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		httpreply.BadRequest(w, "missing workflow id")
		return
	}
	if len(verb.from) > 0 {
		head, err := rr.head(r.Context(), id)
		status := head.Status
		if err != nil {
			writeHeadErr(w, verb.name, id, err)
			return
		}
		if status == "" {
			httpreply.NotFound(w, "run not found")
			return
		}
		if !slices.Contains(verb.from, marotte.RunStatus(status)) {
			httpreply.Conflict(w, verbUnavailableText(verb.name, status))
			return
		}
		if verb.advances && !rr.reportsSomewhere(w, r, verb.name, id, &head) {
			return
		}
	}
	if err := verb.issue(rr.runs, r.Context(), id, callerOf(r)); err != nil {
		rr.writeControlErr(w, verb.name, id, err)
		return
	}
	httpserver.OK(w)
}
