package prewarm

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// npm's output can quote the operator's NODE_OPTIONS and names the configured package when it is
// missing, so a failed install logs its exit status and output size, never npm's text or the package.
func TestInstall_AFailedInstallLogsNeitherNpmOutputNorThePackage(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	npm := writeFakeNpm(t, `printf 'npm error 404 review-marker-pkg\n' >&2
printf 'node: --review-marker-opt is not allowed\n'
exit 3
`)
	p := NewRunner(t.Context(), fakeLister{servers: []ServerInfo{npxFor("a", "review-marker-pkg")}})
	seed(p, "review-marker-pkg", false, "a")
	p.installOne(t.Context(), npm, "review-marker-pkg")

	got := buf.String()
	if strings.Contains(got, "review-marker") {
		t.Errorf("log carries npm's output or the package:\n%s", got)
	}
	for _, want := range []string{"mcp: prewarm failed", "exit_code=3", "output_bytes=73"} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
}
