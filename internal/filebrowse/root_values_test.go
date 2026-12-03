package filebrowse

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/slogx/capture"
)

func TestNew_UnopenableRootsAreNamedByPositionNotPath(t *testing.T) {
	var logs bytes.Buffer
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(&logs, nil)))
	good := t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone-s3cr3t")

	if _, err := New(Sensitive{}, []string{good, "rel-s3cr3t", gone}); err != nil {
		t.Fatalf("New() error = %v, want the good root mounted", err)
	}
	out := logs.String()
	if strings.Contains(out, "s3cr3t") {
		t.Errorf("logs = %q, must not echo a root's path", out)
	}
	for _, want := range []string{"browse root 2: must be an absolute path other than /", "browse root 3: open: no such file or directory"} {
		if !strings.Contains(out, want) {
			t.Errorf("logs = %q, want %q", out, want)
		}
	}

	_, err := New(Sensitive{}, []string{gone})
	if err == nil {
		t.Fatal("New() with no usable root error = nil, want a refusal")
	}
	if msg := err.Error(); strings.Contains(msg, "s3cr3t") || !strings.Contains(msg, "none of the 1 browse roots") {
		t.Errorf("New() error = %q, want the count and no path", msg)
	}
}
