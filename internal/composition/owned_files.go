package composition

import (
	"context"
	"time"

	"github.com/cplieger/marotte/internal/watched"
)

const toolsManifestName = "tools.json"

// toolsPoll is how often tools.json is read for an outside write. An absent or unreadable read is acted on at the second
// consecutive one, so this is also how long an editor's rename-away save may leave the file missing without effect.
const toolsPoll = 2 * time.Second

// startToolsWatch runs the tools.json watch until its stop; Close waits out a tick in flight on
// the slot's lock.
func startToolsWatch(ctx context.Context, tools *toolsSlot) (stop func()) {
	return runBackground(ctx, "tools.json watch", func(ctx context.Context) {
		ticker := time.NewTicker(toolsPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				tools.tick(ctx)
				watched.Turned(ctx)
			}
		}
	})
}
