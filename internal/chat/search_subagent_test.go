package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// seedCardChat writes a chat whose one turn holds the run_subagent_session card that names session, on the call
// (byResult false) or, as the move update does, on its result only. It answers the card's turn.
func seedCardChat(t *testing.T, s *Store, id marotte.ChatID, session string, byResult bool) string {
	t.Helper()
	opened, err := s.OpenTurn(t.Context(), id, &TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: "m-" + string(id), Text: "start a helper"},
	}, func(c *marotte.Chat) { c.Name = "parent " + string(id) })
	if err != nil {
		t.Fatalf("OpenTurn(%s): %v", id, err)
	}
	call := marotte.EntryToolCall{ID: "call-sub", Title: "run_subagent_session", Kind: marotte.ToolKind("other"), Status: marotte.ToolStatus("pending")}
	res := marotte.EntryToolResult{Status: marotte.ToolStatus("completed")}
	if byResult {
		res.AgentSubtaskID = session
	} else {
		call.AgentSubtaskID = session
	}
	for _, e := range []*marotte.Entry{
		entryOf(opened.Turn, "", call.ID, marotte.EntryKindToolCall, call),
		entryOf(opened.Turn, "", marotte.ToolResultID(call.ID), marotte.EntryKindToolResult, res),
	} {
		if err := s.Append(t.Context(), id, e); err != nil {
			t.Fatalf("Append(%s): %v", e.Kind, err)
		}
	}
	closeTurn(t, s, id, opened.Turn, marotte.TurnOutcomeCompleted)
	return opened.Turn
}

func assertChildHit(t *testing.T, h *Hit, cardTurn, session, word string) {
	t.Helper()
	if h == nil {
		t.Fatalf("no hit for %q", word)
	}
	if h.TurnID != cardTurn || h.EntryID != "call-sub" || h.Kind != itemTool {
		t.Errorf("hit anchors at %s/%s (%s), want the card %s/call-sub (tool)", h.TurnID, h.EntryID, h.Kind, cardTurn)
	}
	if h.Subagent == nil || h.Subagent.Session != session || h.Subagent.Kind != itemMessage || h.Subagent.TurnID == "" {
		t.Errorf("hit.Subagent = %+v, want the message in %s's log", h.Subagent, session)
	}
	if !strings.Contains(h.Excerpt, word) {
		t.Errorf("excerpt = %q, want the child's words holding %q", h.Excerpt, word)
	}
}

// A sub-agent's words are found by Search conversations, anchored at the parent's card, on the read that builds the
// chat's filter and on the next one the filter answers.
func TestSearchAll_FindsChildText(t *testing.T) {
	s, _ := newTestStore(t)
	cardTurn := seedCardChat(t, s, "c-parent", "sess_child", false)
	recordChild(t, s, "c-parent", "sess_child", marotte.BackgroundJobRunning)
	writeChildTurn(t, s, "c-parent", "sess_child", "the zanzibar ledger balances")
	seedChatEntries(t, s, "c-other", "Other", "nothing to see")

	for pass := range 2 {
		got := s.searchAll(t.Context(), "zanzibar")
		if len(got.Matches) != 1 || got.Matches[0].ID != "c-parent" {
			t.Fatalf("pass %d: searchAll(zanzibar) = %+v, want the parent chat", pass, got.Matches)
		}
		assertChildHit(t, got.Matches[0].Best, cardTurn, "sess_child", "zanzibar")
	}
}

// A child's append after the filter was built reaches the next search: the append drops the filter.
func TestSearchAll_FindsChildTextWrittenAfterTheFilter(t *testing.T) {
	s, _ := newTestStore(t)
	seedCardChat(t, s, "c-parent", "sess_child", false)
	recordChild(t, s, "c-parent", "sess_child", marotte.BackgroundJobRunning)
	if got := s.searchAll(t.Context(), "quokka"); len(got.Matches) != 0 {
		t.Fatalf("searchAll(quokka) before the child wrote = %+v, want none", got.Matches)
	}
	if _, ok := s.index.lookup("c-parent"); !ok {
		t.Fatal("the first search built no filter; the test needs one")
	}
	writeChildTurn(t, s, "c-parent", "sess_child", "a quokka in the logs")

	if got := s.searchAll(t.Context(), "quokka"); len(got.Matches) != 1 {
		t.Errorf("searchAll(quokka) after the child wrote = %+v, want the parent chat", got.Matches)
	}
}

// Find in chat finds a child's words at the card naming it, whether the call or only its result names the session.
func TestSearch_FindsChildTextAtItsCard(t *testing.T) {
	for _, byResult := range []bool{false, true} {
		s, _ := newTestStore(t)
		cardTurn := seedCardChat(t, s, "c-parent", "sess_child", byResult)
		recordChild(t, s, "c-parent", "sess_child", marotte.BackgroundJobCompleted)
		writeChildTurn(t, s, "c-parent", "sess_child", "the zanzibar ledger balances")

		got := searchVia(t, s, "c-parent", "?q=zanzibar")
		if len(got.Matches) != 1 {
			t.Fatalf("byResult=%v: search(zanzibar) = %+v, want one hit", byResult, got.Matches)
		}
		assertChildHit(t, &got.Matches[0], cardTurn, "sess_child", "zanzibar")
	}
}

// A working child's card names it on no sealed entry yet (the move update names it on the open call only): its
// record's card anchors its words.
func TestSearch_FindsAWorkingChildAtTheCardItsRecordNames(t *testing.T) {
	s, _ := newTestStore(t)
	cardTurn := seedCardChat(t, s, "c-parent", "", false)
	if _, err := s.RecordSubagent(t.Context(), "c-parent", &SubagentChild{Session: "sess_child", Card: "call-sub", State: marotte.BackgroundJobRunning}); err != nil {
		t.Fatal(err)
	}
	writeChildTurn(t, s, "c-parent", "sess_child", "the zanzibar ledger balances")

	got := searchVia(t, s, "c-parent", "?q=zanzibar")
	if len(got.Matches) != 1 {
		t.Fatalf("search(zanzibar) = %+v, want one hit", got.Matches)
	}
	assertChildHit(t, &got.Matches[0], cardTurn, "sess_child", "zanzibar")
	if all := s.searchAll(t.Context(), "zanzibar"); len(all.Matches) != 1 {
		t.Errorf("searchAll(zanzibar) = %+v, want the parent chat", all.Matches)
	}
}

// A child no card names has nowhere to land in the transcript: its words are no hit.
func TestSearch_AChildNoCardNamesIsNoHit(t *testing.T) {
	s, _ := newTestStore(t)
	seedCardChat(t, s, "c-parent", "sess_other", false)
	recordChild(t, s, "c-parent", "sess_child", marotte.BackgroundJobCompleted)
	writeChildTurn(t, s, "c-parent", "sess_child", "the zanzibar ledger balances")

	if got := searchVia(t, s, "c-parent", "?q=zanzibar"); len(got.Matches) != 0 {
		t.Errorf("search(zanzibar) = %+v, want none", got.Matches)
	}
}

// A child's turns are its own: a word in the parent's turn and one in the child's are no spread hit together, though
// the child's hits anchor at the parent's turn.
func TestSearch_AChildsWordsDoNotSpreadIntoTheParentsTurn(t *testing.T) {
	s, _ := newTestStore(t)
	seedCardChat(t, s, "c-parent", "sess_child", false)
	recordChild(t, s, "c-parent", "sess_child", marotte.BackgroundJobCompleted)
	writeChildTurn(t, s, "c-parent", "sess_child", "zanzibar")

	if got := searchVia(t, s, "c-parent", "?q=helper+zanzibar"); len(got.Matches) != 0 {
		t.Errorf("search(helper zanzibar) = %+v, want none", got.Matches)
	}
}

func childRead(session, agent string, entries []marotte.Entry) subagentRead {
	drawn := make(map[string]struct{})
	for i := range entries {
		drawn[entries[i].Turn] = struct{}{}
	}
	return subagentRead{child: SubagentChild{Session: session, Agent: agent, Description: "check the ledger"}, entries: entries, drawn: drawn}
}

// The export renders each child's log right after the turn holding its card (named by the card's entries or by the
// child's record), its turns one heading down, and a child no card names at the end.
func TestExportMarkdown_IncludesChildLogs(t *testing.T) {
	parent, _ := chatOf(
		openTurn("t-1", 1, prompt("m-1", "start a helper")).
			tool(marotte.EntryToolCall{ID: "call-sub", Title: "run_subagent_session", AgentSubtaskID: "sess_a"}, nil).
			close(marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted}),
		openTurn("t-2", 2, prompt("m-2", "and now the next")).
			tool(marotte.EntryToolCall{ID: "call-next", Title: "run_subagent_session"}, nil).
			close(marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted}),
	)
	childA, _ := chatOf(openTurn("ca-1", 1, prompt("ma-1", "count the coins")).text("ca-say", "placed child words"))
	childB, _ := chatOf(openTurn("cb-1", 1, prompt("mb-1", "orphan task")).text("cb-say", "orphan child words"))

	childC, _ := chatOf(openTurn("cc-1", 1, prompt("mc-1", "still working")).text("cc-say", "working child words"))
	working := childRead("sess_c", "runner", childC)
	working.child.Card = "call-next"

	md := renderChatMarkdown(&marotte.Chat{ID: "c1", Name: "Parent"}, parent,
		childRead("sess_b", "orphan", childB), childRead("sess_a", "worker", childA), working)

	order := []string{
		"## Turn 1", "## Sub-agent: worker", "`sess_a`", "check the ledger", "### Turn 1", "placed child words",
		"## Turn 2", "## Sub-agent: runner", "working child words", "## Sub-agent: orphan", "orphan child words",
	}
	at := 0
	for _, want := range order {
		i := strings.Index(md[at:], want)
		if i < 0 {
			t.Fatalf("export lacks %q after offset %d, in order %q:\n%s", want, at, order, md)
		}
		at += i + len(want)
	}
}

// Both export formats read the child logs from the store.
func TestHandleExport_CarriesChildLogs(t *testing.T) {
	s, _ := newTestStore(t)
	seedCardChat(t, s, "c1", "sess_child", false)
	recordChild(t, s, "c1", "sess_child", marotte.BackgroundJobCompleted)
	writeChildTurn(t, s, "c1", "sess_child", "the zanzibar ledger balances")

	for _, format := range []string{"md", "json"} {
		req := httptest.NewRequest(http.MethodGet, "/api/chats/c1/export?format="+format, nil)
		rec := httptest.NewRecorder()
		newRouter(s).handleOne(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: code = %d, body = %s", format, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "zanzibar") {
			t.Errorf("%s export lacks the child's words:\n%s", format, rec.Body.String())
		}
		if format != "json" {
			continue
		}
		var body struct {
			Subagents []struct {
				Session string          `json:"session"`
				Agent   string          `json:"agent"`
				Entries []marotte.Entry `json:"entries"`
			} `json:"subagents"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode json export: %v", err)
		}
		if len(body.Subagents) != 1 || body.Subagents[0].Session != "sess_child" || body.Subagents[0].Agent != "worker" || len(body.Subagents[0].Entries) == 0 {
			t.Errorf("json export subagents = %+v, want sess_child's record and log", body.Subagents)
		}
	}
}
