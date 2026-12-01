package kascap

import (
	"strings"
	"testing"
)

// TestBundleReadsTheLauncherCompileCacheRecord pins the hand-off internal/kasnode's compile cache preload feeds: KAS
// reads the record from Symbol.for("kiro.agent.standaloneLauncher.compileCache") at startup and logs it as
// kas.server.compile_cache. The cache works without it; only the log line, the one record of whether it is on, goes.
func TestBundleReadsTheLauncherCompileCacheRecord(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		for _, literal := range []string{
			`Symbol.for("kiro.agent.standaloneLauncher.compileCache")`,
			`"kas.server.compile_cache"`,
		} {
			if !strings.Contains(b.src, literal) {
				t.Errorf("the bundle has no %s: KAS stopped reading the launcher's compile cache record, so internal/kasnode's preload (compileCachePreload) must follow the new hand-off or drop the record",
					literal)
			}
		}
	})
}
