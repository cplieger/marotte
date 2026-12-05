package bridge

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
)

// failingPipe is a stderr pipe read end with no descriptor whose deadline fails as the case asks; a deadline set to
// now wakes a blocked Read.
type failingPipe struct {
	chunks              chan []byte
	wake                chan struct{}
	failWake, failClear bool
}

func (p *failingPipe) Read(b []byte) (int, error) {
	select {
	case c, ok := <-p.chunks:
		if !ok {
			return 0, io.EOF
		}
		return copy(b, c), nil
	case <-p.wake:
		return 0, os.ErrDeadlineExceeded
	}
}

func (p *failingPipe) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		if p.failClear {
			return errors.New("deadline not cleared")
		}
		return nil
	}
	if p.failWake {
		return errors.New("deadline not set")
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

func (p *failingPipe) SyscallConn() (syscall.RawConn, error) {
	return nil, errors.New("no descriptor")
}

// A release the reader cannot complete keeps the hold: release returns at once, warns once, later chunks stay held,
// no held text reaches the log, and a later exit is not blamed on the operator's inputs.
func TestEarlyStderr_AReleaseThatCannotCompleteStaysHeld(t *testing.T) {
	cases := map[string]struct {
		pipe *failingPipe
		warn string
	}{
		"the reader cannot be woken":   {&failingPipe{failWake: true}, "kiro-cli stderr stays unlogged: the reader could not be woken"},
		"the deadline cannot be reset": {&failingPipe{failClear: true}, "kiro-cli stderr stays unlogged: its unread length is unknown"},
		"the descriptor is unknown":    {&failingPipe{}, "kiro-cli stderr stays unlogged: its unread length is unknown"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			logs := capture.Default(t)
			p := tc.pipe
			p.chunks, p.wake = make(chan []byte), make(chan struct{}, 1)
			e := &Engine{lifecycleCtx: context.Background()}
			e.earlyStderr.hold(p)
			var wg sync.WaitGroup
			wg.Go(func() { e.forwardStderr(p) })
			p.chunks <- []byte("held-marker first line\n")
			p.chunks <- []byte("held-marker partial")

			start := time.Now()
			e.earlyStderr.release()
			if d := time.Since(start); d >= releaseAckWait/2 {
				t.Errorf("release took %v, want well under %v", d, releaseAckWait)
			}
			if got := logs.CountExact(tc.warn); got != 1 {
				t.Errorf("%q logged %d times, want once; logs = %q", tc.warn, got, logs.Messages())
			}
			if held, kept := e.earlyStderr.split([]byte("held-marker direct")); string(held) != "held-marker direct" || kept != nil {
				t.Errorf("split after release = held %q kept %q, want the chunk held", held, kept)
			}
			p.chunks <- []byte(" rest\nheld-marker after release\n")
			close(p.chunks)
			wg.Wait()
			e.earlyStderr.reapedWith("exit status 1", true)

			if logs.CountExact(earlyExitMsg) != 0 {
				t.Errorf("an exit after initialize answered was logged as %q", earlyExitMsg)
			}
			for _, r := range logs.Records() {
				text := r.Message
				r.Attrs(func(a slog.Attr) bool {
					text += " " + a.Value.String()
					return true
				})
				if strings.Contains(text, "held-marker") {
					t.Errorf("held stderr text reached the log: %s", text)
				}
			}
		})
	}
}
