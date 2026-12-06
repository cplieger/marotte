package logsafe

import (
	"strings"
	"testing"
)

// BenchmarkCredentials_JSONLinesInsideAnOpenSecret is Git output with a secret's bracket left open and 16,000 JSON
// lines after it: the open check reads each line once, so the cost grows with the line count, not its square.
func BenchmarkCredentials_JSONLinesInsideAnOpenSecret(b *testing.B) {
	s := "secret=[\n" + strings.Repeat("{}\n", 16000)
	b.ReportAllocs()
	for b.Loop() {
		Credentials(s)
	}
}
