package sshhosts

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

// newJumpGraphService has a managed gateway and the hand-written config tail after the top Include.
func newJumpGraphService(t *testing.T, tail string) (*Service, string) {
	t.Helper()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), includeLine+"\n\n"+tail, 0o600)
	in := web1()
	in.Alias = "gateway"
	if _, err := s.SaveHost(t.Context(), in); err != nil {
		t.Fatalf("SaveHost gateway: %v", err)
	}
	return s, dir
}

// TestRemoveRefusesHandWrittenJump removes a managed gateway a hand-written host jumps through, alone or as the
// first hop of a list: jump_in_use names the hand-written host and neither file changes.
func TestRemoveRefusesHandWrittenJump(t *testing.T) {
	t.Parallel()
	for name, jump := range map[string]string{"single": "gateway", "first of a list": "ops@gateway:2222,inner"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, dir := newJumpGraphService(t, "Host nas\n  HostName 10.0.0.2\n  ProxyJump "+jump+"\n")
			config, managed := readFile(t, filepath.Join(dir, "config")), readFile(t, filepath.Join(dir, managedName))
			err := s.removeHost(t.Context(), "gateway", revisionOf(t, s, "gateway"))
			inUse, ok := errors.AsType[*inUseError](err)
			if !ok || !slices.Equal(inUse.UsedBy, []string{"nas"}) {
				t.Fatalf("removeHost = %v, want jump_in_use used by [nas]", err)
			}
			if got := readFile(t, filepath.Join(dir, "config")); got != config {
				t.Errorf("config changed:\n%s", got)
			}
			if got := readFile(t, filepath.Join(dir, managedName)); got != managed {
				t.Errorf("marotte.conf changed:\n%s", got)
			}
		})
	}
}

// TestRemoveThroughUnlistedIntermediate reaches gateway from the listed nas through bastion, which only a pattern
// block names: removing gateway is refused for nas, the listed host that depends on it.
func TestRemoveThroughUnlistedIntermediate(t *testing.T) {
	t.Parallel()
	s, _ := newJumpGraphService(t, "Host nas\n  ProxyJump bastion\n\nHost bastion*\n  ProxyJump gateway\n")
	err := s.removeHost(t.Context(), "gateway", revisionOf(t, s, "gateway"))
	if inUse, ok := errors.AsType[*inUseError](err); !ok || !slices.Equal(inUse.UsedBy, []string{"nas"}) {
		t.Fatalf("removeHost = %v, want jump_in_use used by [nas]", err)
	}
}

// TestSaveRefusesCycleThroughHandWritten points the managed gateway at the hand-written nas, which jumps through
// gateway: the Save is refused on proxy_jump and neither file changes.
func TestSaveRefusesCycleThroughHandWritten(t *testing.T) {
	t.Parallel()
	s, dir := newJumpGraphService(t, "Host nas\n  HostName 10.0.0.2\n  ProxyJump gateway\n")
	config, managed := readFile(t, filepath.Join(dir, "config")), readFile(t, filepath.Join(dir, managedName))
	in := web1()
	in.Alias, in.ProxyJump, in.Replace, in.Revision = "gateway", "nas", true, revisionOf(t, s, "gateway")
	_, err := s.SaveHost(t.Context(), in)
	if got := fieldsOf(t, err)["proxy_jump"]; got != "jumps back to gateway" {
		t.Errorf("proxy_jump error = %q, want %q", got, "jumps back to gateway")
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != config {
		t.Errorf("config changed:\n%s", got)
	}
	if got := readFile(t, filepath.Join(dir, managedName)); got != managed {
		t.Errorf("marotte.conf changed:\n%s", got)
	}
}
