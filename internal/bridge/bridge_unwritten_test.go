package bridge

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// fullThenFailWriter takes every byte and still reports an error, which io.Writer permits.
type fullThenFailWriter struct{}

func (fullThenFailWriter) Write(p []byte) (int, error) { return len(p), errors.New("write boom") }
func (fullThenFailWriter) Close() error                { return nil }

// A request whose frame did not reach kiro-cli whole is reported unwritten beside the engine's end; one whose every
// byte went out may have been taken and is not.
func TestCall_AnEngineEndBeforeTheWholeFrameIsUnwritten(t *testing.T) {
	cases := map[string]struct {
		w         io.WriteCloser
		unwritten bool
	}{
		"a write that fails at once":              {&captureWriter{failErr: errors.New("write boom")}, true},
		"a short write":                           {shortWriter{}, true},
		"a write that took every byte and failed": {fullThenFailWriter{}, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b := NewEngine("/nonexistent", "/work")
			b.stdin.Store(&stdinPipe{w: c.w})

			_, err := b.Call(t.Context(), "test/method", nil)

			if !errors.Is(err, marotte.ErrBridgeExited) {
				t.Errorf("Call = %v, want the engine's end", err)
			}
			if got := errors.Is(err, marotte.ErrNotWritten); got != c.unwritten {
				t.Errorf("Call = %v, reads unwritten = %v, want %v", err, got, c.unwritten)
			}
			waitReaped(t, b, "a stdin write failed")
		})
	}
}

// A call whose ctx was done before its write never wrote a byte, and reads unwritten beside its ctx's error.
func TestCall_ACtxDoneBeforeTheWriteIsUnwritten(t *testing.T) {
	b := NewEngine("/nonexistent", "/work")
	w := &captureWriter{}
	b.stdin.Store(&stdinPipe{w: w})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := b.Call(ctx, "test/method", nil)

	if !errors.Is(err, marotte.ErrNotWritten) || !errors.Is(err, context.Canceled) {
		t.Errorf("Call = %v, want unwritten and context.Canceled", err)
	}
	if w.wrote() {
		t.Error("the call wrote to stdin")
	}
}

// A call on a session the engine's end closed, and a call after the read loop exited, never wrote a byte.
func TestCallAt_AfterTheEngineEndedIsUnwritten(t *testing.T) {
	t.Run("on a session the end closed", func(t *testing.T) {
		e, s := engineWithSession()
		s.state = stateClosed
		e.readerExited.Store(true)

		_, _, err := s.CallAt(t.Context(), "test/method", nil)

		if !errors.Is(err, marotte.ErrBridgeExited) || !errors.Is(err, marotte.ErrNotWritten) {
			t.Errorf("CallAt = %v, want the engine's end, unwritten", err)
		}
	})
	t.Run("on the engine after its read loop exited", func(t *testing.T) {
		b := NewEngine("/nonexistent", "/work")
		b.stdin.Store(&stdinPipe{w: &captureWriter{}})
		b.readerExited.Store(true)

		_, err := b.Call(t.Context(), "test/method", nil)

		if !errors.Is(err, marotte.ErrNotWritten) {
			t.Errorf("Call = %v, want unwritten", err)
		}
	})
}

// A CallLate whose caller stopped waiting after the write hands kiro-cli's later answer to its hook, read as Call
// would read it: the result, or marotte.ReplyUnread for an answer that could not be read.
func TestSessionCallLate_HandsTheAnswerAfterTheCallerLeft(t *testing.T) {
	cases := map[string]struct {
		answer func(k *fakeKAS, id *int64)
		unread bool
	}{
		"a readable answer": {answer: func(k *fakeKAS, id *int64) { k.reply(id, map[string]any{"workflowId": "wf_1"}) }},
		"an oversize answer": {
			answer: func(k *fakeKAS, id *int64) { k.sendRaw(unreadReplies["an oversize answer"](*id)) },
			unread: true,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				k := newFakeKAS(t)
				s := k.openedSession(nil)
				type lateAnswer struct {
					resp *marotte.RPCResponse
					err  error
				}
				late := make(chan lateAnswer, 1)
				ctx, cancel := context.WithCancel(t.Context())
				called := make(chan error, 1)
				go func() {
					_, err := s.CallLate(ctx, "test/method", nil, func(resp *marotte.RPCResponse, err error) {
						late <- lateAnswer{resp, err}
					})
					called <- err
				}()
				f := k.nextMethod("test/method")
				cancel()
				if err := <-called; !errors.Is(err, context.Canceled) || errors.Is(err, marotte.ErrNotWritten) {
					t.Fatalf("CallLate = %v, want its caller's cancel after the write", err)
				}

				c.answer(k, f.ID)

				select {
				case got := <-late:
					if c.unread {
						if !marotte.ReplyUnread(got.err) {
							t.Errorf("late err = %v, want an unread answer", got.err)
						}
						return
					}
					if got.err != nil || got.resp == nil || !strings.Contains(string(got.resp.Result), "wf_1") {
						t.Errorf("late = %+v, %v, want the answer naming wf_1", got.resp, got.err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("the late answer never reached the hook")
				}
			})
		})
	}
}
