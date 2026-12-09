package kascap

import "testing"

// TestEngineSpawn_DeclaresEnvironmentChanges: KAS sends _kiro/environment/changed only to a connection that
// declared environmentChanges true, on every spawn.
func TestEngineSpawn_DeclaresEnvironmentChanges(t *testing.T) {
	for _, tc := range engineMatrix {
		if got := Capabilities(&tc.spawn)["environmentChanges"]; got != true {
			t.Errorf("%s: environmentChanges = %#v, want true", tc.name, got)
		}
	}
}
