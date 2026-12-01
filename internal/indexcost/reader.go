// Package indexcost reads kiro-cli's own measure of its session-index writes from the engine's kiro.log: one
// fs.sessionIndexRmw.ok line per rewrite of a bucket's index, carrying the whole write's wall time. The line is
// kiro-cli's log format, not a contract (kiro-cli 3.5.0's line is the test fixture), so a format change reads as no
// samples.
package indexcost

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	logFileName = "kiro.log"
	marker      = "fs.sessionIndexRmw.ok "
	// maxLine bounds a torn last line kept for the next Read; a longer one is no line kiro-cli writes here.
	maxLine = 1 << 20
)

// maxRead bounds one Read's bytes; a larger gap skips to its last maxRead bytes. A var for tests.
var maxRead int64 = 64 << 20

// Sample is one index write: when kiro-cli logged it, the bucket whose index it rewrote, and how long it took.
type Sample struct {
	At     time.Time
	Bucket string
	Cost   time.Duration
}

// ReadResult is what one Read found.
type ReadResult struct {
	// Newest maps each bucket that gained samples to the newest At among them.
	Newest map[string]time.Time
	// Skipped is how many bytes the read cap passed over; ParseFailures counts marker lines that did not decode.
	Skipped       int64
	ParseFailures int
}

// Reader follows one engine generation's kiro.log and keeps each bucket's samples while they are within its window
// of that bucket's newest sample. Its methods are not safe for concurrent use. The zero value is not ready: use
// NewReader.
type Reader struct {
	buckets map[string][]Sample
	newest  time.Time
	logDir  string
	partial []byte
	offset  int64
	window  time.Duration
	// midLine: the next bytes start inside a line, after a skip, so they are dropped through the first newline.
	midLine bool
}

// NewReader returns a reader that keeps window of samples per bucket.
func NewReader(window time.Duration) *Reader {
	return &Reader{window: window, buckets: map[string][]Sample{}}
}

// Read reads what logDir's kiro.log gained since the last Read. A logDir other than the last one is a new engine
// generation: its log is read from the start and every sample kept so far is dropped. A missing log reads as
// nothing; any other read failure is an error and keeps the offset.
func (r *Reader) Read(logDir string) (ReadResult, error) {
	res := ReadResult{Newest: map[string]time.Time{}}
	if logDir != r.logDir {
		r.reset(logDir)
	}
	if logDir == "" {
		return res, nil
	}
	f, err := os.Open(filepath.Join(logDir, logFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return res, err
	}
	size := info.Size()
	if size < r.offset {
		// Truncated or replaced under the same name: start over on what it holds now.
		r.offset, r.partial, r.midLine = 0, nil, false
	}
	if size-r.offset > maxRead {
		res.Skipped = size - maxRead - r.offset
		r.offset, r.partial, r.midLine = size-maxRead, nil, true
	}
	buf := make([]byte, size-r.offset)
	n, err := f.ReadAt(buf, r.offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return res, err
	}
	r.offset += int64(n)
	r.scan(buf[:n], &res)
	r.trim(res.Newest)
	return res, nil
}

func (r *Reader) reset(logDir string) {
	*r = Reader{window: r.window, buckets: map[string][]Sample{}, logDir: logDir}
}

// scan takes every whole line of data, after the torn line the last Read kept, and keeps its torn last line.
func (r *Reader) scan(data []byte, res *ReadResult) {
	if r.midLine {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return
		}
		data, r.midLine = data[i+1:], false
	}
	if len(r.partial) > 0 {
		data = append(r.partial, data...)
		r.partial = nil
	}
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		r.line(data[:i], res)
		data = data[i+1:]
	}
	if len(data) > 0 && len(data) <= maxLine {
		r.partial = slices.Clone(data)
	}
}

func (r *Reader) line(line []byte, res *ReadResult) {
	if !bytes.Contains(line, []byte(marker)) {
		return
	}
	s, ok := decodeLine(line)
	if !ok {
		res.ParseFailures++
		return
	}
	r.add(s)
	if at, seen := res.Newest[s.Bucket]; !seen || s.At.After(at) {
		res.Newest[s.Bucket] = s.At
	}
}

// decodeLine reads one kiro.log line: {"timestamp":<RFC 3339>,"message":"fs.sessionIndexRmw.ok {…}"}, whose inner
// object carries bucket and durationMs.
func decodeLine(line []byte) (Sample, bool) {
	var outer struct {
		Timestamp string `json:"timestamp"`
		Message   string `json:"message"`
	}
	if json.Unmarshal(line, &outer) != nil {
		return Sample{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, outer.Timestamp)
	if err != nil {
		return Sample{}, false
	}
	rest, ok := strings.CutPrefix(outer.Message, marker)
	if !ok {
		return Sample{}, false
	}
	var inner struct {
		DurationMs *float64 `json:"durationMs"`
		Bucket     string   `json:"bucket"`
	}
	if json.Unmarshal([]byte(rest), &inner) != nil || inner.DurationMs == nil || *inner.DurationMs < 0 ||
		!validBucket(inner.Bucket) {
		return Sample{}, false
	}
	return Sample{At: at, Bucket: inner.Bucket, Cost: time.Duration(*inner.DurationMs * float64(time.Millisecond))}, true
}

// validBucket: a bucket is a directory name under kiro-cli's sessions dir.
func validBucket(b string) bool {
	return b != "" && b != "." && b != ".." && !strings.ContainsAny(b, `/\`)
}

func (r *Reader) add(s Sample) {
	r.buckets[s.Bucket] = append(r.buckets[s.Bucket], s)
	if s.At.After(r.newest) {
		r.newest = s.At
	}
}

// trim drops each bucket in newest's samples that fell out of the window of that bucket's newest sample.
func (r *Reader) trim(newest map[string]time.Time) {
	for b := range newest {
		var top time.Time
		for _, s := range r.buckets[b] {
			if s.At.After(top) {
				top = s.At
			}
		}
		floor := top.Add(-r.window)
		r.buckets[b] = slices.DeleteFunc(r.buckets[b], func(s Sample) bool { return !s.At.After(floor) })
	}
}

// Window answers bucket's samples whose At is in (newest − window, newest] and after after, newest being the
// bucket's newest sample, with that newest; none for a bucket with no sample after after.
func (r *Reader) Window(bucket string, after time.Time) (costs []time.Duration, newest time.Time) {
	for _, s := range r.buckets[bucket] {
		if s.At.After(after) {
			costs = append(costs, s.Cost)
			if s.At.After(newest) {
				newest = s.At
			}
		}
	}
	return costs, newest
}

// Consume drops bucket's samples stamped at or before through, so no later Window counts them again.
func (r *Reader) Consume(bucket string, through time.Time) {
	r.buckets[bucket] = slices.DeleteFunc(r.buckets[bucket], func(s Sample) bool { return !s.At.After(through) })
}

// Newest is the newest sample's At over every bucket since the generation's log was first read; zero before one.
func (r *Reader) Newest() time.Time { return r.newest }

// Median is costs' median, the mean of the middle two for an even count; zero for none. costs is not modified.
func Median(costs []time.Duration) time.Duration {
	if len(costs) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(costs))
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return s[mid]
	}
	return (s[mid-1] + s[mid]) / 2
}
