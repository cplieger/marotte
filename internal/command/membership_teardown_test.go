package command

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// loggingTabs logs each Close into the event log.
type loggingTabs struct {
	*tabs.Store
	log *holdLog
}

func (l *loggingTabs) Close(ctx context.Context, id string, unlisted []string, facts map[string]tabs.RecentFacts, commit tabs.Commit) ([]marotte.TabSubject, uint64, error) {
	l.log.add("tabs.Close " + id)
	return l.Store.Close(ctx, id, unlisted, facts, commit)
}

func logTabs(st *tabs.Store, log *holdLog) TabSet { return &loggingTabs{Store: st, log: log} }

func TestCloseTab_AnswersBeforeItsTeardownRuns(t *testing.T) {
	h := newRunnerHost(t, runnerOpts{})
	chatID, tab := h.chatUnder(t, "op-a", "")
	h.gates.park(chatID)

	closed, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil)

	if err != nil || !slices.Equal(subjectIDs(closed), []string{tab}) {
		t.Fatalf("closeTab = %v, %v; want the tab closed", subjectIDs(closed), err)
	}
	if frames := h.bus.frames(t); len(frames) == 0 || !slices.Contains(frames[len(frames)-1].RemovedIDs, tab) {
		t.Error("closeTab answered before its tabs_changed frame")
	}
	if n := h.log.count("end close " + string(chatID)); n != 0 {
		t.Error("the teardown finished before closeTab answered")
	}
	h.gates.open(chatID)
	h.log.awaitEvent(t, "end close "+string(chatID))
}

func TestDeleteChatAndCloseTabs_AnswersBeforeItsTeardown(t *testing.T) {
	h := newRunnerHost(t, runnerOpts{})
	chatID, _ := h.chatUnder(t, "op-a", "")
	h.gates.park(chatID)

	if err := h.mem.DeleteChatAndCloseTabs(t.Context(), chatID, "op-del", nil, pressAt(t.Context(), h.mem, chatID)); err != nil {
		t.Fatal(err)
	}

	if n := h.log.count("end delete " + string(chatID)); n != 0 {
		t.Error("the delete's teardown finished before it answered")
	}
	h.gates.open(chatID)
	h.log.awaitEvent(t, "end delete "+string(chatID))
}

func TestCloseTab_HoldsEveryClosedChatFromTheCheckUntilItsJobReturns(t *testing.T) {
	impact := &fakeImpact{work: map[marotte.ChatID]CloseWork{}}
	h := newRunnerHost(t, runnerOpts{wrapTabs: logTabs, retention: retentionOff, impact: impact})
	log := h.log
	impact.onRead = func() { log.add("read") }
	parent, parentTab := h.chatUnder(t, "op-p", "")
	doomedChild, _ := h.chatUnder(t, "op-c1", parentTab)
	keptChild, _ := h.chatUnder(t, "op-c2", parentTab)
	if _, err := testsupport.DeleteCurrent(t.Context(), h.store, keptChild); err != nil {
		t.Fatal(err) // a chat with no record is not doomed: it gets the close grade
	}
	var underLock []string
	log.onEvent = func(e string) {
		if rest, ok := strings.CutPrefix(e, "commit "); ok {
			if h.mem.mu.TryLock() {
				h.mem.mu.Unlock()
			} else {
				underLock = append(underLock, rest)
			}
		}
	}
	page := &marotte.CloseImpact{Chats: []marotte.ChatWork{{Ref: string(parent)}, {Ref: string(doomedChild)}, {Ref: string(keptChild)}}}

	closed, _, err := h.mem.closeTab(t.Context(), parentTab, "op-close", true, page)
	if err != nil {
		t.Fatal(err)
	}
	grades := map[marotte.ChatID]string{parent: "close-delete", doomedChild: "close-delete", keptChild: "close"}
	for id, grade := range grades {
		log.awaitEvent(t, "release "+string(id))
		c := string(id)
		if !log.before("hold "+c, "read") || !log.before("read", "tabs.Close "+parentTab) {
			t.Errorf("%s: the hold and the impact read must precede tabs.Close; events %v", c, log.snapshot())
		}
		if !log.before("tabs.Close "+parentTab, "commit "+c) {
			t.Errorf("%s: committed before tabs.Close; events %v", c, log.snapshot())
		}
		if !log.before("end "+grade+" "+c, "release "+c) {
			t.Errorf("%s: released before its %s grade returned; events %v", c, grade, log.snapshot())
		}
	}
	slices.Sort(underLock)
	held := log.chatsWith("hold")
	slices.Sort(held)
	if !slices.Equal(underLock, held) {
		t.Errorf("commits under the commit lock = %v, want every held chat %v", underLock, held)
	}
	var closedChats []string
	for _, s := range closed {
		if s.Kind == marotte.TabKindChat {
			closedChats = append(closedChats, s.Ref)
		}
	}
	slices.Sort(closedChats)
	if !slices.Equal(held, closedChats) {
		t.Errorf("held chats = %v, want the chat subjects tabs.Close returned %v", held, closedChats)
	}
}

func TestDeleteChatAndCloseTabs_TearsDownADescendantChat(t *testing.T) {
	h := newRunnerHost(t, runnerOpts{})
	c, cTab := h.chatUnder(t, "op-c", "")
	d, _ := h.chatUnder(t, "op-d", cTab)
	var frameAfterCommit bool
	h.bus.onBroadcast = func() { frameAfterCommit = h.log.count("commit "+string(d)) == 1 }

	if err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, pressAt(t.Context(), h.mem, c)); err != nil {
		t.Fatal(err)
	}

	h.log.awaitEvent(t, "release "+string(d))
	if !frameAfterCommit {
		t.Errorf("the tabs_changed frame went out before D's hold committed; events %v", h.log.snapshot())
	}
	if !h.log.before("hold "+string(d), "commit "+string(d)) || !h.log.before("end close "+string(d), "release "+string(d)) {
		t.Errorf("D's hold, commit, grade and release are out of order: %v", h.log.snapshot())
	}
}

// Each commit path enqueues its jobs inside its critical section.
func TestCloseTab_EnqueuesBeforeItUnlocks(t *testing.T) {
	for _, path := range []string{"closeTab", "DeleteChatAndCloseTabs", "DeleteByAge"} {
		t.Run(path, func(t *testing.T) {
			h := newCloseHost(t)
			c, cTab := h.chatUnder(t, "op-c", "")
			h.chatUnder(t, "op-d", cTab)
			want := 2
			var unlocked []string
			h.queue.onEnqueue = func(job *teardownJob) {
				if h.mem.mu.TryLock() {
					h.mem.mu.Unlock()
					unlocked = append(unlocked, string(job.chatID))
				}
			}

			switch path {
			case "closeTab":
				_, _, err := h.mem.closeTab(t.Context(), cTab, "op-close", true, nil)
				if err != nil {
					t.Fatal(err)
				}
			case "DeleteChatAndCloseTabs":
				if err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, pressAt(t.Context(), h.mem, c)); err != nil {
					t.Fatal(err)
				}
			case "DeleteByAge":
				want = 1
				seedChatNamed(t, h.store, "c-old", "Old")
				deleteByAge(t, h.mem, h.store, "c-old")
			}

			if n := len(h.queue.snapshot()); n != want {
				t.Errorf("enqueued %d jobs, want %d (the chat, and with a tab its descendant)", n, want)
			}
			if len(unlocked) != 0 {
				t.Errorf("jobs for %v were enqueued outside the commit lock", unlocked)
			}
		})
	}
}

// deleteByAge deletes id by age, an hour from now.
func deleteByAge(t *testing.T, mem *Membership, store *chat.Store, id marotte.ChatID) {
	t.Helper()
	gone, err := mem.DeleteByAge(t.Context(), id, testsupport.RecordAt(t.Context(), store, id), time.Now().Add(time.Hour))
	if err != nil || !gone {
		t.Fatalf("DeleteByAge(%s) = %v, %v; want it deleted", id, gone, err)
	}
}

func TestDeleteByAge_WaitsForABackgroundCloseOfTheSameChat(t *testing.T) {
	h := newRunnerHost(t, runnerOpts{})
	c, cTab := h.chatUnder(t, "op-c", "")
	h.gates.park(c)
	if _, _, err := h.mem.closeTab(t.Context(), cTab, "op-close", true, nil); err != nil {
		t.Fatal(err)
	}
	h.log.awaitEvent(t, "start close "+string(c))
	record := testsupport.RecordAt(t.Context(), h.store, c)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		_, _ = h.mem.DeleteByAge(context.WithoutCancel(t.Context()), c, record, time.Now().Add(time.Hour))
	}()
	select {
	case <-returned:
		t.Fatal("DeleteByAge returned while the close it queued behind still ran")
	case <-time.After(50 * time.Millisecond):
	}

	h.gates.open(c)
	awaitDone(t, returned, "DeleteByAge")
	if !h.log.before("end close "+string(c), "start retention "+string(c)) || h.log.count("end retention "+string(c)) != 1 {
		t.Errorf("events = %v, want the close, then the retention job, before DeleteByAge returned", h.log.snapshot())
	}
}

// A teardown that hangs costs a pass one bound, and its chat stays fenced until it returns.
func TestDeleteByAge_AStuckTeardownCostsThePassOneBound(t *testing.T) {
	old := retentionTeardownWait
	retentionTeardownWait = 20 * time.Millisecond
	t.Cleanup(func() { retentionTeardownWait = old })
	h := newRunnerHost(t, runnerOpts{})
	seedChatNamed(t, h.store, "c-old", "Old")
	h.gates.park("c-old")

	deleteByAge(t, h.mem, h.store, "c-old")

	if h.log.count("end retention c-old") != 0 {
		t.Fatal("Setup: the teardown was not stuck")
	}
	if !fenced(t, h.store, "c-old") {
		t.Error("the fence ended with the wait, before the teardown returned")
	}
	h.gates.open("c-old")
	h.life.wg.Wait()
	if fenced(t, h.store, "c-old") {
		t.Error("the fence outlived the teardown")
	}
}

// What began to use the chat since the purge listed it keeps it whole: nothing is saved, torn down or fenced, and its
// gate is given back.
func TestDeleteByAge_KeepsWhatIsInUse(t *testing.T) {
	for name, use := range map[string]func(t *testing.T, h *runnerHost) (cutoff time.Time){
		"a tab shows it": func(t *testing.T, h *runnerHost) time.Time {
			openChatTab(t, h.mem, "c-old", "")
			return time.Now().Add(time.Hour)
		},
		"it was used after the cutoff": func(t *testing.T, h *runnerHost) time.Time {
			if err := h.store.UseChat(t.Context(), "c-old"); err != nil {
				t.Fatal(err)
			}
			return time.Now().Add(-time.Minute)
		},
		"a turn of it runs": func(_ *testing.T, h *runnerHost) time.Time {
			h.mem.teardown = holdTeardown{recordingTeardown: &recordingTeardown{}, log: h.log, busy: "c-old"}
			return time.Now().Add(time.Hour)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRunnerHost(t, runnerOpts{})
			seedChatNamed(t, h.store, "c-old", "Old")
			cutoff := use(t, h)

			gone, err := h.mem.DeleteByAge(t.Context(), "c-old", testsupport.RecordAt(t.Context(), h.store, "c-old"), cutoff)

			if gone || err != nil {
				t.Errorf("DeleteByAge = %v, %v; want it kept", gone, err)
			}
			if _, found, _ := h.store.Lookup(t.Context(), "c-old"); !found || fenced(t, h.store, "c-old") {
				t.Errorf("the kept chat is there %v, fenced %v; want it whole", found, fenced(t, h.store, "c-old"))
			}
			if h.log.count("commit c-old") != 0 || h.log.count("release c-old") != 1 || h.log.count("start retention c-old") != 0 {
				t.Errorf("events = %v, want its hold given back and no teardown", h.log.snapshot())
			}
		})
	}
}

func TestTeardownJobs_CarryTheirStopCause(t *testing.T) {
	causeOf := func(h *runnerHost, id marotte.ChatID) RunStopCause {
		v, ok := h.teardown.causes.Load(id)
		if !ok {
			t.Fatalf("no by-chain grade ran for %s; events %v", id, h.log.snapshot())
		}
		return v.(RunStopCause)
	}
	t.Run("a History delete", func(t *testing.T) {
		h := newRunnerHost(t, runnerOpts{})
		c, _ := h.chatUnder(t, "op-c", "")
		if err := h.mem.DeleteChatAndCloseTabs(t.Context(), c, "op-del", nil, pressAt(t.Context(), h.mem, c)); err != nil {
			t.Fatal(err)
		}
		h.log.awaitEvent(t, "end delete "+string(c))
		if got := causeOf(h, c); got != RunStopChatDeleted {
			t.Errorf("cause = %v, want RunStopChatDeleted", got)
		}
	})
	t.Run("a retention-off close", func(t *testing.T) {
		h := newRunnerHost(t, runnerOpts{retention: retentionOff})
		c, tab := h.chatUnder(t, "op-c", "")
		if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
			t.Fatal(err)
		}
		h.log.awaitEvent(t, "end close-delete "+string(c))
		if got := causeOf(h, c); got != RunStopTabClosed {
			t.Errorf("cause = %v, want RunStopTabClosed", got)
		}
	})
	t.Run("the retention purge", func(t *testing.T) {
		h := newRunnerHost(t, runnerOpts{})
		c := marotte.ChatID("c-old")
		seedChatNamed(t, h.store, c, "Old")
		deleteByAge(t, h.mem, h.store, c)
		if got := causeOf(h, c); got != RunStopRetention {
			t.Errorf("cause = %v, want RunStopRetention", got)
		}
	})
}
