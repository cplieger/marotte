package bridge

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

const detachLoadID = "sess_11111111-2222-4333-8444-555555555555"

type loadResult struct {
	s   *Session
	err error
}

// startLoad runs a LoadSession whose consumer reads nothing until the door returns, and returns the session/load
// frame the engine wrote.
func startLoad(t *testing.T, k *fakeKAS) (<-chan loadResult, wireFrame) {
	t.Helper()
	done := make(chan loadResult, 1)
	go func() {
		s, err := k.e.LoadSession(context.Background(),
			&marotte.SessionOpts{Role: marotte.SessionRoleChat, SessionID: detachLoadID}, nil)
		done <- loadResult{s, err}
	}()
	return done, k.nextMethod(methodSessionLoad)
}

// finishLoad answers the load and every door call after it until LoadSession returns.
func finishLoad(t *testing.T, k *fakeKAS, done <-chan loadResult, load wireFrame) loadResult {
	t.Helper()
	k.reply(load.ID, map[string]any{})
	for {
		select {
		case r := <-done:
			return r
		case f := <-k.frames:
			if f.ID != nil && f.Method != "" {
				k.reply(f.ID, map[string]any{})
			}
		case <-time.After(3 * time.Second):
			t.Fatal("LoadSession did not return")
		}
	}
}

func replayFrame(id string) map[string]any {
	return map[string]any{"sessionId": id, "update": map[string]any{
		"sessionUpdate": "agent_message_chunk", "_meta": map[string]any{"kiro": map[string]any{"replay": true}},
	}}
}

// A lane that overflows with live frames while session/load runs fails the door: a chat must never hold a session
// whose frames were dropped, and the id stays free for the next load.
func TestLoadSession_ALaneOverflowDuringTheDoorFailsTheLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shrinkLanes(t, 4, 8)
		k := newFakeKAS(t)
		done, load := startLoad(t, k)
		// One more than the cap: the pump holds the first frame outside the queue.
		for range laneHardCap + 2 {
			k.notify(marotte.MethodSessionUpdate, map[string]any{"sessionId": detachLoadID})
		}
		// Wait for the overflow before the reply, as KAS replies only after the frames it sent first.
		k.notify("_test/after", map[string]any{"sessionId": detachLoadID})
		for after := false; !after; {
			select {
			case n := <-k.e.EngineNotifCh():
				after = n.Msg.Method == "_test/after"
			case <-time.After(3 * time.Second):
				t.Fatal("a frame naming the overflowed session never reached the engine lane")
			}
		}
		r := finishLoad(t, k, done, load)
		if !errors.Is(r.err, marotte.ErrSessionDetached) {
			t.Fatalf("LoadSession = (%v, %v), want ErrSessionDetached: the chat was handed a session whose lane was cut "+
				"loose, so its next turn hangs", r.s, r.err)
		}
		k.e.lanesMu.Lock()
		_, held := k.e.sessions[detachLoadID]
		k.e.lanesMu.Unlock()
		if held {
			t.Error("the failed door left the id in the lane table, so the next load of it is refused")
		}
	})
}

// A replay longer than the hard cap reaches a consumer that reads nothing until the door returns: replayed frames
// are history the load asked for, not a backlog of live traffic.
func TestLoadSession_AReplayBeyondTheCapIsDeliveredWhole(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shrinkLanes(t, 4, 8)
		k := newFakeKAS(t)
		done, load := startLoad(t, k)
		const frames = 50
		for range frames {
			k.notify(marotte.MethodSessionUpdate, replayFrame(detachLoadID))
		}
		r := finishLoad(t, k, done, load)
		if r.err != nil {
			t.Fatalf("LoadSession: %v: a replay of %d frames over a cap of %d cut the session loose", r.err, frames, laneHardCap)
		}
		if got := len(drain(r.s.NotifCh(), 500*time.Millisecond)); got != frames {
			t.Errorf("the consumer got %d replayed frames, want %d", got, frames)
		}
	})
}

// Live frames still count against the cap while replayed ones are queued beside them.
func TestLane_LiveFramesStillOverflowBesideAReplay(t *testing.T) {
	shrinkLanes(t, 4, 8)
	l := newLane()
	for range 20 {
		if got := l.push(&marotte.RPCResponse{Method: marotte.MethodSessionUpdate}, true); got == refusedFull {
			t.Fatal("a replayed frame was refused as a full lane")
		}
	}
	refused := 0
	for range laneHardCap + 2 {
		if l.push(&marotte.RPCResponse{Method: marotte.MethodSessionUpdate}, false) == refusedFull {
			refused++
		}
	}
	// With no consumer the pump holds a replayed frame, so exactly laneHardCap live frames fit beside the replay.
	if refused != 2 {
		t.Errorf("%d of %d live frames were refused beside a replay, want 2 over a cap of %d", refused, laneHardCap+2,
			laneHardCap)
	}
	l.detach()
}

// A close asked during a load whose lane then overflows still reaches kiro-cli: the chat let go of the session, so
// the door releases what KAS loaded rather than leaving it held.
func TestLoadSession_ACloseDuringAnOverflowedDoorStillReleases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shrinkLanes(t, 4, 8)
		k := newFakeKAS(t)
		done := make(chan loadResult, 1)
		attached := make(chan *Session, 1)
		go func() {
			s, err := k.e.LoadSession(context.Background(),
				&marotte.SessionOpts{Role: marotte.SessionRoleChat, SessionID: detachLoadID},
				func(s *Session) error { attached <- s; return nil })
			done <- loadResult{s, err}
		}()
		load := k.nextMethod(methodSessionLoad)
		(<-attached).Release()
		for range laneHardCap + 2 {
			k.notify(marotte.MethodSessionUpdate, map[string]any{"sessionId": detachLoadID})
		}
		k.notify("_test/after", map[string]any{"sessionId": detachLoadID})
		for after := false; !after; {
			select {
			case n := <-k.e.EngineNotifCh():
				after = n.Msg.Method == "_test/after"
			case <-time.After(3 * time.Second):
				t.Fatal("a frame naming the overflowed session never reached the engine lane")
			}
		}
		k.reply(load.ID, map[string]any{})
		closed := false
		for r := (loadResult{}); !closed || r.err == nil; {
			select {
			case r = <-done:
				if !errors.Is(r.err, marotte.ErrChatClosedDuringCall) {
					t.Fatalf("LoadSession = (%v, %v), want ErrChatClosedDuringCall", r.s, r.err)
				}
			case f := <-k.frames:
				closed = closed || f.Method == methodSessionClose
				if f.ID != nil && f.Method != "" {
					k.reply(f.ID, map[string]any{})
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("no session/close reached kiro-cli (door returned: %v): the asked release was dropped", r.err != nil)
			}
		}
	})
}
