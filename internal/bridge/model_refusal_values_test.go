package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// refusingConfigFake answers every session/set_config_option with a -32602 whose message quotes a marker, the way
// KAS quotes the value it refuses, and opens sessions on a model its own catalog does not list.
func refusingConfigFake(t *testing.T) string {
	t.Helper()
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  sid=$(echo "$line" | sed -n 's/.*"overrideSessionId":"\([^"]*\)".*/\1/p')
  case "$method" in
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"serverInfo":{"name":"fake"}}}\n' "$id"
      ;;
    session/new)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"%s","configOptions":[{"id":"model","currentValue":"review-marker-current","options":[{"value":"model-1","name":"M"},{"value":"auto","name":"Auto"}]}]}}\n' "$id" "$sid"
      ;;
    session/set_config_option)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"invalid value review-marker-quoted"}}\n' "$id"
      ;;
    *)
      if [ -n "$id" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      fi
      ;;
  esac
done
`
	path := filepath.Join(t.TempDir(), "fake-kiro-cli")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake script: %v", err)
	}
	return path
}

// A refused model or effort is the chat's pick: the warnings name the step and KAS's error code, never the pick,
// the model KAS restored, or KAS's message. Not parallel: it swaps the slog default.
func TestNewSession_ARefusedModelOrEffortIsLoggedWithoutIt(t *testing.T) {
	logs := captureLogs(t)
	b := NewEngine(refusingConfigFake(t), t.TempDir())
	if _, err := openSessionOn(t, b, &marotte.SessionOpts{Model: "review-marker-pick", Effort: "high"}); err != nil {
		t.Fatalf("open session: %v", err)
	}
	got := logs.String()
	var warnings strings.Builder
	for line := range strings.Lines(got) {
		if strings.Contains(line, "level=WARN") {
			warnings.WriteString(line)
		}
	}
	for _, msg := range []string{
		`msg="apply initial session model"`,
		`msg="session runs a model its catalog does not list, and the move off it was refused"`,
		`msg="apply initial reasoning effort"`,
	} {
		if !strings.Contains(got, msg) {
			t.Errorf("log has no %s\nlog:\n%s", msg, got)
		}
	}
	if w := warnings.String(); strings.Contains(w, "review-marker") || strings.Contains(w, "effort=high") {
		t.Errorf("a refusal quoted the chat's value or KAS's message\nlog:\n%s", got)
	}
	if !strings.Contains(got, "-32602") {
		t.Errorf("log does not name KAS's error code\nlog:\n%s", got)
	}
}

func TestSessionDoors_ARefusedIdentifierIsNotQuoted(t *testing.T) {
	b := NewEngine(refusingConfigFake(t), t.TempDir())
	_, newErr := openSessionOn(t, b, &marotte.SessionOpts{Model: "review-marker model"})
	_, loadModelErr := b.LoadSession(t.Context(), &marotte.SessionOpts{
		SessionID: "sess_0b7c3c55-1a5e-4a43-9d8e-3c1c1d7f6a10", Model: "review-marker model",
	}, nil)
	_, loadIDErr := b.LoadSession(t.Context(), &marotte.SessionOpts{SessionID: "review-marker/x"}, nil)
	for name, err := range map[string]error{"new model": newErr, "load model": loadModelErr, "load id": loadIDErr} {
		if err == nil {
			t.Errorf("%s: accepted, want a refusal", name)
			continue
		}
		if strings.Contains(err.Error(), "review-marker") {
			t.Errorf("%s: error %q quotes the refused value", name, err)
		}
	}
}
