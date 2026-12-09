package main

import (
	"os"
	"strings"
	"testing"
)

// TestDockerfileShipsSSMPlugin: a sandbox shell resolves session-manager-plugin
// through systembin (/usr/bin or /bin only), so the image must land it in
// /usr/bin, or every Open shell answers 502.
func TestDockerfileShipsSSMPlugin(t *testing.T) {
	raw, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	logical := strings.ReplaceAll(string(raw), "\\\n", " ")
	stageAt := strings.Index(logical, " AS ssm\n")
	if stageAt < 0 {
		t.Fatal("the Dockerfile has no ssm stage")
	}
	stage := logical[stageAt:]
	stage = stage[:strings.Index(stage, "\nFROM ")]
	if !strings.Contains(stage, "/out/usr/bin/session-manager-plugin") {
		t.Error("the ssm stage does not install session-manager-plugin under /out/usr/bin")
	}
	runtime := logical[strings.LastIndex(logical, "\nFROM "):]
	if !strings.Contains(runtime, "\nCOPY --from=ssm /out/ /\n") {
		t.Error("the runtime stage does not copy the ssm stage's /out to /")
	}
}
