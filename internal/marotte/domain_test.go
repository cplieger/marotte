package marotte

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestChatHeader_copies_metadata(t *testing.T) {
	c := &Chat{
		ID:              "c1",
		Name:            "Hello",
		Model:           "model-x",
		ACPSessionID:    "acp-1",
		CurrentModeID:   "plan",
		Usage:           Usage{ContextPct: new(50.0), ContextSize: 200000},
		CreatedAt:       100,
		UpdatedAt:       200,
		TurnCount:       2,
		LastTurnOutcome: TurnOutcomeCompleted,
		SecurityProfile: "read-only",
	}

	h := c.Header()

	if h.SecurityProfile != "read-only" {
		t.Errorf("SecurityProfile = %q, want read-only for the composer's profile pill", h.SecurityProfile)
	}

	if h.ID != "c1" || h.Name != "Hello" || h.Model != "model-x" {
		t.Errorf("header identity fields = %+v, want id=c1 name=Hello model=model-x", h)
	}
	if h.ACPSessionID != "acp-1" {
		t.Errorf("ACPSessionID = %q, want acp-1", h.ACPSessionID)
	}
	if h.CurrentModeID != "plan" {
		t.Errorf("CurrentModeID = %q, want plan", h.CurrentModeID)
	}
	if p := h.Usage.ContextPct; p == nil || *p != 50 || h.Usage.ContextSize != 200000 {
		t.Errorf("Usage = %+v, want {ContextPct:50 ContextSize:200000}", h.Usage)
	}
	if h.TurnCount != 2 || h.LastTurnOutcome != TurnOutcomeCompleted {
		t.Errorf("TurnCount/LastTurnOutcome = %d/%q, want 2/completed", h.TurnCount, h.LastTurnOutcome)
	}
	if h.CreatedAt != 100 || h.UpdatedAt != 200 {
		t.Errorf("timestamps: created=%d updated=%d, want 100/200", h.CreatedAt, h.UpdatedAt)
	}
}

func TestChatHeader_zero_value_chat_produces_empty_header(t *testing.T) {
	c := &Chat{ID: "c-empty"}

	h := c.Header()

	if h.ID != "c-empty" {
		t.Errorf("ID = %q, want c-empty", h.ID)
	}
	if h.Name != "" || h.Model != "" || h.ACPSessionID != "" || h.CurrentModeID != "" {
		t.Errorf("leaked non-zero strings: %+v", h)
	}
	if h.TurnCount != 0 || h.LastTurnOutcome != "" {
		t.Errorf("TurnCount/LastTurnOutcome = %d/%q, want 0/\"\" for zero-value Chat", h.TurnCount, h.LastTurnOutcome)
	}
	if h.Usage.ContextPct != nil || h.Usage.Credits != 0 ||
		h.Usage.LastTurnMs != 0 || len(h.Usage.MeteringItems) != 0 {
		t.Errorf("Usage = %+v, want zero-value Usage", h.Usage)
	}
	if h.CreatedAt != 0 || h.UpdatedAt != 0 {
		t.Errorf("zero-value timestamps: created=%d updated=%d, want 0/0", h.CreatedAt, h.UpdatedAt)
	}
}

func TestUsage_ContextPctIsOmittedUntilMeasured(t *testing.T) {
	unmeasured, err := json.Marshal(Usage{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"context_pct"`, `"has_real_data"`} {
		if strings.Contains(string(unmeasured), key) {
			t.Errorf("unmeasured Usage = %s, want no %s key", unmeasured, key)
		}
	}
	measured, err := json.Marshal(Usage{ContextPct: new(0.0)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(measured), `"context_pct":0`) {
		t.Errorf("Usage measured at 0 = %s, want \"context_pct\":0", measured)
	}
}

func TestChatHeader_copies_boolean_and_rewind_fields(t *testing.T) {
	c := &Chat{
		ID:             "rewind-1",
		Name:           "Rewind branch",
		SupervisedMode: true,
	}

	h := c.Header()

	if !h.SupervisedMode {
		t.Error("SupervisedMode not copied to header")
	}
}

func TestRPCError_Error_returns_message_verbatim(t *testing.T) {
	tests := []struct {
		name string
		err  *RPCError
		want string
	}{
		{"typical", &RPCError{Code: -32603, Message: "internal error"}, "internal error"},
		{"empty message", &RPCError{Code: -32000, Message: ""}, ""},
		{"zero code", &RPCError{Code: 0, Message: "ok but zero"}, "ok but zero"},
		{"whitespace message", &RPCError{Code: 1, Message: "  spaced  "}, "  spaced  "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.err.Error()
			if got != tt.want {
				t.Errorf("RPCError{Code:%d, Message:%q}.Error() = %q, want %q",
					tt.err.Code, tt.err.Message, got, tt.want)
			}
		})
	}
}

func TestRPCError_implements_error_interface(t *testing.T) {
	// The unwrap pattern bridge.Respond depends on.
	var err error = &RPCError{Code: -32601, Message: "method not found"}

	re, ok := errors.AsType[*RPCError](err)
	if !ok {
		t.Fatalf("errors.AsType failed to unwrap RPCError from error interface")
	}
	if re.Code != -32601 {
		t.Errorf("unwrapped Code = %d, want -32601", re.Code)
	}
	if re.Message != "method not found" {
		t.Errorf("unwrapped Message = %q, want %q", re.Message, "method not found")
	}
}

// --- The session chain: what retention is allowed to delete ---

// Every case is a way to LOSE a session id, and a lost id is a session directory the
// reaper deletes as an orphan, taking that period's transcript and pre-images with it.
func TestRecordSession(t *testing.T) {
	cases := []struct {
		name      string
		start     Chat
		record    string
		wantCur   string
		wantPrior []string
	}{
		{
			name:      "first session",
			record:    "sess_a",
			wantCur:   "sess_a",
			wantPrior: nil,
		},
		{
			name:      "detaching keeps the old id in the chain",
			start:     Chat{ACPSessionID: "sess_a"},
			record:    "",
			wantCur:   "",
			wantPrior: []string{"sess_a"},
		},
		{
			name:      "switching retires the old id",
			start:     Chat{ACPSessionID: "sess_a"},
			record:    "sess_b",
			wantCur:   "sess_b",
			wantPrior: []string{"sess_a"},
		},
		{
			name:      "re-attaching after a detach does not duplicate",
			start:     Chat{PriorACPSessionIDs: []string{"sess_a"}},
			record:    "sess_a",
			wantCur:   "sess_a",
			wantPrior: []string{},
		},
		{
			name:      "recording the current id is a no-op",
			start:     Chat{ACPSessionID: "sess_a", PriorACPSessionIDs: []string{"sess_0"}},
			record:    "sess_a",
			wantCur:   "sess_a",
			wantPrior: []string{"sess_0"},
		},
		{
			name:      "a third session keeps both predecessors, oldest first",
			start:     Chat{ACPSessionID: "sess_b", PriorACPSessionIDs: []string{"sess_a"}},
			record:    "sess_c",
			wantCur:   "sess_c",
			wantPrior: []string{"sess_a", "sess_b"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.start
			c.RecordSession(tc.record)
			if c.ACPSessionID != tc.wantCur {
				t.Errorf("ACPSessionID = %q, want %q", c.ACPSessionID, tc.wantCur)
			}
			if !slices.Equal(c.PriorACPSessionIDs, tc.wantPrior) {
				t.Errorf("PriorACPSessionIDs = %v, want %v", c.PriorACPSessionIDs, tc.wantPrior)
			}
		})
	}
}

// A return moves the chat back onto an id of its own chain and nowhere else, and the figure still counts each
// session's spend once: s1 spent 10 before the chat left it, s2 spent 5, and s1's load replays its 10.
func TestReturnToSession(t *testing.T) {
	spent := func() Chat {
		var c Chat
		c.RecordSession("s1")
		c.SetSessionCredits("s1", 10, false)
		c.RecordSession("s2")
		c.SetSessionCredits("s2", 5, false)
		return c
	}
	cases := []struct {
		name      string
		start     Chat
		to        string
		wantLeft  string
		wantCur   string
		wantPrior []string
	}{
		{
			name: "a prior session becomes current", start: spent(), to: "s1",
			wantLeft: "s2", wantCur: "s1", wantPrior: []string{"s2"},
		},
		{
			name: "an id outside the chain is a no-op", start: spent(), to: "s9",
			wantCur: "s2", wantPrior: []string{"s1"},
		},
		{
			name: "the current id is a no-op", start: spent(), to: "s2",
			wantCur: "s2", wantPrior: []string{"s1"},
		},
		{
			name: "an empty id is a no-op", start: spent(), to: "",
			wantCur: "s2", wantPrior: []string{"s1"},
		},
		{
			name: "a detached chat returns and leaves nothing", start: Chat{PriorACPSessionIDs: []string{"s1", "s2"}},
			to: "s1", wantCur: "s1", wantPrior: []string{"s2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.start
			before := c.Usage.Credits
			left := c.ReturnToSession(tc.to)
			if left != tc.wantLeft {
				t.Errorf("left = %q, want %q", left, tc.wantLeft)
			}
			if c.ACPSessionID != tc.wantCur {
				t.Errorf("ACPSessionID = %q, want %q", c.ACPSessionID, tc.wantCur)
			}
			if !slices.Equal(c.PriorACPSessionIDs, tc.wantPrior) {
				t.Errorf("PriorACPSessionIDs = %v, want %v", c.PriorACPSessionIDs, tc.wantPrior)
			}
			if left == "" && c.Usage.Credits != before {
				t.Errorf("a no-op moved Usage.Credits from %v to %v", before, c.Usage.Credits)
			}
		})
	}

	// The load replays s1's total before or after the return is recorded, depending on when KAS sends it.
	orders := map[string]func(c *Chat){
		"the replay lands before the return": func(c *Chat) {
			c.SetSessionCredits("s1", 10, true)
			c.ReturnToSession("s1")
		},
		"the replay lands after the return": func(c *Chat) {
			c.ReturnToSession("s1")
			c.SetSessionCredits("s1", 10, true)
		},
	}
	for name, returnTo := range orders {
		t.Run(name+", s1's total counts once", func(t *testing.T) {
			c := spent()
			returnTo(&c)
			if c.Usage.Credits != 15 {
				t.Errorf("after the return Usage.Credits = %v, want s1's 10 plus s2's 5", c.Usage.Credits)
			}
			c.SetSessionCredits("s1", 12, false)
			if c.Usage.Credits != 17 {
				t.Errorf("after 2 more on s1 Usage.Credits = %v, want 17", c.Usage.Credits)
			}
		})
	}
}

// A session kiro-cli lost stays in the chain, so the transcript reads and the run sweep still see it, but no return
// names it.
func TestLoseSession(t *testing.T) {
	c := Chat{ACPSessionID: "s3", PriorACPSessionIDs: []string{"s1", "s2"}}
	c.LoseSession("s1")
	c.LoseSession("s9")
	c.LoseSession("s1")
	if !slices.Equal(c.PriorACPSessionIDs, []string{"s1", "s2"}) {
		t.Errorf("PriorACPSessionIDs = %v, want the chain kept whole", c.PriorACPSessionIDs)
	}
	if got := c.ReturnableSessionIDs(); !slices.Equal(got, []string{"s2"}) {
		t.Errorf("ReturnableSessionIDs = %v, want [s2]", got)
	}
	if left := c.ReturnToSession("s1"); left != "" || c.ACPSessionID != "s3" {
		t.Errorf("ReturnToSession(lost s1) left %q and the chat runs %q, want a no-op on s3", left, c.ACPSessionID)
	}
}

// Copy-on-return on BOTH branches: a caller mutating the chain it was handed must not
// rewrite the chat's retention set.
func TestSessionChain_ReturnsACopy(t *testing.T) {
	// Spare capacity is part of the fixture: an aliasing chain writes through on
	// append as well as on assignment, and the append half is invisible without it.
	freshPrior := func() []string { return append(make([]string, 0, 8), "sess_a", "sess_b") }
	wantPrior := []string{"sess_a", "sess_b"}

	cases := []struct {
		name      string
		current   string
		wantChain []string
	}{
		{
			name:      "attached to a session",
			current:   "sess_c",
			wantChain: []string{"sess_a", "sess_b", "sess_c"},
		},
		{
			name:      "detached from its session",
			current:   "",
			wantChain: []string{"sess_a", "sess_b"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("Chat", func(t *testing.T) {
				c := Chat{ACPSessionID: tc.current, PriorACPSessionIDs: freshPrior()}
				chain := c.SessionChain()
				// Fatal: the mutation below indexes chain, so a short one would make
				// every later assertion pass for the wrong reason.
				if !slices.Equal(chain, tc.wantChain) {
					t.Fatalf("Chat.SessionChain() = %v, want %v", chain, tc.wantChain)
				}
				chain[0] = "hijacked"
				chain = append(chain, "appended")
				if !slices.Equal(c.PriorACPSessionIDs, wantPrior) {
					t.Errorf("mutating the chain rewrote Chat.PriorACPSessionIDs to %v, want %v",
						c.PriorACPSessionIDs, wantPrior)
				}
				if c.ACPSessionID != tc.current {
					t.Errorf("mutating the chain rewrote Chat.ACPSessionID to %q, want %q",
						c.ACPSessionID, tc.current)
				}
				if chain[len(chain)-1] != "appended" {
					t.Errorf("chain = %v after the mutation, want it to end in appended", chain)
				}
			})
			t.Run("ChatHeader", func(t *testing.T) {
				h := ChatHeader{ACPSessionID: tc.current, PriorACPSessionIDs: freshPrior()}
				chain := h.SessionChain()
				if !slices.Equal(chain, tc.wantChain) {
					t.Fatalf("ChatHeader.SessionChain() = %v, want %v", chain, tc.wantChain)
				}
				chain[0] = "hijacked"
				chain = append(chain, "appended")
				if !slices.Equal(h.PriorACPSessionIDs, wantPrior) {
					t.Errorf("mutating the chain rewrote ChatHeader.PriorACPSessionIDs to %v, want %v",
						h.PriorACPSessionIDs, wantPrior)
				}
				if h.ACPSessionID != tc.current {
					t.Errorf("mutating the chain rewrote ChatHeader.ACPSessionID to %q, want %q",
						h.ACPSessionID, tc.current)
				}
				if chain[len(chain)-1] != "appended" {
					t.Errorf("chain = %v after the mutation, want it to end in appended", chain)
				}
			})
		})
	}
}

// The chain is the full keep-set, and Chat must agree with ChatHeader: the sweep reads
// headers while the delete path reads chats, so a disagreement reaps what the other keeps.
func TestSessionChain(t *testing.T) {
	cases := []struct {
		name string
		chat Chat
		want []string
	}{
		{name: "no sessions", chat: Chat{}, want: nil},
		{name: "current only", chat: Chat{ACPSessionID: "sess_a"}, want: []string{"sess_a"}},
		{
			name: "detached chat still claims its past",
			chat: Chat{PriorACPSessionIDs: []string{"sess_a"}},
			want: []string{"sess_a"},
		},
		{
			name: "current last",
			chat: Chat{ACPSessionID: "sess_c", PriorACPSessionIDs: []string{"sess_a", "sess_b"}},
			want: []string{"sess_a", "sess_b", "sess_c"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.chat.SessionChain(); !slices.Equal(got, tc.want) {
				t.Errorf("Chat.SessionChain() = %v, want %v", got, tc.want)
			}
			h := tc.chat.Header()
			if got := h.SessionChain(); !slices.Equal(got, tc.want) {
				t.Errorf("ChatHeader.SessionChain() = %v, want %v (Header dropped the chain)", got, tc.want)
			}
		})
	}
}

// TestChatHeader_LastTurnOutcome pins that the header carries the STORED outcome:
// the closer writes it beside turn_count in the same header rewrite, and Header()
// copies rather than derives, because the record holds no transcript to derive from.
func TestChatHeader_LastTurnOutcome(t *testing.T) {
	cases := []struct {
		name string
		want TurnOutcome
	}{
		{name: "a chat with no closed turn has no outcome", want: ""},
		{name: "the ordinary successful turn", want: TurnOutcomeCompleted},
		{name: "a failed turn", want: TurnOutcomeFailed},
		{name: "an empty turn", want: TurnOutcomeEmpty},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Chat{ID: "c1", LastTurnOutcome: tc.want}
			if got := c.Header().LastTurnOutcome; got != tc.want {
				t.Errorf("Chat.Header().LastTurnOutcome = %q, want %q", got, tc.want)
			}
		})
	}
}

// Every outcome the finalize path can produce is carried through the header
// unchanged, and none of them is `running`: only the client can know a turn is in
// flight, so the no-persisted-running guarantee lives in the finalize path and is
// asked of that path.
func TestChatHeader_LastTurnOutcomeReportsWhatWasPersisted(t *testing.T) {
	stops := []StopReason{
		StopReasonEndTurn, StopReasonCancelled, StopReasonInterrupted,
		StopReasonRefusal, StopReasonUnknown, StopReasonError,
		StopReasonContentFiltered, StopReasonMaxTokens, StopReasonMaxTurnRequests,
		StopReasonUnterminated,
		"", "a reason nobody has shipped yet",
	}
	for _, stop := range stops {
		outcome := ConcludeStopReason(stop).Outcome
		if outcome == TurnOutcomeRunning {
			t.Errorf("ConcludeStopReason(%q) = %q; a finalize must never persist a live-turn outcome", stop, outcome)
			continue
		}
		got := (&Chat{LastTurnOutcome: outcome}).Header().LastTurnOutcome
		if got != outcome {
			t.Errorf("LastTurnOutcome for %q (from stop %q) = %q, want it carried through", outcome, stop, got)
		}
	}
}
