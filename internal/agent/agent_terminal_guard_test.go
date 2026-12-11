package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func createTerm(t *testing.T, h *Runtime, br *respondingBridge, id int64, line string) (string, error) {
	t.Helper()
	msg := &marotte.RPCResponse{ID: &id, Method: methodTermCreate, Params: mustJSON(t,
		map[string]any{"command": line})}
	h.translateACPEvent("c1", h.originOf("c1"), msg)
	<-br.done
	res, _ := br.response.result.(map[string]string)
	return res["terminalId"], br.response.err
}

// A refused line reaches the log as its program and argument count, never its text; a first word that assigns a
// variable is no program name.
func TestRespondCreate_LogsARefusedLineByProgram(t *testing.T) {
	h, br := hubForFSTest(t, t.TempDir())
	home := filepath.Join(t.TempDir(), "kiro")
	h.agentTerms.kiroHome = func() string { return home }
	logs := captureLogs(t)

	_, err := createTerm(t, h, br, 1, "TOKEN=M4RK3R tee "+filepath.Join(home, "settings", "permissions.yaml"))
	if err == nil {
		t.Fatal("the create was not refused")
	}
	if out := logs.String(); strings.Contains(out, "M4RK3R") || !strings.Contains(out, `"program":"unnamed","args":2`) {
		t.Errorf("log = %s, want the program and argument count without the line", out)
	}
}

func TestRespondCreate_RefusesAPermissionFileWrite(t *testing.T) {
	t.Parallel()
	h, br := hubForFSTest(t, t.TempDir())
	home := filepath.Join(t.TempDir(), "kiro")
	if err := os.MkdirAll(filepath.Join(home, "settings"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.agentTerms.kiroHome = func() string { return home }
	file := filepath.Join(home, "settings", "permissions.yaml")

	_, err := createTerm(t, h, br, 1, "printf x > "+file)
	if err == nil || !strings.Contains(err.Error(), "permission files") {
		t.Errorf("create of a write to %s = %v, want an error naming the permission files", file, err)
	}
	h.agentTerms.mu.Lock()
	registered := len(h.agentTerms.terms)
	h.agentTerms.mu.Unlock()
	if registered != 0 {
		t.Errorf("%d terminals registered after the refused create, want 0", registered)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("%s after the refused create: stat err = %v, want not-exist", file, err)
	}

	id, err := createTerm(t, h, br, 2, "cat "+file)
	if err != nil || id == "" {
		t.Fatalf("create of a plain read = (%q, %v), want a terminal id", id, err)
	}
	waitClosed(t, singleTerm(t, h).done, "terminal")
}
