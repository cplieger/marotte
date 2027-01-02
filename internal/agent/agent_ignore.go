package agent

// KAS's ignore evaluators deny before any allow rule is consulted, so marotte runs no
// matcher: it only sends the list, over a connection-scope notification.

import (
	"context"
	"time"

	"github.com/cplieger/marotte/internal/settings"
)

// bridge.Notify carries no deadline.
const ignorePushTimeout = 10 * time.Second

// spawnIgnoreFiles is EngineOpts.IgnoreFiles. It is never empty, which would leave `.kiroignore` unenforced for the
// session.
func (rt *Runtime) spawnIgnoreFiles(context.Context) []string {
	return settings.AgentIgnoreList(rt.lifecycle.settings.Now().AgentIgnoreFiles)
}
