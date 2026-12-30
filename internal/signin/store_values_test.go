package signin

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

func TestVaultLoad_TheReloadLogQuotesNoFileContent(t *testing.T) {
	for name, doc := range map[string]string{
		"an unknown backend": `{"backends":{"ghp_s3cr3t":{"data":{}}}}`,
		"malformed JSON":     `{"backends":ghp_s3cr3t}`,
		"a mistyped member":  `{"backends":"ghp_s3cr3t"}`,
	} {
		t.Run(name, func(t *testing.T) {
			fb := newFake(nil, "cb", "_test/auth/token")
			h := newHarness(t, fb)
			h.close()
			if err := os.WriteFile(h.path(), []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			logs := capture.Default(t)
			h.open()
			for _, r := range logs.Records() {
				var line strings.Builder
				line.WriteString(r.Message)
				r.Attrs(func(a slog.Attr) bool { line.WriteString(" " + a.Value.String()); return true })
				if strings.Contains(line.String(), "s3cr3t") {
					t.Errorf("reload log line quotes the file: %s", line.String())
				}
			}
			if logs.Len() == 0 {
				t.Error("the reload logged nothing about the refused content")
			}
		})
	}
}
