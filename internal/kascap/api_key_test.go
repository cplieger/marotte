package kascap

import (
	"regexp"
	"strings"
	"testing"
)

// TestBundleReadsTheAPIKeyOnce holds the server to what internal/kasnode's module for the key rests on: its start reads
// process.env.KIRO_API_KEY once by name (the other read is the supervised server's, which kiro-cli never starts) and
// hands the value on, so no later sign-in looks into the environment, where it is gone.
func TestBundleReadsTheAPIKeyOnce(t *testing.T) {
	reads := regexp.MustCompile(`.{12}process\.env\.KIRO_API_KEY`)
	forEachBundle(t, func(t *testing.T, b bundle) {
		got := reads.FindAllString(b.src, -1)
		supervised := 0
		for _, r := range got {
			if strings.Contains(r, "apiKey:") {
				supervised++
			}
		}
		if len(got) != 2 || supervised != 1 || !strings.Contains(b.src, "explicitApiKey") {
			t.Errorf("KAS reads KIRO_API_KEY by name at %q; internal/kasnode's apiKeyPreload gives it to one read at the start, so look whether that still signs in", got)
		}
	})
}
