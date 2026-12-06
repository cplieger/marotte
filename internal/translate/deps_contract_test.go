package translate

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
)

// TestStubDeps_Contract verifies that baseDeps satisfies the Deps
// interface contract: non-nil returns for required accessors and
// no panics on basic operations.
func TestStubDeps_Contract(t *testing.T) {
	d := newBaseDeps()

	var _ hostDouble = d

	ctx := t.Context()

	// Roles holds each interface directly; assert the methods WORK.
	if _, ok, _ := d.Lookup(ctx, "no-such-chat"); ok {
		t.Error("Get on the nop store reported found")
	}
	if d.TurnFoldTarget(ctx, "c1", "") == nil {
		t.Error("TurnFoldTarget returned nil")
	}
	if _, ok := d.OwnTurn("no-such-chat"); ok {
		t.Error("OwnTurn(no-such-chat) reported an open turn")
	}
	d.RecordFromDiffs("c1", nil, 0, "")

	if d.MCPRecorder() == nil {
		t.Error("MCPRecorder() returned nil")
	}

	d.Broadcast(ctx, marotte.ServerEvent{})
}

// TestBaseDeps_FullContract mirrors the runtime's TranslateDepsContractTest
// assertions to catch drift between baseDeps and the Deps interface.
func TestBaseDeps_FullContract(t *testing.T) {
	d := newBaseDeps()
	ctx := t.Context()

	// The default store is nopChatRecords: assert reachability and its no-op answers.
	t.Run("chat_store_methods_are_reachable", func(t *testing.T) {
		if _, err := d.Mutate(ctx, "c1", func(*marotte.Chat, bool) bool { return true }); err != nil {
			t.Errorf("Mutate on the nop store returned %v, want nil", err)
		}
		if _, ok, _ := d.Lookup(ctx, "c1"); ok {
			t.Error("Get on the nop store reported found")
		}
		if prompts, err := d.PromptTexts(ctx, "c1"); err != nil || len(prompts) != 0 {
			t.Errorf("PromptTexts on the nop store = %v, %v; want none, nil", prompts, err)
		}
	})

	t.Run("Broadcast_does_not_panic", func(t *testing.T) {
		d.Broadcast(ctx, marotte.ServerEvent{Type: "test_event", ChatID: "chat-1"})
	})

	t.Run("ParentACPSession_empty_for_unknown_chat", func(t *testing.T) {
		if s := d.ParentACPSession("unknown-chat"); s != "" {
			t.Errorf("ParentACPSession(unknown) = %q, want empty", s)
		}
	})

	t.Run("MCPRecorder_does_not_panic", func(t *testing.T) {
		r := d.MCPRecorder()
		if r == nil {
			t.Fatal("MCPRecorder() returned nil")
		}
		r.RecordSessionStatus(ctx, "s1", MCPSessionStatus{Servers: []MCPServerReport{{Name: "test-server", State: MCPReportConnected}}})
	})

	t.Run("PendingPermsAdd_does_not_panic", func(t *testing.T) {
		d.PendingPermsAdd(ctx, 42, "pr-42", marotte.ServerEvent{Type: "permission_needed", ChatID: "c1"}, nopOrigin{})
	})

	t.Run("Notify_does_not_panic", func(t *testing.T) {
		n := notice.Question(d.NoticeTarget(ctx, "", ""), "", "test body")
		d.Notify(ctx, "", &n)
	})

	t.Run("turn_and_line_methods_work", func(t *testing.T) {
		if d.TurnFoldTarget(ctx, "c1", "") == nil {
			t.Error("TurnFoldTarget returned nil")
		}
		d.RecordFromDiffs("c1", nil, 0, "")
	})

	t.Run("HookTrigger_misses", func(t *testing.T) {
		if trigger, ok := d.HookTrigger(HookOperation{SessionID: "s1", HookID: "h1", OperationID: "op-1"}); ok {
			t.Errorf("HookTrigger = %q, want a miss", trigger)
		}
	})

	t.Run("UnattendedOrigin_empty_for_an_unmarked_run", func(t *testing.T) {
		// A manual run must never read as unattended, so the zero value is the manual case.
		if got := d.UnattendedOrigin("wf-unknown"); got != "" {
			t.Errorf("UnattendedOrigin(unknown) = %q, want empty", got)
		}
	})
}
