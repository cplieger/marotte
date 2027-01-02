package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport"
)

// kiro-cli, or an unmanaged launcher on PATH, can quote an inherited option it refuses, so a refused write answers in
// marotte's words with the exit code. Not parallel: it swaps the slog default.
func TestWriteKiroSetting_ARefusalAnswersWithoutKiroCLIText(t *testing.T) {
	exitErr := exec.Command("sh", "-c", "exit 3").Run()
	if _, ok := errors.AsType[*exec.ExitError](exitErr); !ok {
		t.Fatalf("sh exit 3 = %v, want an exit error", exitErr)
	}
	logs := captureLogs(t)
	runner := &fakeCLIRunner{stdout: "error: invalid option review-marker\n", runErr: exitErr}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`)}
	rec := putKiroSetting(t, s, `{"key":"chat.enableKnowledge","value":"true"}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	if want := "kiro-cli refused the setting change (exit code 3)"; body["error"] != want {
		t.Errorf("error = %q, want %q", body["error"], want)
	}
	if strings.Contains(logs.String(), "review-marker") {
		t.Errorf("kiro-cli's text reached the log:\n%s", logs.String())
	}
}
