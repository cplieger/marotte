package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A KAS file hujson refuses is reported by line and column, never by the literal or character it quotes. Not
// parallel: it swaps the process-wide slog default.
func TestReadKASDoc_ARefusedLiteralIsReportedByLocationWithoutIt(t *testing.T) {
	for _, tc := range []struct{ name, content, want string }{
		{name: "bare word", content: `{"mcpServers": ` + refusalMarker + `}`, want: "line 1, column 16"},
		{name: "string with a raw tab", content: "{\n  \"x\": \"" + refusalMarker + "\ttabbed\"\n}", want: "line 2, column 8"},
		{name: "number cut short", content: `{"x": 12` + refusalMarker + `}`, want: "line 1, column 7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			kas := filepath.Join(dir, "kas-mcp.json")
			if err := os.WriteFile(kas, []byte(tc.content), 0o600); err != nil {
				t.Fatalf("seed: %v", err)
			}
			logs := captureSlog(t)
			s, err := New(t.Context(), dir, nil, withKASConfigPath(kas))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			_, err = s.Create(t.Context(), &Server{Name: "mine", Transport: TransportStdio, Command: "x", Enabled: true})
			if err == nil {
				t.Fatal("Create over an unreadable KAS file = nil, want a refusal")
			}
			for _, out := range []string{logs.String(), err.Error()} {
				if strings.Contains(out, refusalMarker) || strings.Contains(out, "tabbed") {
					t.Errorf("the refusal quotes the file's text: %s", out)
				}
				if !strings.Contains(out, tc.want) {
					t.Errorf("the refusal lacks %q: %s", tc.want, out)
				}
			}
		})
	}
}
