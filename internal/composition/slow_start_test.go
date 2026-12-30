package composition

import (
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// freeAddr is a loopback address nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

// Somebody who opens marotte while an update changes the chats reads why there is no page yet, and marotte's own listener
// finds the address free afterwards.
func TestSaySlowStart_SaysSoUntilMarotteListens(t *testing.T) {
	t.Parallel()
	addr := freeAddr(t)
	stop := saySlowStart(addr, time.Millisecond)

	var resp *http.Response
	var err error
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if resp, err = http.Get("http://" + addr + "/chat/c-1"); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("GET during the start: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" || !strings.Contains(string(body), "gets your chats ready") {
		t.Errorf("answer = %d, Retry-After %q, %q; want 503 with the reason", resp.StatusCode, resp.Header.Get("Retry-After"), body)
	}

	stop()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the address after stop: %v", err)
	}
	_ = ln.Close()
}

func TestSaySlowStart_StaysOutOfAQuickStart(t *testing.T) {
	t.Parallel()
	addr := freeAddr(t)
	stop := saySlowStart(addr, time.Hour)
	if _, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		t.Error("something listens although the start was quick")
	}
	stop()
}

// A marotte that is stopped before it listens leaves no page behind.
func TestAppShutdown_TakesTheStartPageAway(t *testing.T) {
	t.Parallel()
	addr := freeAddr(t)
	a := &App{stopSlowStart: saySlowStart(addr, time.Millisecond)}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			_ = conn.Close()
			break
		}
	}

	a.Shutdown()

	if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		_ = conn.Close()
		t.Error("the page is still served after the shutdown")
	}
}
