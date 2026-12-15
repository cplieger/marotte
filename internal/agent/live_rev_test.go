package agent

// The liveness revision: the server mints the order of its own liveness decisions, and every statement it publishes
// carries the revision its own mint returned.

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// busyIDs is every chat the registry's handshake statement lists busy.
func busyIDs(r *turnRegistry) []marotte.ChatID {
	rows, _ := r.busyState()
	out := make([]marotte.ChatID, 0, len(rows))
	for _, b := range rows {
		if b.Live {
			out = append(out, b.Chat)
		}
	}
	return out
}

// minted is the registry's counter now, for a step that must have advanced it.
func minted(r *turnRegistry) uint64 { return r.revs.Load() }

func TestLiveRev_EveryLivenessWriteAndTheEndOfALifeMintsAHigherRevision(t *testing.T) {
	t.Parallel()
	reg := newTurnRegistry(nopTurnRecords{})
	if reg.revEpoch == "" {
		t.Fatal("the registry has no process epoch, so a restart's revisions compare with the old process's")
	}
	last := minted(reg)
	step := func(name string, wantLive bool) {
		t.Helper()
		now := minted(reg)
		if now <= last {
			t.Errorf("%s minted nothing: counter %d, was %d", name, now, last)
		}
		live, rev := reg.liveAt("c1")
		if live != wantLive || rev.Epoch != reg.revEpoch || rev.N.Uint64() != now {
			t.Errorf("after %s the page reads (%v, %+v), want (%v, {%s %d})", name, live, rev, wantLive, reg.revEpoch, now)
		}
		last = now
	}

	turn := openTestTurn(t, reg, "c1")
	step("an open", true)
	reg.finish(turn, &marotte.TurnResult{})
	step("a finish", false)
	if !reg.tryReserveIdleNow("c1", marotte.TurnSourcePrompt) {
		t.Fatal("Setup: the idle chat refused a reservation")
	}
	step("a reservation", true)
	reg.releaseHeld("c1")
	step("a reservation released", false)

	openTestTurn(t, reg, "c1")
	before := minted(reg)
	reg.forget("c1")
	if minted(reg) <= before {
		t.Error("forget of a live chat minted nothing, so its end states idle below the life's own open")
	}
}

func TestLiveRev_TheRevisionsOfTwoRegistriesAreNeverOneEpoch(t *testing.T) {
	t.Parallel()
	a, b := newTurnRegistry(nopTurnRecords{}), newTurnRegistry(nopTurnRecords{})
	if a.revEpoch == b.revEpoch {
		t.Errorf("two registries share epoch %q: a restarted process's low revisions would be refused", a.revEpoch)
	}
}

// A chat with no lifecycle answers idle at the counter it read first, and any later open mints above it.
func TestLiveRev_ThePageOfAChatWithNoLifecycleAnswersTheCounter(t *testing.T) {
	t.Parallel()
	reg := newTurnRegistry(nopTurnRecords{})
	openTestTurn(t, reg, "other")
	c := minted(reg)

	live, rev := reg.liveAt("c1")
	if live || rev.N.Uint64() != c || rev.Epoch != reg.revEpoch {
		t.Fatalf("a chat with no lifecycle reads (%v, %+v), want (false, {%s %d})", live, rev, reg.revEpoch, c)
	}
	openTestTurn(t, reg, "c1")
	if live, now := reg.liveAt("c1"); !live || now.N.Uint64() <= c {
		t.Errorf("an open after the read answers (%v, %+v), want busy above %d", live, now, c)
	}
}

// An idle chat's page answers at the counter it read, not at its own last mint: a client holding an older life's busy
// at a higher revision than a new life has minted takes the page's idle.
func TestLiveRev_TheIdlePageOfALifecycleAnswersAtLeastTheCounter(t *testing.T) {
	t.Parallel()
	reg := newTurnRegistry(nopTurnRecords{})
	reg.testLifecycle("fresh")
	reg.finish(openTestTurn(t, reg, "done"), &marotte.TurnResult{})
	openTestTurn(t, reg, "other")
	c := minted(reg)

	for _, id := range []marotte.ChatID{"fresh", "done"} {
		if live, rev := reg.liveAt(id); live || rev.N.Uint64() != c {
			t.Errorf("idle %s reads (%v, %+v), want (false, N %d)", id, live, rev, c)
		}
	}
}

// A turn outliving forget finalizes on the dropped lifecycle; a new life opened at the id meanwhile is untouched.
func TestLiveRev_AnOldLifesFinishAfterANewLifeOpensPublishesNoIdle(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	reg := h.coord.turns
	var idles atomic.Int32
	prev := reg.onIdle
	reg.onIdle = func(id marotte.ChatID, rev marotte.LiveRev) {
		idles.Add(1)
		prev(id, rev)
	}
	old := openTestTurn(t, reg, "c1")
	reg.forget("c1")
	openTestTurn(t, reg, "c1")
	idles.Store(0)
	before := len(eventsOfType(h, marotte.EventTurnIdle))

	reg.finish(old, &marotte.TurnResult{})

	if n := idles.Load(); n != 0 {
		t.Errorf("the old life's finish ran onIdle %d times; it acts on the new life by chat id", n)
	}
	if got := len(eventsOfType(h, marotte.EventTurnIdle)); got != before {
		t.Errorf("the old life's finish published %d turn_idle frames over the new life", got-before)
	}
	if !reg.live("c1") {
		t.Error("the new life reads idle after the old life's finish")
	}
}

// forget states the end of a live life as idle, above everything the life minted.
func TestLiveRev_ForgetOfALiveChatPublishesIdleAboveItsOpen(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	opened := openRev(t, h, "c1")

	h.coord.turns.forget("c1")

	idle := lastIdleRev(t, h, "c1")
	if idle.Epoch != opened.Epoch || idle.N <= opened.N {
		t.Errorf("forget's turn_idle carries %+v, want above the open's %+v", idle, opened)
	}
}

// openRev opens a prompt turn through the coordinator and returns the live_rev its turn_opened carried.
func openRev(t *testing.T, h *Runtime, chatID marotte.ChatID) marotte.LiveRev {
	t.Helper()
	if _, err := h.coord.openTurnNow(t.Context(), chatID, command.TurnOpen{
		Source: marotte.TurnSourcePrompt, Prompt: &marotte.EntryPrompt{ID: "m-" + string(chatID), Text: "prompt"},
		Init: func(c *marotte.Chat) { c.Name = "test chat" },
	}); err != nil {
		t.Fatalf("Setup: OpenTurn: %v", err)
	}
	frames := eventsOfType(h, marotte.EventTurnOpened)
	if len(frames) == 0 {
		t.Fatal("the open published no turn_opened")
	}
	var p marotte.TurnOpenedPayload
	if err := json.Unmarshal(frames[len(frames)-1].Payload, &p); err != nil {
		t.Fatalf("decode turn_opened: %v", err)
	}
	if p.LiveRev == nil {
		t.Fatal("the registry's turn_opened carries no live_rev")
	}
	return *p.LiveRev
}

func lastIdleRev(t *testing.T, h *Runtime, chatID marotte.ChatID) marotte.LiveRev {
	t.Helper()
	var last *bufferedEvent
	for _, e := range eventsOfType(h, marotte.EventTurnIdle) {
		if e.ChatID == string(chatID) {
			last = &e
		}
	}
	if last == nil {
		t.Fatalf("no turn_idle was published for %s", chatID)
	}
	var p marotte.TurnIdlePayload
	if err := json.Unmarshal(last.Payload, &p); err != nil {
		t.Fatalf("decode turn_idle: %v", err)
	}
	return p.LiveRev
}

// The turn that opens and fails at once: busy at its open's revision, idle at its finish's.
func TestLiveRev_AnOpenThatFailsAtOnceStatesBusyThenIdleAbove(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	opened := openRev(t, h, "c1")
	turns := h.coord.turns.openTurnIDs("c1")
	if len(turns) == 0 {
		t.Fatal("Setup: the opened turn is not in the registry")
	}

	for _, turn := range turns {
		h.coord.turns.finish(turn, &marotte.TurnResult{Stop: marotte.StopReasonRefusal})
	}

	if opened.Epoch != h.coord.turns.revEpoch || opened.N == 0 {
		t.Errorf("turn_opened carries %+v, want a revision of epoch %s", opened, h.coord.turns.revEpoch)
	}
	if idle := lastIdleRev(t, h, "c1"); idle.Epoch != opened.Epoch || idle.N <= opened.N {
		t.Errorf("turn_idle carries %+v, want above the open's %+v", idle, opened)
	}
}

// A chat finishing after the walk read its floor is listed, idle, at its finish's revision: omitting it would state
// it idle at the floor, below the busy statement its open carried.
func TestLiveRev_AChatFinishingDuringTheHandshakeWalkIsListedIdleAtItsFinish(t *testing.T) {
	t.Parallel()
	reg := newTurnRegistry(nopTurnRecords{})
	turn := openTestTurn(t, reg, "c1")
	openTestTurn(t, reg, "c2")
	var once sync.Once
	reg.busyWalkHook = func() { once.Do(func() { reg.finish(turn, &marotte.TurnResult{}) }) }

	busy, at := reg.busyState()

	_, finished := reg.liveAt("c1")
	rows := map[marotte.ChatID]marotte.BusyChat{}
	for _, b := range busy {
		rows[b.Chat] = b
	}
	got, ok := rows["c1"]
	if !ok {
		t.Fatalf("the chat that finished during the walk is omitted, so it reads idle at %+v; rows %+v", at, busy)
	}
	if got.Live || got.LiveRev != finished || got.LiveRev.N <= at.N {
		t.Errorf("c1 is listed %+v, want idle at its finish %+v above the floor %+v", got, finished, at)
	}
	if b := rows["c2"]; !b.Live || b.LiveRev.Epoch != reg.revEpoch {
		t.Errorf("the busy chat is listed %+v, want busy in epoch %s", b, reg.revEpoch)
	}
}

func TestConnect_StatesBusyRowsWithRevisionsAndAFloor(t *testing.T) {
	t.Parallel()
	rt := newBudgetRuntime(t)
	ids := busyChatsWithHugeTurns(t, rt, 2)

	p := connectPayload(t, rt, "")

	if !p.BusyStated || p.BusyRev.Epoch != rt.coord.turns.revEpoch {
		t.Fatalf("connected states %v at %+v, want stated in epoch %s", p.BusyStated, p.BusyRev, rt.coord.turns.revEpoch)
	}
	rows := map[marotte.ChatID]marotte.BusyChat{}
	for _, b := range p.Busy {
		rows[b.Chat] = b
	}
	for _, id := range ids {
		if b, ok := rows[id]; !ok || !b.Live || b.LiveRev.Epoch != p.BusyRev.Epoch || b.LiveRev.N == 0 {
			t.Errorf("busy chat %s is listed %+v (present %v)", id, b, ok)
		}
	}
}

func TestConnect_AnUnstatedHandshakeStillCarriesItsFloor(t *testing.T) {
	t.Parallel()
	rt := newBudgetRuntime(t)
	for i := range maxBusyChats + 1 {
		id := marotte.ChatID("c-rev-" + string(rune('a'+i%26)) + string(rune('a'+i/26)))
		if !rt.coord.tryReserveNow(id, marotte.TurnSourcePrompt) {
			t.Fatalf("chat %q refused a reservation", id)
		}
	}

	p := connectPayload(t, rt, "")

	if p.BusyStated || len(p.Busy) != 0 {
		t.Errorf("an over-cap handshake states %v with %d rows", p.BusyStated, len(p.Busy))
	}
	if p.BusyRev.Epoch != rt.coord.turns.revEpoch || p.BusyRev.N == 0 {
		t.Errorf("an unstated handshake carries busy_rev %+v, want the floor of epoch %s", p.BusyRev, rt.coord.turns.revEpoch)
	}
}
