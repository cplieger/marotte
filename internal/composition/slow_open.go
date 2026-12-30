package composition

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/version"
)

const (
	// slowOpen is how long the chats may take to open before the page says what is going on: they open in a moment, but an
	// update that changes their file copies it first.
	slowOpen = 2 * time.Second
	// slowOpenRetry is when the page asks again, in seconds.
	slowOpenRetry = "5"
)

const slowOpenPage = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<meta http-equiv="refresh" content="` + slowOpenRetry + `">
<title>marotte is starting</title>
<h1>marotte is getting your chats ready</h1>
<p>After an update this can take a few minutes when there are many chats. Do not stop marotte meanwhile. This page goes on by itself.</p>
</html>
`

// openChats opens the store of the chats. While that takes long, a page on addr, where marotte listens afterwards, says so.
func openChats(ctx context.Context, configDir, addr string) (*store.DB, error) {
	defer saySlowOpen(addr, slowOpen)()
	return store.Open(ctx, configDir, version.Build)
}

// saySlowOpen serves slowOpenPage on addr after the delay, until the returned stop, which waits until addr is free again.
func saySlowOpen(addr string, after time.Duration) (stop func()) {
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
			slog.Warn("the page cannot say that the chats are still being opened", "error", err)
			return
		}
		slog.Info("the chats take long to open, as after an update that changes their file; the page says so meanwhile")
		srv := &http.Server{Handler: http.HandlerFunc(slowOpenAnswer), ReadHeaderTimeout: 5 * time.Second}
		context.AfterFunc(ctx, func() { _ = srv.Close() })
		_ = srv.Serve(ln)
	}()
	return func() {
		cancel()
		<-done
	}
}

func slowOpenAnswer(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
	h.Set("Retry-After", slowOpenRetry)
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, slowOpenPage)
}
