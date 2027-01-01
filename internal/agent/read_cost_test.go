package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

// readCosts is what each run and session read costs the server per request at x1 and x10 (tests/perf/synth's
// sizes). A change that moves one by design rewrites its entry in the same diff.
var readCosts = map[string]testsupport.Cost{
	"step transcript x1":   {Allocs: 235, Bytes: 42332},
	"step transcript x3":   {Allocs: 237, Bytes: 42580},
	"since read x1":        {Allocs: 130, Bytes: 48406},
	"since read x10":       {Allocs: 131, Bytes: 48572},
	"glance read x1":       {Allocs: 37478, Bytes: 4327071},
	"glance read x10":      {Allocs: 383975, Bytes: 43918896},
	"ask core refresh x1":  {Allocs: 57284, Bytes: 13349300},
	"ask core refresh x10": {Allocs: 576388, Bytes: 140546712},
	"session listing x1":   {Allocs: 1221, Bytes: 312934},
	"session listing x10":  {Allocs: 10727, Bytes: 2962525},
}

func holdReadCost(t *testing.T, op string, got testsupport.Cost) {
	t.Helper()
	testsupport.HoldCost(t, op, readCosts[op], got)
}

// startStepTurn opens a run-log turn on the step at path and tells the run's revision about it, as a step's first
// frame does.
func startStepTurn(t *testing.T, h *Runtime, path string) {
	t.Helper()
	_, opened, err := h.runs.log.open(t.Context(), &translate.RunStep{RunID: "wf_1", NodePath: path}, "c1")
	if err != nil {
		t.Fatalf("open the step turn of %s: %v", path, err)
	}
	evt := marotte.NewEvent(marotte.EventTurnOpened, "", marotte.TurnOpenedPayload{WorkflowID: "wf_1", Entry: *opened})
	h.runs.noteRunEvent(&evt)
	joinInflight(h)
}

// serveRun answers GET /api/runs/wf_1?query from the run routes and fails t unless it is a 200; it decodes nothing,
// so a measured call costs only the server's work.
func serveRun(t *testing.T, h *Runtime, query string) {
	req := httptest.NewRequest(http.MethodGet, "/api/runs/wf_1?"+query, http.NoBody)
	req.SetPathValue("id", "wf_1")
	rec := httptest.NewRecorder()
	h.runRoutes.handleRun(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/wf_1?%s = %d: %.200s", query, rec.Code, rec.Body.String())
	}
}

// heldRev is the revision the run's cell holds.
func heldRev(h *Runtime) uint64 {
	c := h.runs.cellFor("wf_1")
	c.revision.mu.Lock()
	defer c.revision.mu.Unlock()
	return c.revision.rev
}

// stepReads is how many reads of a step's transcript one measurement takes. The -race build's pools drop a quarter of
// what they are given, so one read costs 29 to 82 KB: the cost of 201 moved by 6 % from run to run, over CostSlack.
const stepReads = 2001

// A step's transcript is read from that step's turns, so it costs the same on a longer run. Three times is enough to
// show it: this run's log is really written and scanned, which takes a minute for ten times under -race.
func TestReadCost_StepTranscriptCostsTheStepNotTheRun(t *testing.T) {
	testsupport.RequireCostBuild(t)
	if !testsupport.Alone(t) {
		return
	}
	costs := map[int]testsupport.Cost{}
	for _, scale := range []int{1, 3} {
		op := fmt.Sprintf("step transcript x%d", scale)
		t.Run(op, func(t *testing.T) {
			run := lanesRuns[scale]()
			cfg := testsupport.FixedLengthDir(t)
			writeRunLog(t, cfg, "wf_1", run)
			r := newRunLog(testsupport.ChatDB(t, cfg))
			costs[scale] = testsupport.MeasureCost(stepReads, func() {
				if _, _, _, found, err := r.stepTurns(t.Context(), "wf_1", run.steps[0]); err != nil || !found {
					t.Fatalf("stepTurns(%s) = found %v, err %v; want the step's turns", run.steps[0], found, err)
				}
			})
			holdReadCost(t, op, costs[scale])
		})
	}
	// Against x1's budget, not its measurement: two measurements' noise adds up past one slack.
	testsupport.HoldCost(t, "step transcript x3 against x1", readCosts["step transcript x1"], costs[3])
}

func TestReadCost_RunReadsHoldTheirBudgets(t *testing.T) {
	testsupport.RequireCostBuild(t)
	if !testsupport.Alone(t) {
		return
	}
	for _, scale := range []int{1, 10} {
		run := lanesRuns[scale]()
		// Each operation builds its own hosted run inside its own bubble. The runtime's timed loops allocate on the
		// process's counters (the attention tick adds 52,211 to one x10 refresh); on the bubble's clock none fires
		// inside a measured call, however long a loaded host takes, and no package var is swapped to make it so.
		hosted := func(t *testing.T) (*Runtime, uint64) {
			h, _ := hostedLeasedRun(t, run.inspect)
			h.runs.log = newRunLog(testsupport.ChatDB(t, testsupport.FixedLengthDir(t)))
			rev := revOf(t, h)
			startStepTurn(t, h, run.steps[0])
			if heldRev(h) <= rev {
				t.Fatalf("Setup: a step's first frame left the run at revision %d", rev)
			}
			return h, rev
		}

		op := fmt.Sprintf("since read x%d", scale)
		inBubble(t, op, func(t *testing.T) {
			h, rev := hosted(t)
			since := "since=" + strconv.FormatUint(rev, 10)
			holdReadCost(t, op, testsupport.MeasureCost(201, func() { serveRun(t, h, since) }))
		})

		// The client reads the glance again on every run_rev, and each is a revision the cache has not shaped.
		op = fmt.Sprintf("glance read x%d", scale)
		inBubble(t, op, func(t *testing.T) {
			h, _ := hosted(t)
			next := 1
			holdReadCost(t, op, testsupport.MeasureCostAfter(testsupport.CostRuns(scale, 21, 3),
				func() {
					before := heldRev(h)
					startStepTurn(t, h, run.steps[next])
					next++
					if heldRev(h) <= before {
						t.Fatalf("Setup: a step's first frame left the run at revision %d", before)
					}
				},
				func() { serveRun(t, h, "view=glance") }))
		})

		op = fmt.Sprintf("ask core refresh x%d", scale)
		inBubble(t, op, func(t *testing.T) {
			h, _ := hosted(t)
			c := h.runs.cellFor("wf_1")
			holdReadCost(t, op, testsupport.MeasureCost(testsupport.CostRuns(scale, 3, 1), func() {
				if _, err := h.runs.refreshCell(t.Context(), c); err != nil {
					t.Fatalf("refreshCell: %v", err)
				}
			}))
		})
	}
}

// The ask core decodes each inspect reply once. The count is the allocations a refresh adds per padded attention
// entry over what one DecodeInspect adds: an entry no reader acts on, so only a decode allocates for it.
func TestReadCost_TheAskCoreRefreshDecodesItsReplyOnce(t *testing.T) {
	testsupport.RequireCostBuild(t)
	if !testsupport.Alone(t) {
		return
	}
	const pad = 20000
	plain := lanesRuns[10]().inspect
	var attention strings.Builder
	attention.WriteString(`"attention":[`)
	for i := range pad {
		if i > 0 {
			attention.WriteByte(',')
		}
		fmt.Fprintf(&attention, `{"kind":"note-%05d","since":"at-%05d"}`, i, i)
	}
	attention.WriteString(`],`)
	padded := padRoot(t, plain, attention.String())

	refreshes := map[string]uint64{}
	for name, reply := range map[string]json.RawMessage{"plain": plain, "padded": padded} {
		inBubble(t, name, func(t *testing.T) {
			h, _ := hostedLeasedRun(t, reply)
			c := h.runs.cellFor("wf_1")
			refreshes[name] = testsupport.MeasureCost(1, func() {
				if _, err := h.runs.refreshCell(t.Context(), c); err != nil {
					t.Fatalf("refreshCell: %v", err)
				}
			}).Allocs
		})
	}
	decode := func(raw json.RawMessage) float64 {
		return float64(testsupport.MeasureCost(3, func() {
			if _, err := workflow.DecodeInspect("wf_1", raw); err != nil {
				t.Fatalf("DecodeInspect: %v", err)
			}
		}).Allocs)
	}
	perDecode := decode(padded) - decode(plain)
	if perDecode < pad {
		t.Fatalf("Setup: a decode adds %.0f allocations for %d padded entries, under one each", perDecode, pad)
	}
	times := (float64(refreshes["padded"]) - float64(refreshes["plain"])) / perDecode
	t.Logf("a refresh decodes its reply %.2f times", times)
	if times > 1.5 {
		t.Errorf("a refresh of the x10 run decodes its reply %.2f times, want once", times)
	}
}

// padRoot is raw with members spliced in as the first members of state.root.
func padRoot(t *testing.T, raw json.RawMessage, members string) json.RawMessage {
	t.Helper()
	at := bytes.Index(raw, []byte(`"root":{`))
	if at < 0 {
		t.Fatal("Setup: the reply has no state.root object")
	}
	at += len(`"root":{`)
	return slices.Concat(raw[:at:at], []byte(members), raw[at:])
}

// historySessions seeds tests/perf/synth's History at scale: 150 sessions, 30 of them owned by a chat (the rows
// History lists), and 21 runs per x1, and answers session/list and the run list with them.
func historySessions(t *testing.T, scale int) (*Runtime, *testChatStore) {
	t.Helper()
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	type row struct {
		SessionID string `json:"sessionId"`
		Title     string `json:"title"`
		UpdatedAt string `json:"updatedAt"`
	}
	sessions := make([]row, 0, 150*scale)
	for i := range 150 * scale {
		id := fmt.Sprintf("sess_%08d-0000-4000-8000-000000000000", i)
		sessions = append(sessions, row{id, fmt.Sprintf("Session %d", i), fmt.Sprintf("2026-11-%02dT10:00:00Z", 1+i%9)})
		if i >= 30*scale {
			continue
		}
		if _, err := cs.Mutate(t.Context(), marotte.ChatID(fmt.Sprintf("c-hist%08d", i)), func(c *marotte.Chat, _ bool) bool {
			c.Name = fmt.Sprintf("Chat %d", i)
			c.RecordSession(id)
			return true
		}); err != nil {
			t.Fatalf("Setup: seed chat %d: %v", i, err)
		}
	}
	runs := make([]map[string]string, 0, 20*scale+1)
	for i := range 20*scale + 1 {
		runs = append(runs, map[string]string{
			"workflowId": fmt.Sprintf("wf_h%015x", i), "name": fmt.Sprintf("history run %d", i),
			"workflowName": fmt.Sprintf("recipe-%02d", i%7), "status": "completed",
			"createdAt": "2026-11-10T10:00:00.000Z", "updatedAt": "2026-11-10T10:00:00.000Z",
			"parentSessionId": sessions[i%len(sessions)].SessionID,
		})
	}
	for method, body := range map[string]any{
		marotte.MethodSessionList: map[string]any{"sessions": sessions},
		methodKiroWorkflowList:    map[string]any{"runs": runs},
	} {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		br.setCallResult(method, raw)
	}
	return h, cs
}

func TestReadCost_SessionListingHoldsItsBudget(t *testing.T) {
	testsupport.RequireCostBuild(t)
	if !testsupport.Alone(t) {
		return
	}
	for _, scale := range []int{1, 10} {
		op := fmt.Sprintf("session listing x%d", scale)
		inBubble(t, op, func(t *testing.T) {
			h, _ := historySessions(t, scale)
			rec := httptest.NewRecorder()
			h.handleSessionList(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", http.NoBody))
			var listed marotte.SessionListResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
				t.Fatalf("Setup: decode the listing: %v", err)
			}
			if len(listed.Sessions) != 30*scale || len(listed.Runs) != 20*scale+1 {
				t.Fatalf("Setup: the listing holds %d sessions and %d runs, want %d and %d",
					len(listed.Sessions), len(listed.Runs), 30*scale, 20*scale+1)
			}
			holdReadCost(t, op, testsupport.MeasureCost(testsupport.CostRuns(scale, 51, 21), func() {
				rec := httptest.NewRecorder()
				h.handleSessionList(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", http.NoBody))
				if rec.Code != http.StatusOK {
					t.Fatalf("GET /api/sessions = %d", rec.Code)
				}
			}))
		})
	}
}
