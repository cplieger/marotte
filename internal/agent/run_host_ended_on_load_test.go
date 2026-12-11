package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// endingHostDoor is a session whose run-host load succeeds as the engine under it ends, so the session is closed by
// the time the door returns.
type endingHostDoor struct{ *fakeBridge }

func (d endingHostDoor) door(ctx context.Context, so *marotte.SessionOpts, eo *marotte.EngineOpts, load bool) error {
	if err := d.fakeBridge.door(ctx, so, eo, load); err != nil {
		return err
	}
	if so.Role == marotte.SessionRoleHost {
		d.end()
	}
	return nil
}

func endingHostHub(t *testing.T) *Runtime {
	t.Helper()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList:    parentlessRunList("wf_1"),
		methodKiroWorkflowInspect: inspectPaused(t, "wf_1", ""),
	}
	fakeSourceOf(t, h).setFactory(func() engineSession { return endingHostDoor{newFakeBridge()} })
	leaseParentless(t, h, "wf_1")
	return h
}

// An engine that ends as a run host's load returns leaves no dead host published as resident.
func TestEnsureResident_AHostThatEndedAsItLoadedIsNotPublished(t *testing.T) {
	t.Parallel()
	h := endingHostHub(t)

	_, release, err := h.runs.ensureResident(t.Context(), "wf_1")
	if release != nil {
		release()
	}

	if !errors.Is(err, errRunHostStart) || !errors.Is(err, marotte.ErrBridgeExited) {
		t.Errorf("ensureResident = %v, want errRunHostStart for a session that ended", err)
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
		t.Error("the dead host stayed registered under the run")
	}
}

// A run host's load that ends with its session gives its engine door back, or no automatic restart could start.
func TestEnsureResident_AHostEndingAsItLoadsReleasesItsEngineDoor(t *testing.T) {
	t.Parallel()
	h := endingHostHub(t)

	_, release, _ := h.runs.ensureResident(t.Context(), "wf_1")
	if release != nil {
		release()
	}

	h.engine.mu.Lock()
	doors := h.engine.doors
	h.engine.mu.Unlock()
	if doors != 0 {
		t.Errorf("engine doors held = %d after the host load returned, want 0", doors)
	}
}
