package archive

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/testsupport"
)

const day = 24 * time.Hour

func TestPurge_DeletesWhatNobodyUsedSinceTheCutoff(t *testing.T) {
	sched, chats := newTestScheduler(day)
	chats.aged("older", 25*time.Hour)
	chats.aged("newer", 23*time.Hour)
	chats.set("used-again", fakeChat{lastUse: time.Now().Add(-25 * time.Hour), usedSince: true})

	res := sched.purge(t.Context(), day)

	if chats.has("older") || !chats.has("newer") || !chats.has("used-again") {
		t.Errorf("older held %v, newer held %v, used-again held %v; want only older gone", chats.has("older"), chats.has("newer"), chats.has("used-again"))
	}
	if res.Purged != 1 || res.Kept != 2 || res.Errors != 0 {
		t.Errorf("purge = %+v, want one deleted, two kept and no error", res)
	}
}

// A pass that does not know which chats there are, or which workflows are unfinished, deletes none.
func TestPurge_DeletesNothingWhileItIsNotKnownWhatIsInUse(t *testing.T) {
	for name, fail := range map[string]func(f *fakeChats){
		"the chats":                func(f *fakeChats) { f.unlisted = errors.New("the file does not open") },
		"the unfinished workflows": func(f *fakeChats) { f.unread = errors.New("permission denied") },
	} {
		t.Run(name, func(t *testing.T) {
			sched, chats := newTestScheduler(day)
			chats.aged("older", 48*time.Hour)
			fail(chats)

			res := sched.purge(t.Context(), day)

			if res.Purged != 0 || res.Errors != 1 || !chats.has("older") {
				t.Errorf("purge = %+v, chat held %v; want an error and nothing deleted", res, chats.has("older"))
			}
		})
	}
}

// A pass can take minutes, so what kiro-cli runs is read again before a chat goes.
func TestPurge_AWorkflowResumedDuringThePassKeepsItsChat(t *testing.T) {
	sched, chats := newTestScheduler(day)
	chats.aged("resumed", 48*time.Hour)
	chats.resumed = "resumed"

	res := sched.purge(t.Context(), day)

	if res.Purged != 0 || res.KeptBy["run"] != 1 || !chats.has("resumed") {
		t.Errorf("purge = %+v, chat held %v; want it kept by its run", res, chats.has("resumed"))
	}
}

func TestPurge_AChatThatCannotBeJudgedIsKeptAndCounted(t *testing.T) {
	sched, chats := newTestScheduler(day)
	chats.set("corrupt", fakeChat{lastUse: time.Now().Add(-72 * time.Hour), err: errors.New("decode")})

	if res := sched.purge(t.Context(), day); res.Errors != 1 || res.Purged != 0 || !chats.has("corrupt") {
		t.Errorf("purge = %+v, chat held %v; want one error and the chat kept", res, chats.has("corrupt"))
	}
}

// Its deadline is already past, so a timer aimed at it would fire immediately, delete nothing and re-arm forever.
func TestPurge_AChatKeptPastItsAgeContributesNoDeadline(t *testing.T) {
	sched, chats := newTestScheduler(day)
	chats.set("held", fakeChat{lastUse: time.Now().Add(-72 * time.Hour), keptBy: "tab"})

	res := sched.purge(t.Context(), day)

	if res.Kept != 1 || !res.NextDeadline.IsZero() || res.KeptBy["tab"] != 1 {
		t.Errorf("purge = %+v, want one kept by its tab and no deadline", res)
	}
}

// capturePurgeLogs redirects the slog default into a buffer for one test; tests using it must not run in parallel.
func capturePurgeLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

// TestPurge_PassSummaryReportsWhatThePassDid: the summary is the operator's only record of a purge, and a pass with no
// failure is not announced as one.
func TestPurge_PassSummaryReportsWhatThePassDid(t *testing.T) {
	sched, chats := newTestScheduler(day)
	chats.aged("gone0001", 48*time.Hour)
	chats.aged("kept0001", 1*time.Hour)
	buf := capturePurgeLogs(t)

	sched.purge(t.Context(), day)

	got := buf.String()
	for _, want := range []string{"purged=1", "kept=1"} {
		if !strings.Contains(got, want) {
			t.Errorf("purge summary = %q, want it to contain %q (one stale chat, one fresh one)", got, want)
		}
	}
	if lines := passLines(buf); len(lines) != 1 || !strings.Contains(lines[0], "level=INFO") {
		t.Errorf("pass lines = %q, want exactly one at INFO: nothing failed in this pass", lines)
	}
}

// passLines are the captured records of the pass's line, one per element.
func passLines(buf *bytes.Buffer) []string {
	var out []string
	for line := range strings.Lines(buf.String()) {
		if strings.Contains(line, `msg="chat purge: pass complete"`) {
			out = append(out, line)
		}
	}
	return out
}

// TestPurge_OnePassLineCarriesOnlyTheReasonsThatKeptAChat: a pass is one line, and its kept_by fields name each
// reason that kept a chat past retention, with no field for a reason that kept none.
func TestPurge_OnePassLineCarriesOnlyTheReasonsThatKeptAChat(t *testing.T) {
	t.Run("none_kept", func(t *testing.T) {
		sched, _ := newTestScheduler(day)
		buf := capturePurgeLogs(t)

		sched.purge(t.Context(), day)

		lines := passLines(buf)
		if len(lines) != 1 || strings.Count(buf.String(), "chat purge:") != 1 {
			t.Fatalf("logs = %q, want exactly one chat purge line, the pass line", buf.String())
		}
		if !strings.Contains(lines[0], "level=INFO") || strings.Contains(lines[0], "kept_by") {
			t.Errorf("pass line = %q, want INFO with no kept_by field", lines[0])
		}
	})
	t.Run("one_each", func(t *testing.T) {
		sched, chats := newTestScheduler(day)
		old := time.Now().Add(-72 * time.Hour)
		chats.set("a", fakeChat{lastUse: old, keptBy: "run"})
		chats.set("b", fakeChat{lastUse: old, keptBy: "words"})
		chats.set("c", fakeChat{lastUse: time.Now(), keptBy: "tab"})
		chats.set("d", fakeChat{lastUse: old, keptBy: "bot"})
		buf := capturePurgeLogs(t)

		sched.purge(t.Context(), day)

		lines := passLines(buf)
		if len(lines) != 1 {
			t.Fatalf("pass lines = %q, want exactly one", lines)
		}
		for _, want := range []string{" kept_by.run=1", " kept_by.words=1", " kept_by.bot=1"} {
			if !strings.Contains(lines[0], want) {
				t.Errorf("pass line lacks %q: %q", want, lines[0])
			}
		}
		if strings.Contains(lines[0], "kept_by.tab") {
			t.Errorf("pass line = %q, want no kept_by.tab: a chat inside the window is not kept by its tab", lines[0])
		}
	})
}

// TestPurge_APassWithErrorsIsOneWarn: a chat the pass could not read is kept, and the pass's one line says so at
// WARN.
func TestPurge_APassWithErrorsIsOneWarn(t *testing.T) {
	sched, chats := newTestScheduler(day)
	chats.set("bad", fakeChat{lastUse: time.Now().Add(-72 * time.Hour), err: errors.New("unreadable header")})
	buf := capturePurgeLogs(t)

	sched.purge(t.Context(), day)

	lines := passLines(buf)
	if len(lines) != 1 || !strings.Contains(lines[0], "level=WARN") || !strings.Contains(lines[0], "errors=1") {
		t.Errorf("pass lines = %q, want exactly one, at WARN with errors=1", lines)
	}
}

// TestPurgeScheduler_InitialEvaluationPurges verifies Start runs an initial purge evaluation that removes an
// over-retention chat.
func TestPurgeScheduler_InitialEvaluationPurges(t *testing.T) {
	sched, chats := newTestScheduler(day)
	chats.aged("sched1", 48*time.Hour)

	sched.Start(t.Context())
	defer sched.Stop()

	if got := recvWithin(t, chats.deleted, 3*time.Second); got != "sched1" {
		t.Errorf("initial evaluation purged %q, want sched1", got)
	}
}

// TestPurgeScheduler_ReArmsAndProcessesSecondTrigger verifies the loop keeps processing triggers after the first pass.
func TestPurgeScheduler_ReArmsAndProcessesSecondTrigger(t *testing.T) {
	sched, chats := newTestScheduler(day)
	chats.aged("first", 48*time.Hour)

	sched.Start(t.Context())
	defer sched.Stop()

	if got := recvWithin(t, chats.deleted, 3*time.Second); got != "first" {
		t.Fatalf("first pass purged %q, want first", got)
	}

	chats.aged("second", 48*time.Hour)
	sched.Trigger()
	if got := recvWithin(t, chats.deleted, 3*time.Second); got != "second" {
		t.Errorf("second trigger purged %q, want second", got)
	}
}

// Several wishes during one pass are one more pass.
func TestPurgeScheduler_TriggersDuringAPassGiveOneMore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		began, end := make(chan struct{}, 8), make(chan struct{})
		sched, _ := newTestScheduler(0, func(context.Context) PurgeResult {
			began <- struct{}{}
			<-end
			return PurgeResult{}
		})
		sched.Start(t.Context())
		<-began

		for range 3 {
			sched.Trigger()
		}
		close(end)
		synctest.Wait()

		if got := len(began); got != 1 {
			t.Errorf("three triggers during a pass gave %d more passes, want 1", got)
		}
		sched.Stop()
	})
}

// TestPurgeScheduler_ZeroRetentionSkipsPurge verifies a retention of 0 ("keep forever") disables purging entirely.
func TestPurgeScheduler_ZeroRetentionSkipsPurge(t *testing.T) {
	sched, chats := newTestScheduler(0)
	chats.aged("keepforever", 9000*time.Hour)

	sched.Start(t.Context())
	sched.Stop()

	select {
	case id := <-chats.deleted:
		t.Errorf("retention 0 purged %q, want nothing purged", id)
	default:
	}
	if !chats.has("keepforever") {
		t.Errorf("retention 0 deleted a chat")
	}
}

// TestPurgeScheduler_StopClosesDone verifies Stop drains the scheduler goroutine and is safe to call more than once.
func TestPurgeScheduler_StopClosesDone(t *testing.T) {
	sched, _ := newTestScheduler(day)
	sched.Start(t.Context())
	sched.Stop()

	select {
	case <-sched.done:
	default:
		t.Error("done channel not closed after Stop()")
	}

	sched.Stop()
}

// TestPurgeScheduler_ContextCancellationStopsLoop pins the ctx exit arm: asserting through Stop would pass even if
// that arm were gone.
func TestPurgeScheduler_ContextCancellationStopsLoop(t *testing.T) {
	sched, _ := newTestScheduler(day)
	ctx, cancel := context.WithCancel(t.Context())
	sched.Start(ctx)

	cancel()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-sched.done:
	case <-timer.C:
		t.Fatal("scheduler goroutine did not exit after context cancellation")
	}
}

// TestPurgeScheduler_TriggerAfterStopIsNoop verifies Trigger is a safe no-op once the scheduler is stopped.
func TestPurgeScheduler_TriggerAfterStopIsNoop(t *testing.T) {
	sched, _ := newTestScheduler(day)
	sched.Start(t.Context())
	sched.Stop()
	sched.Trigger()
}

// TestPurgeScheduler_StopWithoutStart verifies Stop is safe before Start.
func TestPurgeScheduler_StopWithoutStart(t *testing.T) {
	sched, _ := newTestScheduler(day)
	sched.Stop()
}

// TestPurgeScheduler_APassWithNothingToPurgeBacksOff: a kept chat must not pin the wake-up in the past, or the loop
// re-scans every few seconds forever.
func TestPurgeScheduler_APassWithNothingToPurgeBacksOff(t *testing.T) {
	sched, chats := newTestScheduler(time.Hour)
	chats.set("pinned", fakeChat{lastUse: time.Now().Add(-500 * time.Hour), keptBy: "tab"})

	first := sched.armWait(time.Hour, sched.purge(t.Context(), time.Hour))
	if first < idleBase {
		t.Fatalf("first idle wait = %v, want at least %v: a kept chat must not pull the "+
			"wake-up down to the floor", first, idleBase)
	}
	second := sched.armWait(time.Hour, sched.purge(t.Context(), time.Hour))
	if second <= first {
		t.Errorf("second idle wait = %v, want longer than the first (%v): consecutive passes "+
			"that purge nothing must back off", second, first)
	}
	if !chats.has("pinned") {
		t.Error("the kept chat was purged; the premise of this test is gone")
	}
}

// Retention off is not a reason to go dark, and not a reason to spin either: the settings path does not Trigger, so
// the loop re-checks on the ceiling.
func TestPurgeScheduler_RetentionOffWaitsTheCeiling(t *testing.T) {
	sched, _ := newTestScheduler(0)

	if got := sched.armWait(0, PurgeResult{}); got != maxWait {
		t.Errorf("armWait(retention off) = %v, want the %v ceiling", got, maxWait)
	}
}

// TestPurgeScheduler_ArmsTheEarliestAgeKeptDeadline: a chat kept on age arms a timer at its own deadline (last use
// plus window).
func TestPurgeScheduler_ArmsTheEarliestAgeKeptDeadline(t *testing.T) {
	retention := time.Hour
	sched, chats := newTestScheduler(retention)
	chats.aged("nearer", 50*time.Minute)
	chats.aged("farther", 10*time.Minute)

	res := sched.purge(t.Context(), retention)
	if res.NextDeadline.IsZero() {
		t.Fatal("a pass that kept a chat on age reported no deadline; the loop has nothing to arm")
	}
	got := sched.armWait(retention, res)
	if got < 9*time.Minute || got > 11*time.Minute {
		t.Errorf("armWait = %v, want ~10m (a chat 50m into a 1h window)", got)
	}
}

// A deadline moments away, or already reached, arms the floor rather than a zero-length timer.
func TestPurgeScheduler_FloorsADeadlineThatIsUponUs(t *testing.T) {
	sched, _ := newTestScheduler(time.Hour)

	got := sched.armWait(time.Hour, PurgeResult{Kept: 1, NextDeadline: time.Now()})
	if got != minWait {
		t.Errorf("armWait for a deadline that is upon us = %v, want the %v floor", got, minWait)
	}
}

// A pass that PURGED something resets the back-off, so the next idle pass starts from the base again.
func TestPurgeScheduler_APurgeResetsTheBackOff(t *testing.T) {
	sched, _ := newTestScheduler(time.Hour)

	for range 4 {
		sched.armWait(time.Hour, PurgeResult{})
	}
	grown := sched.idleWait
	if grown <= idleBase {
		t.Fatalf("idle wait after four empty passes = %v, want more than %v", grown, idleBase)
	}
	if got := sched.armWait(time.Hour, PurgeResult{Purged: 1}); got != idleBase {
		t.Errorf("armWait after a pass that purged = %v, want the %v base (grown wait was %v)",
			got, idleBase, grown)
	}
}

// TestPurgeScheduler_AlwaysArmsATimer: purgeAndReschedule never returns a nil timer, or after an empty dir or "keep
// forever" the loop has no wake-up but Trigger.
func TestPurgeScheduler_AlwaysArmsATimer(t *testing.T) {
	cases := map[string]struct {
		aged      bool
		retention time.Duration
	}{
		"empty_directory_retention_on":  {aged: false, retention: 24 * time.Hour},
		"chats_present_retention_off":   {aged: true, retention: 0},
		"empty_directory_retention_off": {aged: false, retention: 0},
		"keep_forever":                  {aged: true, retention: -1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sched, chats := newTestScheduler(tc.retention)
			if tc.aged {
				chats.aged("aged", 48*time.Hour)
			}

			timer, timerC := sched.purgeAndReschedule(t.Context())
			if timer == nil || timerC == nil {
				t.Fatalf("purgeAndReschedule() = (%v, %v), want an armed timer", timer, timerC)
			}
			timer.Stop()
		})
	}
}

// TestPurgeScheduler_CapsTheArmedWait asserts that without the cap a 30-day retention sleeps ~30 days and no settings
// change can shorten it. The premise (deadline beyond the ceiling) is asserted first.
func TestPurgeScheduler_CapsTheArmedWait(t *testing.T) {
	retention := 30 * 24 * time.Hour
	sched, chats := newTestScheduler(retention)
	chats.aged("fresh", 0)

	res := sched.purge(t.Context(), retention)
	natural := time.Until(res.NextDeadline)
	if natural <= maxWait {
		t.Fatalf("natural wait %v does not exceed the %v ceiling, so this test's "+
			"premise no longer holds; pick a longer retention", natural, maxWait)
	}
	if armed := sched.armWait(retention, res); armed != maxWait {
		t.Errorf("armWait = %v, want the %v ceiling (natural wait was %v)", armed, maxWait, natural)
	}
}

// TestPurgeScheduler_ATriggerEndsTheIdleBackOff: a pass where every chat is kept lands on the idle wait (ceiling an
// hour), so the end of the last keep reason must Trigger a pass or the chat outlives its window by up to that hour.
func TestPurgeScheduler_ATriggerEndsTheIdleBackOff(t *testing.T) {
	sched, chats := newTestScheduler(time.Hour)
	old := time.Now().Add(-500 * time.Hour)
	chats.set("pinned", fakeChat{lastUse: old, keptBy: "tab"})

	sched.Start(t.Context())
	defer sched.Stop()
	deadline := time.Now().Add(3 * time.Second)
	for chats.callCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the first pass never asked the store about the chat")
		}
		time.Sleep(time.Millisecond)
	}
	if !chats.has("pinned") {
		t.Fatal("Setup: the kept chat was purged on the first pass, so there is no back-off to end")
	}

	chats.set("pinned", fakeChat{lastUse: old})
	sched.Trigger()

	if got := recvWithin(t, chats.deleted, 3*time.Second); got != "pinned" {
		t.Errorf("the pass a Trigger ran purged %q, want pinned", got)
	}
}

// TestPurgeScheduler_SidePassRunsWithChatRetentionOff: a side pass reads its own setting, where a zero window means
// "now", not "never".
func TestPurgeScheduler_SidePassRunsWithChatRetentionOff(t *testing.T) {
	calls := 0
	sched, _ := newTestScheduler(0, func(context.Context) PurgeResult { calls++; return PurgeResult{Purged: 1} })

	timer, _ := sched.purgeAndReschedule(t.Context())
	if timer != nil {
		timer.Stop()
	}

	if calls != 1 {
		t.Errorf("purgeAndReschedule(retention off) ran the side pass %d times, want 1", calls)
	}
}

// A side pass's deadline arms the timer even with chat retention off; otherwise a run kept on age would wait the hour
// ceiling past its own deadline.
func TestPurgeScheduler_ASidePassDeadlineArmsUnderRetentionOff(t *testing.T) {
	sched, _ := newTestScheduler(0)
	deadline := time.Now().Add(10 * time.Minute)

	got := sched.armWait(0, PurgeResult{NextDeadline: deadline})

	if got >= maxWait || got < 9*time.Minute {
		t.Errorf("armWait(retention off, deadline in 10m) = %v, want about 10m", got)
	}
}

func TestMergePurgeResults_SumsCountsAndKeepsTheEarlierDeadline(t *testing.T) {
	early := time.Now().Add(time.Minute)
	late := early.Add(time.Hour)
	cases := []struct {
		desc string
		a, b PurgeResult
		want time.Time
	}{
		{desc: "first_earlier", a: PurgeResult{NextDeadline: early}, b: PurgeResult{NextDeadline: late}, want: early},
		{desc: "second_earlier", a: PurgeResult{NextDeadline: late}, b: PurgeResult{NextDeadline: early}, want: early},
		{desc: "first_zero", b: PurgeResult{NextDeadline: late}, want: late},
		{desc: "second_zero", a: PurgeResult{NextDeadline: late}, want: late},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			tc.a.Purged, tc.a.Kept, tc.a.Errors = 1, 2, 3
			tc.b.Purged, tc.b.Kept, tc.b.Errors = 10, 20, 30
			tc.a.KeptBy = map[string]int{"tab": 1, "run": 2}
			tc.b.KeptBy = map[string]int{"tab": 4}
			got := mergePurgeResults(tc.a, tc.b)
			if !got.NextDeadline.Equal(tc.want) {
				t.Errorf("mergePurgeResults().NextDeadline = %v, want %v", got.NextDeadline, tc.want)
			}
			if got.Purged != 11 || got.Kept != 22 || got.Errors != 33 {
				t.Errorf("mergePurgeResults() counts = %d/%d/%d, want 11/22/33", got.Purged, got.Kept, got.Errors)
			}
			if got.KeptBy["tab"] != 5 || got.KeptBy["run"] != 2 {
				t.Errorf("mergePurgeResults().KeptBy = %v, want tab 5, run 2", got.KeptBy)
			}
		})
	}
}

// Each pass sets the retention deadline gauge to its next wake, and the last-success gauge only when no side pass
// reported an error. Serial: the gauges are process-wide.
func TestPurgeScheduler_ExportsItsDeadlineAndLastSuccess(t *testing.T) {
	const deadline = "marotte_retention_deadline_timestamp_seconds"
	const success = "marotte_retention_last_success_timestamp_seconds"
	errs := 0
	sched, _ := newTestScheduler(0, func(context.Context) PurgeResult { return PurgeResult{Errors: errs} })

	before := time.Now()
	timer, _ := sched.purgeAndReschedule(t.Context())
	timer.Stop()

	gotDeadline := testsupport.MetricValue(t, deadline)
	if want := before.Add(maxWait); gotDeadline < float64(want.Unix()-1) || gotDeadline > float64(time.Now().Add(maxWait).Unix()+1) {
		t.Errorf("%s = %v, want about %d, the keep-forever ceiling's wake", deadline, gotDeadline, want.Unix())
	}
	firstSuccess := testsupport.MetricValue(t, success)
	if firstSuccess < float64(before.Unix()) {
		t.Errorf("%s = %v after an error-free pass, want at least %d", success, firstSuccess, before.Unix())
	}

	errs = 1
	time.Sleep(1100 * time.Millisecond) // the gauge has second resolution
	timer, _ = sched.purgeAndReschedule(t.Context())
	timer.Stop()

	if got := testsupport.MetricValue(t, success); got != firstSuccess {
		t.Errorf("%s moved to %v after a pass with an error, want it left at %v", success, got, firstSuccess)
	}
}
