package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport"
)

func getVersion(t *testing.T, s *Server) map[string]string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleVersion(rec, httptest.NewRequest(http.MethodGet, "/api/version", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/version = %d, want 200: %s", rec.Code, rec.Body)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return body
}

// The pinned kiro-cli 3.5.0 prints "kiro-cli 3.5.0" for --version, and the install manager's
// version is that line's last field, so the answer is the program name and the active version.
func TestHandleVersion_AnswersTheActiveVersionWithoutSpawning(t *testing.T) {
	runner := &fakeCLIRunner{stdout: "kiro-cli 0.0.1"}
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`)}
	WithKiroVersion(func() string { return "3.5.0" })(s)

	body := getVersion(t, s)

	if got, want := body["kiro_cli"], "kiro-cli 3.5.0"; got != want {
		t.Errorf("kiro_cli = %q, want %q, as the pinned build's --version prints it", got, want)
	}
	if spawns := runner.runCalls + runner.cappedCalls; spawns != 0 {
		t.Errorf("GET /api/version spawned kiro-cli %d times, want 0", spawns)
	}
}

// No active version (an install still running, or an unmanaged process) omits the field,
// which the client reads as "not known".
func TestHandleVersion_NoActiveVersionOmitsTheField(t *testing.T) {
	for name, opts := range map[string][]Option{
		"an empty active version": {WithKiroVersion(func() string { return "" })},
		"no install manager":      nil,
	} {
		t.Run(name, func(t *testing.T) {
			runner := &fakeCLIRunner{stdout: "kiro-cli 3.5.0"}
			s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`)}
			for _, o := range opts {
				o(s)
			}

			body := getVersion(t, s)

			if v, ok := body["kiro_cli"]; ok {
				t.Errorf("kiro_cli = %q, want the field absent", v)
			}
			if spawns := runner.runCalls + runner.cappedCalls; spawns != 0 {
				t.Errorf("GET /api/version spawned kiro-cli %d times, want 0", spawns)
			}
		})
	}
}
