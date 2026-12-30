package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

// stepVerbCase is one row of testdata/step_message_verbs.json, the availability table
// static-src/run-composer.ts's composerMode is held to as well.
type stepVerbCase struct {
	ID      string                        `json:"id"`
	Run     marotte.RunStatus             `json:"run"`
	Node    marotte.RunNodeStatus         `json:"node"`
	Verb    marotte.RunStepMessageVerb    `json:"verb"`
	Refusal marotte.RunStepMessageRefusal `json:"refusal"`
	Session bool                          `json:"session"`
	Asked   bool                          `json:"asked"`
	// Siblings is whether another step of the run is running.
	Siblings bool `json:"siblings"`
}

func TestStepMessageVerb_PicksTheVerbFromTheLiveState(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/step_message_verbs.json")
	if err != nil {
		t.Fatalf("Setup: reading testdata/step_message_verbs.json: %v", err)
	}
	var cases []stepVerbCase
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("Setup: testdata/step_message_verbs.json = %d cases, err %v", len(cases), err)
	}
	for _, tc := range cases {
		t.Run(tc.ID, func(t *testing.T) {
			now := stepNow{status: tc.Node, run: tc.Run, siblingsRunning: tc.Siblings}
			if tc.Session {
				now.at.session = "s"
			}
			verb, refuse := stepMessageVerb(&now, tc.Asked)
			if verb != tc.Verb || refuse != tc.Refusal {
				t.Errorf("stepMessageVerb(%+v, asked=%v) = (%q, %q), want (%q, %q)",
					now, tc.Asked, verb, refuse, tc.Verb, tc.Refusal)
			}
		})
	}
}

func oneStepInspect(t *testing.T, run marotte.RunStatus, step marotte.RunNodeStatus, session string) json.RawMessage {
	t.Helper()
	return stepTreeInspect(t, "wf_1", run, step, "root", "review", session)
}

func stepTreeInspect(t *testing.T, workflowID string, run marotte.RunStatus, step marotte.RunNodeStatus, rootID, stepID, session string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"state": map[string]any{
			"workflowId":      workflowID,
			"status":          run,
			"parentSessionId": testLaunchSession,
			"root": map[string]any{
				"nodeId": rootID, "type": "sequence", "status": step,
				"children": []any{map[string]any{
					"nodeId": stepID, "type": stepNodeType, "status": step, "sessionId": session,
				}},
			},
		},
	})
	if err != nil {
		t.Fatalf("Setup: marshalling the inspect reply: %s", err)
	}
	return raw
}

func messageHub(t *testing.T, run marotte.RunStatus, step marotte.RunNodeStatus) (*Runtime, *fakeBridge) {
	t.Helper()
	h, _, br := newTestHub(t)
	h.runs.log = newRunLog(testsupport.ChatDB(t, t.TempDir()))
	hostRunOn(t, h, "wf_1", br)
	br.setCallResult(methodKiroWorkflowInspect, oneStepInspect(t, run, step, "sess_step"))
	br.setCallResult(marotte.MethodSessionSteer, json.RawMessage(`{"queued":true}`))
	h.runs.RunNodeStart(t.Context(), reviewStep("sess_step"), runChatOf("wf_1"))
	return h, br
}

func stepSteersIn(t *testing.T, h *Runtime) []marotte.EntrySteer {
	t.Helper()
	return stepSteersAt(t, h, "wf_1")
}

func stepSteersAt(t *testing.T, h *Runtime, workflowID string) []marotte.EntrySteer {
	t.Helper()
	l, err := h.runs.log.log(t.Context(), workflowID)
	if err != nil || l == nil {
		t.Fatalf("Setup: the run log is unreadable: %v", err)
	}
	all, err := l.All(t.Context())
	if err != nil {
		t.Fatalf("Setup: reading the run log: %v", err)
	}
	var out []marotte.EntrySteer
	for i := range all {
		if all[i].Kind != marotte.EntryKindSteer {
			continue
		}
		var s marotte.EntrySteer
		if json.Unmarshal(all[i].Payload, &s) != nil {
			t.Fatalf("Setup: steer payload %s did not decode", all[i].Payload)
		}
		out = append(out, s)
	}
	return out
}

func TestMessageStep_SteersARunningStepOnItsOwnSession(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)

	out, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "  use the fixture  ", "m-abc", "", nil)
	if err != nil {
		t.Fatalf("MessageStep = %v, want nil", err)
	}
	if out.Verb != marotte.RunStepMessageSteer || out.SteerID != "steer-m-abc" {
		t.Errorf("MessageStep reply = %+v, want verb steer with steer id steer-m-abc", out)
	}
	params := br.paramsFor(marotte.MethodSessionSteer)
	if params["sessionId"] != marotte.SessionID("sess_step") || params["message"] != "use the fixture" || params["messageId"] != "m-abc" {
		t.Errorf("_session/steer params = %v, want the step's session, the trimmed words and the bare message id", params)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Errorf("calls = %v, want no session/prompt: a prompt aborts a running step", br.callLog())
	}
}

// A person's steer into a step blocked on its own card answers that card, as a chat's steer does; the run host
// chat's own ask and another step's stay for the person.
func TestMessageStep_APersonsSteerDeclinesTheStepsOwnPermission(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	host := runChatOf("wf_1")
	file := func(acpID int64, runID, nodeID, session string) int64 {
		p := marotte.PermissionNeededPayload{
			Options:       []marotte.PermissionOption{{OptionID: "once", Kind: "allow_once"}, {OptionID: "reject", Kind: "reject_once"}},
			RejectionNote: marotte.RejectionNoteReason, RunID: runID, NodeID: nodeID, SessionID: session,
		}
		return requestIDOf(t, h.bus.pendingPerms.add(acpID, "", marotte.NewEvent(marotte.EventPermissionNeeded, host, p), br))
	}
	own := file(7, "wf_1", "review", "sess_step")
	other := file(8, "wf_1", "publish", "sess_publish")
	chats := file(9, "", "", "")
	// Another execution of the same node, a parallel branch's, and an ask that names no session.
	sibling := file(10, "wf_1", "review", "sess_branch")
	unnamed := file(11, "wf_1", "review", "")
	head := h.bus.fanout.Position(sse.All()).Head

	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath,
		"use the fixture", "m-abc", "", nil); err != nil {
		t.Fatalf("MessageStep = %v, want nil", err)
	}

	want := marotte.PermissionOutcomeWithRejectionReason("reject", steerRejectionReason)
	if got, ok := br.responseTo(7); !ok || !reflect.DeepEqual(got.result, want) {
		t.Errorf("answer to the step's request = %+v (sent %v), want the one-shot reject carrying the steer's note", got, ok)
	}
	for _, id := range []int64{8, 9, 10, 11} {
		if _, ok := br.responseTo(id); ok {
			t.Errorf("request %d was answered, want it left for the person", id)
		}
	}
	var pending []int64
	for _, evt := range h.bus.pendingPerms.list(host) {
		pending = append(pending, requestIDOf(t, evt))
	}
	if !slices.Equal(pending, []int64{other, chats, sibling, unnamed}) {
		t.Errorf("asks pending = %v, want another step's, the chat's own, another execution's and an unnamed one [%d %d %d %d]",
			pending, other, chats, sibling, unnamed)
	}
	var settled []marotte.DecisionSettledPayload
	for _, e := range bufferedSince(h, head) {
		var envelope struct {
			Type    marotte.EventType              `json:"type"`
			Payload marotte.DecisionSettledPayload `json:"payload"`
		}
		if json.Unmarshal(e.Event.Data, &envelope) == nil && envelope.Type == marotte.EventDecisionSettled {
			settled = append(settled, envelope.Payload)
		}
	}
	wantSettled := marotte.DecisionSettledPayload{RequestID: own, Kind: marotte.DecisionKindPermission, SettledBy: marotte.SettledBySteer}
	if len(settled) != 1 || settled[0] != wantSettled {
		t.Errorf("decision_settled = %+v, want exactly [%+v]", settled, wantSettled)
	}
}

func TestMessageStep_ResumesAPausedStepWithALabelledPromptAndRecordsIt(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused)

	out, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "carry on", "m-1", "", nil)
	if err != nil {
		t.Fatalf("MessageStep = %v, want nil", err)
	}
	if out.Verb != marotte.RunStepMessagePrompt {
		t.Errorf("verb = %q, want prompt", out.Verb)
	}
	params := br.paramsFor(marotte.MethodPrompt)
	if params["sessionId"] != "sess_step" {
		t.Errorf("session/prompt sessionId = %v, want sess_step", params["sessionId"])
	}
	meta, _ := params["_meta"].(map[string]any)
	kiro, _ := meta["kiro"].(map[string]any)
	if kiro["displayText"] != "carry on" {
		t.Errorf("_meta.kiro = %v, want displayText carrying the words", kiro)
	}
	for _, key := range []string{"contextBreakdown", "ttft"} {
		if _, ok := kiro[key]; ok {
			t.Errorf("_meta.kiro = %v, want no %s on a step's prompt", kiro, key)
		}
	}
	got := stepSteersIn(t, h)
	want := []marotte.EntrySteer{{Text: "carry on", Origin: marotte.SteerOriginUser, State: marotte.SteerStateRead}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("run log steers = %+v, want %+v (the words in the step's continued turn)", got, want)
	}
}

// askHub is messageHub with the run leased and its step waiting on a person.
func askHub(t *testing.T) (*Runtime, *fakeBridge) {
	t.Helper()
	h, br := messageHub(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1"})
	br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	return h, br
}

func TestMessageStep_AnswersAnOpenAskThroughTheAnswerPath(t *testing.T) {
	t.Parallel()
	h, br := askHub(t)

	out, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", workflow.PathKey([]string{"root", "review"}), "the main branch", "m-2", "", nil)
	if err != nil {
		t.Fatalf("MessageStep = %v, want nil", err)
	}
	if out.Verb != marotte.RunStepMessageAnswer {
		t.Errorf("verb = %q, want answer", out.Verb)
	}
	if params := br.paramsFor(marotte.MethodPrompt); params["sessionId"] != "sess_step" {
		t.Errorf("session/prompt sessionId = %v, want the asking step's", params["sessionId"])
	}
	meta, _ := br.paramsFor(marotte.MethodPrompt)["_meta"].(map[string]any)
	kiro, _ := meta["kiro"].(map[string]any)
	if kiro["displayText"] != "the main branch" {
		t.Errorf("_meta.kiro = %v, want the answer labelled", kiro)
	}
	if got := stepSteersIn(t, h); len(got) != 1 || got[0].Text != "the main branch" {
		t.Errorf("run log steers = %+v, want the answer recorded once", got)
	}
}

// KAS 3.8.0 runs UserPromptSubmit hooks on a step's answer too: a blocked answer is refused with its own reason, the
// words it placed are withdrawn, and the ask stays open, so the next answer is delivered.
func TestMessageStep_AHookBlockedAnswerIsRefusedAndTheAskStaysAnswerable(t *testing.T) {
	t.Parallel()
	h, br := askHub(t)
	path := workflow.PathKey([]string{"root", "review"})
	br.setCallRPCErr(marotte.MethodPrompt, &marotte.RPCError{
		Code:    -32000,
		Message: "A UserPromptSubmit hook blocked this prompt. See the hook output for details.",
		Data:    json.RawMessage(`{"errorType":"UserPromptBlockedError","retryErrorType":"CLIENT_ERROR"}`),
	})

	_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", path, "drop the tables", "m-hb1", "", nil)

	rec := httptest.NewRecorder()
	h.runRoutes.writeStepErr(rec, "message", "wf_1", path, err)
	if rec.Code != http.StatusConflict || reasonOf(t, rec.Body.Bytes()) != string(marotte.RunStepHookBlocked) {
		t.Errorf("reply = %d %s, want 409 with reason %s", rec.Code, rec.Body.String(), marotte.RunStepHookBlocked)
	}
	if got := stepSteersIn(t, h); len(got) != 0 {
		t.Errorf("run log steers = %+v, want the refused answer withdrawn", got)
	}

	br.clearCallRPCErr(marotte.MethodPrompt)
	out, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", path, "the main branch", "m-hb2", "", nil)
	if err != nil || out.Verb != marotte.RunStepMessageAnswer {
		t.Fatalf("MessageStep after the block = %q, %v; want answer, nil", out.Verb, err)
	}
	if got := stepSteersIn(t, h); len(got) != 1 || got[0].Text != "the main branch" {
		t.Errorf("run log steers = %+v, want only the delivered answer", got)
	}
}

// An answer typed against an older ask at the step is refused rather than landing on a newer question.
func TestMessageStep_AnAnswerToAnOlderAskIsStale(t *testing.T) {
	t.Parallel()
	h, br := askHub(t)
	path := workflow.PathKey([]string{"root", "review"})

	older := keyenc.Join(keyenc.Join("wf_1", path, "sess_step"), "older")

	_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", path, "the main branch", "m-2", older, nil)
	if !errors.Is(err, errAskStale) {
		t.Fatalf("MessageStep against an older ask = %v, want errAskStale", err)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Error("the stale answer was sent")
	}
}

// Two executions of one step share its path, as a fan-out's sessions do: the words go to the
// execution their ask names, and words naming none are refused rather than sent to either.
func TestMessageStep_AFanOutPathRoutesByTheAskNamed(t *testing.T) {
	t.Parallel()
	path := workflow.PathKey([]string{"root", "review"})
	position := func(session string) string { return keyenc.Join("wf_1", path, session) }
	askOf := func(session string) func([]workflow.Ask) string {
		return func(asks []workflow.Ask) string {
			i := slices.IndexFunc(asks, func(a workflow.Ask) bool { return a.StepSessionID == session })
			if i < 0 {
				return ""
			}
			return asks[i].ID
		}
	}
	finished := askStepNode{id: "review", status: "completed", session: "sess_a"}
	for name, tc := range map[string]struct {
		pick    func([]workflow.Ask) string
		want    string
		wantErr error
		steps   []askStepNode
	}{
		"the second execution's ask": {
			steps: []askStepNode{parkedStep("review", "sess_a"), parkedStep("review", "sess_b")},
			pick:  askOf("sess_b"), want: "sess_b",
		},
		"the first execution's ask": {
			steps: []askStepNode{parkedStep("review", "sess_a"), parkedStep("review", "sess_b")},
			pick:  askOf("sess_a"), want: "sess_a",
		},
		"an older question of the second execution": {
			steps:   []askStepNode{parkedStep("review", "sess_a"), parkedStep("review", "sess_b")},
			pick:    func([]workflow.Ask) string { return keyenc.Join(position("sess_b"), "older") },
			wantErr: errAskStale,
		},
		"no ask named": {
			steps:   []askStepNode{parkedStep("review", "sess_a"), parkedStep("review", "sess_b")},
			pick:    func([]workflow.Ask) string { return "" },
			wantErr: errAskUnnamed,
		},
		"an id naming no position": {
			steps:   []askStepNode{parkedStep("review", "sess_a"), parkedStep("review", "sess_b")},
			pick:    func([]workflow.Ask) string { return "not-an-ask-id" },
			wantErr: errAskGone,
		},
		"an ask beside a finished execution": {
			steps: []askStepNode{finished, parkedStep("review", "sess_b")},
			pick:  askOf("sess_b"), want: "sess_b",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, br := messageHub(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused)
			leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1"})
			br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", marotte.RunStatusPaused, tc.steps...))
			askID := tc.pick(readNow(t, h, "wf_1").asks)

			out, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", path, "the main branch", "m-fan", askID, nil)

			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("MessageStep = %v, want %v", err, tc.wantErr)
				}
				if slices.Contains(br.callLog(), marotte.MethodPrompt) {
					t.Errorf("the refused words reached session %v", br.paramsFor(marotte.MethodPrompt)["sessionId"])
				}
				return
			}
			if err != nil || out.Verb != marotte.RunStepMessageAnswer {
				t.Fatalf("MessageStep = %q, %v; want an answer", out.Verb, err)
			}
			if got := br.paramsFor(marotte.MethodPrompt)["sessionId"]; got != tc.want {
				t.Errorf("session/prompt went to %v, want %s, the execution the ask names", got, tc.want)
			}
		})
	}
}

// Another actor answered ask A (the parent agent's send_message) and the step moved on: words sent
// against A are refused as gone, as /answer refuses them, never delivered by the step's new state.
func TestMessageStep_WordsForAnAskItsStepNoLongerHoldsAreGone(t *testing.T) {
	t.Parallel()
	path := workflow.PathKey([]string{"root", "review"})
	for name, tc := range map[string]struct {
		pick func(a workflow.Ask) string
		run  marotte.RunStatus
		now  askStepNode
	}{
		"a running step, where the words would steer": {
			pick: func(a workflow.Ask) string { return a.ID },
			run:  marotte.RunStatusRunning, now: askStepNode{id: "review", status: "running", session: "sess_step"},
		},
		"a paused step on a paused run, where the words would prompt": {
			pick: func(a workflow.Ask) string { return a.ID },
			run:  marotte.RunStatusPaused, now: askStepNode{id: "review", status: "paused", session: "sess_step"},
		},
		"an id naming no position, at a running step": {
			pick: func(workflow.Ask) string { return "not-an-ask-id" },
			run:  marotte.RunStatusRunning, now: askStepNode{id: "review", status: "running", session: "sess_step"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, br := askHub(t)
			asks := readNow(t, h, "wf_1").asks
			if len(asks) != 1 {
				t.Fatalf("Setup: asks = %+v, want the step's one", asks)
			}
			br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", tc.run, tc.now))

			_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", path, "the main branch", "m-late", tc.pick(asks[0]), nil)

			if !errors.Is(err, errAskGone) {
				t.Errorf("MessageStep = %v, want errAskGone", err)
			}
			for _, m := range []string{marotte.MethodPrompt, marotte.MethodSessionSteer} {
				if slices.Contains(br.callLog(), m) {
					t.Errorf("the late answer went out as %s", m)
				}
			}
		})
	}
}

// KAS runs UserPromptSubmit hooks on a steer too: a blocked step steer is refused with the hook's reason, never
// as an unknown failure, and its words are noted not delivered in the step's log.
func TestSteerStep_AHookBlockedSteerIsRefusedHookBlocked(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	br.setCallRPCErr(marotte.MethodSessionSteer, &marotte.RPCError{
		Code:    -32000,
		Message: "A UserPromptSubmit hook blocked this prompt. See the hook output for details.",
		Data:    json.RawMessage(`{"errorType":"UserPromptBlockedError","retryErrorType":"CLIENT_ERROR"}`),
	})

	_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "drop the tables", "m-hb", "", nil)

	rec := httptest.NewRecorder()
	h.runRoutes.writeStepErr(rec, "message", "wf_1", reviewPath, err)
	if rec.Code != http.StatusConflict || reasonOf(t, rec.Body.Bytes()) != string(marotte.RunStepHookBlocked) {
		t.Errorf("reply = %d %s, want 409 with reason %s", rec.Code, rec.Body.String(), marotte.RunStepHookBlocked)
	}
	got := stepSteersIn(t, h)
	if len(got) != 1 || got[0].Reason != marotte.SteerReasonHookBlocked || got[0].Text != "drop the tables" {
		t.Errorf("run log steers = %+v, want one hook_blocked note carrying the words", got)
	}
}

// A step turn end waiting on the gate while a hook blocks the steer runs only once the block is recorded, so the
// note keeps the hook's reason.
func TestSteerStep_ATurnEndDuringABlockedSteerKeepsTheHookBlockedNote(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	br.setCallRPCErr(marotte.MethodSessionSteer, &marotte.RPCError{
		Code:    -32000,
		Message: "A UserPromptSubmit hook blocked this prompt. See the hook output for details.",
		Data:    json.RawMessage(`{"errorType":"UserPromptBlockedError","retryErrorType":"CLIENT_ERROR"}`),
	})
	lease, err := h.runs.life.admit("wf_1")
	if err != nil {
		t.Fatalf("Setup: lease: %v", err)
	}
	defer lease.end()
	a, err := h.runs.admitRunWork(refuseClosed, "wf_1", "")
	if err != nil {
		t.Fatalf("Setup: admission: %v", err)
	}
	defer a.settle("wf_1")
	unlock, err := h.runs.steers.queue.LockSteerOps(t.Context(), stepKey)
	if err != nil {
		t.Fatalf("Setup: steer lock: %v", err)
	}
	defer unlock()
	tgt := h.runs.steers.steerTarget(lease, a, "sess_step")
	ended := make(chan struct{})
	tgt.Queue = endsBeforeSent{SteerQueue: tgt.Queue, end: func() {
		go func() {
			h.runs.steers.end(t.Context(), "wf_1", reviewPath, false)
			close(ended)
		}()
		select {
		case <-ended:
		case <-time.After(100 * time.Millisecond):
		}
	}}

	_, outcome, _ := command.SteerInto(t.Context(), tgt, command.SteerHolder{Held: true, Live: true},
		marotte.SteerIDFor("m-hb"), "drop the tables", nil)
	<-ended

	if outcome != command.SteerBlocked {
		t.Errorf("outcome = %v, want SteerBlocked", outcome)
	}
	got := stepSteersIn(t, h)
	if len(got) != 1 || got[0].Reason != marotte.SteerReasonHookBlocked || got[0].Text != "drop the tables" {
		t.Errorf("run log steers = %+v, want one hook_blocked note carrying the words", got)
	}
}

// endsBeforeSent runs end as KAS's answer is about to be recorded.
type endsBeforeSent struct {
	command.SteerQueue
	end func()
}

func (q endsBeforeSent) SteerSent(chatID marotte.ChatID, s command.SteerSend, outcome command.SteerOutcome) {
	q.end()
	q.SteerQueue.SteerSent(chatID, s, outcome)
}

// A finished execution takes no words, so a steer naming no ask goes to the one live execution
// beside it.
func TestMessageStep_AFinishedSiblingLeavesTheLiveExecutionAddressable(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1"})
	br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", marotte.RunStatusRunning,
		askStepNode{id: "review", status: "completed", session: "sess_done"},
		askStepNode{id: "review", status: "running", session: "sess_step"}))

	out, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", workflow.PathKey([]string{"root", "review"}), "use the fixture", "m-live", "", nil)

	if err != nil || out.Verb != marotte.RunStepMessageSteer {
		t.Fatalf("MessageStep = %q, %v; want a steer", out.Verb, err)
	}
	if got := br.paramsFor(marotte.MethodSessionSteer)["sessionId"]; got != marotte.SessionID("sess_step") {
		t.Errorf("_session/steer went to %v, want the live execution's session", got)
	}
}

func TestStepsAt_SiblingsRunningCountsOnlyOtherExecutions(t *testing.T) {
	t.Parallel()
	steps := []workflow.StepSession{
		{NodeID: "review", SessionID: "sess_a", Status: "running", Path: reviewSegments},
		{NodeID: "review", SessionID: "sess_b", Status: "paused", Path: reviewSegments},
		{NodeID: "build", SessionID: "sess_c", Status: "completed", Path: []string{"root", "build"}},
	}
	n := runNow{workflowID: "wf_1", run: marotte.RunStatusRunning, steps: steps}
	got := map[string]bool{}
	for _, s := range n.stepsAt(reviewPath) {
		got[s.at.session] = s.siblingsRunning
	}
	if want := map[string]bool{"sess_a": false, "sess_b": true}; !reflect.DeepEqual(got, want) {
		t.Errorf("siblingsRunning by session = %v, want %v: a step's own status never counts", got, want)
	}
}

// The refusal is read from the run's tree, not handed in: the paused step's sibling is what makes it
// waits_on_run, and the same step with that sibling finished is busy.
func TestMessageStep_APausedStepBesideARunningSiblingWaitsOnTheRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		sibling, want, words string
	}{
		{sibling: "running", want: string(marotte.RunStepWaitsOnRun), words: "Mark step done ends this step now; " +
			"its lane moves on when the run's other steps finish, or at once if you pause and resume the run, which interrupts them"},
		{sibling: "completed", want: string(marotte.RunStepBusy), words: "this step cannot take a message right now"},
	} {
		t.Run(tc.sibling, func(t *testing.T) {
			h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusPaused)
			br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", marotte.RunStatusRunning,
				askStepNode{id: "review", status: "paused", session: "sess_step", signal: "success"},
				askStepNode{id: "build", status: tc.sibling, session: "sess_build"}))

			_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "are you done?", "m-wait-"+tc.sibling, "", nil)

			rec := httptest.NewRecorder()
			h.runRoutes.writeStepErr(rec, "message", "wf_1", reviewPath, err)
			if rec.Code != http.StatusConflict || reasonOf(t, rec.Body.Bytes()) != tc.want {
				t.Errorf("reply = %d %s, want 409 with reason %s", rec.Code, rec.Body.String(), tc.want)
			}
			if !strings.Contains(rec.Body.String(), tc.words) {
				t.Errorf("reply = %s, want the words %q", rec.Body.String(), tc.words)
			}
			if calls := br.callLog(); slices.Contains(calls, marotte.MethodPrompt) || slices.Contains(calls, marotte.MethodSessionSteer) {
				t.Errorf("calls = %v, want nothing sent to a step KAS would not admit", calls)
			}
		})
	}
}

func TestMessageStep_RefusesAFinishedStepWithItsReason(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusCompleted)

	_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "too late", "m-3", "", nil)

	rec := httptest.NewRecorder()
	h.runRoutes.writeStepErr(rec, "message", "wf_1", reviewPath, err)
	if rec.Code != http.StatusConflict || reasonOf(t, rec.Body.Bytes()) != "finished" {
		t.Errorf("reply = %d %s, want 409 with reason finished", rec.Code, rec.Body.String())
	}
	if calls := br.callLog(); slices.Contains(calls, marotte.MethodPrompt) || slices.Contains(calls, marotte.MethodSessionSteer) {
		t.Errorf("calls = %v, want nothing sent to a finished step", calls)
	}
}

func TestMessageStep_RefusesANotificationShapedMessage(t *testing.T) {
	t.Parallel()
	h, _ := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "[notification/info] hi", "m-4", "", nil)
	rec := httptest.NewRecorder()
	h.runRoutes.writeStepErr(rec, "message", "wf_1", reviewPath, err)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for text KAS would read as a system notice", rec.Code)
	}
}

func TestStepSteer_ATurnEndLeavesUnreadRowsNotReadInTheStepsTurn(t *testing.T) {
	t.Parallel()
	h, _ := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	// KAS holds the steer and never reads it.
	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "check the logs", "m-5", "", nil); err != nil {
		t.Fatalf("Setup: MessageStep = %v", err)
	}
	h.runs.RunNodeComplete(t.Context(), "wf_1", reviewSegments, "completed", "")

	got := stepSteersIn(t, h)
	want := []marotte.EntrySteer{{
		Text: "check the logs", Origin: marotte.SteerOriginUser,
		State: marotte.SteerStateDropped, Reason: marotte.SteerReasonBoundary,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("run log steers = %+v, want %+v: a finished step does not carry its unread steer", got, want)
	}
	if len(h.runs.steers.sessionsAt("wf_1", reviewPath)) != 0 {
		t.Error("the finished step's target survived, want it forgotten")
	}
}

// KAS continues a step whose execution ended with unread steering, so a step's turn_end is not the
// end of its steering; only the node's own end is.
func TestStepSteer_AStepsTurnEndKeepsItsSteeringOpenForTheContinuation(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	update, _ := json.Marshal(map[string]any{
		"sessionUpdate": "session_info_update",
		"_meta": map[string]any{"kiro": map[string]any{
			"kind":    "turn_end",
			"turnEnd": map[string]any{"stopReason": "end_turn"},
			"workflow": map[string]any{
				"workflowId": "wf_1", "nodeId": "review", "nodePath": []any{"root", "review"}, "type": "step",
			},
		}},
	})
	params, _ := json.Marshal(map[string]any{"sessionId": "sess_step", "update": json.RawMessage(update)})
	h.handleRunStepFrame(t.Context(), "wf_1", &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: params})

	out, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "check the logs", "m-tail", "", nil)

	if err != nil || out.Verb != marotte.RunStepMessageSteer {
		t.Fatalf("MessageStep after the step's turn_end = %q, %v; want a steer", out.Verb, err)
	}
	if got := br.paramsFor(marotte.MethodSessionSteer)["sessionId"]; got != marotte.SessionID("sess_step") {
		t.Errorf("_session/steer went to %v, want the step's session", got)
	}
	if !h.runs.steers.recs.stepOpen(marotte.StepSteerKey("sess_step")) {
		t.Error("step open after its turn_end = false, want it still reading its buffer")
	}
	for _, s := range stepSteersIn(t, h) {
		if s.Reason == marotte.SteerReasonBoundary {
			t.Errorf("run log steer %+v marked not read before KAS's continuation could read it", s)
		}
	}
}

func TestStepSteer_RowFramesAddressTheRunTab(t *testing.T) {
	t.Parallel()
	h, _ := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "check the logs", "m-6", "", nil); err != nil {
		t.Fatalf("Setup: MessageStep = %v", err)
	}

	var frame *marotte.SteerQueuedPayload
	for _, e := range bufferedEvents(h) {
		if e.Type != string(marotte.EventSteerQueued) {
			continue
		}
		var p marotte.SteerQueuedPayload
		raw, _ := json.Marshal(e.Payload)
		if json.Unmarshal(raw, &p) == nil && p.SteerID == "steer-m-6" {
			if e.ChatID != "" {
				t.Errorf("steer_queued chat id = %q, want none: a step's row is no chat's", e.ChatID)
			}
			frame = &p
		}
	}
	if frame == nil || frame.WorkflowID != "wf_1" || frame.NodePath != reviewPath {
		t.Errorf("row frame = %+v, want it addressed to wf_1 root/review", frame)
	}
	if replay := h.bus.steers.list(""); len(replay) != 1 {
		t.Errorf("connect replay = %d frames, want the step's one row", len(replay))
	}
}

func TestRemoveStepSteer_DeletesARowKASHolds(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "check the logs", "m-7", "", nil); err != nil {
		t.Fatalf("Setup: MessageStep = %v", err)
	}
	br.setCallResult(marotte.MethodSessionSteerClear, json.RawMessage(`{"messageIds":["steer-m-7"]}`))
	// The clear's reply lands at seq 3, and the chat session's lane has folded that far: only the
	// chat session's position can release the barrier.
	gen := h.coord.turns.attachForwardNow(runChatOf("wf_1")).gen
	br.mu.Lock()
	br.deliveredSeq = 3
	br.mu.Unlock()
	h.coord.turns.observe(runChatOf("wf_1"), gen, 3)

	if err := h.runs.removeStepSteer(t.Context(), "wf_1", reviewPath, "steer-m-7"); err != nil {
		t.Fatalf("RemoveStepSteer = %v, want nil", err)
	}
	if params := br.paramsFor(marotte.MethodSessionSteerClear); params["sessionId"] != marotte.SessionID("sess_step") {
		t.Errorf("_session/steer/clear params = %v, want the step's session", params)
	}
	if got := stepSteersIn(t, h); len(got) != 0 {
		t.Errorf("run log steers = %+v, want none for a deleted row", got)
	}
}

func TestRemoveStepSteer_AStepWithNoRowsIsNotWaiting(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	err := h.runs.removeStepSteer(t.Context(), "wf_1", reviewPath, "steer-x")
	rec := httptest.NewRecorder()
	h.runRoutes.writeStepErr(rec, "steer remove", "wf_1", reviewPath, err)
	if rec.Code != http.StatusNotFound || reasonOf(t, rec.Body.Bytes()) != command.SteerRefuseNotWaiting {
		t.Errorf("reply = %d %s, want 404 not_waiting", rec.Code, rec.Body.String())
	}
}

func reasonOf(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		Reason string `json:"code"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("error reply %s is not JSON: %v", body, err)
	}
	return out.Reason
}

// A pause ends the execution that read the step's buffer, so an unread steer leaves "not read" while
// the step's run turn stays open for the resume.
func TestStepSteer_APauseLeavesUnreadRowsNotRead(t *testing.T) {
	t.Parallel()
	h, _ := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "check the logs", "m-10", "", nil); err != nil {
		t.Fatalf("Setup: MessageStep = %v", err)
	}

	h.runs.RunNodePaused(t.Context(), "wf_1", reviewSegments)

	got := stepSteersIn(t, h)
	if len(got) != 1 || got[0].Reason != marotte.SteerReasonBoundary {
		t.Errorf("run log steers = %+v, want one not-read note", got)
	}
	if h.runs.log.turn("wf_1", reviewPath) == nil {
		t.Error("the paused step's run turn closed, want it open for the resume")
	}
}

// KAS ends a retry wait by re-sending node_start for the same session and path.
func TestStepSteer_ARetryRestartKeepsTheQueuedSteer(t *testing.T) {
	t.Parallel()
	h, _ := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "check the logs", "m-11", "", nil); err != nil {
		t.Fatalf("Setup: MessageStep = %v", err)
	}

	h.runs.RunNodeStart(t.Context(), reviewStep("sess_step"), runChatOf("wf_1"))

	if got := stepSteersIn(t, h); len(got) != 0 {
		t.Errorf("run log steers after the restart = %+v, want none: the steer is still queued", got)
	}
	if replay := h.bus.steers.list(""); len(replay) != 1 {
		t.Errorf("connect replay after the restart = %d frames, want the queued row", len(replay))
	}
	if !h.runs.steers.recs.stepOpen(marotte.StepSteerKey("sess_step")) {
		t.Error("step open after the restart = false, want the step still reading its buffer")
	}
}

// reviewSegments is the step these tests address; reviewPath is its workflow.PathKey.
var (
	reviewSegments = []string{"root", "review"}
	reviewPath     = workflow.PathKey(reviewSegments)
)

func reviewStep(session string) *translate.RunStep {
	return &translate.RunStep{RunID: "wf_1", NodePath: reviewPath, SessionID: session}
}

func runTurnsAt(t *testing.T, h *Runtime, nodePath string) (kinds [][]marotte.EntryKind, prompts []*marotte.EntryPrompt) {
	t.Helper()
	l, err := h.runs.log.log(t.Context(), "wf_1")
	if err != nil || l == nil {
		t.Fatalf("Setup: the run log is unreadable: %v", err)
	}
	all, err := l.All(t.Context())
	if err != nil {
		t.Fatalf("Setup: reading the run log: %v", err)
	}
	at := map[string]int{}
	for i := range all {
		e := &all[i]
		if e.Kind == marotte.EntryKindTurnOpen {
			var to marotte.EntryTurnOpen
			if json.Unmarshal(e.Payload, &to) != nil || to.NodePath != nodePath {
				continue
			}
			at[e.Turn] = len(kinds)
			kinds = append(kinds, nil)
			prompts = append(prompts, to.Prompt)
		}
		if i, ok := at[e.Turn]; ok {
			kinds[i] = append(kinds[i], e.Kind)
		}
	}
	return kinds, prompts
}

// A paused step's turn closes when its chat's session ends. The message goes out on the session the
// chat reopens and KAS opens a fresh turn for the step, which the typed words head as its prompt,
// whether its node_start lands while the send is in flight or after it returns.
func TestStepMessage_AResumeAfterTheTurnClosedHeadsTheNextTurnAsItsPrompt(t *testing.T) {
	t.Parallel()
	for _, via := range []string{"answer_route", "message_route", "prompt_route"} {
		for _, timing := range []string{"node_start_during_send", "node_start_after_send"} {
			t.Run(via+"_"+timing, func(t *testing.T) {
				h, br := messageHub(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused)
				h.coord.runs = h.runs.log
				h.coord.closeHostedRuns(t.Context(), runChatOf("wf_1"), marotte.StopReasonInterrupted)
				if via != "prompt_route" {
					leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1"})
					br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
				}
				reopen := func() { h.runs.RunNodeStart(t.Context(), reviewStep("sess_step"), runChatOf("wf_1")) }
				if timing == "node_start_during_send" {
					br.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
						if method == marotte.MethodPrompt {
							reopen()
						}
						return nil, nil, false
					}
				}

				var err error
				if via == "answer_route" {
					err = h.runs.answerInput(t.Context(), "wf_1", markerlessAskID(h, "wf_1", reviewPath, "sess_step"), "teal", nil)
				} else {
					_, err = h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "teal", "m-12", "", nil)
				}
				if err != nil {
					t.Fatalf("%s = %v, want nil", via, err)
				}
				if timing == "node_start_after_send" {
					reopen()
				}
				turn := h.runs.log.turn("wf_1", reviewPath)
				if turn == nil {
					t.Fatal("Setup: no open turn after the step's node_start")
				}
				if _, err := turn.TextDelta(t.Context(), "", "say-1", "The summary will be teal."); err != nil {
					t.Fatalf("Setup: folding the step's reply: %v", err)
				}
				h.runs.RunNodeComplete(t.Context(), "wf_1", reviewSegments, "completed", "")

				kinds, prompts := runTurnsAt(t, h, reviewPath)
				wantKinds := []marotte.EntryKind{marotte.EntryKindTurnOpen, marotte.EntryKindText, marotte.EntryKindTurnClose}
				if len(kinds) != 2 || !slices.Equal(kinds[1], wantKinds) {
					t.Fatalf("root/review turns = %v, want the closed question turn then %v", kinds, wantKinds)
				}
				if prompts[0] != nil {
					t.Errorf("the question turn's prompt = %+v, want none", prompts[0])
				}
				if p := prompts[1]; p == nil || p.Text != "teal" || p.ID == "" {
					t.Errorf("the resumed turn's prompt = %+v, want the typed words with their id", p)
				}
				if got := stepSteersIn(t, h); len(got) != 0 {
					t.Errorf("run log steers = %+v, want none: the words head the turn they resumed", got)
				}
			})
		}
	}
}

// A send KAS refused resumed nothing, so the step's next turn carries no prompt the user's words never became.
func TestStepMessage_ARefusedResumeLeavesTheNextTurnWithoutAPrompt(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused)
	h.coord.runs = h.runs.log
	h.coord.closeHostedRuns(t.Context(), runChatOf("wf_1"), marotte.StopReasonInterrupted)
	br.setCallErr(marotte.MethodPrompt, errors.New("bridge died"))

	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "carry on", "m-13", "", nil); err == nil {
		t.Fatal("MessageStep with a failing send = nil, want the send's error")
	}
	h.runs.RunNodeStart(t.Context(), reviewStep("sess_step"), runChatOf("wf_1"))

	if _, prompts := runTurnsAt(t, h, reviewPath); len(prompts) != 2 || prompts[1] != nil {
		t.Errorf("root/review prompts = %+v, want a second turn with none", prompts)
	}
}

// A run that ends before KAS reopens the step still records the words that resumed it.
func TestStepMessage_ARunEndingBeforeTheResumedTurnOpensKeepsTheWords(t *testing.T) {
	t.Parallel()
	h, _ := messageHub(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused)
	h.coord.runs = h.runs.log
	h.coord.closeHostedRuns(t.Context(), runChatOf("wf_1"), marotte.StopReasonInterrupted)
	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "carry on", "m-14", "", nil); err != nil {
		t.Fatalf("MessageStep = %v, want nil", err)
	}

	h.runs.closeRun(t.Context(), "wf_1", string(marotte.RunStatusCancelled))

	got := stepSteersIn(t, h)
	want := []marotte.EntrySteer{{Text: "carry on", Origin: marotte.SteerOriginUser, State: marotte.SteerStateRead}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("run log steers = %+v, want %+v after the step's last turn", got, want)
	}
}

func twoBranchHub(t *testing.T) (*Runtime, *fakeBridge) {
	t.Helper()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	h.runs.log = newRunLog(testsupport.ChatDB(t, t.TempDir()))
	hostRunOn(t, h, "wf_1", br)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1"})
	br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", marotte.RunStatusPaused,
		askStepNode{id: "branch_a", status: "paused", session: "sess_a"}, parkedStep("branch_b", "sess_b")))
	return h, br
}

// The ask is the parked execution's own: a message to it answers there, and a message to a sibling
// paused with no question resumes that sibling.
func TestMessageStep_AnAskAnswersOnlyAtTheExecutionItBelongsTo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		path        string
		wantVerb    marotte.RunStepMessageVerb
		wantSession string
	}{
		{"the asking branch is answered", workflow.PathKey([]string{"root", "branch_b"}), marotte.RunStepMessageAnswer, "sess_b"},
		{"a sibling with no question is resumed", workflow.PathKey([]string{"root", "branch_a"}), marotte.RunStepMessagePrompt, "sess_a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, br := twoBranchHub(t)

			out, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", tc.path, "the main branch", "m-15", "", nil)
			if err != nil {
				t.Fatalf("MessageStep(%s) = %v, want nil", tc.path, err)
			}
			if out.Verb != tc.wantVerb {
				t.Errorf("MessageStep(%s) verb = %q, want %q", tc.path, out.Verb, tc.wantVerb)
			}
			if got := br.paramsFor(marotte.MethodPrompt)["sessionId"]; got != tc.wantSession {
				t.Errorf("session/prompt sessionId = %v, want %s", got, tc.wantSession)
			}
		})
	}
}

// An ask id naming no wait in the fresh read is final: nothing is sent and no agent retries.
func TestAnswerInput_AnAskIDNoWaitCarriesIsGone(t *testing.T) {
	t.Parallel()
	h, br := twoBranchHub(t)

	if err := h.runs.answerInput(t.Context(), "wf_1", "no-such-ask", "the main branch", nil); !errors.Is(err, errAskGone) {
		t.Errorf("AnswerInput for an unknown ask = %v, want errAskGone", err)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Errorf("calls = %v, want no session/prompt to a guessed step", br.callLog())
	}
}

// unrecordableLog is a run log whose wf_1 does not open, so nothing can be placed in it.
func unrecordableLog(t *testing.T) *runLog {
	t.Helper()
	dir := t.TempDir()
	db := testsupport.ChatDB(t, dir)
	plantOldRunLog(t, db, "wf_1", 1)
	testsupport.SpoilChatLines(t, dir, "wf_1", func(*marotte.Entry) bool { return true })
	return newRunLog(db)
}

// Words the run's record cannot hold are not sent: the transcript would never show them.
func TestMessageStep_AMessageTheRecordCannotHoldIsNotSent(t *testing.T) {
	t.Parallel()
	h, br := messageHub(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused)
	h.runs.log = unrecordableLog(t)

	_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "carry on", "m-22", "", nil)

	rec := httptest.NewRecorder()
	h.runRoutes.writeStepErr(rec, "message", "wf_1", reviewPath, err)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("reply = %d %s, want 500", rec.Code, rec.Body.String())
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Errorf("calls = %v, want no session/prompt for unrecorded words", br.callLog())
	}
}

func TestAnswerInput_AnAnswerTheRecordCannotHoldIsNotSentAndTheAskStays(t *testing.T) {
	t.Parallel()
	h, br := askHub(t)
	h.runs.log = unrecordableLog(t)
	askID := readNow(t, h, "wf_1").asks[0].ID

	if err := h.runs.answerInput(t.Context(), "wf_1", askID, "the main branch", nil); !errors.Is(err, errStepUnrecorded) {
		t.Errorf("AnswerInput = %v, want errStepUnrecorded", err)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Errorf("calls = %v, want no session/prompt for an unrecorded answer", br.callLog())
	}
	last := lastAsksOf(t, h, "wf_1")
	if len(last.Asks) != 1 || last.Asks[0].Blocked != "" {
		t.Errorf("after the refused answer the run publishes %+v, want its ask sendable again", last.Asks)
	}
}

// A chat session's end closes the steering turns of the steps it hosted.
func TestStepSteer_AnEngineExitLeavesUnreadRowsNotRead(t *testing.T) {
	t.Parallel()
	h, _ := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	if _, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "check the logs", "m-11", "", nil); err != nil {
		t.Fatalf("Setup: MessageStep = %v", err)
	}

	h.coord.runs = h.runs.log
	h.coord.closeHostedRuns(t.Context(), runChatOf("wf_1"), marotte.StopReasonInterrupted)

	got := stepSteersIn(t, h)
	if len(got) != 1 || got[0].Reason != marotte.SteerReasonBoundary {
		t.Errorf("run log steers = %+v, want one not-read note filed before the turn closed", got)
	}
}
