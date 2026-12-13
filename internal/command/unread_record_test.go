package command

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// errHeaderUnread is a header read that failed for a reason other than absence (EIO, a torn file).
var errHeaderUnread = errors.New("chat.json: input/output error")

// unreadRecord answers errHeaderUnread for one chat's Lookup and passes every other read through.
type unreadRecord struct {
	chatStore
	id marotte.ChatID
}

func (u unreadRecord) Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	if id == u.id {
		return nil, false, errHeaderUnread
	}
	return u.chatStore.Lookup(ctx, id)
}

// A record that exists but could not be read is a retryable 503: a 404 tells the page the chat is gone, and the
// page closes its tab.
func TestCmdRewindChat_AnUnreadRecordIsRetryableNeverNotFound(t *testing.T) {
	store := seedRewindChat(t, false)
	b := &recordingBridge{result: okResult(), sessionID: "sess-1"}
	host := idleHost(unreadRecord{chatStore: store, id: "c1"}, b, b)

	_, err := cmdRewindChat(t.Context(), host, host, host, runOver(host), host, host, &streakLog{}, rewindReq(t, "c1", "u2"))

	if statusOf(err) != http.StatusServiceUnavailable || !errors.Is(err, errChatUnread) {
		t.Fatalf("status = %d (%s), want 503 errChatUnread", statusOf(err), errText(err))
	}
	if b.gotMethod != "" {
		t.Errorf("called %q on an unread record, want no call", b.gotMethod)
	}
	if _, found, _ := store.Lookup(t.Context(), "c1"); !found {
		t.Error("the chat record is gone after an unread rewind")
	}
}

func TestCmdForkChat_AnUnreadParentIsRetryableNeverNotFound(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedParent(t, store, "c-parent")
	br := &recordingBridge{sessionID: "sess_parent", result: map[string]any{"sessionId": "sess_tangent"}}
	host := newForkHost(unreadRecord{chatStore: store, id: "c-parent"}, br, "c-parent")

	_, err := cmdForkChat(t.Context(), host, host, testWorkspace(t), newTestMembership(t, host), forkReq(t, "c-tangent", "c-parent", "detour"))

	if statusOf(err) != http.StatusServiceUnavailable || !errors.Is(err, errChatUnread) {
		t.Fatalf("status = %d (%s), want 503 errChatUnread", statusOf(err), errText(err))
	}
	if _, found, _ := store.Lookup(t.Context(), "c-tangent"); found {
		t.Error("a tangent was created from a parent that could not be read")
	}
}

func TestMergeTangent_AnUnreadTangentIsRetryableNeverNotFound(t *testing.T) {
	f := newMergeFixture(t)
	f.roles.chats = unreadRecord{chatStore: f.roles.chats, id: "c-tangent"}

	_, err := f.merge(t, &fakeTangents{parent: "c-parent"})

	if statusOf(err) != http.StatusServiceUnavailable || !errors.Is(err, errChatUnread) {
		t.Fatalf("status = %d (%s), want 503 errChatUnread", statusOf(err), errText(err))
	}
	if f.merges.claimed(tangentOp1) {
		t.Error("the unread refusal kept the op's claim, want it released so a retry runs afresh")
	}
	if len(f.host.opened) != 0 {
		t.Errorf("prompts opened = %d, want none", len(f.host.opened))
	}
	if c, _, _ := f.host.Lookup(t.Context(), "c-tangent"); len(c.TangentMerges) != 0 {
		t.Errorf("merge records after the unread refusal = %+v, want none so a retry runs afresh", c.TangentMerges)
	}
}

// The page forgets a merge whose status answers absent, so an unread tangent header must answer a retryable
// 5xx: the merge may still be running.
func TestServeMergeStatus_AnUnreadTangentIsAServerErrorNeverAbsent(t *testing.T) {
	f := newMergeFixture(t)
	if err := f.merges.admit(t.Context(), tangentOp1, "c-parent", "msg-1", nil); err != nil {
		t.Fatal(err)
	}
	f.roles.chats = unreadRecord{chatStore: f.roles.chats, id: "c-tangent"}
	d := &Dispatcher{merges: f.merges}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/chats/{id}/merges/{op}", d.ServeMergeStatus)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/chats/c-tangent/merges/op-1", nil))

	if rec.Code < http.StatusInternalServerError {
		t.Fatalf("GET merge status over an unread header = %d (%s), want a 5xx", rec.Code, rec.Body.String())
	}
}

// A repeat of an op_id whose claim is held reads the record for its answer; an unread record is a 503, never the
// 409 in_progress an absent record answers.
func TestMergeTangent_ARepeatOverAnUnreadTangentIsRetryable(t *testing.T) {
	f := newMergeFixture(t)
	if err := f.merges.admit(t.Context(), tangentOp1, "c-parent", "msg-1", nil); err != nil {
		t.Fatal(err)
	}
	f.merges.claim(tangentOp1)
	f.roles.chats = unreadRecord{chatStore: f.roles.chats, id: "c-tangent"}

	_, err := f.merge(t, &fakeTangents{parent: "c-parent"})

	if statusOf(err) != http.StatusServiceUnavailable || !errors.Is(err, errChatUnread) {
		t.Fatalf("status = %d (%s), want 503 errChatUnread", statusOf(err), errText(err))
	}
}

// The started-bot reads behind save, rule run and clear memory answer 503 for an unread record; the 409
// bot_not_found they answer for a missing one would tell the page the Bot is gone.
func TestStartedBotReads_AnUnreadRecordIsRetryableNeverMissing(t *testing.T) {
	store := unreadRecord{chatStore: testsupport.NewInMemoryChatStore(), id: "c-bot"}
	if _, err := readStartedBot(t.Context(), store, "c-bot"); statusOf(err) != http.StatusServiceUnavailable || !errors.Is(err, errChatUnread) {
		t.Errorf("readStartedBot status = %d (%s), want 503 errChatUnread", statusOf(err), errText(err))
	}
	if err := refuseBotDraft(t.Context(), store, "c-bot"); statusOf(err) != http.StatusServiceUnavailable || !errors.Is(err, errChatUnread) {
		t.Errorf("refuseBotDraft status = %d (%s), want 503 errChatUnread", statusOf(err), errText(err))
	}
	if _, err := readStartedBot(t.Context(), store, "c-missing"); statusOf(err) != http.StatusConflict {
		t.Errorf("readStartedBot on a missing record = %d (%s), want the 409 bot_not_found", statusOf(err), errText(err))
	}
}

// The Bot check before a Bot write reads the record first; an unread one refuses before the command runs, so the 503
// names chat_unreadable.
func TestBotWrite_AnUnreadRecordSaysNothingRan(t *testing.T) {
	d := New()
	d.records = unreadRecord{chatStore: testsupport.NewInMemoryChatStore(), id: "c-bot"}
	ran := false
	h := d.botWrite(func(context.Context, *marotte.ClientCommand) (any, error) {
		ran = true
		return nil, nil
	})

	_, err := h(t.Context(), &marotte.ClientCommand{Type: marotte.CmdSwitchModel, ChatID: "c-bot"})

	if statusOf(err) != http.StatusServiceUnavailable || reasonOf(err) != ReasonChatUnreadable || ran {
		t.Errorf("answer = %d %q ran %v, want 503 %s and nothing run", statusOf(err), reasonOf(err), ran, ReasonChatUnreadable)
	}
}
