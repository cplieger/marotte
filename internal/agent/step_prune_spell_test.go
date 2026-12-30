package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
)

// writeSamples appends one step-bucket index-write line costing ms at each of at.
func (p *pruneRig) writeSamples(t *testing.T, ms int, at ...time.Time) {
	t.Helper()
	var b strings.Builder
	for _, a := range at {
		b.WriteString(indexLine(a, ms) + "\n")
	}
	appendKiroLog(t, p.logDir, b.String())
}

// stamps is n instants every gap, the last one at end.
func stamps(n int, gap time.Duration, end time.Time) []time.Time {
	out := make([]time.Time, n)
	for i := range out {
		out[i] = end.Add(-time.Duration(n-1-i) * gap)
	}
	return out
}

// windowAt is the instant offset into the window that ends at end.
func windowAt(end time.Time, offset time.Duration) time.Time { return end.Add(-pruneWindow + offset) }

// A burst is never acted on alone, however slow: the window needs slow writes through it.
func TestPruneStepLogs_ABurstOfSlowWritesRemovesNothing(t *testing.T) {
	cases := []struct {
		name  string
		write func(p *pruneRig, end time.Time)
	}{
		{name: "20 writes in 19 s on a quiet engine", write: func(p *pruneRig, end time.Time) {
			p.writeSamples(t, 1000, stamps(20, time.Second, end)...)
		}},
		{name: "40 writes in 39 s on a quiet engine", write: func(p *pruneRig, end time.Time) {
			p.writeSamples(t, 1000, stamps(40, time.Second, end)...)
		}},
		{name: "three clusters, one in each five minutes", write: func(p *pruneRig, end time.Time) {
			for _, at := range []time.Duration{4 * time.Minute, 9 * time.Minute, pruneWindow - 8*time.Second} {
				p.writeSamples(t, 1000, stamps(8, time.Second, windowAt(end, at+7*time.Second))...)
			}
		}},
		{name: "eleven slow minutes whose slow writes span under 10 minutes", write: func(p *pruneRig, end time.Time) {
			// A cheap write at 4:01 and seven slow ones at 4:53 to 4:59, two slow in each minute from 5:00 to 14:00,
			// a slow one at 14:30 and a cheap newest at 15:00: every five minutes slow, eleven slow minutes, slow
			// from 4:53 to 14:30 only, while the slow minutes' cheap writes reach from 4:01 to 15:00.
			p.writeSamples(t, 100, windowAt(end, 4*time.Minute+time.Second))
			p.writeSamples(t, 1000, stamps(7, time.Second, windowAt(end, 4*time.Minute+59*time.Second))...)
			for m := 5; m < 14; m++ {
				p.writeSamples(t, 1000, windowAt(end, time.Duration(m)*time.Minute+20*time.Second),
					windowAt(end, time.Duration(m+1)*time.Minute))
			}
			p.writeSamples(t, 1000, windowAt(end, 14*time.Minute+30*time.Second))
			p.writeSamples(t, 100, end)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := capture.Default(t)
			p := newPruneRig(t)
			_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
			tc.write(p, p.now)

			p.evaluate(t)

			if n := len(ft.ids()); n != 0 {
				t.Errorf("trimmed %d runs, want none: a burst is not slow writes through the window", n)
			}
			if n := rec.Count("step-log prune: removed the step logs"); n != 0 {
				t.Errorf("logged %d prunes, want none", n)
			}
		})
	}
}

// slowMinutes writes two samples in each of the window's fifteen minutes, at :20 and at the minute's end, costing
// 100 ms in the cheap minutes and 1000 ms in the others; the newest is at end.
func (p *pruneRig) slowMinutes(t *testing.T, end time.Time, cheap ...int) {
	t.Helper()
	for m := range 15 {
		ms := 1000
		for _, c := range cheap {
			if c == m {
				ms = 100
			}
		}
		p.writeSamples(t, ms, windowAt(end, time.Duration(m)*time.Minute+20*time.Second),
			windowAt(end, time.Duration(m+1)*time.Minute))
	}
}

// Slow writes through the window trim: every five minutes slow, at least ten slow minutes.
func TestPruneStepLogs_SlowWritesThroughTheWindowTrim(t *testing.T) {
	cases := []struct {
		name  string
		cheap []int
		trims bool
	}{
		{name: "every minute slow", trims: true},
		{name: "ten slow minutes", cheap: []int{0, 2, 5, 7, 10}, trims: true},
		{name: "nine slow minutes", cheap: []int{0, 2, 5, 7, 10, 12}},
		{name: "three cheap minutes in the first five", cheap: []int{1, 2, 3}},
		{name: "the first five minutes cheap", cheap: []int{0, 1, 2, 3, 4}},
		{name: "the last five minutes cheap", cheap: []int{10, 11, 12, 13, 14}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPruneRig(t)
			_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
			p.slowMinutes(t, p.now, tc.cheap...)

			p.evaluate(t)

			if got := len(ft.ids()) > 0; got != tc.trims {
				t.Errorf("trimmed %d runs, want a batch %v", len(ft.ids()), tc.trims)
			}
		})
	}
}

// Each five minutes of the window needs seven samples: seven in each judges, six in the first does not.
func TestPruneStepLogs_NeedsSevenSamplesInEveryFiveMinutes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first int
		trims bool
	}{{name: "seven in each", first: 7, trims: true}, {name: "six in the first", first: 6}} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPruneRig(t)
			_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
			for s := range 3 {
				n := 7
				if s == 0 {
					n = tc.first
				}
				// Every 40 s back from the slice's end: each slice's samples fall in five of its minutes.
				for j := range n {
					p.writeSamples(t, 1000, windowAt(p.now, time.Duration(s+1)*5*time.Minute-time.Duration(j)*40*time.Second))
				}
			}

			p.evaluate(t)

			if got := len(ft.ids()) > 0; got != tc.trims {
				t.Errorf("trimmed %d runs, want a batch %v", len(ft.ids()), tc.trims)
			}
		})
	}
}

// A log behind by half an hour delivers, after the cooldown, slow writes stamped before the batch finished: they
// cannot have measured it, so they judge nothing. Slow writes stamped after it do.
func TestPruneStepLogs_JudgesOnlyWritesStampedAfterTheBatchFinished(t *testing.T) {
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 400, 100, tenDaysAgo()))
	batchEnd := p.now
	p.writeSamples(t, 1000, stamps(30, 30*time.Second, batchEnd.Add(-30*time.Minute))...)
	p.evaluate(t)
	first := len(ft.ids())
	if first == 0 {
		t.Fatal("Setup: the lagging log's first window trimmed nothing")
	}

	p.advance(pruneCooldown + pruneEvery)
	p.writeSamples(t, 1000, stamps(30, 30*time.Second, batchEnd.Add(-5*time.Second))...)
	p.evaluate(t)
	if got := len(ft.ids()); got != first {
		t.Fatalf("trims = %d after writes stamped before the batch finished, want still %d", got, first)
	}

	p.writeSamples(t, 1000, stamps(30, 30*time.Second, p.now)...)
	p.evaluate(t)
	if got := len(ft.ids()); got == first {
		t.Error("slow writes stamped after the batch finished judged nothing, want a second batch")
	}
}
