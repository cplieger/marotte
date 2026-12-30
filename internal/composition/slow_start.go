package composition

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const (
	// slowStart is how long a start may take before a page says what is going on: the chats open in a moment, but an update
	// that changes their file copies it first.
	slowStart = 3 * time.Second
	// slowStartRetry is when that page asks again, in seconds.
	slowStartRetry = "5"
)

const slowStartPage = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<meta http-equiv="refresh" content="` + slowStartRetry + `">
<title>marotte is starting</title>
<h1>marotte is starting</h1>
<p>After an update it first gets your chats ready. That can take a few minutes when there are many. Do not stop marotte meanwhile. This page goes on by itself.</p>
</html>
`

// saySlowStart serves slowStartPage on addr, where marotte listens afterwards, once the delay is over and until the
// returned stop, which waits until addr is free again.
func saySlowStart(addr string, after time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			return
		case <-time.After(after):
		}
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if err != nil {
			slog.Warn("no page can say that marotte is still starting", "error", err)
			return
		}
		slog.Info("the start takes long, as after an update that changes the chats; a page says so meanwhile")
		srv := &http.Server{Handler: http.HandlerFunc(slowStartAnswer), ReadHeaderTimeout: 5 * time.Second}
		context.AfterFunc(ctx, func() { _ = srv.Close() })
		_ = srv.Serve(ln)
	}()
	return func() {
		cancel()
		<-done
	}
}

func slowStartAnswer(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
	h.Set("Retry-After", slowStartRetry)
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, slowStartPage)
}
