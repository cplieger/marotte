package composition

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemovesIn(t *testing.T) {
	hold := func(home string) *heldRoots { return &heldRoots{full: map[string]string{roleKiroHome: home}} }
	cfg, home := t.TempDir(), t.TempDir()
	if !removesIn(t.Context(), hold(home), cfg, home) {
		t.Fatal("a home with no owner is not taken")
	}
	if !removesIn(t.Context(), hold(home), cfg, home) {
		t.Error("the same installation does not own its home after a restart")
	}
	if removesIn(t.Context(), hold(home), t.TempDir(), home) {
		t.Error("a new config folder removes from a home another installation owns")
	}
	if err := os.Remove(filepath.Join(home, ownerFile)); err != nil {
		t.Fatal(err)
	}
	if !removesIn(t.Context(), hold(home), t.TempDir(), home) {
		t.Error("a home given away by deleting its owner file is not taken")
	}
	if removesIn(t.Context(), &heldRoots{}, cfg, t.TempDir()) {
		t.Error("a home that could not be locked is removed from")
	}
}

// A record an earlier version wrote, checked byte for byte: the home stays this installation's over the update.
func TestRemovesIn_KeepsAnEarlierVersionsOwner(t *testing.T) {
	cfg, home := t.TempDir(), t.TempDir()
	const id = "00112233445566778899aabbccddeeff"
	for path, body := range map[string]string{
		filepath.Join(cfg, installFile): id, filepath.Join(home, ownerFile): `{"v":1,"install":"` + id + `"}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !removesIn(t.Context(), &heldRoots{full: map[string]string{roleKiroHome: home}}, cfg, home) {
		t.Error("the installation lost its home over the update")
	}
}
