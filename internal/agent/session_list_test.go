package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func row(id, title, updated string, workflow bool) kasSessionRow {
	var r kasSessionRow
	r.SessionID = id
	r.Title = title
	r.UpdatedAt = updated
	r.Meta.Kiro.Status = "idle"
	if workflow {
		r.Meta.Kiro.Workflow = json.RawMessage(`{"workflowId":"wf-1"}`)
	}
	return r
}

// rowCreated builds a row with a creation instant, which the tie-break reads.
func rowCreated(id, title, updated, created string) kasSessionRow {
	r := row(id, title, updated, false)
	r.Meta.Kiro.CreatedAt = created
	return r
}

func ownedBy(t *testing.T, owners map[string][]string) *Runtime {
	t.Helper()
	store := newTestChatStore(t)
	for chatID, sessions := range owners {
		if _, err := store.Mutate(t.Context(), marotte.ChatID(chatID), func(c *marotte.Chat, _ bool) bool {
			c.Name = chatID
			for _, sid := range sessions {
				c.RecordSession(sid)
			}
			return true
		}); err != nil {
			t.Fatalf("seed chat %s: %v", chatID, err)
		}
	}
	// The run projection reads bounds state, so runs must not be nil.
	return &Runtime{chatStore: store, runs: &Runs{}}
}

// TestToResumable_ExcludesWorkflowSessions pins that _meta.kiro.workflow is the discriminator (93 of 399 sessions on
// 2.16.0); `createdReason` is always null.
func TestToResumable_ExcludesWorkflowSessions(t *testing.T) {
	t.Parallel()
	// Claimed on purpose: an agent run's step uses a chat-owned session, so the workflow marker must win.
	h := ownedBy(t, map[string][]string{
		"c1": {"sess_a"}, "c2": {"sess_b"}, "c3": {"sess_wf"},
	})
	got := toResumable(claimedSessionsOf(t, h), []kasSessionRow{
		row("sess_a", "A real conversation", "2026-08-02T10:00:00.000Z", false),
		row("sess_wf", "workflow step 3", "2026-08-02T11:00:00.000Z", true),
		row("sess_b", "Another conversation", "2026-08-02T12:00:00.000Z", false),
	})

	if len(got) != 2 {
		var ids []string
		for i := range got {
			ids = append(ids, got[i].SessionID)
		}
		t.Fatalf("got %d sessions %v, want 2 (the workflow step excluded)", len(got), ids)
	}
	for i := range got {
		if got[i].SessionID == "sess_wf" {
			t.Error("a workflow-step session reached the chat picker")
		}
	}
}

// TestToResumable_NewestFirst pins the order and the RFC3339 conversion; a lexical sort breaks across precisions and zones.
func TestToResumable_NewestFirst(t *testing.T) {
	t.Parallel()
	h := ownedBy(t, map[string][]string{"c1": {"old"}, "c2": {"new"}, "c3": {"mid"}})
	got := toResumable(claimedSessionsOf(t, h), []kasSessionRow{
		row("old", "older", "2026-08-01T10:00:00.000Z", false),
		row("new", "newer", "2026-08-02T10:00:00.000Z", false),
		row("mid", "middle", "2026-08-01T22:00:00.000Z", false),
	})

	want := []string{"new", "mid", "old"}
	for i := range want {
		if got[i].SessionID != want[i] {
			t.Errorf("position %d = %q, want %q (newest first)", i, got[i].SessionID, want[i])
		}
	}
	if got[0].UpdatedAt == 0 {
		t.Error("updated_at is 0: the RFC3339 timestamp was not parsed")
	}
}

// TestToResumable_OffersOneRowPerOwningChat keys the claim on the whole chain: RecordSession retires the old id
// into PriorACPSessionIDs, and a chat earns one row however many it held.
func TestToResumable_OffersOneRowPerOwningChat(t *testing.T) {
	t.Parallel()
	store := newTestChatStore(t)
	ctx := t.Context()
	if _, err := store.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "Owned"
		c.RecordSession("sess_retired")
		c.RecordSession("sess_current")
		return true
	}); err != nil {
		t.Fatalf("seed chat: %v", err)
	}

	h := &Runtime{chatStore: store, runs: &Runs{}}
	got := toResumable(claimedSessionsOf(t, h), []kasSessionRow{
		row("sess_current", "current", "2026-08-02T12:00:00.000Z", false),
		row("sess_retired", "retired", "2026-08-02T11:00:00.000Z", false),
		row("sess_orphan", "never seen by marotte", "2026-08-02T10:00:00.000Z", false),
	})

	byID := map[string]marotte.ResumableSession{}
	for i := range got {
		byID[got[i].SessionID] = got[i]
	}
	if len(got) != 1 {
		t.Fatalf("rows = %d, want 1 (one per chat; the orphan is not a tab conversation): %+v",
			len(got), got)
	}
	// The newest member survives.
	if byID["sess_current"].ChatID != "c1" {
		t.Errorf("current session chat_id = %q, want c1", byID["sess_current"].ChatID)
	}
	if _, present := byID["sess_retired"]; present {
		t.Error("the retired session earned its own row: one chat must offer one row")
	}
	if _, present := byID["sess_orphan"]; present {
		t.Error("a session no chat owns reached the picker")
	}
}

// An UpdatedAt tie breaks toward the later-created session, the chat's live member.
func TestToResumable_TiedRowsKeepTheLaterCreatedSession(t *testing.T) {
	t.Parallel()
	h := ownedBy(t, map[string][]string{"c1": {"sess_retired", "sess_live"}})
	got := toResumable(claimedSessionsOf(t, h), []kasSessionRow{
		// Listed and created first, so only creation separates them.
		rowCreated("sess_retired", "retired", "2026-08-02T12:00:00.000Z", "2026-08-02T09:00:00.000Z"),
		rowCreated("sess_live", "live", "2026-08-02T12:00:00.000Z", "2026-08-02T11:00:00.000Z"),
	})

	if len(got) != 1 {
		t.Fatalf("rows = %d, want 1 (one row per chat): %+v", len(got), got)
	}
	if got[0].SessionID != "sess_live" {
		t.Errorf("survivor of an UpdatedAt tie = %q (title %q), want sess_live (the later-created member)",
			got[0].SessionID, got[0].Title)
	}
}

// With only ids to separate them, the survivor must not depend on arrival order.
func TestToResumable_TieBreakIgnoresArrivalOrder(t *testing.T) {
	t.Parallel()
	h := ownedBy(t, map[string][]string{"c1": {"sess_a", "sess_b"}})
	a := row("sess_a", "listed first", "2026-08-02T12:00:00.000Z", false)
	b := row("sess_b", "listed second", "2026-08-02T12:00:00.000Z", false)

	forward := toResumable(claimedSessionsOf(t, h), []kasSessionRow{a, b})
	reversed := toResumable(claimedSessionsOf(t, h), []kasSessionRow{b, a})

	if len(forward) != 1 || len(reversed) != 1 {
		t.Fatalf("rows = %d listed a-then-b and %d listed b-then-a, want 1 each: %+v / %+v",
			len(forward), len(reversed), forward, reversed)
	}
	if forward[0].SessionID != "sess_b" {
		t.Errorf("survivor listed a-then-b = %q, want sess_b", forward[0].SessionID)
	}
	if reversed[0].SessionID != "sess_b" {
		t.Errorf("survivor listed b-then-a = %q, want sess_b (the survivor must not depend on the order KAS listed the pair)",
			reversed[0].SessionID)
	}
}

// Only ownership separates conversations: session/list carries no message count, and a session no chat owns can
// carry a title; unfiltered, an observer pass's session sorts to the top.
func TestToResumable_ExcludesEverySessionNoChatOwns(t *testing.T) {
	t.Parallel()
	h := ownedBy(t, map[string][]string{"c1": {"sess_real"}})
	got := toResumable(claimedSessionsOf(t, h), []kasSessionRow{
		// Newest, so it would sort first.
		row("sess_observer_live", "New Session", "2026-08-02T13:00:00.000Z", false),
		row("sess_real", "A real conversation", "2026-08-02T12:00:00.000Z", false),
		// An unowned session with a title of its own.
		row("sess_unowned_titled", "Review the change", "2026-08-02T11:00:00.000Z", false),
		row("sess_tui", "Started from the terminal", "2026-08-02T10:00:00.000Z", false),
	})

	if len(got) != 1 {
		var ids []string
		for i := range got {
			ids = append(ids, got[i].SessionID)
		}
		t.Fatalf("got %d sessions %v, want 1 (only the chat-owned one)", len(got), ids)
	}
	if got[0].SessionID != "sess_real" || got[0].ChatID != "c1" {
		t.Errorf("surviving row = %+v, want sess_real owned by c1", got[0])
	}
}

// TestToResumable_SanitizesAndBoundsTheDescription pins that this copy comes from KAS's session.json, which nothing upstream bounds or sanitizes.
func TestToResumable_SanitizesAndBoundsTheDescription(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		desc string
		want string
	}{
		{
			name: "a_bidi_override_becomes_a_space",
			desc: "Running \u202Ednuof-eman\u202C now",
			want: "Running  dnuof-eman  now",
		},
		{
			name: "a_control_character_and_a_newline_become_spaces",
			desc: "line one\nline\x07two",
			want: "line one line two",
		},
		{
			name: "an_over_long_description_is_marked_at_the_bound",
			desc: strings.Repeat("x", 700),
			want: strings.Repeat("x", maxSessionDescBytes-len("...")) + "...",
		},
		{
			name: "a_realistic_description_passes_through_byte_identical",
			desc: "Reviewing the retention purge and its teardown ordering.",
			want: "Reviewing the retention purge and its teardown ordering.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := ownedBy(t, map[string][]string{"c1": {"sess_a"}})
			r := row("sess_a", "A conversation", "2026-08-02T10:00:00.000Z", false)
			r.Meta.Kiro.Description = tc.desc

			got := toResumable(claimedSessionsOf(t, h), []kasSessionRow{r})

			if len(got) != 1 {
				t.Fatalf("got %d rows, want 1", len(got))
			}
			if got[0].Description != tc.want {
				t.Errorf("row description for %q =\n\t%q, want\n\t%q", tc.desc, got[0].Description, tc.want)
			}
		})
	}
}

// TestParseKASTime pins that a bad value sinks rather than floats to now.
func TestParseKASTime(t *testing.T) {
	t.Parallel()
	cases := map[string]int64{
		"2026-08-02T13:32:21.286Z": 1785677541286,
		"":                         0,
		"not a timestamp":          0,
		"2026-08-02":               0,
	}
	for in, want := range cases {
		if got := parseKASTime(in); got != want {
			t.Errorf("parseKASTime(%q) = %d, want %d", in, got, want)
		}
	}
}

// TestWorkflowRunAttribution attributes a run through the chain: the recorded parentSessionId may be retired.
func TestWorkflowRunAttribution(t *testing.T) {
	t.Parallel()
	store := newTestChatStore(t)
	ctx := t.Context()
	if _, err := store.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "Launcher"
		c.RecordSession("sess_launched_from") // retired below
		c.RecordSession("sess_now")
		return true
	}); err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	h := &Runtime{chatStore: store, runs: &Runs{}}
	claimed := claimedSessionsOf(t, h)

	if got := claimed["sess_launched_from"]; got != "c1" {
		t.Errorf("retired launching session resolved to %q, want c1", got)
	}
	if got := claimed["sess_now"]; got != "c1" {
		t.Errorf("current session resolved to %q, want c1", got)
	}
	if got := claimed["sess_unknown"]; got != "" {
		t.Errorf("unknown session resolved to %q, want empty", got)
	}
}

// TestStepSessionsAreNotRuns pins that 93 workflow rows spanned 6 runs (one loop gave 76), and a step's status is always idle.
func TestStepSessionsAreNotRuns(t *testing.T) {
	t.Parallel()
	h := ownedBy(t, map[string][]string{"c1": {"sess_chat"}})
	rows := make([]kasSessionRow, 0, 77)
	rows = append(rows, row("sess_chat", "A real conversation", "2026-08-01T03:00:00.000Z", false))
	// One run's loop, as measured.
	for i := range 76 {
		r := row("sess_step_"+string(rune('a'+i%26))+string(rune('a'+i/26)),
			"p24-step-parked · tick", "2026-08-01T03:37:00.000Z", true)
		rows = append(rows, r)
	}

	got := toResumable(claimedSessionsOf(t, h), rows)
	if len(got) != 1 {
		t.Fatalf("got %d entries, want 1: 76 step sessions leaked into the chat list", len(got))
	}
	if got[0].SessionID != "sess_chat" {
		t.Errorf("surviving entry is %q, want the chat", got[0].SessionID)
	}
}

func wfRun(id, name, status, parentSession, updated string) kasWorkflowRun {
	return kasWorkflowRun{
		WorkflowID:      id,
		Name:            name,
		Status:          status,
		ParentSessionID: parentSession,
		UpdatedAt:       updated,
	}
}

// A chat-launched run is listed: retry is legal only from failed and aborted, which kiro-cli's restore skips,
// so this row is its only door.
func TestToWorkflowRuns_ListsEveryRunAndAttributesTheChatLaunchedOnes(t *testing.T) {
	t.Parallel()
	h := ownedBy(t, map[string][]string{"c1": {"sess_retired", "sess_now"}})
	got := h.runs.toWire(claimedSessionsOf(t, h), []kasWorkflowRun{
		wfRun("wf_manual", "nightly", "completed", "", "2026-08-02T12:00:00.000Z"),
		wfRun("wf_agent", "goal", "completed", "sess_now", "2026-08-02T11:00:00.000Z"),
		// Launched from a session the chat since retired.
		wfRun("wf_agent_retired", "goal", "aborted", "sess_retired", "2026-08-02T10:00:00.000Z"),
		wfRun("wf_scheduled", "backup", "failed", "", "2026-08-02T09:00:00.000Z"),
	})

	var ids []string
	for i := range got {
		ids = append(ids, got[i].WorkflowID)
	}
	want := []string{"wf_manual", "wf_agent", "wf_agent_retired", "wf_scheduled"}
	if !slices.Equal(ids, want) {
		t.Fatalf("runs = %v, want %v (every run, newest first)", ids, want)
	}
	wantParents := map[string]string{
		"wf_manual":        "",
		"wf_agent":         "c1",
		"wf_agent_retired": "c1",
		"wf_scheduled":     "",
	}
	for i := range got {
		if want := wantParents[got[i].WorkflowID]; got[i].ParentChatID != want {
			t.Errorf("%s carries parent_chat_id %q, want %q", got[i].WorkflowID,
				got[i].ParentChatID, want)
		}
	}
}

// TestHandleSessionList_SaysWhichListFailed pins that a failed read and an empty workspace must differ, and each list
// stands independently.
func TestHandleSessionList_SaysWhichListFailed(t *testing.T) {
	cases := map[string]struct {
		arm          func(*fakeBridge)
		wantSessions marotte.ReadState
		wantRuns     marotte.ReadState
	}{
		"both reads land": {
			arm: func(br *fakeBridge) {
				br.callResults = map[string]json.RawMessage{
					marotte.MethodSessionList: json.RawMessage(`{"sessions":[]}`),
					methodKiroWorkflowList:    json.RawMessage(`{"runs":[]}`),
				}
			},
			wantSessions: marotte.ReadReady,
			wantRuns:     marotte.ReadReady,
		},
		"the session read fails": {
			arm: func(br *fakeBridge) {
				br.callResults = map[string]json.RawMessage{
					methodKiroWorkflowList: json.RawMessage(`{"runs":[]}`),
				}
				br.callErrs = map[string]error{marotte.MethodSessionList: errors.New("kas gone")}
			},
			wantSessions: marotte.ReadUnavailable,
			wantRuns:     marotte.ReadReady,
		},
		"the run read fails": {
			arm: func(br *fakeBridge) {
				br.callResults = map[string]json.RawMessage{
					marotte.MethodSessionList: json.RawMessage(`{"sessions":[]}`),
				}
				br.callErrs = map[string]error{methodKiroWorkflowList: errors.New("kas gone")}
			},
			wantSessions: marotte.ReadReady,
			wantRuns:     marotte.ReadUnavailable,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_ = captureLogs(t)
			h, _, br := newTestHub(t)
			tc.arm(br)

			req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
			rec := httptest.NewRecorder()
			h.handleSessionList(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: a picker is an affordance, so a failed read "+
					"must not break the view", rec.Code)
			}
			var got marotte.SessionListResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode reply %q: %v", rec.Body.String(), err)
			}
			if got.SessionsState != tc.wantSessions || got.RunsState != tc.wantRuns {
				t.Errorf("states = %q/%q, want %q/%q", got.SessionsState, got.RunsState,
					tc.wantSessions, tc.wantRuns)
			}
		})
	}
}

// stepHeavyKAS answers session/list as kiro-cli 3.3.0 did for a workspace holding 16,900 step sessions: the
// unfiltered answer, 17,150,712 bytes, is over the engine's 16 MiB frame cap, so the call fails as a dropped frame,
// and the answer with `_meta.kiro.filter.workflowSessions: "exclude"` carries rows.
func stepHeavyKAS(br *fakeBridge, rows json.RawMessage) {
	br.mu.Lock()
	defer br.mu.Unlock()
	br.onCallFails = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method != marotte.MethodSessionList {
			return nil, nil, false, nil
		}
		meta, _ := params["_meta"].(map[string]any)
		kiro, _ := meta["kiro"].(map[string]any)
		filter, _ := kiro["filter"].(map[string]any)
		if filter["workflowSessions"] != "exclude" {
			return nil, nil, false, &marotte.TransportError{Err: marotte.ErrFrameTooLarge}
		}
		return rows, nil, true, nil
	}
}

// TestHandleSessionList_ListsChatsInAStepHeavyWorkspace pins that History lists a workspace's chats however many
// workflow step sessions it holds.
func TestHandleSessionList_ListsChatsInAStepHeavyWorkspace(t *testing.T) {
	_ = captureLogs(t)
	h, cs, br := newTestHub(t)
	seedChain(t, cs, "c1", "sess_chat")
	stepHeavyKAS(br, json.RawMessage(`{"sessions":[
		{"sessionId":"sess_chat","title":"Fix the rail","updatedAt":"2026-11-14T22:00:00.000Z","_meta":{"kiro":{"status":"idle"}}}]}`))

	rec := httptest.NewRecorder()
	h.handleSessionList(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))

	var got marotte.SessionListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode reply %q: %v", rec.Body.String(), err)
	}
	if got.SessionsState != marotte.ReadReady {
		t.Fatalf("sessions_state = %q, want %q", got.SessionsState, marotte.ReadReady)
	}
	if len(got.Sessions) != 1 || got.Sessions[0].SessionID != "sess_chat" || got.Sessions[0].ChatID != "c1" {
		t.Errorf("sessions = %+v, want sess_chat owned by c1", got.Sessions)
	}
}

// TestHandleSessionList_ScansTheChatHeadersOnce pins one chat header scan per listing: the owners, the chat
// facts, the sessionless bots and the run parents all read the handler's one List.
func TestHandleSessionList_ScansTheChatHeadersOnce(t *testing.T) {
	for _, scale := range []int{1, 10} {
		t.Run(fmt.Sprintf("x%d", scale), func(t *testing.T) {
			h, cs := historySessions(t, scale)
			cs.Lists.Store(0)
			cs.OwnerScans.Store(0)

			rec := httptest.NewRecorder()
			h.handleSessionList(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", http.NoBody))

			var got marotte.SessionListResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode reply %q: %v", rec.Body.String(), err)
			}
			if got.SessionsState != marotte.ReadReady || got.RunsState != marotte.ReadReady {
				t.Fatalf("sessions_state = %q, runs_state = %q, want both %q", got.SessionsState, got.RunsState, marotte.ReadReady)
			}
			if scans := cs.Lists.Load() + cs.OwnerScans.Load(); scans != 1 {
				t.Errorf("one GET /api/sessions scanned the chat headers %d times (List %d, SessionOwners %d), want 1",
					scans, cs.Lists.Load(), cs.OwnerScans.Load())
			}
		})
	}
}

// TestHandleSessionList_NamesAnOversizeList pins that a chat list KAS answers past the frame cap is logged as a
// session list too large to read, not as a stopped turn.
func TestHandleSessionList_NamesAnOversizeList(t *testing.T) {
	logs := captureLogs(t)
	h, _, br := newTestHub(t)
	br.callErrs = map[string]error{marotte.MethodSessionList: &marotte.TransportError{Err: marotte.ErrFrameTooLarge}}

	rec := httptest.NewRecorder()
	h.handleSessionList(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))

	var warn struct {
		Error string `json:"error"`
	}
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, `"msg":"session list failed"`) {
			if err := json.Unmarshal([]byte(line), &warn); err != nil {
				t.Fatalf("decode log line %q: %v", line, err)
			}
		}
	}
	if !strings.Contains(warn.Error, "session list") || !strings.Contains(warn.Error, "frame cap") ||
		strings.Contains(warn.Error, "turn") {
		t.Errorf("session list WARN error = %q, want it to name a session list over the frame cap", warn.Error)
	}
}

// TestWithChatFacts_CopiesHeaderFacts pins that a History row states its chat's model, mode, turns and credits from
// the stored header, so a chat opened from History and closed again keeps its second line.
func TestWithChatFacts_CopiesHeaderFacts(t *testing.T) {
	t.Parallel()
	rows := []marotte.ResumableSession{
		{SessionID: "s1", ChatID: "c1"},
		{SessionID: "s2", ChatID: "c-gone"},
		{SessionID: "s3"},
	}
	headers := []marotte.ChatHeader{
		{ID: "c0", Model: "other", TurnCount: 9},
		{ID: "c1", Model: "model-b-5.5", CurrentModeID: "kiro_default", TurnCount: 2, Usage: marotte.Usage{Credits: 4.29}},
	}

	withChatFacts(rows, headers)

	want := marotte.ResumableSession{SessionID: "s1", ChatID: "c1", Model: "model-b-5.5", CurrentModeID: "kiro_default", TurnCount: 2, Credits: 4.29}
	if rows[0] != want {
		t.Errorf("owned row = %+v, want %+v", rows[0], want)
	}
	if rows[1].Model != "" || rows[1].TurnCount != 0 {
		t.Errorf("a row whose chat has no header gained facts: %+v", rows[1])
	}
	if rows[2].Model != "" {
		t.Errorf("an unclaimed row gained facts: %+v", rows[2])
	}
}

// TestWithChatFacts_LabelsABotsRow pins that History labels a closed Bot without its chat open: the row takes the
// fact from the owning chat's header, and a regular chat's row stays unlabelled.
func TestWithChatFacts_LabelsABotsRow(t *testing.T) {
	t.Parallel()
	rows := []marotte.ResumableSession{
		{SessionID: "s-bot", ChatID: "c-bot"},
		{SessionID: "s-plain", ChatID: "c-plain"},
		{SessionID: "s-free"},
	}
	headers := []marotte.ChatHeader{
		{ID: "c-plain", Model: "model-x"},
		{ID: "c-bot", Model: "model-x", Bot: &marotte.BotSummary{State: "closed"}},
	}

	withChatFacts(rows, headers)

	if !rows[0].Bot {
		t.Errorf("a Bot's row = %+v, want bot true", rows[0])
	}
	if rows[1].Bot {
		t.Errorf("a regular chat's row = %+v, want bot false", rows[1])
	}
	if rows[2].Bot {
		t.Errorf("an unclaimed row = %+v, want bot false", rows[2])
	}
}

// TestWithParentNames_NamesTheLaunchingChat pins that a run row carries its launching chat's stored name.
func TestWithParentNames_NamesTheLaunchingChat(t *testing.T) {
	t.Parallel()
	runs := []marotte.WorkflowRun{
		{WorkflowID: "w1", ParentChatID: "c1"},
		{WorkflowID: "w2"},
		{WorkflowID: "w3", ParentChatID: "c-gone"},
	}

	withParentNames(runs, []marotte.ChatHeader{{ID: "c1", Name: "Fix the rail"}, {ID: "c2", Name: "Other"}})

	if runs[0].ParentChatName != "Fix the rail" {
		t.Errorf("launched run = %q, want the chat's name", runs[0].ParentChatName)
	}
	if runs[1].ParentChatName != "" || runs[2].ParentChatName != "" {
		t.Errorf("a run with no launching header gained a name: %+v", runs[1:])
	}
}

// The reply is KAS's own row shape, step counts included, so a wrong json tag fails here.
func TestToWorkflowRuns_StatesWhereALiveRunStands(t *testing.T) {
	t.Parallel()
	raw := `{"runs":[
		{"workflowId":"wf_step","status":"running","updatedAt":"2026-08-02T12:00:00.000Z",
		 "stepsCompleted":1,"stepsTotal":4,"currentNodeId":"build","waitingOnWatch":false},
		{"workflowId":"wf_watch","status":"running","updatedAt":"2026-08-02T11:00:00.000Z",
		 "stepsCompleted":2,"stepsTotal":4,"currentNodeId":"ci","waitingOnWatch":true},
		{"workflowId":"wf_cap","status":"paused","updatedAt":"2026-08-02T10:00:00.000Z",
		 "pauseKind":"maxIterations","pauseNodeId":"review",
		 "stepsCompleted":6,"stepsTotal":9,"currentNodeId":"publish","waitingOnWatch":false},
		{"workflowId":"wf_done","status":"completed","updatedAt":"2026-08-02T09:00:00.000Z",
		 "currentNodeId":"publish"},
		{"workflowId":"wf_nowhere","status":"running","updatedAt":"2026-08-02T08:00:00.000Z"}
	]}`
	var list kasWorkflowRuns
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("decode list reply: %v", err)
	}
	h := ownedBy(t, map[string][]string{})
	got := h.runs.toWire(claimedSessionsOf(t, h), *list.Runs)
	want := map[string]*marotte.RunStanding{
		"wf_step":    {Node: "build", Kind: marotte.RunStandingStep},
		"wf_watch":   {Node: "ci", Kind: marotte.RunStandingWatch},
		"wf_cap":     {Node: "review", Kind: marotte.RunStandingPassLimit},
		"wf_done":    nil,
		"wf_nowhere": nil,
	}
	if len(got) != len(want) {
		t.Fatalf("toWire returned %d runs, want %d", len(got), len(want))
	}
	for i := range got {
		id := got[i].WorkflowID
		w, s := want[id], got[i].Standing
		if (w == nil) != (s == nil) || (w != nil && *w != *s) {
			t.Errorf("%s standing = %+v, want %+v", id, s, w)
		}
	}
}

func claimedSessionsOf(t *testing.T, h *Runtime) map[string]marotte.ChatID {
	t.Helper()
	headers, err := h.chatStore.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return claimedSessions(headers)
}

// TestKASSessionRow_DecodesTheRelationshipParent reads KAS's link record off a session/list row shaped as the 3.10.1
// listSessions builder writes it (internal/translate/testdata/kas/local_session.jsonl): a created session names its
// creator, any other session carries an empty object.
func TestKASSessionRow_DecodesTheRelationshipParent(t *testing.T) {
	t.Parallel()
	var list kasSessionList
	if err := json.Unmarshal([]byte(`{"sessions":[
		{"sessionId":"sess_child","title":"Run the build","_meta":{"kiro":{"status":"idle",
			"sessionRelationships":{"parent":"sess_creator"}}}},
		{"sessionId":"sess_creator","title":"Creator","_meta":{"kiro":{"status":"idle","sessionRelationships":{}}}}]}`),
		&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Sessions) != 2 {
		t.Fatalf("decoded %d rows, want 2", len(list.Sessions))
	}
	if got := list.Sessions[0].Meta.Kiro.SessionRelationships.Parent; got != "sess_creator" {
		t.Errorf("the created session's parent = %q, want sess_creator", got)
	}
	if got := list.Sessions[1].Meta.Kiro.SessionRelationships.Parent; got != "" {
		t.Errorf("the creator's parent = %q, want none", got)
	}
}
