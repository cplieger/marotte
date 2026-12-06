package command

// Every destructive operation acts only on the record it sampled or the press named, and an id a deletion freed is
// not reused until that deletion's teardown job has returned.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/tabs"
)

// recordHost is a coordinator over the real chat store whose by-chain teardown parks at a gate before it removes the
// chat's Bot directory, which it models as <bots>/<id>/memory.md.
type recordHost struct {
	mem      *Membership
	store    *chat.Store
	tabs     *tabs.Store
	bus      *tabBus
	life     *fakeLife
	teardown *parkedTeardown
	// gone, on a host made with no store, loses its id's header right after the close's doomed sample.
	gone *headerGoneAtSample
}

// parkedTeardown is a chatTeardown whose by-chain grade parks at its chat's gate, then removes the Bot directory.
type parkedTeardown struct {
	recordingTeardown
	bots    string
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
	_ = os.RemoveAll(filepath.Join(p.bots, string(id)))
}

func (*parkedTeardown) CloseChatState(context.Context, marotte.ChatID, *chat.Claim) {}
func (*parkedTeardown) BeginChatTeardown(marotte.ChatID, bool)                      {}
func (*parkedTeardown) AwaitSessionLeases(context.Context, marotte.ChatID)          {}
func (*parkedTeardown) TeardownCancel(context.Context, marotte.ChatID) error        { return nil }
func (*parkedTeardown) HoldChat(marotte.ChatID) ChatHold                            { return noHold{} }

type noHold struct{}

func (noHold) Commit()  {}
func (noHold) Release() {}

func newRecordHost(t *testing.T, store membershipChats, real *chat.Store, retention retentionRead) *recordHost {
	t.Helper()
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("Setup: tabs.NewStore: %v", err)
	}
	h := &recordHost{store: real, tabs: st, bus: &tabBus{}, life: &fakeLife{}, teardown: &parkedTeardown{bots: t.TempDir()}}
	if store == nil {
		h.gone = &headerGoneAtSample{Store: real, t: t}
		store = h.gone
	}
	h.mem = newMembership(&membershipDeps{
		Chats: store, Tabs: st, Bus: h.bus, Teardown: h.teardown, Runs: &fakeRunOwner{}, Lifecycle: h.life,
		CloseChat: func(ctx context.Context, id marotte.ChatID, stop *chat.Claim) {
			if stop != nil {
				_ = real.Release(ctx, id, stop.Key, chat.EvidenceRunCancelled)
			}
		},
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

func newRealStore(t *testing.T) *chat.Store {
	t.Helper()
	store, err := chat.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("Setup: chat.NewStore: %v", err)
	}
	return store
}

func (h *recordHost) record(t *testing.T, id marotte.ChatID) marotte.RecordID {
	t.Helper()
	c, found, err := h.store.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("Lookup(%s) = %v, %v", id, found, err)
	}
	return c.Record
}

// writeMemory makes id's Bot directory with its memory file, as a started Bot's first open does.
func (h *recordHost) writeMemory(t *testing.T, id marotte.ChatID) string {
	t.Helper()
	file := filepath.Join(h.teardown.bots, string(id), "memory.md")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("# Memory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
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

// headerGoneAtSample is the real store losing id's header right after the close's doomed sample of it, leaving the
// rest of its directory for the sweep.
type headerGoneAtSample struct {
	*chat.Store
	t       *testing.T
	id      marotte.ChatID
	sampled bool
}

func (s *headerGoneAtSample) Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	c, found, err := s.Store.Lookup(ctx, id)
	if !s.sampled && id != "" && id == s.id && found {
		s.sampled = true
		if rmErr := os.Remove(filepath.Join(s.Dir(), string(id), "chat.json")); rmErr != nil {
			s.t.Fatalf("Setup: remove the header: %v", rmErr)
		}
	}
	return c, found, err
}

// headerSweptThenRecreated is the real store losing id's header right after the close's doomed sample, then a cold
// set_mode creating ordinary chat B at the id before the close takes the record lock.
type headerSweptThenRecreated struct {
	*chat.Store
	t       *testing.T
	id      marotte.ChatID
	sampled bool
	made    bool
}

func (s *headerSweptThenRecreated) Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	c, found, err := s.Store.Lookup(ctx, id)
	if !s.sampled && id == s.id && found {
		s.sampled = true
		if rmErr := os.Remove(filepath.Join(s.Dir(), string(id), "chat.json")); rmErr != nil {
			s.t.Fatalf("Setup: remove the header: %v", rmErr)
		}
	}
	return c, found, err
}

func (s *headerSweptThenRecreated) DeleteDoomed(ctx context.Context, sample chat.DoomedSample, doomed func(*marotte.Chat) bool) (chat.DoomedOutcome, []string, error) {
	if sample.Chat == s.id && !s.made {
		s.made = true
		if _, err := s.Mutate(ctx, s.id, func(c *marotte.Chat, _ bool) bool { c.CurrentModeID = "planner"; return true }); err != nil {
			s.t.Fatalf("Setup: cold set_mode create: %v", err)
		}
	}
	return s.Store.DeleteDoomed(ctx, sample, doomed)
}

// A replacement that wins the record lock before the close's doomed delete is another record: the close keeps it and
// runs no teardown for the id.
func TestCloseTab_AReplacementThatWinsTheLockIsKeptWithNoTeardown(t *testing.T) {
	real := newRealStore(t)
	race := &headerSweptThenRecreated{Store: real, t: t}
	h := newRecordHost(t, race, real, retentionOff)
	opened := createChat(t, h.mem, "op-a")
	race.id = marotte.ChatID(opened.Chat.ID)
	a := h.record(t, race.id)

	if _, _, err := h.mem.closeTab(t.Context(), opened.Subject.ID, "op-close", true, nil); err != nil {
		t.Fatalf("closeTab = %v", err)
	}

	if !race.made {
		t.Fatal("the replacement was never created inside the close")
	}
	c, found, err := real.Lookup(t.Context(), race.id)
	if err != nil || !found || c.Record == a || c.CurrentModeID != "planner" {
		t.Fatalf("record at the id = %+v, %v, %v; want the replacement B kept", c, found, err)
	}
	h.life.wg.Wait()
	if _, ran := h.teardown.deletedByChain[race.id]; ran {
		t.Error("the close ran a delete-grade teardown at the replacement's id")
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
		"a close's header-less sweep": {retentionOff, func(t *testing.T, h *recordHost, id marotte.ChatID, tab string) {
			h.gone.id = id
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
			v, err := h.store.PurgeIdle(t.Context(), id, record, time.Now().Add(time.Hour))
			if err != nil || v.Outcome != archive.PurgePurged {
				t.Fatalf("PurgeIdle = %+v, %v; want purged", v, err)
			}
			returned := make(chan struct{})
			go func() {
				defer close(returned)
				h.mem.RetentionClose(context.WithoutCancel(t.Context()), id, record, v.SessionChain)
			}()
			t.Cleanup(func() { <-returned })
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			real := newRealStore(t)
			h := newRecordHost(t, nil, real, tc.retention)
			opened := createChat(t, h.mem, "op-a")
			id := marotte.ChatID(opened.Chat.ID)
			h.teardown.gates.park(id)

			tc.remove(t, h, id, opened.Subject.ID)
			awaitClosed(t, h.teardown.startedCh(id), "the teardown job's start")

			err := h.recreate(t, id, "op-recreate")
			if statusOf(err) != http.StatusConflict || !errors.Is(err, errChatPurging) {
				t.Errorf("a create while the job runs = %d %v, want 409 chat_purging", statusOf(err), err)
			}
			if !real.InTeardown(id) {
				t.Error("no teardown marker stands while the job runs")
			}
			h.teardown.gates.open(id)
			h.life.wg.Wait()
			if real.InTeardown(id) {
				t.Error("the marker outlived the job that returned")
			}
		})
	}
}

// RetentionClose gives up waiting on a stuck job, and the job's marker stands until the job itself returns.
func TestRetentionClose_TheMarkerOutlivesItsGiveUp(t *testing.T) {
	old := retentionTeardownWait
	retentionTeardownWait = 20 * time.Millisecond
	t.Cleanup(func() { retentionTeardownWait = old })
	real := newRealStore(t)
	h := newRecordHost(t, real, real, retentionOn)
	opened := createChat(t, h.mem, "op-a")
	id := marotte.ChatID(opened.Chat.ID)
	if _, _, err := h.mem.closeTab(t.Context(), opened.Subject.ID, "op-close", true, nil); err != nil {
		t.Fatal(err)
	}
	h.life.wg.Wait()
	record := h.record(t, id)
	v, err := real.PurgeIdle(t.Context(), id, record, time.Now().Add(time.Hour))
	if err != nil || v.Outcome != archive.PurgePurged {
		t.Fatalf("PurgeIdle = %+v, %v; want purged", v, err)
	}
	h.teardown.gates.park(id)

	h.mem.RetentionClose(t.Context(), id, record, v.SessionChain)

	if !real.InTeardown(id) {
		t.Error("the marker ended when RetentionClose's wait gave up, before its job returned")
	}
	h.teardown.gates.open(id)
	h.life.wg.Wait()
	if real.InTeardown(id) {
		t.Error("the marker outlived the job")
	}
}

// A Bot recreated at an id freed by its predecessor's teardown keeps its memory file: the id is fenced until that
// teardown, which removes the old Bot directory, has returned.
func TestTeardownJob_ABotRecreatedAfterItKeepsItsMemory(t *testing.T) {
	real := newRealStore(t)
	h := newRecordHost(t, nil, real, retentionOff)
	draft := createBot(t, h.mem, "op-draft")
	tab := h.mem.tabForChat(draft)
	h.teardown.gates.park(draft)
	h.gone.id = draft
	if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
		t.Fatalf("closeTab = %v", err)
	}
	awaitClosed(t, h.teardown.startedCh(draft), "the teardown job's start")

	madeDuringJob := h.recreate(t, draft, "op-recreate-early") == nil
	if madeDuringJob {
		h.writeMemory(t, draft)
	}
	h.teardown.gates.open(draft)
	h.life.wg.Wait()
	if !madeDuringJob {
		if err := h.recreate(t, draft, "op-recreate"); err != nil {
			t.Fatalf("a create after the job returned = %v, want it made", err)
		}
		h.writeMemory(t, draft)
	}

	if _, err := os.Stat(filepath.Join(h.teardown.bots, string(draft), "memory.md")); err != nil {
		t.Errorf("the recreated Bot's memory file is gone: %v", err)
	}
}

// RetentionClose's record is already gone, so the marker PurgeIdle installed is its guard: without one it refuses,
// logs at ERROR and enqueues nothing.
func TestRetentionClose_WithNoMarkerEnqueuesNothing(t *testing.T) {
	logs := capture.Default(t)
	real := newRealStore(t)
	h := newRecordHost(t, real, real, retentionOn)
	opened := createChat(t, h.mem, "op-a")
	id := marotte.ChatID(opened.Chat.ID)
	record := h.record(t, id)

	h.mem.RetentionClose(t.Context(), id, record, []string{"sess_a"})

	h.life.wg.Wait()
	if _, ran := h.teardown.deletedByChain[id]; ran {
		t.Error("RetentionClose with no marker ran a teardown job")
	}
	if n := logs.CountLevel(slog.LevelError, "retention: no teardown marker for a purged chat; nothing torn down"); n != 1 {
		t.Errorf("logged the missing marker %d times at ERROR, want once", n)
	}
	if _, found, _ := real.Lookup(t.Context(), id); !found {
		t.Error("RetentionClose with no marker removed the record")
	}
}

// recordCheck is the identity a Delete press names: the record and its kind.
func recordCheck(record marotte.RecordID, bot bool) DeleteCheck {
	return DeleteCheck{Record: record, Bot: bot}
}

// delete_chat names the record and the kind it pressed: an empty or absent record, or an absent kind, is 400, and a
// record of the other kind is 409 chat_replaced.
func TestCmdDeleteChat_NamesTheRecordAndKindItPressed(t *testing.T) {
	real := newRealStore(t)
	h := newRecordHost(t, real, real, retentionOn)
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
