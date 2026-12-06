package agent

// GET /api/runs/health against a real run host, ask core and run-attention ledger, kiro-cli faked at the bridge: how
// each leased run of a chat stands, from what marotte holds.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/workflow"
)

// healthGet serves GET /api/runs/health?<query> on h's run routes, answering the status and the raw body.
func healthGet(t *testing.T, h *Runtime, query string) (int, []byte) {
	t.Helper()
	mux := http.NewServeMux()
	(&runRoutes{runs: h.runs, epoch: h.Epoch}).register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/runs/health?"+query, nil))
	return rec.Code, rec.Body.Bytes()
}

// healthRead is a 200 answer to GET /api/runs/health?<query>, failing t on any other.
func healthRead(t *testing.T, h *Runtime, query string) marotte.RunsHealthResponse {
	t.Helper()
	code, body := healthGet(t, h, query)
	if code != http.StatusOK {
		t.Fatalf("GET /api/runs/health?%s = %d %s, want 200", query, code, body)
	}
	var out marotte.RunsHealthResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	return out
}

// healthRow is run id's row in GET /api/runs/health?all=1, failing t when it lists none.
func healthRow(t *testing.T, h *Runtime, id string) marotte.RunHealthRow {
	t.Helper()
	for _, r := range healthRead(t, h, "all=1").Runs {
		if r.WorkflowID == id {
			return r
		}
	}
	t.Fatalf("the health read lists no run %s", id)
	return marotte.RunHealthRow{}
}

func runRowOf(rows []marotte.RunHealthRow, id string) (marotte.RunHealthRow, bool) {
	i := slices.IndexFunc(rows, func(r marotte.RunHealthRow) bool { return r.WorkflowID == id })
	if i < 0 {
		return marotte.RunHealthRow{}, false
	}
	return rows[i], true
}

func stepRowOf(r marotte.RunHealthRow, nodeID string) (marotte.StepHealthRow, bool) {
	i := slices.IndexFunc(r.Steps, func(s marotte.StepHealthRow) bool { return s.NodeID == nodeID })
	if i < 0 {
		return marotte.StepHealthRow{}, false
	}
	return r.Steps[i], true
}

// lineOf is the line of lines that names run id, "" for none.
func runLineOf(lines []string, id string) string {
	for _, l := range lines {
		if strings.HasPrefix(l, "- "+id+" ") || strings.HasPrefix(l, "- "+id+":") {
			return l
		}
	}
	return ""
}

// inspectCalls counts the rig's inspect calls.
func (g *attnRig) inspectCalls() int {
	n := 0
	for _, m := range g.br.callLog() {
		if m == methodKiroWorkflowInspect {
			n++
		}
	}
	return n
}

// A chat's runs answer by chat and by session, each with its state, since when, why and next move, the hung step's
// open call, and the wake's line for every run that is not healthy; a run at its cap is listed with a line though no
// wake names it; the read costs no engine call and mints no run revision.
func TestRunsHealth_AChatsRuns(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	// The chat is busy throughout, so no wake settles and tells it of the empty answer.
	g.host.mu.Lock()
	g.host.refuse = command.StatusError(http.StatusConflict, errors.New("busy"))
	g.host.mu.Unlock()
	const (
		steadyRun = "wf_00000000000000e1"
		parkRun   = "wf_00000000000000e2"
		hungRun   = "wf_00000000000000e4"
		emptyRun  = "wf_00000000000000e5"
		capped    = "wf_00000000000000e6"
	)
	g.launch(t, steadyRun, "steady")
	steady := g.openStep(t, steadyRun, "lane")
	g.read(t, steadyRun, runningTree(t, steadyRun, "lane"))
	g.launch(t, parkRun, "perf")
	g.read(t, parkRun, retarget(t, reparkFixture, parkRun))
	g.launch(t, branchRun, "lanes")
	g.read(t, branchRun, recordedReply(t, "branch-engine-paused"))
	g.launch(t, hungRun, "seats")
	hung := g.openStep(t, hungRun, "probe")
	turn, _ := g.h.runs.RunOpenTurn(hungRun, hung)
	callAt := g.clk.now()
	if _, err := turn.ToolCall(t.Context(), "", &marotte.EntryToolCall{ID: "call-1", Title: "go test ./...", Kind: marotte.ToolKindExecute}); err != nil {
		t.Fatalf("Setup: tool call: %v", err)
	}
	g.read(t, hungRun, runningTree(t, hungRun, "probe"))
	g.launch(t, emptyRun, "review")
	emptyPath := g.gradeStep(t, emptyRun, "seat-b", workflow.UnfinishedEmptyAnswer)
	g.launch(t, capped, "repeat")
	g.read(t, capped, retarget(t, "at-cap", capped))
	g.clk.advance(40 * time.Minute)
	// A text entry is filed once the next one opens.
	g.stepSays(t, steadyRun, steady, "still working")
	g.stepSays(t, steadyRun, steady, "nearly there")
	joinInflight(g.h)

	inspects := g.inspectCalls()
	revs := len(eventsOfType(g.h, marotte.EventRunRev))
	byChat := healthRead(t, g.h, "chat="+string(parkChat))
	bySession := healthRead(t, g.h, "session="+parkSession)
	joinInflight(g.h)
	if n := g.inspectCalls() - inspects; n != 0 {
		t.Errorf("the two reads made %d inspect calls, want none", n)
	}
	if n := len(eventsOfType(g.h, marotte.EventRunRev)) - revs; n != 0 {
		t.Errorf("the two reads minted %d run revisions, want none", n)
	}

	for name, out := range map[string]marotte.RunsHealthResponse{"by chat": byChat, "by session": bySession} {
		t.Run(name, func(t *testing.T) {
			if out.ChatID != string(parkChat) || out.ChatName != "A" {
				t.Errorf("chat = %q %q, want %q \"A\"", out.ChatID, out.ChatName, parkChat)
			}
			if out.Subject == nil || out.Subject.Kind != "runs" {
				t.Errorf("subject = %+v, want the runs stamp", out.Subject)
			}
			if len(out.Runs) != 6 {
				t.Fatalf("runs = %d, want the chat's six", len(out.Runs))
			}
			if !strings.HasPrefix(out.Summary, "5 of 6 runs") {
				t.Errorf("summary = %q, want five of six runs needing attention", out.Summary)
			}
			want := map[string]workflow.HealthState{
				steadyRun: workflow.HealthHealthy, parkRun: workflow.HealthParkedSilently,
				branchRun: workflow.HealthEnginePaused, hungRun: workflow.HealthHung,
				emptyRun: workflow.HealthUnfinishedStep, capped: workflow.HealthAtCap,
			}
			for id, state := range want {
				r, ok := runRowOf(out.Runs, id)
				if !ok {
					t.Errorf("run %s is not listed", id)
					continue
				}
				if r.Health != string(state) || r.ChatID != string(parkChat) || !r.AsksReachable || r.Rev == 0 {
					t.Errorf("run %s = %+v, want %s on %s, reachable, with its revision", id, r, state, parkChat)
				}
				line := runLineOf(out.Lines, id)
				if state == workflow.HealthHealthy {
					if line != "" {
						t.Errorf("the healthy run has a line: %q", line)
					}
					continue
				}
				if r.Since == nil || r.Why == "" || r.Next == "" {
					t.Errorf("run %s = %+v, want since, why and next", id, r)
				}
				if !strings.Contains(line, stateWords(state)) || !strings.HasSuffix(line, r.Why) {
					t.Errorf("run %s's line = %q, want its state and its why %q", id, line, r.Why)
				}
			}
			if r, _ := runRowOf(out.Runs, steadyRun); len(r.Steps) != 1 || r.Steps[0].LastActivityAt == nil {
				t.Errorf("the healthy run's steps = %+v, want its running step with its last activity", r.Steps)
			}
			r, _ := runRowOf(out.Runs, hungRun)
			s, ok := stepRowOf(r, "probe")
			if !ok || s.Health != string(workflow.HealthHung) || s.OpenTool == nil {
				t.Fatalf("the hung step = %+v, want hung with its open call", s)
			}
			if oc := s.OpenTool; oc.Title != "go test ./..." || oc.Kind != string(marotte.ToolKindExecute) || !oc.StartedAt.Equal(callAt) {
				t.Errorf("open_tool = %+v, want the shell call started at %v", oc, callAt)
			}
			if !strings.Contains(r.Next, "tail") {
				t.Errorf("the hung run's next = %q, want it to read the step's tail", r.Next)
			}
			r, _ = runRowOf(out.Runs, parkRun)
			if !strings.Contains(r.Why, "no signal") || !strings.Contains(r.Next, "send_message") {
				t.Errorf("the re-parked run = %+v, want why no signal and next naming send_message", r)
			}
			r, _ = runRowOf(out.Runs, branchRun)
			if s, ok := stepRowOf(r, "media-build"); !ok || s.Health != string(workflow.HealthEnginePaused) || !strings.Contains(s.Next, "siblings") {
				t.Errorf("the engine-paused branch = %+v, want engine_paused with the siblings' wait in next", s)
			}
			r, _ = runRowOf(out.Runs, emptyRun)
			if s, ok := stepRowOf(r, "seat-b"); !ok || s.Next != stepEmptyAnswerNoteText(emptyRun, "review", emptyPath, "step-session-1", false) {
				t.Errorf("the empty answer's next = %q, want the empty-answer advice", s.Next)
			}
		})
	}
	if out := healthRead(t, g.h, "chat="+string(parkChat)); !slices.Equal(out.Lines, byChat.Lines) {
		t.Errorf("a second read's lines = %q, want the first's %q", out.Lines, byChat.Lines)
	}
}

// The wake names the health read for its chat by id, and its unfinished-step line points at the read's next move.
func TestRunsHealth_TheWakeNamesTheRead(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	const id = "wf_00000000000000e7"
	g.launch(t, id, "review")
	g.gradeStep(t, id, "seat-b", workflow.UnfinishedEmptyAnswer)
	g.deliver()
	wakes := g.awaitWakes(t, 1)
	if len(wakes) != 1 {
		t.Fatalf("c1 got %d wakes, want one: %q", len(wakes), wakes)
	}
	details := `Details: curl -s "` + testServerAddr + `/api/runs/health?chat=` + string(parkChat) + `"`
	if !strings.HasSuffix(wakes[0], "\n"+details) {
		t.Errorf("the wake %q does not end with %q", wakes[0], details)
	}
	if !strings.Contains(wakes[0], "next field") {
		t.Errorf("the wake %q does not point at the health read's next move", wakes[0])
	}
	s, ok := stepRowOf(healthRow(t, g.h, id), "seat-b")
	if !ok || s.ToldAt == nil || s.Health != string(workflow.HealthHealthy) || s.Next == "" {
		t.Errorf("the told step = %+v, want healthy, told, with its next move", s)
	}
}

// Exactly one selector, each a valid id; a chat or session nobody holds is 404, as is a session two chats held.
func TestRunsHealth_Selectors(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	for _, c := range []marotte.ChatID{"c2", "c3"} {
		if _, err := g.cs.Mutate(t.Context(), c, func(ch *marotte.Chat, _ bool) bool {
			ch.Name = string(c)
			ch.RecordSession("sess_shared")
			ch.RecordSession("sess_" + string(c))
			return true
		}); err != nil {
			t.Fatalf("Setup: seed %s: %v", c, err)
		}
	}
	for _, tc := range []struct {
		query, err string
		code       int
	}{
		{query: "", code: http.StatusBadRequest, err: "pass session, chat or all=1"},
		{query: "chat=c2&session=sess_c2", code: http.StatusBadRequest, err: "pass session, chat or all=1"},
		{query: "all=2", code: http.StatusBadRequest, err: "pass session, chat or all=1"},
		{query: "chat=c%2F2", code: http.StatusBadRequest, err: "invalid chat_id"},
		{query: "session=..%2Fx", code: http.StatusBadRequest, err: "invalid session"},
		{query: "chat=nobody", code: http.StatusNotFound, err: "no such chat"},
		{query: "session=sess_nobody", code: http.StatusNotFound, err: "no chat holds this session"},
		{query: "session=sess_shared", code: http.StatusNotFound, err: "no single chat holds this session"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			code, body := healthGet(t, g.h, tc.query)
			var e struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(body, &e)
			if code != tc.code || e.Error != tc.err {
				t.Errorf("GET ?%s = %d %q, want %d %q", tc.query, code, e.Error, tc.code, tc.err)
			}
		})
	}
	t.Run("a chat's current session", func(t *testing.T) {
		if out := healthRead(t, g.h, "session=sess_c2"); out.ChatID != "c2" || out.ChatName != "c2" || len(out.Runs) != 0 {
			t.Errorf("answer = %+v, want c2 with no runs", out)
		}
	})
	seed := func(c marotte.ChatID, sessions ...string) {
		t.Helper()
		if _, err := g.cs.Mutate(t.Context(), c, func(ch *marotte.Chat, _ bool) bool {
			ch.Name = string(c)
			for _, s := range sessions {
				ch.RecordSession(s)
			}
			return true
		}); err != nil {
			t.Fatalf("Setup: seed %s: %v", c, err)
		}
	}
	seed("c4", "sess_seed", "sess_now")
	seed("c5", "sess_moved", "sess_c5")
	seed("c6", "sess_moved")
	t.Run("a session one chat held earlier", func(t *testing.T) {
		if out := healthRead(t, g.h, "session=sess_seed"); out.ChatID != "c4" || out.ChatName != "c4" {
			t.Errorf("answer = %+v, want c4, whose earlier session it is", out)
		}
	})
	t.Run("the chat holding it now over one that held it earlier", func(t *testing.T) {
		if out := healthRead(t, g.h, "session=sess_moved"); out.ChatID != "c6" {
			t.Errorf("answer = %+v, want c6, whose current session it is", out)
		}
	})
	t.Run("every run", func(t *testing.T) {
		const chatRun, parentless = "wf_00000000000000f1", "wf_00000000000000f2"
		g.launch(t, chatRun, "perf")
		g.read(t, chatRun, retarget(t, "parked", chatRun))
		g.h.runs.grantLease(t.Context(), parentless, "nightly", launchOrigin{origin: runlease.OriginManual}, hostSec())
		g.read(t, parentless, retarget(t, "parked", parentless))
		out := healthRead(t, g.h, "all=1")
		if out.ChatID != "" || len(out.Runs) != 2 {
			t.Fatalf("answer = %+v, want both runs and no chat", out)
		}
		if r, _ := runRowOf(out.Runs, chatRun); r.Health != string(workflow.HealthWaitingOnParent) {
			t.Errorf("the chat's question = %+v, want waiting_on_parent", r)
		}
		if r, _ := runRowOf(out.Runs, parentless); r.Health != string(workflow.HealthWaitingOnPerson) || r.ChatID != "" {
			t.Errorf("the parentless question = %+v, want waiting_on_person with no chat", r)
		}
		if runLineOf(out.Lines, chatRun) == "" || runLineOf(out.Lines, parentless) == "" {
			t.Errorf("lines = %q, want one per run", out.Lines)
		}
	})
}

// A session no chat holds now, read from a chat list the store could not read whole, is 503: an unread chat may hold
// it.
func TestRunsHealth_AnIncompleteChatListIs503(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	g.cs.ownerScan = func(_ context.Context, s chat.OwnerScan) chat.OwnerScan {
		s.Complete = false
		return s
	}
	code, body := healthGet(t, g.h, "session=sess_nobody")
	if code != http.StatusServiceUnavailable || !strings.Contains(string(body), "the chat list could not be read") {
		t.Errorf("GET ?session=sess_nobody = %d %s, want 503", code, body)
	}
	if out := healthRead(t, g.h, "session="+parkSession); out.ChatID != string(parkChat) {
		t.Errorf("the current session's answer = %+v, want %s, which needs no whole list", out, parkChat)
	}
}

// A step flagged hung that comes back to life reads healthy with its new open call on the next read, with no tick
// between, and the read still costs no engine call.
func TestRunsHealth_ReadsTheRunLogAsItIsNow(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	const id = "wf_00000000000000e8"
	g.launch(t, id, "seats")
	path := g.openStep(t, id, "probe")
	g.read(t, id, runningTree(t, id, "probe"))
	g.clk.advance(40 * time.Minute)
	if s, _ := stepRowOf(healthRow(t, g.h, id), "probe"); s.Health != string(workflow.HealthHung) {
		t.Fatalf("after 40 quiet minutes the step = %+v, want hung", s)
	}
	g.stepSays(t, id, path, "back")
	g.stepSays(t, id, path, "again")
	turn, _ := g.h.runs.RunOpenTurn(id, path)
	callAt := g.clk.now()
	if _, err := turn.ToolCall(t.Context(), "", &marotte.EntryToolCall{ID: "call-2", Title: "go test ./...", Kind: marotte.ToolKindExecute}); err != nil {
		t.Fatalf("Setup: tool call: %v", err)
	}
	g.clk.advance(30 * time.Second)
	joinInflight(g.h)
	inspects := g.inspectCalls()
	s, _ := stepRowOf(healthRow(t, g.h, id), "probe")
	if s.Health != string(workflow.HealthHealthy) || s.OpenTool == nil || !s.OpenTool.StartedAt.Equal(callAt) {
		t.Errorf("the revived step = %+v, want healthy with the call it opened at %v", s, callAt)
	}
	// The run log stamps activity to the millisecond.
	if s.LastActivityAt == nil || s.LastActivityAt.Before(callAt.Truncate(time.Millisecond)) {
		t.Errorf("last_activity_at = %v, want at or after %v", s.LastActivityAt, callAt)
	}
	joinInflight(g.h)
	if n := g.inspectCalls() - inspects; n != 0 {
		t.Errorf("the read made %d inspect calls, want none", n)
	}
}

// An ended run's unfinished step is the read's line, and the summary counts it beside the live runs it counts.
func TestRunsHealth_AnEndedRunsLine(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	// The chat is busy throughout, so no wake settles and drops the ended run's line.
	g.host.mu.Lock()
	g.host.refuse = command.StatusError(http.StatusConflict, errors.New("busy"))
	g.host.mu.Unlock()
	const ended, steady = "wf_00000000000000e9", "wf_00000000000000ea"
	g.launch(t, ended, "review")
	g.gradeStep(t, ended, "seat-b", workflow.UnfinishedEmptyAnswer)
	g.h.runs.releaseLease(t.Context(), ended)
	joinInflight(g.h)

	out := healthRead(t, g.h, "chat="+string(parkChat))
	if len(out.Runs) != 0 || len(out.Lines) != 1 || !strings.HasPrefix(out.Lines[0], "- "+ended+" ") || !strings.Contains(out.Lines[0], "run_workflow") {
		t.Fatalf("answer = %+v, want no live run and the ended run's line offering a new run", out)
	}
	if out.Summary != "no live workflow runs; 1 step of an ended run needs attention" {
		t.Errorf("summary = %q, want the ended run's step counted", out.Summary)
	}
	g.launch(t, steady, "steady")
	g.openStep(t, steady, "lane")
	g.read(t, steady, runningTree(t, steady, "lane"))
	out = healthRead(t, g.h, "chat="+string(parkChat))
	if out.Summary != "1 run is healthy; 1 step of an ended run needs attention" {
		t.Errorf("summary = %q, want the healthy run and the ended run's step", out.Summary)
	}
}

// A leased run marotte has not read yet is listed unknown, never an error.
func TestRunsHealth_AnUnreadRunIsUnknown(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	const id = "wf_00000000000000f3"
	g.launch(t, id, "perf")
	r := healthRow(t, g.h, id)
	if r.Health != string(workflow.HealthUnknown) || !strings.Contains(r.Why, "has not read") || r.AsksReachable {
		t.Errorf("the unread run = %+v, want unknown, not read yet, unreachable", r)
	}
}

// A question inside a live parallel cannot be answered while a sibling runs, since kiro-cli refuses the reply and runs
// it as a plain turn beside the sibling (kirodotdev/Kiro#11863): its next move waits for the siblings or ends the step
// by its nodeId, never a send_message, and a parentless run's is left to a person.
func TestRunsHealth_ABlockedStepWaitsForItsSiblings(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	const launched, parentless = "wf_00000000000000eb", "wf_00000000000000ec"
	tree := func(id string) json.RawMessage {
		return inspectAsk(t, id, marotte.RunStatusRunning, parkedStep("review", "sess_review_"+id[len(id)-2:]),
			askStepNode{id: "build", status: "running", session: "sess_build_" + id[len(id)-2:]})
	}
	g.launch(t, launched, "lanes")
	g.read(t, launched, tree(launched))
	g.h.runs.grantLease(t.Context(), parentless, "nightly", launchOrigin{origin: runlease.OriginManual}, hostSec())
	g.read(t, parentless, tree(parentless))

	r := healthRow(t, g.h, launched)
	s, ok := stepRowOf(r, "review")
	if !ok || s.Health != string(workflow.HealthWaitingOnParent) {
		t.Fatalf("the blocked step = %+v, want waiting_on_parent", s)
	}
	if strings.Contains(s.Next, "send_message") || !strings.Contains(s.Next, stepEnd) || !strings.Contains(s.Next, "siblings") {
		t.Errorf("the blocked step's next = %q, want the siblings' wait or the step's end, and no send_message", s.Next)
	}
	if r.Next != s.Next {
		t.Errorf("the run's next = %q, want its lead step's %q", r.Next, s.Next)
	}
	r = healthRow(t, g.h, parentless)
	s, ok = stepRowOf(r, "review")
	if !ok || s.Health != string(workflow.HealthWaitingOnPerson) {
		t.Fatalf("the parentless blocked step = %+v, want waiting_on_person", s)
	}
	if s.Next != stateNext[workflow.HealthWaitingOnPerson] || strings.Contains(s.Why, "update_workflow") {
		t.Errorf("the parentless blocked step = %+v, want a person's next and no update_workflow in its why", s)
	}
}

// A run whose newest read failed reads unknown and serves none of the older read's steps or their next moves, which
// the wake does not offer either.
func TestRunsHealth_AFailedReadServesNoSteps(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	const id = "wf_00000000000000ed"
	g.launch(t, id, "perf")
	g.read(t, id, retarget(t, reparkFixture, id))
	if r := healthRow(t, g.h, id); r.Health != string(workflow.HealthParkedSilently) || len(r.Steps) == 0 {
		t.Fatalf("Setup: the read run = %+v, want parked_silently with its step", r)
	}
	g.serve(id, json.RawMessage(`"not an inspect reply"`))
	if _, err := g.h.runs.readAsks(t.Context(), g.h.runs.cellFor(id)); err == nil {
		t.Fatal("Setup: an undecodable reply read without an error")
	}
	r := healthRow(t, g.h, id)
	if r.Health != string(workflow.HealthUnknown) || r.AsksReachable || len(r.Steps) != 0 {
		t.Errorf("the run after a failed read = %+v, want unknown, unreachable and no steps", r)
	}
	if r.Next != stateNext[workflow.HealthUnknown] {
		t.Errorf("the run's next = %q, want the unknown run's %q", r.Next, stateNext[workflow.HealthUnknown])
	}
}

// A throttled run marotte still resumes stays listed with its state, but no line names it and the summary counts it
// as recovering, never as needing attention.
func TestRunsHealth_AThrottledRun(t *testing.T) {
	t.Parallel()
	t.Run("alone", func(t *testing.T) {
		g := newAttnRig(t, nil)
		g.throttledBranch(t)
		out := healthRead(t, g.h, "chat="+string(parkChat))
		if row, ok := runRowOf(out.Runs, branchRun); !ok || row.Health != string(workflow.HealthThrottled) {
			t.Fatalf("the read lists %+v, want the run throttled", out.Runs)
		}
		if len(out.Lines) != 0 || out.Summary != "no run needs attention; 1 run recovers from a rate limit" {
			t.Errorf("lines %q, summary %q, want no line and the run counted as recovering", out.Lines, out.Summary)
		}
	})
	t.Run("beside a run that needs attention", func(t *testing.T) {
		g := newAttnRig(t, nil)
		const id = "wf_00000000000000a2"
		g.launch(t, id, "perf")
		g.read(t, id, retarget(t, reparkFixture, id))
		g.throttledBranch(t)
		out := healthRead(t, g.h, "chat="+string(parkChat))
		if len(out.Runs) != 2 || len(out.Lines) != 1 || runLineOf(out.Lines, id) == "" {
			t.Fatalf("runs %+v, lines %q, want both runs and the re-park's line alone", out.Runs, out.Lines)
		}
		if out.Summary != "1 of 2 runs needs attention; 1 run recovers from a rate limit" {
			t.Errorf("summary %q, want one needing attention and one recovering", out.Summary)
		}
	})
}
