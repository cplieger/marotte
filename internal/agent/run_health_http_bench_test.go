package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The health read is a map walk over what marotte holds: 128 leased runs, each with a running step, answer in well
// under a millisecond of CPU.
func BenchmarkRunsHealth_AllOf128Runs(b *testing.B) {
	g := newAttnRig(b, nil)
	for i := range 128 {
		id := fmt.Sprintf("wf_%016x", 0xb000+i)
		g.launch(b, id, "bench")
		lane := fmt.Sprintf("lane-%d", i)
		g.openStep(b, id, lane)
		g.read(b, id, runningTree(b, id, lane))
	}
	mux := http.NewServeMux()
	(&runRoutes{runs: g.h.runs, epoch: g.h.Epoch}).register(mux)
	b.ReportAllocs()
	for b.Loop() {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/api/runs/health?all=1", nil))
		if rec.Code != http.StatusOK {
			b.Fatalf("GET /api/runs/health?all=1 = %d %s", rec.Code, rec.Body)
		}
	}
}
