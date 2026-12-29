package agent

// A turn's beginning and end, which the registry notes as uses of its chat.

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func TestReservation_IsAUseOfTheChatAndSoIsItsEnd(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	seedChat(t, cs, "c1")
	long := time.Now().Add(-48 * time.Hour)
	used := func() bool {
		t.Helper()
		k, found, err := testsupport.ChatDB(t, cs.Dir()).Keeper(t.Context(), "c1")
		if err != nil || !found {
			t.Fatalf("Keeper(c1) = found %v, %v", found, err)
		}
		return time.UnixMilli(k.LastUse).After(long.Add(time.Hour))
	}
	unuse := func() {
		t.Helper()
		testsupport.ChatSQL(t, cs.Dir(), `update chats set used_at = ?1, updated_at = ?1`, long.UnixMilli())
		if used() {
			t.Fatal("Setup: the chat still counts as used")
		}
	}
	unuse()

	res, ok := h.coord.turns.tryReserveIdle("c1", marotte.TurnSourcePrompt, h.coord.LifeStamp())
	if !ok {
		t.Fatal("reservation refused on an idle chat")
	}
	if !used() {
		t.Error("a reservation was no use of its chat")
	}
	unuse()
	h.coord.ReleaseTurnReservation(res)
	if !used() {
		t.Error("the end of the reservation was no use of its chat")
	}
}

func TestReservation_ADeletedChatIsRefusedAndNothingIsReserved(t *testing.T) {
	t.Parallel()
	cases := map[string]func(bc *bridgeCoordinator) bool{
		"prompt": func(bc *bridgeCoordinator) bool {
			out, _ := bc.reservePromptSlot(context.Background(), "c1", 10*time.Millisecond, bc.LifeStamp(), "")
			return out == admissionChatGone
		},
		"try reserve": func(bc *bridgeCoordinator) bool {
			_, ok := bc.turns.tryReserve("c1", marotte.TurnSourcePrompt, bc.LifeStamp())
			return !ok
		},
		"try reserve idle": func(bc *bridgeCoordinator) bool {
			_, ok := bc.turns.tryReserveIdle("c1", marotte.TurnSourcePrompt, bc.LifeStamp())
			return !ok
		},
	}
	for name, refused := range cases {
		t.Run(name, func(t *testing.T) {
			h, cs, _ := newTestHub(t)
			seedChat(t, cs, "c1")
			if _, err := testsupport.DeleteCurrent(t.Context(), cs, "c1"); err != nil {
				t.Fatal(err)
			}
			if !refused(h.coord) {
				t.Error("a reservation on a deleted chat was not refused")
			}
			if _, held := h.coord.AdmissionHolderSource("c1"); held {
				t.Error("the refused reservation left the slot held")
			}
		})
	}
}

// lockProbeRecords records whether the lifecycle mutex was held when the registry released and announced.
type lockProbeRecords struct {
	nopTurnRecords
	lc               *chatLifecycle
	endUnderLock     bool
	announceUnlocked bool
}

func (p *lockProbeRecords) EndTurn(context.Context, marotte.ChatID) bool {
	if p.lc.mu.TryLock() {
		p.lc.mu.Unlock()
		return true
	}
	p.endUnderLock = true
	return true
}

func (p *lockProbeRecords) AnnounceHeader(context.Context, marotte.ChatID) {
	if p.lc.mu.TryLock() {
		p.lc.mu.Unlock()
		p.announceUnlocked = true
	}
}

// The end of a turn is saved inside the lifecycle mutex, in the order of the turns, and announced after it.
func TestTurnEnd_IsSavedUnderTheLifecycleLockAndAnnouncedAfter(t *testing.T) {
	t.Parallel()
	cases := map[string]func(reg *turnRegistry, chatID marotte.ChatID){
		"finish": func(reg *turnRegistry, chatID marotte.ChatID) {
			reg.finish(openTestTurn(t, reg, chatID), &marotte.TurnResult{})
		},
		"release reservation": func(reg *turnRegistry, chatID marotte.ChatID) {
			res, ok := reg.tryReserve(chatID, marotte.TurnSourcePrompt, reg.gates.stamp())
			if !ok {
				t.Fatal("reservation refused")
			}
			reg.releaseReservation(res)
		},
	}
	for name, drive := range cases {
		t.Run(name, func(t *testing.T) {
			probe := &lockProbeRecords{}
			reg := newTurnRegistry(probe)
			probe.lc = reg.testLifecycle("c1")
			drive(reg, "c1")
			if !probe.endUnderLock {
				t.Error("EndTurn ran without the lifecycle mutex")
			}
			if !probe.announceUnlocked {
				t.Error("AnnounceHeader did not run after the lifecycle mutex was released")
			}
		})
	}
}

// blockingEndRecords parks every EndTurn until release closes, telling entered when it starts.
type blockingEndRecords struct {
	nopTurnRecords
	entered chan struct{}
	release chan struct{}
}

func (b *blockingEndRecords) EndTurn(context.Context, marotte.ChatID) bool {
	close(b.entered)
	<-b.release
	return false
}

// A live chat's teardown saves the end of its turn outside the registry lock, so another chat's lookup does not wait on
// the header write.
func TestForget_SavesTheTurnsEndOutsideTheRegistryLock(t *testing.T) {
	t.Parallel()
	rec := &blockingEndRecords{entered: make(chan struct{}), release: make(chan struct{})}
	reg := newTurnRegistry(rec)
	reg.testLifecycle("c2")
	openTestTurn(t, reg, "c1")
	forgot := make(chan struct{})
	go func() {
		reg.forget("c1")
		close(forgot)
	}()
	<-rec.entered

	looked := make(chan struct{})
	go func() {
		reg.lookup("c2")
		close(looked)
	}()
	select {
	case <-looked:
	case <-time.After(5 * time.Second):
		t.Fatal("another chat's lookup waited on the header write of the torn-down chat")
	}
	close(rec.release)
	<-forgot
}
