package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/ruleengine"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

const (
	floorPolicyAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"always","kind":"allow_always"},` +
		`{"optionId":"reject","kind":"reject_once"},{"optionId":"never","kind":"reject_always"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"implicit","capability":"fs_write"}}}}`
	floorAdminAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","consent":{"scope":"administration"}}}}`
	floorClassifierAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","trustClassifier":{"reason":"breaker"}}}}`
	floorNoAllowAsk = `{"options":[{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"implicit","capability":"fs_write"}}}}`
	floorOrgAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"execute_bash","consent":{"askType":"explicit","capability":"shell","scope":"organization"}}}}`
	floorKiroProtectedAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"explicit","capability":"fs_write",` +
		`"resource":"/workspace/.kiro/hooks/gate.json","matchedRule":{"capability":"fs_write","effect":"ask"},` +
		`"scope":"kiro","source":"kiro-scope:protected-path","alwaysAllowUnavailableReason":"protected_path"}}}}`
	// floorDangerousDeleteAsk is KAS's fixed ask for a recursive delete of a folder that holds the home folder, which
	// no rule raised; KAS raises it on the trust-all path too.
	floorDangerousDeleteAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"execute_bash","command":"rm -rf /config","consent":{"capability":"shell",` +
		`"resource":"rm -rf /config","askType":"explicit","persistableConsent":false,"alwaysAllowUnavailableReason":"kiro_rule",` +
		`"workspaceRoot":"/workspace","scopes":[]},"askKind":"tool_call_approval"}}}`
	// floorClassifierWrongAskTypeAsk carries a stamp beside an askType of the wrong type. The translator cancels an ask
	// with a wrong-typed field it reads before either floor sees it (TestUnattendedFloors_TheTranslatorCancelsAMalformedAskFirst);
	// askType, matchedRule and hookName only the floors read.
	floorClassifierWrongAskTypeAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","trustClassifier":{"reason":"breaker"},"consent":{"askType":5,"capability":"fs_write"}}}}`
	floorExplicitEmptyRuleAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"execute_bash","consent":{"askType":"explicit","capability":"shell","matchedRule":{}}}}}`
	floorWrongAskTypeAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":5,"capability":"fs_write"}}}}`
	floorUnknownAskTypeAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","consent":{"askType":"sideways","capability":"fs_write"}}}}`
	floorWrongHookNameAsk = `{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","hookName":7,"consent":{"askType":"implicit","capability":"fs_write"}}}}`
	// floorTranslatorBase is a well-formed ask Kiro's safety check handed to a person, every field the floors decide on
	// set.
	floorTranslatorBase = `{"toolCall":{"title":"Write a.txt","kind":"edit"},` +
		`"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"fs_write","askKind":"tool_call_approval","trustClassifier":{"reason":"breaker"},` +
		`"consent":{"askType":"implicit","capability":"fs_write","scope":"user","resource":"/workspace/a.txt","triggeringResource":"a.txt"}}}}`
	floorPlanAsk = `{"sessionId":"sess_plan","options":[{"optionId":"once","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}],` +
		`"_meta":{"kiro":{"toolId":"update_workflow","workflowPlan":{"kind":"launch"},` +
		`"requester":{"sessionId":"sess_plan","workflow":{"workflowId":"wf_plan","nodeId":"plan"}}}}}`
)

// floorHub is c1 over a responding bridge with a rule engine wired, the ask budget shortened and Settings holding
// keys.
func floorHub(t *testing.T, keys map[string]any, opts ...Option) (*Runtime, *respondingBridge) {
	t.Helper()
	body, err := json.Marshal(keys)
	if err != nil {
		t.Fatal(err)
	}
	return floorHubConfig(t, body, opts...)
}

// floorHubConfig is floorHub with config.json holding body, or absent when body is nil.
func floorHubConfig(t *testing.T, body []byte, opts ...Option) (*Runtime, *respondingBridge) {
	t.Helper()
	dir := t.TempDir()
	if body != nil {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h, br := hubForFSTest(t, t.TempDir(), append([]Option{WithConfigDir(dir), withUnattendedAskBudget(floorAskBudget)}, opts...)...)
	br.callResults = map[string]json.RawMessage{marotte.MethodSessionSteer: json.RawMessage(`{"queued":true}`)}
	h.SetRuleEngine(ruleengine.New(&ruleengine.Deps{WakeHold: wakeHoldBound}))
	return h, br
}

// openedWith records the presets c1's session opened with, as its door does.
func openedWith(t *testing.T, h *Runtime, profile string) {
	t.Helper()
	p, ok := policyfile.ProfileFor(profile)
	if !ok {
		t.Fatalf("no %s profile", profile)
	}
	h.bridge.mgr.get("c1").recordOpenedPresets(p.Presets)
}

// forgetOpenedPresets leaves c1's session with no presets recorded, as before its door finished.
func forgetOpenedPresets(h *Runtime) {
	sb := h.bridge.mgr.get("c1")
	sb.mu.Lock()
	sb.openedPresets, sb.presetsKnown = nil, false
	sb.mu.Unlock()
}

func sendFloorAsk(t *testing.T, h *Runtime, id int64, params string) {
	t.Helper()
	h.routeInboundRequest(t.Context(), "c1", h.originOf("c1"), &marotte.RPCResponse{
		Method: marotte.MethodRequestPermission, ID: &id, Params: json.RawMessage(params),
	})
}

// sendRunFloorAsk sends params into the chat of workflowID's scheduled run, opened trusted, through the run host
// session's own door (translateACPEvent) as the run's engine does: the translator first, then the floors.
func sendRunFloorAsk(t *testing.T, h *Runtime, br *respondingBridge, workflowID string, id int64, params string) {
	t.Helper()
	trusted, _ := policyfile.ProfileFor(policyfile.ProfileTrusted)
	runChat := marotte.RunHostChatID(workflowID)
	h.insertBridgeNow(runChat, testBridge(br, bridgeReady))
	h.runs.grantLease(t.Context(), workflowID, "nightly",
		scheduledLaunch(launchrule.Row{ID: "sched-1"}, time.Time{}), &runlease.HostSecurity{Presets: trusted.Presets})
	h.translateACPEvent(runChat, h.originOf(runChat), &marotte.RPCResponse{
		Method: marotte.MethodRequestPermission, ID: &id, Params: json.RawMessage(params),
	})
}

// floorAnswer is the outcome the floor sent, failing when it sent none within two seconds.
func floorAnswer(t *testing.T, br *respondingBridge) *marotte.PermissionOutcome {
	t.Helper()
	select {
	case <-br.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the floor answered nothing, so the ask waits for a person who is not there")
	}
	br.respMu.Lock()
	got := br.response.result
	br.respMu.Unlock()
	outcome, ok := got.(*marotte.PermissionOutcome)
	if !ok {
		t.Fatalf("answered with %T (%v), want a permission outcome", got, got)
	}
	return outcome
}

// floorAskBudget is floorHub's ask budget.
const floorAskBudget = 20 * time.Millisecond

// noFloorAnswer fails when anything answers the ask within many of floorHub's budgets.
func noFloorAnswer(t *testing.T, br *respondingBridge) {
	t.Helper()
	select {
	case <-br.done:
		t.Fatal("the floor answered an ask a person is there to answer")
	case <-time.After(15 * floorAskBudget):
	}
}

func rejectionReasonOf(o *marotte.PermissionOutcome) string {
	if o.Meta == nil {
		return ""
	}
	return o.Meta.Kiro.RejectionReason
}

func botAnswers(t *testing.T, answer string) float64 {
	t.Helper()
	return testsupport.MetricValue(t, `marotte_bot_unattended_answers_total{answer="`+answer+`"}`)
}

// awaitBotAnswers waits for answer's count to pass base: the floor counts once the answer is delivered.
func awaitBotAnswers(t *testing.T, answer string, base float64) {
	t.Helper()
	waitFor(t, func() bool { return botAnswers(t, answer) > base })
}

func TestBotFloor_ARuleTurnsAskIsRefusedByDefault(t *testing.T) {
	h, br := floorHub(t, map[string]any{})
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	refused, approved := botAnswers(t, "refused"), botAnswers(t, "approved")
	sendFloorAsk(t, h, 7001, floorPolicyAsk)
	o := floorAnswer(t, br)
	awaitBotAnswers(t, "refused", refused)
	if got := botAnswers(t, "refused") - refused; got != 1 {
		t.Errorf("refused answers counted %v, want 1", got)
	}
	if got := botAnswers(t, "approved") - approved; got != 0 {
		t.Errorf("approved answers counted %v, want 0", got)
	}
	if o.Outcome.OptionID != "reject" {
		t.Errorf("optionId = %q, want the one-shot reject", o.Outcome.OptionID)
	}
	// The note is the Bot turn's, so the agent reads why: a turn nobody watches, not a run.
	reason := rejectionReasonOf(o)
	if !strings.Contains(reason, "no one watching") || strings.Contains(reason, "run") {
		t.Errorf("rejectionReason = %q, want the Bot turn's own note", reason)
	}
}

// A config.json that is absent or not one JSON object reads the switch as off.
func TestBotFloor_AnAbsentOrUnreadableSettingRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{name: "absent"},
		{name: "unreadable", body: []byte(`{"bot_auto_approve":true`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, br := floorHubConfig(t, nil)
			if tc.body != nil {
				// Broken after boot: a file never readable since boot starts no engine (errTrustUnknown).
				rewriteConfigByHand(t, h.lifecycle.configDir, string(tc.body))
			}
			openedWith(t, h, policyfile.ProfileTrusted)
			openRuleTurn(t, h, 1)
			sendFloorAsk(t, h, 7010, floorPolicyAsk)
			if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
				t.Errorf("optionId = %q, want reject", got)
			}
		})
	}
}

func TestBotFloor_TheSwitchApprovesOnceNeverAlways(t *testing.T) {
	h, br := floorHub(t, map[string]any{settings.KeyBotAutoApprove: true})
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	approved := botAnswers(t, "approved")
	sendFloorAsk(t, h, 7002, floorPolicyAsk)
	if got := floorAnswer(t, br).Outcome.OptionID; got != "once" {
		t.Errorf("optionId = %q, want allow_once's", got)
	}
	awaitBotAnswers(t, "approved", approved)
	if got := botAnswers(t, "approved") - approved; got != 1 {
		t.Errorf("approved answers counted %v, want 1", got)
	}
}

// The run floor's switch approves no Bot turn.
func TestBotFloor_TheScheduledSwitchApprovesNoBotTurn(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{settings.KeyScheduledAutoApprove: true})
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	sendFloorAsk(t, h, 7003, floorPolicyAsk)
	if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
		t.Errorf("optionId = %q, want reject", got)
	}
}

func TestBotFloor_TheSwitchStillRefusesWhatNeedsAPerson(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		profile string
		params  string
	}{
		{name: "administrator", profile: policyfile.ProfileTrusted, params: floorAdminAsk},
		{name: "organization", profile: policyfile.ProfileTrusted, params: floorOrgAsk},
		{name: "kiro_protected_trusted", profile: policyfile.ProfileTrusted, params: floorKiroProtectedAsk},
		// The safety-check arm skips an explicit ask, so the kiro arm alone refuses it here.
		{name: "kiro_protected_delegated", profile: policyfile.ProfileDelegated, params: floorKiroProtectedAsk},
		{name: "dangerous_delete_trusted", profile: policyfile.ProfileTrusted, params: floorDangerousDeleteAsk},
		{name: "dangerous_delete_delegated", profile: policyfile.ProfileDelegated, params: floorDangerousDeleteAsk},
		{name: "dangerous_delete_unrestricted", profile: policyfile.ProfileUnrestricted, params: floorDangerousDeleteAsk},
		{name: "safety_check_delegated", profile: policyfile.ProfileDelegated, params: floorPolicyAsk},
		{name: "safety_check_stamped_not_delegated", profile: policyfile.ProfileTrusted, params: floorClassifierAsk},
		{name: "no_recorded_presets", params: floorPolicyAsk},
		{name: "no_allow_option", profile: policyfile.ProfileTrusted, params: floorNoAllowAsk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, br := floorHub(t, map[string]any{settings.KeyBotAutoApprove: true})
			if tc.profile != "" {
				openedWith(t, h, tc.profile)
			} else {
				forgetOpenedPresets(h)
			}
			openRuleTurn(t, h, 1)
			sendFloorAsk(t, h, 7004, tc.params)
			if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
				t.Errorf("optionId = %q, want reject", got)
			}
		})
	}
}

func TestBotFloor_APersonsAnswerFirstWins(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{settings.KeyBotAutoApprove: true})
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	sendFloorAsk(t, h, 7005, floorPolicyAsk)
	ids := pendingAskIDs(t, h)
	if len(ids) != 1 {
		t.Fatalf("asks pending = %v, want the one ask", ids)
	}
	if _, ok := h.bus.TakePendingPerm("c1", ids[0], marotte.DecisionKindPermission, marotte.SettledByUser); !ok {
		t.Fatal("the ask was not pending for the person to claim")
	}
	noFloorAnswer(t, br)
}

func TestBotFloor_AUserSteerClearsTheMark(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{})
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	if code := postSteer(t, h, "m-steer", "look at the tests too"); code != 200 {
		t.Fatalf("Setup: steer = %d, want 200", code)
	}
	sendFloorAsk(t, h, 7006, floorPolicyAsk)
	noFloorAnswer(t, br)
}

// A steer kiro-cli refuses never reached the turn, so nobody watches it still and its row waits on the list.
func TestBotFloor_ARefusedUserSteerKeepsTheMark(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{})
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	h.coord.sendEntrySteer = func(context.Context, marotte.ChatID, *command.EntrySteer) (string, bool) {
		return command.SteerRefuseFull, false
	}
	if code := postSteer(t, h, "m-steer", "look at the tests too"); code != 200 {
		t.Fatalf("Setup: steer = %d, want 200", code)
	}
	waitFor(t, func() bool {
		for _, e := range listOf(h, "c1") {
			if e.Row != nil && e.Row.Text == "look at the tests too" && e.State == marotte.RunPending {
				return true
			}
		}
		return false
	})
	sendFloorAsk(t, h, 7016, floorPolicyAsk)
	if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
		t.Errorf("optionId = %q, want the floor's reject", got)
	}
}

// A person's steer kiro-cli did not queue reached nobody: one it dropped, and one whose call failed.
func TestBotFloor_AnUnqueuedUserSteerKeepsTheMark(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		arm  func(br *respondingBridge)
	}{
		{name: "dropped", arm: func(br *respondingBridge) {
			br.setCallResult(marotte.MethodSessionSteer, json.RawMessage(`{"queued":false,"dropped":"buffer_full"}`))
		}},
		{name: "bridge_error", arm: func(br *respondingBridge) {
			br.setCallErr(marotte.MethodSessionSteer, errors.New("kas gone"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, br := floorHub(t, map[string]any{})
			tc.arm(br)
			openedWith(t, h, policyfile.ProfileTrusted)
			openRuleTurn(t, h, 1)
			send, sent := h.coord.sendEntrySteer, make(chan bool, 1)
			h.coord.sendEntrySteer = func(ctx context.Context, chatID marotte.ChatID, s *command.EntrySteer) (string, bool) {
				refuse, accepted := send(ctx, chatID, s)
				sent <- accepted
				return refuse, accepted
			}
			if code := postSteer(t, h, "m-steer", "look at the tests too"); code != 200 {
				t.Fatalf("Setup: steer = %d, want 200", code)
			}
			if <-sent {
				t.Fatal("Setup: kiro-cli's reply was read as queued")
			}
			sendFloorAsk(t, h, 7018, floorPolicyAsk)
			if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
				t.Errorf("optionId = %q, want the floor's reject", got)
			}
		})
	}
}

// A person's steer accepted after its turn ended reached that turn, not the rule's next one.
func TestBotFloor_ASteerAcceptedAfterItsTurnEndedKeepsTheNextTurnsMark(t *testing.T) {
	t.Parallel()
	// The stubbed send records no hold in kiro-cli, so the POST answers queued only once the admission wait passed.
	h, br := floorHub(t, map[string]any{}, withAdmissionWait(50*time.Millisecond))
	openedWith(t, h, policyfile.ProfileTrusted)
	first := openRuleTurn(t, h, 1)
	entered, release := make(chan struct{}), make(chan struct{})
	h.coord.sendEntrySteer = func(context.Context, marotte.ChatID, *command.EntrySteer) (string, bool) {
		close(entered)
		<-release
		return "", true
	}
	if code := postSteer(t, h, "m-steer", "look at the tests too"); code != 200 {
		t.Fatalf("Setup: steer = %d, want 200", code)
	}
	<-entered
	closeDepthTurn(t, h, first)
	openRuleTurn(t, h, 1)
	close(release)
	sendFloorAsk(t, h, 7017, floorPolicyAsk)
	if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
		t.Errorf("optionId = %q, want the floor's reject", got)
	}
}

// steerAnswered waits for the one answer a person's steer gives the ask: the steer's reject and note, never the
// floor's, settled by the steer once.
func steerAnswered(t *testing.T, h *Runtime, br *respondingBridge, head uint64) {
	t.Helper()
	o := floorAnswer(t, br)
	if o.Outcome.OptionID != "reject" || rejectionReasonOf(o) != steerRejectionReason {
		t.Errorf("answer = %q with note %q, want the one-shot reject carrying the steer's note", o.Outcome.OptionID, rejectionReasonOf(o))
	}
	// The bridge has the answer before the settle is announced (respondClaimed), so wait for the announcement.
	var got []marotte.DecisionSettledPayload
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if got = settledEvents(t, bufferedSince(h, head)); len(got) > 0 {
			break
		}
	}
	if len(got) != 1 || got[0].SettledBy != marotte.SettledBySteer {
		t.Errorf("decision_settled = %+v, want exactly one, settled by the steer", got)
	}
	if ids := pendingAskIDs(t, h); len(ids) != 0 {
		t.Errorf("asks pending = %v, want none", ids)
	}
}

// A person who steers in over the ask declines it for the agent to read the message; the floor then sends nothing.
func TestBotFloor_AUserSteerOverTheAskDeclinesIt(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{settings.KeyBotAutoApprove: true}, withUnattendedAskBudget(time.Hour))
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	sendFloorAsk(t, h, 7014, floorPolicyAsk)
	turnID, marked := h.coord.turns.unattendedTurn("c1")
	if !marked {
		t.Fatal("Setup: the rule's turn is not marked")
	}
	head := h.bus.fanout.Position().Head
	if code := postSteer(t, h, "m-steer", "I'm here, do this instead"); code != 200 {
		t.Fatalf("Setup: steer = %d, want 200", code)
	}
	steerAnswered(t, h, br, head)
	h.answerBotTurn("c1", h.originOf("c1"), 7014, turnID, json.RawMessage(floorPolicyAsk))
	select {
	case <-br.done:
		t.Error("the floor answered an ask the person's steer already declined")
	default:
	}
}

// A person who steers in while the floor reads its settings wins the ask: the mark is read right before the claim.
func TestBotFloor_AUserSteerDuringTheSettingsReadDeclinesItForThem(t *testing.T) {
	h, br := floorHub(t, map[string]any{settings.KeyBotAutoApprove: true}, withUnattendedAskBudget(time.Hour))
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	sendFloorAsk(t, h, 7019, floorPolicyAsk)
	turnID, marked := h.coord.turns.unattendedTurn("c1")
	if !marked {
		t.Fatal("Setup: the rule's turn is not marked")
	}
	head := h.bus.fanout.Position().Head
	read := readBotAutoApprove
	t.Cleanup(func() { readBotAutoApprove = read })
	readBotAutoApprove = func(ctx context.Context, configDir string) bool {
		if code := postSteer(t, h, "m-steer", "I'm here, do this instead"); code != 200 {
			t.Errorf("Setup: steer = %d, want 200", code)
		}
		waitFor(t, func() bool { _, still := h.coord.turns.unattendedTurn("c1"); return !still })
		return read(ctx, configDir)
	}
	h.answerBotTurn("c1", h.originOf("c1"), 7019, turnID, json.RawMessage(floorPolicyAsk))
	steerAnswered(t, h, br, head)
}

// A program's prompt is not a rule's: the person who reads its chat answers its asks.
func TestBotFloor_AProgramsPromptOpensNoFlooredTurn(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{settings.KeyBotAutoApprove: true})
	openedWith(t, h, policyfile.ProfileTrusted)
	id, _ := h.stagePromptTurnFrom(t, "c1", &marotte.Caller{Label: "grelot"}, nil)
	h.translateACPEvent("c1", h.originOf("c1"), newPromptTurnStartMsg(id))
	sendFloorAsk(t, h, 7015, floorPolicyAsk)
	noFloorAnswer(t, br)
}

// A program's message into the turn is not a person watching it.
func TestBotFloor_AProgramsSteerKeepsTheMark(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{})
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	if _, err := h.dispatcher.Notify(t.Context(), "c1", "1 new; run grelot inbox", &marotte.Caller{Label: "grelot"},
		command.NotifyOptions{}); err != nil {
		t.Fatalf("Setup: notify: %v", err)
	}
	sendFloorAsk(t, h, 7013, floorPolicyAsk)
	if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
		t.Errorf("optionId = %q, want reject", got)
	}
}

func TestBotFloor_AUserTurnInABotIsNeverFloored(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{settings.KeyBotAutoApprove: true})
	if _, err := h.chatStore.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Bot = &marotte.Bot{Goal: "keep the docs tidy"}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	openedWith(t, h, policyfile.ProfileTrusted)
	id, _ := h.stagePromptTurn(t, "c1")
	h.translateACPEvent("c1", h.originOf("c1"), newPromptTurnStartMsg(id))
	sendFloorAsk(t, h, 7007, floorPolicyAsk)
	noFloorAnswer(t, br)
}

// endRunAndWake ends wf on c1 and opens the prompt-less turn KAS wakes the chat with.
func endRunAndWake(t *testing.T, h *Runtime, workflowID string) {
	t.Helper()
	h.runs.observeComplete(t.Context(), "c1", runNotif(methodWFRunComplete, map[string]any{
		"workflowId": workflowID, "status": "completed",
	}))
	h.translateACPEvent("c1", h.originOf("c1"), newTurnStartMsg())
	waitFor(t, func() bool { return h.turnLive("c1") })
}

func TestBotFloor_TheWakeTurnAfterAnAutomaticRunIsFloored(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{})
	openedWith(t, h, policyfile.ProfileTrusted)
	closeDepthTurn(t, h, openRuleTurn(t, h, 1))
	startDepthRun(t, h, "wf_auto")
	endRunAndWake(t, h, "wf_auto")
	sendFloorAsk(t, h, 7008, floorPolicyAsk)
	if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
		t.Errorf("optionId = %q, want reject", got)
	}
}

func TestBotFloor_TheWakeTurnAfterAUsersRunIsNotFloored(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{})
	openedWith(t, h, policyfile.ProfileTrusted)
	id, _ := h.stagePromptTurn(t, "c1")
	h.translateACPEvent("c1", h.originOf("c1"), newPromptTurnStartMsg(id))
	startDepthRun(t, h, "wf_user")
	closeDepthTurn(t, h, id)
	endRunAndWake(t, h, "wf_user")
	sendFloorAsk(t, h, 7009, floorPolicyAsk)
	noFloorAnswer(t, br)
}

func TestBotFloor_AUserSteerIntoAWakeTurnClearsTheMark(t *testing.T) {
	t.Parallel()
	h, br := floorHub(t, map[string]any{})
	openedWith(t, h, policyfile.ProfileTrusted)
	closeDepthTurn(t, h, openRuleTurn(t, h, 1))
	startDepthRun(t, h, "wf_auto")
	endRunAndWake(t, h, "wf_auto")
	if code := postSteer(t, h, "m-steer", "stop after this step"); code != 200 {
		t.Fatalf("Setup: steer = %d, want 200", code)
	}
	sendFloorAsk(t, h, 7010, floorPolicyAsk)
	noFloorAnswer(t, br)
}

// Until E5 deletes the run floor, both floors give one answer to one ask under their own switch.
func TestUnattendedFloors_AnswerOneAskAlike(t *testing.T) {
	t.Parallel()
	keys := map[string]any{settings.KeyBotAutoApprove: true, settings.KeyScheduledAutoApprove: true}
	for _, tc := range []struct {
		name   string
		params string
		want   string
	}{
		{name: "policy", params: floorPolicyAsk, want: "once"},
		{name: "administrator", params: floorAdminAsk, want: "reject"},
		{name: "organization", params: floorOrgAsk, want: "reject"},
		{name: "kiro_protected", params: floorKiroProtectedAsk, want: "reject"},
		{name: "dangerous_delete", params: floorDangerousDeleteAsk, want: "reject"},
		{name: "classifier", params: floorClassifierAsk, want: "reject"},
		{name: "no_allow_option", params: floorNoAllowAsk, want: "reject"},
		// A field of the wrong type keeps its siblings' refusal and approves nothing.
		{name: "classifier_wrong_ask_type", params: floorClassifierWrongAskTypeAsk, want: "reject"},
		{name: "explicit_empty_rule", params: floorExplicitEmptyRuleAsk, want: "reject"},
		// Fields only the floors read, which the translator lets through: a part marotte could not read approves
		// nothing, while a label it only shows blocks nothing.
		{name: "wrong_typed_ask_type", params: floorWrongAskTypeAsk, want: "reject"},
		{name: "unknown_ask_type", params: floorUnknownAskTypeAsk, want: "reject"},
		{name: "wrong_typed_hook_name", params: floorWrongHookNameAsk, want: "once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, br := floorHub(t, keys)
			openedWith(t, h, policyfile.ProfileTrusted)
			openRuleTurn(t, h, 1)
			sendFloorAsk(t, h, 7011, tc.params)
			if got := floorAnswer(t, br).Outcome.OptionID; got != tc.want {
				t.Errorf("chat floor optionId = %q, want %q", got, tc.want)
			}

			sendRunFloorAsk(t, h, br, "wf_alike", 7012, tc.params)
			if got := floorAnswer(t, br).Outcome.OptionID; got != tc.want {
				t.Errorf("run floor optionId = %q, want %q", got, tc.want)
			}
		})
	}
}

// floorDrive sends params to one floor of h, with nobody watching, and returns the reason that floor refuses with.
type floorDrive struct {
	name   string
	reason string
	send   func(t *testing.T, h *Runtime, br *respondingBridge, params string)
}

var unattendedFloors = []floorDrive{
	{name: "bot", reason: botTurnRejectionReason, send: func(t *testing.T, h *Runtime, _ *respondingBridge, params string) {
		t.Helper()
		openedWith(t, h, policyfile.ProfileTrusted)
		openRuleTurn(t, h, 1)
		sendFloorAsk(t, h, 7040, params)
	}},
	{name: "run", reason: unattendedRejectionReason, send: func(t *testing.T, h *Runtime, br *respondingBridge, params string) {
		t.Helper()
		sendRunFloorAsk(t, h, br, "wf_notice", 7041, params)
	}},
}

// The translator answers an ask first and cancels one with a wrong-typed field it reads, so neither floor decides on
// a frame it read only in part, a dropped safety check stamp included: loosening that decode lets a floor answer
// these, with the reject a cancel is not. Each row keeps the reject option a floor would pick. The fields only the
// floors read are TestUnattendedFloors_AnswerOneAskAlike's.
func TestUnattendedFloors_TheTranslatorCancelsAMalformedAskFirst(t *testing.T) {
	t.Parallel()
	keys := map[string]any{settings.KeyBotAutoApprove: true, settings.KeyScheduledAutoApprove: true}
	for _, tc := range []struct{ name, from, to string }{
		// The control: the floor's own refusal, which a cancel is not.
		{name: "well_formed"},
		{name: "title", from: `"title":"Write a.txt"`, to: `"title":7`},
		{name: "tool_kind", from: `"kind":"edit"`, to: `"kind":7`},
		{name: "option_id", from: `{"optionId":"once",`, to: `{"optionId":7,`},
		{name: "option_kind", from: `"kind":"allow_once"`, to: `"kind":7`},
		{name: "meta_not_an_object", from: `"_meta":{`, to: `"_meta":7,"x":{`},
		{name: "kiro_not_an_object", from: `"kiro":{`, to: `"kiro":7,"x":{`},
		{name: "tool_id", from: `"toolId":"fs_write"`, to: `"toolId":7`},
		{name: "ask_kind", from: `"askKind":"tool_call_approval"`, to: `"askKind":7`},
		{name: "stamp_not_an_object", from: `"trustClassifier":{"reason":"breaker"}`, to: `"trustClassifier":"breaker"`},
		{name: "consent_not_an_object", from: `"consent":{`, to: `"consent":7,"x":{`},
		{name: "consent_scope", from: `"scope":"user"`, to: `"scope":7`},
		{name: "consent_capability", from: `"capability":"fs_write"`, to: `"capability":7`},
		{name: "consent_resource", from: `"resource":"/workspace/a.txt"`, to: `"resource":7`},
		{name: "consent_triggering_resource", from: `"triggeringResource":"a.txt"`, to: `"triggeringResource":7`},
	} {
		params := floorTranslatorBase
		if tc.from != "" {
			if n := strings.Count(params, tc.from); n != 1 {
				t.Fatalf("%s: the base ask holds %q %d times, want once", tc.name, tc.from, n)
			}
			params = strings.Replace(params, tc.from, tc.to, 1)
		}
		for _, f := range unattendedFloors {
			t.Run(tc.name+"_"+f.name, func(t *testing.T) {
				t.Parallel()
				h, br := floorHub(t, keys)
				f.send(t, h, br, params)
				o := floorAnswer(t, br).Outcome
				cancelled := o.Outcome == marotte.PermissionOutcomeCancelled().Outcome.Outcome && o.OptionID == ""
				switch {
				case tc.from == "" && (cancelled || o.OptionID != "reject"):
					t.Errorf("answered %+v, want the floor's one-shot reject of the stamped ask", o)
				case tc.from != "" && !cancelled:
					t.Errorf("answered %+v, want the translator's cancel before either floor reads the ask", o)
				case tc.from != "":
					// Nothing was filed for a floor to claim and answer again.
					noFloorAnswer(t, br)
				}
			})
		}
	}
}

// Each floor refuses a plan approval with no note and first steers its note to the asking session as a system
// notification, so the model does not read the refusal as a person's.
func TestUnattendedFloors_APlanRefusalSteersANoticeFirst(t *testing.T) {
	t.Parallel()
	for _, f := range unattendedFloors {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			h, br := floorHub(t, map[string]any{})
			steers := recordNoticeSteers(t, h, br)
			f.send(t, h, br, floorPlanAsk)
			o := floorAnswer(t, br)
			if o.Outcome.OptionID != "reject" || rejectionReasonOf(o) != "" {
				t.Errorf("answer = %q with note %q, want the one-shot reject with no note", o.Outcome.OptionID, rejectionReasonOf(o))
			}
			got := steers()
			if len(got) != 1 {
				t.Fatalf("steered %+v, want one notice", got)
			}
			wantNoticeSteer(t, got[0], "sess_plan", f.reason)
		})
	}
}

// A notice KAS refuses, drops or never answers still leaves the refusal to arrive, within the notice's bound.
func TestUnattendedFloors_AFailedNoticeStillRefuses(t *testing.T) {
	bound := refusalNoticeTimeout
	t.Cleanup(func() { refusalNoticeTimeout = bound })
	refusalNoticeTimeout = 100 * time.Millisecond
	for _, tc := range []struct {
		name string
		arm  func(lane *fakeBridge) func()
	}{
		{name: "error", arm: func(lane *fakeBridge) func() {
			lane.setCallErr(marotte.MethodSessionSteer, errors.New("kas gone"))
			return func() {}
		}},
		{name: "dropped", arm: func(lane *fakeBridge) func() {
			lane.setCallResult(marotte.MethodSessionSteer, json.RawMessage(`{"queued":false,"dropped":"epoch_changed"}`))
			return func() {}
		}},
		{name: "hang", arm: func(lane *fakeBridge) func() {
			never := make(chan struct{})
			lane.setBlockOn(marotte.MethodSessionSteer, never)
			return func() { close(never) }
		}},
	} {
		for _, f := range unattendedFloors {
			t.Run(tc.name+"_"+f.name, func(t *testing.T) {
				h, br := floorHub(t, map[string]any{})
				lane := fakeSourceOf(t, h).lane
				t.Cleanup(tc.arm(lane))
				start := time.Now()
				f.send(t, h, br, floorPlanAsk)
				if got := floorAnswer(t, br).Outcome.OptionID; got != "reject" {
					t.Errorf("optionId = %q, want the reject despite the failed notice", got)
				}
				if elapsed := time.Since(start); elapsed > time.Second {
					t.Errorf("the refusal took %v, want it inside the notice's %v bound", elapsed, refusalNoticeTimeout)
				}
				if n := countCalls(lane, marotte.MethodSessionSteer); n != 1 {
					t.Errorf("notices sent = %d, want 1", n)
				}
			})
		}
	}
}

// A steer whose run-list write failed is not offered to kiro-cli: the stored list is the record a restart reads, so a
// steer sent past a failed write could reach the agent with nothing on disk to keep its words. It waits on the list.
func TestRunList_AFailedListWriteOffersNoSteer(t *testing.T) {
	t.Parallel()
	h, _ := floorHub(t, map[string]any{})
	openedWith(t, h, policyfile.ProfileTrusted)
	openRuleTurn(t, h, 1)
	var offered atomic.Int32
	h.coord.sendEntrySteer = func(context.Context, marotte.ChatID, *command.EntrySteer) (string, bool) {
		offered.Add(1)
		return "", true
	}
	cs := h.chatStore.(*testChatStore)
	fault := errors.New("disk full")
	cs.mutateFault.Store(&fault)
	_ = postSteer(t, h, "m-steer", "look at the tests too")
	waitFor(t, func() bool {
		for _, e := range listOf(h, "c1") {
			if e.Row != nil && e.Row.ID == "m-steer" && e.State == marotte.RunPending {
				return true
			}
		}
		return false
	})
	cs.mutateFault.Store(nil)
	if n := offered.Load(); n != 0 {
		t.Errorf("offered %d steers past a failed run-list write, want none", n)
	}
}

// Under an untrusted engine the Bot turn floor approves nothing, even a user rule's ask it approves on a trusted one.
func TestBotFloor_AnUntrustedEngineApprovesNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, params string
		untrusted    bool
		want         string
	}{
		{name: "shell", params: untrustedShellAsk, untrusted: true, want: "reject"},
		{name: "kiro_file_write", params: untrustedKiroWrite, untrusted: true, want: "reject"},
		{name: "user_rule_write", params: userRuleWriteAsk, untrusted: true, want: "reject"},
		{name: "trusted_user_rule_write", params: userRuleWriteAsk, want: "accept"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, br := floorHub(t, map[string]any{settings.KeyBotAutoApprove: true})
			if tc.untrusted {
				markEngineUntrusted(h)
			}
			openedWith(t, h, policyfile.ProfileTrusted)
			openRuleTurn(t, h, 1)
			sendFloorAsk(t, h, 7030, tc.params)
			if got := floorAnswer(t, br).Outcome.OptionID; got != tc.want {
				t.Errorf("optionId = %q, want %q", got, tc.want)
			}
		})
	}
}
