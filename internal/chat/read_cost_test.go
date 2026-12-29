package chat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// readCosts is what each transcript read, and each read on the chat's write path, costs the server per call on the
// long chat at x1 and x10. A change that moves one by design rewrites its entry in the same diff.
var readCosts = map[string]testsupport.Cost{
	"window read x1":     {Allocs: 21896, Bytes: 18094688},
	"window read x10":    {Allocs: 21618, Bytes: 18319252},
	"range read x1":      {Allocs: 716, Bytes: 105798},
	"range read x10":     {Allocs: 489, Bytes: 112650},
	"tool-call read x1":  {Allocs: 1611, Bytes: 830012},
	"tool-call read x10": {Allocs: 1587, Bytes: 765722},
	"steer hand-off x1":  {Allocs: 56, Bytes: 3344},
	"steer hand-off x10": {Allocs: 56, Bytes: 3344},
	"context reset x1":   {Allocs: 55, Bytes: 3296},
	"context reset x10":  {Allocs: 55, Bytes: 3296},
}

// serveOK answers one GET of url from the chat router and fails t unless it is a 200.
func serveOK(t *testing.T, rt *router, url string) {
	rec := httptest.NewRecorder()
	rt.handleOne(rec, httptest.NewRequest(http.MethodGet, url, http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body = %.200s", url, rec.Code, rec.Body.String())
	}
}

func TestReadCost_ChatLogReadsHoldTheirBudgets(t *testing.T) {
	testsupport.RequireCostBuild(t)
	if !testsupport.Alone(t) {
		return
	}
	const id = marotte.ChatID("c-longchat")
	for _, scale := range []int{1, 10} {
		s, lc := longChatStore(t, id, scale)
		rt := newRouter(s)
		newest := lc.entries[len(lc.entries)-1]
		reads := []struct {
			op   string
			url  string
			runs int
		}{
			{"window read", "/api/chats/" + string(id), testsupport.CostRuns(scale, 5, 3)},
			// The client's repair read for the last five entries of a turn.
			{"range read", fmt.Sprintf("/api/chats/%s/turns/%s?after=%d", id, lc.newest, newest.Seq-5), 201},
			// One turn's read, the same size at either scale.
			{"tool-call read", fmt.Sprintf("/api/chats/%s/turns/%s/tools/%s", id, lc.newest, lc.toolCall), 51},
		}
		for _, r := range reads {
			op := fmt.Sprintf("%s x%d", r.op, scale)
			t.Run(op, func(t *testing.T) {
				got := testsupport.MeasureCost(r.runs, func() { serveOK(t, rt, r.url) })
				testsupport.HoldCost(t, op, readCosts[op], got)
			})
		}
		// The steer hand-off's and the context-reset check's index reads; a session no turn was sent on walks every turn.
		indexReads := []struct {
			op   string
			read func(t *testing.T)
		}{
			{"steer hand-off", func(t *testing.T) {
				if _, err := s.ResentKeys(t.Context(), id); err != nil {
					t.Fatalf("ResentKeys: %v", err)
				}
			}},
			{"context reset", func(t *testing.T) {
				if holds, err := s.HoldsTurnsOf(t.Context(), id, "sess-unsent"); err != nil || holds {
					t.Fatalf("HoldsTurnsOf = %v, %v; want false for a session no turn was sent on", holds, err)
				}
			}},
		}
		for _, r := range indexReads {
			op := fmt.Sprintf("%s x%d", r.op, scale)
			t.Run(op, func(t *testing.T) {
				got := testsupport.MeasureCost(201, func() { r.read(t) })
				testsupport.HoldCost(t, op, readCosts[op], got)
			})
		}
	}
}

// A whole-log read allocates in proportion to the lines it decodes, however many turns hold them: a run's log holds a
// turn per started node, ten thousand at x10.
func TestReadCost_AWholeReadCostsItsLinesNotItsTurns(t *testing.T) {
	if !testsupport.Alone(t) {
		return
	}
	l := openRunLog(t, t.TempDir(), "wf_1")
	entries := make([]marotte.Entry, 0, 2000)
	for i := range 1000 {
		turn := fmt.Sprintf("t-%05d", i)
		entries = append(entries,
			marotte.Entry{ID: turn + "-0", Turn: turn, Kind: marotte.EntryKindTurnOpen, Payload: json.RawMessage(`{"source":"prompt","n":1}`)},
			marotte.Entry{ID: turn + "-1", Turn: turn, Kind: marotte.EntryKindTurnClose, Seq: 1, Payload: json.RawMessage(`{"outcome":"completed"}`)})
	}
	if err := l.Rewrite(t.Context(), entries); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	got := testsupport.MeasureCost(3, func() {
		if all, err := l.All(t.Context()); err != nil || len(all) != 2000 {
			t.Fatalf("All() = %d entries, err %v; want the 2,000 lines", len(all), err)
		}
	})

	// Measured: about 14 B per saved byte, 30 under -race; a query or a buffer for each turn would cost over 300.
	if limit := uint64(64 * l.size); got.Bytes > limit {
		t.Errorf("a whole read of a %d B log of 1,000 turns allocates %d B, over %d B", l.size, got.Bytes, limit)
	}
}
