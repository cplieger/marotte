package agent

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// mountedCard mounts call-1's view in a closed turn of c1, its card in lane, and answers the live mount.
func mountedCard(t *testing.T, lane string) (*Runtime, *testChatStore, *mcpAppMount, string) {
	t.Helper()
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurnIn(t, cs, lane, "call-1", chartApp())
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	got, rec := mountApp(t, h, turn, "call-1")
	m := mountOf(h, got.Mount)
	if rec.Code != http.StatusOK || m == nil {
		t.Fatalf("mount = %d %s, want a live mount", rec.Code, rec.Body.String())
	}
	return h, cs, m, turn
}

// appCallsOf is c1's app_call payloads, per-call entries and counters, in log order.
func appCallsOf(t *testing.T, cs *testChatStore) (calls []marotte.Entry, counters []marotte.EntryAppCall) {
	t.Helper()
	for _, e := range logOf(t, cs, "c1") {
		if e.Kind != marotte.EntryKindAppCall {
			continue
		}
		var p marotte.EntryAppCall
		decodePayload(t, e, &p)
		if p.More > 0 {
			counters = append(counters, p)
			continue
		}
		calls = append(calls, e)
	}
	return calls, counters
}

// endedCall records one view call of m start to end.
func endedCall(t *testing.T, h *Runtime, m *mcpAppMount, callID string) {
	t.Helper()
	if !h.mcpApps.beginCall(m, callID, "refresh") {
		t.Fatalf("beginCall(%s) refused a live mount", callID)
	}
	h.recordAppCall(m, &appCall{CallID: callID, Tool: "refresh", Status: marotte.AppCallDone})
}

func TestMcpAppRecord_FilesAnAppCallInTheSettledCardsTurnAndLane(t *testing.T) {
	h, cs, m, turn := mountedCard(t, "sub-1")
	before := len(bufferedSince(h, 0))

	if !h.mcpApps.beginCall(m, "ac-1", "refresh") {
		t.Fatal("beginCall refused a live mount")
	}
	h.recordAppCall(m, &appCall{
		CallID: "ac-1", Tool: "refresh", ArgumentsPreview: json.RawMessage(`{"days":3}`),
		DecidedBy: marotte.AppCallByUser, Status: marotte.AppCallDone, ResultBytes: 42,
	})

	calls, counters := appCallsOf(t, cs)
	if len(calls) != 1 || len(counters) != 0 {
		t.Fatalf("app_call entries = %v, counters %v; want one per-call entry", calls, counters)
	}
	e := calls[0]
	var p marotte.EntryAppCall
	decodePayload(t, e, &p)
	want := marotte.EntryAppCall{
		ToolCallID: "call-1", CallID: "ac-1", Tool: "refresh", ArgumentsPreview: json.RawMessage(`{"days":3}`),
		DecidedBy: marotte.AppCallByUser, Status: marotte.AppCallDone, ResultBytes: 42,
	}
	if e.ID != marotte.AppCallID("ac-1") || e.Turn != turn || e.Lane != "sub-1" || string(mustJSON(t, p)) != string(mustJSON(t, want)) {
		t.Errorf("app_call = %s %s/%s %+v, want %s in the card's turn %s and lane sub-1 with %+v",
			e.ID, e.Turn, e.Lane, p, marotte.AppCallID("ac-1"), turn, want)
	}
	sent := payloadsOfType[marotte.EntryAppendedPayload](t, bufferedSince(h, 0)[before:], marotte.EventEntryAppended)
	if len(sent) != 1 || sent[0].Entry.ID != e.ID || sent[0].Entry.Seq != e.Seq {
		t.Errorf("entry_appended = %+v, want the filed app_call", sent)
	}
}

func TestMcpAppRecord_BoundsACardsEntriesAndCountsTheRestPerMount(t *testing.T) {
	h, cs, m, turn := mountedCard(t, "")
	for i := range 1000 {
		endedCall(t, h, m, "ac-"+itoa(i))
	}
	calls, counters := appCallsOf(t, cs)
	if len(calls) != mcpAppCallsPerCard || len(counters) != 0 {
		t.Fatalf("after 1000 calls: %d per-call entries and %v counters, want %d and none while the mount lives",
			len(calls), counters, mcpAppCallsPerCard)
	}

	if !h.mcpApps.dispose(m.id) {
		t.Fatal("dispose found no mount")
	}
	if _, counters = appCallsOf(t, cs); len(counters) != 1 || counters[0].More != 800 || counters[0].ToolCallID != "call-1" {
		t.Fatalf("counters at the mount's end = %+v, want one for call-1 counting 800", counters)
	}

	got, _ := mountApp(t, h, turn, "call-1")
	again := mountOf(h, got.Mount)
	for i := range 3 {
		endedCall(t, h, again, "bc-"+itoa(i))
	}
	h.mcpApps.dispose(again.id)
	calls, counters = appCallsOf(t, cs)
	if len(calls) != mcpAppCallsPerCard || len(counters) != 2 || counters[1].More != 3 {
		t.Errorf("after a second mount's 3 calls: %d per-call entries, counters %+v; want %d and a second counting 3",
			len(calls), counters, mcpAppCallsPerCard)
	}
}

func TestMcpAppRecord_ACallEndingAfterItsMountStillFilesAndTheCounterWaitsForIt(t *testing.T) {
	h, cs, m, _ := mountedCard(t, "")
	for i := range mcpAppCallsPerCard + 1 {
		endedCall(t, h, m, "ac-"+itoa(i))
	}
	if !h.mcpApps.beginCall(m, "late", "refresh") {
		t.Fatal("beginCall refused a live mount")
	}
	h.mcpApps.dispose(m.id)
	if h.mcpApps.beginCall(m, "later", "refresh") {
		t.Error("beginCall admitted a call on an ended mount")
	}
	if _, counters := appCallsOf(t, cs); len(counters) != 0 {
		t.Fatalf("counters with a call in flight = %+v, want none yet", counters)
	}

	h.recordAppCall(m, &appCall{CallID: "late", Tool: "refresh", Status: marotte.AppCallCancelled, CancelSent: true})

	if _, counters := appCallsOf(t, cs); len(counters) != 1 || counters[0].More != 2 {
		t.Errorf("counters once the last call ended = %+v, want one counting 2", counters)
	}
}

// counterRows is c1's counter entries in log order, with their entry ids.
func counterRows(t *testing.T, cs *testChatStore) (ids []string, counters []marotte.EntryAppCall) {
	t.Helper()
	for _, e := range logOf(t, cs, "c1") {
		var p marotte.EntryAppCall
		if e.Kind == marotte.EntryKindAppCall {
			decodePayload(t, e, &p)
		}
		if p.More > 0 {
			ids, counters = append(ids, e.ID), append(counters, p)
		}
	}
	return ids, counters
}

func TestMcpAppRecord_ACallPastTheCapFilesItsMountsMarkerBeforeItRuns(t *testing.T) {
	h, cs, m, _ := mountedCard(t, "")
	for i := range mcpAppCallsPerCard {
		endedCall(t, h, m, "ac-"+itoa(i))
	}
	past := []*appCall{{CallID: "past-1", Tool: "refresh"}, {CallID: "past-2", Tool: "refresh"}}
	for _, call := range past {
		if !h.mcpApps.beginCall(m, call.CallID, call.Tool) {
			t.Fatal("beginCall refused a live mount")
		}
		if err := h.startAppCall(m, call); err != nil {
			t.Fatalf("startAppCall(%s) = %v, want the call to run", call.CallID, err)
		}
	}
	ids, counters := counterRows(t, cs)
	if len(counters) != 1 || counters[0].Status != marotte.AppCallStarted || counters[0].More != 1 ||
		counters[0].CallID == "" || ids[0] != marotte.AppCallID(counters[0].CallID) {
		t.Fatalf("counters while calls past the cap run = %v %+v, want one started marker for the mount", ids, counters)
	}
	marker := counters[0].CallID

	for _, call := range past {
		call.Status = marotte.AppCallDone
		h.recordAppCall(m, call)
	}
	h.mcpApps.dispose(m.id)
	ids, counters = counterRows(t, cs)
	if len(counters) != 2 || counters[1].CallID != marker || counters[1].More != 2 || counters[1].Status != "" ||
		ids[1] != marotte.AppCallEndID(marker) {
		t.Errorf("counters at the mount's end = %v %+v, want the marker's end row counting 2", ids, counters)
	}
}

func TestMcpAppRecord_ACallPastTheCapWhoseMarkerCannotBeFiledNeverRuns(t *testing.T) {
	h, cs, m, _ := mountedCard(t, "")
	for i := range mcpAppCallsPerCard {
		endedCall(t, h, m, "ac-"+itoa(i))
	}
	c, _, err := cs.Lookup(t.Context(), "c1")
	if err != nil {
		t.Fatalf("Setup: lookup: %v", err)
	}
	if _, err := cs.Delete(t.Context(), "c1", c.Record); err != nil {
		t.Fatalf("Setup: delete: %v", err)
	}
	for _, id := range []string{"past-1", "past-2"} {
		if !h.mcpApps.beginCall(m, id, "refresh") {
			t.Fatal("beginCall refused a live mount")
		}
		if err := h.startAppCall(m, &appCall{CallID: id, Tool: "refresh"}); err == nil {
			t.Errorf("startAppCall(%s) = nil with no marker filed, want an error so the call never runs", id)
		}
	}
}

func TestMcpAppRecord_EveryCallBroadcastsItsEndPastTheCardsCap(t *testing.T) {
	h, cs, m, turn := mountedCard(t, "")
	for i := range mcpAppCallsPerCard + 1 {
		endedCall(t, h, m, "ac-"+itoa(i))
	}
	if calls, _ := appCallsOf(t, cs); len(calls) != mcpAppCallsPerCard {
		t.Fatalf("%d per-call entries, want the cap %d", len(calls), mcpAppCallsPerCard)
	}
	states := appCallStates(t, h)
	last := marotte.AppCallStatePayload{
		Turn: turn, ToolCallID: "call-1", CallID: "ac-" + itoa(mcpAppCallsPerCard), Tool: "refresh", Status: marotte.AppCallDone,
	}
	if len(states) != mcpAppCallsPerCard+1 || states[len(states)-1] != last {
		t.Errorf("app_call_state frames = %+v, want one end per call, the last %+v", states, last)
	}
}

// KAS replays no app_call, so a merge keeps the record's in place.
func TestMergeEntries_KeepsTheRecordsAppCalls(t *testing.T) {
	t.Parallel()
	appCall := entryRow{
		kind: marotte.EntryKindAppCall, id: marotte.AppCallID("ac-1"),
		payload: marotte.EntryAppCall{ToolCallID: "C", CallID: "ac-1", Status: marotte.AppCallDone},
	}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		callRow("C", "", ""), resultRow("C", "", marotte.ToolCompleted), appCall,
		textRow("S", "", "done"),
		liveClose("T1:e1", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		callRow("C", "", ""), resultRow("C", "", marotte.ToolCompleted),
		textRow("S", "", "done"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 || countKind(merged[0], marotte.EntryKindAppCall) != 1 ||
		merged[0].Entries[3].ID != marotte.AppCallID("ac-1") {
		t.Errorf("merged turns:\n%s\nwant the record's app_call kept right after its card's result", dumpMerged(merged))
	}
}

// KAS names a view call's elicitation by the card's tool call id, not the call's own id, so the ask lives until the
// card's last call in flight ends, then is answered cancel and settled moot.
func TestAppViewAskCancelledWhenCardLastCallEnds(t *testing.T) {
	h, _, m, _ := mountedCard(t, "")
	origin := newFakeBridge()
	for _, id := range []string{"ac-1", "ac-2"} {
		if !h.mcpApps.beginCall(m, id, "refresh") {
			t.Fatalf("beginCall(%s) refused a live mount", id)
		}
	}
	ask := requestIDOf(t, h.bus.pendingPerms.add(5, "", marotte.NewEvent(marotte.EventElicitationNeeded, "c1",
		marotte.ElicitationNeededPayload{ToolCallID: m.callID, SessionID: m.session, FromAppView: true}), origin))
	before := len(bufferedSince(h, 0))

	h.recordAppCall(m, &appCall{CallID: "ac-1", Tool: "refresh", Status: marotte.AppCallDone})
	if _, open := h.bus.PendingElicitation("c1", ask); !open || origin.respondCount() != 0 {
		t.Fatalf("after the first call ended: open %v, %d answers; want the ask still pending", open, origin.respondCount())
	}

	h.recordAppCall(m, &appCall{CallID: "ac-2", Tool: "refresh", Status: marotte.AppCallDone})
	res, answered := origin.responseTo(5)
	if _, open := h.bus.PendingElicitation("c1", ask); open || !answered ||
		!reflect.DeepEqual(res.result, marotte.ElicitationResult{Action: marotte.ElicitationActionCancel}) {
		t.Errorf("after the last call ended: open %v, answer %+v (%v); want it answered cancel", open, res.result, answered)
	}
	settled := payloadsOfType[marotte.DecisionSettledPayload](t, bufferedSince(h, 0)[before:], marotte.EventDecisionSettled)
	if len(settled) != 1 || int64(settled[0].RequestID) != ask || settled[0].SettledBy != marotte.SettledByMoot {
		t.Errorf("decision_settled = %+v, want one for %d settled moot", settled, ask)
	}
}
