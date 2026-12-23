package push

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/sse/v2"
	"github.com/cplieger/marotte/internal/liveness"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// The frame offered the notice to the profile's one page; once that page shows it, the profile has it and no push
// follows when the profile leaves.
func TestLedger_ShownNoticeIsNotPushedWhenTheProfileLeaves(t *testing.T) {
	r := newLedgerRig(t, epA)
	r.present(epA)
	r.view(epA, marotte.PageView{Page: "P1"})

	r.raise(t, finished("c1", "done"), 3)
	frames := r.framesNow()
	if len(frames) != 1 || frames[0].ID == "" {
		t.Fatalf("frames = %+v, want one carrying the notice's id", frames)
	}
	r.s.Shown(tagOf(epA), frames[0].ID)
	r.leave()

	if got := r.pushesTo(epA); len(got) != 0 {
		t.Errorf("pushes after the page showed the notice = %+v, want none", got)
	}
}

// A tab ack ends what it covers on every profile: B never saw the page, but its reader read the chat elsewhere.
func TestLedger_TabAckEndsAHeldNoticeOnEveryTag(t *testing.T) {
	r := newLedgerRig(t, epB)
	r.present(epB)

	r.raise(t, finished("c1", "done"), 3)
	r.s.Seen(marotte.TabKindChat, "c1", 3)
	r.leave()

	if got := r.pushesTo(epB); len(got) != 0 {
		t.Errorf("pushes after the chat was read up to the notice = %+v, want none", got)
	}
}

// A notice raised after the ack covering it announces nothing unread; one past the ack, or with no position, does.
func TestLedger_AckBeforeRaiseEndsTheNoticeAtRaise(t *testing.T) {
	for _, tc := range []struct {
		name     string
		position uint64
		pushed   int
	}{
		{"at the acked position", 3, 0},
		{"past the acked position", 4, 1},
		{"with no position", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLedgerRig(t, epB)
			r.present(epB)
			r.s.Seen(marotte.TabKindChat, "c1", 3)

			r.raise(t, finished("c1", "done"), tc.position)
			r.leave()

			var got []marotte.NotificationPayload
			if tc.pushed > 0 {
				got = r.awaitPushTo(t, epB)
			} else {
				got = r.pushesTo(epB)
			}
			if len(got) != tc.pushed {
				t.Errorf("pushes = %d, want %d", len(got), tc.pushed)
			}
		})
	}
}

// A page showing the notice's own chat is not offered it: the record is held, pushed if the profile leaves unread,
// ended if the reader acks.
func TestLedger_SubjectOnScreenHoldsTheNoticeForThatTag(t *testing.T) {
	onScreen := func(t *testing.T) *ledgerRig {
		t.Helper()
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.view(epA, marotte.PageView{Page: "P1", Visible: true, Focused: true, Tab: chatTab("c1")})
		r.raise(t, finished("c1", "done"), 3)
		return r
	}
	t.Run("the profile leaves unread", func(t *testing.T) {
		r := onScreen(t)
		r.leave()
		if got := r.awaitPushTo(t, epA); len(got) != 1 {
			t.Errorf("pushes = %d, want one: a locked phone never acked", len(got))
		}
	})
	t.Run("the reader acks", func(t *testing.T) {
		r := onScreen(t)
		r.s.Seen(marotte.TabKindChat, "c1", 3)
		r.leave()
		if got := r.pushesTo(epA); len(got) != 0 {
			t.Errorf("pushes after the ack = %+v, want none", got)
		}
	})
	t.Run("the page is offered nothing", func(t *testing.T) {
		r := onScreen(t)
		for _, f := range r.framesNow() {
			if slices.Contains(f.ShowIn, "P1") {
				t.Errorf("frame %+v offers the page already showing the chat", f)
			}
		}
	})
}

// An ask on screen is held like any notice, ended by its settle, and an ack ends no ask.
func TestLedger_AskOnScreenIsHeldUntilSettledOrGone(t *testing.T) {
	onScreen := func(t *testing.T) *ledgerRig {
		t.Helper()
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.view(epA, marotte.PageView{Page: "P1", Visible: true, Focused: true, Tab: chatTab("c1")})
		r.raise(t, askNotice("c1", "a7"), 0)
		return r
	}
	t.Run("the profile leaves", func(t *testing.T) {
		r := onScreen(t)
		r.leave()
		if got := r.awaitPushTo(t, epA); len(got) != 1 {
			t.Errorf("pushes = %d, want one", len(got))
		}
	})
	t.Run("the ask settles first", func(t *testing.T) {
		r := onScreen(t)
		r.s.Settled(marotte.ChatSubject("c1"), "a7")
		r.leave()
		if got := r.pushesTo(epA); len(got) != 0 {
			t.Errorf("pushes after the settle = %+v, want none", got)
		}
	})
	t.Run("an ack ends no ask", func(t *testing.T) {
		r := onScreen(t)
		r.s.Seen(marotte.TabKindChat, "c1", 3)
		r.leave()
		if got := r.awaitPushTo(t, epA); len(got) != 1 {
			t.Errorf("pushes = %d, want one", len(got))
		}
	})
}

// Each profile is offered one page, a page on a tab that is neither a chat nor a run included: the focused visible
// one, else the hidden one it has.
func TestLedger_OffersEachTagOnePage(t *testing.T) {
	r := newLedgerRig(t, epA, epB)
	r.present(epA)
	r.present(epB)
	r.view(epA, marotte.PageView{Page: "P1", Tab: chatTab("c2")})
	r.view(epA, marotte.PageView{Page: "P2", Visible: true, Focused: true})
	r.view(epB, marotte.PageView{Page: "Q1"})

	r.raise(t, finished("c1", "done"), 3)

	frames := r.framesNow()
	if len(frames) != 1 {
		t.Fatalf("frames = %+v, want one", frames)
	}
	if got := slices.Sorted(slices.Values(frames[0].ShowIn)); !slices.Equal(got, []string{"P2", "Q1"}) {
		t.Errorf("show_in = %v, want [P2 Q1]", got)
	}
}

// An offer the page never answers moves to the profile's next page within one alive window.
func TestLedger_UnansweredOfferMovesToTheNextPage(t *testing.T) {
	r := newLedgerRig(t, epA)
	r.present(epA)
	r.view(epA, marotte.PageView{Page: "P1", Visible: true, Focused: true})
	r.view(epA, marotte.PageView{Page: "P2"})

	r.raise(t, finished("c1", "done"), 3)
	if frames := r.framesNow(); len(frames) != 1 || !slices.Equal(frames[0].ShowIn, []string{"P1"}) {
		t.Fatalf("frames = %+v, want one offering P1", frames)
	}
	// Two half windows with an ack between, so the profile stays present while the offer ages past one window.
	for range 2 {
		r.clock.Advance(liveness.AliveWindow/2 + time.Millisecond)
		r.s.presence.Alive(tagOf(epA))
	}

	testsupport.Eventually(t, "a second frame", func() bool { return len(r.framesNow()) == 2 })
	if got := r.framesNow()[1]; !slices.Equal(got.ShowIn, []string{"P2"}) {
		t.Errorf("second frame show_in = %v, want [P2]", got.ShowIn)
	}
}

// A page's own gates refusing the notice leave the profile's push to go when it leaves.
func TestLedger_DeclinedOfferIsHeldForThePush(t *testing.T) {
	r := newLedgerRig(t, epA)
	r.present(epA)
	r.view(epA, marotte.PageView{Page: "P1"})

	r.raise(t, finished("c1", "done"), 3)
	frames := r.framesNow()
	if len(frames) != 1 || !slices.Equal(frames[0].ShowIn, []string{"P1"}) {
		t.Fatalf("frames = %+v, want one offering P1", frames)
	}
	r.s.Declined(tagOf(epA), frames[0].ID)
	r.leave()

	if got := r.awaitPushTo(t, epA); len(got) != 1 || got[0].ID != frames[0].ID {
		t.Errorf("pushes = %+v, want the declined notice once", got)
	}
}

// Undelivered records of one key push once, the newest payload; a record past its TTL is not pushed.
func TestLedger_TTLAndCoalescing(t *testing.T) {
	t.Run("coalescing", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.raise(t, finished("c1", "first"), 3)
		resetDebounce(r.s)
		r.raise(t, finished("c1", "second"), 4)
		r.leave()
		if got := r.awaitPushTo(t, epA); len(got) != 1 || got[0].Title != "second" {
			t.Errorf("pushes = %+v, want the second alone", got)
		}
	})
	t.Run("ttl", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.raise(t, finished("c1", "done"), 3)
		r.clock.Advance(ttlAgentFinished + time.Millisecond)
		if got := r.pushesTo(epA); len(got) != 0 {
			t.Errorf("pushes past the TTL = %+v, want none", got)
		}
	})
}

// The debounce bounds pushes, never what a present profile is finally told.
func TestLedger_DebouncedNonAskOnAPresentTag(t *testing.T) {
	t.Run("present at both raises", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.raise(t, finished("c1", "first"), 3)
		r.raise(t, finished("c1", "second"), 4)
		r.leave()
		if got := r.awaitPushTo(t, epA); len(got) != 1 || got[0].Title != "second" {
			t.Errorf("pushes = %+v, want one carrying the second", got)
		}
	})
	t.Run("gone, then present and debounced", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.raise(t, finished("c1", "first"), 3)
		r.present(epA)
		r.raise(t, finished("c1", "second"), 4)
		r.leave()
		if got := r.awaitPushTo(t, epA); len(got) != 1 || got[0].Title != "first" {
			t.Errorf("pushes = %+v, want the first alone", got)
		}
	})
	t.Run("gone at both", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.raise(t, finished("c1", "first"), 3)
		r.raise(t, finished("c1", "second"), 4)
		if got := r.awaitPushTo(t, epA); len(got) != 1 || got[0].Title != "first" {
			t.Errorf("pushes = %+v, want the first alone", got)
		}
	})
}

// A gone profile's page rows claim nothing: the notice is pushed at once and the rows are forgotten.
func TestLedger_GoneTagIgnoresItsPageRows(t *testing.T) {
	r := newLedgerRig(t, epA)
	r.present(epA)
	r.view(epA, marotte.PageView{Page: "P1", Visible: true, Focused: true, Tab: chatTab("c1")})
	r.s.presence.Observe(disconnected(tagOf(epA), sse.PresenceClosed))
	r.clock.Advance(liveness.ReconnectDelay + time.Millisecond)

	r.raise(t, finished("c1", "done"), 3)
	if got := r.pushes(); len(got) != 1 {
		t.Fatalf("pushes = %+v, want one at raise", got)
	}
	r.present(epA)
	r.raise(t, finished("c2", "other"), 3)
	for _, f := range r.framesNow() {
		if slices.Contains(f.ShowIn, "P1") {
			t.Errorf("frame %+v offers a page its gone profile reported before it left", f)
		}
	}
}

// A page that left the stream for a reload (another server process) keeps reporting its view while it shows the
// restart banner: its profile still reads gone, so a notice for the chat on screen is pushed, not held for it.
func TestLedger_APageOffTheStreamStillReportingIsPushed(t *testing.T) {
	r := newLedgerRig(t, epA)
	r.present(epA)
	r.s.presence.Observe(disconnected(tagOf(epA), sse.PresenceClosed))
	r.clock.Advance(liveness.ReconnectDelay + time.Millisecond)
	r.view(epA, marotte.PageView{Page: "P1", Visible: true, Focused: true, Tab: chatTab("c1")})

	r.raise(t, finished("c1", "done"), 3)
	if got := r.pushes(); len(got) != 1 {
		t.Fatalf("pushes = %+v, want one at raise", got)
	}
	if frames := r.framesNow(); len(frames) != 0 {
		t.Errorf("frames = %+v, want none offered to the page off the stream", frames)
	}
}

// A silence verdict on a socket still connected is no departure: once acks resume, the profile's hidden page, which
// re-reports only on a change, is offered the next notice.
func TestLedger_ASilenceFlapKeepsAHiddenPageOffered(t *testing.T) {
	for _, tc := range []struct {
		name string
		eps  []string
	}{
		{"subscribed", []string{epA}},
		{"no subscription", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLedgerRig(t, tc.eps...)
			r.present(epA)
			r.view(epA, marotte.PageView{Page: "P1"})
			r.leave()
			if !r.s.presence.Gone(tagOf(epA)) {
				t.Fatal("the silent profile reads present")
			}
			r.s.presence.Alive(tagOf(epA))

			r.raise(t, finished("c1", "done"), 3)
			if frames := r.framesNow(); len(frames) != 1 || !slices.Equal(frames[0].ShowIn, []string{"P1"}) {
				t.Errorf("frames = %+v, want one offering P1", frames)
			}
		})
	}
}

// A notice dropped as read at raise starts no push debounce: the next unread notice of its chat is pushed.
func TestLedger_ANoticeReadAtRaiseLeavesTheDebounceOpen(t *testing.T) {
	r := newLedgerRig(t, epA)
	r.s.Seen(marotte.TabKindChat, "c1", 3)

	r.raise(t, finished("c1", "read"), 3)
	r.raise(t, finished("c1", "unread"), 4)
	if got := r.awaitPushTo(t, epA); len(got) != 1 || got[0].Title != "unread" {
		t.Errorf("pushes = %+v, want the unread notice once", got)
	}
}

// A notice carries the time it was raised on both channels, and a push also carries when it was sent: a held one is
// pushed later with its raise time unchanged and the release as its send time, so the worker judges lateness by the
// time spent at the push service, never by the time the ledger held it.
func TestLedger_ThePushCarriesTheRaiseTimeAndTheSendTime(t *testing.T) {
	t.Run("sent at once", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		raisedAt := r.clock.Now().UnixMilli()
		r.raise(t, finished("c1", "done"), 3)
		got := r.awaitPushTo(t, epA)
		if len(got) != 1 || got[0].RaisedAt != raisedAt || got[0].PushedAt != raisedAt {
			t.Errorf("pushes = %+v, want one raised and sent at %d", got, raisedAt)
		}
	})
	t.Run("held, then released", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.view(epA, marotte.PageView{Page: "P1"})
		raisedAt := r.clock.Now().UnixMilli()

		r.raise(t, finished("c1", "done"), 3)
		r.clock.Advance(90 * time.Second)
		releasedAt := r.clock.Now().UnixMilli()

		frames := r.framesNow()
		if len(frames) == 0 || frames[0].RaisedAt != raisedAt || frames[0].PushedAt != 0 {
			t.Errorf("frames = %+v, want the first stamped raised_at %d and no pushed_at", frames, raisedAt)
		}
		got := r.awaitPushTo(t, epA)
		if len(got) != 1 || got[0].RaisedAt != raisedAt || got[0].PushedAt != releasedAt {
			t.Errorf("pushes = %+v, want one raised at %d and sent at the release, %d", got, raisedAt, releasedAt)
		}
	})
	t.Run("released together, sent one after another", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.raise(t, finished("c1", "first"), 3)
		r.raise(t, finished("c2", "second"), 3)
		var sentLate int64
		r.h.refuse = func(n int) int {
			if n == 1 {
				r.clock.Advance(3 * time.Minute)
				sentLate = r.clock.Now().UnixMilli()
			}
			return 0
		}
		r.leave()
		testsupport.Eventually(t, "both held pushes", func() bool { return len(r.pushes()) == 2 })
		got := r.pushes()
		if got[1].payload.Title != "second" || got[1].payload.PushedAt != sentLate {
			t.Errorf("second push = %+v, want it sent at %d, after the first push's 3 minutes", got[1].payload, sentLate)
		}
	})
}

// One beat sends the profile's released pushes in raise order, so where two share a Topic the push service keeps the
// newer one.
func TestLedger_ABeatSendsItsPushesInRaiseOrder(t *testing.T) {
	r := newLedgerRig(t, epA)
	r.present(epA)
	want := []string{"c1", "c2", "c3", "c4", "c5", "c6"}
	for _, id := range want {
		r.raise(t, finished(marotte.ChatID(id), id), 3)
	}
	r.leave()
	testsupport.Eventually(t, "every held push", func() bool { return len(r.pushes()) == len(want) })
	var got []string
	for _, d := range r.pushes() {
		got = append(got, d.payload.Title)
	}
	if !slices.Equal(got, want) {
		t.Errorf("push order = %v, want the raise order %v", got, want)
	}
}

// A held notice released later is pushed with what is left of its TTL, rounded up to a whole second, so the push
// service never keeps it past raise plus TTL; one with nothing left is dropped.
func TestLedger_AHeldNoticeIsPushedWithItsRemainingTTL(t *testing.T) {
	t.Run("time left", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.raise(t, finished("c1", "done"), 3)
		r.clock.Advance(20*time.Minute + 500*time.Millisecond)
		r.awaitPushTo(t, epA)
		if got := r.ttlsTo(epA); !slices.Equal(got, []string{"2400"}) {
			t.Errorf("TTLs = %v, want [2400]: an hour less 20m0.5s, rounded up", got)
		}
	})
	t.Run("none left", func(t *testing.T) {
		r := newLedgerRig(t, epA)
		r.present(epA)
		r.raise(t, finished("c1", "done"), 3)
		r.clock.Advance(ttlAgentFinished)
		if got := r.pushesTo(epA); len(got) != 0 {
			t.Errorf("pushes at the TTL's end = %+v, want none", got)
		}
	})
}

// A push the service refused for now is retried with what is left of its TTL, and once none is left it is not sent
// again.
func TestLedger_ARetriedPushSendsItsRemainingTTL(t *testing.T) {
	restoreBase := pushRetryBase
	pushRetryBase = time.Microsecond
	t.Cleanup(func() { pushRetryBase = restoreBase })

	cases := []struct {
		name   string
		waited time.Duration
		want   []string
	}{
		{"time left", 10 * time.Minute, []string{"3600", "3000"}},
		{"none left", ttlAgentFinished, []string{"3600"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newLedgerRig(t, epA)
			r.h.refuse = func(n int) int {
				if n > 1 {
					return 0
				}
				r.clock.Advance(tc.waited)
				return http.StatusServiceUnavailable
			}
			r.raise(t, finished("c1", "done"), 3)
			if got := r.tried(); !slices.Equal(got, tc.want) {
				t.Errorf("TTLs tried = %v, want %v", got, tc.want)
			}
		})
	}
}
