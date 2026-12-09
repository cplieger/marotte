package agent

import (
	"context"

	"github.com/cplieger/marotte/internal/marotte"
)

// resolveContentCollection resolves the value the engine gets: the organization lock, else the stored switch. A
// content-collection lock also withdraws the telemetry opt-in; composeLocks decides which accounts get that lock.
// readable is false only when no lock decides and stored is not config.json's current answer (current false).
func resolveContentCollection(stored, current bool, locks map[string]marotte.GovernanceLock) (c marotte.ContentCollection, readable bool) {
	if l, ok := locks[marotte.LockContentCollection]; ok {
		return marotte.ContentCollection{Enabled: l.Value}, true
	}
	return marotte.ContentCollection{Enabled: stored, OptIn: stored}, current
}

// contentCollection is EngineOpts.ContentCollection, called at each initialize and live sync so a mid-spawn change is
// not lost. Over an unreadable document it answers the last readable switch, unconfirmed, so a refresh keeps what the
// engine holds.
func (rt *Runtime) contentCollection(ctx context.Context) (marotte.ContentCollection, bool) {
	locks := currentLocks(rt.config.GovernanceLocks)
	if _, ok := locks[marotte.LockContentCollection]; ok {
		return resolveContentCollection(false, true, locks)
	}
	doc, src := rt.configDocument(ctx)
	return resolveContentCollection(doc.engine.contentCollection, src == fromDocument, locks)
}

func (rt *Runtime) onGovernanceLocksChanged(ctx context.Context) {
	rt.reconcileSettingsWrite(ctx, "organization locks")
	rt.powers.requestSync()
	if rt.locksHook != nil {
		rt.locksHook(ctx)
	}
}
