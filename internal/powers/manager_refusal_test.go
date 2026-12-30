package powers

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

// kiro-cli's output can quote an inherited option it refuses, so a failed run reports its exit code, never its text.
// Not parallel: it swaps the slog default.
func TestManager_AFailedRunCarriesItsExitCodeNotItsOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(registryBody))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cli := filepath.Join(dir, "kiro-cli")
	writeFile(t, cli, "#!/bin/sh\necho 'progress review-marker'\necho 'error: invalid option review-marker' >&2\nexit 3\n", 0o755)
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, nil)))
	m := NewManager(newCatalog(srv.Client(), srv.URL), &recordingWriter{}, func() string { return cli }, noOverlay, nil,
		filepath.Join(dir, "installed"))
	err := m.Install(t.Context(), "postman", fixedMode(ServersActive))
	if err == nil {
		t.Fatal("Install over a kiro-cli that exits 3 = nil, want an error")
	}
	if strings.Contains(err.Error(), "review-marker") || !strings.Contains(err.Error(), "exit code 3") {
		t.Errorf("Install = %q, want the exit code and no kiro-cli text", err)
	}
	if strings.Contains(buf.String(), "review-marker") {
		t.Errorf("kiro-cli's text reached the log:\n%s", buf.String())
	}
}
