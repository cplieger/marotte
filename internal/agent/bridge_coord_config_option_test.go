package agent

import (
	"maps"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// assertedOptionFrame is a config_option_update carrying the given options at their values, as KAS sends on a switch
// into a mode that offers them; a sessionID plus workflow marker makes it a step's.
func assertedOptionFrame(t *testing.T, values map[string]string, sessionID string, workflow bool) *marotte.RPCResponse {
	t.Helper()
	var options []any
	for _, id := range slices.Sorted(maps.Keys(values)) {
		options = append(options, map[string]any{"id": id, "type": "select", "currentValue": values[id]})
	}
	update := map[string]any{"sessionUpdate": string(marotte.ACPUpdateConfigOption), "configOptions": options}
	if workflow {
		update["_meta"] = map[string]any{"kiro": map[string]any{
			"workflow": map[string]any{"workflowId": "wf1", "nodeId": "n1", "type": "step"},
		}}
	}
	params := mustJSON(t, map[string]any{"sessionId": sessionID, "update": mustJSON(t, update)})
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: params}
}

func (b *fakeBridge) configOptionHealsSeen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.configOptionHeals)
}

func TestConfigOptionUpdate_HealsEveryAssertedOptionOnTheChatsOwnFrame(t *testing.T) {
	t.Parallel()
	h, br := healEffortFixture(t, "")

	h.handleSessionUpdate(t.Context(), "c1", assertedOptionFrame(t, map[string]string{
		marotte.ConfigOptionWorkflowLaunch:   marotte.WorkflowLaunchWhenAsked,
		marotte.ConfigOptionCodeReviewLaunch: marotte.CodeReviewLaunchBeforePR,
	}, "", false))
	settleHeals(t, h)

	want := []string{
		marotte.ConfigOptionCodeReviewLaunch + "=" + marotte.CodeReviewLaunchBeforePR,
		marotte.ConfigOptionWorkflowLaunch + "=" + marotte.WorkflowLaunchWhenAsked,
	}
	if got := br.configOptionHealsSeen(); !slices.Equal(got, want) {
		t.Errorf("HealConfigOption calls = %q, want %q", got, want)
	}
}

func TestConfigOptionUpdate_LeavesAssertedOptionsAloneOnAStepsFrame(t *testing.T) {
	t.Parallel()
	h, br := healEffortFixture(t, "")

	h.handleSessionUpdate(t.Context(), "c1", assertedOptionFrame(t, map[string]string{
		marotte.ConfigOptionWorkflowLaunch: marotte.WorkflowLaunchWhenAsked,
	}, "sess-step", true))
	settleHeals(t, h)

	if got := br.configOptionHealsSeen(); len(got) != 0 {
		t.Errorf("HealConfigOption calls from a step's frame = %q, want none", got)
	}
}

func TestConfigOptionUpdate_HealsNoOptionTheFrameDoesNotOffer(t *testing.T) {
	t.Parallel()
	h, br := healEffortFixture(t, "max")

	h.handleSessionUpdate(t.Context(), "c1", configOptionFrame(t, "high", "", false))
	settleHeals(t, h)

	if got := br.configOptionHealsSeen(); len(got) != 0 {
		t.Errorf("HealConfigOption calls from a frame without an asserted option = %q, want none", got)
	}
}
