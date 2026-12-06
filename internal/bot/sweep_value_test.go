package bot

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSweepDirs_RelativeKiroHomeRefusalOmitsTheValue(t *testing.T) {
	_, err := SweepDirs(t.Context(), Paths{KiroHome: "rel-s3cr3t"}, nil)
	if err == nil {
		t.Fatal("SweepDirs() = nil error, want a refusal")
	}
	if msg := err.Error(); strings.Contains(msg, "s3cr3t") || !strings.Contains(msg, "KIRO_HOME") {
		t.Errorf("error = %q, want KIRO_HOME named and its value omitted", msg)
	}
}

func TestSweepDirs_UnopenableKiroHomeOmitsThePath(t *testing.T) {
	_, err := SweepDirs(t.Context(), Paths{KiroHome: filepath.Join(t.TempDir(), "gone-s3cr3t")}, nil)
	if err == nil {
		t.Fatal("SweepDirs() = nil error, want a refusal")
	}
	if msg := err.Error(); strings.Contains(msg, "s3cr3t") || !strings.Contains(msg, "KIRO_HOME: open: no such file or directory") {
		t.Errorf("error = %q, want KIRO_HOME and the cause, and the path omitted", msg)
	}
}
