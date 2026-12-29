package agent

// The turn keep fact the registry writes: held with the reservation, released at the idle transition.

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func hasTurnFact(t *testing.T, cs *testChatStore, id marotte.ChatID) bool {
	t.Helper()
	c, found, err := cs.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("lookup %s: found=%v err=%v", id, found, err)
	}
	_, ok := c.Keep[marotte.KeyTurn]
	return ok
}

func TestReservation_HoldsTheTurnFactUntilTheLifecycleGoesIdle(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	seedChat(t, cs, "c1")
	res, ok := h.coord.turns.tryReserveIdle("c1", marotte.TurnSourcePrompt, h.coord.LifeStamp())
	if !ok {
		t.Fatal("reservation refused on an idle chat")
	}
	if !hasTurnFact(t, cs, "c1") {
		t.Error("a reserved chat carries no turn fact")
	}
	h.coord.ReleaseTurnReservation(res)
	if hasTurnFact(t, cs, "c1") {
		t.Error("the turn fact survived the reservation's release")
	}
}

// A reservation can outlive its chat's teardown, which forgets the lifecycle once the life's work is done; its
// release still owes the fact, or the chat is kept until restart.
func TestReservation_AReleaseAfterTheTeardownForgotTheLifecycleReleasesTheFact(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	seedChat(t, cs, "c1")
	res, ok := h.coord.turns.tryReserveIdle("c1", marotte.TurnSourcePrompt, h.coord.LifeStamp())
	if !ok {
		t.Fatal("reservation refused on an idle chat")
	}
	hold := h.HoldChat("c1")
	hold.Commit()
	h.coord.turns.forget("c1")
	hold.Release()
	h.coord.ReleaseTurnReservation(res)
	if hasTurnFact(t, cs, "c1") {
		t.Error("the turn fact survived a reservation released after its lifecycle was forgotten")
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

// The release must run inside the lifecycle mutex, or the next turn's open can write the fact the release then deletes.
func TestTurnRelease_RunsUnderTheLifecycleLockAndAnnouncesAfter(t *testing.T) {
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

// A live chat's teardown releases its turn fact outside the registry lock, so another chat's lookup does not wait on
// the header write; a new life at the torn-down id waits for it, or the release would delete the fact it holds.
func TestForget_ReleasesTheTurnFactOutsideTheRegistryLock(t *testing.T) {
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
		t.Fatal("another chat's lookup waited on the torn-down chat's turn fact release")
	}

	created := make(chan struct{})
	go func() {
		reg.testLifecycle("c1")
		close(created)
	}()
	select {
	case <-created:
		t.Fatal("a new life at the id was created while the old life's turn fact release was in flight")
	case <-time.After(50 * time.Millisecond):
	}
	close(rec.release)
	<-forgot
	<-created
}
