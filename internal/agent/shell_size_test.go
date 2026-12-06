package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// The Shell panel's shell starts at its first client's first resize, so a
// program that reads its width once at start is laid out at the browser's
// width. A client that sends no resize gets 80x24 once the engine's start
// bound passes, rather than a shell that never starts.
func TestShellSpawnsAtItsFirstClientsSize(t *testing.T) {
	cases := []struct {
		name   string
		resize bool
		want   string // stty size: rows, then columns
	}{
		{name: "a client resizes first", resize: true, want: "20 50"},
		{name: "a client sends no resize", resize: false, want: "24 80"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// bash --login reads ~/.bash_profile at start, before any later resize.
			home := t.TempDir()
			testhome.SetVar(t, "HOME", home)
			marker := filepath.Join(home, "size")
			if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(`stty size > "$HOME/size"`+"\n"), 0o600); err != nil {
				t.Fatalf("write .bash_profile: %v", err)
			}
			sm := newShellManager(t.Context(), t.TempDir())
			t.Cleanup(func() { sm.kill(context.Background()) })
			mux := http.NewServeMux()
			mux.HandleFunc("/api/shell/ws", sm.handleWS)
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			ws := dialShell(t, srv)
			// The profile runs after /etc/profile, by which time a resize has
			// reached a shell started early, so only this check catches one.
			if _, started := sm.ReadShell(1); started {
				t.Fatal("shell started before its first client's resize")
			}
			if tc.resize {
				writeResize(t, ws, 50, 20)
			}

			if got := readSpawnSize(t, marker, 15*time.Second); got != tc.want {
				t.Errorf("shell started at stty size %q, want %q", got, tc.want)
			}
		})
	}
}

func dialShell(t *testing.T, srv *httptest.Server) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	//nolint:bodyclose // coder/websocket Dial nils resp.Body on success
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/shell/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {srv.URL}},
	})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return ws
}

// writeResize sends the resize a client sends before its resume: a binary
// frame of a 0x00 byte and the control's JSON (web-terminal-engine
// docs/wire-protocol.md); a text frame before the resume closes the socket.
func writeResize(t *testing.T, ws *websocket.Conn, cols, rows int) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"type": "resize", "cols": cols, "rows": rows})
	if err != nil {
		t.Fatalf("marshal resize: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageBinary, append([]byte{0}, body...)); err != nil {
		t.Fatalf("resize write: %v", err)
	}
}

func readSpawnSize(t *testing.T, marker string, within time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(marker); err == nil && strings.HasSuffix(string(b), "\n") {
			return strings.TrimSpace(string(b))
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("shell wrote no spawn size within %s", within)
	return ""
}
