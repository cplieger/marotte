package kascap

import (
	"strings"
	"testing"
)

// TestBundleResolvesTheShellFromSHELL pins the seam internal/agentshell depends on: KAS's getDefaultShell takes the
// shell for every command it hosts from SHELL first, so marotte's engine environment points SHELL at the agent shell.
// A second reader, or none, means the agent's commands may run unlowered.
func TestBundleResolvesTheShellFromSHELL(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		for _, literal := range []string{`"getDefaultShell"`, `.SHELL||(`} {
			if n := strings.Count(b.src, literal); n != 1 {
				t.Errorf("the bundle has %d of %s, want 1: KAS changed how it picks the shell for the agent's commands, so internal/agentshell's SHELL in the engine environment (bridge shellEnv) may no longer reach them",
					n, literal)
			}
		}
	})
}
