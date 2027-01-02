package translate

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// pendingCaptureDeps augments baseDeps with a PendingPermsAdd capture so
// the reconnect-replay registration is observable. It answers the event under
// ask id capturedAskBase+n for the nth add, as the tracker mints its own.
type pendingCaptureDeps struct {
	*baseDeps
	pendingAdds    []int64
	pendingKASIDs  []string
	pendingOrigins []AskOrigin
}

const capturedAskBase = 9000

func (d *pendingCaptureDeps) PendingPermsAdd(_ context.Context, id int64, kasAskID string, evt marotte.ServerEvent, origin AskOrigin) (marotte.ServerEvent, bool) {
	d.pendingAdds = append(d.pendingAdds, id)
	d.pendingKASIDs = append(d.pendingKASIDs, kasAskID)
	d.pendingOrigins = append(d.pendingOrigins, origin)
	askID := int64(capturedAskBase + len(d.pendingAdds))
	switch p := evt.Payload.(type) {
	case marotte.PermissionNeededPayload:
		p.RequestID = askID
		evt.Payload = p
	case marotte.ElicitationNeededPayload:
		p.RequestID = askID
		evt.Payload = p
	case marotte.UserInputNeededPayload:
		p.RequestID = askID
		evt.Payload = p
	}
	return evt, true
}

func userInputMsg(t *testing.T, id *int64, params map[string]any) *marotte.RPCResponse {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return &marotte.RPCResponse{ID: id, Params: raw, Method: marotte.MethodKiroUserInput}
}

func TestHandleUserInput(t *testing.T) {
	reqID := int64(7)

	t.Run("question with options broadcasts payload and registers pending", func(t *testing.T) {
		base, events := newEventCaptureDeps()
		deps := &pendingCaptureDeps{baseDeps: base}
		tr := New(rolesOf(deps))
		tr.HandleUserInput(t.Context(), "c1", nopOrigin{}, userInputMsg(t, &reqID, map[string]any{
			"sessionId":  "sess_1",
			"toolCallId": "tc-9",
			"question":   "Which approach?",
			"options": []map[string]any{
				{"title": "Fast", "description": "Quick and dirty", "recommended": true, "recommendationReason": "It fits the deadline." + rlo},
				{
					"title":           "Thorough",
					"subOptionsLabel": "Include:",
					"subOptions":      []map[string]any{{"title": "Tests"}, {"title": "Docs", "description": "README too"}},
				},
			},
		}))

		var got *marotte.UserInputNeededPayload
		for _, e := range *events {
			if e.Type == marotte.EventUserInputNeeded {
				p := e.Payload.(marotte.UserInputNeededPayload)
				got = &p
			}
		}
		if got == nil {
			t.Fatal("no user_input_needed event broadcast")
		}
		// The broadcast is the registered event, under the id the registry answered.
		if got.RequestID != capturedAskBase+1 || got.Question != "Which approach?" || got.ToolCallID != "tc-9" {
			t.Errorf("payload envelope wrong: %+v", got)
		}
		if len(got.Options) != 2 {
			t.Fatalf("options: %+v", got.Options)
		}
		if !got.Options[0].Recommended || got.Options[0].Description != "Quick and dirty" {
			t.Errorf("option 0 mapping: %+v", got.Options[0])
		}
		if want := displayText("It fits the deadline." + rlo); got.Options[0].RecommendationReason != want {
			t.Errorf("recommendation reason = %q, want %q", got.Options[0].RecommendationReason, want)
		}
		o1 := got.Options[1]
		if o1.SubOptionsLabel != "Include:" || len(o1.SubOptions) != 2 || o1.SubOptions[1].Description != "README too" {
			t.Errorf("sub-options mapping: %+v", o1)
		}
		if len(deps.pendingAdds) != 1 || deps.pendingAdds[0] != reqID {
			t.Errorf("pending replay registration: %v", deps.pendingAdds)
		}
	})

	t.Run("free-form question keeps an empty options list", func(t *testing.T) {
		base, events := newEventCaptureDeps()
		deps := &pendingCaptureDeps{baseDeps: base}
		tr := New(rolesOf(deps))
		tr.HandleUserInput(t.Context(), "c1", nopOrigin{}, userInputMsg(t, &reqID, map[string]any{
			"sessionId": "sess_1",
			"question":  "Describe the goal",
		}))
		for _, e := range *events {
			if e.Type == marotte.EventUserInputNeeded {
				if p := e.Payload.(marotte.UserInputNeededPayload); len(p.Options) != 0 {
					t.Errorf("expected free-form (no options), got %+v", p.Options)
				}
				return
			}
		}
		t.Fatal("no user_input_needed event broadcast")
	})

	t.Run("request without id is dropped", func(t *testing.T) {
		base, events := newEventCaptureDeps()
		deps := &pendingCaptureDeps{baseDeps: base}
		tr := New(rolesOf(deps))
		tr.HandleUserInput(t.Context(), "c1", nopOrigin{}, userInputMsg(t, nil, map[string]any{
			"question": "unanswerable",
		}))
		if len(*events) != 0 || len(deps.pendingAdds) != 0 {
			t.Errorf("un-answerable request must be dropped: events=%d pending=%v", len(*events), deps.pendingAdds)
		}
	})
}

// A step's question names its run and node through its requester, so it is attributed with the
// step registry cold, and the tracker files it under KAS's askId.
func TestHandleUserInput_AttributesAStepQuestionByItsRequester(t *testing.T) {
	base, events := newEventCaptureDeps()
	deps := &pendingCaptureDeps{baseDeps: base}
	reqID := int64(7)
	New(rolesOf(deps)).HandleUserInput(t.Context(), "c1", nopOrigin{}, userInputMsg(t, &reqID, map[string]any{
		"sessionId":  "sess_step",
		"toolCallId": "tc-9",
		"question":   "Which approach?",
		"_meta": map[string]any{"kiro": map[string]any{
			"askId": "pr-9", "askKind": "question",
			"requester": map[string]any{
				"sessionId": "sess_step",
				"workflow":  map[string]any{"workflowId": "wf_1", "nodeId": "n1", "nodePath": []string{"seq", "n1"}},
			},
		}},
	}))
	var got *marotte.UserInputNeededPayload
	for _, e := range *events {
		if e.Type == marotte.EventUserInputNeeded {
			p := e.Payload.(marotte.UserInputNeededPayload)
			got = &p
		}
	}
	if got == nil {
		t.Fatal("no user_input_needed event broadcast")
	}
	if got.RunID != "wf_1" || got.NodeID != "n1" {
		t.Errorf("RunID/NodeID = %q/%q, want wf_1/n1 from the requester", got.RunID, got.NodeID)
	}
	if !slices.Equal(deps.pendingKASIDs, []string{"pr-9"}) {
		t.Errorf("filed under KAS ask ids %v, want [pr-9]", deps.pendingKASIDs)
	}
}

// The three ways forwarding agent-composed options unchecked goes wrong, each silently.
func TestSanitizeUserInputOptions(t *testing.T) {
	t.Run("drops an empty title, because the title IS the answer", func(t *testing.T) {
		// The reply carries the title, so an empty one sends "" to the agent.
		got := sanitizeUserInputOptions([]wireUserInputOption{
			{Title: "Keep"}, {Title: "   "}, {Title: ""}, {Title: "Discard"},
		})
		if len(got) != 2 || got[0].Title != "Keep" || got[1].Title != "Discard" {
			t.Errorf("got %+v, want just Keep and Discard", got)
		}
	})

	t.Run("drops a duplicate title, which is ambiguous by construction", func(t *testing.T) {
		got := sanitizeUserInputOptions([]wireUserInputOption{
			{Title: "Retry"}, {Title: "Retry"}, {Title: "Cancel"},
		})
		if len(got) != 2 {
			t.Errorf("got %d options, want 2 (the second Retry is unanswerable)", len(got))
		}
	})

	t.Run("trims, so a padded title is not mistaken for a distinct one", func(t *testing.T) {
		got := sanitizeUserInputOptions([]wireUserInputOption{
			{Title: " Retry "}, {Title: "Retry"},
		})
		if len(got) != 1 || got[0].Title != "Retry" {
			t.Errorf("got %+v, want one trimmed Retry", got)
		}
	})

	t.Run("bounds the list so it cannot push the composer off screen", func(t *testing.T) {
		in := make([]wireUserInputOption, maxUserInputOptions+10)
		for i := range in {
			in[i].Title = "opt-" + strconv.Itoa(i)
		}
		if got := sanitizeUserInputOptions(in); len(got) != maxUserInputOptions {
			t.Errorf("got %d options, want the cap %d", len(got), maxUserInputOptions)
		}
	})

	t.Run("applies the same three rules to sub-options", func(t *testing.T) {
		in := []wireUserInputOption{{
			Title: "Pick",
			SubOptions: []wireUserInputSubOption{
				{Title: "a"}, {Title: ""}, {Title: "a"}, {Title: "b"},
			},
		}}
		got := sanitizeUserInputOptions(in)
		if len(got) != 1 || len(got[0].SubOptions) != 2 {
			t.Fatalf("got %+v, want one option with two usable sub-options", got)
		}
	})

	t.Run("keeps a legitimate question whole", func(t *testing.T) {
		in := []wireUserInputOption{
			{Title: "Yes", Description: "do it", Recommended: true},
			{Title: "No", Description: "stop"},
		}
		got := sanitizeUserInputOptions(in)
		if len(got) != 2 || !got[0].Recommended || got[0].Description != "do it" {
			t.Errorf("got %+v, want both options with their metadata intact", got)
		}
	})

	// Empty, not nil: the caller treats empty options as free-form.
	t.Run("returns empty, not nil, when nothing survives", func(t *testing.T) {
		got := sanitizeUserInputOptions([]wireUserInputOption{{Title: ""}})
		if got == nil || len(got) != 0 {
			t.Errorf("got %#v, want an empty non-nil slice", got)
		}
	})
}

func TestHandleUserInput_NamesTheAskingSubagent(t *testing.T) {
	for _, tc := range []struct {
		requester map[string]any
		want      *marotte.AskSubagent
		name      string
	}{
		{
			name: "subagent",
			requester: map[string]any{
				"sessionId": "sess_1",
				"subagent":  map[string]any{"agentSubtaskId": "st-1", "agentName": "reviewer", "depth": 2},
			},
			want: &marotte.AskSubagent{Name: "reviewer", Depth: 2},
		},
		{name: "own_agent", requester: map[string]any{"sessionId": "sess_1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, events := newEventCaptureDeps()
			deps := &pendingCaptureDeps{baseDeps: base}
			reqID := int64(8)
			New(rolesOf(deps)).HandleUserInput(t.Context(), "c1", nopOrigin{}, userInputMsg(t, &reqID, map[string]any{
				"sessionId":  "sess_1",
				"toolCallId": "tc-1",
				"question":   "Which approach?",
				"_meta":      map[string]any{"kiro": map[string]any{"askId": "pr-1", "requester": tc.requester}},
			}))
			var got *marotte.UserInputNeededPayload
			for _, e := range *events {
				if e.Type == marotte.EventUserInputNeeded {
					p := e.Payload.(marotte.UserInputNeededPayload)
					got = &p
				}
			}
			if got == nil {
				t.Fatal("no user_input_needed event broadcast")
			}
			if !reflect.DeepEqual(got.Subagent, tc.want) {
				t.Errorf("Subagent = %+v, want %+v", got.Subagent, tc.want)
			}
		})
	}
}
