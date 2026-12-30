package agent

import (
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

func TestSessionDirs_ARefusedEntryIsLoggedByPosition(t *testing.T) {
	logs := capture.Default(t)
	lt := &lifetime{workDir: t.TempDir(), configDir: t.TempDir()}
	if got := lt.sessionDirs([]string{"/", "rel-s3cr3t"}, false); len(got) != 0 {
		t.Errorf("sessionDirs() = %v, want nothing granted", got)
	}
	for _, m := range logs.Messages() {
		if strings.Contains(m, "s3cr3t") {
			t.Errorf("message %q quotes the entry", m)
		}
	}
	if logs.AttrContains("additional directory not granted to agents", "entry", "s3cr3t") ||
		logs.AttrContains("additional directory not granted to agents", "error", "s3cr3t") {
		t.Error("the refusal log quotes the entry")
	}
	if !logs.HasAttr("additional directory not granted to agents", "entry", "2") {
		t.Error("the refusal log does not name entry 2")
	}
}
