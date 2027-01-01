package kascap

import (
	"strings"
	"testing"
)

// TestBundleReadsTheAPIKeyOnce holds the server to what internal/kasnode's module for the key rests on: its start reads
// process.env.KIRO_API_KEY once by name (the other read is the supervised server's, which kiro-cli never starts) and
// hands the value on, so no later sign-in looks into the environment, where it is gone.
func TestBundleReadsTheAPIKeyOnce(t *testing.T) {
	const read = "process.env.KIRO_API_KEY"
	forEachBundle(t, func(t *testing.T, b bundle) {
		all, supervised := strings.Count(b.src, read), strings.Count(b.src, "apiKey:"+read)
		if all != 2 || supervised != 1 || !strings.Contains(b.src, "explicitApiKey") {
			t.Errorf("KAS reads KIRO_API_KEY by name %d times, %d of them for a supervised server; internal/kasnode's apiKeyPreload gives it to one read at the start, so look whether that still signs in",
				all, supervised)
		}
	})
}
