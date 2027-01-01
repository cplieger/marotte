package sshhosts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/kirorelease"
)

func TestRunner_AProgramSSHStartsGetsNoCredentials(t *testing.T) {
	for _, name := range []string{"X_TOKEN", kirorelease.KiroAPIKeyVar, "KEPT_TOKEN"} {
		t.Setenv(name, "test-value")
	}
	dir := t.TempDir()
	config, seen := filepath.Join(dir, "config"), filepath.Join(dir, "env")
	if err := os.WriteFile(config, []byte("Match exec \"env > "+seen+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := NewRunner(func(name string) bool { return name == "KEPT_TOKEN" }).Run(t.Context(), &Cmd{Bin: binSSH, Args: []string{"-F", config, "-G", "host"}})
	if err != nil || out.Exit != 0 {
		t.Fatalf("ssh -G = %+v, %v", out, err)
	}

	raw, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("Setup: the program recorded nothing: %v", err)
	}
	env := "\n" + string(raw)
	for name, want := range map[string]bool{"X_TOKEN": false, kirorelease.KiroAPIKeyVar: false, "KEPT_TOKEN": true} {
		if got := strings.Contains(env, "\n"+name+"="); got != want {
			t.Errorf("the program gets %s = %v, want %v", name, got, want)
		}
	}
}
