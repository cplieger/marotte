package agent

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// The ready engine's status and marotte_engine_high_throughput_off carry why the newest generation runs without the
// high throughput optimizations; a report from an older generation changes neither, and the next generation starts
// with none. Not parallel: the gauge is global.
func TestEngineOwner_StatusCarriesWhyTheEngineRunsWithoutTheOptimizations(t *testing.T) {
	src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
	var published atomic.Int32
	o := ownerFixture(t, src, engineHooks{publish: func(*marotte.EngineStatus) { published.Add(1) }})
	o.sleep = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	o.start()
	waitGenerations(t, src, 1)
	waitReady(t, o, 1)
	if st := o.status(); st.HighThroughputOff != "" {
		t.Fatalf("HighThroughputOff = %q before any report, want empty", st.HighThroughputOff)
	}
	codes := marotte.ThroughputOffCodes()
	for _, code := range codes {
		before := published.Load()
		o.throughputDegraded(1, code)
		if published.Load() == before {
			t.Errorf("%s: no status was published", code)
		}
		if st := o.status(); st.HighThroughputOff != code {
			t.Errorf("HighThroughputOff = %q, want %q", st.HighThroughputOff, code)
		}
		for _, other := range codes {
			want := 0.0
			if other == code {
				want = 1
			}
			series := `marotte_engine_high_throughput_off{reason="` + string(other) + `"}`
			if v := testsupport.MetricValue(t, series); v != want {
				t.Errorf("with %s: %s = %v, want %v", code, series, v, want)
			}
		}
	}
	last := codes[len(codes)-1]
	o.throughputDegraded(0, codes[0])
	if st := o.status(); st.HighThroughputOff != last {
		t.Errorf("HighThroughputOff = %q after an older generation's report, want the newest's %q", st.HighThroughputOff, last)
	}
	first := src.current()
	first.crash()
	<-first.Done()
	waitGenerations(t, src, 2)
	waitReady(t, o, 2)
	if st := o.status(); st.HighThroughputOff != "" {
		t.Errorf("HighThroughputOff = %q in the next generation, want none until it reports", st.HighThroughputOff)
	}
}

// A generation that is not ready reports nothing, even when its spawn already said why it runs without the
// optimizations.
func TestEngineOwner_StatusCarriesNoThroughputReasonWhileNotReady(t *testing.T) {
	o := ownerFixture(t, noEngine{}, engineHooks{})
	o.mu.Lock()
	o.throughputOff = marotte.ThroughputOffNodeVersion
	o.mu.Unlock()
	if st := o.status(); st.State == marotte.EngineReady || st.HighThroughputOff != "" {
		t.Errorf("status = %q with HighThroughputOff %q, want a not-ready engine with none", st.State, st.HighThroughputOff)
	}
	series := `marotte_engine_high_throughput_off{reason="node_version"}`
	if v := testsupport.MetricValue(t, series); v != 0 {
		t.Errorf("%s = %v while no engine is ready, want 0", series, v)
	}
}
