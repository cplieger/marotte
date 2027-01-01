package version

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The version is read when the program starts, so each case is a start of its own.
func TestBuild(t *testing.T) {
	if os.Getenv("VERSION_TEST_PRINT") == "1" {
		_, left := os.LookupEnv("BUILD_VERSION")
		fmt.Printf("build=%s left=%t\n", Build, left)
		return
	}
	for _, tc := range []struct{ name, env, want string }{
		{"a plain build", "", "build=dev left=false\n"},
		{"a published image", "v9.8.7-made-up", "build=v9.8.7-made-up left=false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBuild$")
			cmd.Env = append(os.Environ(), "VERSION_TEST_PRINT=1", "BUILD_VERSION="+tc.env)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("BUILD_VERSION=%q: printed %q, want %q in it", tc.env, out, tc.want)
			}
		})
	}
}
