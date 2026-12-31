package signin

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

func TestLoad_TheLogQuotesNothingSaved(t *testing.T) {
	for name, row := range map[string][2]string{
		"an unknown backend":     {"ghp_s3cr3t", "x"},
		"an unusable credential": {"cb", "ghp_s3cr3t"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, newFake(nil, "cb", "_test/auth/token"))
			h.close()
			h.makeKey()
			h.sql(`insert into kiro_sign_ins(backend, lapsed, credential) values(?, 0, ?)`, row[0], row[1])
			logs := capture.Default(t)
			h.open()
			for _, r := range logs.Records() {
				var line strings.Builder
				line.WriteString(r.Message)
				r.Attrs(func(a slog.Attr) bool { line.WriteString(" " + a.Value.String()); return true })
				if strings.Contains(line.String(), "s3cr3t") {
					t.Errorf("a log line quotes what is saved: %s", line.String())
				}
			}
			if logs.Len() == 0 {
				t.Error("nothing was logged about the row that is not used")
			}
		})
	}
}
