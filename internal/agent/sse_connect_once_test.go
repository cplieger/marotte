package agent

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/go/sse/v3/ssetest"
)

// connectEnd names the frame that ends what connectOnce answers.
const connectEnd = "test-connect-end"

// connectOnce opens the event stream as a page does, reads what the connect brings and leaves. set changes the request. The
// hub sends one frame more to a connection it has taken in, and the answer ends before it.
func connectOnce(t *testing.T, rt *Runtime, set func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/events", http.NoBody).WithContext(ctx)
	set(req)
	w := &connectRecorder{Recorder: ssetest.NewRecorder(), whole: cancel}
	served := make(chan struct{})
	before := rt.bus.fanout.ClientCount()
	go func() {
		defer close(served)
		rt.handleSSE(w, req)
	}()
	for taken := false; !taken; taken = rt.bus.fanout.ClientCount() > before {
		select {
		case <-served:
			return w.ResponseRecorder // refused
		case <-time.After(time.Millisecond):
		}
	}
	if err := rt.bus.fanout.Publish(sse.Event{Name: connectEnd, Data: []byte("{}")}); err != nil {
		t.Fatalf("publish the frame that ends the connect: %v", err)
	}
	<-served
	if !w.ended {
		t.Fatal("the connect did not end in 10 s")
	}
	return w.ResponseRecorder
}

// connectRecorder keeps what comes before connectEnd, and calls whole at it.
type connectRecorder struct {
	*ssetest.Recorder
	whole func()
	ended bool
}

func (w *connectRecorder) Write(p []byte) (int, error) {
	if w.ended {
		return len(p), nil
	}
	n, err := w.Recorder.Write(p)
	all := w.Body.Bytes()
	if before, _, found := bytes.Cut(all, []byte("event: "+connectEnd)); found {
		w.ended = true
		w.Body.Truncate(bytes.LastIndex(before, []byte("\n\n")) + 2)
		w.whole()
	}
	return n, err
}
