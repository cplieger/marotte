package command

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// A deletion that names record A while record B holds the id leaves B whole: its record and its sessions, with no
// chat_deleted and no teardown.
func TestMembership_ADeletionNamingAnotherRecordLeavesTheChatWhole(t *testing.T) {
	for name, run := range map[string]func(ctx context.Context, h *recordHost, id marotte.ChatID, a marotte.RecordID){
		"a press": func(ctx context.Context, h *recordHost, id marotte.ChatID, a marotte.RecordID) {
			_ = h.mem.DeleteChatAndCloseTabs(ctx, id, "op-del", nil, recordCheck(a, false))
		},
		"by age": func(ctx context.Context, h *recordHost, id marotte.ChatID, a marotte.RecordID) {
			_, _ = h.mem.DeleteByAge(ctx, id, a, time.Now().Add(time.Hour))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRecordHost(t, newChats(t), retentionOn)
			seedSessionedRecord(t, h.store, "c-b", "sess_b")
			mark := len(eventTypes(h.bus))

			run(t.Context(), h, "c-b", "r-a")
			h.life.wg.Wait()

			if _, found, _ := h.store.Lookup(t.Context(), "c-b"); !found {
				t.Fatal("B's record is gone")
			}
			if h.store.SessionInTeardown("sess_b") || fenced(t, h.store, "c-b") {
				t.Error("B's id or session was fenced")
			}
			if _, ran := h.teardown.deletedByChain["c-b"]; ran {
				t.Error("a teardown ran for B")
			}
			for _, typ := range eventTypes(h.bus)[mark:] {
				if typ == marotte.EventChatDeleted {
					t.Error("chat_deleted was published for B")
				}
			}
		})
	}
}
