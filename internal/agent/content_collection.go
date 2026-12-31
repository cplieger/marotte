package agent

import (
	"context"

	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/marotte"
)

// resolveContentCollection resolves the value the engine gets: the organization lock, else the stored switch. A
// content-collection lock also withdraws the telemetry opt-in; composeLocks decides which accounts get that lock.
func resolveContentCollection(stored bool, locks map[string]marotte.GovernanceLock) marotte.ContentCollection {
	if l, ok := locks[marotte.LockContentCollection]; ok {
		return marotte.ContentCollection{Enabled: l.Value}
	}
	return marotte.ContentCollection{Enabled: stored, OptIn: stored}
}

// contentCollection is EngineOpts.ContentCollection, called at each initialize and live sync so a mid-spawn change is
// not lost.
func (rt *Runtime) contentCollection(context.Context) marotte.ContentCollection {
	v := rt.lifecycle.settings.Now()
	if !v.May(settingsapi.Shares) { // also where an organization turns it on
		return marotte.ContentCollection{}
	}
	return resolveContentCollection(v.ContentCollection, currentLocks(rt.config.GovernanceLocks))
}

func (rt *Runtime) onGovernanceLocksChanged(ctx context.Context) {
	rt.reconcileSettingsWrite(ctx, "organization locks")
	rt.powers.requestSync()
	if rt.locksHook != nil {
		rt.locksHook(ctx)
	}
}
