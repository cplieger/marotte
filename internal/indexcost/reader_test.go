package indexcost

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// kiroCLI350Line is one index-write line as kiro-cli 3.5.0 writes it to kiro.log.
const kiroCLI350Line = `{"timestamp":"2026-11-20T19:21:38.503Z","level":"info","message":"fs.sessionIndexRmw.ok {\"system\":\"fs\",\"bucket\":\"1eb541da4f91b9f3\",\"durationMs\":592}"}`

var t0 = time.Date(2026, 11, 20, 19, 0, 0, 0, time.UTC)

// line is an index-write line in kiro-cli 3.5.0's shape.
func line(at time.Time, bucket string, ms int) string {
	return fmt.Sprintf(`{"timestamp":%q,"level":"info","message":"fs.sessionIndexRmw.ok {\"system\":\"fs\",\"bucket\":\"%s\",\"durationMs\":%d}"}`+"\n",
		at.UTC().Format("2006-01-02T15:04:05.000Z"), bucket, ms)
}

func appendLog(t *testing.T, dir, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, "kiro.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("Setup: open kiro.log: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatalf("Setup: append kiro.log: %v", err)
	}
}

func mustRead(t *testing.T, r *Reader, dir string) ReadResult {
	t.Helper()
	res, err := r.Read(dir)
	if err != nil {
		t.Fatalf("Read(%s): %v", dir, err)
	}
	return res
}

func TestReader_DecodesKiroCLI350Line(t *testing.T) {
	dir := t.TempDir()
	appendLog(t, dir, `{"timestamp":"2026-11-20T19:21:38.400Z","level":"info","message":"session/new ok"}`+"\n"+kiroCLI350Line+"\n")
	r := NewReader(15 * time.Minute)
	res := mustRead(t, r, dir)
	want := time.Date(2026, 11, 20, 19, 21, 38, 503_000_000, time.UTC)
	if got := res.Newest["1eb541da4f91b9f3"]; !got.Equal(want) {
		t.Errorf("Newest[bucket] = %v, want the line's own timestamp %v", got, want)
	}
	samples, newest := r.Window("1eb541da4f91b9f3", time.Time{})
	costs := costsOf(samples, newest)
	if len(costs) != 1 || costs[0] != 592*time.Millisecond {
		t.Errorf("Window costs = %v, want [592ms]", costs)
	}
	if !newest.Equal(want) {
		t.Errorf("Window newest = %v, want %v", newest, want)
	}
	if res.ParseFailures != 0 {
		t.Errorf("ParseFailures = %d, want 0 (a line without the marker is no failure)", res.ParseFailures)
	}
}

func TestReader_KeepsEachBucketsWindowFromItsOwnNewest(t *testing.T) {
	dir := t.TempDir()
	appendLog(t, dir, line(t0, "a", 100)+line(t0, "b", 300)+line(t0.Add(10*time.Minute), "a", 200)+
		line(t0.Add(20*time.Minute), "a", 400))
	r := NewReader(15 * time.Minute)
	mustRead(t, r, dir)
	if costs := costsOf(r.Window("a", time.Time{})); len(costs) != 2 || costs[0] != 200*time.Millisecond || costs[1] != 400*time.Millisecond {
		t.Errorf("Window(a) = %v, want [200ms 400ms]: the sample 20 minutes before a's newest is past the window", costs)
	}
	if costs := costsOf(r.Window("b", time.Time{})); len(costs) != 1 {
		t.Errorf("Window(b) = %v, want its one sample: a's newer samples do not age b's", costs)
	}
	if costs := costsOf(r.Window("a", t0.Add(10*time.Minute))); len(costs) != 1 || costs[0] != 400*time.Millisecond {
		t.Errorf("Window(a, after 10m) = %v, want [400ms]", costs)
	}
	if got := r.Newest(); !got.Equal(t0.Add(20 * time.Minute)) {
		t.Errorf("Newest() = %v, want the newest sample of any bucket", got)
	}
}

func TestReader_DropsWhatAJudgementConsumed(t *testing.T) {
	dir := t.TempDir()
	appendLog(t, dir, line(t0, "a", 100)+line(t0.Add(time.Minute), "a", 200))
	r := NewReader(15 * time.Minute)
	mustRead(t, r, dir)
	r.Consume("a", t0.Add(time.Minute))
	if costs := costsOf(r.Window("a", time.Time{})); len(costs) != 0 {
		t.Errorf("Window after Consume = %v, want none", costs)
	}
	appendLog(t, dir, line(t0.Add(2*time.Minute), "a", 300))
	res := mustRead(t, r, dir)
	if costs := costsOf(r.Window("a", time.Time{})); len(costs) != 1 || costs[0] != 300*time.Millisecond {
		t.Errorf("Window after a new line = %v, want [300ms]", costs)
	}
	if _, ok := res.Newest["a"]; !ok {
		t.Error("the second Read reports no new sample for a")
	}
}

func TestReader_ATornLastLineWaitsForItsEnd(t *testing.T) {
	dir := t.TempDir()
	whole := line(t0, "a", 700)
	appendLog(t, dir, whole[:40])
	r := NewReader(15 * time.Minute)
	if res := mustRead(t, r, dir); len(res.Newest) != 0 || res.ParseFailures != 0 {
		t.Fatalf("a torn line read as %+v, want nothing yet", res)
	}
	appendLog(t, dir, whole[40:])
	res := mustRead(t, r, dir)
	if len(res.Newest) != 1 || res.ParseFailures != 0 {
		t.Errorf("the completed line read as %+v, want one sample", res)
	}
	if costs := costsOf(r.Window("a", time.Time{})); len(costs) != 1 || costs[0] != 700*time.Millisecond {
		t.Errorf("Window = %v, want [700ms]", costs)
	}
}

func TestReader_CountsAMarkerLineThatDoesNotDecode(t *testing.T) {
	cases := []struct {
		name, text string
	}{
		{name: "outer not json", text: `fs.sessionIndexRmw.ok {"bucket":"a","durationMs":5}`},
		{name: "inner not json", text: `{"timestamp":"2026-11-20T19:00:00.000Z","message":"fs.sessionIndexRmw.ok {bucket}"}`},
		{name: "no duration", text: `{"timestamp":"2026-11-20T19:00:00.000Z","message":"fs.sessionIndexRmw.ok {\"bucket\":\"a\"}"}`},
		{name: "no bucket", text: `{"timestamp":"2026-11-20T19:00:00.000Z","message":"fs.sessionIndexRmw.ok {\"durationMs\":5}"}`},
		{name: "bucket a path", text: `{"timestamp":"2026-11-20T19:00:00.000Z","message":"fs.sessionIndexRmw.ok {\"bucket\":\"../x\",\"durationMs\":5}"}`},
		{name: "bad timestamp", text: `{"timestamp":"yesterday","message":"fs.sessionIndexRmw.ok {\"bucket\":\"a\",\"durationMs\":5}"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			appendLog(t, dir, tc.text+"\n")
			res := mustRead(t, NewReader(15*time.Minute), dir)
			if res.ParseFailures != 1 || len(res.Newest) != 0 {
				t.Errorf("read %+v, want one parse failure and no sample", res)
			}
		})
	}
}

func TestReader_ANewLogDirStartsOver(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	appendLog(t, first, line(t0, "a", 100))
	appendLog(t, second, line(t0.Add(time.Minute), "b", 200))
	r := NewReader(15 * time.Minute)
	mustRead(t, r, first)
	res := mustRead(t, r, second)
	if costs := costsOf(r.Window("a", time.Time{})); len(costs) != 0 {
		t.Errorf("Window(a) after a new log dir = %v, want none: the old generation's samples are dropped", costs)
	}
	if _, ok := res.Newest["b"]; !ok {
		t.Error("the new log dir was not read from its start")
	}
}

func TestReader_ReadsAReplacedLogFromItsStart(t *testing.T) {
	dir := t.TempDir()
	appendLog(t, dir, strings.Repeat(line(t0, "a", 100), 3))
	r := NewReader(15 * time.Minute)
	mustRead(t, r, dir)
	if err := os.WriteFile(filepath.Join(dir, "kiro.log"), []byte(line(t0.Add(time.Minute), "a", 900)), 0o600); err != nil {
		t.Fatalf("Setup: replace kiro.log: %v", err)
	}
	if res := mustRead(t, r, dir); len(res.Newest) != 1 {
		t.Errorf("a shorter log read as %+v, want its one line", res)
	}
}

func TestReader_AMissingLogIsNothing(t *testing.T) {
	res, err := NewReader(15 * time.Minute).Read(t.TempDir())
	if err != nil || len(res.Newest) != 0 {
		t.Errorf("Read of a dir without kiro.log = (%+v, %v), want nothing and no error", res, err)
	}
}

func TestReader_SkipsAGapOverTheReadCap(t *testing.T) {
	old := maxRead
	maxRead = 4096
	t.Cleanup(func() { maxRead = old })
	dir := t.TempDir()
	filler := strings.Repeat(`{"timestamp":"2026-11-20T19:00:00.000Z","level":"info","message":"noise"}`+"\n", 200)
	appendLog(t, dir, line(t0, "old", 100)+filler+line(t0.Add(time.Minute), "a", 300)+line(t0.Add(2*time.Minute), "a", 500))
	r := NewReader(15 * time.Minute)
	res := mustRead(t, r, dir)
	if res.Skipped <= 0 {
		t.Errorf("Skipped = %d, want the bytes past the cap", res.Skipped)
	}
	if _, ok := res.Newest["old"]; ok {
		t.Error("a line before the skipped gap was read")
	}
	if costs := costsOf(r.Window("a", time.Time{})); len(costs) != 2 {
		t.Errorf("Window(a) = %v, want the two lines inside the cap", costs)
	}
	if res.ParseFailures != 0 {
		t.Errorf("ParseFailures = %d, want 0: the cut line at the cap's start is dropped, not parsed", res.ParseFailures)
	}
}

func TestMedian(t *testing.T) {
	ms := func(v ...int) []time.Duration {
		out := make([]time.Duration, len(v))
		for i, n := range v {
			out[i] = time.Duration(n) * time.Millisecond
		}
		return out
	}
	cases := []struct {
		name string
		in   []time.Duration
		want time.Duration
	}{
		{name: "none", in: nil, want: 0},
		{name: "odd", in: ms(900, 100, 500), want: 500 * time.Millisecond},
		{name: "even", in: ms(100, 400, 600, 1000), want: 500 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Median(tc.in); got != tc.want {
				t.Errorf("Median(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
	in := ms(3, 1, 2)
	Median(in)
	if in[0] != 3*time.Millisecond {
		t.Errorf("Median reordered its input: %v", in)
	}
}

// costsOf is a Window answer's costs, in order.
func costsOf(samples []Sample, _ time.Time) []time.Duration {
	out := make([]time.Duration, len(samples))
	for i, s := range samples {
		out[i] = s.Cost
	}
	return out
}
