package agent

// The steer record, driven through the calls the frames and commands make. KAS's buffer cannot be read back and
// its cursor does not rewind on a clear (kirodotdev/Kiro#11449).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// steerSpy captures what the record owes once its lock is released.
type steerSpy struct {
	notes  map[string]*marotte.EntrySteer
	frames []marotte.SteerQueuedPayload
	jobs   []command.SteerJob
	mu     sync.Mutex
}

func (s *steerSpy) note(id string) *marotte.EntrySteer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notes[id]
}

func (s *steerSpy) takeJobs() []command.SteerJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.jobs
	s.jobs = nil
	return out
}

func (s *steerSpy) framesFor(key string) []marotte.SteerQueuedPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []marotte.SteerQueuedPayload
	for _, f := range s.frames {
		if f.SteerID == key {
			out = append(out, f)
		}
	}
	return out
}

type steerHarness struct {
	fatalf func(string, ...any)
	h      *Runtime
	recs   *steerRecords
	spy    *steerSpy
	chat   marotte.ChatID
	q      steerQueue
	turn   int
}

func newSteerHarness(t *testing.T) *steerHarness {
	t.Helper()
	h, _, _ := newTestHub(t)
	return harnessOn(h, "c1", t.Fatalf)
}

// harnessOn rewires the hub's record to a spy, so jobs run only when a test says.
func harnessOn(h *Runtime, chat marotte.ChatID, fatalf func(string, ...any)) *steerHarness {
	spy := &steerSpy{notes: map[string]*marotte.EntrySteer{}}
	recs := h.bus.steers
	recs.note = func(_ context.Context, _ marotte.ChatID, id string, steer *marotte.EntrySteer) {
		spy.mu.Lock()
		spy.notes[id] = steer
		spy.mu.Unlock()
	}
	recs.broadcast = func(e marotte.ServerEvent) {
		if p, ok := e.Payload.(marotte.SteerQueuedPayload); ok {
			spy.mu.Lock()
			spy.frames = append(spy.frames, p)
			spy.mu.Unlock()
		}
	}
	recs.runJob = func(j command.SteerJob) {
		spy.mu.Lock()
		spy.jobs = append(spy.jobs, j)
		spy.mu.Unlock()
	}
	recs.promptHeld = func(marotte.ChatID) bool { return false }
	return &steerHarness{fatalf: fatalf, h: h, recs: recs, spy: spy, chat: chat, q: h.steerQueue}
}

var promptHolder = command.SteerHolder{Held: true, PromptClass: true, Live: true}

func (s *steerHarness) bind() {
	s.turn++
	s.recs.turnBound(s.chat, "t-"+string(rune('0'+s.turn)))
}

func (s *steerHarness) endTurn() {
	s.recs.turnEnded(s.chat, command.SteerTurnEnd{TurnID: s.turnID(), Source: marotte.TurnSourcePrompt})
}

// kas folds each send the way KAS answers it: steering_queued, then the reply.
func (s *steerHarness) kas(sends []command.SteerSend) {
	for _, snd := range sends {
		s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: snd.ID, Text: snd.Text, Origin: marotte.SteerOriginUser})
		s.q.SteerSent(s.chat, snd, command.SteerHeld)
	}
}

func (s *steerHarness) steer(key, text string) {
	sends, refuse := s.q.RouteSteer(s.chat, key, text, nil, promptHolder)
	if refuse != "" {
		s.fatalf("RouteSteer(%s) refused %q", key, refuse)
	}
	s.kas(sends)
}

// kasHolds is every id KAS's buffer holds for the chat, the reply a clear gives.
func (s *steerHarness) kasHolds() []string {
	s.recs.mu.Lock()
	defer s.recs.mu.Unlock()
	rec := s.recs.chats[s.chat]
	if rec == nil {
		return nil
	}
	var ids []string
	rec.live(func(w *dockRow) {
		if w.state.inKAS() && !slices.Contains(ids, w.kasID) {
			ids = append(ids, w.kasID)
		}
	})
	for _, o := range rec.others {
		ids = append(ids, o.SteerID)
	}
	return ids
}

// clearKAS is a landed clear: KAS's cleared frame, then its reply's ids.
func (s *steerHarness) clearKAS() []string {
	ids := s.kasHolds()
	if len(ids) > 0 {
		s.recs.SteerCleared(s.chat, ids)
	}
	return ids
}

func (s *steerHarness) remove(key string) (res command.SteerOpResult, needsClear bool, refuse string) {
	op := "op-" + key
	needsClear, refuse = s.q.BeginRemove(s.chat, key, op)
	if refuse != "" || !needsClear {
		return res, needsClear, refuse
	}
	return s.q.RemoveCleared(s.chat, op, s.clearKAS(), true), true, ""
}

func (s *steerHarness) resubmit(key string, res command.SteerOpResult) {
	if res.Resend != nil {
		s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: res.Resend.ID, Text: res.Resend.Text, Origin: marotte.SteerOriginUser})
		s.q.OpSent(s.chat, "op-"+key, *res.Resend, command.SteerHeld)
	}
	s.q.EndOp(s.chat, "op-"+key)
}

func (s *steerHarness) look(fn func(rec *steerRecord)) {
	s.recs.mu.Lock()
	defer s.recs.mu.Unlock()
	if rec := s.recs.chats[s.chat]; rec != nil {
		fn(rec)
	}
}

func (s *steerHarness) channel() (c channelState) {
	s.look(func(rec *steerRecord) { c = rec.channel })
	return c
}

func (s *steerHarness) turnID() (id string) {
	s.look(func(rec *steerRecord) { id = rec.turnID })
	return id
}

func (s *steerHarness) probe() (id string) {
	s.look(func(rec *steerRecord) { id = rec.probe })
	return id
}

// state answers a row's state, or rowRead with ok false once it is gone.
func (s *steerHarness) state(key string) (st rowState, ok bool) {
	s.look(func(rec *steerRecord) {
		if w := rec.row(key); w != nil {
			st, ok = w.state, true
		}
	})
	return st, ok
}

func (s *steerHarness) kasID(key string) (id string) {
	s.look(func(rec *steerRecord) {
		if w := rec.row(key); w != nil {
			id = w.kasID
		}
	})
	return id
}

func (s *steerHarness) mustState(key string, want rowState) {
	if got, ok := s.state(key); !ok || got != want {
		s.fatalf("row %s state = %v (live %v), want %v", key, got, ok, want)
	}
}

// The tables, cell by cell: each line is one event, columns in state order. A cell
// that changes here is a change to what the record does.
var wantChannelRules = [nSteerEvents][nChannelStates]chanRule{
	evBind:          {cOpen, cImpossible, cImpossible, cImpossible},
	evSteer:         {cKeep, cKeep, cProbing, cKeep},
	evDeleteQueued:  {cKeep, cResubmit, cResubmit, cResubmit},
	evDeleteWaiting: {cImpossible, cKeep, cImpossible, cOwed},
	evDeleteIdle:    {cKeep, cKeep, cKeep, cKeep},
	evDiscard:       {cKeep, cUnconfirmed, cUnconfirmed, cUnconfirmed},
	evInjectedProbe: {cKeep, cImpossible, cImpossible, cOpen},
	evInjectedOther: {cKeep, cKeep, cKeep, cKeep},
	evAckProbe:      {cKeep, cImpossible, cImpossible, cOwed},
	evTurnEnd:       {cNone, cNone, cNone, cNone},
	evTurnDeath:     {cNone, cNone, cNone, cNone},
	evForeignClear:  {cKeep, cOwed, cKeep, cOwed},
	evTeardown:      {cNone, cNone, cNone, cNone},
	evRefused:       {cKeep, cUnconfirmed, cKeep, cUnconfirmed},
	evPostLoadClear: {cKeep, cImpossible, cImpossible, cImpossible},
	evJobWake:       {cKeep, cFlush, cKeep, cFlush},
	evBlocked:       {cKeep, cKeep, cKeep, cOwed},
}

// Columns: parked, queued, outstanding, waiting, cleared, unsent. The terminal
// states keep every event.
var wantRowRules = [nSteerEvents][rowRead]rowRule{
	evBind:          {rKeep, rKeep, rKeep, rKeep, rKeep, rKeep},
	evSteer:         {rRoute, rKeep, rKeep, rRoute, rRoute, rKeep},
	evDeleteQueued:  {rKeep, rResubmit, rResubmit, rJoinProbe, rJoinProbe, rKeep},
	evDeleteWaiting: {rKeep, rKeep, rKeep, rDeleted, rKeep, rKeep},
	evDeleteIdle:    {rDeleted, rKeep, rKeep, rKeep, rDeleted, rDeleted},
	evDiscard:       {rDiscarded, rDiscarded, rDiscarded, rDiscarded, rDiscarded, rDiscarded},
	evInjectedProbe: {rKeep, rKeep, rRead, rKeep, rKeep, rKeep},
	evInjectedOther: {rKeep, rRead, rImpossible, rKeep, rKeep, rRead},
	evAckProbe:      {rKeep, rKeep, rRead, rJoinProbe, rKeep, rKeep},
	evTurnEnd:       {rCollect, rCollect, rCollect, rCollect, rCollect, rKeep},
	evTurnDeath:     {rCollect, rCollect, rCollect, rCollect, rCollect, rKeep},
	evForeignClear:  {rKeep, rCleared, rCleared, rKeep, rKeep, rKeep},
	evTeardown:      {rDrop, rDrop, rDrop, rDrop, rDrop, rDrop},
	evRefused:       {rImpossible, rCleared, rCleared, rCleared, rKeep, rKeep},
	evPostLoadClear: {rKeep, rPark, rImpossible, rImpossible, rKeep, rKeep},
	evJobWake:       {rKeep, rKeep, rKeep, rRoute, rKeep, rKeep},
	evBlocked:       {rImpossible, rBlocked, rBlocked, rKeep, rKeep, rKeep},
}

func TestSteerTables_EveryCellIsTheRatifiedOne(t *testing.T) {
	t.Parallel()
	for ev := range nSteerEvents {
		for c := range nChannelStates {
			if got, want := channelRule(c, ev), wantChannelRules[ev][c]; got != want || want == cUnhandled {
				t.Errorf("channelRule(%d, E%d) = %d, want %d", c, ev, got, want)
			}
		}
		for s := range nRowStates {
			want := rKeep
			if !s.terminal() {
				want = wantRowRules[ev][s]
			}
			if got := rowRuleFor(s, ev); got != want || want == rUnhandled {
				t.Errorf("rowRuleFor(%v, E%d) = %d, want %d", s, ev, got, want)
			}
		}
	}
}

// probeSent is a chat in PROBING: steer-a deleted, steer-b the outstanding probe.
func probeSent(s *steerHarness) command.SteerOpResult {
	s.bind()
	s.steer("steer-a", "a")
	s.steer("steer-b", "b")
	res, _, _ := s.remove("steer-a")
	s.resubmit("steer-a", res)
	return res
}

// Each transition the tables name, driven through the production fold or command
// that applies it, with the row and channel it must leave. rowDone means the row
// left the dock.
func TestSteerTables_TheFoldsApplyTheirCells(t *testing.T) {
	t.Parallel()
	cases := []struct {
		run     func(s *steerHarness)
		name    string
		key     string
		row     rowState
		channel channelState
	}{
		{name: "E0 NONE binds OPEN", key: "steer-a", row: rowQueued, channel: chanOpen, run: func(s *steerHarness) {
			s.q.RouteSteer(s.chat, "steer-a", "a", nil, promptHolder)
			s.bind()
		}},
		{name: "E0 in OPEN ends the old turn first", key: "steer-a", row: rowQueued, channel: chanOpen, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			s.bind()
			if jobs := s.spy.takeJobs(); len(jobs) != 1 || len(s.q.Ends(s.chat)) != 0 {
				s.fatalf("jobs = %+v, want the discarded turn's rows settled with one flush", jobs)
			}
		}},
		{name: "E1 OPEN sends as itself", key: "steer-a", row: rowQueued, channel: chanOpen, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
		}},
		{name: "E1 UNCONFIRMED becomes the probe", key: "steer-c", row: rowOutstanding, channel: chanProbing, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			res, _, _ := s.remove("steer-a")
			s.resubmit("steer-a", res)
			s.steer("steer-c", "c")
		}},
		{name: "E1 PROBING waits", key: "steer-c", row: rowWaiting, channel: chanProbing, run: func(s *steerHarness) {
			probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
		}},
		{name: "E1 routes a cleared row again", key: "steer-a", row: rowOutstanding, channel: chanProbing, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			s.recs.SteerCleared(s.chat, []string{"steer-a"})
			s.q.RouteSteer(s.chat, "steer-a", "a", nil, promptHolder)
		}},
		{name: "E2 OPEN resubmits the kept row", key: "steer-b", row: rowOutstanding, channel: chanProbing, run: func(s *steerHarness) {
			probeSent(s)
		}},
		{name: "E2 OPEN with nothing kept", key: "steer-a", row: rowDone, channel: chanUnconfirmed, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			res, _, _ := s.remove("steer-a")
			s.resubmit("steer-a", res)
		}},
		{name: "E2 NONE resends unbound", key: "steer-b", row: rowQueued, channel: chanNone, run: func(s *steerHarness) {
			s.steer("steer-a", "a")
			s.steer("steer-b", "b")
			res, _, _ := s.remove("steer-a")
			s.resubmit("steer-a", res)
		}},
		{name: "E3 deletes the last owed waiter", key: "steer-c", row: rowDone, channel: chanUnconfirmed, run: func(s *steerHarness) {
			res := probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
			s.recs.SteerForgotten(s.chat, []string{res.Resend.ID})
			s.spy.takeJobs()
			s.remove("steer-c")
		}},
		{name: "E4 resubmits waiting rows as a new probe", key: "steer-c", row: rowOutstanding, channel: chanProbing, run: func(s *steerHarness) {
			old := probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
			res, _, _ := s.remove("steer-b")
			s.resubmit("steer-b", res)
			if res.Resend == nil || res.Resend.ID == old.Resend.ID {
				s.fatalf("resend = %+v, want a fresh probe", res.Resend)
			}
		}},
		{name: "E5 deletes an unsent row", key: "steer-a", row: rowDone, channel: chanNone, run: func(s *steerHarness) {
			s.q.RouteSteer(s.chat, "steer-a", "a", nil, command.SteerHolder{Held: true, PromptClass: true})
			s.q.RouteSteer(s.chat, "steer-a", "a", nil, command.SteerHolder{})
			s.remove("steer-a")
		}},
		{name: "E6 discards and leaves UNCONFIRMED", key: "steer-a", row: rowDone, channel: chanUnconfirmed, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			s.q.BeginDiscard(s.chat, "op-d")
			s.clearKAS()
			s.q.DiscardCleared(s.chat, "op-d", true)
		}},
		{name: "E7 reads the probe and opens", key: "steer-b", row: rowDone, channel: chanOpen, run: func(s *steerHarness) {
			res := probeSent(s)
			s.recs.SteerRead(s.chat, res.Resend.ID)
		}},
		{name: "E7 leaves a waiter for the flush", key: "steer-c", row: rowWaiting, channel: chanOpen, run: func(s *steerHarness) {
			res := probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
			s.recs.SteerRead(s.chat, res.Resend.ID)
		}},
		{name: "E8 reads a queued row", key: "steer-a", row: rowDone, channel: chanOpen, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			s.recs.SteerRead(s.chat, "steer-a")
		}},
		{name: "E8 reads a re-injected copy", key: "steer-a", row: rowDone, channel: chanNone, run: func(s *steerHarness) {
			s.steer("steer-a", "a")
			s.recs.bridgeGone(s.chat)
			s.recs.SteerRead(s.chat, "steer-a")
		}},
		{name: "E9 owes the waiters a probe", key: "steer-c", row: rowWaiting, channel: chanProbing, run: func(s *steerHarness) {
			res := probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
			s.recs.SteerForgotten(s.chat, []string{res.Resend.ID})
			if s.probe() != "" || len(s.spy.takeJobs()) != 1 {
				s.fatalf("probe = %q, want an owed probe and its job", s.probe())
			}
		}},
		{name: "E9 with no waiter", key: "steer-b", row: rowDone, channel: chanUnconfirmed, run: func(s *steerHarness) {
			res := probeSent(s)
			s.recs.SteerForgotten(s.chat, []string{res.Resend.ID})
		}},
		{name: "E10 collects and closes", key: "steer-a", row: rowQueued, channel: chanNone, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			s.endTurn()
			if ends := s.q.Ends(s.chat); len(ends) != 1 || !slices.Equal(rowKeys(s, ends[0].Owner), []string{"steer-a"}) {
				s.fatalf("ends = %+v, want steer-a collected", ends)
			}
		}},
		{name: "E10b collects and owes the post-load clear", key: "steer-a", row: rowQueued, channel: chanNone, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			s.recs.turnEnded(s.chat, command.SteerTurnEnd{TurnID: s.turnID(), BridgeDeath: true, Source: marotte.TurnSourcePrompt})
			if !s.recs.needsPostLoadClear(s.chat) {
				s.fatalf("a dead buffer's row does not owe the post-load clear")
			}
		}},
		{name: "E11 OPEN clears and confirms nothing", key: "steer-a", row: rowCleared, channel: chanUnconfirmed, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			s.recs.SteerCleared(s.chat, []string{"steer-a"})
		}},
		{name: "E11 PROBING owes the waiters a probe", key: "steer-c", row: rowWaiting, channel: chanProbing, run: func(s *steerHarness) {
			res := probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
			s.recs.SteerCleared(s.chat, []string{res.Resend.ID})
			if s.probe() != "" {
				s.fatalf("probe = %q, want owed", s.probe())
			}
		}},
		{name: "E11 NONE with nothing held unsends", key: "steer-a", row: rowUnsent, channel: chanNone, run: func(s *steerHarness) {
			s.steer("steer-a", "a")
			s.recs.SteerCleared(s.chat, []string{"steer-a"})
		}},
		{name: "E14 drops every row", key: "steer-a", row: rowDone, channel: chanNone, run: func(s *steerHarness) {
			s.bind()
			s.steer("steer-a", "a")
			s.recs.beginTeardown(s.chat, nil)
		}},
		{name: "E15 OPEN clears the refused row", key: "steer-a", row: rowCleared, channel: chanUnconfirmed, run: func(s *steerHarness) {
			s.bind()
			sends, _ := s.q.RouteSteer(s.chat, "steer-a", "a", nil, promptHolder)
			s.q.SteerSent(s.chat, sends[0], command.SteerDropped)
		}},
		{name: "E15 PROBING clears the probe and its waiters", key: "steer-c", row: rowCleared, channel: chanUnconfirmed, run: func(s *steerHarness) {
			res := probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
			s.q.SteerSent(s.chat, *res.Resend, command.SteerDropped)
		}},
		{name: "E16 leaves the row where KAS may hold it", key: "steer-a", row: rowQueued, channel: chanOpen, run: func(s *steerHarness) {
			s.bind()
			sends, _ := s.q.RouteSteer(s.chat, "steer-a", "a", nil, promptHolder)
			s.q.SteerSent(s.chat, sends[0], command.SteerUnknown)
		}},
		{name: "E19 OPEN retires the blocked row and stays OPEN", key: "steer-a", row: rowDone, channel: chanOpen, run: func(s *steerHarness) {
			s.bind()
			sends, _ := s.q.RouteSteer(s.chat, "steer-a", "a", nil, promptHolder)
			s.q.SteerSent(s.chat, sends[0], command.SteerBlocked)
		}},
		{name: "E17 parks a row sent during the wait", key: "steer-b", row: rowParked, channel: chanNone, run: func(s *steerHarness) {
			s.steer("steer-a", "a")
			s.recs.bridgeGone(s.chat)
			s.steer("steer-b", "b")
			s.q.PostLoadCleared(s.chat, []string{"steer-a", "steer-b"}, true)
		}},
		{name: "E18 OPEN flushes a waiter as itself", key: "steer-c", row: rowQueued, channel: chanOpen, run: func(s *steerHarness) {
			res := probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
			s.recs.SteerRead(s.chat, res.Resend.ID)
			s.kas(s.q.PlanFlush(s.chat))
		}},
		{name: "E18 PROBING sends the owed probe", key: "steer-c", row: rowOutstanding, channel: chanProbing, run: func(s *steerHarness) {
			res := probeSent(s)
			s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
			s.recs.SteerForgotten(s.chat, []string{res.Resend.ID})
			s.kas(s.q.PlanFlush(s.chat))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newSteerHarness(t)
			tc.run(s)

			got, live := s.state(tc.key)
			switch {
			case tc.row == rowDone && live:
				t.Errorf("row %s = %v, want it gone", tc.key, got)
			case tc.row != rowDone && (!live || got != tc.row):
				t.Errorf("row %s = %v (live %v), want %v", tc.key, got, live, tc.row)
			}
			if s.channel() != tc.channel {
				t.Errorf("channel = %d, want %d", s.channel(), tc.channel)
			}
		})
	}
}

// rowKeys are the keys of the unread rows that owner holds, lead first, then in arrival order.
func rowKeys(s *steerHarness, owner string) (keys []string) {
	s.q.do(s.chat, func(rec *steerRecord, _ *steerFx) {
		rows := rec.owned(owner)
		sortLeadFirst(rows, rec.lead)
		for _, w := range rows {
			if w.state != rowRead {
				keys = append(keys, w.key)
			}
		}
	})
	return keys
}

// After a clear KAS's cursor sits past every id it ever held, so the first steer
// is ONE probe whose read is observed; the steers behind it wait for that read and
// then go out as themselves.
func TestSteerRecords_AfterAClearTheFirstSendIsOneProbe(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	res, needsClear, refuse := s.remove("steer-a")
	if refuse != "" || !needsClear {
		t.Fatalf("remove = %q %v, want a clear", refuse, needsClear)
	}
	if res.Resend == nil || !slices.Equal(res.Resend.Keys, []string{"steer-b"}) {
		t.Fatalf("resend = %+v, want steer-b alone as the probe", res.Resend)
	}
	s.resubmit("steer-a", res)
	probe := res.Resend.ID
	if s.probe() != probe || s.channel() != chanProbing {
		t.Fatalf("channel = %v probe %q, want PROBING on %q", s.channel(), s.probe(), probe)
	}

	sends, _ := s.q.RouteSteer(s.chat, "steer-c", "third", nil, promptHolder)
	if len(sends) != 0 {
		t.Errorf("a steer behind an outstanding probe went out: %+v", sends)
	}
	s.mustState("steer-c", rowWaiting)

	s.recs.SteerRead(s.chat, probe)
	if s.channel() != chanOpen {
		t.Errorf("channel after the probe's read = %v, want OPEN", s.channel())
	}
	if jobs := s.spy.takeJobs(); len(jobs) != 1 {
		t.Fatalf("jobs after the read = %+v, want one flush", jobs)
	}
	flush := s.q.PlanFlush(s.chat)
	if len(flush) != 1 || flush[0].ID != "steer-c" {
		t.Errorf("flush = %+v, want steer-c as itself", flush)
	}
}

// A probe never read before its turn ended leaves its rows for the turn end, and a
// read that arrives after that is a fact the turn end's job reads, not a reason to
// reopen a channel that no longer exists.
func TestSteerRecords_ALateProbeReadInNoneIsAFactOnly(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	res, _, _ := s.remove("steer-a")
	s.resubmit("steer-a", res)
	s.endTurn()
	if s.channel() != chanNone {
		t.Fatalf("channel after the turn end = %v, want NONE", s.channel())
	}

	s.recs.SteerRead(s.chat, res.Resend.ID)

	if s.channel() != chanNone || s.turnID() != "" {
		t.Errorf("channel = %v turn %q, want NONE with no turn", s.channel(), s.turnID())
	}
	ends := s.q.Ends(s.chat)
	if len(ends) != 1 {
		t.Fatalf("ends = %+v, want the turn end's", ends)
	}
	if rows, _, _ := s.q.JobRows(s.chat, ends[0].Owner); rows != 0 {
		t.Errorf("%d rows after the late read, want none: the agent read them", rows)
	}
}

// A clear somebody else issued (KAS's own boundary, another client) moves the rows
// it named to cleared, and a kept row in that state still joins the probe.
func TestSteerRecords_AKeptRowARacingClearMovedJoinsTheProbe(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	op := "op-steer-a"
	if needsClear, refuse := s.q.BeginRemove(s.chat, "steer-a", op); !needsClear || refuse != "" {
		t.Fatalf("BeginRemove = %v %q", needsClear, refuse)
	}
	s.recs.SteerCleared(s.chat, []string{"steer-b"})
	s.mustState("steer-b", rowCleared)

	res := s.q.RemoveCleared(s.chat, op, s.clearKAS(), true)

	if res.Resend == nil || !slices.Equal(res.Resend.Keys, []string{"steer-b"}) {
		t.Errorf("resend = %+v, want the cleared steer-b in the probe", res.Resend)
	}
}

// The target the agent read before the clear landed was delivered, so the delete
// answers consumed; the rows the reader kept still go.
func TestSteerRecords_ATargetReadBeforeTheClearIsConsumed(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	op := "op-steer-a"
	s.q.BeginRemove(s.chat, "steer-a", op)
	s.recs.SteerRead(s.chat, s.kasID("steer-a"))

	res := s.q.RemoveCleared(s.chat, op, s.clearKAS(), true)

	if res.Reason != command.SteerRefuseConsumed {
		t.Errorf("reason = %q, want consumed", res.Reason)
	}
	if n := s.spy.note("steer-a"); n != nil {
		t.Errorf("the read target got entry %+v, want none from the record", n)
	}
	if res.Resend == nil || !slices.Equal(res.Resend.Keys, []string{"steer-b"}) {
		t.Errorf("resend = %+v, want steer-b", res.Resend)
	}
}

// The same while the turn is starting, before KAS bound it: a target read before the clear's reply was delivered,
// so the delete still answers consumed, and the steer the reader kept goes again.
func TestSteerRecords_ATargetReadBeforeTheClearIsConsumedWhileTheTurnStarts(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.recs.turnEnded(s.chat, command.SteerTurnEnd{Source: marotte.TurnSourcePrompt})
	s.h.stagePromptTurn(t, s.chat)
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	if s.channel() != chanNone {
		t.Fatalf("Setup: channel = %v, want NONE while the turn starts", s.channel())
	}
	op := "op-steer-a"
	if needsClear, refuse := s.q.BeginRemove(s.chat, "steer-a", op); !needsClear || refuse != "" {
		t.Fatalf("BeginRemove while the turn starts = %v %q, want a clear", needsClear, refuse)
	}
	s.recs.SteerRead(s.chat, s.kasID("steer-a"))

	res := s.q.RemoveCleared(s.chat, op, s.clearKAS(), true)

	if res.Reason != command.SteerRefuseConsumed {
		t.Errorf("reason = %q, want consumed", res.Reason)
	}
	if res.Resend == nil || !slices.Equal(res.Resend.Keys, []string{"steer-b"}) {
		t.Errorf("resend = %+v, want steer-b", res.Resend)
	}
}

// wantGoneUnnoted: a deleted row leaves the dock on its removed frame and writes no transcript entry.
func wantGoneUnnoted(t *testing.T, s *steerHarness, key string) {
	t.Helper()
	if n := s.spy.note(key); n != nil {
		t.Errorf("the deleted row %s got entry %+v, want none", key, n)
	}
	if _, live := s.state(key); live {
		t.Errorf("the deleted row %s is still in the dock", key)
	}
	if f := s.spy.framesFor(key); len(f) == 0 || f[len(f)-1].State != marotte.SteerRowRemoved {
		t.Errorf("frames for %s = %+v, want the last one removed", key, f)
	}
}

// Every way the reader deletes a row writes no entry for it; the rows beside it are untouched.
func TestSteerRecords_ADeletedRowLeavesNoEntry(t *testing.T) {
	t.Parallel()
	t.Run("through the clear and resubmit", func(t *testing.T) {
		s := newSteerHarness(t)
		s.bind()
		s.steer("steer-a", "first")
		s.steer("steer-b", "second")
		res, needs, refuse := s.remove("steer-a")
		if !needs || refuse != "" {
			t.Fatalf("remove = %v %q, want a clear", needs, refuse)
		}
		s.resubmit("steer-a", res)
		wantGoneUnnoted(t, s, "steer-a")
		if res.Resend == nil || !slices.Equal(res.Resend.Keys, []string{"steer-b"}) {
			t.Errorf("resend = %+v, want the kept steer-b", res.Resend)
		}
	})
	t.Run("the only row, leaving nothing outstanding", func(t *testing.T) {
		s := newSteerHarness(t)
		s.bind()
		s.steer("steer-a", "first")
		res, _, _ := s.remove("steer-a")
		s.resubmit("steer-a", res)
		wantGoneUnnoted(t, s, "steer-a")
		if s.channel() != chanUnconfirmed {
			t.Errorf("channel = %v, want UNCONFIRMED: nothing is outstanding after the clear", s.channel())
		}
	})
	t.Run("at once, for a row KAS does not hold", func(t *testing.T) {
		s := newSteerHarness(t)
		s.q.RouteSteer(s.chat, "steer-a", "first", nil, command.SteerHolder{Held: true, PromptClass: true})
		if _, needs, refuse := s.remove("steer-a"); needs || refuse != "" {
			t.Fatalf("remove = %v %q, want an immediate delete", needs, refuse)
		}
		wantGoneUnnoted(t, s, "steer-a")
	})
	t.Run("by Discard all", func(t *testing.T) {
		s := newSteerHarness(t)
		s.bind()
		s.steer("steer-a", "first")
		s.steer("steer-b", "second")
		if needs, _ := s.q.BeginDiscard(s.chat, "op-d"); !needs {
			t.Fatal("discard of rows KAS holds needs no clear")
		}
		s.clearKAS()
		s.q.DiscardCleared(s.chat, "op-d", true)
		wantGoneUnnoted(t, s, "steer-a")
		wantGoneUnnoted(t, s, "steer-b")
	})
	t.Run("by Discard all with nothing in KAS", func(t *testing.T) {
		s := newSteerHarness(t)
		s.q.RouteSteer(s.chat, "steer-a", "first", nil, command.SteerHolder{Held: true, PromptClass: true})
		if needs, _ := s.q.BeginDiscard(s.chat, "op-d"); needs {
			t.Fatal("BeginDiscard = true, want an immediate discard")
		}
		wantGoneUnnoted(t, s, "steer-a")
	})
}

// A row KAS does not hold goes at once with no clear: parked, cleared, unsent.
func TestSteerRecords_ARowKASDoesNotHoldIsDeletedWithoutAClear(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.q.RouteSteer(s.chat, "steer-a", "first", nil, command.SteerHolder{Held: true, PromptClass: true})
	s.mustState("steer-a", rowParked)

	_, needsClear, refuse := s.remove("steer-a")

	if needsClear || refuse != "" {
		t.Errorf("remove = %v %q, want an immediate delete", needsClear, refuse)
	}
	wantGoneUnnoted(t, s, "steer-a")
}

// With no started turn, a queued row's delete goes to the clear.
func TestSteerRecords_ADeleteInNoneWithNoStartedTurnGoesAhead(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.recs.turnEnded(s.chat, command.SteerTurnEnd{Source: marotte.TurnSourcePrompt})
	sends, _ := s.q.RouteSteer(s.chat, "steer-a", "first", nil, promptHolder)
	s.kas(sends)
	s.mustState("steer-a", rowQueued)

	if needsClear, refuse := s.q.BeginRemove(s.chat, "steer-a", "op-1"); refuse != "" || !needsClear {
		t.Errorf("with no started turn BeginRemove = %v %q, want a clear", needsClear, refuse)
	}
}

// A row a turn-end job holds is the delete's when KAS cannot hold it, and refused
// while it may, because the job is about to decide whether KAS still has it.
func TestSteerRecords_AJobsRowIsTakenOverOrRefusedSettling(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "in kas")
	s.endTurn()
	s.spy.takeJobs()

	if _, refuse := s.q.BeginRemove(s.chat, "steer-a", "op-1"); refuse != command.SteerRefuseSettling {
		t.Fatalf("delete of a job's row KAS may hold = %q, want settling", refuse)
	}
	s.recs.SteerCleared(s.chat, []string{s.kasID("steer-a")})
	s.mustState("steer-a", rowCleared)
	if needsClear, refuse := s.q.BeginRemove(s.chat, "steer-a", "op-2"); needsClear || refuse != "" {
		t.Errorf("delete of a job's row KAS cleared = %v %q, want taken over at once", needsClear, refuse)
	}
}

// The turn closing under a delete hands the op the end: once the op lets go, the
// rows it kept are a pending end for the close's pipeline, lead first.
func TestSteerRecords_ATurnEndingUnderTheOpRecordsTheEndWithItsLead(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-c", "third")
	s.steer("steer-b", "second")
	op := "op-steer-a"
	s.q.BeginRemove(s.chat, "steer-a", op)
	undo, _ := s.q.SetSteerLead(s.chat, "steer-b")
	defer undo()
	s.endTurn()

	res := s.q.RemoveCleared(s.chat, op, s.clearKAS(), true)
	if res.Resend != nil {
		t.Errorf("resend = %+v, want none into a closed turn", res.Resend)
	}
	s.q.EndOp(s.chat, op)

	if jobs := s.spy.takeJobs(); len(jobs) != 0 {
		t.Errorf("the turn end also queued a job for the op's rows: %+v", jobs)
	}
	ends := s.q.Ends(s.chat)
	if len(ends) != 1 {
		t.Fatalf("ends = %+v, want the op's rows as one pending end", ends)
	}
	if keys := rowKeys(s, ends[0].Owner); !slices.Equal(keys, []string{"steer-b", "steer-c"}) {
		t.Errorf("end rows = %v, want the lead steer-b first", keys)
	}
}

// A turn ending after the resubmit's reply and before the op lets go is still the
// op's to resolve: EndOp turns the kept row into a pending end, never a row left
// unowned with no channel and no end.
func TestSteerRecords_ATurnEndingAfterTheResubmitIsAnsweredByEndOp(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "a")
	s.steer("steer-b", "b")
	const op = "op-steer-a"
	if needs, refuse := s.q.BeginRemove(s.chat, "steer-a", op); !needs || refuse != "" {
		t.Fatalf("BeginRemove = %v %q, want a clear", needs, refuse)
	}
	res := s.q.RemoveCleared(s.chat, op, s.clearKAS(), true)
	if res.Resend == nil {
		t.Fatal("RemoveCleared resubmitted nothing")
	}
	s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: res.Resend.ID, Text: res.Resend.Text})
	s.q.OpSent(s.chat, op, *res.Resend, command.SteerHeld)
	s.endTurn()

	s.q.EndOp(s.chat, op)

	if jobs := s.spy.takeJobs(); len(jobs) != 0 {
		t.Errorf("jobs = %+v, want the pending end alone to resolve the rows", jobs)
	}
	ends := s.q.Ends(s.chat)
	if len(ends) != 1 {
		t.Fatalf("ends = %+v, want one pending end", ends)
	}
	keys := rowKeys(s, ends[0].Owner)
	if rows, inKAS, gone := s.q.JobRows(s.chat, ends[0].Owner); gone || rows != 1 || inKAS != 1 || keys[0] != "steer-b" {
		t.Errorf("end rows = %v, %d of %d in KAS (gone %v), want steer-b still in KAS for the turn end", keys, inKAS, rows, gone)
	}
}

// A turn ending under a delete hands every row it leaves to the op, the parked ones
// the op never marked included, so one boundary goes back as one send.
func TestSteerRecords_ATurnEndingUnderADeleteHandsItTheParkedRowsToo(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.steer("steer-a", "a")
	s.steer("steer-b", "b")
	if _, refuse := s.q.RouteSteer(s.chat, "steer-c", "c", nil,
		command.SteerHolder{Held: true, PromptClass: true}); refuse != "" {
		t.Fatalf("RouteSteer(steer-c) refused %q", refuse)
	}
	s.mustState("steer-c", rowParked)
	const op = "op-steer-a"
	if needs, refuse := s.q.BeginRemove(s.chat, "steer-a", op); !needs || refuse != "" {
		t.Fatalf("BeginRemove = %v %q, want a clear", needs, refuse)
	}
	s.recs.turnEnded(s.chat, command.SteerTurnEnd{Source: marotte.TurnSourcePrompt})

	if ends := s.q.Ends(s.chat); len(ends) != 0 {
		t.Errorf("ends before the op lets go = %+v, want the op alone to hold the turn's rows", ends)
	}
	s.q.RemoveCleared(s.chat, op, s.clearKAS(), true)
	s.q.EndOp(s.chat, op)
	ends := s.q.Ends(s.chat)
	if len(ends) != 1 {
		t.Fatalf("ends = %+v, want the turn's rows as one pending end", ends)
	}
	if keys := rowKeys(s, ends[0].Owner); !slices.Equal(keys, []string{"steer-b", "steer-c"}) {
		t.Errorf("end rows = %v, want steer-b and steer-c as one send", keys)
	}
}

// A discard takes no row a turn end leaves: a row sent after Discard all began is the
// turn end's own, and the discard does not drop it.
func TestSteerRecords_ATurnEndingUnderADiscardLeavesALaterRowToItsEnd(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.steer("steer-a", "a")
	const op = "op-discard"
	if needs, _ := s.q.BeginDiscard(s.chat, op); !needs {
		t.Fatal("BeginDiscard = false, want a clear")
	}
	if _, refuse := s.q.RouteSteer(s.chat, "steer-b", "b", nil,
		command.SteerHolder{Held: true, PromptClass: true}); refuse != "" {
		t.Fatalf("RouteSteer(steer-b) refused %q", refuse)
	}
	s.recs.turnEnded(s.chat, command.SteerTurnEnd{Source: marotte.TurnSourcePrompt})
	s.q.DiscardCleared(s.chat, op, true)
	s.q.EndOp(s.chat, op)

	var held []string
	for _, e := range s.q.Ends(s.chat) {
		held = append(held, rowKeys(s, e.Owner)...)
	}
	if !slices.Equal(held, []string{"steer-b"}) {
		t.Errorf("pending end rows = %v, want steer-b left to the turn end", held)
	}
}

// A dead bridge's buffer may come back in KAS's log on the next load, so rows it
// held are marked for the post-load clear; the pending end carries the death.
func TestSteerRecords_ABridgeDeathCollectsTheRowsAndArmsThePostLoadClear(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")

	s.recs.turnEnded(s.chat, command.SteerTurnEnd{TurnID: s.turnID(), BridgeDeath: true, Source: marotte.TurnSourcePrompt})

	ends := s.q.Ends(s.chat)
	if len(ends) != 1 || !ends[0].End.BridgeDeath {
		t.Fatalf("ends = %+v, want the death's turn end", ends)
	}
	if !s.recs.needsPostLoadClear(s.chat) {
		t.Error("a row the dead buffer held does not arm the post-load clear")
	}
	if rows, inKAS, _ := s.q.JobRows(s.chat, ends[0].Owner); rows != 1 || inKAS != 1 {
		t.Errorf("%d of %d end rows in KAS, want steer-a still marked in KAS", inKAS, rows)
	}
}

// A bridge that dies with no turn bound leaves the rows its buffer held unsent for
// the next prompt, and owes the post-load clear.
func TestSteerRecords_ABridgeGoneWithNoTurnLeavesTheRowsUnsent(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.recs.turnEnded(s.chat, command.SteerTurnEnd{Source: marotte.TurnSourcePrompt})
	sends, _ := s.q.RouteSteer(s.chat, "steer-a", "first", nil, promptHolder)
	s.kas(sends)

	s.recs.bridgeGone(s.chat)

	s.mustState("steer-a", rowUnsent)
	if f := s.spy.framesFor("steer-a"); len(f) == 0 || f[len(f)-1].State != marotte.SteerRowUnsent {
		t.Errorf("frames = %+v, want an unsent frame last", f)
	}
	if !s.recs.needsPostLoadClear(s.chat) {
		t.Error("the dead buffer's row does not arm the post-load clear")
	}
}

// The send-now arrow's row leads only while it waits in the dock: once the agent read it, the arrow has nothing left
// to send first.
func TestSteerRecords_ALeadIsWaitingOnlyWhileItsRowIsInTheDock(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	readInjected(s, s.kasID("steer-a"))

	if _, waiting := s.q.SetSteerLead(s.chat, "steer-b"); !waiting {
		t.Error("SetSteerLead(steer-b) answered not waiting, want the dock row led")
	}
	if _, waiting := s.q.SetSteerLead(s.chat, "steer-a"); waiting {
		t.Error("SetSteerLead(steer-a) answered waiting, want the row the agent read not led")
	}
	if _, waiting := s.q.SetSteerLead(s.chat, "steer-z"); waiting {
		t.Error("SetSteerLead(steer-z) answered waiting for a key no row has")
	}
}

// A steer sent while the prompt waited for MCP is in KAS when the post-load clear
// lands; the clear's ids put it back to parked so the drain resends it in order.
func TestSteerRecords_ThePostLoadClearParksARowSentDuringTheWait(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.steer("steer-a", "first")
	s.recs.bridgeGone(s.chat)
	if !s.recs.needsPostLoadClear(s.chat) {
		t.Fatal("a dead buffer's row does not arm the post-load clear")
	}
	sends, _ := s.q.RouteSteer(s.chat, "steer-b", "second", nil, promptHolder)
	s.kas(sends)

	s.q.PostLoadCleared(s.chat, []string{s.kasID("steer-b")}, true)

	s.mustState("steer-b", rowParked)
	if s.recs.needsPostLoadClear(s.chat) {
		t.Error("the post-load clear is still owed after it landed")
	}
}

// Discard all: a row the agent read before the clear keeps its read and gets no second entry;
// the unread row leaves with none.
func TestSteerRecords_DiscardLeavesARowReadBeforeTheClearRead(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	if needs, _ := s.q.BeginDiscard(s.chat, "op-d"); !needs {
		t.Fatal("discard of rows KAS holds needs no clear")
	}
	s.recs.SteerRead(s.chat, s.kasID("steer-a"))
	s.clearKAS()

	s.q.DiscardCleared(s.chat, "op-d", true)

	if n := s.spy.note("steer-a"); n != nil {
		t.Errorf("the read row got entry %+v, want none", n)
	}
	wantGoneUnnoted(t, s, "steer-b")
}

// The teardown marks the record gone before its cancel: the turn end that cancel
// causes owes no job, and the rows nothing read come back for the close's notes.
func TestSteerRecords_ATornDownChatOwesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newSteerHarness(t)
		t.Cleanup(func() { shutdownHub(t, s.h) })
		s.bind()
		s.steer("steer-a", "first")
		exit := make(chan struct{})

		unread := s.recs.beginTeardown(s.chat, exit)
		s.endTurn()

		if len(unread) != 1 || unread[0].SteerID != "steer-a" {
			t.Errorf("unread = %+v, want steer-a", unread)
		}
		if jobs := s.spy.takeJobs(); len(jobs) != 0 {
			t.Errorf("a torn-down chat queued %+v", jobs)
		}
		done := make(chan struct{})
		go func() { s.recs.endTeardown(s.chat); close(done) }()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("EndTeardown returned before the forward goroutine drained")
		default:
		}
		close(exit)
		<-done
		if s.recs.gone(s.chat) {
			t.Error("the record is still marked gone after EndTeardown, so a reopened chat starts dead")
		}
	})
}

// A steer routed after the teardown began is refused: no row.
func TestSteerRecords_ATornDownChatTakesNoNewRow(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.recs.beginTeardown(s.chat, nil)

	sends, refuse := s.q.RouteSteer(s.chat, "steer-a", "late", nil, promptHolder)

	if refuse != command.SteerRefuseNoTurn || len(sends) != 0 {
		t.Errorf("RouteSteer after teardown = %+v %q, want refused no_turn, nothing sent", sends, refuse)
	}
	if _, live := s.state("steer-a"); live {
		t.Error("the torn-down chat took a new row")
	}
}

// The teardown waits behind a publication already under way, and that step's frame,
// owed to a chat now gone, is not broadcast after the teardown began.
func TestSteerRecords_BeginTeardownWaitsForAnActivePublication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSteerHarness(t)
		t.Cleanup(func() { shutdownHub(t, s.h) })
		var mu sync.Mutex
		var order []string
		log := func(ev string) {
			mu.Lock()
			order = append(order, ev)
			mu.Unlock()
		}
		entered, release := make(chan struct{}), make(chan struct{})
		s.recs.note = func(_ context.Context, _ marotte.ChatID, id string, _ *marotte.EntrySteer) {
			close(entered)
			<-release
			log("note " + id)
		}
		s.recs.broadcast = func(e marotte.ServerEvent) {
			log("frame " + e.Payload.(marotte.SteerQueuedPayload).SteerID)
		}

		var wg sync.WaitGroup
		wg.Go(func() {
			s.recs.step(s.chat, true, func(_ *steerRecord, fx *steerFx) {
				fx.notes = append(fx.notes, steerNote{id: "steer-a", steer: &marotte.EntrySteer{}})
				fx.frames = append(fx.frames, marotte.SteerQueuedPayload{SteerID: "steer-b"})
			})
		})
		<-entered
		returned := make(chan struct{})
		wg.Go(func() {
			s.recs.beginTeardown(s.chat, nil)
			log("teardown returned")
			close(returned)
		})
		// Every goroutine is blocked: the note on its release, the teardown on the step it waits for.
		synctest.Wait()
		select {
		case <-returned:
			t.Fatal("BeginTeardown returned while an earlier step's note was still being written")
		default:
		}
		close(release)
		wg.Wait()

		if want := []string{"note steer-a", "teardown returned"}; !slices.Equal(order, want) {
			t.Errorf("order = %v, want %v: the gone chat's frame must not be broadcast", order, want)
		}
	})
}

// The connect replay lists every held row with its wire state, then a batch frame
// for every id a row is held under that is not its key, so a reconnecting dock
// rebuilds its batch map.
func TestSteerRecords_TheReplayListsEachRowWithItsBatch(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	res, _, _ := s.remove("steer-a")
	if res.Resend == nil {
		t.Fatal("the delete resubmitted nothing")
	}

	var rows, batches []marotte.SteerQueuedPayload
	for _, e := range s.recs.list(s.chat) {
		p := e.Payload.(marotte.SteerQueuedPayload)
		if len(p.Replaces) > 0 {
			batches = append(batches, p)
			continue
		}
		rows = append(rows, p)
	}
	if len(rows) != 1 || rows[0].SteerID != "steer-b" || rows[0].State != marotte.SteerRowQueued {
		t.Errorf("rows = %+v, want steer-b queued", rows)
	}
	if len(batches) != 1 || batches[0].SteerID != res.Resend.ID || !slices.Equal(batches[0].Replaces, []string{"steer-b"}) {
		t.Errorf("batches = %+v, want %s replacing steer-b", batches, res.Resend.ID)
	}
}

// While KAS may still hold copies of a dead buffer's rows, an offered entry's words do not go back to the run list:
// a clear that never answered and a clear an agent row blocked both keep it, and a clear that lands gives it back,
// still a steer for the turn whose start ran the clear.
func TestSteerRecords_AnUnsettledPostLoadClearHoldsTheReloadedEntry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		settle   func(s *steerHarness)
		name     string
		wantBack bool
	}{
		{name: "the clear had no reply", settle: func(s *steerHarness) {
			s.q.PostLoadCleared(s.chat, nil, false)
		}},
		{name: "an agent row blocked the clear", settle: func(s *steerHarness) {
			s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: "notify-1", Origin: marotte.SteerOriginAgent})
			if s.recs.needsPostLoadClear(s.chat) {
				s.fatalf("a clear that would drop an agent row is still owed")
			}
		}},
		{name: "the clear landed", wantBack: true, settle: func(s *steerHarness) {
			s.q.PostLoadCleared(s.chat, nil, true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSteerHarness(t)
			s.offerEntry("m-a")
			s.recs.bridgeGone(s.chat)
			tc.settle(s)

			fs := s.recs.takeEntryFates(s.chat)
			if got := fatedAs(fs, "m-a", fateCleared); got != tc.wantBack {
				t.Errorf("m-a went back to the list as a steer = %v, want %v (fates %+v)", got, tc.wantBack, fs)
			}
			if fatedAs(fs, "m-a", fateUnread) {
				t.Errorf("m-a went back unread (fates %+v), want it a steer still", fs)
			}
		})
	}
}

// offerEntry steers the run-list entry id into the session while no turn is bound, as the list offers it into a turn
// that has not bracketed yet, and has KAS queue it.
func (s *steerHarness) offerEntry(id string) {
	sends, refuse := s.q.RouteEntry(s.chat, &command.EntrySteer{Entry: id, Text: id, Offer: 1}, promptHolder)
	if refuse != "" {
		s.fatalf("RouteEntry(%s) refused %q", id, refuse)
	}
	s.kas(sends)
}

func fatedAs(fs []entryFate, id string, fate steerFate) bool {
	return slices.ContainsFunc(fs, func(f entryFate) bool { return f.id == id && f.fate == fate })
}

// Steps publish in the order they took the lock: a later step's frame waits behind
// an earlier step's frame still being published, so a client never meets them reversed.
func TestSteerRecords_StepsPublishInTheOrderTheyRan(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	parked := command.SteerHolder{Held: true, PromptClass: true}
	s.q.RouteSteer(s.chat, "steer-a", "a", nil, parked)
	var mu sync.Mutex
	var order []string
	entered, release := make(chan struct{}), make(chan struct{})
	s.recs.broadcast = func(e marotte.ServerEvent) {
		p := e.Payload.(marotte.SteerQueuedPayload)
		if p.SteerID == "steer-a" && p.State == marotte.SteerRowRemoved {
			close(entered)
			<-release
		}
		mu.Lock()
		order = append(order, "frame "+p.SteerID)
		mu.Unlock()
	}

	var wg sync.WaitGroup
	wg.Go(func() { s.q.BeginRemove(s.chat, "steer-a", "op-a") })
	<-entered
	wg.Go(func() { s.q.RouteSteer(s.chat, "steer-b", "b", nil, parked) })
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := s.state("steer-b"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second step never ran")
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	early := slices.Clone(order)
	mu.Unlock()
	close(release)
	wg.Wait()

	if len(early) != 0 {
		t.Errorf("published %v while the first step's frame was still being published", early)
	}
	if want := []string{"frame steer-a", "frame steer-b"}; !slices.Equal(order, want) {
		t.Errorf("publication order = %v, want %v", order, want)
	}
}

// A clear answers the agent rows alone: a user row's entry is written at its own
// terminal transition, so a row resent after the clear is never noted unread.
func TestSteerRecords_AClearAnswersOnlyAgentRows(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: "notify-1", Text: "a run finished", Origin: marotte.SteerOriginAgent})

	got := s.recs.SteerCleared(s.chat, []string{s.kasID("steer-a"), "notify-1"})

	if len(got) != 1 || got[0].SteerID != "notify-1" {
		t.Errorf("cleared = %+v, want the agent row alone", got)
	}
	s.mustState("steer-a", rowCleared)
}

// A user row sent under its key comes back as its own row frame, and a combined
// send comes back as one batch frame naming the rows it carries.
func TestSteerRecords_AQueuedFrameIsTheRowsOwnOrABatch(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.steer("steer-b", "second")
	s.steer("steer-c", "third")
	res, _, _ := s.remove("steer-a")

	single, ok := s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: "steer-x", Text: "x"})
	if _, own := s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: res.Resend.ID, Text: res.Resend.Text}); own {
		t.Error("a frame naming the record's rows was handed back for the caller to broadcast")
	}

	if !ok || single.SteerID != "steer-x" || len(single.Replaces) != 0 {
		t.Errorf("unknown id frame = %+v, %v, want itself for broadcast", single, ok)
	}
	batch := s.spy.framesFor(res.Resend.ID)
	if len(batch) != 1 || !slices.Equal(batch[0].Replaces, []string{"steer-b", "steer-c"}) || batch[0].Text != "second\n\nthird" {
		t.Errorf("published probe frames = %+v, want one batch of steer-b and steer-c", batch)
	}
}

// A read answers the rows its id carries when that id is not a row's own key, by
// either read path, for the read entry's Resends; a row read under its key carries none.
func TestSteerRecords_AReadAnswersTheRowsItsIDCarries(t *testing.T) {
	t.Parallel()
	combined := func(s *steerHarness) string {
		s.bind()
		s.steer("steer-a", "a")
		s.steer("steer-b", "b")
		s.steer("steer-c", "c")
		res, _, _ := s.remove("steer-a")
		return res.Resend.ID
	}
	for _, tc := range []struct {
		stage func(s *steerHarness) string
		read  func(s *steerHarness, id string) []string
		name  string
		// taken is a row the read must take off the dock, so a nil answer is not a missed read.
		taken string
		want  []string
	}{
		{name: "a combined resend read", stage: combined, read: readInjected, taken: "steer-b", want: []string{"steer-b", "steer-c"}},
		{name: "a combined resend acknowledged", stage: combined, read: readByAck, taken: "steer-b", want: []string{"steer-b", "steer-c"}},
		{name: "one row re-sent under a fresh id", stage: func(s *steerHarness) string {
			s.bind()
			s.steer("steer-a", "a")
			s.recs.SteerCleared(s.chat, []string{"steer-a"})
			sends, _ := s.q.RouteSteer(s.chat, "steer-a", "a", nil, promptHolder)
			s.kas(sends)
			return s.kasID("steer-a")
		}, read: readInjected, taken: "steer-a", want: []string{"steer-a"}},
		{name: "a row under its own key", stage: func(s *steerHarness) string {
			s.bind()
			s.steer("steer-a", "a")
			return "steer-a"
		}, read: readInjected, taken: "steer-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSteerHarness(t)
			id := tc.stage(s)
			if id == "" {
				t.Fatal("staged no id to read")
			}
			if got := tc.read(s, id); !slices.Equal(got, tc.want) {
				t.Errorf("read of %s answers %v, want %v", id, got, tc.want)
			}
			if _, live := s.state(tc.taken); live {
				t.Errorf("row %s is still on the dock after the read of %s", tc.taken, id)
			}
		})
	}
}

func readInjected(s *steerHarness, id string) []string { return s.recs.SteerRead(s.chat, id).Replaces }

func readByAck(s *steerHarness, id string) []string {
	read := s.recs.SteerForgotten(s.chat, []string{id})
	if len(read) != 1 {
		s.fatalf("SteerForgotten(%s) = %+v, want one read", id, read)
	}
	return read[0].Replaces
}

// A chat whose teardown began answers no frame.
func TestSteerRecords_AGoneChatAnswersNoFrame(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.recs.beginTeardown(s.chat, nil)

	if _, ok := s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: "notify-1"}); ok {
		t.Error("a torn-down chat answered a frame")
	}
}

// An agent row waits until read, and a 65th evicts the oldest rather than growing.
func TestSteerRecords_AgentRowsWaitAndAreBounded(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	for i := range maxSteerRows + 1 {
		s.recs.SteerWaiting(s.chat, &marotte.SteerQueuedPayload{SteerID: "notify-" + strings.Repeat("x", i+1), Origin: marotte.SteerOriginAgent})
	}
	if n := len(s.recs.list(s.chat)); n != maxSteerRows {
		t.Errorf("listed %d agent rows, want %d", n, maxSteerRows)
	}
	s.recs.SteerRead(s.chat, "notify-"+strings.Repeat("x", maxSteerRows+1))
	if n := len(s.recs.list(s.chat)); n != maxSteerRows-1 {
		t.Errorf("listed %d after a read, want %d", n, maxSteerRows-1)
	}
	if n := len(s.recs.list("other")); n != 0 {
		t.Errorf("another chat lists %d rows", n)
	}
}

func TestHandleSSE_ReplaysTheSteerRows(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	s := harnessOn(h, "c1", t.Fatalf)
	s.bind()
	s.steer("steer-1", "actually use tabs")

	ctx := hookOnlyContext(t)
	rec := httptest.NewRecorder()
	h.handleSSE(rec, httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx))

	body := rec.Body.String()
	if !strings.Contains(body, `"type":"steer_queued"`) || !strings.Contains(body, "actually use tabs") {
		t.Errorf("the connect replay does not carry the row: %q", body)
	}
}

// The chat teardown forgets the record, and a reopened chat starts a fresh one.
func TestCleanupChatState_ForgetsTheSteerRecord(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	s := harnessOn(h, "c1", t.Fatalf)
	s.bind()
	s.steer("steer-1", "one")
	other := harnessOn(h, "c2", t.Fatalf)
	other.bind()
	other.steer("steer-2", "two")

	h.cleanupChatState(t.Context(), "c1")

	if n := len(h.bus.steers.list("c1")); n != 0 {
		t.Errorf("c1 still lists %d rows", n)
	}
	if n := len(h.bus.steers.list("c2")); n != 1 {
		t.Errorf("c2 lists %d rows, want its own", n)
	}
	if _, refuse := h.steerQueue.RouteSteer("c1", "steer-3", "three", nil, promptHolder); refuse != "" {
		t.Errorf("a reopened chat refused a steer: %q", refuse)
	}
}

func equalStrings(a, b []string) bool { return slices.Equal(a, b) }

// The unread rows' joined text always fits one prompt, because the drain sends them
// as one: a row that would push the join past MaxPromptBytes is refused full.
func TestSteerRecords_TheJoinedRowsFitOnePrompt(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	a := strings.Repeat("a", command.MaxPromptBytes/2)
	b := strings.Repeat("b", command.MaxPromptBytes/2-2)
	for key, text := range map[string]string{"steer-a": a, "steer-b": b} {
		if _, refuse := s.q.RouteSteer(s.chat, key, text, nil, command.SteerHolder{Held: true, PromptClass: true}); refuse != "" {
			t.Fatalf("RouteSteer(%s) refused %q within the budget", key, refuse)
		}
	}
	if _, refuse := s.q.RouteSteer(s.chat, "steer-c", "c", nil, command.SteerHolder{Held: true, PromptClass: true}); refuse != command.SteerRefuseFull {
		t.Errorf("one byte past the budget = %q, want full", refuse)
	}
	if joined := len(a) + len("\n\n") + len(b); joined > command.MaxPromptBytes {
		t.Fatalf("the accepted rows join to %d bytes, past %d", joined, command.MaxPromptBytes)
	}
}

// ShutdownTake marks the record gone and takes every live row in one section, so a
// fold or a new steer arriving after it changes nothing.
func TestSteerRecords_ShutdownTakeLeavesNothingToFold(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "in kas")
	s.q.RouteSteer(s.chat, "steer-b", "parked", nil, command.SteerHolder{Held: true, PromptClass: true})

	rows := s.recs.shutdownTake(s.chat)

	if len(rows) != 2 || !rows[0].KASHeld || rows[1].KASHeld || rows[1].Text != "parked" {
		t.Fatalf("taken = %+v, want steer-a KAS-held then steer-b record-only", rows)
	}
	s.recs.SteerRead(s.chat, s.kasID("steer-a"))
	if _, refuse := s.q.RouteSteer(s.chat, "steer-c", "late", nil, promptHolder); refuse != command.SteerRefuseNoTurn {
		t.Errorf("a steer after the take = %q, want no_turn", refuse)
	}
	if again := s.recs.shutdownTake(s.chat); len(again) != 0 {
		t.Errorf("a second take = %+v, want nothing", again)
	}
	if n := s.spy.note("steer-a"); n != nil {
		t.Errorf("a read after the take noted %+v", n)
	}
}

func (s *steerHarness) lastFrame(key string) marotte.SteerQueuedPayload {
	f := s.spy.framesFor(key)
	if len(f) == 0 {
		s.fatalf("no frame for %s", key)
		return marotte.SteerQueuedPayload{}
	}
	return f[len(f)-1]
}

func (s *steerHarness) replayed(key string) marotte.SteerQueuedPayload {
	for _, ev := range s.recs.list(s.chat) {
		if p, ok := ev.Payload.(marotte.SteerQueuedPayload); ok && p.SteerID == key {
			return p
		}
	}
	s.fatalf("no replayed frame for %s", key)
	return marotte.SteerQueuedPayload{}
}

// While KAS may re-inject a dead bridge's rows, an offered entry's row awaits the next prompt's post-load clear and
// stays on the dock; a landed clear retires it, its words the run list's again as a steer.
func TestSteerRecords_AReinjectedEntryAwaitsAPromptUntilThePostLoadClear(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.offerEntry("m-a")
	s.recs.bridgeGone(s.chat)

	if f := s.lastFrame("steer-m-a"); f.State != marotte.SteerRowUnsent || !f.AwaitsPrompt {
		t.Errorf("frame after the death = %+v, want unsent and awaiting a prompt", f)
	}
	if fs := s.recs.takeEntryFates(s.chat); fatedAs(fs, "m-a", fateUnread) || fatedAs(fs, "m-a", fateCleared) {
		t.Errorf("m-a went back to the list while KAS may re-inject it (fates %+v)", fs)
	}

	s.q.PostLoadCleared(s.chat, nil, true)

	if f := s.lastFrame("steer-m-a"); f.State != marotte.SteerRowRemoved {
		t.Errorf("frame after the clear = %+v, want removed", f)
	}
	if fs := s.recs.takeEntryFates(s.chat); !fatedAs(fs, "m-a", fateCleared) {
		t.Errorf("m-a did not go back to the list as a steer once the clear landed (fates %+v)", fs)
	}
}

// The recorded shape with KAS's queued report still in flight: a steer sent to a prompt whose execution has not
// reported anything is not proven read, so its delete goes to KAS's clear, whose reply decides what was taken.
func TestSteerRecords_ADeleteBeforeTheStartingTurnReportsGoesToTheClear(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.recs.turnEnded(s.chat, command.SteerTurnEnd{Source: marotte.TurnSourcePrompt})
	s.h.stagePromptTurn(t, s.chat)
	sends, _ := s.q.RouteSteer(s.chat, "steer-late", "?", nil, promptHolder)
	s.kas(sends)

	needsClear, refuse := s.q.BeginRemove(s.chat, "steer-late", "op-1")
	if refuse != "" || !needsClear {
		t.Errorf("BeginRemove before any report = %v %q, want a clear and resubmit", needsClear, refuse)
	}
}

// An owed probe carries one sender's waiting rows: grelot's words and the user's never go to the agent as one steer.
func TestSteerRecords_AnOwedProbeJoinsOneSendersRows(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "first")
	s.recs.SteerCleared(s.chat, []string{"steer-a"})
	sends, _ := s.q.RouteSteer(s.chat, "steer-b", "second", nil, promptHolder)
	if len(sends) != 1 || s.channel() != chanProbing {
		t.Fatalf("Setup: sends %+v, channel %v, want steer-b as the probe", sends, s.channel())
	}
	s.kas(sends)
	grelot := &marotte.Caller{Label: "grelot"}
	for _, r := range []struct {
		from      *marotte.Caller
		key, text string
	}{{grelot, "steer-g", "1 new"}, {nil, "steer-c", "third"}} {
		if more, _ := s.q.RouteSteer(s.chat, r.key, r.text, r.from, promptHolder); len(more) != 0 {
			t.Fatalf("Setup: %s went out behind the outstanding probe: %+v", r.key, more)
		}
	}

	s.recs.SteerForgotten(s.chat, []string{sends[0].ID})
	flush := s.q.PlanFlush(s.chat)

	if len(flush) != 1 || flush[0].Text != "1 new" || !slices.Equal(flush[0].Keys, []string{"steer-g"}) {
		t.Errorf("owed probe = %+v, want grelot's row alone", flush)
	}
	s.mustState("steer-c", rowWaiting)
}

// A run-list entry offered again into the next turn after kiro-cli refused it goes out under a fresh id that carries
// its key, since its key may already be in kiro-cli's log; the refusal itself takes it off the dock, the list holding
// its words again.
func TestSteerRecords_AnEntryOfferedAgainGoesOutUnderAFreshID(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	first, refuse := s.q.RouteEntry(s.chat, &command.EntrySteer{Entry: "n-1", Text: "1 new", Offer: 1}, promptHolder)
	if refuse != "" || len(first) != 1 || first[0].ID != "steer-n-1" {
		t.Fatalf("Setup: first offer = %+v %q, want one send under steer-n-1", first, refuse)
	}
	s.q.SteerSent(s.chat, first[0], command.SteerDropped)
	if f := s.lastFrame("steer-n-1"); f.State != marotte.SteerRowRemoved {
		t.Errorf("dock frame after the refusal = %q, want removed", f.State)
	}
	s.endTurn()
	s.bind()

	again, refuse := s.q.RouteEntry(s.chat, &command.EntrySteer{Entry: "n-1", Text: "1 new", Offer: 2, Resent: true}, promptHolder)

	switch {
	case refuse != "" || len(again) != 1:
		t.Fatalf("second offer = %+v %q, want one send", again, refuse)
	case again[0].ID == "steer-n-1" || !slices.Equal(again[0].Keys, []string{"steer-n-1"}):
		t.Errorf("second offer = %+v, want a fresh id carrying steer-n-1", again[0])
	}
}

// A steer carrying several rows is recorded as typed only when every row is: one API caller's row in the batch
// leaves the whole steer out of the reader's history.
func TestBatchFrame_IsTypedOnlyWhenEveryRowIs(t *testing.T) {
	t.Parallel()
	typed := &dockRow{key: "steer-a", text: "a", typed: true}
	other := &dockRow{key: "steer-b", text: "b", caller: &marotte.Caller{Label: "grelot"}}
	if f := batchFrame("steer-x", []*dockRow{typed, typed}); !f.Typed {
		t.Error("two typed rows: Typed false, want true")
	}
	if f := batchFrame("steer-x", []*dockRow{typed, other}); f.Typed {
		t.Error("a typed row with grelot's: Typed true, want false")
	}
	if f := rowFrame(typed); !f.Typed {
		t.Error("rowFrame(typed).Typed = false, want true")
	}
}

// A read that carries several rows answers each row's message id, words and typed record, so the read entry lets
// recall offer each steer the reader typed rather than the joined text. A probe carrying one row needs none.
func TestSteerRead_ABatchAnswersEachRowAsAPart(t *testing.T) {
	t.Parallel()
	rec := &steerRecord{rows: []dockRow{
		{key: "steer-a", kasID: "steer-p", text: "alpha", typed: true, state: rowOutstanding},
		{key: "steer-b", kasID: "steer-p", text: "beta", typed: true, state: rowOutstanding},
		{key: "steer-c", kasID: "steer-q", text: "gamma", typed: true, state: rowOutstanding},
	}}
	read, ok := rec.readLocked("steer-p", true, &steerFx{})
	want := []marotte.PromptPart{{ID: "a", Text: "alpha", Typed: true}, {ID: "b", Text: "beta", Typed: true}}
	if !ok || !slices.Equal(read.Parts, want) {
		t.Errorf("batch read parts = %+v (ok %v), want %+v", read.Parts, ok, want)
	}
	if one, _ := rec.readLocked("steer-q", true, &steerFx{}); len(one.Parts) != 0 {
		t.Errorf("one-row probe read parts = %+v, want none", one.Parts)
	}
}

// Unread steers carried into one prompt keep each member's id, words and typed record, and the prompt is recorded as
// typed only when every member is, in either order: recall offers each member's own words, never the joined text.
func TestCarryUnread_KeepsEachMemberAndTypesOnlyAnAllTypedCarrier(t *testing.T) {
	t.Parallel()
	row := func(id, text string, typed bool) *runEntry {
		return &runEntry{id: id, row: &marotte.QueuedPrompt{ID: id, Text: text, Typed: typed}}
	}
	carry := func(lead *runEntry, joined ...*runEntry) command.EntryLaunch {
		lead.joined = joined
		l := command.EntryLaunch{Row: *lead.row}
		carryUnread(&l, lead)
		return l
	}
	if l := carry(row("a", "alpha", true), row("b", "beta", false)); l.Row.Typed {
		t.Error("typed lead, untyped member: carrier typed, want untyped")
	}
	if l := carry(row("a", "alpha", false), row("b", "beta", true)); l.Row.Typed {
		t.Error("untyped lead, typed member: carrier typed, want untyped")
	}
	l := carry(row("a", "alpha", true), row("b", "beta", true))
	want := []marotte.PromptPart{{ID: "a", Text: "alpha", Typed: true}, {ID: "b", Text: "beta", Typed: true}}
	if !l.Row.Typed || !slices.Equal(l.Row.Parts, want) {
		t.Errorf("two typed members: Typed %v Parts %+v, want typed and %+v", l.Row.Typed, l.Row.Parts, want)
	}
}

// A send a UserPromptSubmit hook refused left nothing in KAS: its row leaves the dock at once with a hook_blocked
// note, the rows beside it stay where they are, and an entry row reports the block to its run list.
func TestSteerRecord_AHookBlockedSendRetiresItsRowWithANote(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "kept")
	sends, refuse := s.q.RouteEntry(s.chat, &command.EntrySteer{Entry: "m-b", Text: "held back", Offer: 3}, promptHolder)
	if refuse != "" || len(sends) != 1 {
		t.Fatalf("Setup: RouteEntry = %+v %q, want one send", sends, refuse)
	}

	s.q.SteerSent(s.chat, sends[0], command.SteerBlocked)

	if st, live := s.state("steer-m-b"); live {
		t.Errorf("the blocked row = %v, want it gone", st)
	}
	note := s.spy.note("steer-m-b")
	if note == nil || note.State != marotte.SteerStateDropped || note.Reason != marotte.SteerReasonHookBlocked || note.Text != "held back" {
		t.Errorf("note = %+v, want a dropped hook_blocked note carrying the words", note)
	}
	s.mustState("steer-a", rowQueued)
	if s.channel() != chanOpen {
		t.Errorf("channel = %d, want OPEN: KAS's buffer did not move", s.channel())
	}
	if fates := s.recs.takeEntryFates(s.chat); len(fates) != 1 || fates[0] != (entryFate{id: "m-b", offer: 3, fate: fateBlocked}) {
		t.Errorf("entry fates = %+v, want m-b's offer 3 blocked", fates)
	}
}

// A blocked probe confirmed nothing about KAS's cursor, so the rows waiting behind it are owed a fresh probe.
func TestSteerRecord_ABlockedProbeOwesItsWaitersAProbe(t *testing.T) {
	t.Parallel()
	s := newSteerHarness(t)
	s.bind()
	s.steer("steer-a", "a")
	res, _, _ := s.remove("steer-a")
	s.resubmit("steer-a", res)
	probe, _ := s.q.RouteSteer(s.chat, "steer-b", "b", nil, promptHolder)
	s.q.RouteSteer(s.chat, "steer-c", "c", nil, promptHolder)
	if len(probe) != 1 || s.channel() != chanProbing {
		t.Fatalf("Setup: sends %+v channel %d, want steer-b as the outstanding probe", probe, s.channel())
	}
	s.spy.takeJobs()

	s.q.SteerSent(s.chat, probe[0], command.SteerBlocked)

	if _, live := s.state("steer-b"); live || s.spy.note("steer-b") == nil {
		t.Errorf("steer-b live %v note %+v, want it retired with a note", live, s.spy.note("steer-b"))
	}
	s.mustState("steer-c", rowWaiting)
	if s.channel() != chanProbing || s.probe() != "" || len(s.spy.takeJobs()) != 1 {
		t.Fatalf("channel %d probe %q, want PROBING with the probe owed and one flush job", s.channel(), s.probe())
	}
	next := s.q.PlanFlush(s.chat)
	if len(next) != 1 || !slices.Equal(next[0].Keys, []string{"steer-c"}) {
		t.Errorf("flush = %+v, want steer-c as the new probe", next)
	}
}
