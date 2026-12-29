package command

// Every destructive operation acts only on the record it sampled or the press named, and an id a deletion freed is
// not reused until that deletion's teardown job has returned.

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// recordHost is a coordinator over the real chat store whose by-chain teardown parks at a gate. A Bot's memory file is
// in its chat directory in that store, as the chat's own delete removes it.
type recordHost struct {
	mem      *Membership
	store    *chat.Store
	tabs     *tabs.Store
	bus      *tabBus
	life     *fakeLife
	teardown *parkedTeardown
}

// parkedTeardown is a chatTeardown whose by-chain grade parks at its chat's gate.
type parkedTeardown struct {
	recordingTeardown
	gates   gates
	started map[marotte.ChatID]chan struct{}
	mu      sync.Mutex
}

func (p *parkedTeardown) startedCh(id marotte.ChatID) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started == nil {
		p.started = map[marotte.ChatID]chan struct{}{}
	}
	if p.started[id] == nil {
		p.started[id] = make(chan struct{})
	}
	return p.started[id]
}

func (p *parkedTeardown) DeleteChatStateByChain(ctx context.Context, id marotte.ChatID, chain []string, cause RunStopCause) {
	close(p.startedCh(id))
	p.gates.wait(id)
	p.recordingTeardown.DeleteChatStateByChain(ctx, id, chain, cause)
}

func (*parkedTeardown) CloseChatState(context.Context, marotte.ChatID, bool) {}
func (*parkedTeardown) BeginChatTeardown(marotte.ChatID, bool)               {}
func (*parkedTeardown) AwaitSessionLeases(context.Context, marotte.ChatID)   {}
func (*parkedTeardown) TeardownCancel(context.Context, marotte.ChatID) error { return nil }
func (*parkedTeardown) HoldChat(marotte.ChatID) ChatHold                     { return noHold{} }

type noHold struct{}

func (noHold) Idle() bool { return true }
func (noHold) Commit()    {}
func (noHold) Release()   {}

func newRecordHost(t *testing.T, store *chat.Store, retention retentionRead) *recordHost {
	t.Helper()
	h := &recordHost{store: store, tabs: openTabs(t, store), bus: &tabBus{}, life: &fakeLife{}, teardown: &parkedTeardown{}}
	h.mem = newMembership(&membershipDeps{
		Chats: store, Tabs: h.tabs, Bus: h.bus, Teardown: h.teardown, Runs: &fakeRunOwner{}, Lifecycle: h.life,
		CloseChat: func(context.Context, marotte.ChatID, bool) {},
		DeleteChat: func(ctx context.Context, id marotte.ChatID, chain []string, cause RunStopCause) {
			h.teardown.DeleteChatStateByChain(ctx, id, chain, cause)
		},
		Retention: retention,
	})
	t.Cleanup(func() {
		h.teardown.gates.openAll()
		h.life.wg.Wait()
	})
	return h
}

func (h *recordHost) record(t *testing.T, id marotte.ChatID) marotte.RecordID {
	t.Helper()
	c, found, err := h.store.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("Lookup(%s) = %v, %v", id, found, err)
	}
	return c.Record
}

// recreate is a create at id through the coordinator, as a reopened draft or a cold command's create is.
func (h *recordHost) recreate(t *testing.T, id marotte.ChatID, op string) error {
	t.Helper()
	_, err := h.mem.CreateChatAndOpen(t.Context(), &ChatCreate{
		OpID: op, ChatID: id,
		Init: func(c *marotte.Chat) { c.Name = marotte.DefaultChatName },
	})
	return err
}

func awaitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not happen within 5s", what)
	}
}

// replacedAtSample is the real store whose chat id goes, and another record comes to the id, right after a close read
// the first.
type replacedAtSample struct {
	*chat.Store
	t    *testing.T
	id   marotte.ChatID
	made bool
}

func (s *replacedAtSample) Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	c, found, err := s.Store.Lookup(ctx, id)
	if !s.made && id == s.id && found {
		s.made = true
		testsupport.DropChatHead(s.t, s.Dir(), string(id))
		if _, err := s.Mutate(ctx, id, func(c *marotte.Chat, _ bool) bool { c.CurrentModeID = "planner"; return true }); err != nil {
			s.t.Fatalf("Setup: create the replacement: %v", err)
		}
	}
	return c, found, err
}

// A close that would delete a record which is no longer the one it read is refused, and nothing goes.
func TestCloseTab_ARecordReplacedUnderTheCloseIsKept(t *testing.T) {
	race := &replacedAtSample{Store: newChats(t), t: t}
	h := newEscalationHost(t, race, retentionOff)
	opened := createChat(t, h.mem, "op-a")
	race.id = marotte.ChatID(opened.Chat.ID)

	_, _, err := h.mem.closeTab(t.Context(), opened.Subject.ID, "op-close", true, nil)

	if statusOf(err) != http.StatusConflict || !errors.Is(err, errCloseRaced) {
		t.Errorf("closeTab = %d %v, want 409", statusOf(err), err)
	}
	c, found, err := race.Store.Lookup(t.Context(), race.id)
	if err != nil || !found || c.Record == opened.Chat.Record || c.CurrentModeID != "planner" {
		t.Errorf("record at the id = %+v, %v, %v; want the replacement kept", c, found, err)
	}
	if len(h.teardown.deletedByChain) != 0 || !h.mem.tabOpen(opened.Subject.ID) {
		t.Error("a refused close tore something down or closed the tab")
	}
}

// A delete-grade job fences its id from a create until the job returns, on every path that removes a record.
func TestTeardownJob_FencesTheIdUntilItReturns(t *testing.T) {
	cases := map[string]struct {
		retention retentionRead
		remove    func(t *testing.T, h *recordHost, id marotte.ChatID, tab string)
	}{
		"a History delete": {retentionOn, func(t *testing.T, h *recordHost, id marotte.ChatID, _ string) {
			if err := h.mem.DeleteChatAndCloseTabs(t.Context(), id, "op-del", nil, recordCheck(h.record(t, id), false)); err != nil {
				t.Fatalf("DeleteChatAndCloseTabs = %v", err)
			}
		}},
		"a close that deletes": {retentionOff, func(t *testing.T, h *recordHost, _ marotte.ChatID, tab string) {
			if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
				t.Fatalf("closeTab = %v", err)
			}
		}},
		"a retention purge": {retentionOn, func(t *testing.T, h *recordHost, id marotte.ChatID, tab string) {
			if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
				t.Fatal(err)
			}
			h.life.wg.Wait()
			record := h.record(t, id)
			returned := make(chan struct{})
			go func() {
				defer close(returned)
				_, _ = h.mem.DeleteByAge(context.WithoutCancel(t.Context()), id, record, time.Now().Add(time.Hour))
			}()
			t.Cleanup(func() { <-returned })
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			real := newChats(t)
			h := newRecordHost(t, real, tc.retention)
			opened := createChat(t, h.mem, "op-a")
			id := marotte.ChatID(opened.Chat.ID)
			h.teardown.gates.park(id)

			tc.remove(t, h, id, opened.Subject.ID)
			awaitClosed(t, h.teardown.startedCh(id), "the teardown job's start")

			err := h.recreate(t, id, "op-recreate")
			if statusOf(err) != http.StatusConflict || !errors.Is(err, errChatPurging) {
				t.Errorf("a create while the job runs = %d %v, want 409 chat_purging", statusOf(err), err)
			}
			if !fenced(t, real, id) {
				t.Error("no teardown marker stands while the job runs")
			}
			h.teardown.gates.open(id)
			h.life.wg.Wait()
			if fenced(t, real, id) {
				t.Error("the marker outlived the job that returned")
			}
		})
	}
}

// recordCheck is the identity a Delete press names: the record and its kind.
func recordCheck(record marotte.RecordID, bot bool) DeleteCheck {
	return DeleteCheck{Record: record, Bot: bot}
}

// delete_chat names the record and the kind it pressed: an empty or absent record, or an absent kind, is 400, and a
// record of the other kind is 409 chat_replaced.
func TestCmdDeleteChat_NamesTheRecordAndKindItPressed(t *testing.T) {
	real := newChats(t)
	h := newRecordHost(t, real, retentionOn)
	opened := createChat(t, h.mem, "op-a")
	id := marotte.ChatID(opened.Chat.ID)
	record := string(h.record(t, id))
	for name, payload := range map[string]string{
		"no record":    `{"bot":false}`,
		"empty record": `{"record":"","bot":false}`,
		"no kind":      `{"record":"` + record + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := cmdDeleteChat(t.Context(), h.mem, deleteChatCmd(t, id, payload))
			if statusOf(err) != http.StatusBadRequest || !errors.Is(err, ErrInvalidPayload) {
				t.Errorf("delete_chat %s = %d %v, want 400 invalid_payload", payload, statusOf(err), err)
			}
		})
	}
	t.Run("the other kind", func(t *testing.T) {
		_, err := cmdDeleteChat(t.Context(), h.mem, deleteChatCmd(t, id, `{"record":"`+record+`","bot":true}`))
		if statusOf(err) != http.StatusConflict || reasonOf(err) != reasonChatReplaced {
			t.Errorf("delete_chat as a Bot = %d %q, want 409 chat_replaced", statusOf(err), reasonOf(err))
		}
	})
	if _, found, _ := real.Lookup(t.Context(), id); !found {
		t.Error("a refused delete_chat removed the record")
	}
}
