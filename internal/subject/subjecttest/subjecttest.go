// Package subjecttest holds the two harnesses every subject kind's writer is tested with: Writers, which
// drives each mutation path and counts the stamped events it publishes, and BlockedRead, which holds a
// read's encoder and requires every mutation path to complete meanwhile.
package subjecttest

import (
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
)

// Mutation is one path in a kind's writer list. Change and Same report with t.Error, never t.Fatal:
// BlockedRead runs them off the test goroutine, where FailNow is not allowed.
type Mutation struct {
	// Change makes one change a holder of the kind draws, and returns once its event is published
	// (a coalesced writer's Change waits out the window).
	Change func(t *testing.T)
	// Same writes the value Change left once more, through the same path; it must publish nothing.
	Same func(t *testing.T)
	Name string
}

// Writers runs every mutation in order and fails unless each Change publishes exactly one event
// stamped with kind, at a version above every earlier stamp of its ref, and each Same publishes none.
// events answers every frame the writer published so far, in publish order.
func Writers(t *testing.T, kind subject.Kind, events func() []marotte.ServerEvent, muts []Mutation) {
	t.Helper()
	newest := map[string]uint64{}
	for _, st := range stamped(kind, events()) {
		newest[st.Ref] = max(newest[st.Ref], version(t, st))
	}
	for _, m := range muts {
		if m.Change == nil || m.Same == nil {
			t.Fatalf("%s %s: a mutation names both its change and its same-value write", kind, m.Name)
		}
		mark := len(events())
		m.Change(t)
		got := stamped(kind, events()[mark:])
		if len(got) != 1 {
			t.Errorf("%s %s: published %d events stamped %q, want 1: %+v", kind, m.Name, len(got), kind, got)
		} else if v := version(t, got[0]); v <= newest[got[0].Ref] {
			t.Errorf("%s %s: stamped %s@%d, not above the %d already published", kind, m.Name, got[0].Ref, v, newest[got[0].Ref])
		} else {
			newest[got[0].Ref] = v
		}
		mark = len(events())
		m.Same(t)
		if again := stamped(kind, events()[mark:]); len(again) != 0 {
			t.Errorf("%s %s: the same value again published %d stamped events, want 0: %+v", kind, m.Name, len(again), again)
		}
	}
}

func stamped(kind subject.Kind, evts []marotte.ServerEvent) []marotte.SubjectStamp {
	var out []marotte.SubjectStamp
	for i := range evts {
		if st := evts[i].Subject; st != nil && st.Kind == string(kind) {
			out = append(out, *st)
		}
	}
	return out
}

func version(t *testing.T, st marotte.SubjectStamp) uint64 {
	t.Helper()
	v, err := strconv.ParseUint(st.Version, 10, 64)
	if err != nil {
		t.Fatalf("%s:%s version %q is not a decimal counter", st.Kind, st.Ref, st.Version)
	}
	return v
}

// writeDeadline bounds each mutation while the read is held. A writer waiting on the read's lock
// never completes, so any bound well above a file write tells the two apart.
const writeDeadline = 10 * time.Second

// BlockedRead serves req through read with a response writer whose first Write blocks, runs every
// mutation's Change and Same while it is blocked, and fails on one that does not complete within
// writeDeadline: a read that encodes under its writer's lock stalls every write behind one slow client.
func BlockedRead(t *testing.T, read http.Handler, req func() *http.Request, muts []Mutation) {
	t.Helper()
	w := &heldWriter{header: http.Header{}, entered: make(chan struct{}), release: make(chan struct{})}
	served := make(chan struct{})
	go func() {
		defer close(served)
		read.ServeHTTP(w, req())
	}()
	defer func() {
		close(w.release)
		<-served
	}()
	select {
	case <-w.entered:
	case <-served:
		t.Fatalf("the read answered status %d without writing a body to hold", w.status)
	case <-time.After(writeDeadline):
		t.Fatal("the read never reached its encoder")
	}
	for _, m := range muts {
		for _, step := range []struct {
			run  func(*testing.T)
			name string
		}{{m.Change, "change"}, {m.Same, "same value"}} {
			if !completes(t, step.run) {
				t.Fatalf("%s (%s) did not complete within %s while a read was encoding", m.Name, step.name, writeDeadline)
			}
		}
	}
}

// completes runs fn on its own goroutine, so a writer stalled on the held read fails the test
// instead of hanging it.
func completes(t *testing.T, fn func(*testing.T)) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(t)
	}()
	select {
	case <-done:
		return true
	case <-time.After(writeDeadline):
		return false
	}
}

type heldWriter struct {
	header  http.Header
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	status  int
}

func (w *heldWriter) Header() http.Header { return w.header }

func (w *heldWriter) WriteHeader(status int) { w.status = status }

func (w *heldWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return io.Discard.Write(p)
}
