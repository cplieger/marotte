package bridge

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

// recordText is one record's message and attribute values, the text an aggregator would receive.
func recordText(r slog.Record) string {
	text := r.Message
	r.Attrs(func(a slog.Attr) bool {
		text += " " + a.Value.String()
		return true
	})
	return text
}

// A line kiro-cli writes after initialize keeps reaching the log, but never with an operand of MAROTTE_KIRO_ACP_ARGS
// or NODE_OPTIONS in it: not whole, and not as the head a truncated line keeps.
func TestStart_StderrAfterInitializeQuotesNoOperatorValue(t *testing.T) {
	const laterLine = "later crash line"
	t.Setenv(nodeOptionsVar, `--require="review-marker-node"`)
	logs := capture.Default(t)
	dir := t.TempDir()
	// The long line puts the NODE_OPTIONS operand across the point where a truncated line is cut.
	after := `{ printf 'Error: Cannot find module review-marker-node\n'; ` +
		`printf "unknown flag '--review-flag=review-marker-acp'\n"; ` +
		`printf 'value review-marker-acp ignored\n'; ` +
		`head -c 65514 /dev/zero | tr '\0' a; printf ' review-marker-node '; head -c 100 /dev/zero | tr '\0' b; printf '\n'; ` +
		`printf '` + laterLine + `\n'; } >&2`
	e := NewEngine(boundaryFake(t, "", []string{after}, dir), t.TempDir())
	t.Cleanup(e.Stop)
	opts := &marotte.EngineOpts{Lifetime: context.Background(), ExtraArgs: []string{"-v", "--review-flag=review-marker-acp"}}
	if err := e.Start(context.Background(), opts); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gate.0"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !logs.AttrContains("kiro-cli stderr", "line", laterLine) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !logs.AttrContains("kiro-cli stderr", "line", laterLine) {
		t.Fatalf("logs = %q, want the line written after initialize", logs.Messages())
	}
	for _, want := range []string{"Error: Cannot find module " + redactedNodeOptions, "value " + redactedACPArgs + " ignored"} {
		if !logs.AttrContains("kiro-cli stderr", "line", want) {
			t.Errorf("no forwarded line carries %q", want)
		}
	}
	for _, r := range logs.Records() {
		if text := recordText(r); strings.Contains(text, "review") {
			t.Errorf("an operator operand, or the head of one, reached the log: %.200s", text[max(0, len(text)-200):])
		}
	}
}

// An initialize error reply can quote an operand too; the start error names its code, never its message.
func TestStart_AnInitializeErrorReplyQuotesNoOperatorValue(t *testing.T) {
	logs := capture.Default(t)
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  if [ "$method" = initialize ]; then
    printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"invalid flag review-marker-acp"}}\n' "$id"
  elif [ -n "$id" ]; then
    printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
  fi
done
`
	cli := filepath.Join(t.TempDir(), "refusing-kiro-cli")
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(cli, t.TempDir())
	t.Cleanup(e.Stop)
	err := e.Start(context.Background(), &marotte.EngineOpts{Lifetime: context.Background(), ExtraArgs: []string{"--review-flag=review-marker-acp"}})
	if err == nil {
		t.Fatal("Start = nil, want the initialize refusal")
	}
	if strings.Contains(err.Error(), "review") {
		t.Errorf("Start error quotes the reply's message: %v", err)
	}
	if !strings.Contains(err.Error(), "-32602") {
		t.Errorf("Start error = %v, want the ACP error code", err)
	}
	for _, r := range logs.Records() {
		if text := recordText(r); strings.Contains(text, "review") {
			t.Errorf("the reply's message reached the log: %s", text)
		}
	}
}

func TestOperandRedactor_ReplacesWholeOperandsOnly(t *testing.T) {
	r := newOperandRedactor([]string{"-v", "--token=s3cr3t"}, `--require="/opt/review.js" --max-old-space-size=512`)
	cases := map[string]string{
		"bad -v given":                          "bad " + redactedACPArgs + " given",
		"--verbose stays":                       "--verbose stays",
		"flag '--token=s3cr3t' refused":         "flag '" + redactedACPArgs + "' refused",
		"value s3cr3t, s3cr3tx":                 "value " + redactedACPArgs + ", s3cr3tx",
		"Cannot find module /opt/review.js":     "Cannot find module " + redactedNodeOptions,
		`bad option --require="/opt/review.js"`: "bad option " + redactedNodeOptions,
		"heap 512":                              "heap " + redactedNodeOptions,
		"heap 5120":                             "heap 5120",
	}
	for in, want := range cases {
		if got := string(r.apply([]byte(in))); got != want {
			t.Errorf("apply(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"cut at s3c":    "cut at ",
		"cut at /opt/r": "cut at ",
		"cut at s3x":    "cut at s3x",
	} {
		if got := string(r.trimCutOperand([]byte(in))); got != want {
			t.Errorf("trimCutOperand(%q) = %q, want %q", in, got, want)
		}
	}
	if got := string((*operandRedactor)(nil).apply([]byte("x"))); got != "x" {
		t.Errorf("nil redactor apply = %q, want the line unchanged", got)
	}
}
